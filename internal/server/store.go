package server

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Sentinel errors returned by the store and mapped to HTTP errors by handlers.
var (
	// errNotFound is a generic "row does not exist" marker.
	errNotFound = errors.New("not found")
	// errUsernameTaken is returned when creating a user with a duplicate username.
	errUsernameTaken = errors.New("username already taken")
	// errChannelExists is returned when creating a channel with a duplicate id.
	errChannelExists = errors.New("channel already exists")
	// errSlugExists is returned when POSTing a catalog entry that already exists.
	errSlugExists = errors.New("catalog slug already exists")
	// errLastAdmin is returned when an operation would leave no active admin.
	errLastAdmin = errors.New("cannot remove the last active admin")
	// errTooManyPeers is returned when a user already has the maximum active peers.
	errTooManyPeers = errors.New("too many active peers")
	// errPeerKeyInUse is returned when another active peer already uses the key.
	errPeerKeyInUse = errors.New("public key already in use")
	// errSubnetExhausted is returned when no free VPN address remains.
	errSubnetExhausted = errors.New("vpn subnet exhausted")
	// errInvalidBefore is returned when the pagination cursor is unknown.
	errInvalidBefore = errors.New("invalid before cursor")
)

// userRecord is the full user row including the password hash and the
// optional Ed25519 login public key (canonical standard base64, "" = none).
type userRecord struct {
	ID           string
	Username     string
	DisplayName  string
	Role         string
	PasswordHash string
	PublicKey    string
	Disabled     bool
	CreatedAt    string
	LastLoginAt  *string
}

// PublicUser is the 4-field user shape embedded in login responses. The
// contract keeps this shape unchanged for v2 (old clients and tests rely on
// exactly id/username/displayName/role).
type PublicUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Role        string `json:"role"`
}

// MeUser is the 5-field shape returned by GET /api/v1/me and PATCH /api/v1/me
// (v2 adds publicKey, empty string when no key is bound).
type MeUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Role        string `json:"role"`
	PublicKey   string `json:"publicKey"`
}

// AdminUser is the user shape returned by the admin user endpoints. v2 adds
// the raw publicKey and the derived hasPublicKey flag.
type AdminUser struct {
	ID           string  `json:"id"`
	Username     string  `json:"username"`
	DisplayName  string  `json:"displayName"`
	Role         string  `json:"role"`
	Disabled     bool    `json:"disabled"`
	CreatedAt    string  `json:"createdAt"`
	LastLoginAt  *string `json:"lastLoginAt"`
	PublicKey    string  `json:"publicKey"`
	HasPublicKey bool    `json:"hasPublicKey"`
}

func (u userRecord) public() PublicUser {
	return PublicUser{ID: u.ID, Username: u.Username, DisplayName: u.DisplayName, Role: u.Role}
}

func (u userRecord) me() MeUser {
	return MeUser{ID: u.ID, Username: u.Username, DisplayName: u.DisplayName, Role: u.Role, PublicKey: u.PublicKey}
}

func (u userRecord) admin() AdminUser {
	return AdminUser{
		ID:           u.ID,
		Username:     u.Username,
		DisplayName:  u.DisplayName,
		Role:         u.Role,
		Disabled:     u.Disabled,
		CreatedAt:    u.CreatedAt,
		LastLoginAt:  u.LastLoginAt,
		PublicKey:    u.PublicKey,
		HasPublicKey: u.PublicKey != "",
	}
}

// displayNameOrUsername mirrors the Message.senderName rule.
func (u userRecord) displayNameOrUsername() string {
	if strings.TrimSpace(u.DisplayName) != "" {
		return u.DisplayName
	}
	return u.Username
}

// Channel is the channel shape returned by the API.
type Channel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Message is the chat message shape from docs/CONTRACT.md 2.3.
type Message struct {
	ID         string `json:"id"`
	ChannelID  string `json:"channelId"`
	SenderID   string `json:"senderId"`
	SenderName string `json:"senderName"`
	Content    string `json:"content"`
	CreatedAt  string `json:"createdAt"`
}

