package server

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// newID returns a random UUIDv4 identifier.
func newID() string {
	return uuid.NewString()
}

type channelsResponse struct {
	Channels []Channel `json:"channels"`
}

// handleListChannels implements GET /api/v1/chat/channels.
func (s *Server) handleListChannels(w http.ResponseWriter, r *http.Request) {
	channels, err := s.store.listChannels()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if channels == nil {
		channels = []Channel{}
	}
	writeJSON(w, http.StatusOK, channelsResponse{Channels: channels})
}

type messagesResponse struct {
	Messages []Message `json:"messages"`
	HasMore  bool      `json:"hasMore"`
}

// handleListMessages implements GET /api/v1/chat/messages with cursor
// pagination: newest page first (returned in ascending time order), older
// pages via before=<messageId>.
func (s *Server) handleListMessages(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	channelID := strings.TrimSpace(q.Get("channel"))
	beforeID := strings.TrimSpace(q.Get("before"))

	limit := 50
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100 {
			writeError(w, newAPIErr(http.StatusBadRequest, "invalid_limit", "limit 必须是 1..100 的整数"))
			return
		}
		limit = n
	}

	if _, err := s.store.getChannel(channelID); err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, newAPIErr(http.StatusNotFound, "channel_not_found", "频道不存在"))
			return
		}
		s.internalError(w, r, err)
		return
	}

	msgs, hasMore, err := s.store.listMessages(channelID, beforeID, limit)
	if err != nil {
		if errors.Is(err, errInvalidBefore) {
			writeError(w, newAPIErr(http.StatusBadRequest, "invalid_before", "before 指定的消息不存在"))
			return
		}
		s.internalError(w, r, err)
		return
	}
	if msgs == nil {
		msgs = []Message{}
	}
	writeJSON(w, http.StatusOK, messagesResponse{Messages: msgs, HasMore: hasMore})
}

// handlePostMessage implements POST /api/v1/chat/messages. The message is
// persisted and then broadcast to every online WebSocket connection.
func (s *Server) handlePostMessage(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Channel string `json:"channel"`
		Content string `json:"content"`
	}
	if ae := decodeJSONBody(w, r, &req); ae != nil {
		writeError(w, ae)
		return
	}
	msg, ae := s.createChatMessage(authFrom(r).user, req.Channel, req.Content)
	if ae != nil {
		writeError(w, ae)
		return
	}
	s.hub.BroadcastMessage(msg)
	writeJSON(w, http.StatusCreated, msg)
}

// createChatMessage validates, rate-limits and persists a chat message. It is
// the single shared path for HTTP POST and WebSocket chat, so both enforce
// identical rules. On success the caller broadcasts the returned message.
func (s *Server) createChatMessage(user userRecord, channelID, content string) (Message, *apiErr) {
	channelID = strings.TrimSpace(channelID)
	if _, err := s.store.getChannel(channelID); err != nil {
		if errors.Is(err, errNotFound) {
			return Message{}, newAPIErr(http.StatusNotFound, "channel_not_found", "频道不存在")
		}
		s.log.Error("查询频道失败", "err", err)
		return Message{}, errInternal
	}

	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return Message{}, newAPIErr(http.StatusBadRequest, "invalid_content", "消息内容不能为空")
	}
	if runeLen(trimmed) > ChatMaxLength {
		return Message{}, newAPIErr(http.StatusBadRequest, "invalid_content", fmt.Sprintf("消息内容不能超过 %d 个字符", ChatMaxLength))
	}

	if ok, retry := s.messageLimiter.allow(user.ID, MessageRateLimit, MessageRateWindow); !ok {
		return Message{}, &apiErr{
			Status:        http.StatusTooManyRequests,
			Code:          "rate_limited",
			Message:       fmt.Sprintf("发送过于频繁，请 %d 秒后再试", retry),
			RetryAfterSec: retry,
		}
	}

	msg := Message{
		ID:         newID(),
		ChannelID:  channelID,
		SenderID:   user.ID,
		SenderName: user.displayNameOrUsername(),
		Content:    trimmed,
		CreatedAt:  formatTime(s.now()),
	}
	if err := s.store.insertMessage(msg); err != nil {
		s.log.Error("保存消息失败", "err", err, "user", user.Username)
		return Message{}, errInternal
	}
	return msg, nil
}
