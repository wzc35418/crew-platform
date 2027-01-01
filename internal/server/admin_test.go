package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestAdminUserLifecycle(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	adminID := e.adminUserID(admin)

	// --- list -------------------------------------------------------------
	list := e.wantStatus(e.get("/api/v1/admin/users", admin), http.StatusOK)
	var listed struct {
		Users []map[string]any `json:"users"`
	}
	list.decode(t, &listed)
	if len(listed.Users) != 1 {
		t.Fatalf("want exactly the bootstrap admin, got %d users", len(listed.Users))
	}
	first := listed.Users[0]
	wantKeys := []string{"id", "username", "displayName", "role", "disabled", "createdAt", "lastLoginAt", "publicKey", "hasPublicKey"}
	for _, k := range wantKeys {
		if _, ok := first[k]; !ok {
			t.Fatalf("admin user object missing %q: %v", k, first)
		}
	}
	if len(first) != len(wantKeys) {
		t.Fatalf("admin user object has unexpected keys: %v", first)
	}
	if first["username"] != testAdminUser || first["role"] != "admin" || first["disabled"] != false {
		t.Fatalf("unexpected admin row: %v", first)
	}
	if first["publicKey"] != "" || first["hasPublicKey"] != false {
		t.Fatalf("bootstrap admin should have no public key: %v", first)
	}
	if first["lastLoginAt"] == nil {
		t.Fatalf("admin lastLoginAt should be set after login: %v", first)
	}

	// --- create -----------------------------------------------------------
	alice := e.createUser(admin, "alice", "Alice", "member", testMemberPassword)
	if alice.Username != "alice" || alice.DisplayName != "Alice" || alice.Role != "member" || alice.Disabled {
		t.Fatalf("unexpected created user: %+v", alice)
	}
	if _, err := uuid.Parse(alice.ID); err != nil {
		t.Fatalf("created user id is not a UUID: %q", alice.ID)
	}
	if alice.CreatedAt != formatTime(e.clock.Now()) {
		t.Fatalf("createdAt: want %q, got %q", formatTime(e.clock.Now()), alice.CreatedAt)
	}
	if alice.LastLoginAt != nil {
		t.Fatalf("new user lastLoginAt should be null, got %v", *alice.LastLoginAt)
	}
	// Raw JSON: lastLoginAt must be present and null.
	rawCreate := e.post("/api/v1/admin/users", admin, map[string]any{
		"username": "bob", "displayName": "Bob", "password": testMemberPassword, "role": "member",
	})
	e.wantStatus(rawCreate, http.StatusCreated)
	if !strings.Contains(rawCreate.text(), `"lastLoginAt":null`) {
		t.Fatalf("created user JSON should contain lastLoginAt:null: %s", rawCreate.text())
	}
	// Default role is member when omitted.
	carolRaw := e.post("/api/v1/admin/users", admin, map[string]any{
		"username": "carol", "displayName": "Carol", "password": testMemberPassword,
	})
	e.wantStatus(carolRaw, http.StatusCreated)
	var carol AdminUser
	carolRaw.decode(t, &carol)
	if carol.Role != "member" {
		t.Fatalf("omitted role should default to member, got %q", carol.Role)
	}

	// Duplicate username -> 409.
	e.wantError(e.post("/api/v1/admin/users", admin, map[string]any{
		"username": "alice", "displayName": "Alice 2", "password": testMemberPassword, "role": "member",
	}), http.StatusConflict, "username_taken")

	// --- validation: username --------------------------------------------
	for _, name := range []string{"", "ab", "A", "Alice", "ALICE", "a.b c", ".abc", "-abc", "_abc", "ab/cd", "a@bc", strings.Repeat("a", 33)} {
		r := e.post("/api/v1/admin/users", admin, map[string]any{
			"username": name, "displayName": "X", "password": testMemberPassword, "role": "member",
		})
		e.wantError(r, http.StatusBadRequest, "invalid_username")
	}
	// Boundary usernames that are valid: 3 chars, 32 chars, dots/underscores/dashes.
	for _, name := range []string{"abc", "a.b-c_d", "a" + strings.Repeat("b", 31)} {
		e.createUser(admin, name, "边界用户", "member", testMemberPassword)
	}

	// --- validation: password --------------------------------------------
	for _, pw := range []string{"", "123456789", strings.Repeat("x", 73)} {
		e.wantError(e.post("/api/v1/admin/users", admin, map[string]any{
			"username": "pwcheck", "displayName": "PW", "password": pw, "role": "member",
		}), http.StatusBadRequest, "invalid_password")
	}
	// Exactly 10 characters is accepted.
	e.createUser(admin, "tenchars", "Ten", "member", "0123456789")

	// --- validation: displayName -----------------------------------------
	for _, dn := range []string{"", "   ", strings.Repeat("名", 65)} {
		e.wantError(e.post("/api/v1/admin/users", admin, map[string]any{
			"username": "dncheck", "displayName": dn, "password": testMemberPassword, "role": "member",
		}), http.StatusBadRequest, "invalid_display_name")
	}

	// --- validation: role / JSON -----------------------------------------
	e.wantError(e.post("/api/v1/admin/users", admin, map[string]any{
		"username": "rolecheck", "displayName": "R", "password": testMemberPassword, "role": "owner",
	}), http.StatusBadRequest, "invalid_role")
	e.wantError(e.post("/api/v1/admin/users", admin, "{not json"), http.StatusBadRequest, "invalid_request")
	e.wantError(e.post("/api/v1/admin/users", admin, map[string]any{"username": 123, "displayName": "X"}), http.StatusBadRequest, "invalid_request")
	// Failed validations must not have created any of those usernames.
	for _, name := range []string{"pwcheck", "dncheck", "rolecheck"} {
		e.wantError(e.loginResult(name, testMemberPassword), http.StatusUnauthorized, "invalid_credentials")
	}

	// --- member login + token --------------------------------------------
	aliceTok := e.login("alice", testMemberPassword)
	me := e.wantStatus(e.get("/api/v1/me", aliceTok), http.StatusOK)
	var meUser PublicUser
	me.decode(t, &meUser)
	if meUser.ID != alice.ID || meUser.Username != "alice" || meUser.Role != "member" || meUser.DisplayName != "Alice" {
		t.Fatalf("unexpected member /me: %+v", meUser)
	}

	// --- reset password ---------------------------------------------------
	// Short password rejected; user unchanged.
	e.wantError(e.post("/api/v1/admin/users/"+alice.ID+"/reset-password", admin, map[string]any{"password": "short"}), http.StatusBadRequest, "invalid_password")
	e.wantStatus(e.loginResult("alice", testMemberPassword), http.StatusOK)
	// Valid reset: 204, no body, old password rejected, existing sessions killed.
	const newPassword = "Alice-New-Password-2026"
	resetResp := e.wantStatus(e.post("/api/v1/admin/users/"+alice.ID+"/reset-password", admin, map[string]any{"password": newPassword}), http.StatusNoContent)
	if len(resetResp.Body) != 0 {
		t.Fatalf("reset-password 204 must have no body: %q", resetResp.Body)
	}
	e.wantError(e.loginResult("alice", testMemberPassword), http.StatusUnauthorized, "invalid_credentials")
	e.wantError(e.get("/api/v1/me", aliceTok), http.StatusUnauthorized, "unauthorized")
	aliceTok = e.login("alice", newPassword)
	e.wantStatus(e.get("/api/v1/me", aliceTok), http.StatusOK)

	// --- role changes -----------------------------------------------------
	promote := e.wantStatus(e.post("/api/v1/admin/users/"+alice.ID+"/role", admin, map[string]any{"role": "admin"}), http.StatusOK)
	var promoted AdminUser
	promote.decode(t, &promoted)
	if promoted.Role != "admin" {
		t.Fatalf("promote failed: %+v", promoted)
	}
	// The existing token now carries admin rights (role is read from the DB per request).
	e.wantStatus(e.get("/api/v1/admin/users", aliceTok), http.StatusOK)
	demote := e.wantStatus(e.post("/api/v1/admin/users/"+alice.ID+"/role", admin, map[string]any{"role": "member"}), http.StatusOK)
	var demoted AdminUser
	demote.decode(t, &demoted)
	if demoted.Role != "member" {
		t.Fatalf("demote failed: %+v", demoted)
	}
	e.wantError(e.get("/api/v1/admin/users", aliceTok), http.StatusForbidden, "forbidden")
	e.wantError(e.post("/api/v1/admin/users/"+alice.ID+"/role", admin, map[string]any{"role": "owner"}), http.StatusBadRequest, "invalid_role")

	// --- disable / enable -------------------------------------------------
	dis := e.wantStatus(e.post("/api/v1/admin/users/"+alice.ID+"/disable", admin, nil), http.StatusOK)
	var disabled AdminUser
	dis.decode(t, &disabled)
	if !disabled.Disabled {
		t.Fatalf("disable did not set disabled=true: %s", dis.text())
	}
	e.wantError(e.loginResult("alice", newPassword), http.StatusForbidden, "account_disabled")
	e.wantError(e.get("/api/v1/me", aliceTok), http.StatusUnauthorized, "unauthorized")
	// Disabling again is idempotent.
	e.wantStatus(e.post("/api/v1/admin/users/"+alice.ID+"/disable", admin, nil), http.StatusOK)

	en := e.wantStatus(e.post("/api/v1/admin/users/"+alice.ID+"/enable", admin, nil), http.StatusOK)
	var enabled AdminUser
	en.decode(t, &enabled)
	if enabled.Disabled {
		t.Fatalf("enable did not clear disabled: %s", en.text())
	}
	// Enabling again is idempotent.
	e.wantStatus(e.post("/api/v1/admin/users/"+alice.ID+"/enable", admin, nil), http.StatusOK)
	aliceTok = e.login("alice", newPassword)
	e.wantStatus(e.get("/api/v1/me", aliceTok), http.StatusOK)

	// --- unknown ids -> 404 ------------------------------------------------
	missing := uuid.NewString()
	e.wantError(e.post("/api/v1/admin/users/"+missing+"/disable", admin, nil), http.StatusNotFound, "user_not_found")
	e.wantError(e.post("/api/v1/admin/users/"+missing+"/enable", admin, nil), http.StatusNotFound, "user_not_found")
	e.wantError(e.post("/api/v1/admin/users/"+missing+"/reset-password", admin, map[string]any{"password": newPassword}), http.StatusNotFound, "user_not_found")
	e.wantError(e.post("/api/v1/admin/users/"+missing+"/role", admin, map[string]any{"role": "member"}), http.StatusNotFound, "user_not_found")
	// Unknown id with an invalid password: field validation happens first.
	e.wantError(e.post("/api/v1/admin/users/"+missing+"/reset-password", admin, map[string]any{"password": "short"}), http.StatusBadRequest, "invalid_password")

	// --- member cannot use admin endpoints --------------------------------
	bobTok := e.login("bob", testMemberPassword)
	adminGET := []string{"/api/v1/admin/users", "/api/v1/admin/channels", "/api/v1/admin/vpn/peers"}
	for _, p := range adminGET {
		e.wantError(e.get(p, bobTok), http.StatusForbidden, "forbidden")
		e.wantError(e.get(p, ""), http.StatusUnauthorized, "unauthorized")
	}
	memberPosts := []struct {
		path string
		body any
	}{
		{"/api/v1/admin/users", map[string]any{"username": "eve", "displayName": "Eve", "password": testMemberPassword, "role": "admin"}},
		{"/api/v1/admin/users/" + adminID + "/disable", nil},
		{"/api/v1/admin/users/" + adminID + "/role", map[string]any{"role": "member"}},
		{"/api/v1/admin/channels", map[string]any{"id": "hacked", "name": "hacked"}},
		{"/api/v1/admin/catalog", map[string]any{"slug": "hacked", "title": "Hacked"}},
		{"/api/v1/admin/vpn/peers/revoke-all", nil},
	}
	for _, c := range memberPosts {
		e.wantError(e.post(c.path, bobTok, c.body), http.StatusForbidden, "forbidden")
	}
	e.wantError(e.del("/api/v1/admin/catalog/hacked", bobTok), http.StatusForbidden, "forbidden")
	e.wantError(e.put("/api/v1/admin/catalog/hacked", bobTok, map[string]any{"title": "x"}), http.StatusForbidden, "forbidden")

	// None of the forbidden attempts changed anything.
	finalList := e.wantStatus(e.get("/api/v1/admin/users", admin), http.StatusOK)
	var final struct {
		Users []AdminUser `json:"users"`
	}
	finalList.decode(t, &final)
	for _, u := range final.Users {
		if u.Username == "eve" {
			t.Fatalf("a member managed to create a user")
		}
	}
	adminRow := e.findUser(t, admin, adminID)
	if adminRow.Role != "admin" || adminRow.Disabled {
		t.Fatalf("forbidden attempts changed the admin account: %+v", adminRow)
	}
}

