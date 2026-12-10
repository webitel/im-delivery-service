package amqp

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/model"
	"github.com/webitel/im-delivery-service/internal/handler/amqp/payload"
)

// closeHub records CloseUser calls.
type closeHub struct {
	hubStub

	closed []uuid.UUID
	finals []event.Eventer
}

func (h *closeHub) CloseUser(uid uuid.UUID, final event.Eventer) int {
	h.closed = append(h.closed, uid)
	h.finals = append(h.finals, final)

	return 1
}

type fakeDevices struct{ synced []uuid.UUID }

func (f *fakeDevices) GetDevices(context.Context, uuid.UUID) ([]model.Device, error) { return nil, nil }

func (f *fakeDevices) Sync(_ context.Context, uid uuid.UUID) ([]model.Device, error) {
	f.synced = append(f.synced, uid)

	return nil, nil
}

func newLinkHandler() (*MessageHandler, *closeHub, *fakeDevices) {
	hub := &closeHub{}
	devices := &fakeDevices{}

	return &MessageHandler{
		hub:            hub,
		logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		leader:         leaderStub{},
		deviceProvider: devices,
	}, hub, devices
}

func TestOnContactLinked_ClosesSourceAndSyncsDevices(t *testing.T) {
	h, hub, devices := newLinkHandler()
	source := uuid.New()
	target := uuid.New()

	events, err := h.OnContactLinkedV1(context.Background(), &payload.ContactLinkedUpdate{
		Source: &payload.AuthPayload{ID: "sess", Contact: &payload.ContactPayload{ID: source.String()}},
		Target: &payload.ContactPayload{ID: target.String()},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Handled locally on every node: nothing is replicated or pushed.
	if len(events) != 0 {
		t.Fatalf("events = %d, want 0", len(events))
	}

	if len(hub.closed) != 1 || hub.closed[0] != source {
		t.Fatalf("closed = %v, want [%s]", hub.closed, source)
	}

	final := hub.finals[0]
	if final.GetKind() != event.IdentityLinked || final.GetUserID() != source {
		t.Fatalf("final = kind %v user %v, want IdentityLinked for source", final.GetKind(), final.GetUserID())
	}

	p, ok := final.GetPayload().(*model.IdentityLinked)
	if !ok || p.TargetContactID != target {
		t.Fatalf("final payload = %+v, want target_contact_id %s", final.GetPayload(), target)
	}

	if len(devices.synced) != 1 || devices.synced[0] != source {
		t.Fatalf("synced = %v, want [%s]", devices.synced, source)
	}
}

func TestOnContactLinked_IgnoresMissingOrInvalidSource(t *testing.T) {
	for name, raw := range map[string]*payload.ContactLinkedUpdate{
		"no source":   {Target: &payload.ContactPayload{ID: uuid.NewString()}},
		"no contact":  {Source: &payload.AuthPayload{ID: "sess"}},
		"invalid uid": {Source: &payload.AuthPayload{Contact: &payload.ContactPayload{ID: "nope"}}},
	} {
		t.Run(name, func(t *testing.T) {
			h, hub, devices := newLinkHandler()

			if _, err := h.OnContactLinkedV1(context.Background(), raw); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if len(hub.closed) != 0 || len(devices.synced) != 0 {
				t.Fatalf("closed = %v synced = %v, want none", hub.closed, devices.synced)
			}
		})
	}
}
