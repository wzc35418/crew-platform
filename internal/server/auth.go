package server

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

const (
	tokenRandomBytes    = 32
	passwordRandomBytes = 18 // 24 base64url characters
	maxPasswordBytes    = 72 // bcrypt input limit
)

// generateToken returns 32 cryptographically random bytes as an unpadded
// base64url string (43 characters) — the opaque bearer token.
func generateToken() (string, error) {
	b := make([]byte, tokenRandomBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// generatePassword returns a random 24 character password for the bootstrap
// administrator when CREW_ADMIN_PASSWORD is not set.
func generatePassword() (string, error) {
	b := make([]byte, passwordRandomBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

type loginResponse struct {
	Token     string     `json:"token"`
	ExpiresAt string     `json:"expiresAt"`
	User      PublicUser `json:"user"`
}

// handleLogin implements POST /api/v1/auth/login.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if ae := decodeJSONBody(w, r, &req); ae != nil {
		writeError(w, ae)
		return
	}
	username := strings.TrimSpace(req.Username)
	key := username + "|" + s.clientIP(r)

	if locked, retry := s.loginLimiter.check(key); locked {
		writeError(w, &apiErr{
			Status:        http.StatusTooManyRequests,
			Code:          "rate_limited",
			Message:       fmt.Sprintf("登录失败次数过多，请 %d 秒后再试", retry),
			RetryAfterSec: retry,
		})
		return
	}

	fail := func() {
		s.loginLimiter.fail(key)
		writeError(w, newAPIErr(http.StatusUnauthorized, "invalid_credentials", "用户名或密码错误"))
	}

	if username == "" || req.Password == "" {
		fail()
		return
	}

	u, err := s.store.getUserByUsername(username)
	if err != nil {
		if errors.Is(err, errNotFound) {
			// Spend comparable time for unknown users so timing does not
			// reveal whether a username exists.
			_ = bcrypt.CompareHashAndPassword(s.dummyHash, []byte(req.Password))
			fail()
			return
		}
		s.internalError(w, r, err)
		return
	}

	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(req.Password)) != nil {
		fail()
		return
	}

	// Correct password: the failure counter is cleared even when the account
	// turns out to be disabled (disabled is not a credential failure).
	s.loginLimiter.reset(key)
	if u.Disabled {
		writeError(w, newAPIErr(http.StatusForbidden, "account_disabled", "账号已被禁用，请联系管理员"))
		return
	}
	s.issueSession(w, r, u)
}

// issueSession creates a session for u, updates lastLoginAt and writes the
// login response {token, expiresAt, user}. It is shared by password login and
// Ed25519 key login so both produce identical responses. Internal failures are
// logged and answered with a 500 here.
func (s *Server) issueSession(w http.ResponseWriter, r *http.Request, u userRecord) {
	now := s.now()
	token, err := generateToken()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	expiresAt := now.Add(SessionTTL)
	if err := s.store.createSession(hashToken(token), u.ID, formatTime(now), formatTime(expiresAt)); err != nil {
		s.internalError(w, r, err)
		return
	}
	if err := s.store.updateLastLogin(u.ID, formatTime(now)); err != nil {
		// Not fatal for the login itself.
		s.log.Error("更新最后登录时间失败", "err", err)
	}
	_ = s.store.deleteExpiredSessions(formatTime(now))
	writeJSON(w, http.StatusOK, loginResponse{
		Token:     token,
		ExpiresAt: formatTime(expiresAt),
		User:      u.public(),
	})
}

// handleLogout implements POST /api/v1/auth/logout. It deletes the current
// session and closes any WebSocket connections bound to that session.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	info := authFrom(r)
	if err := s.store.deleteSession(info.tokenHash); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.hub.DisconnectSession(info.tokenHash)
	writeNoContent(w)
}

// handleMe implements GET /api/v1/me. Since v2 the response includes
// publicKey (empty string when no Ed25519 key is bound). Login responses keep
// the older 4-field user object — see PublicUser vs MeUser.
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, authFrom(r).user.me())
}

type metaResponse struct {
	ServerVersion string   `json:"serverVersion"`
	GBERelease    string   `json:"gbeRelease"`
	ChatMaxLength int      `json:"chatMaxLength"`
	Features      []string `json:"features"`
}

// handleMeta implements GET /api/v1/meta.
func (s *Server) handleMeta(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, metaResponse{
		ServerVersion: ServerVersion,
		GBERelease:    GBERelease,
		ChatMaxLength: ChatMaxLength,
		Features:      []string{"chat", "catalog", "vpn"},
	})
}

// handleHealthz implements GET /healthz. It exposes no version or internal
// details and requires no authentication.
func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Status string `json:"status"`
	}{Status: "ok"})
}
