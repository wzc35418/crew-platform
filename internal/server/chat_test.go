package server

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func (e *testEnv) postChat(token, channel, content string) httpResult {
	return e.post("/api/v1/chat/messages", token, map[string]any{"channel": channel, "content": content})
}

func TestChatChannelsAndPostValidation(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	adminID := e.adminUserID(admin)
	_, bobTok := e.createMember(admin, "bob", "Bob")

	// --- channel list -----------------------------------------------------
	ch := e.wantStatus(e.get("/api/v1/chat/channels", bobTok), http.StatusOK)
	var list channelsResponse
	ch.decode(t, &list)
	if len(list.Channels) != 1 {
		t.Fatalf("want exactly the default channel, got %s", ch.text())
	}
	got := list.Channels[0]
	if got.ID != "general" || got.Name != "general" || got.Description != "全局频道" {
		t.Fatalf("unexpected default channel: %+v", got)
	}
	// Channel object keys: id/name/description only.
	var raw map[string]any
	ch.decode(t, &raw)
	rawList := raw["channels"].([]any)
	rawCh := rawList[0].(map[string]any)
	if len(rawCh) != 3 {
		t.Fatalf("channel object should have exactly id/name/description keys: %v", rawCh)
	}

	// --- auth required ----------------------------------------------------
	e.wantError(e.get("/api/v1/chat/channels", ""), http.StatusUnauthorized, "unauthorized")
	e.wantError(e.get("/api/v1/chat/messages?channel=general", ""), http.StatusUnauthorized, "unauthorized")
	e.wantError(e.post("/api/v1/chat/messages", "", map[string]any{"channel": "general", "content": "x"}), http.StatusUnauthorized, "unauthorized")

	// --- valid post: trimming, field values, exact keys --------------------
	post := e.wantStatus(e.postChat(admin, "general", "  \n 你好，世界 \t "), http.StatusCreated)
	var msg map[string]any
	post.decode(t, &msg)
	wantKeys := []string{"id", "channelId", "senderId", "senderName", "content", "createdAt"}
	if len(msg) != len(wantKeys) {
		t.Fatalf("Message object keys: %v", msg)
	}
	for _, k := range wantKeys {
		if _, ok := msg[k]; !ok {
			t.Fatalf("Message missing key %q: %v", k, msg)
		}
	}
	if _, err := uuid.Parse(msg["id"].(string)); err != nil {
		t.Fatalf("message id is not a UUID: %v", msg["id"])
	}
	if msg["channelId"] != "general" || msg["senderId"] != adminID || msg["senderName"] != "管理员" || msg["content"] != "你好，世界" {
		t.Fatalf("unexpected message: %s", post.text())
	}
	if msg["createdAt"] != formatTime(e.clock.Now()) {
		t.Fatalf("createdAt: want %q, got %v", formatTime(e.clock.Now()), msg["createdAt"])
	}

	// A member's message uses their display name as senderName.
	memberPost := e.wantStatus(e.postChat(bobTok, "general", "hello from bob"), http.StatusCreated)
	var mm Message
	memberPost.decode(t, &mm)
	if mm.SenderName != "Bob" || mm.SenderID == adminID || mm.ChannelID != "general" {
		t.Fatalf("unexpected member message: %+v", mm)
	}

	// Content is stored and returned as plain text, never interpreted or escaped.
	rawHTML := `<script>alert("x")</script> & <b>bold</b> "quoted"`
	htmlPost := e.wantStatus(e.postChat(bobTok, "general", rawHTML), http.StatusCreated)
	var hm Message
	htmlPost.decode(t, &hm)
	if hm.Content != rawHTML {
		t.Fatalf("content altered: %q", hm.Content)
	}
	// The JSON envelope stays valid while the decoded content is verbatim.
	if !strings.Contains(htmlPost.text(), `"content":`) {
		t.Fatalf("unexpected message response: %s", htmlPost.text())
	}

	// --- content validation ------------------------------------------------
	for _, bad := range []string{"", "   ", "\n\t \r\n", strings.Repeat("a", ChatMaxLength+1), strings.Repeat("测", ChatMaxLength+1)} {
		r := e.postChat(bobTok, "general", bad)
		e.wantError(r, http.StatusBadRequest, "invalid_content")
		e.requireErrorKeys(r)
	}
	// Boundaries: exactly 2000 ASCII and exactly 2000 multi-byte characters.
	ascii := strings.Repeat("a", ChatMaxLength)
	e.wantStatus(e.postChat(bobTok, "general", ascii), http.StatusCreated)
	cjk := strings.Repeat("测", ChatMaxLength)
	cjkPost := e.wantStatus(e.postChat(bobTok, "general", cjk), http.StatusCreated)
	var cjkMsg Message
	cjkPost.decode(t, &cjkMsg)
	if runeLen(cjkMsg.Content) != ChatMaxLength {
		t.Fatalf("expected %d runes, got %d", ChatMaxLength, runeLen(cjkMsg.Content))
	}

	// --- channel validation -------------------------------------------------
	for _, chName := range []string{"", "no-such-channel", "GENERAL", " nope "} {
		r := e.postChat(bobTok, chName, "hi")
		e.wantError(r, http.StatusNotFound, "channel_not_found")
	}
	// Missing channel field behaves like an unknown channel.
	e.wantError(e.post("/api/v1/chat/messages", bobTok, map[string]any{"content": "hi"}), http.StatusNotFound, "channel_not_found")
	// Unknown channel takes precedence over an empty content check only in the
	// sense that both are 4xx; verify error codes explicitly.
	e.wantError(e.postChat(bobTok, "nope", ""), http.StatusNotFound, "channel_not_found")

	// --- JSON body validation ------------------------------------------------
	e.wantError(e.post("/api/v1/chat/messages", bobTok, "{oops"), http.StatusBadRequest, "invalid_request")
	e.wantError(e.post("/api/v1/chat/messages", bobTok, map[string]any{"channel": 5, "content": "x"}), http.StatusBadRequest, "invalid_request")
	e.wantError(e.post("/api/v1/chat/messages", bobTok, map[string]any{"channel": "general", "content": 5}), http.StatusBadRequest, "invalid_request")
	e.wantError(e.post("/api/v1/chat/messages", bobTok, ""), http.StatusBadRequest, "invalid_request")

	// --- history returns ascending order -----------------------------------
	hist := e.wantStatus(e.get("/api/v1/chat/messages?channel=general", bobTok), http.StatusOK)
	var page messagesResponse
	hist.decode(t, &page)
	if len(page.Messages) != 5 || page.HasMore {
		t.Fatalf("want 5 messages and hasMore=false, got %d / %v", len(page.Messages), page.HasMore)
	}
	wantContents := []string{"你好，世界", "hello from bob", rawHTML, ascii, cjk}
	for i, want := range wantContents {
		if page.Messages[i].Content != want {
			t.Fatalf("history[%d] content mismatch: want %q, got %q", i, want, page.Messages[i].Content)
		}
	}
}

