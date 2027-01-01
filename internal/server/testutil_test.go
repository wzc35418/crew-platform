package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/bcrypt"
)

// Shared test credentials. They satisfy the contract policies (username
// [a-z0-9][a-z0-9._-]{2,31}, password >= 10 characters).
const (
	testAdminUser      = "admin"
	testAdminPassword  = "Admin-Password-2026"
	testMemberPassword = "Member-Pass-2026!"
	testFrameTimeout   = 3 * time.Second
)

// fakeClock is a concurrency-safe injectable clock. All persisted timestamps
// and rate limits go through it, so tests never sleep.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// syncBuffer is a goroutine-safe log sink for tests.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// testConfig builds a self-contained configuration: temp data dir/DB, fake
// clock, captured logs and a cheap bcrypt cost.
func testConfig(t *testing.T) (Config, *fakeClock, *syncBuffer) {
	t.Helper()
	dir := t.TempDir()
	clock := newFakeClock()
	buf := &syncBuffer{}
	cfg := DefaultConfig()
	cfg.Listen = "127.0.0.1:0"
	cfg.DataDir = dir
	cfg.DBPath = filepath.Join(dir, "crew.db")
	cfg.AdminUser = testAdminUser
	cfg.AdminPassword = testAdminPassword
	cfg.Now = clock.Now
	cfg.BcryptCost = bcrypt.MinCost
	cfg.LogWriter = buf
	return cfg, clock, buf
}

type envOption func(*Config)

type testEnv struct {
	t      *testing.T
	srv    *Server
	ts     *httptest.Server
	clock  *fakeClock
	logBuf *syncBuffer
	cfg    Config
}

// newTestEnv starts a real Server on a real SQLite file behind httptest.
func newTestEnv(t *testing.T, opts ...envOption) *testEnv {
	t.Helper()
	cfg, clock, buf := testConfig(t)
	for _, opt := range opts {
		opt(&cfg)
	}
	srv, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	// Cleanups run LIFO: ts.Close (waits for handlers) first, then srv.Close.
	t.Cleanup(func() { _ = srv.Close() })
	t.Cleanup(func() { ts.Close() })
	return &testEnv{t: t, srv: srv, ts: ts, clock: clock, logBuf: buf, cfg: cfg}
}

// ---------------------------------------------------------------------------
// HTTP helpers
// ---------------------------------------------------------------------------

type httpResult struct {
	Status int
	Header http.Header
	Body   []byte
}

func (r httpResult) text() string {
	return string(r.Body)
}

func (r httpResult) String() string {
	return fmt.Sprintf("status=%d body=%s", r.Status, strings.TrimSpace(string(r.Body)))
}

func (r httpResult) decode(t *testing.T, dst any) {
	t.Helper()
	if err := json.Unmarshal(r.Body, dst); err != nil {
		t.Fatalf("响应不是预期的 JSON: %v (body=%s)", err, r.text())
	}
}

func (e *testEnv) doReq(method, path, token string, body any, headers map[string]string) httpResult {
	e.t.Helper()
	var rdr io.Reader
	switch v := body.(type) {
	case nil:
	case string:
		rdr = strings.NewReader(v)
	case []byte:
		rdr = bytes.NewReader(v)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			e.t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.ts.URL+path, rdr)
	if err != nil {
		e.t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := e.ts.Client().Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatalf("read body: %v", err)
	}
	return httpResult{Status: resp.StatusCode, Header: resp.Header.Clone(), Body: data}
}

func (e *testEnv) req(method, path, token string, body any) httpResult {
	return e.doReq(method, path, token, body, nil)
}

func (e *testEnv) get(path, token string) httpResult {
	return e.doReq(http.MethodGet, path, token, nil, nil)
}

func (e *testEnv) post(path, token string, body any) httpResult {
	return e.doReq(http.MethodPost, path, token, body, nil)
}

func (e *testEnv) put(path, token string, body any) httpResult {
	return e.doReq(http.MethodPut, path, token, body, nil)
}

func (e *testEnv) del(path, token string) httpResult {
	return e.doReq(http.MethodDelete, path, token, nil, nil)
}

func (e *testEnv) wantStatus(r httpResult, want int) httpResult {
	e.t.Helper()
	if r.Status != want {
		e.t.Fatalf("unexpected status: want %d, got %s", want, r)
	}
	return r
}

// wantError asserts status + unified error envelope {"error","message"}.
func (e *testEnv) wantError(r httpResult, status int, code string) httpResult {
	e.t.Helper()
	e.wantStatus(r, status)
	var body errorBody
	if err := json.Unmarshal(r.Body, &body); err != nil {
		e.t.Fatalf("错误响应不是 JSON: %v (%s)", err, r.text())
	}
	if body.Error != code {
		e.t.Fatalf("error code: want %q, got %q (%s)", code, body.Error, r.text())
	}
	if strings.TrimSpace(body.Message) == "" {
		e.t.Fatalf("错误响应缺少 message: %s", r.text())
	}
	return r
}

