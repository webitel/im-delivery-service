package amqp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/ThreeDotsLabs/watermill"
	"github.com/ThreeDotsLabs/watermill/message"

	"github.com/webitel/im-delivery-service/config"
	pubsubadapter "github.com/webitel/im-delivery-service/internal/adapter/pubsub"
	"github.com/webitel/im-delivery-service/internal/domain/model"
	"github.com/webitel/im-delivery-service/internal/service"
)

// OpenSIPS (im.cfg) events ; event_rabbitmq JSON-RPC notification ; ALL params are strings.
const (
	VoipEventOriginate = "E_IM_PUSH_ORIGINATE" // voip.v1.Location/PushOriginate
	VoipEventCancel    = "E_IM_PUSH_CANCEL"    // voip.v1.Location/PushCancel

	// voipCancelStale : the cancel event is useless after the call is over for a while.
	voipCancelStale = 5 * time.Minute

	// the event retry backoff ; the window: voip.retry_window. NOT the tight requeue loop.
	voipRetryMin = 200 * time.Millisecond
	voipRetryMax = 5 * time.Second
	// voipRouterCloseTimeout : the in-flight events drain on stop ; NOT acked - requeued (any node).
	// Short: the subscribe failed, watermill waits for it in full (the handlers NOT started
	// are counted, never done).
	voipRouterCloseTimeout = 5 * time.Second
	// voipResubscribe* : the consumer (re-)start backoff ; e.g. the OpenSIPS exchange NOT yet declared.
	voipResubscribeMin = time.Second
	voipResubscribeMax = 30 * time.Second
)

// VoipEvent is the OpenSIPS event_rabbitmq message.
//
//	{"jsonrpc":"2.0","method":"E_IM_PUSH_ORIGINATE","params":{"ts":"1766059200","dc":"1",...}}
type VoipEvent struct {
	Method string            `json:"method"`
	Params map[string]string `json:"params"`
}

// VoipEventHandler consumes the OpenSIPS E_IM_PUSH_* events: the VoIP PUSH.
// The queue is shared by all the nodes: NOT leader gated.
type VoipEventHandler struct {
	pusher service.VoipPusher
	log    *slog.Logger
	now    func() time.Time
	// retry (backoff) of the single event ; see voipRetry*
	retryWindow, retryMin, retryMax time.Duration
}

func NewVoipEventHandler(pusher service.VoipPusher, cfg *config.Config, log *slog.Logger) *VoipEventHandler {
	return &VoipEventHandler{
		pusher:      pusher,
		log:         log.With("component", "voip_events"),
		now:         time.Now,
		retryWindow: cfg.Voip.RetryWindow,
		retryMin:    voipRetryMin,
		retryMax:    voipRetryMax,
	}
}

// Run consumes the events until the [ctx] is done ; voip.enabled only.
//
// Its own router, NOT the main one: the subscription failure (e.g. the OpenSIPS exchange
// NOT declared yet: passive) stops the router ; it MUST NOT stop the chat events delivery.
// Re-subscribes with the backoff.
func (h *VoipEventHandler) Run(ctx context.Context, subs *pubsubadapter.SubscriberProvider, cfg config.VoipConfig) {
	if !cfg.Enabled {
		h.log.Info("VOIP_DISABLED")

		return
	}

	backoff := voipResubscribeMin

	for {
		start := time.Now()
		err := h.consume(ctx, subs, cfg)

		if ctx.Err() != nil {
			return
		}

		if time.Since(start) > voipResubscribeMax {
			backoff = voipResubscribeMin // was running: NOT the start failure
		}

		h.log.Error("VOIP_CONSUMER_STOPPED", slog.Any("err", err), slog.Duration("retry_in", backoff))

		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}

		backoff = min(backoff*2, voipResubscribeMax)
	}
}

// VoipQueueArgs : the shared queue limits ; the queue bound to the OpenSIPS exchange
// MUST NOT grow without consumers (voip disabled, the queue renamed): RabbitMQ alarm
// blocks the publishers, OpenSIPS included.
//   - x-message-ttl : the event is stale by then (ring timeout max ; cancel 5m) ;
//   - x-expires     : the queue unused (NO consumers) is deleted.
//
// NOT changeable once the queue exists (PRECONDITION_FAILED): change -> a new queue name.
func VoipQueueArgs() map[string]any {
	return map[string]any{
		"x-message-ttl": (model.VoipMaxTimeout + time.Minute).Milliseconds(),
		"x-expires":     voipQueueExpires.Milliseconds(),
	}
}