func TestMessagePagination(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()

	// 12 messages one second apart: m01 (oldest) .. m12 (newest).
	for i := 1; i <= 12; i++ {
		e.clock.Advance(time.Second)
		id := "m" + twoDigits(i)
		e.wantStatus(e.postChat(admin, "general", id), http.StatusCreated)
	}

	type page struct {
		Messages []Message `json:"messages"`
		HasMore  bool      `json:"hasMore"`
	}
	getPage := func(path string) page {
		t.Helper()
		r := e.wantStatus(e.get(path, admin), http.StatusOK)
		var p page
		r.decode(t, &p)
		return p
	}
	contents := func(p page) string {
		out := make([]string, len(p.Messages))
		for i, m := range p.Messages {
			out[i] = m.Content
		}
		return strings.Join(out, ",")
	}
	firstID := func(p page) string { return p.Messages[0].ID }

	// Newest page (limit 5): m08..m12 ascending, hasMore true.
	p1 := getPage("/api/v1/chat/messages?channel=general&limit=5")
	if got := contents(p1); got != "m08,m09,m10,m11,m12" || !p1.HasMore {
		t.Fatalf("page1: %q hasMore=%v", got, p1.HasMore)
	}
	// Older page before m08.
	p2 := getPage("/api/v1/chat/messages?channel=general&limit=5&before=" + firstID(p1))
	if got := contents(p2); got != "m03,m04,m05,m06,m07" || !p2.HasMore {
		t.Fatalf("page2: %q hasMore=%v", got, p2.HasMore)
	}
	// Oldest page.
	p3 := getPage("/api/v1/chat/messages?channel=general&limit=5&before=" + firstID(p2))
	if got := contents(p3); got != "m01,m02" || p3.HasMore {
		t.Fatalf("page3: %q hasMore=%v", got, p3.HasMore)
	}
	// Before the oldest message: empty array, no more.
	p4 := getPage("/api/v1/chat/messages?channel=general&limit=5&before=" + firstID(p3))
	if got := contents(p4); got != "" || p4.HasMore {
		t.Fatalf("page4: %q hasMore=%v", got, p4.HasMore)
	}
	rawEmpty := e.wantStatus(e.get("/api/v1/chat/messages?channel=general&limit=5&before="+firstID(p3), admin), http.StatusOK)
	if !strings.Contains(rawEmpty.text(), `"messages":[]`) {
		t.Fatalf("empty page must serialize messages as []: %s", rawEmpty.text())
	}
	// Default limit (50) returns everything, oldest first.
	all := getPage("/api/v1/chat/messages?channel=general")
	if len(all.Messages) != 12 || all.HasMore {
		t.Fatalf("default page: len=%d hasMore=%v", len(all.Messages), all.HasMore)
	}
	for i, m := range all.Messages {
		if m.Content != "m"+twoDigits(i+1) {
			t.Fatalf("default page order[%d]: %q", i, m.Content)
		}
		if m.CreatedAt != formatTime(e.clock.Now().Add(-time.Duration(11-i)*time.Second)) {
			t.Fatalf("unexpected createdAt for %s: %s", m.Content, m.CreatedAt)
		}
	}
	// limit=1 walks the whole history backwards without gaps or duplicates.
	var walked []string
	before := ""
	for {
		path := "/api/v1/chat/messages?channel=general&limit=1"
		if before != "" {
			path += "&before=" + before
		}
		p := getPage(path)
		if len(p.Messages) == 0 {
			if p.HasMore {
				t.Fatalf("empty page must not report hasMore")
			}
			break
		}
		if len(p.Messages) != 1 {
			t.Fatalf("limit=1 returned %d messages", len(p.Messages))
		}
		walked = append(walked, p.Messages[0].Content)
		before = p.Messages[0].ID
		if !p.HasMore {
			break
		}
	}
	if len(walked) != 12 {
		t.Fatalf("limit=1 walk covered %d messages: %v", len(walked), walked)
	}
	for i, c := range walked {
		if want := "m" + twoDigits(12-i); c != want {
			t.Fatalf("walk[%d]: want %q, got %q", i, want, c)
		}
	}

	// --- same-second messages are ordered by insertion (rowid) -------------
	e.wantStatus(e.post("/api/v1/admin/channels", admin, map[string]any{"id": "same", "name": "same"}), http.StatusCreated)
	for i := 1; i <= 5; i++ {
		e.wantStatus(e.postChat(admin, "same", "s"+twoDigits(i)), http.StatusCreated)
	}
	sp1 := getPage("/api/v1/chat/messages?channel=same&limit=2")
	if got := contents(sp1); got != "s04,s05" || !sp1.HasMore {
		t.Fatalf("same-time page1: %q hasMore=%v", got, sp1.HasMore)
	}
	sp2 := getPage("/api/v1/chat/messages?channel=same&limit=2&before=" + firstID(sp1))
	if got := contents(sp2); got != "s02,s03" || !sp2.HasMore {
		t.Fatalf("same-time page2: %q hasMore=%v", got, sp2.HasMore)
	}
	sp3 := getPage("/api/v1/chat/messages?channel=same&limit=2&before=" + firstID(sp2))
	if got := contents(sp3); got != "s01" || sp3.HasMore {
		t.Fatalf("same-time page3: %q hasMore=%v", got, sp3.HasMore)
	}

	// --- channel isolation ---------------------------------------------------
	raid := getPage("/api/v1/chat/messages?channel=general&limit=100")
	if len(raid.Messages) != 12 {
		t.Fatalf("general should still hold exactly 12 messages, got %d", len(raid.Messages))
	}

	// --- invalid parameters --------------------------------------------------
	for _, limit := range []string{"0", "-1", "101", "abc", "1.5"} {
		e.wantError(e.get("/api/v1/chat/messages?channel=general&limit="+limit, admin), http.StatusBadRequest, "invalid_limit")
	}
	// Surrounding whitespace is trimmed and therefore accepted.
	e.wantStatus(e.get("/api/v1/chat/messages?channel=general&limit=%205%20", admin), http.StatusOK)
	for _, q := range []string{
		"/api/v1/chat/messages?channel=general&before=" + uuid.NewString(),
		"/api/v1/chat/messages?channel=same&before=" + firstID(p1), // message exists, but in another channel
		"/api/v1/chat/messages?channel=general&before=not-a-uuid",
	} {
		e.wantError(e.get(q, admin), http.StatusBadRequest, "invalid_before")
	}
	e.wantError(e.get("/api/v1/chat/messages?channel=missing", admin), http.StatusNotFound, "channel_not_found")
	e.wantError(e.get("/api/v1/chat/messages", admin), http.StatusNotFound, "channel_not_found")
	e.wantError(e.get("/api/v1/chat/messages?channel=general", ""), http.StatusUnauthorized, "unauthorized")
}

