package server

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
)

const testServerPubKey = "c2VydmVyLXB1YmxpYy1rZXktZm9yLXRlc3Rpbmc="

// wgKeyBytes returns a deterministic 32-byte value for use as a WireGuard key.
func wgKeyBytes(seed byte) []byte {
	b := make([]byte, 32)
	for i := range b {
		b[i] = seed + byte(i*7)
	}
	return b
}

// wgKey is the standard 44-character padded base64 form.
func wgKey(seed byte) string { return base64.StdEncoding.EncodeToString(wgKeyBytes(seed)) }

// wgKeyRaw is the 43-character unpadded base64 form of the same key.
func wgKeyRaw(seed byte) string { return base64.RawStdEncoding.EncodeToString(wgKeyBytes(seed)) }

func (e *testEnv) postPeer(token, publicKey, label string) httpResult {
	return e.post("/api/v1/vpn/peers", token, map[string]any{"publicKey": publicKey, "label": label})
}

func (e *testEnv) vpnInfo(token string) vpnInfoResponse {
	e.t.Helper()
	r := e.wantStatus(e.get("/api/v1/vpn/info", token), http.StatusOK)
	var out vpnInfoResponse
	r.decode(e.t, &out)
	return out
}

func (e *testEnv) adminPeers(admin string) []AdminPeer {
	e.t.Helper()
	r := e.wantStatus(e.get("/api/v1/admin/vpn/peers", admin), http.StatusOK)
	var out adminPeerListResponse
	r.decode(e.t, &out)
	return out.Peers
}

