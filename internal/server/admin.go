package server

import (
	"errors"
	"net/http"
	"strings"
	"unicode"

	"golang.org/x/crypto/bcrypt"
)

// validatePassword enforces the admin password policy: at least 10 characters
// and no more than bcrypt's 72 byte input limit.
func validatePassword(password string) *apiErr {
	if runeLen(password) < 10 {
		return newAPIErr(http.StatusBadRequest, "invalid_password", "密码至少需要 10 个字符")
	}
	if len(password) > maxPasswordBytes {
		return newAPIErr(http.StatusBadRequest, "invalid_password", "密码过长（最多 72 字节）")
	}
	return nil
}

// validateDisplayName trims, checks 1..64 characters and rejects control
// characters (C0/C1, including newlines and tabs). Shared by admin user
// creation and PATCH /api/v1/me.
func validateDisplayName(raw string) (string, *apiErr) {
	name := strings.TrimSpace(raw)
	if name == "" || runeLen(name) > 64 {
		return "", newAPIErr(http.StatusBadRequest, "invalid_display_name", "displayName 长度需为 1..64 个字符")
	}
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", newAPIErr(http.StatusBadRequest, "invalid_display_name", "displayName 不能包含控制字符")
	}
	return name, nil
}

type adminUserListResponse struct {
	Users []AdminUser `json:"users"`
}

// handleAdminListUsers implements GET /api/v1/admin/users.
func (s *Server) handleAdminListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.store.listUsers()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]AdminUser, 0, len(users))
	for _, u := range users {
		out = append(out, u.admin())
	}
	writeJSON(w, http.StatusOK, adminUserListResponse{Users: out})
}

// handleAdminCreateUser implements POST /api/v1/admin/users. This is the only
// way accounts come into existence — there is no self-service registration.
func (s *Server) handleAdminCreateUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
		Password    string `json:"password"`
		Role        string `json:"role"`
		// PublicKey is optional since v2: an Ed25519 login public key
		// (32 bytes, standard base64). Empty / omitted means "not bound".
		PublicKey string `json:"publicKey"`
	}
	if ae := decodeJSONBody(w, r, &req); ae != nil {
		writeError(w, ae)
		return
	}
	username := strings.TrimSpace(req.Username)
	if !usernameRe.MatchString(username) {
		writeError(w, newAPIErr(http.StatusBadRequest, "invalid_username", "username 需匹配 [a-z0-9][a-z0-9._-]{2,31}（3..32 个字符）"))
		return
	}
	displayName, ae := validateDisplayName(req.DisplayName)
	if ae != nil {
		writeError(w, ae)
		return
	}
	role := strings.TrimSpace(req.Role)
	if role == "" {
		role = "member"
	}
	if role != "admin" && role != "member" {
		writeError(w, newAPIErr(http.StatusBadRequest, "invalid_role", "role 必须为 admin 或 member"))
		return
	}
	if ae := validatePassword(req.Password); ae != nil {
		writeError(w, ae)
		return
	}
	publicKey, ae := canonicalPublicKeyOrClear(req.PublicKey)
	if ae != nil {
		writeError(w, ae)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), s.bcryptCost)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	u := userRecord{
		ID:          newID(),
		Username:    username,
		DisplayName: displayName,
		Role:        role,
		PublicKey:   publicKey,
		CreatedAt:   formatTime(s.now()),
	}
	if err := s.store.createUser(u, string(hash)); err != nil {
		if errors.Is(err, errUsernameTaken) {
			writeError(w, newAPIErr(http.StatusConflict, "username_taken", "用户名已存在"))
			return
		}
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, u.admin())
}

// handleAdminSetUserPublicKey implements POST /api/v1/admin/users/{id}/public-key
// (v2): bind or clear (empty string) a user's Ed25519 login public key and
// return the updated AdminUser.
func (s *Server) handleAdminSetUserPublicKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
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
	u, err := s.store.setUserPublicKey(id, canonical)
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, newAPIErr(http.StatusNotFound, "user_not_found", "用户不存在"))
			return
		}
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, u.admin())
}

