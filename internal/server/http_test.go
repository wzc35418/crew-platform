package server

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestCORS(t *testing.T) {
	e := newTestEnv(t)

	// --- preflight ------------------------------------------------------------
	pre := e.doReq(http.MethodOptions, "/api/v1/me", "", nil, map[string]string{
		"Origin":                         "http://tauri.localhost",
		"Access-Control-Request-Method":  "GET",
		"Access-Control-Request-Headers": "authorization, content-type",
	})
	e.wantStatus(pre, http.StatusNoContent)
	if len(pre.Body) != 0 {
		t.Fatalf("preflight 204 must not carry a body: %q", pre.Body)
	}
	if got := pre.Header.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("preflight ACAO: want *, got %q", got)
	}
	allowHeaders := strings.ToLower(pre.Header.Get("Access-Control-Allow-Headers"))
	for _, want := range []string{"authorization", "content-type"} {
		if !strings.Contains(allowHeaders, want) {
			t.Fatalf("preflight allow-headers missing %q: %q", want, pre.Header.Get("Access-Control-Allow-Headers"))
		}
	}
	allowMethods := pre.Header.Get("Access-Control-Allow-Methods")
	for _, m := range []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"} {
		if !strings.Contains(allowMethods, m) {
			t.Fatalf("preflight allow-methods missing %q: %q", m, allowMethods)
		}
	}
	if pre.Header.Get("Access-Control-Max-Age") == "" {
		t.Fatalf("preflight should set Access-Control-Max-Age")
	}

	// Preflight is answered before routing, for any path.
	for _, p := range []string{"/api/v1/admin/users", "/api/v1/ws", "/some/unknown/path"} {
		r := e.doReq(http.MethodOptions, p, "", nil, map[string]string{"Origin": "https://evil.example"})
		e.wantStatus(r, http.StatusNoContent)
		if r.Header.Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("OPTIONS %s missing ACAO", p)
		}
	}

	// --- actual requests (including login and error responses) ----------------
	lr := e.doReq(http.MethodPost, "/api/v1/auth/login", "", map[string]any{
		"username": testAdminUser, "password": testAdminPassword,
	}, map[string]string{"Origin": "https://anywhere.example"})
	e.wantStatus(lr, http.StatusOK)
	if lr.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("login response missing ACAO *")
	}
	var login loginResponse
	lr.decode(t, &login)

	me := e.doReq(http.MethodGet, "/api/v1/me", login.Token, nil, map[string]string{"Origin": "http://tauri.localhost"})
	e.wantStatus(me, http.StatusOK)
	if me.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("/me response missing ACAO *")
	}
	errResp := e.doReq(http.MethodGet, "/api/v1/me", "", nil, map[string]string{"Origin": "http://tauri.localhost"})
	e.wantError(errResp, http.StatusUnauthorized, "unauthorized")
	if errResp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("401 response missing ACAO *")
	}
	if got := errResp.Header.Get("WWW-Authenticate"); !strings.HasPrefix(got, "Bearer") {
		t.Fatalf("401 should include a Bearer WWW-Authenticate header: %q", got)
	}
	notFound := e.doReq(http.MethodGet, "/api/v1/nope", "", nil, map[string]string{"Origin": "http://tauri.localhost"})
	e.wantError(notFound, http.StatusNotFound, "not_found")
	if notFound.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("404 response missing ACAO *")
	}

	// JSON bodies do not require a Content-Type header from clients.
	raw := e.doReq(http.MethodPost, "/api/v1/auth/login", "", `{"username":"`+testAdminUser+`","password":"`+testAdminPassword+`"}`, nil)
	e.wantStatus(raw, http.StatusOK)
}

