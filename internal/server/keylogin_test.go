package server

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

// ---------------------------------------------------------------------------
// Ed25519 helpers
// ---------------------------------------------------------------------------

// edKeyPair is an Ed25519 identity for key-login tests.
type edKeyPair struct {
	priv ed25519.PrivateKey
	pub  string // canonical padded standard base64 (44 chars)
}

func newEdKeyPair(t *testing.T) edKeyPair {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	return edKeyPair{priv: priv, pub: base64.StdEncoding.EncodeToString(pub)}
}

// signKeyMessage signs an arbitrary byte string and returns standard base64.
func (k edKeyPair) signMessage(msg string) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(k.priv, []byte(msg)))
}

// signKeyLogin signs the exact contract message:
//
//	"crew-key-login-v1\n" + username + "\n" + challengeId + "\n" + nonce
func (k edKeyPair) signKeyLogin(username, challengeID, nonce string) string {
	return k.signMessage("crew-key-login-v1\n" + username + "\n" + challengeID + "\n" + nonce)
}

type challengeResult struct {
	ChallengeID string `json:"challengeId"`
	Nonce       string `json:"nonce"`
	ExpiresAt   string `json:"expiresAt"`
	Algorithm   string `json:"algorithm"`
}

func (e *testEnv) keyChallenge(username string) httpResult {
	return e.post("/api/v1/auth/key/challenge", "", map[string]any{"username": username})
}

func (e *testEnv) keyChallengeFrom(ip, username string) httpResult {
	return e.doReq(http.MethodPost, "/api/v1/auth/key/challenge", "", map[string]any{"username": username}, map[string]string{"X-Forwarded-For": ip})
}

func (e *testEnv) keyChallengeOK(username string) challengeResult {
	e.t.Helper()
	r := e.wantStatus(e.keyChallenge(username), http.StatusOK)
	var ch challengeResult
	r.decode(e.t, &ch)
	return ch
}

func (e *testEnv) keyLogin(username, challengeID, signature string) httpResult {
	return e.post("/api/v1/auth/key/login", "", map[string]any{
		"username": username, "challengeId": challengeID, "signature": signature,
	})
}

func (e *testEnv) keyLoginFrom(ip, username, challengeID, signature string) httpResult {
	return e.doReq(http.MethodPost, "/api/v1/auth/key/login", "", map[string]any{
		"username": username, "challengeId": challengeID, "signature": signature,
	}, map[string]string{"X-Forwarded-For": ip})
}

// keyLoginResult runs challenge → sign → login and returns the raw login result.
func (e *testEnv) keyLoginResult(username string, key edKeyPair) httpResult {
	e.t.Helper()
	ch := e.keyChallengeOK(username)
	return e.keyLogin(username, ch.ChallengeID, key.signKeyLogin(username, ch.ChallengeID, ch.Nonce))
}

// keyLoginToken runs the full flow and returns the session token.
func (e *testEnv) keyLoginToken(username string, key edKeyPair) string {
	e.t.Helper()
	r := e.wantStatus(e.keyLoginResult(username, key), http.StatusOK)
	var lr loginResponse
	r.decode(e.t, &lr)
	if lr.Token == "" {
		e.t.Fatalf("key login returned an empty token: %s", r)
	}
	return lr.Token
}

// bindKey sets a user's login public key through the admin API.
func (e *testEnv) bindKey(adminTok, userID, publicKey string) AdminUser {
	e.t.Helper()
	r := e.wantStatus(e.post("/api/v1/admin/users/"+userID+"/public-key", adminTok, map[string]any{"publicKey": publicKey}), http.StatusOK)
	var u AdminUser
	r.decode(e.t, &u)
	return u
}

// meOf fetches /api/v1/me as a 5-field object.
func (e *testEnv) meOf(token string) map[string]any {
	e.t.Helper()
	r := e.wantStatus(e.get("/api/v1/me", token), http.StatusOK)
	var m map[string]any
	r.decode(e.t, &m)
	return m
}

// adminUserByUsername finds a user in GET /api/v1/admin/users.
func (e *testEnv) adminUserByUsername(adminTok, username string) AdminUser {
	e.t.Helper()
	r := e.wantStatus(e.get("/api/v1/admin/users", adminTok), http.StatusOK)
	var list struct {
		Users []AdminUser `json:"users"`
	}
	r.decode(e.t, &list)
	for _, u := range list.Users {
		if u.Username == username {
			return u
		}
	}
	e.t.Fatalf("user %q not found in admin list", username)
	return AdminUser{}
}

// ---------------------------------------------------------------------------
// Helpers under test (pure functions)
// ---------------------------------------------------------------------------

func TestKeyLoginMessageAndKeyHelpers(t *testing.T) {
	if got := string(keyLoginMessage("alice", "cid-1", "nonce==")); got != "crew-key-login-v1\nalice\ncid-1\nnonce==" {
		t.Fatalf("keyLoginMessage mismatch: %q", got)
	}
	if got := string(keyLoginMessage("a", "b", "c")); got != "crew-key-login-v1\na\nb\nc" {
		t.Fatalf("keyLoginMessage must not add a trailing newline: %q", got)
	}

	keyBytes := make([]byte, 32)
	for i := range keyBytes {
		keyBytes[i] = byte(i)
	}
	padded := base64.StdEncoding.EncodeToString(keyBytes)
	unpadded := base64.RawStdEncoding.EncodeToString(keyBytes)
	if len(padded) != 44 || padded[43] != '=' || len(unpadded) != 43 {
		t.Fatalf("unexpected test key encodings: %q %q", padded, unpadded)
	}
	for _, in := range []string{padded, unpadded, "  " + padded + "\n", " " + unpadded + " "} {
		got, ok := parseBase64Key32(in)
		if !ok || got != padded {
			t.Fatalf("parseBase64Key32(%q) = %q, %v; want canonical padded", in, got, ok)
		}
	}
	// 0xfb bytes encode with '+' and '/' in the standard alphabet but '-' and
	// '_' in the URL-safe alphabet, so this really exercises alphabet rejection.
	urlAlphabet := bytes.Repeat([]byte{0xfb}, 32)
	if _, ok := parseBase64Key32(base64.RawURLEncoding.EncodeToString(urlAlphabet)); ok {
		t.Fatalf("base64url alphabet must be rejected")
	}
	if _, ok := parseBase64Key32(base64.URLEncoding.EncodeToString(urlAlphabet)); ok {
		t.Fatalf("padded base64url alphabet must be rejected")
	}
	if _, ok := parseBase64Key32(padded + "="); ok {
		t.Fatalf("over-padded key must be rejected")
	}

	sig := make([]byte, 64)
	for i := range sig {
		sig[i] = byte(i)
	}
	sigPadded := base64.StdEncoding.EncodeToString(sig)
	sigRaw := base64.RawStdEncoding.EncodeToString(sig)
	for _, in := range []string{sigPadded, sigRaw, " " + sigPadded + " "} {
		b, ok := decodeEd25519Signature(in)
		if !ok || len(b) != 64 || string(b) != string(sig) {
			t.Fatalf("decodeEd25519Signature(%q): ok=%v len=%d", in, ok, len(b))
		}
	}
	for _, bad := range []string{"", "not-base64!!", base64.StdEncoding.EncodeToString(sig[:63]), base64.StdEncoding.EncodeToString(append(sig, 0))} {
		if _, ok := decodeEd25519Signature(bad); ok {
			t.Fatalf("decodeEd25519Signature(%q) should fail", bad)
		}
	}

	canonical := base64.StdEncoding.EncodeToString(make([]byte, 32))
	if _, ok := decodeStoredPublicKey(canonical); !ok {
		t.Fatalf("decodeStoredPublicKey(canonical) failed")
	}
	if _, ok := decodeStoredPublicKey(""); ok {
		t.Fatalf("empty stored key must not decode")
	}
	if _, ok := decodeStoredPublicKey("abc"); ok {
		t.Fatalf("garbage stored key must not decode")
	}
}

