package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/sony/gobreaker"

	"github.com/webitel/im-delivery-service/config"
	"github.com/webitel/im-delivery-service/internal/domain/model"
	"github.com/webitel/im-delivery-service/internal/store"
)

// VoipSender is the PUSH driver (APNs, FCM) contract for the VoIP PUSH ; a single device.
// Returns the provider message ID, if any (see model.VoipPushResult.MessageID).
type VoipSender interface {
	SendVoipCall(ctx context.Context, dev model.VoipDevice, call *model.VoipCall) (string, error)
	SendVoipCancel(ctx context.Context, dev model.VoipDevice, cancel *model.VoipCancel) (string, error)
}

// VoipPusher wakes up the IM end-User device(s) on the incoming call ; voip.v1.Location.
type VoipPusher interface {
	// PushOriginate sends the VoIP PUSH (call) to the callee device(s) ; once per call_id.
	PushOriginate(ctx context.Context, call *model.VoipCall) (*VoipPushReport, error)
	// PushCancel sends the PUSH (cancel) to the callee device(s), except the one answered / declined.
	PushCancel(ctx context.Context, cancel *model.VoipCancel) (*VoipPushReport, error)
}

// VoipPushReport : the per device results ; [Duplicate] - skipped: already done for the call_id.
type VoipPushReport struct {
	Duplicate bool
	Results   []model.VoipPushResult
}

// Success : the devices the PUSH was accepted for by the provider.
func (r *VoipPushReport) Success() int {
	n := 0

	for _, res := range r.Results {
		if res.Err == nil {
			n++
		}
	}

	return n
}

var (
	// ErrVoipInvalid : the request is invalid ; NOT retried.
	ErrVoipInvalid = errors.New("voip: invalid request")
	// ErrVoipNoSender : no PUSH driver for the device token type.
	ErrVoipNoSender = errors.New("voip: no PUSH driver")
)

const (
	voipOpOriginate = "originate"
	voipOpCancel    = "cancel"
	// voipOpCancelled : the call is over (the cancel event seen) ; NOT forgotten on failure:
	// the originate handled later (redelivered, another node) MUST NOT ring.
	voipOpCancelled = "cancelled"
	// voipCancelledTTL : over any ring timeout (the originate is stale by then).
	voipCancelledTTL = model.VoipMaxTimeout + time.Minute
)

// ErrVoipInProgress : the same call leg + op is in progress on another node (-or- it died:
// the pending mark expires) ; transient: retried, NOT a duplicate yet.
var ErrVoipInProgress = errors.New("voip: in progress on another node")

// voipPendingMargin : the pending mark TTL over the device timeout (the fanout bound).
const voipPendingMargin = 5 * time.Second

// ErrVoipNotSent : NO device got the PUSH, for a transient reason (provider, breaker open,
// timeout) ; the mark dropped: the retry (event redelivery) is NOT a duplicate.
var ErrVoipNotSent = errors.New("voip: PUSH NOT sent")

// VoipPushService implements VoipPusher.
//
// The server does NOT remember the devices woken up: the cancel resolves the
// devices again, and the device that does not know the call_id ignores it.
type VoipPushService struct {
	devices VoipDeviceProvider
	senders map[string]VoipSender // by model.VoipDevice.PushType
	calls   store.VoipCallTracker
	// [CB] per App + provider: one App's broken PUSH config (credentials) or one provider
	// outage MUST NOT block the calls of the others ; see breaker.
	cbMu sync.Mutex
	cbs  map[string]*gobreaker.CircuitBreaker
	cfg  config.VoipConfig
	log  *slog.Logger
}

var _ VoipPusher = (*VoipPushService)(nil)

func NewVoipPushService(
	devices VoipDeviceProvider,
	senders map[string]VoipSender,
	calls store.VoipCallTracker,
	cfg *config.Config,
	log *slog.Logger,
) *VoipPushService {
	return &VoipPushService{
		devices: devices,
		senders: senders,
		calls:   calls,
		cbs:     make(map[string]*gobreaker.CircuitBreaker),
		cfg:     cfg.Voip,
		log:     log.With("component", "voip_push"),
	}
}