func TestVPNInfoAndPeerLifecycle(t *testing.T) {
	e := newTestEnv(t, func(c *Config) {
		c.VPNEndpoint = "vpn.test:51820"
		c.VPNServerPublicKey = testServerPubKey
	})
	admin := e.adminToken()

	// --- info with no peers -------------------------------------------------
	rawInfo := e.wantStatus(e.get("/api/v1/vpn/info", admin), http.StatusOK)
	if !strings.Contains(rawInfo.text(), `"peers":[]`) {
		t.Fatalf("vpn/info should serialise an empty peer list as []: %s", rawInfo.text())
	}
	info := e.vpnInfo(admin)
	if !info.Enabled {
		t.Fatalf("vpn/info enabled should be true")
	}
	if info.Server.Endpoint != "vpn.test:51820" || info.Server.PublicKey != testServerPubKey ||
		info.Server.DNS != "10.66.0.1" || info.Server.Subnet != "10.66.0.0/24" || info.Server.ServerAddress != "10.66.0.1" {
		t.Fatalf("unexpected vpn server info: %+v", info.Server)
	}

	// --- create peer with the padded base64 form ---------------------------
	created := e.wantStatus(e.postPeer(admin, wgKey(1), "laptop"), http.StatusCreated)
	var peer Peer
	created.decode(t, &peer)
	if peer.Label != "laptop" || peer.PublicKey != wgKey(1) || peer.AllowedIP != "10.66.0.2" || peer.Address != "10.66.0.2" ||
		!peer.Enabled || peer.Revoked {
		t.Fatalf("unexpected created peer: %+v", peer)
	}
	if _, err := uuid.Parse(peer.ID); err != nil {
		t.Fatalf("peer id is not a UUID: %q", peer.ID)
	}
	if peer.CreatedAt != formatTime(e.clock.Now()) {
		t.Fatalf("peer createdAt: want %q, got %q", formatTime(e.clock.Now()), peer.CreatedAt)
	}
	// Exact user-facing key set: no userId/username leak.
	var rawPeer map[string]any
	created.decode(t, &rawPeer)
	userPeerKeys := []string{"id", "label", "publicKey", "allowedIp", "address", "enabled", "revoked", "createdAt"}
	if len(rawPeer) != len(userPeerKeys) {
		t.Fatalf("peer object keys: %v", rawPeer)
	}
	for _, k := range userPeerKeys {
		if _, ok := rawPeer[k]; !ok {
			t.Fatalf("peer object missing %q: %v", k, rawPeer)
		}
	}

	// --- duplicate key, unpadded form -> 200 idempotent ---------------------
	dup := e.wantStatus(e.postPeer(admin, wgKeyRaw(1), "second label"), http.StatusOK)
	var peerDup Peer
	dup.decode(t, &peerDup)
	if peerDup.ID != peer.ID || peerDup.PublicKey != wgKey(1) || peerDup.AllowedIP != "10.66.0.2" || peerDup.Label != "laptop" {
		t.Fatalf("duplicate submission should return the existing peer unchanged: %+v", peerDup)
	}
	// Padded round trip: unpadded then padded is also idempotent.
	e.wantStatus(e.postPeer(admin, wgKeyRaw(2), "phone"), http.StatusCreated)
	dup2 := e.wantStatus(e.postPeer(admin, wgKey(2), "phone again"), http.StatusOK)
	var peerDup2 Peer
	dup2.decode(t, &peerDup2)
	if peerDup2.AllowedIP != "10.66.0.3" || peerDup2.Label != "phone" {
		t.Fatalf("unexpected idempotent response for unpadded-then-padded key: %+v", peerDup2)
	}

	// --- third peer, then quota ---------------------------------------------
	third := e.wantStatus(e.postPeer(admin, wgKey(3), strings.Repeat("L", 64)), http.StatusCreated)
	var peer3 Peer
	third.decode(t, &peer3)
	if peer3.AllowedIP != "10.66.0.4" || len(peer3.Label) != 64 {
		t.Fatalf("third peer: %+v", peer3)
	}
	e.wantError(e.postPeer(admin, wgKey(4), "fourth"), http.StatusConflict, "too_many_peers")
	// A repeat of an already-registered key still returns it even at the limit.
	e.wantStatus(e.postPeer(admin, wgKeyRaw(1), ""), http.StatusOK)
	// Too-long labels are rejected before the quota check.
	e.wantError(e.postPeer(admin, wgKey(5), strings.Repeat("L", 65)), http.StatusBadRequest, "invalid_label")

	// --- peer list ------------------------------------------------------------
	info = e.vpnInfo(admin)
	if len(info.Peers) != 3 {
		t.Fatalf("vpn/info peers: want 3, got %d", len(info.Peers))
	}
	wantIPs := []string{"10.66.0.2", "10.66.0.3", "10.66.0.4"}
	for i, p := range info.Peers {
		if p.AllowedIP != wantIPs[i] || p.Address != wantIPs[i] || p.Revoked || !p.Enabled {
			t.Fatalf("peer[%d] unexpected: %+v", i, p)
		}
	}

	// --- invalid public keys ---------------------------------------------------
	urlKey := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0xfb}, 32))
	if !strings.ContainsAny(urlKey, "-_") {
		t.Fatalf("test setup: expected base64url characters in %q", urlKey)
	}
	invalidKeys := []string{
		"",
		"   ",
		"not-a-key",
		wgKey(1) + "=",
		wgKey(1) + "==",
		// (the 43-char unpadded form of wgKey(1) is valid and tested elsewhere)
		base64.RawStdEncoding.EncodeToString(make([]byte, 33)), // 44 chars, no padding
		base64.StdEncoding.EncodeToString(make([]byte, 31)),    // 44 chars with "==" -> 31 bytes
		base64.StdEncoding.EncodeToString(make([]byte, 33)),    // 33 bytes
		base64.StdEncoding.EncodeToString(make([]byte, 16)),    // too short
		urlKey, // base64url alphabet instead of standard base64
		wgKey(1)[:40],
		"!" + wgKey(1)[1:],
	}
	for _, k := range invalidKeys {
		r := e.postPeer(admin, k, "bad")
		e.wantError(r, http.StatusBadRequest, "invalid_public_key")
	}
	// Surrounding whitespace is trimmed and accepted (but the key is already registered).
	e.wantStatus(e.postPeer(admin, "  "+wgKeyRaw(1)+"\n", "trimmed"), http.StatusOK)

	// --- config text (exact, with server public key) ---------------------------
	cfgResp := e.wantStatus(e.get("/api/v1/vpn/config?peerId="+peer.ID, admin), http.StatusOK)
	wantConfig := "[Interface]\n" +
		"PrivateKey = REPLACE_WITH_CLIENT_PRIVATE_KEY\n" +
		"Address = 10.66.0.2/32\n" +
		"DNS = 10.66.0.1\n" +
		"\n" +
		"[Peer]\n" +
		"PublicKey = " + testServerPubKey + "\n" +
		"Endpoint = vpn.test:51820\n" +
		"AllowedIPs = 10.66.0.0/24\n" +
		"PersistentKeepalive = 25\n"
	if ct := cfgResp.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Fatalf("vpn config content-type: %q", ct)
	}
	if cfgResp.text() != wantConfig {
		t.Fatalf("vpn config mismatch:\nwant:\n%s\ngot:\n%s", wantConfig, cfgResp.text())
	}
	e.wantError(e.get("/api/v1/vpn/config", admin), http.StatusBadRequest, "invalid_request")
	e.wantError(e.get("/api/v1/vpn/config?peerId="+uuid.NewString(), admin), http.StatusNotFound, "peer_not_found")

	// --- delete (revoke) --------------------------------------------------------
	del := e.wantStatus(e.del("/api/v1/vpn/peers/"+peer.ID, admin), http.StatusNoContent)
	if len(del.Body) != 0 {
		t.Fatalf("204 must not carry a body: %q", del.Body)
	}
	// Revoked: still listed with revoked=true/enabled=false, config gone, delete idempotent.
	info = e.vpnInfo(admin)
	if len(info.Peers) != 3 || info.Peers[0].ID != peer.ID || !info.Peers[0].Revoked || info.Peers[0].Enabled {
		t.Fatalf("revoked peer state: %+v", info.Peers)
	}
	e.wantError(e.get("/api/v1/vpn/config?peerId="+peer.ID, admin), http.StatusNotFound, "peer_not_found")
	e.wantStatus(e.del("/api/v1/vpn/peers/"+peer.ID, admin), http.StatusNoContent)
	e.wantError(e.del("/api/v1/vpn/peers/"+uuid.NewString(), admin), http.StatusNotFound, "peer_not_found")

	// --- freed quota + address never reused -------------------------------------
	// Active peers: k2 (.3), k3 (.4). A new key gets the next never-used address .5.
	fourth := e.wantStatus(e.postPeer(admin, wgKey(4), "fourth"), http.StatusCreated)
	var peer4 Peer
	fourth.decode(t, &peer4)
	if peer4.AllowedIP != "10.66.0.5" {
		t.Fatalf("revoked addresses must not be reused: got %s, want 10.66.0.5", peer4.AllowedIP)
	}
	info = e.vpnInfo(admin)
	if len(info.Peers) != 4 || info.Peers[3].AllowedIP != "10.66.0.5" {
		t.Fatalf("expected 4 peers with the newest at .5: %+v", info.Peers)
	}
	e.wantError(e.postPeer(admin, wgKey(5), "fifth"), http.StatusConflict, "too_many_peers")

	// --- auth required ------------------------------------------------------------
	e.wantError(e.get("/api/v1/vpn/info", ""), http.StatusUnauthorized, "unauthorized")
	e.wantError(e.postPeer("", wgKey(9), "x"), http.StatusUnauthorized, "unauthorized")
	e.wantError(e.del("/api/v1/vpn/peers/"+peer.ID, ""), http.StatusUnauthorized, "unauthorized")
	e.wantError(e.get("/api/v1/vpn/config?peerId="+peer.ID, ""), http.StatusUnauthorized, "unauthorized")
}