// ---------------------------------------------------------------------------
// Challenge endpoint
// ---------------------------------------------------------------------------

func TestKeyChallengeShapeAndNoEnumeration(t *testing.T) {
	e := newTestEnv(t)
	_, _ = e.createMember(e.adminToken(), "alice", "Alice")

	for _, username := range []string{"alice", "ghost-user"} {
		r := e.wantStatus(e.keyChallenge(username), http.StatusOK)
		var ch challengeResult
		r.decode(t, &ch)
		if _, err := uuid.Parse(ch.ChallengeID); err != nil {
			t.Fatalf("challengeId is not a UUID for %q: %q", username, ch.ChallengeID)
		}
		nonce, err := base64.StdEncoding.DecodeString(ch.Nonce)
		if err != nil || len(nonce) != 32 || len(ch.Nonce) != 44 || !strings.HasSuffix(ch.Nonce, "=") {
			t.Fatalf("nonce must be standard base64 of 32 random bytes: %q (err=%v)", ch.Nonce, err)
		}
		if ch.Algorithm != "ed25519" {
			t.Fatalf("algorithm: want ed25519, got %q", ch.Algorithm)
		}
		if ch.ExpiresAt != formatTime(e.clock.Now().Add(120*time.Second)) {
			t.Fatalf("expiresAt: want now+120s, got %q", ch.ExpiresAt)
		}
		if got := e.clock.Now().Add(120 * time.Second).Format(time.RFC3339); got != ch.ExpiresAt {
			t.Fatalf("expiresAt must be RFC3339 UTC: %q", ch.ExpiresAt)
		}
	}

	// Challenge IDs and nonces are unique per request.
	a := e.keyChallengeOK("alice")
	b := e.keyChallengeOK("alice")
	if a.ChallengeID == b.ChallengeID || a.Nonce == b.Nonce {
		t.Fatalf("challenges must be unique: %+v %+v", a, b)
	}

	// Malformed requests are 400 invalid_request and never leak whether the
	// user exists either.
	for _, body := range []any{
		map[string]any{},
		map[string]any{"username": ""},
		map[string]any{"username": "ab"},
		map[string]any{"username": "Alice"},
		map[string]any{"username": "a b c"},
		map[string]any{"username": strings.Repeat("a", 33)},
	} {
		e.wantError(e.post("/api/v1/auth/key/challenge", "", body), http.StatusBadRequest, "invalid_request")
	}
	e.wantError(e.post("/api/v1/auth/key/challenge", "", "{not json"), http.StatusBadRequest, "invalid_request")
	e.wantError(e.post("/api/v1/auth/key/challenge", "", map[string]any{"username": 123}), http.StatusBadRequest, "invalid_request")

	// The endpoint requires no authentication at all.
	e.wantStatus(e.post("/api/v1/auth/key/challenge", "", map[string]any{"username": "admin"}), http.StatusOK)
}

func TestKeyChallengeRateLimit(t *testing.T) {
	e := newTestEnv(t)
	for i := 0; i < KeyChallengeRateLimit; i++ {
		e.wantStatus(e.keyChallenge("admin"), http.StatusOK)
	}
	blocked := e.wantError(e.keyChallenge("ghost-user"), http.StatusTooManyRequests, "rate_limited")
	e.requireErrorKeys(blocked)
	if got := blocked.Header.Get("Retry-After"); got != "600" {
		t.Fatalf("Retry-After: want 600, got %q", got)
	}
	var body errorBody
	blocked.decode(t, &body)
	if body.RetryAfterSec != 600 {
		t.Fatalf("retryAfterSec: want 600, got %d", body.RetryAfterSec)
	}
	// Invalid username format is still a 400 even while the IP bucket is full
	// (format validation happens before the limiter).
	e.wantError(e.keyChallenge("Bad User"), http.StatusBadRequest, "invalid_request")

	// Sliding window: 599s later still blocked with retryAfterSec=1.
	e.clock.Advance(599 * time.Second)
	still := e.wantError(e.keyChallenge("admin"), http.StatusTooManyRequests, "rate_limited")
	still.decode(t, &body)
	if body.RetryAfterSec != 1 {
		t.Fatalf("retryAfterSec after 599s: want 1, got %d", body.RetryAfterSec)
	}
	// After 600s the bucket is empty again.
	e.clock.Advance(1 * time.Second)
	e.wantStatus(e.keyChallenge("admin"), http.StatusOK)
}

func TestKeyChallengeRateLimitPerIP(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.TrustProxy = true })
	for i := 0; i < KeyChallengeRateLimit; i++ {
		e.wantStatus(e.keyChallengeFrom("203.0.113.7", "admin"), http.StatusOK)
	}
	e.wantError(e.keyChallengeFrom("203.0.113.7", "admin"), http.StatusTooManyRequests, "rate_limited")
	// Another client IP has its own bucket.
	e.wantStatus(e.keyChallengeFrom("203.0.113.8", "admin"), http.StatusOK)
}

// ---------------------------------------------------------------------------
// Key login
// ---------------------------------------------------------------------------