// PushOriginate implements VoipPusher.
func (s *VoipPushService) PushOriginate(ctx context.Context, call *model.VoipCall) (*VoipPushReport, error) {
	if err := call.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrVoipInvalid, err)
	}

	if call.ExpiresAt.IsZero() {
		call.ExpiresAt = time.Now().Add(call.Timeout)
	}

	if err := s.checkVarSize(call.Var); err != nil {
		return nil, err
	}

	call.From.Clamp() // the PUSH payload size: NOT rejected (APNs 413) for the long name

	log := s.log.With(slog.String("call_id", call.CallId), slog.String("to", call.To.String()))
	key := voipCallKey(call.CallId, call.To)

	if time.Until(call.ExpiresAt) <= 0 {
		log.Warn("VOIP_ORIGINATE_EXPIRED", slog.Time("expires_at", call.ExpiresAt))

		return &VoipPushReport{}, nil
	}

	// [CANCELLED] the cancel handled first (this originate redelivered, or slower on another node)
	if cancelled, err := s.cancelled(ctx, key, log); err != nil || cancelled {
		return &VoipPushReport{}, err
	}

	// the devices BEFORE the mark (Once): the lookup failure leaves NO mark to forget
	devices, err := s.devices.VoipDevices(ctx, call.Dc, call.To)
	if err != nil {
		return nil, err
	}

	// [CANCELLED] again: the cancel may be handled while the devices looked up
	if cancelled, err := s.cancelled(ctx, key, log); err != nil || cancelled {
		return &VoipPushReport{}, err
	}

	if ours, report, err := s.begin(ctx, key, voipOpOriginate, log); !ours {
		return report, err
	}

	report := &VoipPushReport{Results: s.fanout(ctx, log.With(slog.String("op", voipOpOriginate)), devices, func(ctx context.Context, sender VoipSender, dev model.VoipDevice) (string, error) {
		return sender.SendVoipCall(ctx, dev, call)
	})}

	log.Info("VOIP_ORIGINATE",
		slog.Int("devices", len(devices)),
		slog.Int("success", report.Success()),
		slog.Bool("video", call.Video))

	if err := s.notSent(ctx, report, key, voipOpOriginate); err != nil {
		return report, err
	}

	s.done(ctx, key, voipOpOriginate, call.Timeout+s.cfg.IdempotencyTTL, log)

	return report, nil
}

// PushCancel implements VoipPusher.
func (s *VoipPushService) PushCancel(ctx context.Context, cancel *model.VoipCancel) (*VoipPushReport, error) {
	if err := cancel.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrVoipInvalid, err)
	}

	log := s.log.With(slog.String("call_id", cancel.CallId), slog.String("to", cancel.To.String()))
	key := voipCallKey(cancel.CallId, cancel.To)

	// [CANCELLED] before anything else: the originate NOT handled yet MUST NOT ring
	if _, err := s.calls.Once(ctx, key, voipOpCancelled, voipCancelledTTL); err != nil {
		return nil, err
	}

	// the devices BEFORE the mark (Once): the lookup failure leaves NO mark to forget
	devices, err := s.devices.VoipDevices(ctx, cancel.Dc, cancel.To)
	if err != nil {
		return nil, err
	}

	if ours, report, err := s.begin(ctx, key, voipOpCancel, log); !ours {
		return report, err
	}

	// [EXCEPT] the device answered / declined
	// NOT in place: the provider's slice is NOT ours
	if cancel.ExceptSessionID != "" {
		targets := make([]model.VoipDevice, 0, len(devices))

		for _, dev := range devices {
			if dev.SessionID != cancel.ExceptSessionID {
				targets = append(targets, dev)
			}
		}

		devices = targets
	}

	report := &VoipPushReport{Results: s.fanout(ctx, log.With(slog.String("op", voipOpCancel)), devices, func(ctx context.Context, sender VoipSender, dev model.VoipDevice) (string, error) {
		return sender.SendVoipCancel(ctx, dev, cancel)
	})}

	log.Info("VOIP_CANCEL",
		slog.String("reason", string(cancel.Reason)),
		slog.String("except_session_id", cancel.ExceptSessionID),
		slog.Int("devices", len(devices)),
		slog.Int("success", report.Success()))

	if err := s.notSent(ctx, report, key, voipOpCancel); err != nil {
		return report, err
	}

	s.done(ctx, key, voipOpCancel, s.cfg.IdempotencyTTL+time.Minute, log)

	return report, nil
}