// voipQueueExpires : the queue with NO consumers for this long is deleted.
const voipQueueExpires = 24 * time.Hour

// consume : the router of the voip.consumers handlers (the shared queue) ; until it stops.
func (h *VoipEventHandler) consume(ctx context.Context, subs *pubsubadapter.SubscriberProvider, cfg config.VoipConfig) error {
	subscriber, err := subs.BuildShared(cfg.Queue, cfg.Exchange, cfg.RoutingKey, VoipQueueArgs())
	if err != nil {
		return fmt.Errorf("voip: subscriber: %w", err)
	}

	router, err := message.NewRouter(message.RouterConfig{CloseTimeout: voipRouterCloseTimeout}, watermill.NewSlogLogger(h.log))
	if err != nil {
		_ = subscriber.Close()

		return fmt.Errorf("voip: router: %w", err)
	}

	// the subscriber FIRST: the handlers subscribed already (the others failed) stop
	// with it ; the router Close waits for them (CloseTimeout) otherwise
	defer func() {
		_ = subscriber.Close()
		_ = router.Close()
	}()

	for i := range cfg.Consumers {
		router.AddConsumerHandler(fmt.Sprintf("ON_VOIP_PUSH_%d", i), cfg.RoutingKey, subscriber, h.Handle)
	}

	stopped := make(chan struct{})
	defer close(stopped)

	go func() {
		select {
		case <-router.Running():
		case <-stopped: // NOT started (subscribe failed): NOT leaked
			return
		}

		h.log.Info("VOIP_CONSUMER_READY",
			slog.String("exchange", cfg.Exchange),
			slog.String("routing_key", cfg.RoutingKey),
			slog.String("queue", cfg.Queue),
			slog.Int("consumers", cfg.Consumers))
	}()

	if err := router.Run(ctx); err != nil {
		return err
	}

	return errors.New("voip: router stopped")
}

// Handle the event message ; nil - ACK (done or dropped), error - NACK (retry).
func (h *VoipEventHandler) Handle(msg *message.Message) error {
	var ev VoipEvent
	if err := json.Unmarshal(msg.Payload, &ev); err != nil {
		// NOT the raw payload: the caller name, the callee id (PII) in the logs
		h.log.Error("VOIP_EVENT_INVALID", slog.Any("err", err), slog.Int("size", len(msg.Payload)))

		return nil // NOT retried
	}

	var err error

	switch ev.Method {
	case VoipEventOriginate:
		err = h.originate(msg.Context(), ev.Params)
	case VoipEventCancel:
		err = h.cancel(msg.Context(), ev.Params)
	default:
		h.log.Warn("VOIP_EVENT_UNKNOWN", slog.String("method", ev.Method))

		return nil
	}

	if errors.Is(err, service.ErrVoipInvalid) {
		// NOT the params: the caller name, the callee id (PII) ; the err names the invalid one
		h.log.Error("VOIP_EVENT_INVALID",
			slog.String("method", ev.Method),
			slog.String("call_id", ev.Params["call_id"]),
			slog.Any("err", err))

		return nil // NOT retried
	}

	return err
}

func (h *VoipEventHandler) originate(ctx context.Context, params map[string]string) error {
	call, err := VoipCallFromEvent(params)
	if err != nil {
		return err
	}

	// [STALE] ts + timeout < now: the call is over ; the PUSH is useless (and harmful: CallKit)
	if !call.ExpiresAt.After(h.now()) {
		h.log.Warn("VOIP_EVENT_STALE",
			slog.String("method", VoipEventOriginate),
			slog.String("call_id", call.CallId),
			slog.Time("expires_at", call.ExpiresAt))

		return nil
	}

	return h.retry(ctx, VoipEventOriginate, call.CallId, call.ExpiresAt, func(ctx context.Context) error {
		_, err := h.pusher.PushOriginate(ctx, call)

		return err
	})
}