func TestAdminCIDRAllowlist(t *testing.T) {
	t.Run("trusted proxy: X-Forwarded-For first address decides", func(t *testing.T) {
		e := newTestEnv(t, func(c *Config) {
			c.AdminAllowCIDRs = []netip.Prefix{mustPrefix(t, "10.0.0.0/8")}
			c.TrustProxy = true
		})
		admin := e.adminToken() // login itself is not admin-gated

		get := func(path, token, xff string) httpResult {
			return e.doReq(http.MethodGet, path, token, nil, map[string]string{"X-Forwarded-For": xff})
		}
		post := func(path, token string, body any, xff string) httpResult {
			return e.doReq(http.MethodPost, path, token, body, map[string]string{"X-Forwarded-For": xff})
		}

		// Allowed sources reach the admin API.
		e.wantStatus(get("/api/v1/admin/users", admin, "10.1.2.3"), http.StatusOK)
		e.wantStatus(get("/api/v1/admin/users", admin, "10.9.9.9, 172.16.0.1"), http.StatusOK)
		e.wantStatus(get("/api/v1/admin/vpn/peers", admin, "10.0.0.1"), http.StatusOK)

		// Disallowed sources get 403 ip_not_allowed with the unified envelope.
		r := e.wantError(get("/api/v1/admin/users", admin, "8.8.8.8"), http.StatusForbidden, "ip_not_allowed")
		e.requireErrorKeys(r)
		e.wantError(get("/api/v1/admin/users", admin, "8.8.8.8, 10.1.2.3"), http.StatusForbidden, "ip_not_allowed") // only the first entry counts
		e.wantError(get("/api/v1/admin/users", "", "8.8.8.8"), http.StatusForbidden, "ip_not_allowed")              // CIDR gate runs before auth
		e.wantError(post("/api/v1/admin/users", admin, map[string]any{
			"username": "eve", "displayName": "Eve", "password": testMemberPassword, "role": "member",
		}, "8.8.8.8"), http.StatusForbidden, "ip_not_allowed")
		e.wantError(get("/api/v1/admin/users", admin, "not-an-ip"), http.StatusForbidden, "ip_not_allowed") // falls back to socket address
		e.wantError(get("/api/v1/admin/users", admin, ""), http.StatusForbidden, "ip_not_allowed")          // socket address 127.0.0.1 is outside 10/8

		// /admin and /admin/ are gated as well; denied requests never see the SPA.
		ok := get("/admin", "", "10.1.2.3")
		e.wantStatus(ok, http.StatusOK)
		if !strings.Contains(ok.text(), `id="login-form"`) {
			t.Fatalf("/admin from an allowed address should serve the SPA")
		}
		e.wantStatus(get("/admin/", "", "10.1.2.3"), http.StatusOK)
		for _, p := range []string{"/admin", "/admin/"} {
			denied := get(p, "", "8.8.8.8")
			e.wantStatus(denied, http.StatusForbidden)
			if strings.Contains(denied.text(), `id="login-form"`) {
				t.Fatalf("denied %s must not serve the SPA", p)
			}
		}

		// Non-admin surfaces stay reachable from every source.
		e.wantStatus(get("/", "", "8.8.8.8"), http.StatusOK)
		e.wantStatus(get("/app.js", "", "8.8.8.8"), http.StatusOK)
		e.wantStatus(get("/healthz", "", "8.8.8.8"), http.StatusOK)
		e.wantStatus(get("/api/v1/me", admin, "8.8.8.8"), http.StatusOK)
		e.wantStatus(get("/api/v1/chat/channels", admin, "8.8.8.8"), http.StatusOK)
		e.wantStatus(get("/api/v1/catalog", admin, "8.8.8.8"), http.StatusOK)

		// A member from an allowed address still fails the role check (403 forbidden).
		// (Admin calls in this environment must come from an allowed address too.)
		created := post("/api/v1/admin/users", admin, map[string]any{
			"username": "bob", "displayName": "Bob", "password": testMemberPassword, "role": "member",
		}, "10.1.2.3")
		e.wantStatus(created, http.StatusCreated)
		bobTok := e.login("bob", testMemberPassword)
		e.wantError(get("/api/v1/admin/users", bobTok, "10.1.2.3"), http.StatusForbidden, "forbidden")
		e.wantStatus(get("/api/v1/admin/users", bobTok, "8.8.8.8"), http.StatusForbidden)
	})

	t.Run("proxy not trusted: X-Forwarded-For is ignored", func(t *testing.T) {
		e := newTestEnv(t, func(c *Config) {
			c.AdminAllowCIDRs = []netip.Prefix{mustPrefix(t, "10.0.0.0/8")}
			c.TrustProxy = false
		})
		admin := e.adminToken()
		r := e.doReq(http.MethodGet, "/api/v1/admin/users", admin, nil, map[string]string{"X-Forwarded-For": "10.1.2.3"})
		e.wantError(r, http.StatusForbidden, "ip_not_allowed")
		r = e.doReq(http.MethodGet, "/admin", "", nil, map[string]string{"X-Forwarded-For": "10.1.2.3"})
		e.wantStatus(r, http.StatusForbidden)
	})

	t.Run("allowlist including loopback permits local requests", func(t *testing.T) {
		e := newTestEnv(t, func(c *Config) {
			c.AdminAllowCIDRs = []netip.Prefix{mustPrefix(t, "127.0.0.0/8"), mustPrefix(t, "::1/128")}
			c.TrustProxy = false
		})
		admin := e.adminToken()
		e.wantStatus(e.get("/api/v1/admin/users", admin), http.StatusOK)
		e.wantStatus(e.get("/admin", ""), http.StatusOK)
		// The socket address is allowed, so a spoofed XFF does not matter.
		e.wantStatus(e.doReq(http.MethodGet, "/api/v1/admin/users", admin, nil, map[string]string{"X-Forwarded-For": "8.8.8.8"}), http.StatusOK)
	})
}

