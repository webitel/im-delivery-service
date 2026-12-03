package amqp

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/model"
	"github.com/webitel/im-delivery-service/internal/handler/amqp/payload"
)

// Every fan-out copy of an edit, the editor's echo included, carries the
// message seq the event came with.
func TestOnMessageEditedV1_EveryTargetGetsSeq(t *testing.T) {
	editor, recipient := uuid.New(), uuid.New()
	peers := []model.Peer{{ID: editor}, {ID: recipient}}

	raw := &payload.MessageEditedV1{
		MessageID: uuid.NewString(),
		ThreadID:  uuid.NewString(),
		DomainID:  1,
		EditedBy:  payload.Peer{ContactID: editor.String(), MemberID: "e-mem"},
		To:        []payload.Recipient{{ContactID: recipient.String(), MemberID: "r-mem"}},
		Body:      "synthetic",
		Version:   2,
		Seq:       7,
	}

	events, err := newHandler(peers).OnMessageEditedV1(context.Background(), raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if got := targetSet(t, events); !got[editor] || !got[recipient] {
		t.Fatalf("targets = %v, want editor and recipient", got)
	}

	for _, e := range events {
		msg, ok := e.GetPayload().(*model.MessageEdited)
		if !ok {
			t.Fatalf("payload is %T, want *model.MessageEdited", e.GetPayload())
		}

		if msg.Seq != 7 {
			t.Errorf("target %s: seq = %d, want 7", e.GetUserID(), msg.Seq)
		}
	}
}
