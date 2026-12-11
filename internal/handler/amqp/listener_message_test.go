package amqp

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/model"
	"github.com/webitel/im-delivery-service/internal/domain/registry"
	"github.com/webitel/im-delivery-service/internal/handler/amqp/payload"
)

// --- test doubles -----------------------------------------------------------

type fakeEnricher struct{ peers []model.Peer }

func (f fakeEnricher) Resolve(_ context.Context, _ int32, _ ...uuid.UUID) ([]model.Peer, error) {
	return f.peers, nil
}

// leaderStub reports leadership so computeLocalTargets fans out to every
// participant, keeping the target set independent of the local hub.
type leaderStub struct{}

func (leaderStub) IsLeader() bool { return true }

type hubStub struct{}

func (hubStub) Broadcast(event.Eventer)     {}
func (hubStub) Register(registry.Connector) {}
func (hubStub) Unregister(_, _ uuid.UUID)   {}
func (hubStub) Connected(uuid.UUID) bool    { return false }
func (hubStub) Shutdown()                   {}

func (hubStub) CloseUser(uuid.UUID, event.Eventer) int { return 0 }

func strPtr(s string) *string { return &s }

// --- tests ------------------------------------------------------------------

const (
	customerID = "11111111-1111-1111-1111-111111111111"
	ownerBotID = "22222222-2222-2222-2222-222222222222"
	ctrlBotID  = "33333333-3333-3333-3333-333333333333"
)

func newHandler(peers []model.Peer) *MessageHandler {
	return &MessageHandler{
		hub:      hubStub{},
		logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		enricher: fakeEnricher{peers: peers},
		leader:   leaderStub{},
	}
}

func targetSet(t *testing.T, events []event.Eventer) map[uuid.UUID]bool {
	t.Helper()

	set := make(map[uuid.UUID]bool, len(events))
	for _, e := range events {
		set[e.GetUserID()] = true
	}

	return set
}

// echoRecipientMemberIDs returns the member_ids in the To of the sender-echo event — the
// event that is published to RabbitMQ (events[0]) and whose To flow-manager iterates to
// start bot schemas. This is the list that actually decides which bots get woken.
func echoRecipientMemberIDs(t *testing.T, events []event.Eventer, senderID uuid.UUID) map[string]bool {
	t.Helper()

	for _, e := range events {
		if e.GetUserID() != senderID {
			continue
		}

		msg, ok := e.GetPayload().(*model.Message)
		if !ok {
			t.Fatalf("echo payload is not *model.Message")
		}

		ids := make(map[string]bool, len(msg.To))
		for _, p := range msg.To {
			ids[p.MemberID] = true
		}

		return ids
	}

	t.Fatalf("no echo event for sender %s", senderID)

	return nil
}

