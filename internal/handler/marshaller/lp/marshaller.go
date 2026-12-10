package lpmarshaller

import (
	"encoding/json"

	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/model"
	"github.com/webitel/im-delivery-service/internal/handler/marshaller"
)

// [INTERFACE_GUARD]
var _ marshaller.BatchMarshaller = (*Marshaller)(nil)

type LPEvent struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Payload any    `json:"payload"`
}

type Response struct {
	Events []LPEvent `json:"events"`
}

type Marshaller struct{}

func New() *Marshaller { return &Marshaller{} }

// Marshal returns a single LPEvent rendered for viewer.
// Note: We return the structure itself here to make MarshalBatch more efficient.
func (m *Marshaller) Marshal(ev event.Eventer, viewer model.Viewer) (any, error) {
	// A reaction carries a per-viewer reacted_by_me flag, so its payload differs
	// between recipients — build it fresh per viewer and never share the cache.
	if r, ok := ev.GetPayload().(*model.MessageReaction); ok {
		return LPEvent{
			ID:      ev.GetID(),
			Type:    "message_reaction",
			Payload: mapReaction(r, viewer.ContactID),
		}, nil
	}

	// [PERFORMANCE] Check for cached LPEvent structure of this reader class
	variant := event.CacheVariantFor(viewer.Iss)
	if cached := ev.GetCached(variant); cached != nil {
		if lp, ok := cached.(LPEvent); ok {
			return lp, nil
		}
	}

	lp := LPEvent{
		ID:      ev.GetID(),
		Payload: viewPayload(ev.GetPayload(), viewer.Iss),
	}

	// [STRATEGY] Map domain types to LP type strings
	switch ev.GetPayload().(type) {
	case *model.Message:
		lp.Type = "message_created"
	case *model.MessageEdited:
		lp.Type = "message_edited"
	case *model.MessageDeleted:
		lp.Type = "message_deleted"
	case *model.MessageReaction:
		lp.Type = "message_reaction"
	case *model.ConnectedPayload:
		lp.Type = "system_connected"
	case *model.DisconnectedPayload:
		lp.Type = "system_disconnected"
	case *model.ResyncPayload:
		lp.Type = "system_resync"
	case *model.Typing:
		lp.Type = "typing_event"
	case *model.IdentityLinked:
		lp.Type = "identity_linked"
	case *model.ThreadMerged:
		lp.Type = "thread_merged"
	default:
		lp.Type = ev.GetKind().String()
	}

	// [CACHE] Store the structure for reuse in batches
	ev.SetCached(variant, lp)

	return lp, nil
}

// MarshalBatch handles the collection of events and returns final JSON bytes.
func (m *Marshaller) MarshalBatch(events []event.Eventer, viewer model.Viewer) (any, error) {
	res := Response{
		Events: make([]LPEvent, 0, len(events)),
	}

	for _, ev := range events {
		val, err := m.Marshal(ev, viewer)
		if err != nil {
			continue
		}

		// [TYPE_ASSERTION] Ensure we got the structure
		if lp, ok := val.(LPEvent); ok {
			res.Events = append(res.Events, lp)
		}
	}

	// [SERIALIZATION] Final batch conversion to JSON
	return json.Marshal(res)
}

// viewPayload returns a per-reader copy of payloads that carry peers, with every
// peer named as reader viewerIss must see it and chat_name stripped. The original
// payload is shared by every connection and must never be mutated.
func viewPayload(payload any, viewerIss string) any {
	switch p := payload.(type) {
	case *model.Message:
		cp := *p
		cp.From = p.From.ViewFor(viewerIss)
		cp.To = viewPeers(p.To, viewerIss)

		if p.ReplyTo != nil && p.ReplyTo.Sender != nil {
			reply := *p.ReplyTo
			reply.Sender = viewPeerPtr(p.ReplyTo.Sender, viewerIss)
			cp.ReplyTo = &reply
		}

		return &cp
	case *model.MessageEdited:
		cp := *p
		cp.EditedBy = p.EditedBy.ViewFor(viewerIss)
		cp.To = viewPeers(p.To, viewerIss)

		return &cp
	case *model.MessageDeleted:
		cp := *p
		cp.DeletedBy = p.DeletedBy.ViewFor(viewerIss)

		return &cp
	case *model.MessageStatusUpdate:
		cp := *p
		cp.Member = viewPeerPtr(p.Member, viewerIss)

		return &cp
	case *model.Typing:
		cp := *p
		cp.From = p.From.ViewFor(viewerIss)

		return &cp
	case *model.InteractiveCallback:
		cp := *p
		cp.ReactedBy = p.ReactedBy.ViewFor(viewerIss)
		cp.Receiver = p.Receiver.ViewFor(viewerIss)

		return &cp
	case *model.Thread:
		cp := *p
		cp.Members = viewPeers(p.Members, viewerIss)

		return &cp
	default:
		return payload
	}
}

func viewPeers(peers []model.Peer, viewerIss string) []model.Peer {
	if peers == nil {
		return nil
	}

	res := make([]model.Peer, len(peers))
	for i := range peers {
		res[i] = peers[i].ViewFor(viewerIss)
	}

	return res
}

func viewPeerPtr(p *model.Peer, viewerIss string) *model.Peer {
	if p == nil {
		return nil
	}

	v := p.ViewFor(viewerIss)

	return &v
}