// adminUserID resolves the bootstrap admin's id via /api/v1/me.
func (e *testEnv) adminUserID(token string) string {
	e.t.Helper()
	r := e.wantStatus(e.get("/api/v1/me", token), http.StatusOK)
	var u PublicUser
	r.decode(e.t, &u)
	return u.ID
}

func (e *testEnv) findUser(t *testing.T, adminTok, id string) AdminUser {
	t.Helper()
	r := e.wantStatus(e.get("/api/v1/admin/users", adminTok), http.StatusOK)
	var list struct {
		Users []AdminUser `json:"users"`
	}
	r.decode(t, &list)
	for _, u := range list.Users {
		if u.ID == id {
			return u
		}
	}
	t.Fatalf("user %s not found in admin list", id)
	return AdminUser{}
}

func TestLastAdminProtection(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	adminID := e.adminUserID(admin)

	// The only active admin cannot be disabled or demoted.
	e.wantError(e.post("/api/v1/admin/users/"+adminID+"/disable", admin, nil), http.StatusBadRequest, "last_admin")
	e.wantError(e.post("/api/v1/admin/users/"+adminID+"/role", admin, map[string]any{"role": "member"}), http.StatusBadRequest, "last_admin")
	// A no-op role change (admin -> admin) is still allowed for the last admin.
	e.wantStatus(e.post("/api/v1/admin/users/"+adminID+"/role", admin, map[string]any{"role": "admin"}), http.StatusOK)
	// The admin is still active.
	row := e.findUser(t, admin, adminID)
	if row.Role != "admin" || row.Disabled {
		t.Fatalf("last-admin protection failed: %+v", row)
	}

	// With a second admin, one of them can be demoted.
	root2 := e.createUser(admin, "root2", "Root Two", "admin", testMemberPassword)
	root2Tok := e.login("root2", testMemberPassword)
	demoted := e.wantStatus(e.post("/api/v1/admin/users/"+root2.ID+"/role", admin, map[string]any{"role": "member"}), http.StatusOK)
	var d AdminUser
	demoted.decode(t, &d)
	if d.Role != "member" {
		t.Fatalf("second admin should be demotable: %s", demoted.text())
	}
	e.wantError(e.get("/api/v1/admin/users", root2Tok), http.StatusForbidden, "forbidden")
	// Back to a single active admin -> protected again.
	e.wantError(e.post("/api/v1/admin/users/"+adminID+"/disable", admin, nil), http.StatusBadRequest, "last_admin")

	// Promote root2 again, then the bootstrap admin disables themselves: allowed.
	e.wantStatus(e.post("/api/v1/admin/users/"+root2.ID+"/role", admin, map[string]any{"role": "admin"}), http.StatusOK)
	root2Tok = e.login("root2", testMemberPassword)
	root2ID := root2.ID
	disabledSelf := e.wantStatus(e.post("/api/v1/admin/users/"+adminID+"/disable", admin, nil), http.StatusOK)
	var ds AdminUser
	disabledSelf.decode(t, &ds)
	if !ds.Disabled {
		t.Fatalf("admin should be disabled when another admin exists")
	}
	// The old admin token is dead.
	e.wantError(e.get("/api/v1/me", admin), http.StatusUnauthorized, "unauthorized")
	// root2 is now the last active admin and is protected.
	e.wantError(e.post("/api/v1/admin/users/"+root2ID+"/disable", root2Tok, nil), http.StatusBadRequest, "last_admin")
	e.wantError(e.post("/api/v1/admin/users/"+root2ID+"/role", root2Tok, map[string]any{"role": "member"}), http.StatusBadRequest, "last_admin")
	// Demoting the disabled ex-admin is allowed (it is not an active admin).
	exDemoted := e.wantStatus(e.post("/api/v1/admin/users/"+adminID+"/role", root2Tok, map[string]any{"role": "member"}), http.StatusOK)
	var ex AdminUser
	exDemoted.decode(t, &ex)
	if ex.Role != "member" || !ex.Disabled {
		t.Fatalf("disabled ex-admin should be demotable: %s", exDemoted.text())
	}
	// Re-enable the ex-admin as a plain member: root2 is still protected, then
	// promote ex-admin and demote root2 (two active admins).
	e.wantStatus(e.post("/api/v1/admin/users/"+adminID+"/enable", root2Tok, nil), http.StatusOK)
	e.wantStatus(e.post("/api/v1/admin/users/"+adminID+"/role", root2Tok, map[string]any{"role": "admin"}), http.StatusOK)
	demoteRoot2 := e.wantStatus(e.post("/api/v1/admin/users/"+root2ID+"/role", root2Tok, map[string]any{"role": "member"}), http.StatusOK)
	var dr AdminUser
	demoteRoot2.decode(t, &dr)
	if dr.Role != "member" {
		t.Fatalf("root2 demotion with two active admins failed: %s", demoteRoot2.text())
	}
	// root2 lost admin access immediately (their own token was used for the call).
	e.wantError(e.get("/api/v1/admin/users", root2Tok), http.StatusForbidden, "forbidden")

	// The original admin is active again and is now the only active admin;
	// their old token died when they were disabled, so log in fresh.
	admin = e.login(testAdminUser, testAdminPassword)
	e.wantError(e.post("/api/v1/admin/users/"+adminID+"/disable", admin, nil), http.StatusBadRequest, "last_admin")

	// A disabled admin does not count as an active admin: promote and disable
	// a third admin, then disable the last active one is still refused.
	root3 := e.createUser(admin, "root3", "Root Three", "admin", testMemberPassword)
	root3Tok := e.login("root3", testMemberPassword)
	e.wantStatus(e.post("/api/v1/admin/users/"+root3.ID+"/disable", admin, nil), http.StatusOK)
	e.wantError(e.get("/api/v1/admin/users", root3Tok), http.StatusUnauthorized, "unauthorized")
	e.wantError(e.post("/api/v1/admin/users/"+adminID+"/disable", admin, nil), http.StatusBadRequest, "last_admin")
}

