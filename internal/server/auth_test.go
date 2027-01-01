package server

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestInMemoryDatabase exercises the single-connection ":memory:" pool path:
// transactions, post-commit reads and multi-step VPN allocation must not
// deadlock when the pool has exactly one connection.
func TestInMemoryDatabase(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.DBPath = ":memory:" })
	admin := e.adminToken()
	_, bobTok := e.createMember(admin, "bob", "Bob")

	// Chat + catalog + VPN lifecycle on the memory database.
	e.wantStatus(e.postChat(admin, "general", "hello memory db"), http.StatusCreated)
	e.wantStatus(e.post("/api/v1/admin/catalog", admin, map[string]any{"slug": "mem-game", "title": "Memory Game"}), http.StatusCreated)
	peer := e.wantStatus(e.postPeer(bobTok, wgKey(91), "mem-laptop"), http.StatusCreated)
	var p Peer
	peer.decode(t, &p)
	if p.AllowedIP != "10.66.0.2" {
		t.Fatalf("memory db peer address: %s", p.AllowedIP)
	}
	// Duplicate (post-commit read path) and revoke (post-commit read path).
	dup := e.wantStatus(e.postPeer(bobTok, wgKeyRaw(91), "mem-laptop"), http.StatusOK)
	var dp Peer
	dup.decode(t, &dp)
	if dp.ID != p.ID {
		t.Fatalf("duplicate peer id mismatch on memory db")
	}
	e.wantStatus(e.del("/api/v1/vpn/peers/"+p.ID, bobTok), http.StatusNoContent)
	// Disable (multi-statement transaction) then the 404 paths.
	bob, _ := e.srv.store.getUserByUsername("bob")
	e.wantStatus(e.post("/api/v1/admin/users/"+bob.ID+"/disable", admin, nil), http.StatusOK)
	e.wantError(e.get("/api/v1/me", bobTok), http.StatusUnauthorized, "unauthorized")
}

// TestSQLitePragmasAndSchema verifies the storage contract: WAL journal mode,
// enforced foreign keys and the six tables/columns from docs/CONTRACT.md 2.4.
func TestSQLitePragmasAndSchema(t *testing.T) {
	e := newTestEnv(t)

	var mode string
	if err := e.srv.store.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if strings.ToLower(mode) != "wal" {
		t.Fatalf("journal_mode: want wal, got %q", mode)
	}
	var fk int
	if err := e.srv.store.db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("foreign_keys: want 1, got %d (err=%v)", fk, err)
	}

	// Foreign keys are actually enforced on our pooled connections.
	if _, err := e.srv.store.db.Exec(`INSERT INTO messages(id, channel_id, sender_id, content, created_at) VALUES('x','no-such-channel','no-such-user','x','2026-01-01T00:00:00Z')`); err == nil {
		t.Fatalf("foreign key constraint on messages was not enforced")
	}
	if _, err := e.srv.store.db.Exec(`INSERT INTO sessions(token_hash, user_id, created_at, expires_at) VALUES('t','no-such-user','x','y')`); err == nil {
		t.Fatalf("foreign key constraint on sessions was not enforced")
	}

	wantTables := map[string][]string{
		"users":        {"id", "username", "display_name", "password_hash", "role", "disabled", "created_at", "last_login_at"},
		"sessions":     {"token_hash", "user_id", "created_at", "expires_at"},
		"channels":     {"id", "name", "description", "created_at"},
		"messages":     {"id", "channel_id", "sender_id", "content", "created_at", "deleted_at"},
		"game_catalog": {"slug", "title", "description", "latest_version", "manifest_json", "package_sha256", "distribution_note", "updated_at"},
		"vpn_peers":    {"id", "user_id", "public_key", "allowed_ip", "label", "enabled", "created_at", "revoked_at"},
	}
	for table, wantCols := range wantTables {
		rows, err := e.srv.store.db.Query(`PRAGMA table_info(` + table + `)`)
		if err != nil {
			t.Fatalf("table_info(%s): %v", table, err)
		}
		got := map[string]bool{}
		for rows.Next() {
			var cid int
			var name, ctype string
			var notNull, pk int
			var dflt sql.NullString
			if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
				rows.Close()
				t.Fatalf("table_info scan(%s): %v", table, err)
			}
			got[name] = true
		}
		rows.Close()
		for _, col := range wantCols {
			if !got[col] {
				t.Fatalf("table %s missing column %q (have %v)", table, col, got)
			}
		}
	}

	// The schema CHECK constraint rejects roles other than admin/member.
	if _, err := e.srv.store.db.Exec(`INSERT INTO users(id, username, display_name, password_hash, role, created_at) VALUES('u1','badrole','Bad','x','owner','2026-01-01T00:00:00Z')`); err == nil {
		t.Fatalf("users.role CHECK constraint was not enforced")
	}
}

