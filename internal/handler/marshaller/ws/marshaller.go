package wsmarshaller

import (
	"encoding/json"

	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/model"
	"github.com/webitel/im-delivery-service/internal/handler/marshaller"
)

// [INTERFACE_GUARD] Ensure Marshaller implements the global interface.
var _ marshaller.EventMarshaller = (*Marshaller)(nil)

type Marshaller struct{}

func New() *Marshaller { return &Marshaller{} }

// Marshal transforms a domain event into JSON bytes for viewer, utilizing the
// per-reader-class cache (internal / external) if available.
func (m *Marshaller) Marshal(ev event.Eventer, viewer model.Viewer) (any, error) {
	// A reaction carries a per-viewer reacted_by_me flag, so its bytes cannot be
	// shared across recipients — bypass the cross-stream cache for it.
	_, perViewer := ev.GetPayload().(*model.MessageReaction)

	// 1. [PERFORMANCE] Check cache for this reader class (internal / external).
	variant := event.CacheVariantFor(viewer.Iss)
	if !perViewer {
		if cached := ev.GetCached(variant); cached != nil {
			if data, ok := cached.([]byte); ok {
				return data, nil
			}
		}
	}

	// 2. [ENVELOPE] Initialize with prioritized delivery metadata.
	res := &ServerEvent{
		ID:        ev.GetID(),
		CreatedAt: ev.GetOccurredAt(),
		Priority:  PriorityHigh,
		Payload:   make(map[string]any),
	}

	// 3. [STRATEGY] Map domain payload to transport schema.
	switch p := ev.GetPayload().(type) {
	case *model.Message:
		res.Payload[EventMessage.String()] = mapMessage(p, viewer.Iss)

	case *model.MessageEdited:
		res.Payload[EventMessageEdited.String()] = mapMessageEdited(p, viewer.Iss)

	case *model.ConnectedPayload:
		res.Payload[EventConnected.String()] = p

	case *model.DisconnectedPayload:
		res.Payload[EventDisconnected.String()] = p

	case *model.ResyncPayload:
		res.Payload[EventResync.String()] = p

	case *model.Thread:
		res.Payload[EventThreadCreated.String()] = mapThread(p, viewer.Iss)

	case *model.VariablesPayload:
		if ev.GetKind() == event.VariableFlush {
			res.Payload["variable_flush_event"] = mapVariables(p)
		} else {
			res.Payload["variable_set_event"] = mapVariables(p)
		}

	case *model.MemberEvent:
		if ev.GetKind() == event.MemberLeft {
			res.Payload[EventMemberLeft.String()] = p
		} else {
			res.Payload[EventMemberAdded.String()] = p
		}

	case *model.InteractiveCallback:
		res.Payload[EventInteractiveCallback.String()] = mapInteractiveCallback(p, viewer.Iss)

	case *model.MessageStatusUpdate:
		res.Payload[EventMessageStatus.String()] = mapMessageStatus(p, viewer.Iss)

	case *model.MessageDeleted:
		res.Payload[EventMessageDeleted.String()] = mapMessageDeleted(p, viewer.Iss)

	case *model.MessageReaction:
		res.Payload[EventMessageReaction.String()] = mapReaction(p, viewer.ContactID)

	case *model.Typing:
		res.Payload["typing_event"] = mapTyping(p, viewer.Iss)

	case *model.ThreadTagsChanged:
		res.Payload[EventThreadTagsChanged.String()] = p

	case *model.IdentityLinked:
		res.Payload[EventIdentityLinked.String()] = p

	case *model.ThreadMerged:
		res.Payload[EventThreadMerged.String()] = p

	default:
		// [FALLBACK] Use the event kind name for unknown types.
		res.Payload[ev.GetKind().String()] = p
	}

	// 4. [SERIALIZATION]
	data, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}

	// 5. [CACHE] Store for reuse across concurrent WebSocket streams of the same
	// reader class. Skipped for per-viewer payloads, whose bytes differ between recipients.
	if !perViewer {
		ev.SetCached(variant, data)
	}

	return data, nil
}