func TestAdminChannels(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()

	// Initial state: only "general".
	r := e.wantStatus(e.get("/api/v1/admin/channels", admin), http.StatusOK)
	var list channelsResponse
	r.decode(t, &list)
	if len(list.Channels) != 1 || list.Channels[0].ID != "general" || list.Channels[0].Name != "general" || list.Channels[0].Description != "全局频道" {
		t.Fatalf("unexpected initial channels: %s", r.text())
	}
	// Members can list channels for chat too.
	_, bobTok := e.createMember(admin, "bob", "Bob")
	memberList := e.wantStatus(e.get("/api/v1/chat/channels", bobTok), http.StatusOK)
	var ml channelsResponse
	memberList.decode(t, &ml)
	if len(ml.Channels) != 1 || ml.Channels[0].ID != "general" {
		t.Fatalf("unexpected member channel list: %s", memberList.text())
	}

	// Create with explicit id + name + description.
	created := e.wantStatus(e.post("/api/v1/admin/channels", admin, map[string]any{"id": "raid", "name": "团战", "description": "组队开黑"}), http.StatusCreated)
	var ch Channel
	created.decode(t, &ch)
	if ch.ID != "raid" || ch.Name != "团战" || ch.Description != "组队开黑" {
		t.Fatalf("unexpected created channel: %s", created.text())
	}
	// id omitted -> name is used as id.
	byName := e.wantStatus(e.post("/api/v1/admin/channels", admin, map[string]any{"name": "chill"}), http.StatusCreated)
	var ch2 Channel
	byName.decode(t, &ch2)
	if ch2.ID != "chill" || ch2.Name != "chill" {
		t.Fatalf("name-as-id channel: %s", byName.text())
	}
	// name omitted -> id is used as name.
	byID := e.wantStatus(e.post("/api/v1/admin/channels", admin, map[string]any{"id": "lobby"}), http.StatusCreated)
	var ch3 Channel
	byID.decode(t, &ch3)
	if ch3.ID != "lobby" || ch3.Name != "lobby" {
		t.Fatalf("id-as-name channel: %s", byID.text())
	}
	// Description is optional.
	e.wantStatus(e.post("/api/v1/admin/channels", admin, map[string]any{"id": "quiet"}), http.StatusCreated)

	// Duplicate -> 409.
	e.wantError(e.post("/api/v1/admin/channels", admin, map[string]any{"id": "general", "name": "general"}), http.StatusConflict, "channel_exists")
	e.wantError(e.post("/api/v1/admin/channels", admin, map[string]any{"id": "raid", "name": "Raid 2"}), http.StatusConflict, "channel_exists")
	e.wantError(e.post("/api/v1/admin/channels", admin, map[string]any{"name": "chill"}), http.StatusConflict, "channel_exists")

	// Validation.
	for _, payload := range []map[string]any{
		{},
		{"id": "a"},
		{"id": "A"},
		{"id": "bad id"},
		{"id": "-lead"},
		{"id": "has.dot"},
		{"id": strings.Repeat("c", 33)},
		{"id": "中文频道"},
		{"name": "中文名称没有 id"},
		{"id": "valid-id", "name": strings.Repeat("长", 65)},
		{"id": "valid-id", "description": strings.Repeat("长", 501)},
	} {
		e.wantError(e.post("/api/v1/admin/channels", admin, payload), http.StatusBadRequest, "invalid_channel")
	}

	// Boundary-valid ids: 2 chars and 32 chars, underscore allowed.
	e.wantStatus(e.post("/api/v1/admin/channels", admin, map[string]any{"id": "ab"}), http.StatusCreated)
	e.wantStatus(e.post("/api/v1/admin/channels", admin, map[string]any{"id": "c" + strings.Repeat("d", 31)}), http.StatusCreated)
	e.wantStatus(e.post("/api/v1/admin/channels", admin, map[string]any{"id": "my_channel-2", "name": "我的频道"}), http.StatusCreated)

	// Ordering: general first, then creation order.
	all := e.wantStatus(e.get("/api/v1/chat/channels", bobTok), http.StatusOK)
	var allChannels channelsResponse
	all.decode(t, &allChannels)
	wantOrder := []string{"general", "raid", "chill", "lobby", "quiet", "ab", "c" + strings.Repeat("d", 31), "my_channel-2"}
	if len(allChannels.Channels) != len(wantOrder) {
		t.Fatalf("channel count: want %d, got %d (%s)", len(wantOrder), len(allChannels.Channels), all.text())
	}
	for i, want := range wantOrder {
		if allChannels.Channels[i].ID != want {
			t.Fatalf("channel order[%d]: want %q, got %q", i, want, allChannels.Channels[i].ID)
		}
	}

	// Members can post in the new channel; history is isolated per channel.
	e.wantStatus(e.post("/api/v1/chat/messages", bobTok, map[string]any{"channel": "raid", "content": "raid 集合"}), http.StatusCreated)
	raid := e.wantStatus(e.get("/api/v1/chat/messages?channel=raid", bobTok), http.StatusOK)
	var raidMsgs messagesResponse
	raid.decode(t, &raidMsgs)
	if len(raidMsgs.Messages) != 1 || raidMsgs.Messages[0].Content != "raid 集合" || raidMsgs.Messages[0].ChannelID != "raid" {
		t.Fatalf("unexpected raid messages: %s", raid.text())
	}
	general := e.wantStatus(e.get("/api/v1/chat/messages?channel=general", bobTok), http.StatusOK)
	var genMsgs messagesResponse
	general.decode(t, &genMsgs)
	if len(genMsgs.Messages) != 0 {
		t.Fatalf("general should not contain raid messages: %s", general.text())
	}

	// Members cannot create channels.
	e.wantError(e.post("/api/v1/admin/channels", bobTok, map[string]any{"id": "nope"}), http.StatusForbidden, "forbidden")
}

