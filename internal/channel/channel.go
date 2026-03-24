package channel

import (
	"context"
	"encoding/json"
	"time"

	"github.com/opencode-ai/opencode/internal/logging"
	"github.com/opencode-ai/opencode/internal/pubsub"
)

// NotificationMethod is the MCP notification method for channel messages.
const NotificationMethod = "notifications/claude/channel"

// ChannelMessage represents an inbound message from an external channel (e.g. Telegram).
type ChannelMessage struct {
	Source     string          `json:"source"`
	Content    string          `json:"content"`
	ChatID     string          `json:"chat_id"`
	MessageID  string          `json:"message_id"`
	User       string          `json:"user"`
	UserID     string          `json:"user_id"`
	Timestamp  string          `json:"timestamp"`
	ImagePath  string          `json:"image_path,omitempty"`
	Attachment *AttachmentMeta `json:"attachment,omitempty"`
}

// AttachmentMeta holds metadata about an attachment on a channel message.
type AttachmentMeta struct {
	Kind   string `json:"kind"`
	FileID string `json:"file_id"`
	Size   string `json:"size"`
	MIME   string `json:"mime"`
	Name   string `json:"name"`
}

// Service provides channel message subscriptions and notification handling.
type Service interface {
	pubsub.Suscriber[ChannelMessage]
	HandleNotification(method string, params json.RawMessage)
}

type service struct {
	*pubsub.Broker[ChannelMessage]
}

// NewService creates a new channel service backed by a pubsub broker.
func NewService() Service {
	return &service{
		Broker: pubsub.NewBroker[ChannelMessage](),
	}
}

// HandleNotification parses an MCP notification and publishes a ChannelMessage event.
func (s *service) HandleNotification(method string, params json.RawMessage) {
	switch method {
	case NotificationMethod:
		s.handleChannelMessage(params)
	default:
		logging.Warn("channel: unhandled notification method", "method", method)
	}
}

// notificationParams mirrors the JSON-RPC notification params envelope.
// MCP notifications wrap the actual data under a nested structure; we try
// both a flat layout and a "params" wrapper to be resilient.
type notificationParams struct {
	// Flat fields (direct in params)
	Source     string          `json:"source"`
	Content    string          `json:"content"`
	ChatID     string          `json:"chat_id"`
	MessageID  string          `json:"message_id"`
	User       string          `json:"user"`
	UserID     string          `json:"user_id"`
	Timestamp  string          `json:"timestamp"`
	ImagePath  string          `json:"image_path"`
	Attachment *AttachmentMeta `json:"attachment"`
	Text       string          `json:"text"`
}

func (s *service) handleChannelMessage(raw json.RawMessage) {
	var np notificationParams
	if err := json.Unmarshal(raw, &np); err != nil {
		logging.Error("channel: failed to unmarshal notification params", "error", err)
		return
	}

	content := np.Content
	if content == "" {
		content = np.Text
	}

	ts := np.Timestamp
	if ts == "" {
		ts = time.Now().UTC().Format(time.RFC3339)
	}

	msg := ChannelMessage{
		Source:     np.Source,
		Content:    content,
		ChatID:     np.ChatID,
		MessageID:  np.MessageID,
		User:       np.User,
		UserID:     np.UserID,
		Timestamp:  ts,
		ImagePath:  np.ImagePath,
		Attachment: np.Attachment,
	}

	logging.Info("channel: received message",
		"source", msg.Source,
		"chat_id", msg.ChatID,
		"user", msg.User,
		"content_len", len(msg.Content),
	)

	s.Publish(pubsub.CreatedEvent, msg)
}

// Subscribe delegates to the embedded broker. Explicitly declared so the
// Service interface is satisfied even though the broker already has it.
func (s *service) Subscribe(ctx context.Context) <-chan pubsub.Event[ChannelMessage] {
	return s.Broker.Subscribe(ctx)
}
