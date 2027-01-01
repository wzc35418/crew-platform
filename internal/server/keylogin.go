package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// keyChallenge is one outstanding Ed25519 login challenge.
type keyChallenge struct {
	ID        string
	Username  string
	Nonce     string // standard base64 of 32 random bytes, exactly as sent to the client
	ExpiresAt time.Time
}

// challengeStore holds outstanding key-login challenges in memory. Challenges
// are single use, expire after KeyChallengeTTL, and the table is bounded by
// max: expired entries are pruned first and the entry closest to expiry is
// evicted when the table is still full.
type challengeStore struct {
	mu    sync.Mutex
	now   func() time.Time
	items map[string]*keyChallenge
	max   int
}

func newChallengeStore(now func() time.Time) *challengeStore {
	return &challengeStore{now: now, items: make(map[string]*keyChallenge), max: KeyChallengeMax}
}

// issue creates a challenge for username. The caller validates the username
// format; no user lookup happens here, so unknown users get identical answers.
func (c *challengeStore) issue(username string) (keyChallenge, error) {
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return keyChallenge{}, err
	}
	now := c.now()
	ch := keyChallenge{
		ID:        uuid.NewString(),
		Username:  username,
		Nonce:     base64.StdEncoding.EncodeToString(nonce),
		ExpiresAt: now.Add(KeyChallengeTTL),
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked(now)
	for len(c.items) >= c.max {
		var oldestID string
		var oldest time.Time
		for id, item := range c.items {
			if oldestID == "" || item.ExpiresAt.Before(oldest) {
				oldestID, oldest = id, item.ExpiresAt
			}
		}
		if oldestID == "" {
			break
		}
		delete(c.items, oldestID)
	}
	c.items[ch.ID] = &ch
	return ch, nil
}

func (c *challengeStore) pruneLocked(now time.Time) {
	for id, item := range c.items {
		if !now.Before(item.ExpiresAt) {
			delete(c.items, id)
		}
	}
}

// take removes the challenge for id and returns it. Unknown and expired
// challenges yield ok=false; expired entries are dropped either way.
func (c *challengeStore) take(id string) (keyChallenge, bool) {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked(now)
	item, ok := c.items[id]
	if !ok {
		return keyChallenge{}, false
	}
	delete(c.items, id)
	return *item, true
}

// size returns the number of entries currently held (including not yet pruned
// expired ones). Used by tests.
func (c *challengeStore) size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}

// keyLoginMessage builds the exact byte string an Ed25519 login signature
// must cover (UTF-8, no trailing newline):
//
//	"crew-key-login-v1\n" + username + "\n" + challengeId + "\n" + nonce
//
// where username is the trimmed username submitted to challenge/login and
// nonce is the exact string returned by the challenge endpoint.
func keyLoginMessage(username, challengeID, nonce string) []byte {
	return []byte(KeyLoginPrefix + username + "\n" + challengeID + "\n" + nonce)
}

// decodeEd25519Signature decodes a base64 signature. Canonical padded standard
// base64 is expected; the unpadded standard form is accepted leniently. The
// result must be exactly 64 bytes.
func decodeEd25519Signature(raw string) ([]byte, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, false
	}
	var (
		b   []byte
		err error
	)
	if strings.HasSuffix(s, "=") {
		b, err = base64.StdEncoding.DecodeString(s)
	} else {
		b, err = base64.RawStdEncoding.DecodeString(s)
	}
	if err != nil || len(b) != ed25519.SignatureSize {
		return nil, false
	}
	return b, true
}

// decodeStoredPublicKey decodes a canonical stored Ed25519 public key.
func decodeStoredPublicKey(canonical string) (ed25519.PublicKey, bool) {
	if canonical == "" {
		return nil, false
	}
	b, err := base64.StdEncoding.DecodeString(canonical)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, false
	}
	return ed25519.PublicKey(b), true
}

type keyChallengeResponse struct {
	ChallengeID string `json:"challengeId"`
	Nonce       string `json:"nonce"`
	ExpiresAt   string `json:"expiresAt"`
	Algorithm   string `json:"algorithm"`
}

