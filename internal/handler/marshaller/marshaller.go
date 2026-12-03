package marshaller

import (
	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

// EventMarshaller is a generic contract for all transport protocols. viewer is
// the recipient this event is being serialized for: its contact id lets
// per-viewer fields (e.g. a reaction's reacted_by_me) be derived at marshal
// time, and its issuer decides which name of an operator it may see (chat name
// for external readers). Pass a zero ContactID when the recipient is irrelevant
// (system events).
type EventMarshaller interface {
	// Marshal single event (for WS, gRPC)
	Marshal(ev event.Eventer, viewer model.Viewer) (any, error)
}

// BatchMarshaller is for protocols that support multiple events at once (like LP).
type BatchMarshaller interface {
	EventMarshaller
	MarshalBatch(events []event.Eventer, viewer model.Viewer) (any, error)
}