func TestKeyLoginSuccessAndOneTimeChallenge(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	key := newEdKeyPair(t)
	// Unpadded 43-char form is accepted on input and stored canonically (44 chars).
	unpadded := strings.TrimRight(key.pub, "=")
	if len(unpadded) != 43 {
		t.Fatalf("test key must be 43 chars unpadded, got %d", len(unpadded))
	}
	bob := e.createUser(admin, "bob", "Bob", "member", testMemberPassword)
	bound := e.bindKey(admin, bob.ID, unpadded)
	if bound.PublicKey != key.pub || !bound.HasPublicKey {
		t.Fatalf("public key should be stored canonically padded: %+v", bound)
	}

	ch := e.keyChallengeOK("bob")
	sig := key.signKeyLogin("bob", ch.ChallengeID, ch.Nonce)
	r := e.wantStatus(e.keyLogin("bob", ch.ChallengeID, sig), http.StatusOK)

	// Response shape: identical to password login, user object stays 4 fields.
	var raw map[string]json.RawMessage
	r.decode(t, &raw)
	if len(raw) != 3 {
		t.Fatalf("key login response must have token/expiresAt/user only: %s", r.text())
	}
	var userMap map[string]any
	if err := json.Unmarshal(raw["user"], &userMap); err != nil {
		t.Fatalf("decode user: %v", err)
	}
	if len(userMap) != 4 {
		t.Fatalf("login user object must stay 4 fields: %s", r.text())
	}
	if userMap["id"] != bob.ID || userMap["username"] != "bob" || userMap["displayName"] != "Bob" || userMap["role"] != "member" {
		t.Fatalf("unexpected login user: %s", r.text())
	}
	var lr loginResponse
	r.decode(t, &lr)
	if lr.ExpiresAt != formatTime(e.clock.Now().Add(SessionTTL)) {
		t.Fatalf("expiresAt: want +30d, got %q", lr.ExpiresAt)
	}
	rawTok, err := base64.RawURLEncoding.DecodeString(lr.Token)
	if err != nil || len(rawTok) != 32 || len(lr.Token) != 43 {
		t.Fatalf("token must be base64url of 32 random bytes (43 chars): %q (err=%v)", lr.Token, err)
	}
	var storedHash string
	if err := e.srv.store.db.QueryRow(`SELECT token_hash FROM sessions WHERE user_id = ?`, bob.ID).Scan(&storedHash); err != nil {
		t.Fatalf("session not stored: %v", err)
	}
	if storedHash != hashToken(lr.Token) {
		t.Fatalf("session token hash mismatch")
	}

	// The key-login session is a normal session: /me works and includes publicKey.
	me := e.meOf(lr.Token)
	if len(me) != 5 || me["id"] != bob.ID || me["publicKey"] != key.pub {
		t.Fatalf("unexpected /me after key login: %v", me)
	}
	// lastLoginAt is updated.
	if au := e.adminUserByUsername(admin, "bob"); au.LastLoginAt == nil || *au.LastLoginAt != formatTime(e.clock.Now()) {
		t.Fatalf("lastLoginAt not updated by key login: %+v", au)
	}

	// One-time: replaying the same challenge + signature fails with challenge_invalid.
	e.wantError(e.keyLogin("bob", ch.ChallengeID, sig), http.StatusUnauthorized, "challenge_invalid")

	// Password login for the same user still works and yields an independent session.
	pwTok := e.login("bob", testMemberPassword)
	if pwTok == lr.Token {
		t.Fatalf("sessions must be distinct")
	}
	e.wantStatus(e.get("/api/v1/me", pwTok), http.StatusOK)
}

func TestKeyLoginSignatureMessageIsExact(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	key := newEdKeyPair(t)
	bob := e.createUser(admin, "bob", "Bob", "member", testMemberPassword)
	e.bindKey(admin, bob.ID, key.pub)

	cases := []struct {
		name string
		msg  func(ch challengeResult) string
	}{
		{"missing newline after prefix", func(ch challengeResult) string {
			return "crew-key-login-v1bob\n" + ch.ChallengeID + "\n" + ch.Nonce
		}},
		{"wrong version", func(ch challengeResult) string {
			return "crew-key-login-v2\nbob\n" + ch.ChallengeID + "\n" + ch.Nonce
		}},
		{"CRLF line endings", func(ch challengeResult) string {
			return "crew-key-login-v1\r\nbob\r\n" + ch.ChallengeID + "\r\n" + ch.Nonce
		}},
		{"trailing newline", func(ch challengeResult) string {
			return "crew-key-login-v1\nbob\n" + ch.ChallengeID + "\n" + ch.Nonce + "\n"
		}},
		{"unpadded nonce", func(ch challengeResult) string {
			return "crew-key-login-v1\nbob\n" + ch.ChallengeID + "\n" + strings.TrimRight(ch.Nonce, "=")
		}},
		{"username is the display name", func(ch challengeResult) string {
			return "crew-key-login-v1\nBob\n" + ch.ChallengeID + "\n" + ch.Nonce
		}},
		{"user first, then challenge", func(ch challengeResult) string {
			return "crew-key-login-v1\nbob\n" + ch.Nonce + "\n" + ch.ChallengeID
		}},
	}
	for _, tc := range cases {
		ch := e.keyChallengeOK("bob")
		sig := key.signMessage(tc.msg(ch))
		r := e.wantError(e.keyLogin("bob", ch.ChallengeID, sig), http.StatusUnauthorized, "invalid_key_credentials")
		e.requireErrorKeys(r)
	}

	// A signature produced by another key over the exact message fails too.
	other := newEdKeyPair(t)
	ch := e.keyChallengeOK("bob")
	e.wantError(e.keyLogin("bob", ch.ChallengeID, other.signKeyLogin("bob", ch.ChallengeID, ch.Nonce)), http.StatusUnauthorized, "invalid_key_credentials")

	// Sanity: the exact message still works with the right key.
	tok := e.keyLoginToken("bob", key)
	e.wantStatus(e.get("/api/v1/me", tok), http.StatusOK)
}