// handleKeyChallenge implements POST /api/v1/auth/key/challenge (no auth).
// It always returns 200 for a well-formed username — known or unknown — so the
// endpoint cannot be used to enumerate accounts. Requests are rate limited per
// client IP (10 per 10 minutes).
func (s *Server) handleKeyChallenge(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
	}
	if ae := decodeJSONBody(w, r, &req); ae != nil {
		writeError(w, ae)
		return
	}
	username := strings.TrimSpace(req.Username)
	if !usernameRe.MatchString(username) {
		writeError(w, newAPIErr(http.StatusBadRequest, "invalid_request", "username 格式不合法"))
		return
	}
	if ok, retry := s.keyChallengeLimiter.allow("keychallenge|"+s.clientIP(r), KeyChallengeRateLimit, KeyChallengeRateWindow); !ok {
		writeError(w, &apiErr{
			Status:        http.StatusTooManyRequests,
			Code:          "rate_limited",
			Message:       fmt.Sprintf("请求过于频繁，请 %d 秒后再试", retry),
			RetryAfterSec: retry,
		})
		return
	}
	ch, err := s.challenges.issue(username)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, keyChallengeResponse{
		ChallengeID: ch.ID,
		Nonce:       ch.Nonce,
		ExpiresAt:   formatTime(ch.ExpiresAt),
		Algorithm:   "ed25519",
	})
}

// handleKeyLogin implements POST /api/v1/auth/key/login (no auth).
//
// Flow: validate field formats (400) → failure rate limit (429) → consume the
// challenge (one-time, deleted whatever happens next) → look up the user and
// verify the Ed25519 signature over keyLoginMessage → disabled check (403) →
// issue a session exactly like password login. Unknown user, missing public
// key and bad signature are indistinguishable (401 invalid_key_credentials).
func (s *Server) handleKeyLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username    string `json:"username"`
		ChallengeID string `json:"challengeId"`
		Signature   string `json:"signature"`
	}
	if ae := decodeJSONBody(w, r, &req); ae != nil {
		writeError(w, ae)
		return
	}
	username := strings.TrimSpace(req.Username)
	challengeID := strings.TrimSpace(req.ChallengeID)
	signature, sigOK := decodeEd25519Signature(req.Signature)
	if !usernameRe.MatchString(username) || challengeID == "" || !sigOK {
		writeError(w, newAPIErr(http.StatusBadRequest, "invalid_request", "username / challengeId / signature 缺失或格式错误"))
		return
	}

	key := "keylogin|" + username + "|" + s.clientIP(r)
	if limited, retry := s.keyLoginLimiter.blocked(key, KeyLoginMaxFailures, KeyLoginFailureWindow); limited {
		writeError(w, &apiErr{
			Status:        http.StatusTooManyRequests,
			Code:          "rate_limited",
			Message:       fmt.Sprintf("密钥登录失败次数过多，请 %d 秒后再试", retry),
			RetryAfterSec: retry,
		})
		return
	}

	fail := func(code string) {
		s.keyLoginLimiter.record(key, KeyLoginFailureWindow)
		switch code {
		case "challenge_invalid":
			writeError(w, newAPIErr(http.StatusUnauthorized, "challenge_invalid", "challenge 无效、已使用或已过期"))
		default:
			writeError(w, newAPIErr(http.StatusUnauthorized, "invalid_key_credentials", "密钥登录凭据无效"))
		}
	}

	// One-time: consume the challenge before any credential check. A challenge
	// issued for another username is treated as invalid and also burned.
	ch, ok := s.challenges.take(challengeID)
	if !ok || ch.Username != username {
		fail("challenge_invalid")
		return
	}

	u, err := s.store.getUserByUsername(username)
	if err != nil {
		if errors.Is(err, errNotFound) {
			fail("invalid_key_credentials")
			return
		}
		s.internalError(w, r, err)
		return
	}
	pub, ok := decodeStoredPublicKey(u.PublicKey)
	if !ok {
		fail("invalid_key_credentials")
		return
	}
	if !ed25519.Verify(pub, keyLoginMessage(username, challengeID, ch.Nonce), signature) {
		fail("invalid_key_credentials")
		return
	}

	// Valid signature: clear the failure counter even if the account is
	// disabled (disabled is not a credential failure, mirroring password login).
	s.keyLoginLimiter.reset(key)
	if u.Disabled {
		writeError(w, newAPIErr(http.StatusForbidden, "account_disabled", "账号已被禁用，请联系管理员"))
		return
	}
	s.issueSession(w, r, u)
}
