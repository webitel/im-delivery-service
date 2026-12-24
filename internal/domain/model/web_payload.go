package model

import (
	"strconv"
	"unicode/utf8"
)

// WebPayload is the notification JSON shared by the web proxy and direct senders.
type WebPayload struct {
	EventID   string    `json:"event_id"`
	ThreadID  string    `json:"thread_id"`
	MessageID string    `json:"message_id"`
	Type      string    `json:"type"`
	Text      string    `json:"text"`
	Sender    WebSender `json:"sender"`
	Files     *WebFiles `json:"files,omitempty"`
	CreatedAt int64     `json:"created_at"`
}

type WebSender struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type WebFiles struct {
	First string `json:"first"`
	Count int    `json:"count"`
}

const (
	webTextRunes = 256
	webFileRunes = 100
)

// NewWebPayload builds the payload from the request event id and metadata.
func NewWebPayload(req *PushRequest) WebPayload {
	meta := req.Metadata
	created, _ := strconv.ParseInt(meta["message.created_at"], 10, 64)

	payload := WebPayload{
		EventID:   req.CollapseID,
		ThreadID:  meta["chat.id"],
		MessageID: meta["message.id"],
		Type:      meta["message.type"],
		Text:      cutRunes(meta["message.text"], webTextRunes),
		Sender:    WebSender{ID: meta["sender.id"], Name: meta["sender_name"]},
		CreatedAt: created,
	}

	if count, _ := strconv.Atoi(meta["file.count"]); count > 0 {
		payload.Files = &WebFiles{First: cutRunes(meta["file.name"], webFileRunes), Count: count}
	}

	return payload
}

func cutRunes(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}

	return string([]rune(text)[:limit])
}