func TestKeyLoginFailureModes(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	bobKey := newEdKeyPair(t)
	carolKey := newEdKeyPair(t)
	bob := e.createUser(admin, "bob", "Bob", "member", testMemberPassword)
	e.bindKey(admin, bob.ID, bobKey.pub)
	carol := e.createUser(admin, "carol", "Carol", "member", testMemberPassword)
	e.bindKey(admin, carol.ID, carolKey.pub)
	_ = e.createUser(admin, "dave", "Dave", "member", testMemberPassword) // no key bound

	// Unknown user (valid username format) with a valid-looking challenge.
	ch := e.keyChallengeOK("ghost-user")
	e.wantError(e.keyLogin("ghost-user", ch.ChallengeID, bobKey.signKeyLogin("ghost-user", ch.ChallengeID, ch.Nonce)), http.StatusUnauthorized, "invalid_key_credentials")

	// Existing user without a bound public key.
	ch = e.keyChallengeOK("dave")
	e.wantError(e.keyLogin("dave", ch.ChallengeID, bobKey.signKeyLogin("dave", ch.ChallengeID, ch.Nonce)), http.StatusUnauthorized, "invalid_key_credentials")

	// Unknown challenge ID.
	ghostChallenge := uuid.NewString()
	e.wantError(e.keyLogin("bob", ghostChallenge, bobKey.signKeyLogin("bob", ghostChallenge, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")), http.StatusUnauthorized, "challenge_invalid")

	// A challenge issued for one username cannot be used by another user, and
	// the attempt burns it (one-time, even on failure).
	ch = e.keyChallengeOK("bob")
	e.wantError(e.keyLogin("carol", ch.ChallengeID, carolKey.signKeyLogin("carol", ch.ChallengeID, ch.Nonce)), http.StatusUnauthorized, "challenge_invalid")
	e.wantError(e.keyLogin("bob", ch.ChallengeID, bobKey.signKeyLogin("bob", ch.ChallengeID, ch.Nonce)), http.StatusUnauthorized, "challenge_invalid")

	// A failed verification also consumes the challenge.
	ch = e.keyChallengeOK("bob")
	e.wantError(e.keyLogin("bob", ch.ChallengeID, carolKey.signKeyLogin("bob", ch.ChallengeID, ch.Nonce)), http.StatusUnauthorized, "invalid_key_credentials")
	e.wantError(e.keyLogin("bob", ch.ChallengeID, bobKey.signKeyLogin("bob", ch.ChallengeID, ch.Nonce)), http.StatusUnauthorized, "challenge_invalid")

	// Field/format errors are 400 invalid_request (no challenge needed / burned).
	validSig := base64.StdEncoding.EncodeToString(make([]byte, 64))
	shortSig := base64.StdEncoding.EncodeToString(make([]byte, 63))
	badBodies := []any{
		map[string]any{},
		map[string]any{"username": "bob", "challengeId": "x"},
		map[string]any{"username": "bob", "challengeId": "x", "signature": ""},
		map[string]any{"username": "bob", "challengeId": "x", "signature": "not-base64!!"},
		map[string]any{"username": "bob", "challengeId": "x", "signature": shortSig},
		map[string]any{"username": "bob", "challengeId": "x", "signature": base64.StdEncoding.EncodeToString(make([]byte, 65))},
		map[string]any{"username": "Bad User", "challengeId": "x", "signature": validSig},
		map[string]any{"username": "bob", "challengeId": "   ", "signature": validSig},
	}
	for _, body := range badBodies {
		e.wantError(e.post("/api/v1/auth/key/login", "", body), http.StatusBadRequest, "invalid_request")
	}
	e.wantError(e.post("/api/v1/auth/key/login", "", "{not json"), http.StatusBadRequest, "invalid_request")
	// Invalid username format with a real challenge does NOT burn it (400 is not an attempt).
	ch = e.keyChallengeOK("bob")
	e.wantError(e.keyLogin("Bad User", ch.ChallengeID, validSig), http.StatusBadRequest, "invalid_request")
	e.wantStatus(e.keyLogin("bob", ch.ChallengeID, bobKey.signKeyLogin("bob", ch.ChallengeID, ch.Nonce)), http.StatusOK)
}

func TestKeyLoginChallengeExpiry(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	key := newEdKeyPair(t)
	bob := e.createUser(admin, "bob", "Bob", "member", testMemberPassword)
	e.bindKey(admin, bob.ID, key.pub)

	// Valid just before expiry.
	ch := e.keyChallengeOK("bob")
	e.clock.Advance(119 * time.Second)
	e.wantStatus(e.keyLogin("bob", ch.ChallengeID, key.signKeyLogin("bob", ch.ChallengeID, ch.Nonce)), http.StatusOK)

	// Expired at exactly expiresAt.
	ch = e.keyChallengeOK("bob")
	e.clock.Advance(120 * time.Second)
	e.wantError(e.keyLogin("bob", ch.ChallengeID, key.signKeyLogin("bob", ch.ChallengeID, ch.Nonce)), http.StatusUnauthorized, "challenge_invalid")

	// Well past expiry.
	ch = e.keyChallengeOK("bob")
	e.clock.Advance(10 * time.Minute)
	e.wantError(e.keyLogin("bob", ch.ChallengeID, key.signKeyLogin("bob", ch.ChallengeID, ch.Nonce)), http.StatusUnauthorized, "challenge_invalid")

	// The expired entries are pruned from the in-memory table.
	if n := e.srv.challenges.size(); n != 0 {
		t.Fatalf("expired challenges should be pruned, table has %d entries", n)
	}
}

func TestKeyLoginDisabledAccount(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	key := newEdKeyPair(t)
	dave := e.createUser(admin, "dave", "Dave", "member", testMemberPassword)
	e.bindKey(admin, dave.ID, key.pub)
	e.wantStatus(e.post("/api/v1/admin/users/"+dave.ID+"/disable", admin, nil), http.StatusOK)

	// Valid signature for a disabled account: 403 account_disabled, challenge
	// consumed, and the failure counter is not incremented (not a credential failure).
	ch := e.keyChallengeOK("dave")
	r := e.wantError(e.keyLogin("dave", ch.ChallengeID, key.signKeyLogin("dave", ch.ChallengeID, ch.Nonce)), http.StatusForbidden, "account_disabled")
	e.requireErrorKeys(r)
	// Replaying the burned challenge is a challenge_invalid failure; that one
	// failure (1 < 10) must not lock the bucket by itself.
	e.wantError(e.keyLogin("dave", ch.ChallengeID, key.signKeyLogin("dave", ch.ChallengeID, ch.Nonce)), http.StatusUnauthorized, "challenge_invalid")
	if limited, _ := e.srv.keyLoginLimiter.blocked("keylogin|dave|127.0.0.1", KeyLoginMaxFailures, KeyLoginFailureWindow); limited {
		t.Fatalf("disabled 403 + one challenge_invalid must not lock the bucket")
	}

	// Bad signature for a disabled account is still invalid_key_credentials.
	ch = e.keyChallengeOK("dave")
	wrong := newEdKeyPair(t)
	e.wantError(e.keyLogin("dave", ch.ChallengeID, wrong.signKeyLogin("dave", ch.ChallengeID, ch.Nonce)), http.StatusUnauthorized, "invalid_key_credentials")

	// Re-enable: key login works again.
	e.wantStatus(e.post("/api/v1/admin/users/"+dave.ID+"/enable", admin, nil), http.StatusOK)
	tok := e.keyLoginToken("dave", key)
	e.wantStatus(e.get("/api/v1/me", tok), http.StatusOK)

	// Clearing the key makes key login fail with invalid_key_credentials.
	e.bindKey(admin, dave.ID, "")
	ch = e.keyChallengeOK("dave")
	e.wantError(e.keyLogin("dave", ch.ChallengeID, key.signKeyLogin("dave", ch.ChallengeID, ch.Nonce)), http.StatusUnauthorized, "invalid_key_credentials")
	// ... but password login still works.
	e.wantStatus(e.loginResult("dave", testMemberPassword), http.StatusOK)
}

func TestKeyLoginRateLimit(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.TrustProxy = true })
	admin := e.adminToken()
	key := newEdKeyPair(t)
	bob := e.createUser(admin, "bob", "Bob", "member", testMemberPassword)
	e.bindKey(admin, bob.ID, key.pub)
	wrongKey := newEdKeyPair(t)
	const ip1, ip2 = "198.51.100.10", "198.51.100.20"

	badAttempt := func(ip string) httpResult {
		r := e.wantStatus(e.keyChallengeFrom(ip, "bob"), http.StatusOK)
		var ch challengeResult
		r.decode(t, &ch)
		return e.keyLoginFrom(ip, "bob", ch.ChallengeID, wrongKey.signKeyLogin("bob", ch.ChallengeID, ch.Nonce))
	}

	// 9 failures, then a success resets the counter (challenge endpoint allows
	// exactly 10 challenges per IP per 10 minutes).
	for i := 0; i < 9; i++ {
		e.wantError(badAttempt(ip1), http.StatusUnauthorized, "invalid_key_credentials")
	}
	if limited, _ := e.srv.keyLoginLimiter.blocked("keylogin|bob|"+ip1, KeyLoginMaxFailures, KeyLoginFailureWindow); limited {
		t.Fatalf("9 failures must not lock yet")
	}
	okChR := e.wantStatus(e.keyChallengeFrom(ip1, "bob"), http.StatusOK)
	var okCh challengeResult
	okChR.decode(t, &okCh)
	e.wantStatus(e.keyLoginFrom(ip1, "bob", okCh.ChallengeID, key.signKeyLogin("bob", okCh.ChallengeID, okCh.Nonce)), http.StatusOK)
	if limited, _ := e.srv.keyLoginLimiter.blocked("keylogin|bob|"+ip1, KeyLoginMaxFailures, KeyLoginFailureWindow); limited {
		t.Fatalf("successful key login must reset the failure counter")
	}

	// New 10-minute window: 10 failures lock the bucket.
	e.clock.Advance(10*time.Minute + time.Second)
	var lastChallenge challengeResult
	for i := 0; i < KeyLoginMaxFailures; i++ {
		r := e.wantStatus(e.keyChallengeFrom(ip1, "bob"), http.StatusOK)
		r.decode(t, &lastChallenge)
		e.wantError(e.keyLoginFrom(ip1, "bob", lastChallenge.ChallengeID, wrongKey.signKeyLogin("bob", lastChallenge.ChallengeID, lastChallenge.Nonce)), http.StatusUnauthorized, "invalid_key_credentials")
	}
	// The 11th attempt is rejected with 429 before the challenge is even looked
	// at: even a valid signature for the (already used) challenge gets 429.
	locked := e.wantError(e.keyLoginFrom(ip1, "bob", lastChallenge.ChallengeID, key.signKeyLogin("bob", lastChallenge.ChallengeID, lastChallenge.Nonce)), http.StatusTooManyRequests, "rate_limited")
	e.requireErrorKeys(locked)
	if got := locked.Header.Get("Retry-After"); got != "600" {
		t.Fatalf("Retry-After: want 600, got %q", got)
	}
	var body errorBody
	locked.decode(t, &body)
	if body.RetryAfterSec != 600 {
		t.Fatalf("retryAfterSec: want 600, got %d", body.RetryAfterSec)
	}

	// Same username from another IP is a separate bucket and still works.
	otherChR := e.wantStatus(e.keyChallengeFrom(ip2, "bob"), http.StatusOK)
	var otherCh challengeResult
	otherChR.decode(t, &otherCh)
	e.wantStatus(e.keyLoginFrom(ip2, "bob", otherCh.ChallengeID, key.signKeyLogin("bob", otherCh.ChallengeID, otherCh.Nonce)), http.StatusOK)

	// 599s later the bucket is still locked with retryAfterSec = 1. The check
	// happens before the challenge is looked at, so no fresh challenge is
	// needed (and the challenge endpoint for ip1 is still in its own window).
	e.clock.Advance(599 * time.Second)
	still := e.wantError(e.keyLoginFrom(ip1, "bob", lastChallenge.ChallengeID, key.signKeyLogin("bob", lastChallenge.ChallengeID, lastChallenge.Nonce)), http.StatusTooManyRequests, "rate_limited")
	still.decode(t, &body)
	if body.RetryAfterSec != 1 {
		t.Fatalf("retryAfterSec after 599s: want 1, got %d", body.RetryAfterSec)
	}

	// One second later the window has slid past every failure; both the
	// failure counter and the per-IP challenge bucket have freed up.
	e.clock.Advance(1 * time.Second)
	freshR := e.wantStatus(e.keyChallengeFrom(ip1, "bob"), http.StatusOK)
	var fresh challengeResult
	freshR.decode(t, &fresh)
	e.wantStatus(e.keyLoginFrom(ip1, "bob", fresh.ChallengeID, key.signKeyLogin("bob", fresh.ChallengeID, fresh.Nonce)), http.StatusOK)
}

// TestChallengeStoreCapAndPrune unit-tests the bounded in-memory challenge
// table: cap enforcement, eviction of the oldest entry, expiry pruning and
// single-use take().
func TestChallengeStoreCapAndPrune(t *testing.T) {
	clk := newFakeClock()
	cs := newChallengeStore(clk.Now)
	cs.max = 50

	if _, ok := cs.take("missing"); ok {
		t.Fatalf("unknown challenge must not be returned")
	}
	seen := make(map[string]bool)
	nonces := make(map[string]bool)
	var first keyChallenge
	for i := 0; i < 80; i++ {
		ch, err := cs.issue("alice")
		if err != nil {
			t.Fatalf("issue: %v", err)
		}
		if seen[ch.ID] || nonces[ch.Nonce] {
			t.Fatalf("duplicate challenge id or nonce")
		}
		seen[ch.ID] = true
		nonces[ch.Nonce] = true
		if i == 0 {
			first = ch
			clk.Advance(time.Millisecond) // give later entries a later expiry
		}
	}
	if cs.size() != 50 {
		t.Fatalf("table must be capped at 50, got %d", cs.size())
	}
	if got, ok := cs.take(first.ID); ok {
		t.Fatalf("the oldest challenge should have been evicted, still present: %+v", got)
	}
	// take() is single use.
	ch, _ := cs.issue("alice")
	got, ok := cs.take(ch.ID)
	if !ok || got.ID != ch.ID || got.Username != "alice" || got.Nonce != ch.Nonce {
		t.Fatalf("take returned wrong challenge: ok=%v got=%+v", ok, got)
	}
	if _, ok := cs.take(ch.ID); ok {
		t.Fatalf("take must be single use")
	}

	// Expired entries are pruned on issue and rejected by take.
	ch, _ = cs.issue("bob")
	clk.Advance(KeyChallengeTTL)
	if n := cs.size(); n == 0 {
		t.Fatalf("entries are expected to stay until pruned")
	}
	if _, ok := cs.take(ch.ID); ok {
		t.Fatalf("expired challenge must not be accepted")
	}
	ch, _ = cs.issue("bob")
	clk.Advance(KeyChallengeTTL)
	if _, err := cs.issue("carol"); err != nil {
		t.Fatalf("issue after expiry: %v", err)
	}
	if cs.size() != 1 {
		t.Fatalf("expired challenges should be pruned on issue, size=%d", cs.size())
	}
}

// ---------------------------------------------------------------------------
// /me display name, public key
// ---------------------------------------------------------------------------

func TestMyProfileDisplayName(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	bob, bobTok := e.createMember(admin, "bob", "Bob")

	// Baseline: /me is the 5-field shape.
	me := e.meOf(bobTok)
	if len(me) != 5 || me["id"] != bob.ID || me["username"] != "bob" || me["displayName"] != "Bob" || me["role"] != "member" || me["publicKey"] != "" {
		t.Fatalf("unexpected /me: %v", me)
	}

	// A message posted before the rename keeps its content; senderName is
	// joined live from users, so history shows the new name afterwards.
	first := e.wantStatus(e.post("/api/v1/chat/messages", bobTok, map[string]any{"channel": "general", "content": "改名前"}), http.StatusCreated)
	var m1 Message
	first.decode(t, &m1)
	if m1.SenderName != "Bob" {
		t.Fatalf("senderName before rename: %q", m1.SenderName)
	}

	patch := e.doReq(http.MethodPatch, "/api/v1/me", bobTok, map[string]any{"displayName": "  新名字  "}, nil)
	e.wantStatus(patch, http.StatusOK)
	var patched map[string]any
	patch.decode(t, &patched)
	if len(patched) != 5 || patched["displayName"] != "新名字" || patched["username"] != "bob" || patched["role"] != "member" || patched["publicKey"] != "" {
		t.Fatalf("PATCH /me response: %s", patch.text())
	}
	if got := e.meOf(bobTok)["displayName"]; got != "新名字" {
		t.Fatalf("/me after PATCH: %v", got)
	}
	if au := e.adminUserByUsername(admin, "bob"); au.DisplayName != "新名字" {
		t.Fatalf("admin list after PATCH: %q", au.DisplayName)
	}
	// Old message's senderName reflects the new name.
	hist := e.wantStatus(e.get("/api/v1/chat/messages?channel=general", bobTok), http.StatusOK)
	var hb struct {
		Messages []Message `json:"messages"`
	}
	hist.decode(t, &hb)
	if len(hb.Messages) != 1 || hb.Messages[0].ID != m1.ID || hb.Messages[0].SenderName != "新名字" || hb.Messages[0].Content != "改名前" {
		t.Fatalf("history after rename: %+v", hb.Messages)
	}
	// New messages use the new name too.
	second := e.wantStatus(e.post("/api/v1/chat/messages", bobTok, map[string]any{"channel": "general", "content": "改名后"}), http.StatusCreated)
	var m2 Message
	second.decode(t, &m2)
	if m2.SenderName != "新名字" {
		t.Fatalf("senderName after rename: %q", m2.SenderName)
	}

	// Boundary: exactly 64 runes is accepted.
	name64 := strings.Repeat("名", 64)
	e.wantStatus(e.doReq(http.MethodPatch, "/api/v1/me", bobTok, map[string]any{"displayName": name64}, nil), http.StatusOK)
	if got := e.meOf(bobTok)["displayName"]; got != name64 {
		t.Fatalf("64-char rename failed: %v", got)
	}

	// Validation: same rules as the admin display name (trim, 1..64, no control chars).
	badNames := []any{
		"",
		"   ",
		strings.Repeat("a", 65),
		"a\tb",
		"a\nb",
		"a\x00b",
		"a\x7fb",
		"a\u0085b", // C1 control (NEL)
		"\n",
		"\t   ",
	}
	for _, n := range badNames {
		e.wantError(e.doReq(http.MethodPatch, "/api/v1/me", bobTok, map[string]any{"displayName": n}, nil), http.StatusBadRequest, "invalid_display_name")
	}
	e.wantError(e.post("/api/v1/me", bobTok, map[string]any{"displayName": "x"}), http.StatusMethodNotAllowed, "method_not_allowed")
	e.wantError(e.doReq(http.MethodPatch, "/api/v1/me", bobTok, "{not json", nil), http.StatusBadRequest, "invalid_request")
	e.wantError(e.doReq(http.MethodPatch, "/api/v1/me", bobTok, map[string]any{}, nil), http.StatusBadRequest, "invalid_display_name")
	e.wantError(e.doReq(http.MethodPatch, "/api/v1/me", "", map[string]any{"displayName": "x"}, nil), http.StatusUnauthorized, "unauthorized")
	// displayName in the admin user creation endpoint also rejects control chars.
	e.wantError(e.post("/api/v1/admin/users", admin, map[string]any{
		"username": "ctrluser", "displayName": "bad\tname", "password": testMemberPassword, "role": "member",
	}), http.StatusBadRequest, "invalid_display_name")

	// Banned/disabled users cannot PATCH (session gone).
	e.wantStatus(e.post("/api/v1/admin/users/"+bob.ID+"/disable", admin, nil), http.StatusOK)
	e.wantError(e.doReq(http.MethodPatch, "/api/v1/me", bobTok, map[string]any{"displayName": "nope"}, nil), http.StatusUnauthorized, "unauthorized")
}

func TestMyProfileDisplayNameUpdatesWebSocketPresence(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	_, bobTok := e.createMember(admin, "bob", "Bob")

	adminConn, _ := e.joinFirst(admin, 1)
	bobConn, _ := e.joinFirst(bobTok, 2)
	// Admin still has the presence frame caused by bob coming online.
	online := e.expectPresence(adminConn, 2)
	if online[1].Username != "bob" || online[1].DisplayName != "Bob" {
		t.Fatalf("initial presence: %+v", online)
	}

	// Rename over HTTP: every connected client gets a presence frame with the
	// new display name (online list is renamed in place, no disconnect).
	e.wantStatus(e.doReq(http.MethodPatch, "/api/v1/me", bobTok, map[string]any{"displayName": "鲍勃"}, nil), http.StatusOK)
	admPres := e.expectPresence(adminConn, 2)
	bobPres := e.expectPresence(bobConn, 2)
	for name, online := range map[string][]onlineUser{"admin": admPres, "bob": bobPres} {
		if len(online) != 2 || online[0].Username != "admin" || online[1].Username != "bob" || online[1].DisplayName != "鲍勃" {
			t.Fatalf("%s presence after rename: %+v", name, online)
		}
	}

	// A chat message sent over WebSocket after the rename uses the new name,
	// and the connection is still alive.
	e.sendWS(bobConn, map[string]any{"type": "chat", "channel": "general", "content": "改名后的 WS 消息"})
	admMsg := e.nextFrameOfType(adminConn, "message")
	if admMsg.Message == nil || admMsg.Message.SenderName != "鲍勃" || admMsg.Message.Content != "改名后的 WS 消息" || admMsg.Message.SenderID == "" {
		t.Fatalf("WS message after rename: %s", string(admMsg.Raw))
	}
	bobMsg := e.nextFrameOfType(bobConn, "message")
	if bobMsg.Message == nil || bobMsg.Message.SenderName != "鲍勃" {
		t.Fatalf("sender copy after rename: %s", string(bobMsg.Raw))
	}
	// HTTP chat also reports the new name (history is joined from users); the
	// POST is broadcast to every WebSocket client as well.
	posted := e.wantStatus(e.post("/api/v1/chat/messages", admin, map[string]any{"channel": "general", "content": "管理员消息"}), http.StatusCreated)
	var pm Message
	posted.decode(t, &pm)
	if pm.SenderName != "管理员" {
		t.Fatalf("admin senderName: %q", pm.SenderName)
	}
	admBroadcast := e.nextFrameOfType(adminConn, "message")
	bobBroadcast := e.nextFrameOfType(bobConn, "message")
	for name, f := range map[string]testFrame{"admin": admBroadcast, "bob": bobBroadcast} {
		if f.Message == nil || f.Message.ID != pm.ID || f.Message.SenderName != "管理员" || f.Message.Content != "管理员消息" {
			t.Fatalf("%s broadcast of HTTP message: %s", name, string(f.Raw))
		}
	}
	h := e.wantStatus(e.get("/api/v1/chat/messages?channel=general", admin), http.StatusOK)
	var hb struct {
		Messages []Message `json:"messages"`
	}
	h.decode(t, &hb)
	if len(hb.Messages) != 2 || hb.Messages[0].SenderName != "鲍勃" || hb.Messages[1].SenderName != "管理员" {
		t.Fatalf("history senderName: %+v", hb.Messages)
	}

	// Renaming while offline broadcasts nothing and still works when the user
	// comes back online (fresh snapshot from the database).
	e.sendWS(bobConn, map[string]any{"type": "ping"})
	e.nextFrameOfType(bobConn, "pong")
	_ = bobConn.Close()
	admOffline := e.expectPresence(adminConn, 1)
	if len(admOffline) != 1 || admOffline[0].Username != "admin" {
		t.Fatalf("presence after bob left: %+v", admOffline)
	}
	e.wantStatus(e.doReq(http.MethodPatch, "/api/v1/me", bobTok, map[string]any{"displayName": "离线改名"}, nil), http.StatusOK)
	if e.srv.hub.UpdateDisplayName("no-such-user", "x") {
		t.Fatalf("UpdateDisplayName on an offline user must not report online")
	}
	// Reconnecting shows the latest display name from the database.
	bobAgain, _ := e.joinFirst(bobTok, 2)
	back := e.expectPresence(adminConn, 2)
	if len(back) != 2 || back[1].Username != "bob" || back[1].DisplayName != "离线改名" {
		t.Fatalf("presence after reconnect: %+v", back)
	}
	_ = bobAgain
}

func TestMyPublicKey(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	_, bobTok := e.createMember(admin, "bob", "Bob")
	key := newEdKeyPair(t)
	unpadded := strings.TrimRight(key.pub, "=")

	putKey := func(token, publicKey string) httpResult {
		return e.put("/api/v1/me/public-key", token, map[string]any{"publicKey": publicKey})
	}

	// Set (padded input).
	r := e.wantStatus(putKey(bobTok, key.pub), http.StatusOK)
	var ob map[string]any
	r.decode(t, &ob)
	if len(ob) != 1 || ob["publicKey"] != key.pub {
		t.Fatalf("PUT /me/public-key response: %s", r.text())
	}
	if got := e.meOf(bobTok)["publicKey"]; got != key.pub {
		t.Fatalf("/me publicKey after set: %v", got)
	}
	if au := e.adminUserByUsername(admin, "bob"); au.PublicKey != key.pub || !au.HasPublicKey {
		t.Fatalf("admin list after self-set: %+v", au)
	}

	// Unpadded 43-char input is accepted and canonicalised to 44 chars.
	r = e.wantStatus(putKey(bobTok, " "+unpadded+" "), http.StatusOK)
	ob = nil
	r.decode(t, &ob)
	if ob["publicKey"] != key.pub {
		t.Fatalf("unpadded key should be stored canonically: %s", r.text())
	}

	// Invalid keys are rejected and leave the stored key untouched.
	urlAlphabet := bytes.Repeat([]byte{0xfb}, 32) // '+' and '/' in std base64, '-' and '_' in URL-safe
	invalidKeys := []any{
		"abc",
		"not base64",
		base64.RawURLEncoding.EncodeToString(urlAlphabet),
		base64.URLEncoding.EncodeToString(urlAlphabet),
		base64.StdEncoding.EncodeToString(make([]byte, 31)),
		base64.StdEncoding.EncodeToString(make([]byte, 33)),
		strings.TrimRight(base64.StdEncoding.EncodeToString(make([]byte, 33)), "="), // 44 chars without '='
		base64.StdEncoding.EncodeToString(make([]byte, 32)) + "=",
	}
	for _, bad := range invalidKeys {
		e.wantError(putKey(bobTok, bad.(string)), http.StatusBadRequest, "invalid_public_key")
	}
	if got := e.meOf(bobTok)["publicKey"]; got != key.pub {
		t.Fatalf("failed PUT must not change the stored key: %v", got)
	}
	e.wantError(e.put("/api/v1/me/public-key", bobTok, "{not json"), http.StatusBadRequest, "invalid_request")
	e.wantError(e.put("/api/v1/me/public-key", "", map[string]any{"publicKey": key.pub}), http.StatusUnauthorized, "unauthorized")

	// With a key bound, key login works for this user.
	tok := e.keyLoginToken("bob", key)
	e.wantStatus(e.get("/api/v1/me", tok), http.StatusOK)

	// Empty string clears the key.
	r = e.wantStatus(putKey(bobTok, ""), http.StatusOK)
	ob = nil
	r.decode(t, &ob)
	if len(ob) != 1 || ob["publicKey"] != "" {
		t.Fatalf("clear response: %s", r.text())
	}
	if got := e.meOf(bobTok)["publicKey"]; got != "" {
		t.Fatalf("/me publicKey after clear: %v", got)
	}
	// Whitespace-only also clears.
	e.wantStatus(putKey(bobTok, key.pub), http.StatusOK)
	e.wantStatus(putKey(bobTok, "   "), http.StatusOK)
	if got := e.meOf(bobTok)["publicKey"]; got != "" {
		t.Fatalf("whitespace must clear the key: %v", got)
	}
	// Key login now fails with invalid_key_credentials.
	ch := e.keyChallengeOK("bob")
	e.wantError(e.keyLogin("bob", ch.ChallengeID, key.signKeyLogin("bob", ch.ChallengeID, ch.Nonce)), http.StatusUnauthorized, "invalid_key_credentials")
}

func TestAdminPublicKey(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	key := newEdKeyPair(t)
	unpadded := strings.TrimRight(key.pub, "=")

	// Create with an (unpadded) public key: canonicalised, hasPublicKey true.
	r := e.wantStatus(e.post("/api/v1/admin/users", admin, map[string]any{
		"username": "kay", "displayName": "Kay", "password": testMemberPassword, "role": "member", "publicKey": unpadded,
	}), http.StatusCreated)
	var kay AdminUser
	r.decode(t, &kay)
	if kay.PublicKey != key.pub || !kay.HasPublicKey {
		t.Fatalf("create with public key: %+v", kay)
	}
	// Create without publicKey: empty + hasPublicKey false.
	plain := e.createUser(admin, "plain", "Plain", "member", testMemberPassword)
	if plain.PublicKey != "" || plain.HasPublicKey {
		t.Fatalf("create without public key: %+v", plain)
	}
	// Create with an invalid public key: 400 and no user is created.
	e.wantError(e.post("/api/v1/admin/users", admin, map[string]any{
		"username": "badkey", "displayName": "Bad Key", "password": testMemberPassword, "role": "member", "publicKey": "not-a-key",
	}), http.StatusBadRequest, "invalid_public_key")
	if u, err := e.srv.store.getUserByUsername("badkey"); err == nil {
		t.Fatalf("user must not be created when publicKey is invalid: %+v", u)
	}

	// The user created with a key can log in with it right away.
	tok := e.keyLoginToken("kay", key)
	e.wantStatus(e.get("/api/v1/me", tok), http.StatusOK)

	// Admin set / clear public key.
	other := newEdKeyPair(t)
	set := e.bindKey(admin, plain.ID, other.pub)
	if set.PublicKey != other.pub || !set.HasPublicKey || set.ID != plain.ID || set.Username != "plain" {
		t.Fatalf("admin set public key response: %+v", set)
	}
	if au := e.adminUserByUsername(admin, "plain"); au.PublicKey != other.pub || !au.HasPublicKey {
		t.Fatalf("admin list after set: %+v", au)
	}
	// The user's /me reflects the admin-set key and key login works.
	ptok := e.login("plain", testMemberPassword)
	if got := e.meOf(ptok)["publicKey"]; got != other.pub {
		t.Fatalf("/me after admin set: %v", got)
	}
	tok = e.keyLoginToken("plain", other)
	e.wantStatus(e.get("/api/v1/me", tok), http.StatusOK)
	if tok == ptok {
		t.Fatalf("key login must create a new session")
	}

	// Clear.
	cleared := e.bindKey(admin, plain.ID, "")
	if cleared.PublicKey != "" || cleared.HasPublicKey {
		t.Fatalf("admin clear public key response: %+v", cleared)
	}
	ch := e.keyChallengeOK("plain")
	e.wantError(e.keyLogin("plain", ch.ChallengeID, other.signKeyLogin("plain", ch.ChallengeID, ch.Nonce)), http.StatusUnauthorized, "invalid_key_credentials")

	// Invalid key on the admin endpoint: 400, stored key unchanged.
	e.bindKey(admin, plain.ID, other.pub)
	e.wantError(e.post("/api/v1/admin/users/"+plain.ID+"/public-key", admin, map[string]any{"publicKey": "zzz"}), http.StatusBadRequest, "invalid_public_key")
	if au := e.adminUserByUsername(admin, "plain"); au.PublicKey != other.pub {
		t.Fatalf("failed admin set must not change the key: %+v", au)
	}

	// Unknown user -> 404 user_not_found.
	e.wantError(e.post("/api/v1/admin/users/"+uuid.NewString()+"/public-key", admin, map[string]any{"publicKey": other.pub}), http.StatusNotFound, "user_not_found")
	// Malformed body -> 400 invalid_request.
	e.wantError(e.post("/api/v1/admin/users/"+plain.ID+"/public-key", admin, "{not json"), http.StatusBadRequest, "invalid_request")

	// Authorization: members are forbidden, missing token is 401.
	_, memberTok := e.createMember(admin, "eve", "Eve")
	e.wantError(e.post("/api/v1/admin/users/"+plain.ID+"/public-key", memberTok, map[string]any{"publicKey": other.pub}), http.StatusForbidden, "forbidden")
	e.wantError(e.post("/api/v1/admin/users/"+plain.ID+"/public-key", "", map[string]any{"publicKey": other.pub}), http.StatusUnauthorized, "unauthorized")
}

// TestUsersPublicKeyMigration opens a database created with the v1 schema (no
// users.public_key column) and verifies the startup ALTER TABLE migration and
// that every existing row keeps working.
func TestUsersPublicKeyMigration(t *testing.T) {
	cfg, clock, _ := testConfig(t)
	dbPath := filepath.Join(cfg.DataDir, "crew.db")

	// Build a v1 database by hand: old users table, no public_key column.
	oldDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open old db: %v", err)
	}
	oldSchema := `
CREATE TABLE users (
	id TEXT PRIMARY KEY,
	username TEXT UNIQUE NOT NULL,
	display_name TEXT NOT NULL,
	password_hash TEXT NOT NULL,
	role TEXT NOT NULL CHECK(role IN ('admin','member')),
	disabled INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	last_login_at TEXT
);`
	if _, err := oldDB.Exec(oldSchema); err != nil {
		t.Fatalf("create old schema: %v", err)
	}
	adminHash, err := bcrypt.GenerateFromPassword([]byte(testAdminPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	memberHash, err := bcrypt.GenerateFromPassword([]byte(testMemberPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	const adminID, memberID = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	if _, err := oldDB.Exec(`INSERT INTO users(id, username, display_name, password_hash, role, disabled, created_at, last_login_at) VALUES(?,?,?,?,?,0,?,NULL)`,
		adminID, "admin", "老管理员", string(adminHash), "admin", "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("insert old admin: %v", err)
	}
	if _, err := oldDB.Exec(`INSERT INTO users(id, username, display_name, password_hash, role, disabled, created_at, last_login_at) VALUES(?,?,?,?,?,0,?,NULL)`,
		memberID, "olduser", "老用户", string(memberHash), "member", "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("insert old member: %v", err)
	}
	if err := oldDB.Close(); err != nil {
		t.Fatalf("close old db: %v", err)
	}

	// Boot with the v1 database: migration adds the column at startup.
	srv, err := New(cfg)
	if err != nil {
		t.Fatalf("New on v1 database: %v", err)
	}
	e := &testEnv{t: t, srv: srv, clock: clock, cfg: cfg}

	// users.public_key exists and existing rows default to ''.
	hasCol := false
	rows, err := srv.store.db.Query(`PRAGMA table_info(users)`)
	if err != nil {
		t.Fatalf("table_info: %v", err)
	}
	for rows.Next() {
		var (
			cid       int
			name      string
			ctype     string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dfltValue, &pk); err != nil {
			t.Fatalf("scan table_info: %v", err)
		}
		if name == "public_key" {
			hasCol = true
		}
	}
	rows.Close()
	if !hasCol {
		t.Fatalf("migration did not add users.public_key")
	}
	var oldKey string
	if err := srv.store.db.QueryRow(`SELECT public_key FROM users WHERE id = ?`, adminID).Scan(&oldKey); err != nil || oldKey != "" {
		t.Fatalf("existing row public_key default: %q err=%v", oldKey, err)
	}
	// Old rows are preserved (count is still 2: no bootstrap admin was created).
	if n, _ := srv.store.countUsers(); n != 2 {
		t.Fatalf("user count after migration: want 2, got %d", n)
	}

	// Start the real HTTP stack on top of the migrated server.
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { _ = srv.Close() })
	t.Cleanup(func() { ts.Close() })
	e.ts = ts

	// Old admin logs in with the old password; /me shows publicKey "".
	adminTok := e.login(testAdminUser, testAdminPassword)
	me := e.meOf(adminTok)
	if len(me) != 5 || me["id"] != adminID || me["displayName"] != "老管理员" || me["publicKey"] != "" {
		t.Fatalf("migrated admin /me: %v", me)
	}
	if au := e.adminUserByUsername(adminTok, "admin"); au.PublicKey != "" || au.HasPublicKey {
		t.Fatalf("migrated admin list entry: %+v", au)
	}
	if au := e.adminUserByUsername(adminTok, "olduser"); au.PublicKey != "" || au.HasPublicKey || au.DisplayName != "老用户" {
		t.Fatalf("migrated member list entry: %+v", au)
	}
	// The migrated member can log in with the password and chat.
	oldTok := e.login("olduser", testMemberPassword)
	e.wantStatus(e.post("/api/v1/chat/messages", oldTok, map[string]any{"channel": "general", "content": "迁移后的消息"}), http.StatusCreated)

	// Binding a key to a migrated row works and enables key login.
	key := newEdKeyPair(t)
	e.bindKey(adminTok, memberID, key.pub)
	if got := e.meOf(oldTok)["publicKey"]; got != key.pub {
		t.Fatalf("migrated member /me after binding: %v", got)
	}
	tok := e.keyLoginToken("olduser", key)
	e.wantStatus(e.get("/api/v1/me", tok), http.StatusOK)

	// New users can still be created on the migrated database.
	e.createUser(adminTok, "newbie", "Newbie", "member", testMemberPassword)

	// Re-running New (restart) is idempotent and keeps the bound key.
	if err := srv.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	srv2, err := New(cfg)
	if err != nil {
		t.Fatalf("second New on migrated database: %v", err)
	}
	defer func() { _ = srv2.Close() }()
	u, err := srv2.store.getUserByUsername("olduser")
	if err != nil || u.PublicKey != key.pub {
		t.Fatalf("bound key lost after restart: %+v err=%v", u, err)
	}
}