func TestHealthz(t *testing.T) {
	e := newTestEnv(t)
	r := e.wantStatus(e.get("/healthz", ""), http.StatusOK)
	if got := strings.TrimSpace(r.text()); got != `{"status":"ok"}` {
		t.Fatalf("healthz body: want {\"status\":\"ok\"}, got %q", got)
	}
	if ct := r.Header.Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("healthz content-type: %q", ct)
	}
	// Healthz is CORS-enabled like every other response.
	if got := r.Header.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("healthz Access-Control-Allow-Origin: %q", got)
	}
	// HEAD works without a body.
	h := e.req(http.MethodHead, "/healthz", "", nil)
	e.wantStatus(h, http.StatusOK)
	if len(h.Body) != 0 {
		t.Fatalf("HEAD /healthz returned a body: %q", h.Body)
	}
	// Wrong method -> JSON 405 with Allow.
	e.wantError(e.post("/healthz", "", nil), http.StatusMethodNotAllowed, "method_not_allowed")
}

func TestBootstrapAdminLoginAndSession(t *testing.T) {
	e := newTestEnv(t)

	r := e.wantStatus(e.loginResult(testAdminUser, testAdminPassword), http.StatusOK)
	var lr struct {
		Token     string         `json:"token"`
		ExpiresAt string         `json:"expiresAt"`
		User      map[string]any `json:"user"`
	}
	r.decode(t, &lr)

	// Opaque token: 32 random bytes, base64url without padding (43 chars).
	if len(lr.Token) != 43 {
		t.Fatalf("token length: want 43, got %d", len(lr.Token))
	}
	raw, err := base64.RawURLEncoding.DecodeString(lr.Token)
	if err != nil || len(raw) != 32 {
		t.Fatalf("token is not 32 bytes of base64url: err=%v len=%d", err, len(raw))
	}

	// 30 day expiry, UTC RFC3339 with Z.
	wantExpires := formatTime(e.clock.Now().Add(SessionTTL))
	if lr.ExpiresAt != wantExpires {
		t.Fatalf("expiresAt: want %q, got %q", wantExpires, lr.ExpiresAt)
	}
	if !strings.HasSuffix(lr.ExpiresAt, "Z") {
		t.Fatalf("expiresAt must be UTC with Z suffix: %q", lr.ExpiresAt)
	}

	// Login user object has exactly id/username/displayName/role.
	if len(lr.User) != 4 {
		t.Fatalf("login user object keys: %v", lr.User)
	}
	for _, k := range []string{"id", "username", "displayName", "role"} {
		if _, ok := lr.User[k]; !ok {
			t.Fatalf("login user object missing %q: %v", k, lr.User)
		}
	}
	if lr.User["username"] != testAdminUser || lr.User["role"] != "admin" || lr.User["displayName"] != "管理员" {
		t.Fatalf("unexpected bootstrap admin user: %v", lr.User)
	}
	if _, err := uuid.Parse(lr.User["id"].(string)); err != nil {
		t.Fatalf("user id is not a UUID: %v", lr.User["id"])
	}

	// The database stores only sha256(token), never the token itself.
	var storedHash string
	if err := e.srv.store.db.QueryRow(`SELECT token_hash FROM sessions`).Scan(&storedHash); err != nil {
		t.Fatalf("query sessions: %v", err)
	}
	if storedHash != hashToken(lr.Token) {
		t.Fatalf("stored token hash mismatch")
	}
	if storedHash == lr.Token || strings.Contains(storedHash, lr.Token) {
		t.Fatalf("raw token must not be stored in the database")
	}
	// Raw token must not appear in the SQLite file either.
	for _, suffix := range []string{"", "-wal", "-shm"} {
		data, err := os.ReadFile(e.cfg.DBPath + suffix)
		if err == nil && strings.Contains(string(data), lr.Token) {
			t.Fatalf("raw token found in database file %s", e.cfg.DBPath+suffix)
		}
	}
	if strings.Contains(e.logBuf.String(), lr.Token) {
		t.Fatalf("raw token leaked into logs")
	}

	// The login response user object keeps the original 4 fields (v2 contract:
	// old clients rely on it); /me adds publicKey.
	if len(lr.User) != 4 {
		t.Fatalf("login user object must stay 4 fields: %v", lr.User)
	}
	// GET /api/v1/me returns the v2 5-field user object.
	me := e.wantStatus(e.get("/api/v1/me", lr.Token), http.StatusOK)
	var meUser map[string]any
	me.decode(t, &meUser)
	if len(meUser) != 5 || meUser["id"] != lr.User["id"] || meUser["username"] != testAdminUser || meUser["role"] != "admin" || meUser["displayName"] != lr.User["displayName"] {
		t.Fatalf("unexpected /me body: %s", me.text())
	}
	if pk, ok := meUser["publicKey"]; !ok || pk != "" {
		t.Fatalf("/me must include publicKey: \"\" when unset: %s", me.text())
	}

	// GET /api/v1/meta returns the contract constants.
	meta := e.wantStatus(e.get("/api/v1/meta", lr.Token), http.StatusOK)
	var metaBody map[string]any
	meta.decode(t, &metaBody)
	if metaBody["serverVersion"] != ServerVersion || metaBody["gbeRelease"] != GBERelease || metaBody["chatMaxLength"] != float64(ChatMaxLength) {
		t.Fatalf("unexpected meta body: %s", meta.text())
	}
	features, ok := metaBody["features"].([]any)
	if !ok || len(features) != 3 || features[0] != "chat" || features[1] != "catalog" || features[2] != "vpn" {
		t.Fatalf("unexpected meta features: %s", meta.text())
	}

	// Case-insensitive "bearer" scheme and surrounding whitespace are accepted.
	alt := e.doReq(http.MethodGet, "/api/v1/me", "", nil, map[string]string{"Authorization": "bearer   " + lr.Token + "  "})
	e.wantStatus(alt, http.StatusOK)

	// Invalid credentials: 401 invalid_credentials with the unified envelope.
	e.wantError(e.loginResult(testAdminUser, "wrong-password-123"), http.StatusUnauthorized, "invalid_credentials")
	e.wantError(e.loginResult("nobody", "whatever-pass-1"), http.StatusUnauthorized, "invalid_credentials")
	e.wantError(e.post("/api/v1/auth/login", "", "{not json"), http.StatusBadRequest, "invalid_request")
	empty := e.wantError(e.post("/api/v1/auth/login", "", map[string]any{"username": "", "password": ""}), http.StatusUnauthorized, "invalid_credentials")
	e.requireErrorKeys(empty)

	// Missing / malformed Authorization headers.
	for _, hdr := range []map[string]string{
		nil,
		{"Authorization": "Basic dXNlcjpwYXNz"},
		{"Authorization": "Bearer"},
		{"Authorization": "Bearer not-a-real-token"},
	} {
		e.wantStatus(e.doReq(http.MethodGet, "/api/v1/me", "", nil, hdr), http.StatusUnauthorized)
	}
	e.wantError(e.get("/api/v1/me", ""), http.StatusUnauthorized, "unauthorized")
	e.wantError(e.get("/api/v1/meta", ""), http.StatusUnauthorized, "unauthorized")
	e.wantError(e.get("/api/v1/chat/channels", "bogus-token"), http.StatusUnauthorized, "unauthorized")

	// Logout deletes only the current session -> 204, no body; token dies.
	out := e.wantStatus(e.post("/api/v1/auth/logout", lr.Token, nil), http.StatusNoContent)
	if len(out.Body) != 0 {
		t.Fatalf("204 must not carry a body, got %q", out.Body)
	}
	e.wantError(e.get("/api/v1/me", lr.Token), http.StatusUnauthorized, "unauthorized")
	e.wantError(e.post("/api/v1/auth/logout", lr.Token, nil), http.StatusUnauthorized, "unauthorized")
	var remaining int
	if err := e.srv.store.db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("sessions after logout: count=%d err=%v", remaining, err)
	}

	// Logout ends only the session it was called with.
	tok1 := e.login(testAdminUser, testAdminPassword)
	tok2 := e.login(testAdminUser, testAdminPassword)
	if tok1 == tok2 {
		t.Fatalf("two logins produced the same token")
	}
	e.wantStatus(e.post("/api/v1/auth/logout", tok1, nil), http.StatusNoContent)
	e.wantStatus(e.get("/api/v1/me", tok2), http.StatusOK)
	e.wantStatus(e.get("/api/v1/me", tok1), http.StatusUnauthorized)
	// Password is never logged.
	if strings.Contains(e.logBuf.String(), testAdminPassword) {
		t.Fatalf("admin password leaked into logs")
	}
}