// requireErrorKeys asserts that an error body has exactly the "error" and
// "message" keys (plus optional retryAfterSec), all non-empty strings.
func (e *testEnv) requireErrorKeys(r httpResult) {
	e.t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Body, &m); err != nil {
		e.t.Fatalf("错误响应不是 JSON 对象: %s", r.text())
	}
	for _, k := range []string{"error", "message"} {
		v, ok := m[k]
		if !ok {
			e.t.Fatalf("错误响应缺少 %q 字段: %s", k, r.text())
		}
		s, ok := v.(string)
		if !ok || strings.TrimSpace(s) == "" {
			e.t.Fatalf("错误响应字段 %q 不是非空字符串: %s", k, r.text())
		}
	}
	for k := range m {
		if k != "error" && k != "message" && k != "retryAfterSec" {
			e.t.Fatalf("错误响应包含未知字段 %q: %s", k, r.text())
		}
	}
}

// ---------------------------------------------------------------------------
// Auth helpers
// ---------------------------------------------------------------------------

func (e *testEnv) loginResult(username, password string) httpResult {
	return e.post("/api/v1/auth/login", "", map[string]any{"username": username, "password": password})
}

func (e *testEnv) login(username, password string) string {
	e.t.Helper()
	r := e.wantStatus(e.loginResult(username, password), http.StatusOK)
	var out loginResponse
	r.decode(e.t, &out)
	if out.Token == "" {
		e.t.Fatalf("login returned an empty token: %s", r)
	}
	return out.Token
}

func (e *testEnv) adminToken() string {
	return e.login(testAdminUser, testAdminPassword)
}

func (e *testEnv) createUser(adminTok, username, displayName, role, password string) AdminUser {
	e.t.Helper()
	r := e.post("/api/v1/admin/users", adminTok, map[string]any{
		"username":    username,
		"displayName": displayName,
		"password":    password,
		"role":        role,
	})
	e.wantStatus(r, http.StatusCreated)
	var u AdminUser
	r.decode(e.t, &u)
	return u
}

// createMember creates a member account and returns the account plus a login token.
func (e *testEnv) createMember(adminTok, username, displayName string) (AdminUser, string) {
	e.t.Helper()
	u := e.createUser(adminTok, username, displayName, "member", testMemberPassword)
	tok := e.login(username, testMemberPassword)
	return u, tok
}

// ---------------------------------------------------------------------------
// WebSocket helpers
// ---------------------------------------------------------------------------