// Game is the catalog entry shape from docs/CONTRACT.md 2.3.
type Game struct {
	Slug             string `json:"slug"`
	Title            string `json:"title"`
	Description      string `json:"description"`
	LatestVersion    string `json:"latestVersion"`
	PackageSha256    string `json:"packageSha256"`
	ManifestJSON     string `json:"manifestJson"`
	DistributionNote string `json:"distributionNote"`
	UpdatedAt        string `json:"updatedAt"`
}

// peerRecord is a VPN peer row joined with the owner's username.
type peerRecord struct {
	ID        string
	UserID    string
	Username  string
	Label     string
	PublicKey string
	AllowedIP string
	Enabled   bool
	CreatedAt string
	RevokedAt *string
}

// Peer is the per-user VPN peer shape.
type Peer struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	PublicKey string `json:"publicKey"`
	AllowedIP string `json:"allowedIp"`
	Address   string `json:"address"`
	Enabled   bool   `json:"enabled"`
	Revoked   bool   `json:"revoked"`
	CreatedAt string `json:"createdAt"`
}

// AdminPeer is the admin VPN peer shape (adds the owner).
type AdminPeer struct {
	Peer
	UserID   string `json:"userId"`
	Username string `json:"username"`
}

func (p peerRecord) view() Peer {
	return Peer{
		ID:        p.ID,
		Label:     p.Label,
		PublicKey: p.PublicKey,
		AllowedIP: p.AllowedIP,
		Address:   p.AllowedIP,
		Enabled:   p.Enabled,
		Revoked:   p.RevokedAt != nil,
		CreatedAt: p.CreatedAt,
	}
}

func (p peerRecord) adminView() AdminPeer {
	return AdminPeer{Peer: p.view(), UserID: p.UserID, Username: p.Username}
}

// store wraps the SQLite database. A single mutex serialises all writers so
// that multi-statement invariants (last-admin checks, VPN address allocation)
// hold without relying on SQLite lock timing. Readers run concurrently under
// WAL.
type store struct {
	db *sql.DB
	mu sync.Mutex
}

const schema = `
CREATE TABLE IF NOT EXISTS users (
	id TEXT PRIMARY KEY,
	username TEXT UNIQUE NOT NULL,
	display_name TEXT NOT NULL,
	password_hash TEXT NOT NULL,
	role TEXT NOT NULL CHECK(role IN ('admin','member')),
	disabled INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	last_login_at TEXT,
	public_key TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS sessions (
	token_hash TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at TEXT NOT NULL,
	expires_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS channels (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS messages (
	id TEXT PRIMARY KEY,
	channel_id TEXT NOT NULL REFERENCES channels(id),
	sender_id TEXT NOT NULL REFERENCES users(id),
	content TEXT NOT NULL,
	created_at TEXT NOT NULL,
	deleted_at TEXT
);
CREATE TABLE IF NOT EXISTS game_catalog (
	slug TEXT PRIMARY KEY,
	title TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	latest_version TEXT NOT NULL DEFAULT '',
	manifest_json TEXT NOT NULL DEFAULT '',
	package_sha256 TEXT NOT NULL DEFAULT '',
	distribution_note TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS vpn_peers (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	public_key TEXT NOT NULL,
	allowed_ip TEXT NOT NULL,
	label TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at TEXT NOT NULL,
	revoked_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_messages_channel ON messages(channel_id, created_at);
CREATE INDEX IF NOT EXISTS idx_peers_user ON vpn_peers(user_id);
CREATE INDEX IF NOT EXISTS idx_peers_public_key ON vpn_peers(public_key);
`

// sqliteDSN appends the per-connection PRAGMAs to a database path. The driver
// splits plain file paths on the first '?' and keeps "file:" URIs intact.
func sqliteDSN(path string) string {
	const pragmas = "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	if path == ":memory:" {
		return ":memory:?" + pragmas
	}
	if strings.HasPrefix(path, "file:") {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		return path + sep + pragmas
	}
	return path + "?" + pragmas
}

