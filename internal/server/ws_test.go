package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

// dialWSRaw performs a raw WebSocket handshake so tests can inspect failures.
func (e *testEnv) dialWSRaw(query, subprotocol, authorization string) (*websocket.Conn, *http.Response, error) {
	u := "ws" + strings.TrimPrefix(e.ts.URL, "http") + "/api/v1/ws"
	if query != "" {
		u += "?" + query
	}
	hdr := http.Header{}
	if subprotocol != "" {
		hdr.Set("Sec-WebSocket-Protocol", subprotocol)
	}
	if authorization != "" {
		hdr.Set("Authorization", authorization)
	}
	return websocket.DefaultDialer.Dial(u, hdr)
}

// requireHandshake401 asserts a failed WebSocket handshake with a 401 JSON body.
func requireHandshake401(t *testing.T, conn *websocket.Conn, resp *http.Response, err error) {
	t.Helper()
	if err == nil {
		_ = conn.Close()
		t.Fatalf("expected the WebSocket handshake to fail, but it succeeded")
	}
	if resp == nil {
		t.Fatalf("expected an HTTP 401 response, got transport error: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("handshake status: want 401, got %d (body=%s)", resp.StatusCode, body)
	}
	var eb errorBody
	if uerr := json.Unmarshal(body, &eb); uerr != nil || eb.Error != "unauthorized" || strings.TrimSpace(eb.Message) == "" {
		t.Fatalf("handshake 401 body is not the unified error envelope: %s", body)
	}
}

func TestWSAuth(t *testing.T) {
	t.Run("missing and invalid tokens are rejected before upgrade", func(t *testing.T) {
		e := newTestEnv(t)
		admin := e.adminToken()

		conn, resp, err := e.dialWSRaw("", "", "")
		requireHandshake401(t, conn, resp, err)

		conn, resp, err = e.dialWSRaw("token=", "", "")
		requireHandshake401(t, conn, resp, err)

		conn, resp, err = e.dialWSRaw("token=deadbeef", "", "")
		requireHandshake401(t, conn, resp, err)

		conn, resp, err = e.dialWSRaw("", "bearer.deadbeef", "")
		requireHandshake401(t, conn, resp, err)

		conn, resp, err = e.dialWSRaw("", "", "Bearer not-a-token")
		requireHandshake401(t, conn, resp, err)

		// A token that is valid for REST but sent in the wrong scheme fails.
		conn, resp, err = e.dialWSRaw("", "", "Basic "+admin)
		requireHandshake401(t, conn, resp, err)
	})

	t.Run("query token authenticates", func(t *testing.T) {
		e := newTestEnv(t)
		admin := e.adminToken()
		conn := e.dialWS(admin)
		hello := e.nextFrame(conn).require(t, "hello")
		e.requireOnline(hello, 1)
		e.expectPresence(conn, 1)
	})

	t.Run("bearer subprotocol authenticates and is echoed", func(t *testing.T) {
		e := newTestEnv(t)
		admin := e.adminToken()
		proto := "bearer." + admin
		conn, resp, err := e.dialWSRaw("", proto, "")
		if err != nil {
			detail := ""
			if resp != nil && resp.Body != nil {
				b, _ := io.ReadAll(resp.Body)
				detail = string(b)
			}
			t.Fatalf("subprotocol handshake failed: %v %s", err, detail)
		}
		defer conn.Close()
		if got := conn.Subprotocol(); got != proto {
			t.Fatalf("negotiated subprotocol: want %q, got %q", proto, got)
		}
		hello := e.nextFrame(conn).require(t, "hello")
		e.requireOnline(hello, 1)
		e.expectPresence(conn, 1)

		// Query token plus an offered bearer subprotocol: both work and the
		// offered protocol is still echoed so browsers accept the handshake.
		tok2 := e.login(testAdminUser, testAdminPassword)
		conn2, resp2, err := e.dialWSRaw("token="+tok2, "bearer."+tok2, "")
		if err != nil {
			t.Fatalf("query+subprotocol handshake failed: %v (resp=%v)", err, resp2)
		}
		defer conn2.Close()
		if got := conn2.Subprotocol(); got != "bearer."+tok2 {
			t.Fatalf("negotiated subprotocol: %q", got)
		}
		// Same user, second connection: hello with onlineCount 1, no presence.
		hello2 := e.nextFrame(conn2).require(t, "hello")
		e.requireOnline(hello2, 1)
	})

	t.Run("Authorization header authenticates", func(t *testing.T) {
		e := newTestEnv(t)
		admin := e.adminToken()
		conn, resp, err := e.dialWSRaw("", "", "Bearer "+admin)
		if err != nil {
			t.Fatalf("header handshake failed: %v (resp=%v)", err, resp)
		}
		defer conn.Close()
		hello := e.nextFrame(conn).require(t, "hello")
		e.requireOnline(hello, 1)
	})

	t.Run("expired token is rejected", func(t *testing.T) {
		e := newTestEnv(t)
		admin := e.adminToken()
		e.clock.Advance(SessionTTL + time.Second)
		conn, resp, err := e.dialWSRaw("token="+admin, "", "")
		requireHandshake401(t, conn, resp, err)
	})

	t.Run("disabled account token is rejected", func(t *testing.T) {
		e := newTestEnv(t)
		admin := e.adminToken()
		bob, bobTok := e.createMember(admin, "bob", "Bob")
		e.wantStatus(e.post("/api/v1/admin/users/"+bob.ID+"/disable", admin, nil), http.StatusOK)
		conn, resp, err := e.dialWSRaw("token="+bobTok, "", "")
		requireHandshake401(t, conn, resp, err)
	})

	t.Run("logged out token is rejected", func(t *testing.T) {
		e := newTestEnv(t)
		admin := e.adminToken()
		e.wantStatus(e.post("/api/v1/auth/logout", admin, nil), http.StatusNoContent)
		conn, resp, err := e.dialWSRaw("token="+admin, "", "")
		requireHandshake401(t, conn, resp, err)
	})
}

func TestWSPresenceAndDuplicateConnections(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	adminID := e.adminUserID(admin)
	bob, bobTok := e.createMember(admin, "bob", "Bob")

	// Admin connects: hello(1) then the presence(1) it triggered.
	connA, onlineA := e.joinFirst(admin, 1)
	if onlineUsernames(onlineA) != "admin" {
		t.Fatalf("hello online list: %v", onlineA)
	}
	if onlineA[0].UserID != adminID || onlineA[0].Username != "admin" || onlineA[0].DisplayName != "管理员" {
		t.Fatalf("hello online entry: %+v", onlineA[0])
	}

	// Bob connects: hello(2) + own presence(2); admin receives presence(2).
	connB, onlineB := e.joinFirst(bobTok, 2)
	if got := onlineUsernames(onlineB); got != "admin,bob" {
		t.Fatalf("bob hello online order: %q", got)
	}
	if onlineB[1].UserID != bob.ID || onlineB[1].DisplayName != "Bob" {
		t.Fatalf("bob online entry: %+v", onlineB[1])
	}
	pa := e.expectPresence(connA, 2)
	if got := onlineUsernames(pa); got != "admin,bob" {
		t.Fatalf("admin presence after bob joined: %q", got)
	}

	// A second connection of the already-online admin only receives hello;
	// the unique online set is unchanged (count stays 2).
	connA2, onlineA2 := e.joinAdditional(admin, 2)
	if got := onlineUsernames(onlineA2); got != "admin,bob" {
		t.Fatalf("admin second connection hello: %q", got)
	}

	// Bob disconnects: presence(1) [admin] goes to both admin connections.
	// If the duplicate admin connection had wrongly broadcast presence(2),
	// it would be queued in front of this frame and the count check would fail.
	_ = connB.Close()
	pa = e.expectPresence(connA, 1)
	if got := onlineUsernames(pa); got != "admin" {
		t.Fatalf("admin presence after bob left: %q", got)
	}
	if got := onlineUsernames(e.expectPresence(connA2, 1)); got != "admin" {
		t.Fatalf("admin2 presence after bob left: %q", got)
	}

	// Bob reconnects: hello(2) + presence(2); both admin connections notified.
	connB2, onlineB2 := e.joinFirst(bobTok, 2)
	if got := onlineUsernames(onlineB2); got != "admin,bob" {
		t.Fatalf("bob reconnect hello: %q", got)
	}
	e.expectPresence(connA, 2)
	e.expectPresence(connA2, 2)

	// Both admin connections close. The user goes offline exactly once when
	// the last connection disappears; bob must see exactly one presence(1)
	// (no presence frame with count 2 for the first connection closing).
	_ = connA2.Close()
	_ = connA.Close()
	pb := e.expectPresence(connB2, 1)
	if got := onlineUsernames(pb); got != "bob" {
		t.Fatalf("bob presence after admin left: %q", got)
	}

	// Bob stays connected and can still round-trip a ping; nothing else is
	// queued ahead of the pong.
	e.sendWS(connB2, map[string]any{"type": "ping"})
	if f := e.nextFrame(connB2).require(t, "pong"); string(f.Raw) != `{"type":"pong"}` {
		t.Fatalf("unexpected pong frame: %s", string(f.Raw))
	}
}

func TestWSMessageBroadcastAndChat(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	adminID := e.adminUserID(admin)
	bob, bobTok := e.createMember(admin, "bob", "Bob")

	connA, _ := e.joinFirst(admin, 1)
	connB, _ := e.joinFirst(bobTok, 2)
	e.expectPresence(connA, 2)

	// --- HTTP POST is broadcast to every online connection ---------------
	sent := e.wantStatus(e.postChat(admin, "general", "from http"), http.StatusCreated)
	var sentMsg Message
	sent.decode(t, &sentMsg)

	for _, conn := range []*websocket.Conn{connA, connB} {
		f := e.nextFrame(conn).require(t, "message")
		if f.Message == nil {
			t.Fatalf("message frame without message payload: %s", string(f.Raw))
		}
		m := *f.Message
		if m.ID != sentMsg.ID || m.ChannelID != "general" || m.SenderID != adminID || m.SenderName != "管理员" ||
			m.Content != "from http" || m.CreatedAt != sentMsg.CreatedAt {
			t.Fatalf("unexpected broadcast message: %+v (want %+v)", m, sentMsg)
		}
	}

	// --- WS chat from bob is validated, persisted and broadcast ----------
	e.sendWS(connB, map[string]any{"type": "chat", "channel": "general", "content": "  from ws  "})
	fa := e.nextFrame(connA).require(t, "message")
	fb := e.nextFrame(connB).require(t, "message")
	if fa.Message == nil || fb.Message == nil {
		t.Fatalf("missing message payload in broadcast: %s / %s", fa.Raw, fb.Raw)
	}
	if _, err := uuid.Parse(fa.Message.ID); err != nil {
		t.Fatalf("WS message id is not a UUID: %q", fa.Message.ID)
	}
	if fa.Message.ID != fb.Message.ID || fa.Message.Content != "from ws" || fa.Message.SenderID != bob.ID ||
		fa.Message.SenderName != "Bob" || fa.Message.ChannelID != "general" {
		t.Fatalf("unexpected WS chat broadcast: %+v / %+v", *fa.Message, *fb.Message)
	}

	// Both messages are in the HTTP history, in order.
	hist := e.wantStatus(e.get("/api/v1/chat/messages?channel=general", admin), http.StatusOK)
	var page messagesResponse
	hist.decode(t, &page)
	if len(page.Messages) != 2 || page.Messages[0].Content != "from http" || page.Messages[1].Content != "from ws" {
		t.Fatalf("history after WS chat: %s", hist.text())
	}

	// --- JSON ping/pong ---------------------------------------------------
	e.sendWS(connA, map[string]any{"type": "ping"})
	pong := e.nextFrame(connA).require(t, "pong")
	if string(pong.Raw) != `{"type":"pong"}` {
		t.Fatalf("pong frame: want {\"type\":\"pong\"}, got %s", string(pong.Raw))
	}

	// --- error frames do not kill the connection --------------------------
	errorCases := []struct {
		payload any
		code    string
	}{
		{map[string]any{"type": "chat", "channel": "general", "content": "   "}, "invalid_content"},
		{map[string]any{"type": "chat", "channel": "general", "content": strings.Repeat("x", ChatMaxLength+1)}, "invalid_content"},
		{map[string]any{"type": "chat", "channel": "nope", "content": "hi"}, "channel_not_found"},
		{map[string]any{"type": "chat", "channel": "general"}, "invalid_content"},
		{map[string]any{"type": "dance"}, "unknown_type"},
		{map[string]any{}, "unknown_type"},
	}
	for _, c := range errorCases {
		e.sendWS(connB, c.payload)
		ef := e.nextFrame(connB).require(t, "error")
		if ef.ErrorCode != c.code || strings.TrimSpace(ef.ErrorMessage) == "" {
			t.Fatalf("want error frame %q, got %s", c.code, string(ef.Raw))
		}
	}
	// Malformed JSON gets an error frame too.
	if err := connB.WriteMessage(websocket.TextMessage, []byte("not json at all")); err != nil {
		t.Fatalf("write raw frame: %v", err)
	}
	ef := e.nextFrame(connB).require(t, "error")
	if ef.ErrorCode != "invalid_message" || ef.ErrorMessage == "" {
		t.Fatalf("want invalid_message, got %s", string(ef.Raw))
	}
	// Unknown JSON types are rejected as invalid_message.
	if err := connB.WriteMessage(websocket.TextMessage, []byte(`{"type":5}`)); err != nil {
		t.Fatalf("write raw frame: %v", err)
	}
	ef = e.nextFrame(connB).require(t, "error")
	if ef.ErrorCode != "invalid_message" {
		t.Fatalf("want invalid_message for a non-string type, got %s", string(ef.Raw))
	}

	// Errors were not broadcast to the other client: admin's next frame is the
	// pong for its own ping (nothing else is queued in between).
	e.sendWS(connA, map[string]any{"type": "ping"})
	e.nextFrame(connA).require(t, "pong")

	// Bob's connection is still fully usable.
	e.sendWS(connB, map[string]any{"type": "ping"})
	e.nextFrame(connB).require(t, "pong")
	e.sendWS(connB, map[string]any{"type": "chat", "channel": "general", "content": "still alive"})
	e.nextFrame(connA).require(t, "message")
	e.nextFrame(connB).require(t, "message")
}

func TestWSLogoutAndDisableDisconnect(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	bob, bobTok := e.createMember(admin, "bob", "Bob")

	connA, _ := e.joinFirst(admin, 1)
	connB, _ := e.joinFirst(bobTok, 2)
	e.expectPresence(connA, 2)

	// --- logout closes that session's WebSocket connection ----------------
	e.wantStatus(e.post("/api/v1/auth/logout", bobTok, nil), http.StatusNoContent)
	expectClosed(t, connB, testFrameTimeout)
	if got := onlineUsernames(e.expectPresence(connA, 1)); got != "admin" {
		t.Fatalf("presence after logout: %q", got)
	}
	e.wantError(e.get("/api/v1/me", bobTok), http.StatusUnauthorized, "unauthorized")
	// The admin's connection is unaffected.
	e.sendWS(connA, map[string]any{"type": "ping"})
	e.nextFrame(connA).require(t, "pong")

	// --- disabling a user closes their connection and revokes peers --------
	bobTok2 := e.login("bob", testMemberPassword)
	peerResp := e.wantStatus(e.post("/api/v1/vpn/peers", bobTok2, map[string]any{"publicKey": wgKey(7), "label": "laptop"}), http.StatusCreated)
	var peer Peer
	peerResp.decode(t, &peer)
	connB2, _ := e.joinFirst(bobTok2, 2)
	e.expectPresence(connA, 2)

	e.wantStatus(e.post("/api/v1/admin/users/"+bob.ID+"/disable", admin, nil), http.StatusOK)
	expectClosed(t, connB2, testFrameTimeout)
	if got := onlineUsernames(e.expectPresence(connA, 1)); got != "admin" {
		t.Fatalf("presence after disable: %q", got)
	}
	// Sessions gone...
	e.wantError(e.get("/api/v1/me", bobTok2), http.StatusUnauthorized, "unauthorized")
	e.wantError(e.loginResult("bob", testMemberPassword), http.StatusForbidden, "account_disabled")
	// ...and the peer is revoked.
	list := e.wantStatus(e.get("/api/v1/admin/vpn/peers", admin), http.StatusOK)
	var peers adminPeerListResponse
	list.decode(t, &peers)
	found := false
	for _, p := range peers.Peers {
		if p.ID == peer.ID {
			found = true
			if !p.Revoked || p.Enabled || p.Username != "bob" {
				t.Fatalf("peer should be revoked by account disable: %+v", p)
			}
		}
	}
	if !found {
		t.Fatalf("disabled user's peer missing from admin list: %s", list.text())
	}
	e.sendWS(connA, map[string]any{"type": "ping"})
	e.nextFrame(connA).require(t, "pong")

	// --- password reset also ends existing sessions and connections --------
	e.wantStatus(e.post("/api/v1/admin/users/"+bob.ID+"/enable", admin, nil), http.StatusOK)
	bobTok3 := e.login("bob", testMemberPassword)
	connB3, _ := e.joinFirst(bobTok3, 2)
	e.expectPresence(connA, 2)

	const newPassword = "Bob-New-Password-2026"
	e.wantStatus(e.post("/api/v1/admin/users/"+bob.ID+"/reset-password", admin, map[string]any{"password": newPassword}), http.StatusNoContent)
	expectClosed(t, connB3, testFrameTimeout)
	if got := onlineUsernames(e.expectPresence(connA, 1)); got != "admin" {
		t.Fatalf("presence after password reset: %q", got)
	}
	e.wantError(e.get("/api/v1/me", bobTok3), http.StatusUnauthorized, "unauthorized")
	e.wantError(e.loginResult("bob", testMemberPassword), http.StatusUnauthorized, "invalid_credentials")
	bobTok4 := e.login("bob", newPassword)

	// Logging out the new session closes its connection too.
	connB4, _ := e.joinFirst(bobTok4, 2)
	e.expectPresence(connA, 2)
	e.wantStatus(e.post("/api/v1/auth/logout", bobTok4, nil), http.StatusNoContent)
	expectClosed(t, connB4, testFrameTimeout)
	e.expectPresence(connA, 1)

	// Untouched by all of the above: admin's own session and connection.
	e.wantStatus(e.get("/api/v1/me", admin), http.StatusOK)
	e.sendWS(connA, map[string]any{"type": "ping"})
	e.nextFrame(connA).require(t, "pong")
}

func TestWSSlowConsumerIsDisconnected(t *testing.T) {
	// Tiny send queue so a non-reading client is evicted quickly and
	// deterministically.
	e := newTestEnv(t, func(c *Config) { c.WSClientSendBuffer = 2 })
	admin := e.adminToken()
	_, bobTok := e.createMember(admin, "bob", "Bob")

	connA, _ := e.joinFirst(admin, 1)
	connB, _ := e.joinFirst(bobTok, 2)
	e.expectPresence(connA, 2)

	// Admin never reads again from this point. Bob keeps reading every frame
	// while sending large messages over HTTP (advancing the clock so bob's
	// own message quota never trips).
	const total = 300
	big := strings.Repeat("x", 1900)
	sawPresenceOne := false
	sawMessage := 0
	for i := 0; i < total; i++ {
		if i > 0 && i%20 == 0 {
			e.clock.Advance(MessageRateWindow + time.Second)
		}
		e.wantStatus(e.postChat(bobTok, "general", big), http.StatusCreated)
		deadline := time.Now().Add(testFrameTimeout)
		for {
			f, err := e.readFrame(connB, time.Until(deadline))
			if err != nil {
				t.Fatalf("bob failed to read frame for message %d: %v", i, err)
			}
			if f.Type == "message" {
				sawMessage++
				break
			}
			if f.Type == "presence" {
				if f.OnlineCount == 1 {
					sawPresenceOne = true
				}
			}
		}
	}
	if sawMessage != total {
		t.Fatalf("bob received %d of %d message broadcasts", sawMessage, total)
	}

	// The slow client must have been disconnected by the server.
	expectClosed(t, connA, 5*time.Second)

	// Bob must eventually observe the presence update with only himself online.
	deadline := time.Now().Add(testFrameTimeout)
	for !sawPresenceOne {
		f, err := e.readFrame(connB, time.Until(deadline))
		if err != nil {
			t.Fatalf("bob never received presence(1) after the slow client was dropped: %v", err)
		}
		if f.Type == "presence" && f.OnlineCount == 1 {
			sawPresenceOne = true
		}
	}

	// Bob's connection survived the whole episode and still works.
	e.sendWS(connB, map[string]any{"type": "ping"})
	e.nextFrameOfType(connB, "pong")
	// Sanity: the hub now tracks exactly one online user.
	if got := e.srv.hub.OnlineCount(); got != 1 {
		t.Fatalf("hub online count after slow client eviction: want 1, got %d", got)
	}
}
