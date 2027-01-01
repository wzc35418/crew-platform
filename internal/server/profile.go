package server

import (
	"errors"
	"net/http"
	"strings"
)

// handlePatchMe implements PATCH /api/v1/me: change the caller's own display
// name. The new name is used by chat history (senderName is joined from the
// users table), by messages the user sends over WebSocket afterwards, and in
// the WebSocket online table (renamed in place + presence broadcast).
func (s *Server) handlePatchMe(w http.ResponseWriter, r *http.Request) {
	info := authFrom(r)
	var req struct {
		DisplayName string `json:"displayName"`
	}
	if ae := decodeJSONBody(w, r, &req); ae != nil {
		writeError(w, ae)
		return
	}
	displayName, ae := validateDisplayName(req.DisplayName)
	if ae != nil {
		writeError(w, ae)
		return
	}
	u, err := s.store.updateUserDisplayName(info.user.ID, displayName)
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, errUnauthorized)
			return
		}
		s.internalError(w, r, err)
		return
	}
	// Refresh the live online table for this user and notify every client.
	s.hub.UpdateDisplayName(u.ID, u.DisplayName)
	writeJSON(w, http.StatusOK, u.me())
}

// handlePutMyPublicKey implements PUT /api/v1/me/public-key: bind or clear
// the caller's Ed25519 login public key. An empty string clears it.
func (s *Server) handlePutMyPublicKey(w http.ResponseWriter, r *http.Request) {
	info := authFrom(r)
	var req struct {
		PublicKey string `json:"publicKey"`
	}
	if ae := decodeJSONBody(w, r, &req); ae != nil {
		writeError(w, ae)
		return
	}
	canonical, ae := canonicalPublicKeyOrClear(req.PublicKey)
	if ae != nil {
		writeError(w, ae)
		return
	}
	if _, err := s.store.setUserPublicKey(info.user.ID, canonical); err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, errUnauthorized)
			return
		}
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		PublicKey string `json:"publicKey"`
	}{PublicKey: canonical})
}

// canonicalPublicKeyOrClear validates an optional Ed25519 login public key.
// An empty (or whitespace-only) value clears the key and yields "". Otherwise
// the key must decode to exactly 32 bytes; the canonical padded standard
// base64 form is returned for storage.
func canonicalPublicKeyOrClear(raw string) (string, *apiErr) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	key, ok := parseBase64Key32(raw)
	if !ok {
		return "", newAPIErr(http.StatusBadRequest, "invalid_public_key", "publicKey 必须是 32 字节 Ed25519 公钥的标准 base64 编码（44 字符带填充或 43 字符无填充）")
	}
	return key, nil
}
