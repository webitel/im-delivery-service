package lpmarshaller

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

func TestMarshalBatchKeepsRealNamesAndHidesChatName(t *testing.T) {
	m := New()
	operator := model.Peer{Sub: "op", Issuer: model.IssuerWebitel, Name: "Ivan Petrenko", ChatName: "Support"}
	msg := &model.Message{ID: uuid.New(), ThreadID: uuid.New(), From: operator, To: []model.Peer{operator}}
	ev := event.NewMessageEvent(msg, uuid.New())

	raw, err := m.MarshalBatch([]event.Eventer{ev}, model.Viewer{Iss: model.IssuerWebitel})
	if err != nil {
		t.Fatalf("marshal batch: %v", err)
	}

	body := string(raw.([]byte))
	if !strings.Contains(body, `"name":"Ivan Petrenko"`) {
		t.Errorf("LP must keep the real name, got %s", body)
	}

	if strings.Contains(body, "chat_name") || strings.Contains(body, "Support") {
		t.Errorf("LP must not expose chat_name, got %s", body)
	}

	if msg.From.ChatName != "Support" || msg.To[0].ChatName != "Support" {
		t.Errorf("marshaling must not mutate the shared payload")
	}
}

func TestMarshalExternalReaderSeesChatName(t *testing.T) {
	m := New()
	msg := &model.Message{
		ID: uuid.New(), ThreadID: uuid.New(),
		From: model.Peer{Sub: "op", Issuer: model.IssuerWebitel, Name: "Ivan Petrenko", ChatName: "Support"},
	}
	ev := event.NewMessageEvent(msg, uuid.New())

	raw, err := m.Marshal(ev, model.Viewer{Iss: "portal"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	got, ok := raw.(LPEvent).Payload.(*model.Message)
	if !ok {
		t.Fatalf("payload must be *model.Message, got %T", raw.(LPEvent).Payload)
	}

	if got.From.Name != "Support" || got.From.ChatName != "" {
		t.Errorf("external rendering: name=%q chat_name=%q", got.From.Name, got.From.ChatName)
	}

	if msg.From.Name != "Ivan Petrenko" {
		t.Errorf("marshaling must not mutate the shared payload")
	}
}

// Every LP payload carrying peers is copied with chat_name stripped, not only new messages.
func TestMarshalStripsChatNameFromAllPeerPayloads(t *testing.T) {
	m := New()
	operator := model.Peer{Sub: "op", Issuer: model.IssuerWebitel, Name: "Ivan Petrenko", ChatName: "Support"}
	reply := &model.ReplyTo{MessageID: uuid.New(), Sender: &operator}

	events := []event.Eventer{
		event.NewMessageEvent(&model.Message{ID: uuid.New(), ThreadID: uuid.New(), From: operator, ReplyTo: reply}, uuid.New()),
		event.NewMessageEditedEvent(&model.MessageEdited{ID: uuid.New(), ThreadID: uuid.New(), EditedBy: operator}, uuid.New()),
		event.NewMessageDeletedEvent(&model.MessageDeleted{ID: uuid.New(), ThreadID: uuid.New(), DeletedBy: operator}, uuid.New()),
		event.NewTypingEvent(&model.Typing{ThreadID: uuid.NewString(), From: operator}, uuid.New(), 1, 0),
	}

	raw, err := m.MarshalBatch(events, model.Viewer{Iss: model.IssuerWebitel})
	if err != nil {
		t.Fatalf("marshal batch: %v", err)
	}

	body := string(raw.([]byte))
	if strings.Contains(body, "chat_name") || strings.Contains(body, "Support") {
		t.Errorf("LP must not expose chat_name, got %s", body)
	}

	if strings.Count(body, `"name":"Ivan Petrenko"`) < 5 {
		t.Errorf("LP must keep the real name in every peer, got %s", body)
	}

	if reply.Sender.ChatName != "Support" {
		t.Errorf("marshaling must not mutate the shared reply sender")
	}
}

func TestMarshalBatchKeepsConversation(t *testing.T) {
	const conv = "0193a7d9-02c4-7b1a-8e55-6f0a2d3c4b11"

	ev := event.NewMessageEvent(&model.Message{ID: uuid.New(), ThreadID: uuid.New(), ConversationID: conv}, uuid.New())

	raw, err := New().MarshalBatch([]event.Eventer{ev}, model.Viewer{Iss: model.IssuerWebitel})
	if err != nil {
		t.Fatalf("marshal batch: %v", err)
	}

	if body := string(raw.([]byte)); !strings.Contains(body, `"conversation_id":"`+conv+`"`) {
		t.Fatalf("LP payload = %s, want the conversation", body)
	}
}
