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

// Marshal returns a single LPEvent rendered for a reader with issuer viewerIss.
// Note: We return the structure itself here to make MarshalBatch more efficient.
func (m *Marshaller) Marshal(ev event.Eventer, viewerIss string) (any, error) {
	// [PERFORMANCE] Check for cached LPEvent structure of this reader class
	variant := event.CacheVariantFor(viewerIss)
	if cached := ev.GetCached(variant); cached != nil {
		if lp, ok := cached.(LPEvent); ok {
			return lp, nil
		}
	}

	lp := LPEvent{
		ID:      ev.GetID(),
		Payload: viewPayload(ev.GetPayload(), viewerIss),
	}

	// [STRATEGY] Map domain types to LP type strings
	switch ev.GetPayload().(type) {
	case *model.Message:
		lp.Type = "message_created"
	case *model.ConnectedPayload:
		lp.Type = "system_connected"
	case *model.DisconnectedPayload:
		lp.Type = "system_disconnected"
	default:
		lp.Type = ev.GetKind().String()
	}

	// [CACHE] Store the structure for reuse in batches
	ev.SetCached(variant, lp)

	return lp, nil
}

// MarshalBatch handles the collection of events and returns final JSON bytes.
func (m *Marshaller) MarshalBatch(events []event.Eventer, viewerIss string) (any, error) {
	res := Response{
		Events: make([]LPEvent, 0, len(events)),
	}

	for _, ev := range events {
		val, err := m.Marshal(ev, viewerIss)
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

// viewPayload returns a per-reader copy of payloads that carry peer names.
// The original payload is shared by every connection and must never be mutated.
func viewPayload(payload any, viewerIss string) any {
	switch p := payload.(type) {
	case *model.Message:
		cp := *p
		cp.From = viewPeer(p.From, viewerIss)
		cp.To = viewPeers(p.To, viewerIss)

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
		res[i] = viewPeer(peers[i], viewerIss)
	}

	return res
}

// viewPeer returns p as reader viewerIss must see it; chat_name never leaves the service raw.
func viewPeer(p model.Peer, viewerIss string) model.Peer {
	p.Name = p.DisplayNameFor(viewerIss)
	p.ChatName = ""

	return p
}
