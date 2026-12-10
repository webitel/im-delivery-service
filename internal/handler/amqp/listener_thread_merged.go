package amqp

import (
	"context"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/util"
	"github.com/webitel/im-delivery-service/internal/handler/amqp/payload"
)

// [ON_THREAD_MERGED_V1] Tells the target contact and every participant of the absorbed
// thread that it was merged into the survivor, so the UI can switch to the survivor.
func (h *MessageHandler) OnThreadMergedV1(_ context.Context, raw *payload.ThreadMergedV1) ([]event.Eventer, error) {
	merged := raw.ToDomain()
	contact := util.SafeParseUUID(raw.ContactID)

	if merged.SurvivorThreadID == uuid.Nil || merged.AbsorbedThreadID == uuid.Nil {
		return nil, nil
	}

	recipients := memberEventRecipients(contact, raw.Participants)
	if contact == uuid.Nil {
		// No subject: fan out to the participants only.
		recipients = recipients[1:]
	}

	targets := h.computeLocalTargets(contact, recipients)
	if len(targets) == 0 {
		return nil, nil
	}

	events := make([]event.Eventer, 0, len(targets))
	for _, target := range targets {
		copied := *merged
		events = append(events, event.NewThreadMergedEvent(&copied, target, raw.DomainID, int64(raw.OccurredAt)))
	}

	return events, nil
}
