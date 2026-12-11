package amqp

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/model"
	"github.com/webitel/im-delivery-service/internal/handler/amqp/payload"
)

// The identity_linked system message must reach EVERY bot of the thread, even while an
// operator controls it (no bot is the active controller): flow-manager updates the client
// identity from it and would otherwise keep the guest identity after handback.
func TestOnMessageCreatedV1_IdentityLinkedReachesAllBots(t *testing.T) {
	const operatorID = "44444444-4444-4444-4444-444444444444"

	peers := []model.Peer{
		{ID: uuid.MustParse(customerID)},
		{ID: uuid.MustParse(ownerBotID)},
		{ID: uuid.MustParse(ctrlBotID)},
		{ID: uuid.MustParse(operatorID)},
	}

	for name, controller := range map[string]*string{
		"operator controls (no bot controller)": nil,
		"operator member as controller":         strPtr("op-mem"),
		"other bot controls":                    strPtr("cb-mem"),
	} {
		t.Run(name, func(t *testing.T) {
			raw := &payload.MessageCreatedV1{
				MessageID: uuid.NewString(),
				ThreadID:  uuid.NewString(),
				DomainID:  1,
				Type:      "system",
				Body:      "Anonymous user logged in as John",
				From:      payload.Peer{ContactID: customerID, MemberID: "c-mem", Role: 4},
				To: []payload.Recipient{
					{ContactID: ownerBotID, MemberID: "ob-mem", Role: 2, IsBot: true},
					{ContactID: ctrlBotID, MemberID: "cb-mem", Role: 2, IsBot: true},
					{ContactID: operatorID, MemberID: "op-mem", Role: 2},
				},
				System: &payload.System{
					Type:     "identity_linked",
					Metadata: map[string]any{"source_member_id": "g-mem", "target_member_id": "c-mem"},
				},
				BotControllerMemberID: controller,
			}

			events, err := newHandler(peers).OnMessageCreatedV1(context.Background(), raw)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			// events[0] is the sender echo, the one published to RabbitMQ for flow-manager.
			if len(events) == 0 || events[0].GetUserID() != uuid.MustParse(customerID) {
				t.Fatalf("events[0] is not the sender echo")
			}

			echo, ok := events[0].GetPayload().(*model.Message)
			if !ok || echo.System == nil || echo.System.Type != "identity_linked" {
				t.Fatalf("echo payload = %+v, want identity_linked system message", events[0].GetPayload())
			}

			if echo.From.MemberID != "c-mem" || echo.From.Role != 4 || echo.From.IsBot {
				t.Fatalf("from = %+v, want member c-mem role 4 not bot", echo.From)
			}

			bots := map[string]model.Peer{}

			for _, p := range echo.To {
				if p.IsBot {
					bots[p.MemberID] = p
				}
			}

			for _, mid := range []string{"ob-mem", "cb-mem"} {
				p, ok := bots[mid]
				if !ok || p.Role != 2 {
					t.Fatalf("echo to = %+v, want bot %s with role 2", echo.To, mid)
				}
			}

			got := targetSet(t, events)
			for _, id := range []string{ownerBotID, ctrlBotID, operatorID} {
				if !got[uuid.MustParse(id)] {
					t.Fatalf("targets = %v, missing %s", got, id)
				}
			}
		})
	}
}
