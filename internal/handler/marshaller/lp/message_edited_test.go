package lpmarshaller

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

// The long-poll batch serializes the domain model as is, so the edited event's
// seq rides on the model's own JSON tag.
func TestMarshalBatch_MessageEdited_SeqInJSON(t *testing.T) {
	m := &model.MessageEdited{ID: uuid.New(), ThreadID: uuid.New(), Text: "synthetic", Version: 2, Seq: 7}

	data, err := New().MarshalBatch([]event.Eventer{event.NewMessageEditedEvent(m, uuid.New())}, model.Viewer{})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var out struct {
		Events []struct {
			Type    string                     `json:"type"`
			Payload map[string]json.RawMessage `json:"payload"`
		} `json:"events"`
	}
	if err := json.Unmarshal(data.([]byte), &out); err != nil {
		t.Fatalf("unmarshal %s: %v", data, err)
	}

	if len(out.Events) != 1 || out.Events[0].Type != "message_edited" {
		t.Fatalf("batch = %s, want one message_edited event", data)
	}

	var seq int64
	if err := json.Unmarshal(out.Events[0].Payload["seq"], &seq); err != nil || seq != 7 {
		t.Fatalf("seq = %s (err %v), want 7", out.Events[0].Payload["seq"], err)
	}
}
