package server

import (
	"encoding/json"
	"log/slog"
	"sort"
	"sync"

	"github.com/gorilla/websocket"
)

// onlineUser is one entry of the WebSocket hello/presence frames.
type onlineUser struct {
	UserID      string `json:"userId"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
}

// wsClient is one live WebSocket connection.
type wsClient struct {
	conn      *websocket.Conn
	userID    string // immutable
	username  string // immutable
	tokenHash string // immutable

	// user holds the connection's user snapshot. Only DisplayName changes at
	// runtime (PATCH /api/v1/me), so reads/writes go through userMu.
	userMu sync.RWMutex
	user   userRecord

	send      chan []byte
	done      chan struct{}
	killOnce  sync.Once
	closeOnce sync.Once
}

// snapshotUser returns a copy of the connection's user record.
func (c *wsClient) snapshotUser() userRecord {
	c.userMu.RLock()
	defer c.userMu.RUnlock()
	return c.user
}

// displayName returns the current (possibly renamed) display name.
func (c *wsClient) displayName() string {
	c.userMu.RLock()
	defer c.userMu.RUnlock()
	return c.user.DisplayName
}

// setDisplayName updates the cached display name (called with hub.mu held).
func (c *wsClient) setDisplayName(name string) {
	c.userMu.Lock()
	c.user.DisplayName = name
	c.userMu.Unlock()
}

// kill signals the writer and reader goroutines to wind down. It never blocks
// and is safe to call from any goroutine, including while hub.mu is held.
func (c *wsClient) kill() {
	c.killOnce.Do(func() { close(c.done) })
}

// closeConn closes the underlying TCP connection. gorilla/websocket permits
// Close to be called concurrently with reads and writes.
func (c *wsClient) closeConn() {
	c.closeOnce.Do(func() { _ = c.conn.Close() })
}

// Hub is the in-memory presence registry and broadcast fan-out. Online state
// is keyed by user id; multiple connections of one user count as one online
// user. The hub never performs database work.
type Hub struct {
	mu      sync.Mutex
	clients map[*wsClient]struct{}
	byUser  map[string]map[*wsClient]struct{}
	byToken map[string]map[*wsClient]struct{}
	log     *slog.Logger
}

func newHub(log *slog.Logger) *Hub {
	return &Hub{
		clients: make(map[*wsClient]struct{}),
		byUser:  make(map[string]map[*wsClient]struct{}),
		byToken: make(map[string]map[*wsClient]struct{}),
		log:     log,
	}
}

// onlineLocked returns the unique online users in stable order. hub.mu must be held.
func (h *Hub) onlineLocked() []onlineUser {
	online := make([]onlineUser, 0, len(h.byUser))
	for _, set := range h.byUser {
		for c := range set {
			online = append(online, onlineUser{UserID: c.userID, Username: c.username, DisplayName: c.displayName()})
			break
		}
	}
	sort.Slice(online, func(i, j int) bool {
		if online[i].Username != online[j].Username {
			return online[i].Username < online[j].Username
		}
		return online[i].UserID < online[j].UserID
	})
	return online
}

type presenceFrame struct {
	Type        string       `json:"type"`
	Online      []onlineUser `json:"online"`
	OnlineCount int          `json:"onlineCount"`
}

// encodeOnlineFrame builds a hello or presence frame. online is never nil in
// frames that are actually sent (the registration user is always present).
func encodeOnlineFrame(kind string, online []onlineUser) []byte {
	if online == nil {
		online = []onlineUser{}
	}
	b, err := json.Marshal(presenceFrame{Type: kind, Online: online, OnlineCount: len(online)})
	if err != nil {
		if kind == "hello" {
			return []byte(`{"type":"hello","online":[],"onlineCount":0}`)
		}
		return []byte(`{"type":"presence","online":[],"onlineCount":0}`)
	}
	return b
}

// OnlineCount returns the number of unique online users.
func (h *Hub) OnlineCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.byUser)
}

// sendLocked queues one frame for a client without ever blocking. A client
// whose queue is full is a slow consumer: its connection is closed immediately
// (unblocking any in-flight write) and its goroutines unregister it, rather
// than stalling broadcast for everybody else.
func (h *Hub) sendLocked(c *wsClient, data []byte) {
	select {
	case c.send <- data:
	default:
		c.kill()
		c.closeConn()
	}
}

func (h *Hub) broadcastLocked(data []byte) {
	for c := range h.clients {
		h.sendLocked(c, data)
	}
}

// register adds a connection and sends it the hello frame. If the user just
// became online (first connection), a presence frame is broadcast to every
// connection — after the hello on the new connection's FIFO queue.
func (h *Hub) register(c *wsClient) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.clients[c] = struct{}{}
	if h.byUser[c.userID] == nil {
		h.byUser[c.userID] = make(map[*wsClient]struct{})
	}
	h.byUser[c.userID][c] = struct{}{}
	if h.byToken[c.tokenHash] == nil {
		h.byToken[c.tokenHash] = make(map[*wsClient]struct{})
	}
	h.byToken[c.tokenHash][c] = struct{}{}

	becameOnline := len(h.byUser[c.userID]) == 1
	online := h.onlineLocked()
	h.sendLocked(c, encodeOnlineFrame("hello", online))
	if becameOnline {
		h.broadcastLocked(encodeOnlineFrame("presence", online))
	}
}

// unregister removes a connection (idempotent). If it was the user's last
// connection, a presence frame with the new online set is broadcast to the
// remaining connections.
func (h *Hub) unregister(c *wsClient) {
	h.mu.Lock()
	if _, ok := h.clients[c]; !ok {
		h.mu.Unlock()
		return
	}
	delete(h.clients, c)
	wentOffline := false
	if set := h.byUser[c.userID]; set != nil {
		delete(set, c)
		if len(set) == 0 {
			delete(h.byUser, c.userID)
			wentOffline = true
		}
	}
	if set := h.byToken[c.tokenHash]; set != nil {
		delete(set, c)
		if len(set) == 0 {
			delete(h.byToken, c.tokenHash)
		}
	}
	if wentOffline && len(h.clients) > 0 {
		h.broadcastLocked(encodeOnlineFrame("presence", h.onlineLocked()))
	}
	h.mu.Unlock()
	c.kill()
}

type messageFrame struct {
	Type    string  `json:"type"`
	Message Message `json:"message"`
}

// BroadcastMessage sends {"type":"message","message":...} to every online
// connection. HTTP POST and WebSocket chat both funnel through here.
func (h *Hub) BroadcastMessage(m Message) {
	b, err := json.Marshal(messageFrame{Type: "message", Message: m})
	if err != nil {
		h.log.Error("序列化消息广播失败", "err", err)
		return
	}
	h.mu.Lock()
	h.broadcastLocked(b)
	h.mu.Unlock()
}

// UpdateDisplayName refreshes the cached display name of every connection of
// a user and, when the user is online, broadcasts a presence frame so every
// client sees the new name in the online list. It reports whether the user was
// online (and therefore whether a presence frame was broadcast).
func (h *Hub) UpdateDisplayName(userID, displayName string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	set := h.byUser[userID]
	if len(set) == 0 {
		return false
	}
	for c := range set {
		c.setDisplayName(displayName)
	}
	h.broadcastLocked(encodeOnlineFrame("presence", h.onlineLocked()))
	return true
}

// DisconnectUser closes every connection of a user (account disabled).
func (h *Hub) DisconnectUser(userID string) {
	h.mu.Lock()
	var targets []*wsClient
	for c := range h.byUser[userID] {
		targets = append(targets, c)
	}
	h.mu.Unlock()
	for _, c := range targets {
		c.kill()
		c.closeConn()
		h.unregister(c)
	}
}

// DisconnectSession closes every connection authenticated with one session
// token (logout / password reset).
func (h *Hub) DisconnectSession(tokenHash string) {
	h.mu.Lock()
	var targets []*wsClient
	for c := range h.byToken[tokenHash] {
		targets = append(targets, c)
	}
	h.mu.Unlock()
	for _, c := range targets {
		c.kill()
		c.closeConn()
		h.unregister(c)
	}
}

// closeAll tears down every connection during shutdown without emitting
// presence frames.
func (h *Hub) closeAll() {
	h.mu.Lock()
	targets := make([]*wsClient, 0, len(h.clients))
	for c := range h.clients {
		targets = append(targets, c)
	}
	h.clients = make(map[*wsClient]struct{})
	h.byUser = make(map[string]map[*wsClient]struct{})
	h.byToken = make(map[string]map[*wsClient]struct{})
	h.mu.Unlock()
	for _, c := range targets {
		c.kill()
		c.closeConn()
	}
}