func TestDisabledAccountLoginForbidden(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()

	u, userTok := e.createMember(admin, "alice", "Alice")

	// Correct password on a disabled account -> 403 account_disabled.
	e.wantStatus(e.post("/api/v1/admin/users/"+u.ID+"/disable", admin, nil), http.StatusOK)
	dis := e.wantError(e.loginResult("alice", testMemberPassword), http.StatusForbidden, "account_disabled")
	e.requireErrorKeys(dis)
	// Wrong password stays 401 (no account-state oracle without credentials).
	e.wantError(e.loginResult("alice", "Wrong-Password-2026"), http.StatusUnauthorized, "invalid_credentials")
	// The old session was deleted when the account was disabled.
	e.wantError(e.get("/api/v1/me", userTok), http.StatusUnauthorized, "unauthorized")

	// Re-enabling restores login.
	e.wantStatus(e.post("/api/v1/admin/users/"+u.ID+"/enable", admin, nil), http.StatusOK)
	fresh := e.login("alice", testMemberPassword)
	e.wantStatus(e.get("/api/v1/me", fresh), http.StatusOK)
}

func TestSessionExpiry(t *testing.T) {
	e := newTestEnv(t)
	tok := e.adminToken()
	e.wantStatus(e.get("/api/v1/me", tok), http.StatusOK)

	// One second before expiry the session is still valid.
	e.clock.Advance(SessionTTL - time.Second)
	e.wantStatus(e.get("/api/v1/me", tok), http.StatusOK)

	// At/after expiry the session is rejected and removed.
	e.clock.Advance(2 * time.Second)
	e.wantError(e.get("/api/v1/me", tok), http.StatusUnauthorized, "unauthorized")
	var n int
	if err := e.srv.store.db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("expired session should be deleted: count=%d err=%v", n, err)
	}
}