func TestAdminCatalogAuthorization(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()
	_, bobTok := e.createMember(admin, "bob", "Bob")

	// No token -> 401 on every admin route, wrong method -> 405.
	e.wantError(e.post("/api/v1/admin/catalog", "", map[string]any{"slug": "x", "title": "X"}), http.StatusUnauthorized, "unauthorized")
	e.wantError(e.put("/api/v1/admin/catalog/x", "", map[string]any{"title": "X"}), http.StatusUnauthorized, "unauthorized")
	e.wantError(e.del("/api/v1/admin/catalog/x", ""), http.StatusUnauthorized, "unauthorized")
	// Member -> 403.
	e.wantError(e.post("/api/v1/admin/catalog", bobTok, map[string]any{"slug": "x", "title": "X"}), http.StatusForbidden, "forbidden")
	e.wantError(e.put("/api/v1/admin/catalog/x", bobTok, map[string]any{"title": "X"}), http.StatusForbidden, "forbidden")
	e.wantError(e.del("/api/v1/admin/catalog/x", bobTok), http.StatusForbidden, "forbidden")

	// The admin creates an entry; every authenticated user can read it.
	created := e.wantStatus(e.post("/api/v1/admin/catalog", admin, map[string]any{"slug": "demo", "title": "Demo"}), http.StatusCreated)
	if !strings.Contains(created.text(), `"slug":"demo"`) {
		t.Fatalf("unexpected catalog response: %s", created.text())
	}
	e.wantStatus(e.get("/api/v1/catalog", bobTok), http.StatusOK)
	e.wantStatus(e.get("/api/v1/catalog/demo", bobTok), http.StatusOK)
	e.wantError(e.get("/api/v1/catalog", ""), http.StatusUnauthorized, "unauthorized")
	e.wantError(e.get("/api/v1/catalog/demo", ""), http.StatusUnauthorized, "unauthorized")
}