// begin the [op] of the call leg: the two-phase mark (pending -> done ; see done).
// Returns: ours - go on ; otherwise the duplicate report -or- the error (ErrVoipInProgress - retry).
//
// NOT the done mark at once: the node killed (OOM, SIGKILL) before the PUSH sent would
// leave the redelivered event a duplicate (the call lost) ; the pending mark expires.
func (s *VoipPushService) begin(ctx context.Context, key, op string, log *slog.Logger) (bool, *VoipPushReport, error) {
	state, err := s.calls.Begin(ctx, key, op, s.cfg.DeviceTimeout+voipPendingMargin)
	if err != nil {
		return false, nil, err
	}

	switch state {
	case store.VoipMarkPending:
		log.Info("VOIP_IN_PROGRESS", slog.String("op", op))

		return false, nil, ErrVoipInProgress
	case store.VoipMarkDone:
		log.Info("VOIP_DUPLICATE", slog.String("op", op))

		return false, &VoipPushReport{Duplicate: true}, nil
	case store.VoipMarkStarted:
	}

	return true, nil, nil
}

// done marks the [op] done (sent) ; the failure: the pending mark expires, the redelivery
// (if any) may PUSH again (the device dedups by call_id).
func (s *VoipPushService) done(ctx context.Context, key, op string, ttl time.Duration, log *slog.Logger) {
	if err := s.calls.Done(context.WithoutCancel(ctx), key, op, ttl); err != nil {
		log.Warn("VOIP_MARK_DONE_FAILED", slog.String("op", op), slog.Any("err", err))
	}
}

// voipCallKey : the call leg (marks) key: call_id + the callee (session -or- Contact ; NOT the
// App: the cancel MUST match the originate) ; the same call_id to another callee is NOT a duplicate.
func voipCallKey(callID string, to model.VoipPeer) string {
	if to.SessionID != "" {
		return callID + ":" + to.SessionID
	}

	return callID + ":" + to.ContactID.String()
}

// cancelled : the cancel of the call leg [key] handled (seen) ; the originate MUST NOT ring.
func (s *VoipPushService) cancelled(ctx context.Context, key string, log *slog.Logger) (bool, error) {
	seen, err := s.calls.Seen(ctx, key, voipOpCancelled)
	if err != nil {
		return false, err
	}

	if seen {
		log.Info("VOIP_ORIGINATE_CANCELLED")
	}

	return seen, nil
}

// notSent : NO device got the PUSH and some failed for a transient reason: the [op] mark
// dropped, ErrVoipNotSent (retry). NOT the device rejected (token) / NO driver: NOT retried.
func (s *VoipPushService) notSent(ctx context.Context, report *VoipPushReport, key, op string) error {
	if report.Success() > 0 {
		return nil
	}

	for _, res := range report.Results {
		if res.Err != nil && !model.VoipPermanent(res.Err) && !errors.Is(res.Err, ErrVoipNoSender) {
			s.forget(ctx, key, op)

			return fmt.Errorf("%w: %w", ErrVoipNotSent, res.Err)
		}
	}

	return nil
}