func TestLoginRateLimit(t *testing.T) {
	e := newTestEnv(t)
	const bad = "definitely-wrong-password"

	for i := 1; i <= LoginMaxFailures; i++ {
		e.wantError(e.loginResult(testAdminUser, bad), http.StatusUnauthorized, "invalid_credentials")
	}

	// 6th attempt: even the correct password is rejected with 429.
	r := e.wantError(e.loginResult(testAdminUser, testAdminPassword), http.StatusTooManyRequests, "rate_limited")
	e.requireErrorKeys(r)
	var body errorBody
	r.decode(t, &body)
	if body.RetryAfterSec != 300 {
		t.Fatalf("retryAfterSec: want 300, got %d", body.RetryAfterSec)
	}
	if got := r.Header.Get("Retry-After"); got != "300" {
		t.Fatalf("Retry-After header: want 300, got %q", got)
	}

	// 299 seconds later: still locked, 1 second left.
	e.clock.Advance(299 * time.Second)
	r = e.wantError(e.loginResult(testAdminUser, testAdminPassword), http.StatusTooManyRequests, "rate_limited")
	r.decode(t, &body)
	if body.RetryAfterSec != 1 {
		t.Fatalf("retryAfterSec after 299s: want 1, got %d", body.RetryAfterSec)
	}

	// The lock expires after 5 minutes: correct password works again.
	e.clock.Advance(1 * time.Second)
	e.wantStatus(e.loginResult(testAdminUser, testAdminPassword), http.StatusOK)

	// A successful login resets the failure counter.
	for i := 0; i < LoginMaxFailures-1; i++ {
		e.wantError(e.loginResult(testAdminUser, bad), http.StatusUnauthorized, "invalid_credentials")
	}
	e.wantStatus(e.loginResult(testAdminUser, testAdminPassword), http.StatusOK)
	for i := 0; i < LoginMaxFailures-1; i++ {
		e.wantError(e.loginResult(testAdminUser, bad), http.StatusUnauthorized, "invalid_credentials")
	}
	e.wantStatus(e.loginResult(testAdminUser, testAdminPassword), http.StatusOK)

	// Failures older than the 10 minute window are forgotten.
	for i := 0; i < LoginMaxFailures-1; i++ {
		e.wantError(e.loginResult(testAdminUser, bad), http.StatusUnauthorized, "invalid_credentials")
	}
	e.clock.Advance(LoginFailureWindow + time.Minute)
	e.wantError(e.loginResult(testAdminUser, bad), http.StatusUnauthorized, "invalid_credentials")
	e.wantStatus(e.loginResult(testAdminUser, testAdminPassword), http.StatusOK)
}