func isMemoryDSN(path string) bool {
	return path == ":memory:" || strings.Contains(path, "mode=memory")
}

// openStore opens (creating if needed) the SQLite database and applies the schema.
func openStore(path string) (*store, error) {
	if !isMemoryDSN(path) {
		dir := filepath.Dir(path)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, fmt.Errorf("创建数据库目录 %s 失败: %w", dir, err)
			}
		}
	}
	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		return nil, fmt.Errorf("打开 SQLite 失败: %w", err)
	}
	if isMemoryDSN(path) {
		// Every new connection to ":memory:" would otherwise get its own
		// private database, so pin the pool to the single connection.
		db.SetMaxOpenConns(1)
	} else {
		db.SetMaxOpenConns(8)
		db.SetMaxIdleConns(8)
	}
	db.SetConnMaxLifetime(0)

	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("初始化数据库结构失败: %w", err)
	}
	// v2 migration: databases created by v1 have no users.public_key column.
	if err := migrateUsersPublicKey(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("迁移 users.public_key 失败: %w", err)
	}
	// Verify foreign keys and WAL actually took effect on the pool.
	var fk int
	if err := db.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("检查 foreign_keys 失败: %w", err)
	}
	if fk != 1 {
		_ = db.Close()
		return nil, fmt.Errorf("SQLite foreign_keys 未开启")
	}
	return &store{db: db}, nil
}

// migrateUsersPublicKey adds users.public_key to databases created before v2.
// The column is only added when missing, so the migration is idempotent.
func migrateUsersPublicKey(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(users)`)
	if err != nil {
		return err
	}
	hasColumn := false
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
			_ = rows.Close()
			return err
		}
		if name == "public_key" {
			hasColumn = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	// Close before executing (the ":memory:" pool has a single connection).
	if err := rows.Close(); err != nil {
		return err
	}
	if hasColumn {
		return nil
	}
	_, err = db.Exec(`ALTER TABLE users ADD COLUMN public_key TEXT NOT NULL DEFAULT ''`)
	return err
}

func (st *store) Close() error {
	return st.db.Close()
}

// withTx runs fn inside a transaction while holding the writer mutex. fn must
// only use tx (never st.db) so the single-connection memory pool cannot
// deadlock.
func (st *store) withTx(fn func(tx *sql.Tx) error) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	tx, err := st.db.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// ---------------------------------------------------------------------------
// Users and sessions
// ---------------------------------------------------------------------------

type queryRower interface {
	QueryRow(query string, args ...any) *sql.Row
}

const userColumns = `id, username, display_name, role, password_hash, disabled, created_at, last_login_at, public_key`

func scanUser(row queryRower, where string, args ...any) (userRecord, error) {
	var u userRecord
	var disabled int
	var last sql.NullString
	err := row.QueryRow(`SELECT `+userColumns+` FROM users `+where, args...).
		Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &u.PasswordHash, &disabled, &u.CreatedAt, &last, &u.PublicKey)
	if errors.Is(err, sql.ErrNoRows) {
		return userRecord{}, errNotFound
	}
	if err != nil {
		return userRecord{}, err
	}
	u.Disabled = disabled != 0
	if last.Valid {
		v := last.String
		u.LastLoginAt = &v
	}
	return u, nil
}

func scanUsers(rows *sql.Rows) ([]userRecord, error) {
	defer rows.Close()
	out := make([]userRecord, 0)
	for rows.Next() {
		var u userRecord
		var disabled int
		var last sql.NullString
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &u.PasswordHash, &disabled, &u.CreatedAt, &last, &u.PublicKey); err != nil {
			return nil, err
		}
		u.Disabled = disabled != 0
		if last.Valid {
			v := last.String
			u.LastLoginAt = &v
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (st *store) countUsers() (int, error) {
	var n int
	err := st.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (st *store) createUser(u userRecord, passwordHash string) error {
	return st.withTx(func(tx *sql.Tx) error {
		return insertUserTx(tx, u, passwordHash)
	})
}

func insertUserTx(tx *sql.Tx, u userRecord, passwordHash string) error {
	disabled := 0
	if u.Disabled {
		disabled = 1
	}
	_, err := tx.Exec(`INSERT INTO users(id, username, display_name, password_hash, role, disabled, created_at, last_login_at, public_key)
		VALUES(?, ?, ?, ?, ?, ?, ?, NULL, ?)`, u.ID, u.Username, u.DisplayName, passwordHash, u.Role, disabled, u.CreatedAt, u.PublicKey)
	if err != nil && isUniqueConstraint(err) {
		return errUsernameTaken
	}
	return err
}

func isUniqueConstraint(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") || strings.Contains(msg, "constraint failed")
}

func (st *store) getUserByUsername(username string) (userRecord, error) {
	return scanUser(st.db, `WHERE username = ?`, username)
}

func (st *store) getUserByID(id string) (userRecord, error) {
	return scanUser(st.db, `WHERE id = ?`, id)
}

func (st *store) listUsers() ([]userRecord, error) {
	rows, err := st.db.Query(`SELECT ` + userColumns + ` FROM users ORDER BY created_at ASC, rowid ASC`)
	if err != nil {
		return nil, err
	}
	return scanUsers(rows)
}

func (st *store) updateLastLogin(id, at string) error {
	return st.withTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE users SET last_login_at = ? WHERE id = ?`, at, id)
		return err
	})
}