func wsEndpoint(base, token string) string {
	u, err := url.Parse(base)
	if err != nil {
		panic(err)
	}
	u.Scheme = "ws"
	u.Path = "/api/v1/ws"
	q := u.Query()
	if token != "" {
		q.Set("token", token)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// dialWS dials the WebSocket endpoint with the token in the query string and
// fails the test on handshake errors.
func (e *testEnv) dialWS(token string) *websocket.Conn {
	e.t.Helper()
	conn, resp, err := websocket.DefaultDialer.Dial(wsEndpoint(e.ts.URL, token), nil)
	if err != nil {
		detail := ""
		if resp != nil {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			detail = fmt.Sprintf(" status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(b)))
		}
		e.t.Fatalf("dial ws: %v%s", err, detail)
	}
	e.t.Cleanup(func() { _ = conn.Close() })
	return conn
}

type testFrame struct {
	Type         string
	Online       []onlineUser
	OnlineCount  int
	Message      *Message
	ErrorCode    string
	ErrorMessage string
	Raw          []byte
}

func decodeTestFrame(t *testing.T, data []byte) testFrame {
	t.Helper()
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("WS 帧不是 JSON 对象: %q", data)
	}
	f := testFrame{Raw: append([]byte(nil), data...)}
	if v, ok := raw["type"]; ok {
		if err := json.Unmarshal(v, &f.Type); err != nil {
			t.Fatalf("WS 帧 type 字段异常: %q", data)
		}
	}
	switch f.Type {
	case "hello", "presence":
		if v, ok := raw["online"]; ok {
			if err := json.Unmarshal(v, &f.Online); err != nil {
				t.Fatalf("WS 帧 online 字段异常: %q", data)
			}
		}
		if v, ok := raw["onlineCount"]; ok {
			if err := json.Unmarshal(v, &f.OnlineCount); err != nil {
				t.Fatalf("WS 帧 onlineCount 字段异常: %q", data)
			}
		}
	case "message":
		if v, ok := raw["message"]; ok {
			var m Message
			if err := json.Unmarshal(v, &m); err != nil {
				t.Fatalf("WS 帧 message 字段异常: %q", data)
			}
			f.Message = &m
		}
	case "error":
		if v, ok := raw["error"]; ok {
			_ = json.Unmarshal(v, &f.ErrorCode)
		}
		if v, ok := raw["message"]; ok {
			_ = json.Unmarshal(v, &f.ErrorMessage)
		}
	}
	return f
}

func (f testFrame) require(t *testing.T, typ string) testFrame {
	t.Helper()
	if f.Type != typ {
		t.Fatalf("期望 %q 帧，实际得到 %q（%s）", typ, f.Type, string(f.Raw))
	}
	return f
}

func (e *testEnv) readFrame(conn *websocket.Conn, timeout time.Duration) (testFrame, error) {
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	_, data, err := conn.ReadMessage()
	if err != nil {
		return testFrame{}, err
	}
	return decodeTestFrame(e.t, data), nil
}

func (e *testEnv) nextFrame(conn *websocket.Conn) testFrame {
	e.t.Helper()
	f, err := e.readFrame(conn, testFrameTimeout)
	if err != nil {
		e.t.Fatalf("读取 WS 帧失败: %v", err)
	}
	return f
}

// nextFrameOfType skips unrelated frames (e.g. presence) until a frame of the
// wanted type arrives.
func (e *testEnv) nextFrameOfType(conn *websocket.Conn, typ string) testFrame {
	e.t.Helper()
	deadline := time.Now().Add(testFrameTimeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			e.t.Fatalf("在 %v 内没有收到 %q 帧", testFrameTimeout, typ)
		}
		f, err := e.readFrame(conn, remaining)
		if err != nil {
			e.t.Fatalf("等待 %q 帧时读取出错: %v", typ, err)
		}
		if f.Type == typ {
			return f
		}
	}
}

func (e *testEnv) sendWS(conn *websocket.Conn, payload any) {
	e.t.Helper()
	_ = conn.SetWriteDeadline(time.Now().Add(testFrameTimeout))
	if err := conn.WriteJSON(payload); err != nil {
		e.t.Fatalf("发送 WS 帧失败: %v", err)
	}
}

// joinFirst dials a token and consumes the hello frame plus the presence frame
// caused by that user coming online. wantCount is the expected online count.
func (e *testEnv) joinFirst(token string, wantCount int) (*websocket.Conn, []onlineUser) {
	e.t.Helper()
	conn := e.dialWS(token)
	hello := e.nextFrame(conn).require(e.t, "hello")
	e.requireOnline(hello, wantCount)
	presence := e.nextFrame(conn).require(e.t, "presence")
	e.requireOnline(presence, wantCount)
	return conn, hello.Online
}

// joinAdditional dials a second connection for an already-online user: only
// the hello frame is sent (the unique online set does not change).
func (e *testEnv) joinAdditional(token string, wantCount int) (*websocket.Conn, []onlineUser) {
	e.t.Helper()
	conn := e.dialWS(token)
	hello := e.nextFrame(conn).require(e.t, "hello")
	e.requireOnline(hello, wantCount)
	return conn, hello.Online
}

func (e *testEnv) requireOnline(f testFrame, wantCount int) {
	e.t.Helper()
	if f.OnlineCount != wantCount {
		e.t.Fatalf("%q 帧 onlineCount: want %d, got %d (%s)", f.Type, wantCount, f.OnlineCount, string(f.Raw))
	}
	if len(f.Online) != wantCount {
		e.t.Fatalf("%q 帧 online 长度: want %d, got %d (%s)", f.Type, wantCount, len(f.Online), string(f.Raw))
	}
}

func onlineUsernames(users []onlineUser) string {
	names := make([]string, len(users))
	for i, u := range users {
		names[i] = u.Username
	}
	return strings.Join(names, ",")
}

// expectPresence reads the next frame and requires it to be a presence frame
// with the given online count; it returns the online list.
func (e *testEnv) expectPresence(conn *websocket.Conn, wantCount int) []onlineUser {
	e.t.Helper()
	f := e.nextFrame(conn).require(e.t, "presence")
	e.requireOnline(f, wantCount)
	return f.Online
}

// expectClosed drains frames until the connection reports an error, failing
// if that does not happen within timeout.
func expectClosed(t *testing.T, conn *websocket.Conn, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		_ = conn.SetReadDeadline(deadline)
		_, _, err := conn.ReadMessage()
		if err == nil {
			continue
		}
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			t.Fatalf("连接在 %v 内没有被关闭", timeout)
		}
		return
	}
}
