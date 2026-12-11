package amqp

import (
	"context"
	"log/slog"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/model"
	"github.com/webitel/im-delivery-service/internal/domain/util"
	"github.com/webitel/im-delivery-service/internal/handler/amqp/payload"
)

// [ON_CONTACT_LINKED_V1] Handles a guest (source) contact linked to an authenticated
// (target) contact. The guest session is already revoked, so every local connection of
// the source gets a final identity_linked frame and is closed (WS close code 4001).
//
// Every node consumes this event through its own queue and closes only its own
// connections, so no events are returned: nothing is replicated or pushed.
func (h *MessageHandler) OnContactLinkedV1(ctx context.Context, raw *payload.ContactLinkedUpdate) ([]event.Eventer, error) {
	if raw.Source == nil || raw.Source.Contact == nil {
		h.logger.Debug("CONTACT_LINKED_IGNORED_EMPTY_SOURCE")

		return nil, nil
	}

	source, err := uuid.Parse(raw.Source.Contact.ID)
	if err != nil {
		h.logger.Error("CONTACT_LINKED_INVALID_SOURCE", "err", err, "source", raw.Source.Contact.ID)

		return nil, nil
	}

	var target uuid.UUID
	if raw.Target != nil {
		target = util.SafeParseUUID(raw.Target.ID)
	}

	final := event.NewIdentityLinkedEvent(&model.IdentityLinked{TargetContactID: target}, source)
	closed := h.hub.CloseUser(source, final)

	h.logger.Info("CONTACT_LINKED_CONNECTIONS_CLOSED",
		slog.String("source", source.String()),
		slog.String("target", target.String()),
		slog.Int("closed", closed),
	)

	// [PUSH] The guest session is gone: refresh the source's push devices.
	return nil, h.syncUserDevices(ctx, &payload.DeviceConfigurationUpdate{Authorization: raw.Source}, "CONTACT_LINKED")
}