func (st *store) createSession(tokenHash, userID, createdAt, expiresAt string) error {
	return st.withTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO sessions(token_hash, user_id, created_at, expires_at) VALUES(?, ?, ?, ?)`,
			tokenHash, userID, createdAt, expiresAt)
		return err
	})
}

// lookupSession returns the user owning a session and the session's expiry.
func (st *store) lookupSession(tokenHash string) (userRecord, string, error) {
	var u userRecord
	var disabled int
	var last sql.NullString
	var expiresAt string
	err := st.db.QueryRow(`SELECT s.expires_at, u.id, u.username, u.display_name, u.role, u.password_hash, u.disabled, u.created_at, u.last_login_at, u.public_key
		FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.token_hash = ?`, tokenHash).
		Scan(&expiresAt, &u.ID, &u.Username, &u.DisplayName, &u.Role, &u.PasswordHash, &disabled, &u.CreatedAt, &last, &u.PublicKey)
	if errors.Is(err, sql.ErrNoRows) {
		return userRecord{}, "", errNotFound
	}
	if err != nil {
		return userRecord{}, "", err
	}
	u.Disabled = disabled != 0
	if last.Valid {
		v := last.String
		u.LastLoginAt = &v
	}
	return u, expiresAt, nil
}

// updateUserDisplayName changes a user's display name and returns the
// updated record. The caller is responsible for refreshing live WebSocket
// state (message sender names are joined from users at query time).
func (st *store) updateUserDisplayName(id, displayName string) (userRecord, error) {
	var out userRecord
	err := st.withTx(func(tx *sql.Tx) error {
		u, err := scanUser(tx, `WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE users SET display_name = ? WHERE id = ?`, displayName, id); err != nil {
			return err
		}
		u.DisplayName = displayName
		out = u
		return nil
	})
	return out, err
}

// setUserPublicKey sets or clears (empty string) a user's Ed25519 login
// public key and returns the updated record.
func (st *store) setUserPublicKey(id, publicKey string) (userRecord, error) {
	var out userRecord
	err := st.withTx(func(tx *sql.Tx) error {
		u, err := scanUser(tx, `WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE users SET public_key = ? WHERE id = ?`, publicKey, id); err != nil {
			return err
		}
		u.PublicKey = publicKey
		out = u
		return nil
	})
	return out, err
}

func (st *store) deleteSession(tokenHash string) error {
	return st.withTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
		return err
	})
}

func (st *store) deleteExpiredSessions(now string) error {
	return st.withTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM sessions WHERE expires_at <= ?`, now)
		return err
	})
}