func TestMessageRateLimit(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	_, bobTok := e.createMember(admin, "bob", "Bob")
	_, carolTok := e.createMember(admin, "carol", "Carol")

	// 30 messages within one minute are accepted.
	for i := 1; i <= MessageRateLimit; i++ {
		e.wantStatus(e.postChat(bobTok, "general", "msg "+twoDigits(i)), http.StatusCreated)
	}
	// 31st is rejected with 429 + retryAfterSec + Retry-After.
	r := e.wantError(e.postChat(bobTok, "general", "one too many"), http.StatusTooManyRequests, "rate_limited")
	e.requireErrorKeys(r)
	var body errorBody
	r.decode(t, &body)
	if body.RetryAfterSec != 60 {
		t.Fatalf("retryAfterSec: want 60, got %d", body.RetryAfterSec)
	}
	if got := r.Header.Get("Retry-After"); got != "60" {
		t.Fatalf("Retry-After: want 60, got %q", got)
	}
	// Other users have their own quota.
	e.wantStatus(e.postChat(admin, "general", "admin message"), http.StatusCreated)

	// Halfway through the window: still limited, 30s left.
	e.clock.Advance(30 * time.Second)
	r = e.wantError(e.postChat(bobTok, "general", "still limited"), http.StatusTooManyRequests, "rate_limited")
	r.decode(t, &body)
	if body.RetryAfterSec != 30 {
		t.Fatalf("retryAfterSec after 30s: want 30, got %d", body.RetryAfterSec)
	}
	// After the window slides past the oldest message, bob can send again.
	e.clock.Advance(31 * time.Second)
	e.wantStatus(e.postChat(bobTok, "general", "allowed again"), http.StatusCreated)

	// Invalid messages never consume quota: 30 rejected posts, then 30 accepted.
	for i := 0; i < MessageRateLimit; i++ {
		e.wantError(e.postChat(carolTok, "general", "   "), http.StatusBadRequest, "invalid_content")
	}
	for i := 0; i < MessageRateLimit; i++ {
		e.wantStatus(e.postChat(carolTok, "general", "carol "+twoDigits(i+1)), http.StatusCreated)
	}
	e.wantError(e.postChat(carolTok, "general", "carol overflow"), http.StatusTooManyRequests, "rate_limited")
}