// A customer message on a thread whose control stack has a bot ON TOP of the
// owner bot must reach only the active controller, never the suspended owner.
func TestOnMessageCreatedV1_SkipsNonControllerBot(t *testing.T) {
	peers := []model.Peer{
		{ID: uuid.MustParse(customerID), IsBot: false},
		{ID: uuid.MustParse(ownerBotID), IsBot: true},
		{ID: uuid.MustParse(ctrlBotID), IsBot: true},
	}

	raw := &payload.MessageCreatedV1{
		MessageID: uuid.NewString(),
		ThreadID:  uuid.NewString(),
		DomainID:  1,
		From:      payload.Peer{ContactID: customerID, MemberID: "c-mem"},
		To: []payload.Recipient{
			{ContactID: ownerBotID, MemberID: "ob-mem", IsBot: true},
			{ContactID: ctrlBotID, MemberID: "cb-mem", IsBot: true},
		},
		BotControllerMemberID: strPtr("cb-mem"),
	}

	events, err := newHandler(peers).OnMessageCreatedV1(context.Background(), raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	set := targetSet(t, events)

	if !set[uuid.MustParse(customerID)] {
		t.Errorf("customer (sender echo) must receive the message")
	}
	if !set[uuid.MustParse(ctrlBotID)] {
		t.Errorf("active controller bot must receive the message")
	}
	if set[uuid.MustParse(ownerBotID)] {
		t.Errorf("suspended owner bot must NOT be triggered by an inbound message")
	}

	// The event flow-manager actually consumes is the sender echo; its To must not carry the
	// suspended owner bot (member ob-mem), or flow-manager would start the owner's schema.
	echo := echoRecipientMemberIDs(t, events, uuid.MustParse(customerID))
	if echo["ob-mem"] {
		t.Errorf("echo (RabbitMQ) To must not include the suspended owner bot")
	}
	if !echo["cb-mem"] {
		t.Errorf("echo (RabbitMQ) To must include the active controller bot")
	}
}

// Regression: bot-ness is per-thread-membership, so the contact enricher may report the
// owner bot's contact as NOT a bot. The event's to[].is_bot is authoritative and must win —
// otherwise the owner is treated as a human, never filtered, and started on every message.
func TestOnMessageCreatedV1_EventIsBotOverridesEnricher(t *testing.T) {
	// Enricher wrongly says the owner contact is not a bot.
	peers := []model.Peer{
		{ID: uuid.MustParse(customerID), IsBot: false},
		{ID: uuid.MustParse(ownerBotID), IsBot: false},
		{ID: uuid.MustParse(ctrlBotID), IsBot: true},
	}

	raw := &payload.MessageCreatedV1{
		MessageID: uuid.NewString(),
		ThreadID:  uuid.NewString(),
		DomainID:  1,
		From:      payload.Peer{ContactID: customerID, MemberID: "c-mem"},
		To: []payload.Recipient{
			{ContactID: ownerBotID, MemberID: "ob-mem", IsBot: true}, // event: it IS a bot
			{ContactID: ctrlBotID, MemberID: "cb-mem", IsBot: true},
		},
		BotControllerMemberID: strPtr("cb-mem"),
	}

	events, err := newHandler(peers).OnMessageCreatedV1(context.Background(), raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if targetSet(t, events)[uuid.MustParse(ownerBotID)] {
		t.Errorf("owner must be filtered using event is_bot even when the enricher says otherwise")
	}
}

// The owner bot receives the message when it IS the active controller — a normal
// thread where the owner is the only/handling bot. It keeps triggering on every
// new client message for as long as it stays the controller.
func TestOnMessageCreatedV1_OwnerAsControllerReceives(t *testing.T) {
	peers := []model.Peer{
		{ID: uuid.MustParse(customerID), IsBot: false},
		{ID: uuid.MustParse(ownerBotID), IsBot: true},
	}

	raw := &payload.MessageCreatedV1{
		MessageID: uuid.NewString(),
		ThreadID:  uuid.NewString(),
		DomainID:  1,
		From:      payload.Peer{ContactID: customerID, MemberID: "c-mem"},
		To: []payload.Recipient{
			{ContactID: ownerBotID, MemberID: "ob-mem", IsBot: true},
		},
		BotControllerMemberID: strPtr("ob-mem"),
	}

	events, err := newHandler(peers).OnMessageCreatedV1(context.Background(), raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !targetSet(t, events)[uuid.MustParse(ownerBotID)] {
		t.Errorf("owner bot acting as controller must receive the message")
	}
}

// Control released (no controller) — e.g. the conversation was handed off to a human
// agent. No bot may be woken, so an inbound message does not re-trigger the owner bot.
func TestOnMessageCreatedV1_NoControllerWakesNoBot(t *testing.T) {
	peers := []model.Peer{
		{ID: uuid.MustParse(customerID), IsBot: false},
		{ID: uuid.MustParse(ownerBotID), IsBot: true},
	}

	raw := &payload.MessageCreatedV1{
		MessageID: uuid.NewString(),
		ThreadID:  uuid.NewString(),
		DomainID:  1,
		From:      payload.Peer{ContactID: customerID, MemberID: "c-mem"},
		To: []payload.Recipient{
			{ContactID: ownerBotID, MemberID: "ob-mem", IsBot: true},
		},
		BotControllerMemberID: nil,
	}

	events, err := newHandler(peers).OnMessageCreatedV1(context.Background(), raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	set := targetSet(t, events)
	if set[uuid.MustParse(ownerBotID)] {
		t.Errorf("no bot may be woken while control is released (agent handling)")
	}
	if !set[uuid.MustParse(customerID)] {
		t.Errorf("the human sender echo must still be delivered")
	}
}

// An operator message must title the external recipient's push with the operator's chat
// name, while the operator's own echo keeps the real name.
func TestOnMessageCreatedV1_PushSenderNameFollowsChatNameRule(t *testing.T) {
	operatorID := uuid.MustParse(ownerBotID)
	clientID := uuid.MustParse(customerID)

	peers := []model.Peer{
		{ID: operatorID, Sub: "op", Issuer: model.IssuerWebitel, Name: "Ivan", ChatName: "Support"},
		{ID: clientID, Sub: "client", Issuer: "portal", Name: "Client"},
	}

	raw := &payload.MessageCreatedV1{
		MessageID: uuid.NewString(),
		ThreadID:  uuid.NewString(),
		DomainID:  1,
		From:      payload.Peer{ContactID: operatorID.String(), MemberID: "op-mem"},
		To: []payload.Recipient{
			{ContactID: clientID.String(), MemberID: "c-mem"},
		},
	}

	events, err := newHandler(peers).OnMessageCreatedV1(context.Background(), raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got := make(map[uuid.UUID]string, len(events))
	for _, e := range events {
		got[e.GetUserID()] = e.GetMetadata()["sender_name"]
	}

	if got[clientID] != "Support" {
		t.Errorf("external recipient push sender_name = %q, want %q", got[clientID], "Support")
	}

	if got[operatorID] != "Ivan" {
		t.Errorf("operator echo sender_name = %q, want %q", got[operatorID], "Ivan")
	}
}