func (h *VoipEventHandler) cancel(ctx context.Context, params map[string]string) error {
	cancel, ts, err := VoipCancelFromEvent(params)
	if err != nil {
		return err
	}

	if ts.Add(voipCancelStale).Before(h.now()) {
		h.log.Warn("VOIP_EVENT_STALE",
			slog.String("method", VoipEventCancel),
			slog.String("call_id", cancel.CallId),
			slog.Time("ts", ts))

		return nil
	}

	return h.retry(ctx, VoipEventCancel, cancel.CallId, ts.Add(voipCancelStale), func(ctx context.Context) error {
		_, err := h.pusher.PushCancel(ctx, cancel)

		return err
	})
}

// retry the transient failure (im-account, im-admin, Redis) with the backoff, until the event
// is stale [until] -or- the [retryWindow] is over ; NOT the invalid one.
// Returns: nil - done -or- stale (ACK: dropped) ; error - NACK (requeue ; any node).
func (h *VoipEventHandler) retry(ctx context.Context, method, callID string, until time.Time, do func(context.Context) error) error {
	window := min(until.Sub(h.now()), h.retryWindow)

	ctx, cancel := context.WithTimeout(ctx, window)
	defer cancel()

	delay := h.retryMin

	for attempt := 1; ; attempt++ {
		err := do(ctx)
		if err == nil || errors.Is(err, service.ErrVoipInvalid) {
			return err
		}

		log := h.log.With(
			slog.String("method", method),
			slog.String("call_id", callID),
			slog.Int("attempt", attempt),
			slog.Any("err", err))

		if !until.After(h.now()) {
			log.Error("VOIP_EVENT_DROPPED")

			return nil // stale: ACK
		}

		log.Warn("VOIP_EVENT_RETRY")

		select {
		case <-ctx.Done():
			if !until.After(h.now()) {
				log.Error("VOIP_EVENT_DROPPED")

				return nil // stale: ACK
			}

			return err // NACK: requeue ; any node
		case <-time.After(delay):
		}

		delay = min(delay*2, h.retryMax)
	}
}

// VoipCallFromEvent maps the E_IM_PUSH_ORIGINATE params ; [expires_at] = ts + timeout.
func VoipCallFromEvent(p map[string]string) (*model.VoipCall, error) {
	ts, dc, to, err := voipEventCommon(p)
	if err != nil {
		return nil, err
	}

	timeout, err := strconv.Atoi(p["timeout"])
	if err != nil || timeout <= 0 {
		return nil, fmt.Errorf("%w: timeout: %q", service.ErrVoipInvalid, p["timeout"])
	}

	return &model.VoipCall{
		CallId:    p["call_id"],
		Dc:        dc,
		To:        to,
		From:      model.VoipCallerID{ID: p["from_id"], Name: p["from_name"]},
		Video:     p["video"] == "1",
		Timeout:   time.Duration(timeout) * time.Second,
		ExpiresAt: ts.Add(time.Duration(timeout) * time.Second),
	}, nil
}

// VoipCancelFromEvent maps the E_IM_PUSH_CANCEL params.
func VoipCancelFromEvent(p map[string]string) (*model.VoipCancel, time.Time, error) {
	ts, dc, to, err := voipEventCommon(p)
	if err != nil {
		return nil, ts, err
	}

	return &model.VoipCancel{
		CallId:          p["call_id"],
		Dc:              dc,
		To:              to,
		Reason:          model.VoipCancelReason(p["reason"]),
		ExceptSessionID: p["except_session_id"],
	}, ts, nil
}

// voipEventCommon : ts (unix seconds), dc, to (the AOR user: base64url(contact.id)).
func voipEventCommon(p map[string]string) (time.Time, int64, model.VoipPeer, error) {
	sec, err := strconv.ParseInt(p["ts"], 10, 64)
	if err != nil || sec <= 0 {
		return time.Time{}, 0, model.VoipPeer{}, fmt.Errorf("%w: ts: %q", service.ErrVoipInvalid, p["ts"])
	}

	dc, err := strconv.ParseInt(p["dc"], 10, 64)
	if err != nil || dc <= 0 {
		return time.Time{}, 0, model.VoipPeer{}, fmt.Errorf("%w: dc: %q", service.ErrVoipInvalid, p["dc"])
	}

	contact, ok := model.ParseVoipUserID(p["to"])
	if !ok {
		return time.Time{}, 0, model.VoipPeer{}, fmt.Errorf("%w: to: %q", service.ErrVoipInvalid, p["to"])
	}

	return time.Unix(sec, 0), dc, model.VoipPeer{ContactID: contact}, nil
}
