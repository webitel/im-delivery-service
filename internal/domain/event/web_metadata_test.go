package event

import (
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/model"
)

func newMessage() *model.Message {
	return &model.Message{
		ID:        uuid.New(),
		ThreadID:  uuid.New(),
		From:      model.Peer{ID: uuid.New(), Name: "Ihor"},
		Type:      "text",
		Text:      "hello",
		CreatedAt: 1734441600000,
	}
}

// AC-S4 metadata keys (CONTRACTS decision 1).
func TestNewMessageEventWebMetadata(t *testing.T) {
	long := strings.Repeat("щ", 300)

	tests := []struct {
		name      string
		mutate    func(*model.Message)
		wantType  string
		wantText  string
		wantName  string
		wantCount string
	}{
		{
			name:     "text is raw and untruncated",
			mutate:   func(m *model.Message) { m.Text = long },
			wantType: "text",
			wantText: long,
		},
		{
			name: "images",
			mutate: func(m *model.Message) {
				m.Type, m.Text = "image", ""
				m.Images = []*model.Image{{Name: "a.jpg"}, {Name: "b.jpg"}, {Name: "c.jpg"}}
			},
			wantType:  "image",
			wantName:  "a.jpg",
			wantCount: "3",
		},
		{
			name: "documents with caption",
			mutate: func(m *model.Message) {
				m.Type, m.Text = "document", "see"
				m.Documents = []*model.Document{{Name: "x.pdf"}, {Name: "y.pdf"}}
			},
			wantType:  "document",
			wantText:  "see",
			wantName:  "x.pdf",
			wantCount: "2",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := newMessage()
			tt.mutate(msg)

			meta := NewMessageEvent(msg, uuid.New()).GetMetadata()

			if meta["message.type"] != tt.wantType {
				t.Errorf("message.type = %q, want %q", meta["message.type"], tt.wantType)
			}

			if meta["message.text"] != tt.wantText && tt.wantText != "" {
				t.Errorf("message.text = %q, want %q", meta["message.text"], tt.wantText)
			}

			if tt.wantText == "" && meta["message.text"] != "" {
				t.Errorf("message.text = %q, want empty", meta["message.text"])
			}

			if meta["sender.id"] != msg.From.ID.String() {
				t.Errorf("sender.id = %q", meta["sender.id"])
			}

			if meta["message.created_at"] != strconv.FormatInt(msg.CreatedAt, 10) {
				t.Errorf("message.created_at = %q", meta["message.created_at"])
			}

			if meta["file.name"] != tt.wantName {
				t.Errorf("file.name = %q, want %q", meta["file.name"], tt.wantName)
			}

			if tt.wantCount != "" && meta["file.count"] != tt.wantCount {
				t.Errorf("file.count = %q, want %q", meta["file.count"], tt.wantCount)
			}
		})
	}
}

// AC-S4-7: mobile Data/Title/Body stay as before.
func TestNewMessageEventMobilePushUnchanged(t *testing.T) {
	msg := newMessage()
	msg.Text = strings.Repeat("a", 200)
	msg.Images = []*model.Image{{Name: "a.jpg"}}

	ev := NewMessageEvent(msg, uuid.New())

	var req model.PushRequest
	req.FillFromEvent(ev)

	if req.Title != "New Message from Ihor" {
		t.Errorf("title = %q", req.Title)
	}

	if req.Body != strings.Repeat("a", model.MaxBodyLength)+"..." {
		t.Errorf("body = %q", req.Body)
	}

	want := map[string]string{
		"type":       "UpdateNewMessage",
		"chat.id":    msg.ThreadID.String(),
		"message.id": msg.ID.String(),
	}

	if len(req.Data) != len(want) {
		t.Fatalf("data = %v, want exactly %v", req.Data, want)
	}

	for k, v := range want {
		if req.Data[k] != v {
			t.Errorf("data[%s] = %q, want %q", k, req.Data[k], v)
		}
	}
}
