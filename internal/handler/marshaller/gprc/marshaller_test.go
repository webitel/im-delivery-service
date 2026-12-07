package grpcmarshaller

import (
	"testing"

	"github.com/google/uuid"

	impb "github.com/webitel/im-delivery-service/gen/go/delivery/v1"
	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

func senderName(t *testing.T, raw any) string {
	t.Helper()

	pb, ok := raw.(*impb.ServerEvent)
	if !ok {
		t.Fatalf("Marshal must return *impb.ServerEvent, got %T", raw)
	}

	return pb.GetMessageEvent().GetMessage().GetFrom().GetIdentity().GetName()
}

func TestMarshalOperatorNamePerReaderClass(t *testing.T) {
	m := New()
	msg := &model.Message{
		ID: uuid.New(), ThreadID: uuid.New(),
		From: model.Peer{Type: model.PeerUser, Sub: "op", Issuer: model.IssuerWebitel, Name: "Ivan Petrenko", ChatName: "Support"},
	}
	ev := event.NewMessageEvent(msg, uuid.New())

	internal, err := m.Marshal(ev, model.Viewer{Iss: model.IssuerWebitel})
	if err != nil {
		t.Fatalf("marshal internal: %v", err)
	}

	if got := senderName(t, internal); got != "Ivan Petrenko" {
		t.Errorf("internal reader: name=%q, want Ivan Petrenko", got)
	}

	external, err := m.Marshal(ev, model.Viewer{Iss: "portal"})
	if err != nil {
		t.Fatalf("marshal external: %v", err)
	}

	if got := senderName(t, external); got != "Support" {
		t.Errorf("external reader: name=%q, want Support", got)
	}

	again, err := m.Marshal(ev, model.Viewer{Iss: "portal"})
	if err != nil {
		t.Fatalf("marshal external again: %v", err)
	}

	if again != external {
		t.Errorf("second external marshal must return the cached message")
	}
}

func TestMarshalNonOperatorNameUnchanged(t *testing.T) {
	m := New()
	msg := &model.Message{
		ID: uuid.New(), ThreadID: uuid.New(),
		From: model.Peer{Type: model.PeerUser, Sub: "c", Issuer: "portal", Name: "Client", ChatName: "X"},
	}
	ev := event.NewMessageEvent(msg, uuid.New())

	for _, iss := range []string{"portal", model.IssuerWebitel} {
		raw, err := m.Marshal(ev, model.Viewer{Iss: iss})
		if err != nil {
			t.Fatalf("marshal for %q: %v", iss, err)
		}

		if got := senderName(t, raw); got != "Client" {
			t.Errorf("reader %q: name=%q, want Client", iss, got)
		}
	}
}
