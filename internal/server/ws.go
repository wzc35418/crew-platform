package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// wsUpgrader upgrades /api/v1/ws. Cross-origin handshakes are accepted because
// authentication is an explicit bearer token (query or subprotocol) — never a
// cookie — so a third-party page cannot ride an ambient session.
var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin:     func(*http.Request) bool { return true },
}

// handleWS implements GET /api/v1/ws. The token is accepted as:
//   - ?token=<token>
//   - Sec-WebSocket-Protocol: bearer.<token> (echoed back on success)
//   - Authorization: Bearer <token>
//
// Authentication happens before the upgrade, so bad, expired or disabled
// tokens receive a normal HTTP 401 JSON response.
func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	chosenProto := ""
	for _, proto := range websocket.Subprotocols(r) {
		if strings.HasPrefix(proto, "bearer.") && len(proto) > len("bearer.") {
			if chosenProto == "" {
				chosenProto = proto
			}
			if token == "" {
				token = strings.TrimPrefix(proto, "bearer.")
			}
		}
	}
	if token == "" {
		token = bearerToken(r)
	}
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

	up := wsUpgrader
	if chosenProto != "" {
		// Echo the client's bearer subprotocol so browser WebSocket clients,
		// which fail the handshake when no offered protocol is selected, work.
		up.Subprotocols = []string{chosenProto}
	}
	conn, err := up.Upgrade(w, r, nil)
	if err != nil {
		// Upgrade has already written an HTTP error response.
		s.log.Debug("WebSocket 升级失败", "err", err)
		return
	}

	c := &wsClient{
		conn:      conn,
		userID:    u.ID,
		username:  u.Username,
		tokenHash: th,
		user:      u,
		send:      make(chan []byte, s.cfg.WSClientSendBuffer),
		done:      make(chan struct{}),
	}
	s.hub.register(c)
	go s.writePump(c)
	go s.readPump(c)
}

// writePump is the only goroutine that writes data frames to the connection.
// It sends a protocol-level ping every wsPingPeriod and exits when the client
// is killed, when a write fails or when a ping cannot be delivered.
func (s *Server) writePump(c *wsClient) {
	ticker := time.NewTicker(wsPingPeriod)
	defer func() {
		ticker.Stop()
		c.kill()
		c.closeConn()
		s.hub.unregister(c)
	}()
	for {
		select {
		case data := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
			if err := c.conn.WriteMessage(websocket.TextMessage, data); err != nil {
				return
			}
		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		case <-c.done:
			return
		}
	}
}

// readPump reads inbound frames. The read deadline is refreshed by inbound
// data and by pong frames; a silent client is disconnected after wsPongWait.
func (s *Server) readPump(c *wsClient) {
	defer func() {
		s.hub.unregister(c)
		c.kill()
		c.closeConn()
	}()
	c.conn.SetReadLimit(maxInboundWSMessageBytes)
	_ = c.conn.SetReadDeadline(time.Now().Add(wsPongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(wsPongWait))
	})
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		_ = c.conn.SetReadDeadline(time.Now().Add(wsPongWait))
		s.handleWSInbound(c, data)
	}
}

type wsInbound struct {
	Type    string `json:"type"`
	Channel string `json:"channel"`
	Content string `json:"content"`
}

type wsErrorFrame struct {
	Type          string `json:"type"`
	Error         string `json:"error"`
	Message       string `json:"message"`
	RetryAfterSec int    `json:"retryAfterSec,omitempty"`
}

func wsErrorBytes(e *apiErr) []byte {
	b, err := json.Marshal(wsErrorFrame{Type: "error", Error: e.Code, Message: e.Message, RetryAfterSec: e.RetryAfterSec})
	if err != nil {
		return []byte(`{"type":"error","error":"internal_error","message":"服务器内部错误"}`)
	}
	return b
}

// sendToClient queues one frame directly to a single connection; a full queue
// means the client is not reading, so it is disconnected.
func sendToClient(c *wsClient, data []byte) {
	select {
	case c.send <- data:
	default:
		c.kill()
		c.closeConn()
	}
}

// handleWSInbound processes one client->server frame: ping, chat or an error.
func (s *Server) handleWSInbound(c *wsClient, data []byte) {
	var in wsInbound
	if err := json.Unmarshal(data, &in); err != nil {
		sendToClient(c, wsErrorBytes(newAPIErr(http.StatusBadRequest, "invalid_message", "消息格式错误，需为 JSON 对象")))
		return
	}
	switch in.Type {
	case "ping":
		sendToClient(c, []byte(`{"type":"pong"}`))
	case "chat":
		msg, ae := s.createChatMessage(c.snapshotUser(), in.Channel, in.Content)
		if ae != nil {
			sendToClient(c, wsErrorBytes(ae))
			return
		}
		s.hub.BroadcastMessage(msg)
	default:
		sendToClient(c, wsErrorBytes(newAPIErr(http.StatusBadRequest, "unknown_type", "未知的消息类型（支持 ping、chat）")))
	}
}