func TestGracefulShutdown(t *testing.T) {
	cfg, _, buf := testConfig(t)
	srv, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer srv.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ln) }()
	base := "http://" + ln.Addr().String()
	client := &http.Client{Timeout: 2 * time.Second}

	// Wait for readiness.
	ready := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(base + "/healthz")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("server did not become ready on %s", base)
	}

	// Login over the real listener.
	body, _ := json.Marshal(map[string]any{"username": testAdminUser, "password": testAdminPassword})
	resp, err := client.Post(base+"/api/v1/auth/login", "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	var lr loginResponse
	_ = json.NewDecoder(resp.Body).Decode(&lr)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || lr.Token == "" {
		t.Fatalf("login over real listener failed: status %d", resp.StatusCode)
	}

	// Open a WebSocket and consume hello + presence.
	wsConn, _, err := websocket.DefaultDialer.Dial(wsEndpoint(base, lr.Token), nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer wsConn.Close()
	e := &testEnv{t: t}
	if f, err := e.readFrame(wsConn, testFrameTimeout); err != nil {
		t.Fatalf("read hello: %v", err)
	} else {
		f.require(t, "hello")
	}
	if f, err := e.readFrame(wsConn, testFrameTimeout); err != nil {
		t.Fatalf("read presence: %v", err)
	} else {
		f.require(t, "presence")
	}

	// Cancel the context: Serve must shut down cleanly and return nil.
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned an error on graceful shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("Serve did not return after context cancellation")
	}

	// The hijacked WebSocket connection is closed by shutdown.
	expectClosed(t, wsConn, 3*time.Second)
	// The listener is closed: new connections are refused.
	if resp, err := client.Get(base + "/healthz"); err == nil {
		resp.Body.Close()
		t.Fatalf("server still accepts HTTP after shutdown")
	}

	logs := buf.String()
	for _, want := range []string{"正在优雅关闭", "crewserver 已停止"} {
		if !strings.Contains(logs, want) {
			t.Fatalf("shutdown logs missing %q:\n%s", want, logs)
		}
	}
	// Closing the server is idempotent.
	if err := srv.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestRunListenError(t *testing.T) {
	cfg, _, _ := testConfig(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	cfg.Listen = ln.Addr().String() // already in use

	srv, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer srv.Close()
	if err := srv.Run(context.Background()); err == nil {
		t.Fatalf("Run on an occupied address should return an error")
	}
}

func TestLogsDoNotLeakSecrets(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	_, bobTok := e.createMember(admin, "bob", "Bob")
	e.wantStatus(e.postChat(bobTok, "general", "hello logs"), http.StatusCreated)
	e.wantStatus(e.post("/api/v1/auth/logout", admin, nil), http.StatusNoContent)

	logs := e.logBuf.String()
	secrets := []string{admin, bobTok, testAdminPassword, testMemberPassword}
	for _, s := range secrets {
		if s != "" && strings.Contains(logs, s) {
			t.Fatalf("secret leaked into logs (matched %q...)", s[:min(len(s), 6)])
		}
	}
	// Startup logs the bootstrap admin without the password when supplied by config.
	if !strings.Contains(logs, "username=admin") || !strings.Contains(logs, "passwordSource=CREW_ADMIN_PASSWORD") {
		t.Fatalf("expected bootstrap log line naming the admin: %s", logs)
	}
	// Structured log lines: time=... level=... msg=...
	if !strings.Contains(logs, "level=INFO") || !strings.Contains(logs, "time=") || !strings.Contains(logs, "msg=") {
		t.Fatalf("logs are not structured text: %s", logs)
	}
}
