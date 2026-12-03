package event

import (
	"sync/atomic"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/model"
)

// CacheVariant selects which per-reader rendering of an event is cached.
type CacheVariant uint8

const (
	CacheInternal CacheVariant = iota // reader inside Webitel (iss == webitel)
	CacheExternal                     // any other reader
	cacheVariants
)

// CacheVariantFor maps a reader's issuer to its cache variant.
func CacheVariantFor(viewerIss string) CacheVariant {
	if model.IsExternalViewer(viewerIss) {
		return CacheExternal
	}

	return CacheInternal
}

// cacheSlot gives atomic.Value one fixed concrete type: different transports
// cache different types ([]byte, *impb.ServerEvent, LPEvent) on the same event.
type cacheSlot struct{ val any }

// [ENVELOPE] Generic event container. Exported for JSON persistence.
type Envelope[T any] struct {
	ID         uuid.UUID         `json:"id"`
	Payload    T                 `json:"payload"`
	UserID     uuid.UUID         `json:"user_id"`
	DomainID   int64             `json:"domain_id"`
	Kind       EventKind         `json:"kind"`
	Priority   EventPriority     `json:"-"`
	Metadata   map[string]string `json:"metadata,omitempty"`
	CanPush    bool              `json:"can_push"`
	Echo       bool              `json:"-"`
	OccurredAt int64             `json:"occurred_at"`
	TraceID    string            `json:"-"`

	// [INTERNAL_CACHE] Transport-level renderings, one per reader class (internal / external).
	cached [cacheVariants]atomic.Value `json:"-"`
}

func (e *Envelope[T]) GetID() string                  { return e.ID.String() }
func (e *Envelope[T]) GetKind() EventKind             { return e.Kind }
func (e *Envelope[T]) GetKindName() string            { return e.Kind.String() }
func (e *Envelope[T]) GetUserID() uuid.UUID           { return e.UserID }
func (e *Envelope[T]) GetPriority() EventPriority     { return e.Priority }
func (e *Envelope[T]) GetPayload() any                { return e.Payload }
func (e *Envelope[T]) GetMetadata() map[string]string { return e.Metadata }
func (e *Envelope[T]) IsEcho() bool                   { return e.Echo }
func (e *Envelope[T]) GetOccurredAt() int64           { return e.OccurredAt }
func (e *Envelope[T]) IsPushable() bool               { return e.CanPush }

// GetCached returns the rendering cached for reader class v, or nil.
func (e *Envelope[T]) GetCached(v CacheVariant) any {
	if v >= cacheVariants {
		return nil
	}

	s, ok := e.cached[v].Load().(cacheSlot)
	if !ok {
		return nil
	}

	return s.val
}

// SetCached stores the rendering for reader class v.
func (e *Envelope[T]) SetCached(v CacheVariant, val any) {
	if v >= cacheVariants {
		return
	}

	e.cached[v].Store(cacheSlot{val: val})
}
