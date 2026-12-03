package wsmarshaller

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

func newMessageEvent(from model.Peer) event.Eventer {
	msg := &model.Message{ID: uuid.New(), ThreadID: uuid.New(), From: from}

	return event.NewMessageEvent(msg, uuid.New())
}

func senderContact(t *testing.T, raw any) WSContact {
	t.Helper()

	data, ok := raw.([]byte)
	if !ok {
		t.Fatalf("Marshal must return []byte, got %T", raw)
	}

	var res struct {
		Payload map[string]struct {
			Sender struct {
				Contact WSContact `json:"contact"`
			} `json:"sender"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(data, &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	return res.Payload[EventMessage.String()].Sender.Contact
}

func TestMarshalOperatorNamePerReaderClass(t *testing.T) {
	m := New()
	ev := newMessageEvent(model.Peer{
		Sub: "op", Issuer: model.IssuerWebitel, Name: "Ivan Petrenko", ChatName: "Support", MemberID: "m1",
	})

	external, err := m.Marshal(ev, model.Viewer{Iss: "portal"})
	if err != nil {
		t.Fatalf("marshal external: %v", err)
	}

	if c := senderContact(t, external); c.Name != "Support" || c.Username != "Support" {
		t.Errorf("external reader: name=%q username=%q, want Support", c.Name, c.Username)
	}

	if c := senderContact(t, external); c.Iss != model.IssuerWebitel {
		t.Errorf("sender issuer must stay real, got %q", c.Iss)
	}

	internal, err := m.Marshal(ev, model.Viewer{Iss: model.IssuerWebitel})
	if err != nil {
		t.Fatalf("marshal internal: %v", err)
	}

	if c := senderContact(t, internal); c.Name != "Ivan Petrenko" || c.Username != "Ivan Petrenko" {
		t.Errorf("internal reader: name=%q username=%q, want Ivan Petrenko", c.Name, c.Username)
	}

	again, err := m.Marshal(ev, model.Viewer{Iss: "other-external"})
	if err != nil {
		t.Fatalf("marshal external again: %v", err)
	}

	if !bytes.Equal(again.([]byte), external.([]byte)) {
		t.Errorf("second external marshal must return the cached rendering")
	}

	if &again.([]byte)[0] != &external.([]byte)[0] {
		t.Errorf("second external marshal must reuse the cached slice")
	}
}

func TestMarshalNonOperatorNameUnchanged(t *testing.T) {
	m := New()
	ev := newMessageEvent(model.Peer{Sub: "c", Issuer: "portal", Name: "Client", ChatName: "X", MemberID: "m2"})

	for _, iss := range []string{"portal", model.IssuerWebitel} {
		raw, err := m.Marshal(ev, model.Viewer{Iss: iss})
		if err != nil {
			t.Fatalf("marshal for %q: %v", iss, err)
		}

		if c := senderContact(t, raw); c.Name != "Client" {
			t.Errorf("reader %q: name=%q, want Client", iss, c.Name)
		}
	}
}

func TestMarshalThreadMembersPerReaderClass(t *testing.T) {
	m := New()
	thread := &model.Thread{
		ID: uuid.New(),
		Members: []model.Peer{
			{Sub: "op", Issuer: model.IssuerWebitel, Name: "Ivan Petrenko", ChatName: "Support", MemberID: "m1"},
		},
	}
	ev := &event.Envelope[*model.Thread]{ID: uuid.New(), Payload: thread, UserID: uuid.New()}

	raw, err := m.Marshal(ev, model.Viewer{Iss: "portal"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var res struct {
		Payload map[string]struct {
			Members []struct {
				Contact WSContact `json:"contact"`
			} `json:"members"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(raw.([]byte), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	members := res.Payload[EventThreadCreated.String()].Members
	if len(members) != 1 || members[0].Contact.Name != "Support" {
		t.Errorf("external reader must see member chat name, got %+v", members)
	}
}

// Every peer-bearing event, not only new messages, names an operator per reader class.
func TestMarshalEditedByPerReaderClass(t *testing.T) {
	m := New()
	edited := &model.MessageEdited{
		ID: uuid.New(), ThreadID: uuid.New(),
		EditedBy: model.Peer{Sub: "op", Issuer: model.IssuerWebitel, Name: "Ivan Petrenko", Username: "ivan.p", ChatName: "Support"},
	}
	ev := event.NewMessageEditedEvent(edited, uuid.New())

	editor := func(raw any) WSContact {
		t.Helper()

		var res struct {
			Payload map[string]struct {
				EditedBy struct {
					Contact WSContact `json:"contact"`
				} `json:"edited_by"`
			} `json:"payload"`
		}
		if err := json.Unmarshal(raw.([]byte), &res); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}

		return res.Payload[EventMessageEdited.String()].EditedBy.Contact
	}

	external, err := m.Marshal(ev, model.Viewer{Iss: "portal"})
	if err != nil {
		t.Fatalf("marshal external: %v", err)
	}

	if c := editor(external); c.Name != "Support" || c.Username != "Support" {
		t.Errorf("external reader: name=%q username=%q, want Support", c.Name, c.Username)
	}

	internal, err := m.Marshal(ev, model.Viewer{Iss: model.IssuerWebitel})
	if err != nil {
		t.Fatalf("marshal internal: %v", err)
	}

	if c := editor(internal); c.Name != "Ivan Petrenko" || c.Username != "ivan.p" {
		t.Errorf("internal reader: name=%q username=%q, want real identity", c.Name, c.Username)
	}

	if bytes.Contains(external.([]byte), []byte("chat_name")) || bytes.Contains(internal.([]byte), []byte("chat_name")) {
		t.Errorf("chat_name must never be serialized raw")
	}
}

func TestMarshalTypingPerReaderClass(t *testing.T) {
	m := New()
	typing := &model.Typing{
		ThreadID: uuid.NewString(),
		From:     model.Peer{Sub: "op", Issuer: model.IssuerWebitel, Name: "Ivan Petrenko", ChatName: "Support"},
	}
	ev := event.NewTypingEvent(typing, uuid.New(), 1, 0)

	raw, err := m.Marshal(ev, model.Viewer{Iss: "portal"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	if !bytes.Contains(raw.([]byte), []byte(`"name":"Support"`)) || bytes.Contains(raw.([]byte), []byte("Ivan Petrenko")) {
		t.Errorf("external reader must see only the chat name, got %s", raw)
	}
}