func TestLoginRateLimitKeys(t *testing.T) {
	t.Run("different usernames have separate buckets", func(t *testing.T) {
		e := newTestEnv(t)
		for i := 0; i < LoginMaxFailures; i++ {
			e.wantError(e.loginResult("ghost-user", "wrong-password-1"), http.StatusUnauthorized, "invalid_credentials")
		}
		e.wantError(e.loginResult("ghost-user", "wrong-password-1"), http.StatusTooManyRequests, "rate_limited")
		// The admin bucket is untouched.
		e.wantStatus(e.loginResult(testAdminUser, testAdminPassword), http.StatusOK)
	})

	t.Run("X-Forwarded-For ignored when proxy is not trusted", func(t *testing.T) {
		e := newTestEnv(t)
		for i := 0; i < LoginMaxFailures; i++ {
			r := e.doReq(http.MethodPost, "/api/v1/auth/login", "", map[string]any{"username": testAdminUser, "password": "wrong-password-1"},
				map[string]string{"X-Forwarded-For": "203.0.113.10"})
			e.wantError(r, http.StatusUnauthorized, "invalid_credentials")
		}
		// A different spoofed address must not bypass the lock.
		r := e.doReq(http.MethodPost, "/api/v1/auth/login", "", map[string]any{"username": testAdminUser, "password": testAdminPassword},
			map[string]string{"X-Forwarded-For": "203.0.113.99"})
		e.wantError(r, http.StatusTooManyRequests, "rate_limited")
	})

	t.Run("X-Forwarded-For separates buckets when proxy is trusted", func(t *testing.T) {
		e := newTestEnv(t, func(c *Config) { c.TrustProxy = true })
		for i := 0; i < LoginMaxFailures; i++ {
			r := e.doReq(http.MethodPost, "/api/v1/auth/login", "", map[string]any{"username": testAdminUser, "password": "wrong-password-1"},
				map[string]string{"X-Forwarded-For": "203.0.113.10, 10.0.0.1"})
			e.wantError(r, http.StatusUnauthorized, "invalid_credentials")
		}
		locked := e.doReq(http.MethodPost, "/api/v1/auth/login", "", map[string]any{"username": testAdminUser, "password": testAdminPassword},
			map[string]string{"X-Forwarded-For": "203.0.113.10"})
		e.wantError(locked, http.StatusTooManyRequests, "rate_limited")
		// Another client address (the first XFF entry) is unaffected.
		other := e.doReq(http.MethodPost, "/api/v1/auth/login", "", map[string]any{"username": testAdminUser, "password": testAdminPassword},
			map[string]string{"X-Forwarded-For": "203.0.113.20, 10.0.0.1"})
		e.wantStatus(other, http.StatusOK)
	})

	t.Run("disabled account with correct password does not count as failure", func(t *testing.T) {
		e := newTestEnv(t)
		admin := e.adminToken()
		u := e.createUser(admin, "carol", "Carol", "member", testMemberPassword)
		e.wantStatus(e.post("/api/v1/admin/users/"+u.ID+"/disable", admin, nil), http.StatusOK)
		for i := 0; i < LoginMaxFailures+2; i++ {
			e.wantError(e.loginResult("carol", testMemberPassword), http.StatusForbidden, "account_disabled")
		}
		e.wantStatus(e.post("/api/v1/admin/users/"+u.ID+"/enable", admin, nil), http.StatusOK)
		e.wantStatus(e.loginResult("carol", testMemberPassword), http.StatusOK)
	})
}

func TestNoRegistrationEndpoints(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()

	payload := map[string]any{"username": "intruder", "password": "Intruder-Pass-2026", "displayName": "Intruder"}
	paths := []string{
		"/register", "/signup", "/sign-up", "/api/v1/register", "/api/v1/signup",
		"/api/v1/auth/register", "/api/v1/auth/signup", "/api/v1/users/register", "/auth/register",
	}
	for _, p := range paths {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut} {
			var r httpResult
			if method == http.MethodGet {
				r = e.get(p, "")
			} else {
				r = e.req(method, p, "", payload)
			}
			e.wantError(r, http.StatusNotFound, "not_found")
			e.requireErrorKeys(r)
		}
	}

	// No user was created by any of the attempts: only the bootstrap admin exists.
	users := e.wantStatus(e.get("/api/v1/admin/users", admin), http.StatusOK)
	var list adminUserListResponse
	users.decode(t, &list)
	if len(list.Users) != 1 || list.Users[0].Username != testAdminUser {
		t.Fatalf("registration attempts must not create users: %+v", list.Users)
	}
	e.wantError(e.loginResult("intruder", "Intruder-Pass-2026"), http.StatusUnauthorized, "invalid_credentials")
}