func TestVPNConfigWithoutServerPublicKey(t *testing.T) {
	e := newTestEnv(t) // v2 default endpoint 106.54.223.171:51820, empty server key
	admin := e.adminToken()

	created := e.wantStatus(e.postPeer(admin, wgKey(1), "laptop"), http.StatusCreated)
	var peer Peer
	created.decode(t, &peer)

	cfgResp := e.wantStatus(e.get("/api/v1/vpn/config?peerId="+peer.ID, admin), http.StatusOK)
	want := "[Interface]\n" +
		"PrivateKey = REPLACE_WITH_CLIENT_PRIVATE_KEY\n" +
		"Address = 10.66.0.2/32\n" +
		"DNS = 10.66.0.1\n" +
		"\n" +
		"[Peer]\n" +
		"# 服务端未配置公钥（CREW_VPN_SERVER_PUBLIC_KEY），请将下一行替换为管理员提供的服务端公钥\n" +
		"PublicKey = REPLACE_WITH_SERVER_PUBLIC_KEY\n" +
		"Endpoint = 106.54.223.171:51820\n" +
		"AllowedIPs = 10.66.0.0/24\n" +
		"PersistentKeepalive = 25\n"
	if got := cfgResp.text(); got != want {
		t.Fatalf("config without server key mismatch:\nwant:\n%s\ngot:\n%s", want, got)
	}
	// vpn/info reports the empty server public key verbatim and the v2 default endpoint.
	info := e.vpnInfo(admin)
	if info.Server.PublicKey != "" || info.Server.Endpoint != "106.54.223.171:51820" {
		t.Fatalf("unexpected vpn/info server: %+v", info.Server)
	}
}

