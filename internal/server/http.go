package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// apiErr is an error that maps directly to an HTTP JSON error response.
type apiErr struct {
	Status  int
	Code    string
	Message string
	// RetryAfterSec, when > 0, is included in the body and the Retry-After header.
	RetryAfterSec int
}

func (e *apiErr) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func newAPIErr(status int, code, message string) *apiErr {
	return &apiErr{Status: status, Code: code, Message: message}
}

// Predefined errors shared by handlers.
var (
	errUnauthorized     = &apiErr{Status: http.StatusUnauthorized, Code: "unauthorized", Message: "未登录或登录已过期"}
	errForbidden        = &apiErr{Status: http.StatusForbidden, Code: "forbidden", Message: "需要管理员权限"}
	errIPNotAllowed     = &apiErr{Status: http.StatusForbidden, Code: "ip_not_allowed", Message: "来源 IP 不在管理白名单内"}
	errRouteNotFound    = &apiErr{Status: http.StatusNotFound, Code: "not_found", Message: "接口不存在"}
	errMethodNotAllowed = &apiErr{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed", Message: "请求方法不允许"}
	errInternal         = &apiErr{Status: http.StatusInternalServerError, Code: "internal_error", Message: "服务器内部错误"}
	errInvalidRequest   = &apiErr{Status: http.StatusBadRequest, Code: "invalid_request", Message: "请求参数不合法"}
)

// errorBody is the unified error envelope: {"error","message"} plus an
// optional retryAfterSec for rate limiting.
type errorBody struct {
	Error         string `json:"error"`
	Message       string `json:"message"`
	RetryAfterSec int    `json:"retryAfterSec,omitempty"`
}

// writeJSON serialises v as JSON with the given status code.
func writeJSON(w http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		// Marshalling our own response types cannot normally fail; fall back
		// to a static 500 body rather than panicking mid-response.
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"internal_error","message":"服务器内部错误"}` + "\n"))
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// writeError writes the unified error envelope.
func writeError(w http.ResponseWriter, e *apiErr) {
	if e == nil {
		e = errInternal
	}
	if e.Status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer realm="crew"`)
	}
	if e.Status == http.StatusTooManyRequests && e.RetryAfterSec > 0 {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", e.RetryAfterSec))
	}
	writeJSON(w, e.Status, errorBody{Error: e.Code, Message: e.Message, RetryAfterSec: e.RetryAfterSec})
}

// writeNoContent writes a 204 response.
func writeNoContent(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
}

// internalError logs an unexpected error and writes a generic 500 response.
func (s *Server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.Error("请求处理失败", "method", r.Method, "path", r.URL.Path, "err", err)
	writeError(w, errInternal)
}

// decodeJSONBody decodes a JSON request body into dst with the default size
// limit. It returns an *apiErr on failure (never writes the response itself).
func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) *apiErr {
	return decodeJSONBodyLimit(w, r, dst, maxRequestBodyBytes)
}

func decodeJSONBodyLimit(w http.ResponseWriter, r *http.Request, dst any, limit int64) *apiErr {
	if r.Body == nil {
		return errInvalidRequest
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return newAPIErr(http.StatusRequestEntityTooLarge, "payload_too_large", "请求体过大")
		}
		return newAPIErr(http.StatusBadRequest, "invalid_request", "请求体不是合法的 JSON")
	}
	// Reject trailing garbage after the first JSON value.
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return newAPIErr(http.StatusBadRequest, "invalid_request", "请求体不是合法的 JSON")
	}
	return nil
}

// decodeOptionalJSONBody decodes a body that may be empty. An empty (or
// whitespace-only) body leaves dst untouched.
func decodeOptionalJSONBody(w http.ResponseWriter, r *http.Request, dst any) *apiErr {
	if r.Body == nil {
		return nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return newAPIErr(http.StatusRequestEntityTooLarge, "payload_too_large", "请求体过大")
		}
		return newAPIErr(http.StatusBadRequest, "invalid_request", "读取请求体失败")
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return newAPIErr(http.StatusBadRequest, "invalid_request", "请求体不是合法的 JSON")
	}
	return nil
}

// ---------------------------------------------------------------------------
// Router
// ---------------------------------------------------------------------------

type route struct {
	method   string
	segments []string
	handler  http.HandlerFunc
}

// router is a small method+path router. Pattern segments beginning with ':'
// capture exactly one non-empty path segment (retrieved via r.PathValue).
// It answers unknown paths with a JSON 404 and wrong methods with a JSON 405
// (plus an Allow header).
type router struct {
	routes []route
}

func splitRoutePath(p string) []string {
	if p == "" || p == "/" {
		return nil
	}
	return strings.Split(strings.TrimPrefix(p, "/"), "/")
}

func (rt *router) handle(method, pattern string, h http.HandlerFunc) {
	rt.routes = append(rt.routes, route{method: method, segments: splitRoutePath(pattern), handler: h})
}

// matchRoute compares a route pattern against request segments and returns
// captured parameters.
func matchRoute(pattern, req []string) (map[string]string, bool) {
	if len(pattern) != len(req) {
		return nil, false
	}
	var params map[string]string
	for i, seg := range pattern {
		if strings.HasPrefix(seg, ":") {
			if req[i] == "" {
				return nil, false
			}
			if params == nil {
				params = make(map[string]string, 2)
			}
			params[seg[1:]] = req[i]
			continue
		}
		if seg != req[i] {
			return nil, false
		}
	}
	return params, true
}

