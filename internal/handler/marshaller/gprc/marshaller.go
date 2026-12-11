package grpcmarshaller

import (
	impb "github.com/webitel/im-delivery-service/gen/go/delivery/v1"
	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/model"
	"github.com/webitel/im-delivery-service/internal/handler/marshaller"
)

// INTERFACE GUARD
var _ marshaller.EventMarshaller = (*Marshaller)(nil)

type Marshaller struct{}

func New() *Marshaller { return &Marshaller{} }

// Marshal renders ev for viewer. Only the viewer's issuer matters here (which
// name of an operator it may see): the delivery proto's MessageReactionEvent
// carries no per-emoji aggregate, so there is no per-viewer field to resolve.
func (m *Marshaller) Marshal(ev event.Eventer, viewer model.Viewer) (any, error) {
	iss := viewer.Iss

	// [CACHE] Retrieve if already marshaled for this event and reader class
	variant := event.CacheVariantFor(iss)
	if cached := ev.GetCached(variant); cached != nil {
		if pb, ok := cached.(*impb.ServerEvent); ok {
			return pb, nil
		}
	}

	res := &impb.ServerEvent{
		Id: ev.GetID(), CreatedAt: ev.GetOccurredAt(),
		Priority: mapPriority(ev.GetPriority()),
	}

	switch p := ev.GetPayload().(type) {
	case *model.Message:
		res.Payload = marshalMessagePayload(p, iss)
	case *model.MessageEdited:
		res.Payload = marshalMessageEditedPayload(p, iss)
	case *model.MessageDeleted:
		res.Payload = marshalMessageDeletedPayload(p, iss)
	case *model.MessageReaction:
		res.Payload = marshalMessageReactionPayload(p, iss)
	case *model.MessageStatusUpdate:
		res.Payload = marshalMessageStatusPayload(p, iss)
	case *model.MemberEvent:
		res.Payload = marshalMemberChangedPayload(p)
	case *model.ThreadTagsChanged:
		res.Payload = &impb.ServerEvent_ThreadTagsChangedEvent{ThreadTagsChangedEvent: &impb.ThreadTagsChangedEvent{
			ThreadId:      p.ThreadID.String(),
			Tags:          p.Tags,
			UpdatesCursor: p.UpdatesCursor,
		}}
	case *model.ConnectedPayload:
		res.Payload = &impb.ServerEvent_ConnectedEvent{ConnectedEvent: &impb.ConnectedEvent{
			Ok:            p.Ok,
			ConnectionId:  p.ConnectionID,
			ServerVersion: model.ServerVersion,
			UpdatesCursor: p.UpdatesCursor,
		}}
	case *model.DisconnectedPayload:
		res.Payload = &impb.ServerEvent_DisconnectedEvent{DisconnectedEvent: &impb.DisconnectedEvent{Reason: p.Reason}}
	case *model.ResyncPayload:
		res.Payload = &impb.ServerEvent_ResyncEvent{ResyncEvent: &impb.ResyncEvent{Cursor: p.Cursor}}
	case *model.Typing:
		// member is the enriched typing participant, marshalled with the SAME
		// helper as a message sender (marshalPeer) — identical shape to a
		// NewMessageEvent's `from`.
		te := &impb.TypingEvent{
			ThreadId:  p.ThreadID,
			TimeoutMs: p.TimeoutMs,
			Member:    marshalPeer(&p.From, iss),
		}

		// preview_text is optional; attach only when this session is authorized.
		if p.PreviewText != "" {
			preview := p.PreviewText
			te.PreviewText = &preview
		}

		res.Payload = &impb.ServerEvent_TypingEvent{TypingEvent: te}
	}

	ev.SetCached(variant, res)

	return res, nil
}
