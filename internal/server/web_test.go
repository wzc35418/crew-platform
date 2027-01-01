package server

import (
	"net/http"
	"strings"
	"testing"
)

func TestWebSPA(t *testing.T) {
	e := newTestEnv(t)

	// --- "/" serves the SPA with the login form ---------------------------
	r := e.wantStatus(e.get("/", ""), http.StatusOK)
	if ct := r.Header.Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("index content-type: %q", ct)
	}
	html := r.text()
	lowerHTML := strings.ToLower(html)
	for _, want := range []string{
		`<form id="login-form"`,
		`id="login-username"`,
		`id="login-password"`,
		`type="password"`,
		`id="login-submit"`,
		"登录",
		`src="/app.js"`,
		`href="/style.css"`,
		`id="chat-panel"`,
		`id="admin-panel"`,
		`id="channel-list"`,
		`id="messages"`,
		`id="online-badge"`,
		`id="logout-btn"`,
		`id="users-tbody"`,
		`id="catalog-form"`,
		`id="catalog-manifest"`,
		`id="vpn-tbody"`,
		`id="channel-create-form"`,
		// v2: public key management in the admin user form / self display name.
		`id="new-user-publickey"`,
		`id="my-display-form"`,
		`id="my-display"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.html missing %q", want)
		}
	}

	// v2: the login footnote/tagline small print is gone; explanations live in
	// data-tip attributes and only appear after a 3-second hover.
	for _, banned := range []string{`class="login-hint"`, `class="login-sub"`, `class="muted card-hint"`, ">私有小队协作平台<"} {
		if strings.Contains(html, banned) {
			t.Fatalf("index.html must no longer contain visible small print %q", banned)
		}
	}
	tipCount := strings.Count(html, "data-tip=")
	if tipCount < 8 {
		t.Fatalf("index.html should carry explanations as data-tip tooltips, found only %d", tipCount)
	}
	for _, want := range []string{
		`data-tip="私有小队协作平台。账号由小队管理员统一创建；如无账号或忘记密码，请联系管理员。"`,
		"data-tip=", // admin panel explanations
		`class="tip-icon"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.html missing tooltip markup %q", want)
		}
	}

	// No registration entry point anywhere in the page.
	for _, banned := range []string{"register", "signup", "sign up", "sign-up", "注册", "创建账号", "自助开户", "邀请码"} {
		if strings.Contains(lowerHTML, banned) {
			t.Fatalf("index.html must not contain registration-related text %q", banned)
		}
	}

	// No inline scripts, inline event handlers or inline styles (CSP friendly).
	if strings.Count(lowerHTML, "<script") != 1 {
		t.Fatalf("index.html should contain exactly one script tag")
	}
	if !strings.Contains(lowerHTML, `<script src="/app.js" defer></script>`) {
		t.Fatalf("index.html must load /app.js as an external deferred script")
	}
	for _, banned := range []string{"<style", " style=", "onclick=", "onerror=", "onload=", "oninput=", "onsubmit=", "onchange=", "javascript:"} {
		if strings.Contains(lowerHTML, banned) {
			t.Fatalf("index.html must not contain %q", banned)
		}
	}

	// --- SPA routes: /admin, /admin/, /index.html, HEAD ---------------------
	for _, p := range []string{"/admin", "/admin/", "/index.html"} {
		rr := e.wantStatus(e.get(p, ""), http.StatusOK)
		if rr.text() != html {
			t.Fatalf("%s should serve the same SPA document", p)
		}
	}
	head := e.req(http.MethodHead, "/", "", nil)
	e.wantStatus(head, http.StatusOK)
	if len(head.Body) != 0 {
		t.Fatalf("HEAD / must not return a body")
	}

	// --- security + cache headers on HTML, JS and CSS ------------------------
	wantHeaders := map[string]string{
		"Cache-Control":               "no-cache",
		"X-Content-Type-Options":      "nosniff",
		"X-Frame-Options":             "DENY",
		"Referrer-Policy":             "no-referrer",
		"Access-Control-Allow-Origin": "*",
	}
	for _, p := range []string{"/", "/admin", "/app.js", "/style.css"} {
		rr := e.wantStatus(e.get(p, ""), http.StatusOK)
		for k, want := range wantHeaders {
			if got := rr.Header.Get(k); got != want {
				t.Fatalf("%s header %s: want %q, got %q", p, k, want, got)
			}
		}
		csp := rr.Header.Get("Content-Security-Policy")
		for _, part := range []string{"default-src 'self'", "script-src 'self'", "style-src 'self'", "object-src 'none'", "base-uri 'none'", "frame-ancestors 'none'"} {
			if !strings.Contains(csp, part) {
				t.Fatalf("%s CSP missing %q: %q", p, part, csp)
			}
		}
	}

	// --- app.js ---------------------------------------------------------------
	js := e.wantStatus(e.get("/app.js", ""), http.StatusOK)
	if ct := js.Header.Get("Content-Type"); ct != "text/javascript; charset=utf-8" {
		t.Fatalf("app.js content-type: %q", ct)
	}
	jsText := js.text()
	lowerJS := strings.ToLower(jsText)
	// No HTML sinks: all dynamic output must go through textContent.
	for _, banned := range []string{"innerhtml", "outerhtml", "insertadjacenthtml", "document.write", "eval(", "new function", "settimeout(\"", "settimeout('"} {
		if strings.Contains(lowerJS, banned) {
			t.Fatalf("app.js must not use %q (XSS risk)", banned)
		}
	}
	for _, banned := range []string{"register", "signup", "注册"} {
		if strings.Contains(lowerJS, banned) {
			t.Fatalf("app.js must not reference registration (%q)", banned)
		}
	}
	for _, want := range []string{
		"textContent",
		"sessionStorage",
		"new WebSocket",
		"replaceChildren",
		"/api/v1/auth/login",
		"/api/v1/auth/logout",
		"/api/v1/me",
		"/api/v1/chat/channels",
		"/api/v1/chat/messages",
		"/api/v1/catalog",
		"/api/v1/admin/users",
		"/api/v1/admin/channels",
		"/api/v1/admin/catalog",
		"/api/v1/admin/vpn/peers",
		"/api/v1/ws",
		"Bearer ",
		"加载更早消息",
		"管理员",
		// v2: 3-second tooltips, public key management and self display name.
		"data-tip",
		"mouseenter",
		"mouseleave",
		"3000",
		"tip-show",
		"已绑定公钥",
		"未绑定",
		"设置公钥",
		"清除公钥",
		"/public-key",
		"PATCH",
	} {
		if !strings.Contains(jsText, want) {
			t.Fatalf("app.js missing expected functionality %q", want)
		}
	}
	// Tooltips must be delayed by exactly 3000 ms on mouseenter.
	if !strings.Contains(jsText, "TOOLTIP_DELAY_MS = 3000") {
		t.Fatalf("app.js tooltip delay constant missing")
	}
	// The token is stored in sessionStorage, not localStorage or cookies.
	if strings.Contains(jsText, "localStorage") {
		t.Fatalf("app.js must not use localStorage for the session token")
	}
	if strings.Contains(jsText, "document.cookie") {
		t.Fatalf("app.js must not use cookies")
	}

	// --- style.css --------------------------------------------------------------
	css := e.wantStatus(e.get("/style.css", ""), http.StatusOK)
	if ct := css.Header.Get("Content-Type"); ct != "text/css; charset=utf-8" {
		t.Fatalf("style.css content-type: %q", ct)
	}
	cssText := css.text()
	for _, want := range []string{"[hidden]", ".login-card", ".messages", ".msg-content", ".admin-panel", ".table", "[data-tip]::after", ".tip-show", ".tip-icon", ".pill-key"} {
		if !strings.Contains(cssText, want) {
			t.Fatalf("style.css missing %q", want)
		}
	}

	// --- unknown paths are JSON 404s, never an SPA fallback ------------------
	for _, p := range []string{"/does-not-exist", "/register", "/signup", "/admin/users", "/administer"} {
		rr := e.wantError(e.get(p, ""), http.StatusNotFound, "not_found")
		e.requireErrorKeys(rr)
	}
	// Healthz is not shadowed by the SPA.
	if got := strings.TrimSpace(e.get("/healthz", "").text()); got != `{"status":"ok"}` {
		t.Fatalf("healthz broken by SPA routes: %q", got)
	}
}