func TestBootstrapOptions(t *testing.T) {
	t.Run("random password printed exactly once", func(t *testing.T) {
		cfg, _, buf := testConfig(t)
		cfg.AdminPassword = ""
		srv, err := New(cfg)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		logs := buf.String()
		re := regexp.MustCompile(`password=([A-Za-z0-9_-]+)`)
		m := re.FindStringSubmatch(logs)
		if m == nil {
			t.Fatalf("generated bootstrap password not found in startup log: %s", logs)
		}
		pw := m[1]
		if len(pw) < 16 {
			t.Fatalf("generated password is too short: %d chars", len(pw))
		}
		if strings.Count(logs, pw) != 1 {
			t.Fatalf("generated password must appear exactly once in logs, found %d times", strings.Count(logs, pw))
		}
		if !strings.Contains(logs, "username=admin") {
			t.Fatalf("startup log should name the bootstrap admin: %s", logs)
		}

		ts := httptest.NewServer(srv.Handler())
		postLogin := func(base string) int {
			body, _ := json.Marshal(map[string]any{"username": "admin", "password": pw})
			resp, err := ts.Client().Post(base+"/api/v1/auth/login", "application/json", strings.NewReader(string(body)))
			if err != nil {
				t.Fatalf("login: %v", err)
			}
			defer resp.Body.Close()
			_, _ = io.ReadAll(resp.Body)
			return resp.StatusCode
		}
		if status := postLogin(ts.URL); status != http.StatusOK {
			t.Fatalf("login with generated password failed: status %d", status)
		}
		ts.Close()
		if err := srv.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}

		// Restart on the same database: no new bootstrap, no second print.
		cfg2 := cfg
		buf2 := &syncBuffer{}
		cfg2.LogWriter = buf2
		srv2, err := New(cfg2)
		if err != nil {
			t.Fatalf("restart New: %v", err)
		}
		defer srv2.Close()
		if strings.Contains(buf2.String(), "password=") || strings.Contains(buf2.String(), "引导管理员") {
			t.Fatalf("bootstrap must not run again when users exist: %s", buf2.String())
		}
		n, err := srv2.store.countUsers()
		if err != nil || n != 1 {
			t.Fatalf("users after restart: n=%d err=%v", n, err)
		}
		ts2 := httptest.NewServer(srv2.Handler())
		defer ts2.Close()
		if status := postLogin(ts2.URL); status != http.StatusOK {
			t.Fatalf("login after restart: status %d", status)
		}
	})

	t.Run("CREW_ADMIN_USER is honoured", func(t *testing.T) {
		e := newTestEnv(t, func(c *Config) { c.AdminUser = "boss"; c.AdminPassword = "Boss-Password-2026" })
		e.wantStatus(e.loginResult("boss", "Boss-Password-2026"), http.StatusOK)
		e.wantError(e.loginResult("admin", "Boss-Password-2026"), http.StatusUnauthorized, "invalid_credentials")
	})

	t.Run("invalid bootstrap username fails startup", func(t *testing.T) {
		cfg, _, _ := testConfig(t)
		cfg.AdminUser = "Bad Name"
		if _, err := New(cfg); err == nil {
			t.Fatalf("expected New to reject an invalid CREW_ADMIN_USER")
		}
	})

	t.Run("oversized bootstrap password fails startup", func(t *testing.T) {
		cfg, _, _ := testConfig(t)
		cfg.AdminPassword = strings.Repeat("x", 73)
		if _, err := New(cfg); err == nil {
			t.Fatalf("expected New to reject a bootstrap password longer than 72 bytes")
		}
	})

	t.Run("bootstrap username with env password is not logged", func(t *testing.T) {
		e := newTestEnv(t)
		logs := e.logBuf.String()
		if strings.Contains(logs, testAdminPassword) {
			t.Fatalf("bootstrap password must not be logged when supplied via config: %s", logs)
		}
		if !strings.Contains(logs, "username=admin") {
			t.Fatalf("expected a bootstrap log line: %s", logs)
		}
	})
}

