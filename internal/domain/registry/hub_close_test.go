package registry

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

func TestHubCloseUser_SendsFinalAndDetachesAllSessions(t *testing.T) {
	hub := NewHub()
	defer hub.Shutdown()

	uid := uuid.New()
	other := uuid.New()

	c1 := &fakeConnector{id: uuid.New(), userID: uid}
	// A filter that rejects every system type must not hold back the final frame.
	c2 := &fakeConnector{id: uuid.New(), userID: uid, filter: func(string) bool { return false }}
	bystander := &fakeConnector{id: uuid.New(), userID: other}

	hub.Register(c1)
	hub.Register(c2)
	hub.Register(bystander)

	final := event.NewIdentityLinkedEvent(&model.IdentityLinked{TargetContactID: other}, uid)

	if got := hub.CloseUser(uid, final); got != 2 {
		t.Fatalf("closed = %d, want 2", got)
	}

	for _, c := range []*fakeConnector{c1, c2} {
		evs := c.getEvents()
		if len(evs) != 1 || evs[0] != final {
			t.Fatalf("conn %s events = %v, want only the final event", c.id, evs)
		}
	}

	// Detached sessions get nothing after the final event.
	hub.Broadcast(newEvent(uid))
	hub.Broadcast(newEvent(other))

	deadline := time.Now().Add(time.Second)
	for len(bystander.getEvents()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	if len(bystander.getEvents()) != 1 {
		t.Fatalf("bystander events = %d, want 1", len(bystander.getEvents()))
	}

	if n := len(c1.getEvents()) + len(c2.getEvents()); n != 2 {
		t.Fatalf("closed connections got %d events, want only the 2 final ones", n)
	}

	if got := hub.CloseUser(uid, final); got != 0 {
		t.Fatalf("second CloseUser closed %d, want 0", got)
	}
}

func TestHubCloseUser_UnknownUser(t *testing.T) {
	hub := NewHub()
	defer hub.Shutdown()

	if got := hub.CloseUser(uuid.New(), nil); got != 0 {
		t.Fatalf("closed = %d, want 0", got)
	}
}

// If the final frame cannot be queued, the transport is told to end the connection so
// the client reconnects instead of keeping a socket that receives nothing.
func TestHubCloseUser_FailedFinalSendTerminatesConnection(t *testing.T) {
	hub := NewHub()
	defer hub.Shutdown()

	uid := uuid.New()
	ok := &fakeConnector{id: uuid.New(), userID: uid}
	full := &fakeConnector{id: uuid.New(), userID: uid, sendFails: true}

	hub.Register(ok)
	hub.Register(full)

	final := event.NewIdentityLinkedEvent(&model.IdentityLinked{TargetContactID: uuid.New()}, uid)

	if got := hub.CloseUser(uid, final); got != 2 {
		t.Fatalf("closed = %d, want 2", got)
	}

	if got := full.getTerminated(); len(got) != 1 || got[0] != model.StatusIdentityLinked {
		t.Fatalf("terminated = %v, want [%s]", got, model.StatusIdentityLinked)
	}

	if got := ok.getTerminated(); len(got) != 0 {
		t.Fatalf("delivered connection terminated = %v, want none", got)
	}
}

// With a real connector whose buffer is saturated by high-priority events, the final
// frame is dropped by backpressure: Terminated() fires and the connector stays usable
// (it is not closed/recycled into the pool behind the transport's back).
func TestHubCloseUser_SaturatedConnectorIsTerminatedNotClosed(t *testing.T) {
	hub := NewHub()
	defer hub.Shutdown()

	uid := uuid.New()
	conn := NewConnector(context.Background(), uid, 1, nil)

	defer conn.Close()

	busy := event.NewIdentityLinkedEvent(&model.IdentityLinked{}, uid) // high priority
	if !conn.Send(busy, time.Millisecond) {
		t.Fatal("prefill send failed")
	}

	hub.Register(conn)

	final := event.NewIdentityLinkedEvent(&model.IdentityLinked{TargetContactID: uuid.New()}, uid)
	if got := hub.CloseUser(uid, final); got != 1 {
		t.Fatalf("closed = %d, want 1", got)
	}

	select {
	case <-conn.Terminated():
	default:
		t.Fatal("Terminated() not closed after a failed final send")
	}

	if conn.TerminateReason() != model.StatusIdentityLinked {
		t.Fatalf("reason = %q, want %q", conn.TerminateReason(), model.StatusIdentityLinked)
	}

	// Still the transport's connector: the buffered event is readable, channel open.
	select {
	case ev, ok := <-conn.Recv():
		if !ok || ev != busy {
			t.Fatalf("recv = %v %v, want the buffered event on an open channel", ev, ok)
		}
	default:
		t.Fatal("buffered event lost")
	}

	conn.Terminate("again") // idempotent

	if conn.TerminateReason() != model.StatusIdentityLinked {
		t.Fatalf("reason changed to %q", conn.TerminateReason())
	}
}