func TestVPNCrossUserIsolation(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	bob, bobTok := e.createMember(admin, "bob", "Bob")
	carol, carolTok := e.createMember(admin, "carol", "Carol")

	// Bob's first peer gets .2; Carol's gets .3.
	bobPeerResp := e.wantStatus(e.postPeer(bobTok, wgKey(11), "bob laptop"), http.StatusCreated)
	var bobPeer Peer
	bobPeerResp.decode(t, &bobPeer)
	carolPeerResp := e.wantStatus(e.postPeer(carolTok, wgKey(12), "carol pc"), http.StatusCreated)
	var carolPeer Peer
	carolPeerResp.decode(t, &carolPeer)
	if bobPeer.AllowedIP != "10.66.0.2" || carolPeer.AllowedIP != "10.66.0.3" {
		t.Fatalf("allocation across users: bob=%s carol=%s", bobPeer.AllowedIP, carolPeer.AllowedIP)
	}

	// vpn/info only lists the caller's own peers.
	bobInfo := e.vpnInfo(bobTok)
	if len(bobInfo.Peers) != 1 || bobInfo.Peers[0].ID != bobPeer.ID {
		t.Fatalf("bob sees wrong peers: %+v", bobInfo.Peers)
	}
	carolInfo := e.vpnInfo(carolTok)
	if len(carolInfo.Peers) != 1 || carolInfo.Peers[0].ID != carolPeer.ID {
		t.Fatalf("carol sees wrong peers: %+v", carolInfo.Peers)
	}
	if adminInfo := e.vpnInfo(admin); len(adminInfo.Peers) != 0 {
		t.Fatalf("admin should not see other users' peers via vpn/info: %+v", adminInfo.Peers)
	}

	// Other users' peers are reported as 404 for delete and config.
	e.wantError(e.del("/api/v1/vpn/peers/"+bobPeer.ID, carolTok), http.StatusNotFound, "peer_not_found")
	e.wantError(e.del("/api/v1/vpn/peers/"+carolPeer.ID, bobTok), http.StatusNotFound, "peer_not_found")
	e.wantError(e.get("/api/v1/vpn/config?peerId="+bobPeer.ID, carolTok), http.StatusNotFound, "peer_not_found")
	e.wantError(e.get("/api/v1/vpn/config?peerId="+carolPeer.ID, bobTok), http.StatusNotFound, "peer_not_found")
	// The peers are untouched by the failed attempts.
	if bobInfo = e.vpnInfo(bobTok); len(bobInfo.Peers) != 1 || bobInfo.Peers[0].Revoked {
		t.Fatalf("bob's peer was modified by another user: %+v", bobInfo.Peers)
	}

	// Another user cannot register the same active public key.
	e.wantError(e.postPeer(bobTok, wgKey(12), "steal"), http.StatusConflict, "public_key_in_use")

	// Admin list exposes the owner and still works for the owner's own peers.
	peers := e.adminPeers(admin)
	if len(peers) != 2 {
		t.Fatalf("admin peer list: want 2, got %d", len(peers))
	}
	byID := map[string]AdminPeer{}
	for _, p := range peers {
		byID[p.ID] = p
	}
	bp, ok := byID[bobPeer.ID]
	if !ok || bp.UserID != bob.ID || bp.Username != "bob" || bp.Address != "10.66.0.2" || bp.Revoked {
		t.Fatalf("admin view of bob's peer: %+v", bp)
	}
	cp, ok := byID[carolPeer.ID]
	if !ok || cp.UserID != carol.ID || cp.Username != "carol" || cp.Address != "10.66.0.3" {
		t.Fatalf("admin view of carol's peer: %+v", cp)
	}

	// Another user cannot use admin peer endpoints.
	e.wantError(e.get("/api/v1/admin/vpn/peers", bobTok), http.StatusForbidden, "forbidden")
	e.wantError(e.post("/api/v1/admin/vpn/peers/"+bobPeer.ID+"/revoke", bobTok, nil), http.StatusForbidden, "forbidden")
	e.wantError(e.post("/api/v1/admin/vpn/peers/revoke-all", bobTok, nil), http.StatusForbidden, "forbidden")

	// Bob may register his own additional key and read his own config.
	own := e.wantStatus(e.postPeer(bobTok, wgKey(13), "bob phone"), http.StatusCreated)
	var ownPeer Peer
	own.decode(t, &ownPeer)
	if ownPeer.AllowedIP != "10.66.0.4" {
		t.Fatalf("bob's second peer: %+v", ownPeer)
	}
	e.wantStatus(e.get("/api/v1/vpn/config?peerId="+ownPeer.ID, bobTok), http.StatusOK)
}