func TestLoadConfig(t *testing.T) {
	env := map[string]string{}
	cfg, err := LoadConfig(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("LoadConfig defaults: %v", err)
	}
	// v2: default listen port is 18080 (8080 is often taken by llama.cpp).
	if cfg.Listen != "127.0.0.1:18080" || cfg.DBPath != filepath.Join("data", "crew.db") || cfg.DataDir != "data" {
		t.Fatalf("unexpected listen/db defaults: %+v", cfg)
	}
	if cfg.AdminUser != "admin" || cfg.AdminPassword != "" {
		t.Fatalf("unexpected admin defaults: %+v", cfg)
	}
	if cfg.TrustProxy || len(cfg.AdminAllowCIDRs) != 0 {
		t.Fatalf("unexpected proxy/cidr defaults: %+v", cfg)
	}
	// v2: default VPN endpoint points at the operator's server; WG auto sync
	// is off by default with wg0 and /etc/wireguard/wg0.conf.
	if cfg.VPNEndpoint != "106.54.223.171:51820" || cfg.VPNSubnet.String() != "10.66.0.0/24" || cfg.VPNDNS != "10.66.0.1" || cfg.VPNServerPublicKey != "" {
		t.Fatalf("unexpected vpn defaults: %+v", cfg)
	}
	if cfg.WGAutoSync || cfg.WGInterface != "wg0" || cfg.WGConfig != "/etc/wireguard/wg0.conf" {
		t.Fatalf("unexpected WG defaults: %+v", cfg)
	}
	// v3: sync mode defaults to auto (service on Windows, wg elsewhere) and no
	// explicit wireguard.exe override is set.
	if cfg.WGSyncMode != "auto" || cfg.WGWireGuardExe != "" {
		t.Fatalf("unexpected WG v3 defaults: %+v", cfg)
	}

	env = map[string]string{
		EnvListen:          "0.0.0.0:9000",
		EnvDataDir:         filepath.Join("custom-data"),
		EnvAdminUser:       "chief",
		EnvAdminPassword:   "Env-Password-2026",
		EnvAdminAllowCIDRs: "10.0.0.0/8, 192.168.1.0/24 ,,",
		EnvTrustProxy:      "true",
		EnvVPNEndpoint:     "vpn.test:51820",
		EnvVPNServerPublic: "SERVER_KEY",
		EnvVPNSubnet:       "10.99.0.0/16",
		EnvVPNDNS:          "1.1.1.1",
		EnvLogLevel:        "debug",
		EnvWGAutoSync:      "true",
		EnvWGInterface:     "wg9",
		EnvWGConfig:        "/tmp/wg9.conf",
		EnvWGSyncMode:      " Service ",
		EnvWGWireGuardExe:  `C:\wg\wireguard.exe`,
	}
	cfg, err = LoadConfig(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("LoadConfig overrides: %v", err)
	}
	if cfg.Listen != "0.0.0.0:9000" || cfg.DBPath != filepath.Join("custom-data", "crew.db") || cfg.DataDir != "custom-data" {
		t.Fatalf("listen/db overrides not applied: %+v", cfg)
	}
	if cfg.AdminUser != "chief" || cfg.AdminPassword != "Env-Password-2026" || !cfg.TrustProxy {
		t.Fatalf("admin/proxy overrides not applied: %+v", cfg)
	}
	if len(cfg.AdminAllowCIDRs) != 2 || cfg.AdminAllowCIDRs[0].String() != "10.0.0.0/8" || cfg.AdminAllowCIDRs[1].String() != "192.168.1.0/24" {
		t.Fatalf("cidr overrides not applied: %+v", cfg.AdminAllowCIDRs)
	}
	if cfg.VPNEndpoint != "vpn.test:51820" || cfg.VPNServerPublicKey != "SERVER_KEY" || cfg.VPNSubnet.String() != "10.99.0.0/16" || cfg.VPNDNS != "1.1.1.1" {
		t.Fatalf("vpn overrides not applied: %+v", cfg)
	}
	if cfg.LogLevel != -4 {
		t.Fatalf("log level override not applied: %v", cfg.LogLevel)
	}
	if !cfg.WGAutoSync || cfg.WGInterface != "wg9" || cfg.WGConfig != "/tmp/wg9.conf" {
		t.Fatalf("WG overrides not applied: %+v", cfg)
	}
	// v3: CREW_WG_SYNC_MODE is trimmed/lower-cased and validated; the explicit
	// wireguard.exe path is kept verbatim (trimmed).
	if cfg.WGSyncMode != "service" || cfg.WGWireGuardExe != `C:\wg\wireguard.exe` {
		t.Fatalf("WG v3 overrides not applied: %+v", cfg)
	}

	// A custom interface derives the default config path from it; an explicit
	// CREW_WG_CONFIG still wins.
	env[EnvWGConfig] = ""
	cfg, err = LoadConfig(func(k string) string { return env[k] })
	if err != nil || cfg.WGConfig != "/etc/wireguard/wg9.conf" {
		t.Fatalf("derived WG config path: cfg=%+v err=%v", cfg.WGConfig, err)
	}
	if _, err := LoadConfig(func(k string) string { return map[string]string{EnvWGAutoSync: "sometimes"}[k] }); err == nil {
		t.Fatalf("invalid CREW_WG_AUTO_SYNC should fail")
	}
	// Invalid sync modes fail; empty means auto; wg and auto are accepted.
	for _, bad := range []string{"bogus", "windows", "wg-quick"} {
		if _, err := LoadConfig(func(k string) string { return map[string]string{EnvWGSyncMode: bad}[k] }); err == nil {
			t.Fatalf("invalid CREW_WG_SYNC_MODE %q should fail", bad)
		}
	}
	for in, want := range map[string]string{"": "auto", "auto": "auto", "AUTO": "auto", "wg": "wg", "WG": "wg", "service": "service", "Service": "service"} {
		cfg, err := LoadConfig(func(k string) string { return map[string]string{EnvWGSyncMode: in}[k] })
		if err != nil || cfg.WGSyncMode != want {
			t.Fatalf("CREW_WG_SYNC_MODE %q: want %q, got %q (err=%v)", in, want, cfg.WGSyncMode, err)
		}
	}
	// normalizeConfig rejects an invalid mode supplied programmatically too.
	if bad, _, _ := testConfig(t); true {
		bad.WGSyncMode = "bogus"
		if _, err := New(bad); err == nil {
			t.Fatalf("New should reject an invalid WGSyncMode")
		}
	}

	// CREW_DB wins over CREW_DATA_DIR.
	env[EnvDB] = filepath.Join("explicit", "x.db")
	cfg, err = LoadConfig(func(k string) string { return env[k] })
	if err != nil || cfg.DBPath != filepath.Join("explicit", "x.db") {
		t.Fatalf("CREW_DB override: cfg=%+v err=%v", cfg.DBPath, err)
	}

	// Invalid values are rejected.
	bad := []map[string]string{
		{EnvAdminAllowCIDRs: "not-a-cidr"},
		{EnvAdminAllowCIDRs: "10.0.0.0/33"},
		{EnvTrustProxy: "maybe"},
		{EnvVPNSubnet: "nope"},
		{EnvLogLevel: "verbose"},
	}
	for i, b := range bad {
		if _, err := LoadConfig(func(k string) string { return b[k] }); err == nil {
			t.Fatalf("bad config case %d should fail: %v", i, b)
		}
	}

	// IPv6 / too-small subnets are rejected when building the server.
	for _, subnet := range []string{"fd00::/64", "10.0.0.0/31", "10.0.0.0/32"} {
		cfg, _, _ := testConfig(t)
		cfg.VPNSubnet = mustPrefix(t, subnet)
		if _, err := New(cfg); err == nil {
			t.Fatalf("New should reject VPN subnet %s", subnet)
		}
	}
	// Host bits in the subnet are masked.
	cfg, _, _ = testConfig(t)
	cfg.VPNSubnet = mustPrefix(t, "10.66.0.5/24")
	srv, err := New(cfg)
	if err != nil {
		t.Fatalf("New with host bits: %v", err)
	}
	defer srv.Close()
	if got := srv.cfg.VPNSubnet.String(); got != "10.66.0.0/24" {
		t.Fatalf("subnet not masked: %s", got)
	}
	if got := ipv4ToString(srv.vpnServerAddr); got != "10.66.0.1" {
		t.Fatalf("server address: %s", got)
	}
}