// handleAdminDisableUser implements POST /api/v1/admin/users/{id}/disable.
// Disabling revokes all sessions and VPN peers and closes live WebSocket
// connections. The last active admin cannot be disabled.
func (s *Server) handleAdminDisableUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	u, err := s.store.disableUser(id, formatTime(s.now()))
	if err != nil {
		switch {
		case errors.Is(err, errNotFound):
			writeError(w, newAPIErr(http.StatusNotFound, "user_not_found", "用户不存在"))
		case errors.Is(err, errLastAdmin):
			writeError(w, newAPIErr(http.StatusBadRequest, "last_admin", "不能禁用最后一个管理员"))
		default:
			s.internalError(w, r, err)
		}
		return
	}
	// Close any remaining WebSocket connections of the user (sessions and peers
	// were already removed in the same transaction).
	s.hub.DisconnectUser(id)
	// Disabling revoked the user's active VPN peers, so refresh the optional
	// WireGuard server config as well.
	s.syncWireGuard("user-disable")
	writeJSON(w, http.StatusOK, u.admin())
}

// handleAdminEnableUser implements POST /api/v1/admin/users/{id}/enable.
func (s *Server) handleAdminEnableUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	u, err := s.store.enableUser(id)
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, newAPIErr(http.StatusNotFound, "user_not_found", "用户不存在"))
			return
		}
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, u.admin())
}

// handleAdminResetPassword implements POST /api/v1/admin/users/{id}/reset-password.
// All of the user's sessions are removed and their WebSocket connections are
// closed, so a password reset also ends any existing login.
func (s *Server) handleAdminResetPassword(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Password string `json:"password"`
	}
	if ae := decodeJSONBody(w, r, &req); ae != nil {
		writeError(w, ae)
		return
	}
	if ae := validatePassword(req.Password); ae != nil {
		writeError(w, ae)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), s.bcryptCost)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if err := s.store.setUserPassword(id, string(hash)); err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, newAPIErr(http.StatusNotFound, "user_not_found", "用户不存在"))
			return
		}
		s.internalError(w, r, err)
		return
	}
	s.hub.DisconnectUser(id)
	writeNoContent(w)
}

// handleAdminSetRole implements POST /api/v1/admin/users/{id}/role.
func (s *Server) handleAdminSetRole(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Role string `json:"role"`
	}
	if ae := decodeJSONBody(w, r, &req); ae != nil {
		writeError(w, ae)
		return
	}
	role := strings.TrimSpace(req.Role)
	if role != "admin" && role != "member" {
		writeError(w, newAPIErr(http.StatusBadRequest, "invalid_role", "role 必须为 admin 或 member"))
		return
	}
	u, err := s.store.setUserRole(id, role)
	if err != nil {
		switch {
		case errors.Is(err, errNotFound):
			writeError(w, newAPIErr(http.StatusNotFound, "user_not_found", "用户不存在"))
		case errors.Is(err, errLastAdmin):
			writeError(w, newAPIErr(http.StatusBadRequest, "last_admin", "不能降级最后一个管理员"))
		default:
			s.internalError(w, r, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, u.admin())
}

// handleAdminCreateChannel implements POST /api/v1/admin/channels.
// id is optional (name is used as id); name is optional (id is used as name).
func (s *Server) handleAdminCreateChannel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if ae := decodeJSONBody(w, r, &req); ae != nil {
		writeError(w, ae)
		return
	}
	id := strings.TrimSpace(req.ID)
	name := strings.TrimSpace(req.Name)
	description := strings.TrimSpace(req.Description)
	if id == "" {
		id = name
	}
	if name == "" {
		name = id
	}
	if !channelIDRe.MatchString(id) {
		writeError(w, newAPIErr(http.StatusBadRequest, "invalid_channel", "频道 id 需匹配 [a-z0-9][a-z0-9_-]{1,31}（2..32 个字符）"))
		return
	}
	if runeLen(name) > 64 {
		writeError(w, newAPIErr(http.StatusBadRequest, "invalid_channel", "频道名称不能超过 64 个字符"))
		return
	}
	if runeLen(description) > 500 {
		writeError(w, newAPIErr(http.StatusBadRequest, "invalid_channel", "频道描述不能超过 500 个字符"))
		return
	}
	ch := Channel{ID: id, Name: name, Description: description}
	if err := s.store.createChannel(ch, formatTime(s.now())); err != nil {
		if errors.Is(err, errChannelExists) {
			writeError(w, newAPIErr(http.StatusConflict, "channel_exists", "频道 id 已存在"))
			return
		}
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, ch)
}