func TestVPNAdminPeers(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	bob, bobTok := e.createMember(admin, "bob", "Bob")
	carol, carolTok := e.createMember(admin, "carol", "Carol")

	bob1 := e.wantStatus(e.postPeer(bobTok, wgKey(21), "bob-1"), http.StatusCreated)
	var bp1 Peer
	bob1.decode(t, &bp1)
	bob2 := e.wantStatus(e.postPeer(bobTok, wgKey(22), "bob-2"), http.StatusCreated)
	var bp2 Peer
	bob2.decode(t, &bp2)
	carol1 := e.wantStatus(e.postPeer(carolTok, wgKey(23), "carol-1"), http.StatusCreated)
	var cp1 Peer
	carol1.decode(t, &cp1)
	admin1 := e.wantStatus(e.postPeer(admin, wgKey(24), "admin-1"), http.StatusCreated)
	var ap1 Peer
	admin1.decode(t, &ap1)
	if bp1.AllowedIP != "10.66.0.2" || bp2.AllowedIP != "10.66.0.3" || cp1.AllowedIP != "10.66.0.4" || ap1.AllowedIP != "10.66.0.5" {
		t.Fatalf("unexpected address allocation: %s %s %s %s", bp1.AllowedIP, bp2.AllowedIP, cp1.AllowedIP, ap1.AllowedIP)
	}

	// Admin list: everyone's peers with owner info, exact 10 keys.
	list := e.wantStatus(e.get("/api/v1/admin/vpn/peers", admin), http.StatusOK)
	var rawList struct {
		Peers []map[string]any `json:"peers"`
	}
	list.decode(t, &rawList)
	if len(rawList.Peers) != 4 {
		t.Fatalf("admin list len: %d", len(rawList.Peers))
	}
	adminPeerKeys := []string{"id", "label", "publicKey", "allowedIp", "address", "enabled", "revoked", "createdAt", "userId", "username"}
	for _, p := range rawList.Peers {
		if len(p) != len(adminPeerKeys) {
			t.Fatalf("admin peer keys: %v", p)
		}
		for _, k := range adminPeerKeys {
			if _, ok := p[k]; !ok {
				t.Fatalf("admin peer missing %q: %v", k, p)
			}
		}
	}
	peers := e.adminPeers(admin)
	wantOwners := []struct{ userID, username, label string }{
		{bob.ID, "bob", "bob-1"},
		{bob.ID, "bob", "bob-2"},
		{carol.ID, "carol", "carol-1"},
		{e.adminUserID(admin), "admin", "admin-1"},
	}
	for i, w := range wantOwners {
		p := peers[i]
		if p.UserID != w.userID || p.Username != w.username || p.Label != w.label {
			t.Fatalf("admin peer[%d]: want %+v, got %+v", i, w, p)
		}
	}

	// Revoke one peer by id (idempotent); unknown id -> 404.
	rev := e.wantStatus(e.post("/api/v1/admin/vpn/peers/"+bp1.ID+"/revoke", admin, nil), http.StatusOK)
	var revoked AdminPeer
	rev.decode(t, &revoked)
	if revoked.ID != bp1.ID || !revoked.Revoked || revoked.Enabled || revoked.UserID != bob.ID || revoked.Username != "bob" {
		t.Fatalf("unexpected revoke response: %+v", revoked)
	}
	e.wantStatus(e.post("/api/v1/admin/vpn/peers/"+bp1.ID+"/revoke", admin, nil), http.StatusOK)
	e.wantError(e.post("/api/v1/admin/vpn/peers/"+uuid.NewString()+"/revoke", admin, nil), http.StatusNotFound, "peer_not_found")
	// Owner sees the revocation in vpn/info; config is gone.
	if info := e.vpnInfo(bobTok); len(info.Peers) != 2 || !info.Peers[0].Revoked || info.Peers[1].Revoked {
		t.Fatalf("bob's view after admin revoke: %+v", info.Peers)
	}
	e.wantError(e.get("/api/v1/vpn/config?peerId="+bp1.ID, bobTok), http.StatusNotFound, "peer_not_found")

	// Revoke-all for one user: only bob's remaining active peer.
	r := e.wantStatus(e.post("/api/v1/admin/vpn/peers/revoke-all", admin, map[string]any{"userId": bob.ID}), http.StatusOK)
	var ra revokeAllResponse
	r.decode(t, &ra)
	if ra.Revoked != 1 {
		t.Fatalf("revoke-all userId: want revoked=1, got %d (%s)", ra.Revoked, r.text())
	}
	// Repeating is idempotent (0 newly revoked).
	r = e.wantStatus(e.post("/api/v1/admin/vpn/peers/revoke-all", admin, map[string]any{"userId": bob.ID}), http.StatusOK)
	r.decode(t, &ra)
	if ra.Revoked != 0 {
		t.Fatalf("second revoke-all: want revoked=0, got %d", ra.Revoked)
	}
	// An unknown user id revokes nothing and is not an error.
	r = e.wantStatus(e.post("/api/v1/admin/vpn/peers/revoke-all", admin, map[string]any{"userId": uuid.NewString()}), http.StatusOK)
	r.decode(t, &ra)
	if ra.Revoked != 0 {
		t.Fatalf("revoke-all unknown user: want revoked=0, got %d", ra.Revoked)
	}
	// Carol and admin peers are untouched.
	if p := e.adminPeers(admin); p[2].Revoked || p[3].Revoked {
		t.Fatalf("revoke-all for bob touched other users: %+v", p)
	}

	// Bob can register a new peer (quota freed) at the next never-used address.
	bob3 := e.wantStatus(e.postPeer(bobTok, wgKey(25), "bob-3"), http.StatusCreated)
	var bp3 Peer
	bob3.decode(t, &bp3)
	if bp3.AllowedIP != "10.66.0.6" {
		t.Fatalf("new peer address after revocations: want 10.66.0.6, got %s", bp3.AllowedIP)
	}

	// Revoke everything: carol-1, admin-1 and bob-3 are active (3).
	r = e.wantStatus(e.post("/api/v1/admin/vpn/peers/revoke-all", admin, nil), http.StatusOK)
	r.decode(t, &ra)
	if ra.Revoked != 3 {
		t.Fatalf("revoke-all: want 3, got %d (%s)", ra.Revoked, r.text())
	}
	// Empty JSON object body is the same as no body.
	r = e.wantStatus(e.post("/api/v1/admin/vpn/peers/revoke-all", admin, map[string]any{}), http.StatusOK)
	r.decode(t, &ra)
	if ra.Revoked != 0 {
		t.Fatalf("second global revoke-all: want 0, got %d", ra.Revoked)
	}
	for _, p := range e.adminPeers(admin) {
		if !p.Revoked || p.Enabled {
			t.Fatalf("peer should be revoked after global revoke-all: %+v", p)
		}
	}
	// Invalid JSON body -> 400.
	e.wantError(e.post("/api/v1/admin/vpn/peers/revoke-all", admin, "{bad"), http.StatusBadRequest, "invalid_request")

	// Auth: no token 401, member 403.
	e.wantError(e.get("/api/v1/admin/vpn/peers", ""), http.StatusUnauthorized, "unauthorized")
	e.wantError(e.post("/api/v1/admin/vpn/peers/"+bp3.ID+"/revoke", "", nil), http.StatusUnauthorized, "unauthorized")
	e.wantError(e.post("/api/v1/admin/vpn/peers/revoke-all", "", nil), http.StatusUnauthorized, "unauthorized")
	e.wantError(e.get("/api/v1/admin/vpn/peers", bobTok), http.StatusForbidden, "forbidden")
}