func TestErrorEnvelopeAndAllowHeader(t *testing.T) {
	e := newTestEnv(t)

	// Unknown routes: JSON 404.
	for _, p := range []string{"/api/v1/nope", "/api/v1/catalog/a/b", "/api", "/api/v1/chat/messages/extra"} {
		r := e.wantError(e.get(p, ""), http.StatusNotFound, "not_found")
		e.requireErrorKeys(r)
	}

	// Wrong method: JSON 405 + Allow header.
	cases := []struct {
		method, path, token string
		wantAllow           string
	}{
		{http.MethodGet, "/api/v1/auth/login", "", "POST"},
		{http.MethodGet, "/api/v1/auth/logout", "", "POST"},
		{http.MethodGet, "/api/v1/auth/key/challenge", "", "POST"},
		{http.MethodGet, "/api/v1/auth/key/login", "", "POST"},
		{http.MethodPost, "/api/v1/me", "", "GET, PATCH"},
		{http.MethodPut, "/api/v1/me", "", "GET, PATCH"},
		{http.MethodGet, "/api/v1/me/public-key", "", "PUT"},
		{http.MethodPost, "/api/v1/me/public-key", "", "PUT"},
		{http.MethodGet, "/api/v1/admin/users/some-id/public-key", "", "POST"},
		{http.MethodPost, "/api/v1/catalog", "", "GET"},
		{http.MethodPut, "/api/v1/catalog/demo", "", "GET"},
		{http.MethodGet, "/api/v1/vpn/peers", "", "POST"},
		{http.MethodDelete, "/api/v1/admin/catalog", "", "POST"},
		{http.MethodGet, "/api/v1/admin/vpn/peers/revoke-all", "", "POST"},
		{http.MethodDelete, "/api/v1/admin/vpn/peers/revoke-all", "", "POST"},
	}
	for _, c := range cases {
		r := e.req(c.method, c.path, c.token, nil)
		e.wantError(r, http.StatusMethodNotAllowed, "method_not_allowed")
		e.requireErrorKeys(r)
		if got := r.Header.Get("Allow"); got != c.wantAllow {
			t.Fatalf("%s %s Allow: want %q, got %q", c.method, c.path, c.wantAllow, got)
		}
	}

	// 405 happens before auth (the route exists, the method does not).
	e.wantStatus(e.req(http.MethodPost, "/api/v1/catalog", "", nil), http.StatusMethodNotAllowed)
	// But a wrong method on an unknown admin sub-path is still 404.
	e.wantError(e.get("/api/v1/admin/unknown", ""), http.StatusNotFound, "not_found")
}

func mustPrefix(t *testing.T, s string) netip.Prefix {
	t.Helper()
	p, err := netip.ParsePrefix(s)
	if err != nil {
		t.Fatalf("parse prefix %q: %v", s, err)
	}
	return p
}

func TestPasswordNotInDatabase(t *testing.T) {
	e := newTestEnv(t)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		data, err := os.ReadFile(e.cfg.DBPath + suffix)
		if err == nil && strings.Contains(string(data), testAdminPassword) {
			t.Fatalf("plaintext password found in database file %s", e.cfg.DBPath+suffix)
		}
	}
}
