package redis

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/webitel/im-delivery-service/internal/store"
)

// [PREFIX] VoIP PUSH idempotency: voip:call:{call_id}:{callee}:{op} = pending | done
const prefixVoipCall = "voip:call:%s:%s"

var _ store.VoipCallTracker = (*RedisVoipCallTracker)(nil)

type RedisVoipCallTracker struct {
	rdb *redis.Client
}

func NewRedisVoipCallTracker(rdb *redis.Client) *RedisVoipCallTracker {
	return &RedisVoipCallTracker{rdb: rdb}
}

const (
	voipMarkPending = "pending"
	voipMarkDone    = "done"
)

// Begin : SET NX "pending" with the [pending] TTL ; otherwise GET the state.
func (t *RedisVoipCallTracker) Begin(ctx context.Context, key, op string, pending time.Duration) (store.VoipMarkState, error) {
	k := fmt.Sprintf(prefixVoipCall, key, op)

	ok, err := t.rdb.SetNX(ctx, k, voipMarkPending, pending).Result()
	if err != nil {
		return 0, fmt.Errorf("voip: call tracker: %w", err)
	}

	if ok {
		return store.VoipMarkStarted, nil
	}

	val, err := t.rdb.Get(ctx, k).Result()

	switch {
	case errors.Is(err, redis.Nil): // expired just now: retry
		return store.VoipMarkPending, nil
	case err != nil:
		return 0, fmt.Errorf("voip: call tracker: %w", err)
	case val == voipMarkPending:
		return store.VoipMarkPending, nil
	}

	return store.VoipMarkDone, nil
}

// Done : SET "done" with the [ttl] ; NOT XX: the pending expired (slow) - done anyway.
func (t *RedisVoipCallTracker) Done(ctx context.Context, key, op string, ttl time.Duration) error {
	if err := t.rdb.Set(ctx, fmt.Sprintf(prefixVoipCall, key, op), voipMarkDone, ttl).Err(); err != nil {
		return fmt.Errorf("voip: call tracker: %w", err)
	}

	return nil
}

// Once : SET NX with TTL ; true - the first one.
func (t *RedisVoipCallTracker) Once(ctx context.Context, callID, op string, ttl time.Duration) (bool, error) {
	ok, err := t.rdb.SetNX(ctx, fmt.Sprintf(prefixVoipCall, callID, op), voipMarkDone, ttl).Result()
	if err != nil {
		return false, fmt.Errorf("voip: call tracker: %w", err)
	}

	return ok, nil
}

// Seen : EXISTS.
func (t *RedisVoipCallTracker) Seen(ctx context.Context, callID, op string) (bool, error) {
	n, err := t.rdb.Exists(ctx, fmt.Sprintf(prefixVoipCall, callID, op)).Result()
	if err != nil {
		return false, fmt.Errorf("voip: call tracker: %w", err)
	}

	return n > 0, nil
}

// Forget : DEL.
func (t *RedisVoipCallTracker) Forget(ctx context.Context, callID, op string) error {
	return t.rdb.Del(ctx, fmt.Sprintf(prefixVoipCall, callID, op)).Err()
}