// breaker of the App + provider (PUSH type) ; separate from the regular PUSH one:
// its failures must NOT block the calls.
func (s *VoipPushService) breaker(dev model.VoipDevice) *gobreaker.CircuitBreaker {
	key := dev.AppID + "/" + dev.PushType

	s.cbMu.Lock()
	defer s.cbMu.Unlock()

	cb, ok := s.cbs[key]
	if !ok {
		cb = gobreaker.NewCircuitBreaker(gobreaker.Settings{
			Name:        "voip-push:" + key,
			MaxRequests: 5,
			// the counts cleared each [Interval] (closed): the recent failure ratio,
			// NOT the process lifetime one
			Interval: time.Minute,
			Timeout:  10 * time.Second,
			ReadyToTrip: func(counts gobreaker.Counts) bool {
				return counts.Requests >= 10 && float64(counts.TotalFailures)/float64(counts.Requests) >= 0.5
			},
			// the permanent failure (token, request, App config) is NOT the provider one:
			// NOT retried anyway (one try per call) ; the open breaker is transient (retried),
			// so it MUST trip on the provider failures (429, 5xx, timeout) ONLY
			IsSuccessful: func(err error) bool {
				return err == nil || model.VoipPermanent(err)
			},
		})
		s.cbs[key] = cb
	}

	return cb
}

// fanout sends to each device in parallel ; bounded by the device timeout ; never fails as a whole.
// Logs each device result with the provider message ID: the AMQP (SIP proxy) path has no response.
func (s *VoipPushService) fanout(
	ctx context.Context,
	log *slog.Logger,
	devices []model.VoipDevice,
	send func(context.Context, VoipSender, model.VoipDevice) (string, error),
) []model.VoipPushResult {
	results := make([]model.VoipPushResult, len(devices))

	var wg sync.WaitGroup

	for i, dev := range devices {
		results[i] = model.VoipPushResult{SessionID: dev.SessionID, SessionName: dev.Name}

		sender, ok := s.senders[dev.PushType]
		if !ok || sender == nil {
			results[i].Err = fmt.Errorf("%w: %q", ErrVoipNoSender, dev.PushType)

			continue
		}

		wg.Add(1)

		go func(res *model.VoipPushResult, dev model.VoipDevice) {
			defer wg.Done()

			dctx, cancel := context.WithTimeout(ctx, s.cfg.DeviceTimeout)
			defer cancel()

			// the message ID: on failure as well (APNs) ; the CB open: none
			sent := false

			_, err := s.breaker(dev).Execute(func() (any, error) {
				sent = true
				res.MessageID, res.Err = send(dctx, sender, dev)

				// ours (shutdown, the event retry window over): NOT the provider failure
				if res.Err != nil && ctx.Err() != nil {
					return nil, nil
				}

				return nil, res.Err
			})
			if !sent {
				res.Err = err // the breaker open (too many requests)
			}

			if res.Err == nil {
				log.Info("VOIP_PUSH_SENT",
					slog.String("session_id", dev.SessionID),
					slog.String("push_type", dev.PushType),
					slog.String("message_id", res.MessageID))
			} else {
				log.Warn("VOIP_PUSH_FAILED",
					slog.String("session_id", dev.SessionID),
					slog.String("push_type", dev.PushType),
					slog.String("message_id", res.MessageID),
					slog.Bool("token_invalid", errors.Is(res.Err, model.ErrVoipTokenInvalid)),
					slog.Any("err", res.Err))
			}
		}(&results[i], dev)
	}

	wg.Wait()

	return results
}

// forget : nothing sent ; the retry (redelivery) is NOT a duplicate.
func (s *VoipPushService) forget(ctx context.Context, callID, op string) {
	if err := s.calls.Forget(context.WithoutCancel(ctx), callID, op); err != nil {
		s.log.Warn("VOIP_FORGET_FAILED", slog.String("call_id", callID), slog.String("op", op), slog.Any("err", err))
	}
}

func (s *VoipPushService) checkVarSize(vars map[string]string) error {
	if s.cfg.MaxVarSize <= 0 {
		return nil
	}

	size := 0
	for k, v := range vars {
		size += len(k) + len(v)
	}

	if size > s.cfg.MaxVarSize {
		return fmt.Errorf("%w: var: %d bytes ; max %d", ErrVoipInvalid, size, s.cfg.MaxVarSize)
	}

	return nil
}