func (rt *router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reqSegs := splitRoutePath(r.URL.Path)
	var allowed []string
	for i := range rt.routes {
		rtc := &rt.routes[i]
		params, ok := matchRoute(rtc.segments, reqSegs)
		if !ok {
			continue
		}
		if rtc.method == r.Method {
			for k, v := range params {
				r.SetPathValue(k, v)
			}
			rtc.handler(w, r)
			return
		}
		allowed = append(allowed, rtc.method)
	}
	if len(allowed) > 0 {
		sort.Strings(allowed)
		// De-duplicate (e.g. GET and HEAD) while keeping sorted order.
		uniq := allowed[:1]
		for _, m := range allowed[1:] {
			if m != uniq[len(uniq)-1] {
				uniq = append(uniq, m)
			}
		}
		w.Header().Set("Allow", strings.Join(uniq, ", "))
		writeError(w, errMethodNotAllowed)
		return
	}
	writeError(w, errRouteNotFound)
}

// ---------------------------------------------------------------------------
// Root handler: CORS, panic recovery, security headers
// ---------------------------------------------------------------------------

const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
	"connect-src 'self' ws: wss:; font-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

func (s *Server) rootHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		// CORS: the Tauri webview and any other origin may call the API with
		// an Authorization header. Tokens are never sent as cookies.
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		h.Set("Access-Control-Max-Age", "600")
		h.Set("X-Content-Type-Options", "nosniff")

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("处理请求时发生 panic", "method", r.Method, "path", r.URL.Path, "panic", fmt.Sprint(rec), "stack", string(debug.Stack()))
				writeError(w, errInternal)
			}
		}()
		s.router.ServeHTTP(w, r)
	})
}

// ---------------------------------------------------------------------------
// Client IP, admin CIDR allowlist, auth middleware
// ---------------------------------------------------------------------------

// clientIP returns the effective client address. X-Forwarded-For is honoured
// (first address) only when CREW_TRUST_PROXY is enabled.
func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			first := strings.TrimSpace(strings.Split(xff, ",")[0])
			if addr, err := netip.ParseAddr(first); err == nil {
				return addr.Unmap().String()
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().String()
	}
	return host
}

// ipAllowed reports whether ip passes the CREW_ADMIN_ALLOW_CIDRS allowlist.
// An empty allowlist allows every source.
func (s *Server) ipAllowed(ip string) bool {
	if len(s.cfg.AdminAllowCIDRs) == 0 {
		return true
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range s.cfg.AdminAllowCIDRs {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// cidrGuard wraps admin-only routes (and /admin SPA paths) with the optional
// IP allowlist check.
func (s *Server) cidrGuard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.ipAllowed(s.clientIP(r)) {
			writeError(w, errIPNotAllowed)
			return
		}
		next(w, r)
	}
}

type authCtxKey struct{}

// authInfo is attached to the request context by requireAuth.
type authInfo struct {
	user      userRecord
	tokenHash string
}

func withAuth(r *http.Request, info authInfo) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), authCtxKey{}, info))
}

// authFrom returns the authenticated user for a request. It panics if called
// on a route that is not wrapped in requireAuth (a programming error).
func authFrom(r *http.Request) authInfo {
	info, ok := r.Context().Value(authCtxKey{}).(authInfo)
	if !ok {
		panic("authFrom called on an unauthenticated route")
	}
	return info
}

// hashToken returns the hex SHA-256 of an opaque bearer token; only this hash
// is ever stored in the database.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// bearerToken extracts the token from an "Authorization: Bearer <token>" header.
func bearerToken(r *http.Request) string {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if h == "" {
		return ""
	}
	parts := strings.SplitN(h, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return strings.TrimSpace(parts[1])
}

// resolveToken maps a bearer token to its user and session hash. Unknown,
// expired and disabled-account sessions all yield errNotFound after cleaning
// up the stale session where applicable.
func (s *Server) resolveToken(token string) (userRecord, string, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return userRecord{}, "", errNotFound
	}
	th := hashToken(token)
	u, expiresAt, err := s.store.lookupSession(th)
	if err != nil {
		return userRecord{}, "", err
	}
	exp, perr := time.Parse(time.RFC3339, expiresAt)
	if perr != nil || !exp.After(s.now()) {
		_ = s.store.deleteSession(th)
		return userRecord{}, "", errNotFound
	}
	if u.Disabled {
		_ = s.store.deleteSession(th)
		return userRecord{}, "", errNotFound
	}
	return u, th, nil
}

// requireAuth authenticates the request via its Bearer token and stores the
// user in the request context.
func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			writeError(w, errUnauthorized)
			return
		}
		u, th, err := s.resolveToken(token)
		if err != nil {
			if errors.Is(err, errNotFound) {
				writeError(w, errUnauthorized)
				return
			}
			s.internalError(w, r, err)
			return
		}
		next(w, withAuth(r, authInfo{user: u, tokenHash: th}))
	}
}

// adminRoute applies the optional IP allowlist, Bearer authentication and the
// admin role check, in that order.
func (s *Server) adminRoute(next http.HandlerFunc) http.HandlerFunc {
	return s.cidrGuard(s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		if authFrom(r).user.Role != "admin" {
			writeError(w, errForbidden)
			return
		}
		next(w, r)
	}))
}

// ---------------------------------------------------------------------------
// Validation helpers
// ---------------------------------------------------------------------------

func runeLen(s string) int {
	return utf8.RuneCountInString(s)
}