func TestMessageRateLimitSharedWithWebSocket(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	_, daveTok := e.createMember(admin, "dave", "Dave")

	// 29 HTTP messages.
	for i := 0; i < MessageRateLimit-1; i++ {
		e.wantStatus(e.postChat(daveTok, "general", "http "+twoDigits(i+1)), http.StatusCreated)
	}
	// Connect, then send the 30th message over WebSocket.
	conn, _ := e.joinFirst(daveTok, 1)
	e.sendWS(conn, map[string]any{"type": "chat", "channel": "general", "content": "ws 30th"})
	frame := e.nextFrameOfType(conn, "message")
	if frame.Message == nil || frame.Message.Content != "ws 30th" || frame.Message.SenderName != "Dave" {
		t.Fatalf("unexpected WS message broadcast: %s", string(frame.Raw))
	}
	// HTTP POST is now over quota...
	e.wantError(e.postChat(daveTok, "general", "http 31st"), http.StatusTooManyRequests, "rate_limited")
	// ...and so is WebSocket chat (shared quota), with an error frame.
	e.sendWS(conn, map[string]any{"type": "chat", "channel": "general", "content": "ws 31st"})
	errFrame := e.nextFrameOfType(conn, "error")
	if errFrame.ErrorCode != "rate_limited" || errFrame.ErrorMessage == "" {
		t.Fatalf("expected rate_limited error frame, got %s", string(errFrame.Raw))
	}
	if !strings.Contains(string(errFrame.Raw), `"retryAfterSec":60`) {
		t.Fatalf("rate limited error frame should carry retryAfterSec: %s", string(errFrame.Raw))
	}
	// After the window, both paths work again.
	e.clock.Advance(61 * time.Second)
	e.sendWS(conn, map[string]any{"type": "chat", "channel": "general", "content": "ws after window"})
	frame = e.nextFrameOfType(conn, "message")
	if frame.Message == nil || frame.Message.Content != "ws after window" {
		t.Fatalf("unexpected frame after window: %s", string(frame.Raw))
	}
	e.wantStatus(e.postChat(daveTok, "general", "http after window"), http.StatusCreated)
}

func twoDigits(i int) string {
	if i < 10 {
		return "0" + string(rune('0'+i))
	}
	return string(rune('0'+i/10)) + string(rune('0'+i%10))
}