// disableUser marks the user disabled, deletes every session and revokes all
// of the user's active VPN peers in one transaction. Disabling an already
// disabled user is a no-op. Removing the last active admin fails with
// errLastAdmin.
func (st *store) disableUser(id, now string) (userRecord, error) {
	var out userRecord
	err := st.withTx(func(tx *sql.Tx) error {
		u, err := scanUser(tx, `WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if u.Disabled {
			out = u
			return nil
		}
		if u.Role == "admin" {
			n, err := countActiveAdminsInTx(tx)
			if err != nil {
				return err
			}
			if n <= 1 {
				return errLastAdmin
			}
		}
		if _, err := tx.Exec(`UPDATE users SET disabled = 1 WHERE id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE vpn_peers SET enabled = 0, revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`, now, id); err != nil {
			return err
		}
		u.Disabled = true
		out = u
		return nil
	})
	return out, err
}

func countActiveAdminsInTx(tx *sql.Tx) (int, error) {
	var n int
	err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE role = 'admin' AND disabled = 0`).Scan(&n)
	return n, err
}

func (st *store) enableUser(id string) (userRecord, error) {
	var out userRecord
	err := st.withTx(func(tx *sql.Tx) error {
		u, err := scanUser(tx, `WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if !u.Disabled {
			out = u
			return nil
		}
		if _, err := tx.Exec(`UPDATE users SET disabled = 0 WHERE id = ?`, id); err != nil {
			return err
		}
		u.Disabled = false
		out = u
		return nil
	})
	return out, err
}

// setUserPassword updates the bcrypt hash and deletes all of the user's
// sessions so that a password reset also locks out existing logins.
func (st *store) setUserPassword(id, passwordHash string) error {
	return st.withTx(func(tx *sql.Tx) error {
		var exists string
		err := tx.QueryRow(`SELECT id FROM users WHERE id = ?`, id).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, passwordHash, id); err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, id)
		return err
	})
}

// setUserRole changes a user's role, refusing to demote the last active admin.
func (st *store) setUserRole(id, role string) (userRecord, error) {
	var out userRecord
	err := st.withTx(func(tx *sql.Tx) error {
		u, err := scanUser(tx, `WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if u.Role == role {
			out = u
			return nil
		}
		if u.Role == "admin" && role != "admin" && !u.Disabled {
			n, err := countActiveAdminsInTx(tx)
			if err != nil {
				return err
			}
			if n <= 1 {
				return errLastAdmin
			}
		}
		if _, err := tx.Exec(`UPDATE users SET role = ? WHERE id = ?`, role, id); err != nil {
			return err
		}
		u.Role = role
		out = u
		return nil
	})
	return out, err
}

// ---------------------------------------------------------------------------
// Channels and messages
// ---------------------------------------------------------------------------

func scanChannels(rows *sql.Rows) ([]Channel, error) {
	defer rows.Close()
	out := make([]Channel, 0)
	for rows.Next() {
		var c Channel
		if err := rows.Scan(&c.ID, &c.Name, &c.Description); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ensureChannel inserts a channel if it does not exist yet (bootstrap).
func (st *store) ensureChannel(c Channel, createdAt string) error {
	return st.withTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO channels(id, name, description, created_at) VALUES(?, ?, ?, ?)
			ON CONFLICT(id) DO NOTHING`, c.ID, c.Name, c.Description, createdAt)
		return err
	})
}

func (st *store) listChannels() ([]Channel, error) {
	rows, err := st.db.Query(`SELECT id, name, description FROM channels ORDER BY created_at ASC, rowid ASC`)
	if err != nil {
		return nil, err
	}
	return scanChannels(rows)
}

func (st *store) getChannel(id string) (Channel, error) {
	var c Channel
	err := st.db.QueryRow(`SELECT id, name, description FROM channels WHERE id = ?`, id).Scan(&c.ID, &c.Name, &c.Description)
	if errors.Is(err, sql.ErrNoRows) {
		return Channel{}, errNotFound
	}
	if err != nil {
		return Channel{}, err
	}
	return c, nil
}

func (st *store) createChannel(c Channel, createdAt string) error {
	return st.withTx(func(tx *sql.Tx) error {
		var exists string
		err := tx.QueryRow(`SELECT id FROM channels WHERE id = ?`, c.ID).Scan(&exists)
		if err == nil {
			return errChannelExists
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		_, err = tx.Exec(`INSERT INTO channels(id, name, description, created_at) VALUES(?, ?, ?, ?)`,
			c.ID, c.Name, c.Description, createdAt)
		return err
	})
}

func (st *store) insertMessage(m Message) error {
	return st.withTx(func(tx *sql.Tx) error {
		// The channel and sender foreign keys are validated by SQLite; map
		// violations to NOT NULL/foreign key errors that handlers treat as
		// internal errors ("row not found" races are already handled earlier).
		_, err := tx.Exec(`INSERT INTO messages(id, channel_id, sender_id, content, created_at, deleted_at)
			VALUES(?, ?, ?, ?, ?, NULL)`, m.ID, m.ChannelID, m.SenderID, m.Content, m.CreatedAt)
		return err
	})
}

const messageSelect = `SELECT m.id, m.channel_id, m.sender_id,
	COALESCE(NULLIF(u.display_name, ''), u.username), m.content, m.created_at
	FROM messages m JOIN users u ON u.id = m.sender_id`

func scanMessages(rows *sql.Rows) ([]Message, error) {
	defer rows.Close()
	out := make([]Message, 0)
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.ChannelID, &m.SenderID, &m.SenderName, &m.Content, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// listMessages returns a page of messages in ascending time order, plus
// whether older messages exist. When beforeID is non-empty only messages
// strictly older than that message (by created_at, then insertion order) are
// returned. limit must be >= 1.
func (st *store) listMessages(channelID, beforeID string, limit int) ([]Message, bool, error) {
	query := messageSelect + ` WHERE m.channel_id = ? AND m.deleted_at IS NULL`
	args := []any{channelID}
	if beforeID != "" {
		var beforeCreated string
		var beforeRowid int64
		err := st.db.QueryRow(`SELECT created_at, rowid FROM messages WHERE id = ? AND channel_id = ? AND deleted_at IS NULL`,
			beforeID, channelID).Scan(&beforeCreated, &beforeRowid)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, errInvalidBefore
		}
		if err != nil {
			return nil, false, err
		}
		query += ` AND (m.created_at < ? OR (m.created_at = ? AND m.rowid < ?))`
		args = append(args, beforeCreated, beforeCreated, beforeRowid)
	}
	query += ` ORDER BY m.created_at DESC, m.rowid DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := st.db.Query(query, args...)
	if err != nil {
		return nil, false, err
	}
	msgs, err := scanMessages(rows)
	if err != nil {
		return nil, false, err
	}
	hasMore := len(msgs) > limit
	if hasMore {
		msgs = msgs[:limit]
	}
	// The query returns newest first; reverse to ascending order.
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	return msgs, hasMore, nil
}

// ---------------------------------------------------------------------------
// Game catalog
// ---------------------------------------------------------------------------

const gameColumns = `slug, title, description, latest_version, manifest_json, package_sha256, distribution_note, updated_at`

func scanGame(row queryRower, where string, args ...any) (Game, error) {
	var g Game
	err := row.QueryRow(`SELECT `+gameColumns+` FROM game_catalog `+where, args...).
		Scan(&g.Slug, &g.Title, &g.Description, &g.LatestVersion, &g.ManifestJSON, &g.PackageSha256, &g.DistributionNote, &g.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Game{}, errNotFound
	}
	if err != nil {
		return Game{}, err
	}
	return g, nil
}

func (st *store) listCatalog() ([]Game, error) {
	rows, err := st.db.Query(`SELECT ` + gameColumns + ` FROM game_catalog ORDER BY slug ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Game, 0)
	for rows.Next() {
		var g Game
		if err := rows.Scan(&g.Slug, &g.Title, &g.Description, &g.LatestVersion, &g.ManifestJSON, &g.PackageSha256, &g.DistributionNote, &g.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (st *store) getCatalog(slug string) (Game, error) {
	return scanGame(st.db, `WHERE slug = ?`, slug)
}

func (st *store) insertCatalog(g Game) error {
	return st.withTx(func(tx *sql.Tx) error {
		var exists string
		err := tx.QueryRow(`SELECT slug FROM game_catalog WHERE slug = ?`, g.Slug).Scan(&exists)
		if err == nil {
			return errSlugExists
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		_, err = tx.Exec(`INSERT INTO game_catalog(`+gameColumns+`) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
			g.Slug, g.Title, g.Description, g.LatestVersion, g.ManifestJSON, g.PackageSha256, g.DistributionNote, g.UpdatedAt)
		return err
	})
}

func (st *store) updateCatalog(g Game) error {
	return st.withTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE game_catalog SET title = ?, description = ?, latest_version = ?, manifest_json = ?,
			package_sha256 = ?, distribution_note = ?, updated_at = ? WHERE slug = ?`,
			g.Title, g.Description, g.LatestVersion, g.ManifestJSON, g.PackageSha256, g.DistributionNote, g.UpdatedAt, g.Slug)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return errNotFound
		}
		return nil
	})
}

func (st *store) deleteCatalog(slug string) error {
	return st.withTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM game_catalog WHERE slug = ?`, slug)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return errNotFound
		}
		return nil
	})
}

