package marshaller

import "github.com/webitel/im-delivery-service/internal/domain/event"

// EventMarshaller is a generic contract for all transport protocols.
type EventMarshaller interface {
	// Marshal renders a single event (for WS, gRPC) for one reader;
	// viewerIss is the reader's issuer (AuthContact.Iss).
	Marshal(ev event.Eventer, viewerIss string) (any, error)
}

// BatchMarshaller is for protocols that support multiple events at once (like LP).
type BatchMarshaller interface {
	EventMarshaller
	MarshalBatch(events []event.Eventer, viewerIss string) (any, error)
}
