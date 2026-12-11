package wsmarshaller

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

// The edited event a WS client receives carries the message seq next to its id.
func TestMarshal_MessageEdited_SeqInJSON(t *testing.T) {
	m := &model.MessageEdited{ID: uuid.New(), ThreadID: uuid.New(), Text: "synthetic", Version: 2, Seq: 7}

	data, err := New().Marshal(event.NewMessageEditedEvent(m, uuid.New()), model.Viewer{})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var out struct {
		Payload map[string]map[string]json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(data.([]byte), &out); err != nil {
		t.Fatalf("unmarshal %s: %v", data, err)
	}

	edited, ok := out.Payload[EventMessageEdited.String()]
	if !ok {
		t.Fatalf("payload = %s, want %s", data, EventMessageEdited)
	}

	var seq int64
	if err := json.Unmarshal(edited["seq"], &seq); err != nil || seq != 7 {
		t.Fatalf("seq = %s (err %v), want 7", edited["seq"], err)
	}
}