func TestVPNDisableUserRevokesPeers(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	bob, bobTok := e.createMember(admin, "bob", "Bob")

	first := e.wantStatus(e.postPeer(bobTok, wgKey(31), "laptop"), http.StatusCreated)
	var p1 Peer
	first.decode(t, &p1)
	second := e.wantStatus(e.postPeer(bobTok, wgKey(32), "pc"), http.StatusCreated)
	var p2 Peer
	second.decode(t, &p2)
	if p1.AllowedIP != "10.66.0.2" || p2.AllowedIP != "10.66.0.3" {
		t.Fatalf("unexpected addresses: %s %s", p1.AllowedIP, p2.AllowedIP)
	}

	// Disabling the user revokes all of their active peers.
	e.wantStatus(e.post("/api/v1/admin/users/"+bob.ID+"/disable", admin, nil), http.StatusOK)
	peers := e.adminPeers(admin)
	if len(peers) != 2 {
		t.Fatalf("admin peers after disable: %d", len(peers))
	}
	for _, p := range peers {
		if p.UserID != bob.ID || !p.Revoked || p.Enabled {
			t.Fatalf("peer should be revoked by disable: %+v", p)
		}
	}
	// The disabled user's token and login are dead.
	e.wantError(e.get("/api/v1/me", bobTok), http.StatusUnauthorized, "unauthorized")
	e.wantError(e.loginResult("bob", testMemberPassword), http.StatusForbidden, "account_disabled")

	// Re-enable: peers stay revoked; a new peer is allowed at the next free address.
	e.wantStatus(e.post("/api/v1/admin/users/"+bob.ID+"/enable", admin, nil), http.StatusOK)
	bobTok = e.login("bob", testMemberPassword)
	info := e.vpnInfo(bobTok)
	if len(info.Peers) != 2 || !info.Peers[0].Revoked || !info.Peers[1].Revoked || info.Peers[0].Enabled || info.Peers[1].Enabled {
		t.Fatalf("revoked peers should remain listed as revoked: %+v", info.Peers)
	}
	e.wantError(e.get("/api/v1/vpn/config?peerId="+p1.ID, bobTok), http.StatusNotFound, "peer_not_found")
	e.wantError(e.get("/api/v1/vpn/config?peerId="+p2.ID, bobTok), http.StatusNotFound, "peer_not_found")

	third := e.wantStatus(e.postPeer(bobTok, wgKey(33), "new pc"), http.StatusCreated)
	var p3 Peer
	third.decode(t, &p3)
	if p3.AllowedIP != "10.66.0.4" {
		t.Fatalf("new peer after enable: want 10.66.0.4, got %s", p3.AllowedIP)
	}
	// Quota counts only active peers: 1 active, 2 more allowed, 4th blocked.
	e.wantStatus(e.postPeer(bobTok, wgKey(34), "tablet"), http.StatusCreated)
	e.wantStatus(e.postPeer(bobTok, wgKey(35), "tv"), http.StatusCreated)
	e.wantError(e.postPeer(bobTok, wgKey(36), "console"), http.StatusConflict, "too_many_peers")
}

