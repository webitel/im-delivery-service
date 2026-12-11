package amqp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/model"
	"github.com/webitel/im-delivery-service/internal/handler/amqp/payload"
)

func TestOnThreadMerged_FansOutToTargetAndParticipants(t *testing.T) {
	h := newHandler(nil)
	target := uuid.MustParse(customerID)
	bot := uuid.MustParse(ownerBotID)
	survivor := uuid.New()
	absorbed := uuid.New()

	var raw payload.ThreadMergedV1
	if err := json.Unmarshal([]byte(`{
		"survivor_thread_id": "`+survivor.String()+`",
		"absorbed_thread_id": "`+absorbed.String()+`",
		"domain_id": 1,
		"contact_id": "`+target.String()+`",
		"participants": ["`+bot.String()+`", "`+target.String()+`", "not-a-uuid"],
		"occurred_at": "2024-01-01T00:00:00Z"
	}`), &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	events, err := h.OnThreadMergedV1(context.Background(), &raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got := targetSet(t, events)
	if len(events) != 2 || !got[target] || !got[bot] {
		t.Fatalf("targets = %v, want target and bot once each", got)
	}

	for _, e := range events {
		m, ok := e.GetPayload().(*model.ThreadMerged)
		if !ok || m.SurvivorThreadID != survivor || m.AbsorbedThreadID != absorbed {
			t.Fatalf("payload = %+v, want survivor/absorbed ids", e.GetPayload())
		}

		if e.GetKind() != event.ThreadMerged || e.GetOccurredAt() != 1704067200000 {
			t.Fatalf("kind = %v occurred_at = %d", e.GetKind(), e.GetOccurredAt())
		}
	}
}

func TestOnThreadMerged_WithoutContactTargetsParticipants(t *testing.T) {
	h := newHandler(nil)
	bot := uuid.MustParse(ownerBotID)

	events, err := h.OnThreadMergedV1(context.Background(), &payload.ThreadMergedV1{
		SurvivorThreadID: uuid.NewString(),
		AbsorbedThreadID: uuid.NewString(),
		Participants:     []string{bot.String()},
		OccurredAt:       1700000000000,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if got := targetSet(t, events); len(got) != 1 || !got[bot] {
		t.Fatalf("targets = %v, want only the participant", got)
	}
}

func TestOnThreadMerged_IgnoresMissingThreadIDs(t *testing.T) {
	h := newHandler(nil)

	events, err := h.OnThreadMergedV1(context.Background(), &payload.ThreadMergedV1{
		AbsorbedThreadID: uuid.NewString(),
		ContactID:        customerID,
	})
	if err != nil || len(events) != 0 {
		t.Fatalf("events = %d err = %v, want none", len(events), err)
	}
}
