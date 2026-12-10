package wsmarshaller

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

func TestMarshal_Resync(t *testing.T) {
	ev := event.NewSystemEvent(uuid.New(), event.Resync, &model.ResyncPayload{})

	data, err := New().Marshal(ev, model.Viewer{})
	if err != nil {
		t.Fatal(err)
	}

	var out struct {
		Payload map[string]json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(data.([]byte), &out); err != nil {
		t.Fatal(err)
	}

	if _, ok := out.Payload["resync_event"]; !ok {
		t.Fatalf("payload = %s, want resync_event", data)
	}
}

// The WS message carries seq and updates_cursor next to the content.
func TestMapMessage_SeqAndCursor(t *testing.T) {
	data, err := json.Marshal(mapMessage(&model.Message{ID: uuid.New(), Seq: 7, UpdatesCursor: "99.1"}, model.IssuerWebitel))
	if err != nil {
		t.Fatal(err)
	}

	var out struct {
		Seq           int64  `json:"seq"`
		UpdatesCursor string `json:"updates_cursor"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}

	if out.Seq != 7 || out.UpdatesCursor != "99.1" {
		t.Fatalf("json = %s", data)
	}
}

// A status event carries the member as an object and the failure as {code, message}.
func TestMapMessageStatus_MemberAndError(t *testing.T) {
	data, err := json.Marshal(mapMessageStatus(&model.MessageStatusUpdate{
		ThreadID: uuid.New(), Status: "failed", MessageIDs: []uuid.UUID{uuid.New()},
		Member: &model.Peer{MemberID: "m-1", Role: 3, Sub: "3", Name: "Admin"},
		Error:  map[string]any{"code": "recipient_blocked", "message": "Recipient is unavailable"},
	}, model.IssuerWebitel))
	if err != nil {
		t.Fatal(err)
	}

	var out struct {
		Member struct {
			ID      string `json:"id"`
			Contact struct {
				Name string `json:"name"`
			} `json:"contact"`
		} `json:"member"`
		MemberID *string `json:"member_id"`
		Error    struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}

	if out.Member.ID != "m-1" || out.Member.Contact.Name != "Admin" || out.MemberID != nil ||
		out.Error.Code != "recipient_blocked" || out.Error.Message != "Recipient is unavailable" {
		t.Fatalf("json = %s", data)
	}
}

// A read carries the reader's unread count, zero included; delivered carries none.
func TestMapMessageStatus_UnreadCount(t *testing.T) {
	zero := int64(0)

	read, err := json.Marshal(mapMessageStatus(&model.MessageStatusUpdate{Status: "read", UpToSeq: 121, UnreadCount: &zero}, model.IssuerWebitel))
	if err != nil {
		t.Fatal(err)
	}

	delivered, err := json.Marshal(mapMessageStatus(&model.MessageStatusUpdate{Status: "delivered", UpToSeq: 121}, model.IssuerWebitel))
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(read), `"unread_count":0`) {
		t.Errorf("read = %s, want unread_count 0", read)
	}

	if strings.Contains(string(delivered), "unread_count") {
		t.Errorf("delivered = %s, want no unread_count", delivered)
	}
}

func TestMarshal_MessageConversation(t *testing.T) {
	tests := []struct {
		name string
		conv string
		want string
	}{
		{name: "message in a conversation", conv: "0193a7d9-02c4-7b1a-8e55-6f0a2d3c4b11", want: `"conversation_id":"0193a7d9-02c4-7b1a-8e55-6f0a2d3c4b11"`},
		{name: "message outside any conversation"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := event.NewMessageEvent(&model.Message{ID: uuid.New(), ThreadID: uuid.New(), ConversationID: tt.conv}, uuid.New())

			data, err := New().Marshal(ev, model.Viewer{Iss: model.IssuerWebitel})
			if err != nil {
				t.Fatal(err)
			}

			body := string(data.([]byte))
			if tt.want == "" {
				if strings.Contains(body, "conversation_id") {
					t.Fatalf("message outside a conversation must omit conversation_id, got %s", body)
				}

				return
			}

			if !strings.Contains(body, tt.want) {
				t.Fatalf("payload = %s, want %s", body, tt.want)
			}
		})
	}
}
