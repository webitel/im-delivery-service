package store

import (
	"context"
	"time"
)

// VoipMarkState : the two-phase [op] mark state ; see VoipCallTracker.Begin.
type VoipMarkState int

const (
	// VoipMarkStarted : marked (in progress) now: ours to do.
	VoipMarkStarted VoipMarkState = iota
	// VoipMarkPending : in progress on another node -or- the node died (expires: the pending TTL) ;
	// retry later: NOT a duplicate yet.
	VoipMarkPending
	// VoipMarkDone : done already: the duplicate.
	VoipMarkDone
)

// VoipCallTracker makes the VoIP PUSH idempotent across the nodes and the event redeliveries.
// [key] : the call leg: call_id + the callee (see service voipCallKey).
type VoipCallTracker interface {
	// Begin marks the [op] (originate, cancel) of the call in progress for the [pending] TTL
	// (the node dies: the mark expires, the redelivered event is done by another node) ;
	// the existing mark state otherwise.
	Begin(ctx context.Context, key, op string, pending time.Duration) (VoipMarkState, error)
	// Done marks the [op] done for the [ttl]: the same call leg + op within [ttl] - duplicate.
	Done(ctx context.Context, key, op string, ttl time.Duration) error
	// Once reports whether the [op] of the call is the first one ; marks it (done) for the [ttl].
	Once(ctx context.Context, key, op string, ttl time.Duration) (bool, error)
	// Forget drops the [op] mark: NOTHING sent, so the retry is NOT a duplicate.
	Forget(ctx context.Context, key, op string) error
	// Seen reports whether the [op] of the call is marked ; NOT marks it.
	Seen(ctx context.Context, key, op string) (bool, error)
}