// ---------------------------------------------------------------------------
// VPN peers
// ---------------------------------------------------------------------------

const peerSelect = `SELECT p.id, p.user_id, u.username, p.label, p.public_key, p.allowed_ip, p.enabled, p.created_at, p.revoked_at
	FROM vpn_peers p JOIN users u ON u.id = p.user_id`

func scanPeer(row queryRower, where string, args ...any) (peerRecord, error) {
	var p peerRecord
	var enabled int
	var revoked sql.NullString
	err := row.QueryRow(peerSelect+` `+where, args...).
		Scan(&p.ID, &p.UserID, &p.Username, &p.Label, &p.PublicKey, &p.AllowedIP, &enabled, &p.CreatedAt, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return peerRecord{}, errNotFound
	}
	if err != nil {
		return peerRecord{}, err
	}
	p.Enabled = enabled != 0
	if revoked.Valid {
		v := revoked.String
		p.RevokedAt = &v
	}
	return p, nil
}

func scanPeers(rows *sql.Rows) ([]peerRecord, error) {
	defer rows.Close()
	out := make([]peerRecord, 0)
	for rows.Next() {
		var p peerRecord
		var enabled int
		var revoked sql.NullString
		if err := rows.Scan(&p.ID, &p.UserID, &p.Username, &p.Label, &p.PublicKey, &p.AllowedIP, &enabled, &p.CreatedAt, &revoked); err != nil {
			return nil, err
		}
		p.Enabled = enabled != 0
		if revoked.Valid {
			v := revoked.String
			p.RevokedAt = &v
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (st *store) listPeersByUser(userID string) ([]peerRecord, error) {
	rows, err := st.db.Query(peerSelect+` WHERE p.user_id = ? ORDER BY p.created_at ASC, p.rowid ASC`, userID)
	if err != nil {
		return nil, err
	}
	return scanPeers(rows)
}

func (st *store) listAllPeers() ([]peerRecord, error) {
	rows, err := st.db.Query(peerSelect + ` ORDER BY p.created_at ASC, p.rowid ASC`)
	if err != nil {
		return nil, err
	}
	return scanPeers(rows)
}

// listActivePeers returns every peer that should be present in the WireGuard
// server config: enabled = 1 AND revoked_at IS NULL, in creation order. Used
// by the optional automatic WireGuard sync.
func (st *store) listActivePeers() ([]peerRecord, error) {
	rows, err := st.db.Query(peerSelect + ` WHERE p.enabled = 1 AND p.revoked_at IS NULL ORDER BY p.created_at ASC, p.rowid ASC`)
	if err != nil {
		return nil, err
	}
	return scanPeers(rows)
}

func (st *store) getPeer(id string) (peerRecord, error) {
	return scanPeer(st.db, `WHERE p.id = ?`, id)
}

// createPeer registers a VPN peer for a user inside one transaction. An
// existing active peer with the same public key is returned unchanged
// (created=false). The caller supplies alloc, which picks a free address given
// the set of every address ever assigned (revoked peers keep their address so
// old client configs never collide with a new peer).
func (st *store) createPeer(userID, publicKey, label, now string, maxActive int, alloc func(used map[string]struct{}) (string, error)) (peerRecord, bool, error) {
	var peerID string
	created := false
	err := st.withTx(func(tx *sql.Tx) error {
		// 1. Idempotent: same user already registered this key (active).
		var existingID string
		err := tx.QueryRow(`SELECT id FROM vpn_peers WHERE user_id = ? AND public_key = ? AND revoked_at IS NULL ORDER BY created_at ASC LIMIT 1`,
			userID, publicKey).Scan(&existingID)
		if err == nil {
			peerID = existingID
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		// 2. The same key must not be active for anybody else.
		var other int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM vpn_peers WHERE public_key = ? AND revoked_at IS NULL`, publicKey).Scan(&other); err != nil {
			return err
		}
		if other > 0 {
			return errPeerKeyInUse
		}

		// 3. Active peer quota per user.
		var count int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM vpn_peers WHERE user_id = ? AND revoked_at IS NULL`, userID).Scan(&count); err != nil {
			return err
		}
		if count >= maxActive {
			return errTooManyPeers
		}

		// 4. Allocate the lowest free address.
		rows, err := tx.Query(`SELECT allowed_ip FROM vpn_peers`)
		if err != nil {
			return err
		}
		used := make(map[string]struct{})
		for rows.Next() {
			var ip string
			if err := rows.Scan(&ip); err != nil {
				_ = rows.Close()
				return err
			}
			used[ip] = struct{}{}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		ip, err := alloc(used)
		if err != nil {
			return err
		}
		peerID = newID()
		created = true
		_, err = tx.Exec(`INSERT INTO vpn_peers(id, user_id, public_key, allowed_ip, label, enabled, created_at, revoked_at)
			VALUES(?, ?, ?, ?, ?, 1, ?, NULL)`, peerID, userID, publicKey, ip, label, now)
		return err
	})
	if err != nil {
		return peerRecord{}, false, err
	}
	// Fetch the joined row after the transaction has committed (never query
	// st.db from inside withTx: the memory pool has a single connection).
	peer, err := st.getPeer(peerID)
	if err != nil {
		return peerRecord{}, false, err
	}
	return peer, created, nil
}

// revokePeer marks a peer revoked. Revoking an already revoked peer is a
// no-op; an unknown id returns errNotFound.
func (st *store) revokePeer(id, now string) (peerRecord, error) {
	err := st.withTx(func(tx *sql.Tx) error {
		var exists string
		err := tx.QueryRow(`SELECT id FROM vpn_peers WHERE id = ?`, id).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE vpn_peers SET enabled = 0, revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, now, id)
		return err
	})
	if err != nil {
		return peerRecord{}, err
	}
	return st.getPeer(id)
}

// revokePeersForUser revokes every active peer of one user and reports how
// many were newly revoked.
func (st *store) revokePeersForUser(userID, now string) (int64, error) {
	var n int64
	err := st.withTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE vpn_peers SET enabled = 0, revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`, now, userID)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

// revokeAllPeers revokes every active peer of every user.
func (st *store) revokeAllPeers(now string) (int64, error) {
	var n int64
	err := st.withTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE vpn_peers SET enabled = 0, revoked_at = ? WHERE revoked_at IS NULL`, now)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

// formatTime renders a timestamp in the contract format: UTC RFC3339 with Z.
func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