func TestVPNSubnetAllocation(t *testing.T) {
	t.Run("/29 has five usable peer addresses", func(t *testing.T) {
		e := newTestEnv(t, func(c *Config) {
			c.VPNSubnet = mustPrefix(t, "10.9.0.0/29")
			c.VPNEndpoint = "vpn.crew.test:51820"
		})
		admin := e.adminToken()
		info := e.vpnInfo(admin)
		if info.Server.Subnet != "10.9.0.0/29" || info.Server.ServerAddress != "10.9.0.1" {
			t.Fatalf("unexpected /29 server info: %+v", info.Server)
		}
		alice, aliceTok := e.createMember(admin, "alice", "Alice")
		bob, bobTok := e.createMember(admin, "bob", "Bob")
		_ = alice
		_ = bob

		// Alice: 3 peers -> .2 .3 .4
		for i, want := range []string{"10.9.0.2", "10.9.0.3", "10.9.0.4"} {
			r := e.wantStatus(e.postPeer(aliceTok, wgKey(byte(40+i)), "a"), http.StatusCreated)
			var p Peer
			r.decode(t, &p)
			if p.AllowedIP != want {
				t.Fatalf("alice peer %d: want %s, got %s", i, want, p.AllowedIP)
			}
		}
		// Alice's 4th is blocked by the per-user quota.
		e.wantError(e.postPeer(aliceTok, wgKey(45), "a4"), http.StatusConflict, "too_many_peers")
		// Bob: 2 peers -> .5 .6, the third fails because the subnet is exhausted.
		for i, want := range []string{"10.9.0.5", "10.9.0.6"} {
			r := e.wantStatus(e.postPeer(bobTok, wgKey(byte(46+i)), "b"), http.StatusCreated)
			var p Peer
			r.decode(t, &p)
			if p.AllowedIP != want {
				t.Fatalf("bob peer %d: want %s, got %s", i, want, p.AllowedIP)
			}
		}
		e.wantError(e.postPeer(bobTok, wgKey(48), "b3"), http.StatusConflict, "subnet_exhausted")
		// Neither the network (.0), server (.1) nor broadcast (.7) address is ever handed out.
		for _, p := range e.adminPeers(admin) {
			if p.Address == "10.9.0.0" || p.Address == "10.9.0.1" || p.Address == "10.9.0.7" {
				t.Fatalf("reserved address handed to a peer: %s", p.Address)
			}
		}
		// Config uses the configured subnet and endpoint.
		peers := e.adminPeers(admin)
		cfg := e.wantStatus(e.get("/api/v1/vpn/config?peerId="+peers[0].ID, aliceTok), http.StatusOK)
		if !strings.Contains(cfg.text(), "Address = 10.9.0.2/32\n") || !strings.Contains(cfg.text(), "AllowedIPs = 10.9.0.0/29\n") ||
			!strings.Contains(cfg.text(), "Endpoint = vpn.crew.test:51820\n") {
			t.Fatalf("unexpected /29 config:\n%s", cfg.text())
		}
	})

	t.Run("/30 has a single peer address", func(t *testing.T) {
		e := newTestEnv(t, func(c *Config) { c.VPNSubnet = mustPrefix(t, "10.20.0.0/30") })
		admin := e.adminToken()
		info := e.vpnInfo(admin)
		if info.Server.Subnet != "10.20.0.0/30" || info.Server.ServerAddress != "10.20.0.1" {
			t.Fatalf("unexpected /30 server info: %+v", info.Server)
		}
		r := e.wantStatus(e.postPeer(admin, wgKey(51), "only"), http.StatusCreated)
		var p Peer
		r.decode(t, &p)
		if p.AllowedIP != "10.20.0.2" {
			t.Fatalf("/30 first peer: %s", p.AllowedIP)
		}
		e.wantError(e.postPeer(admin, wgKey(52), "second"), http.StatusConflict, "subnet_exhausted")
	})

	t.Run("custom DNS and subnet are written to configs", func(t *testing.T) {
		e := newTestEnv(t, func(c *Config) {
			c.VPNSubnet = mustPrefix(t, "172.30.5.0/24")
			c.VPNDNS = "1.1.1.1"
			c.VPNEndpoint = "vpn.crew.test:51820"
			c.VPNServerPublicKey = testServerPubKey
		})
		admin := e.adminToken()
		r := e.wantStatus(e.postPeer(admin, wgKey(53), "x"), http.StatusCreated)
		var p Peer
		r.decode(t, &p)
		if p.AllowedIP != "172.30.5.2" {
			t.Fatalf("custom subnet peer address: %s", p.AllowedIP)
		}
		cfg := e.wantStatus(e.get("/api/v1/vpn/config?peerId="+p.ID, admin), http.StatusOK)
		for _, line := range []string{
			"Address = 172.30.5.2/32\n",
			"DNS = 1.1.1.1\n",
			"PublicKey = " + testServerPubKey + "\n",
			"Endpoint = vpn.crew.test:51820\n",
			"AllowedIPs = 172.30.5.0/24\n",
			"PersistentKeepalive = 25\n",
		} {
			if !strings.Contains(cfg.text(), line) {
				t.Fatalf("config missing %q:\n%s", line, cfg.text())
			}
		}
	})
}
