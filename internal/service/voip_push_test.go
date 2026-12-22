package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sony/gobreaker"

	"github.com/webitel/im-delivery-service/config"
	"github.com/webitel/im-delivery-service/internal/domain/model"
	"github.com/webitel/im-delivery-service/internal/store"
)

type fakeVoipDevices struct {
	devices []model.VoipDevice
	err     error
	calls   int
	during  func() // while looked up ; e.g. the cancel handled meanwhile
}

func (f *fakeVoipDevices) VoipDevices(_ context.Context, _ int64, _ model.VoipPeer) ([]model.VoipDevice, error) {
	f.calls++
	if f.during != nil {
		f.during()
	}

	if f.err != nil {
		return nil, f.err
	}

	return f.devices, nil // shared: the service MUST NOT modify it
}

type fakeVoipSender struct {
	mu      sync.Mutex
	calls   []string // session ids
	cancels []string
	fail    map[string]error
	block   bool // until the ctx deadline
}

func (f *fakeVoipSender) SendVoipCall(ctx context.Context, dev model.VoipDevice, _ *model.VoipCall) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, dev.SessionID)
	f.mu.Unlock()

	if f.block {
		<-ctx.Done()

		return "", ctx.Err()
	}

	return "mid-" + dev.SessionID, f.fail[dev.SessionID]
}

func (f *fakeVoipSender) SendVoipCancel(_ context.Context, dev model.VoipDevice, _ *model.VoipCancel) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.cancels = append(f.cancels, dev.SessionID)

	return "mid-" + dev.SessionID, f.fail[dev.SessionID]
}

type fakeVoipCalls struct {
	mu    sync.Mutex
	marks map[string]string // key:op -> pending | done
	ttl   map[string]time.Duration
}

func newFakeVoipCalls() *fakeVoipCalls {
	return &fakeVoipCalls{marks: map[string]string{}, ttl: map[string]time.Duration{}}
}

func (f *fakeVoipCalls) Begin(_ context.Context, key, op string, pending time.Duration) (store.VoipMarkState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	k := key + ":" + op

	switch f.marks[k] {
	case "pending":
		return store.VoipMarkPending, nil
	case "done":
		return store.VoipMarkDone, nil
	}

	f.marks[k], f.ttl[k] = "pending", pending

	return store.VoipMarkStarted, nil
}

func (f *fakeVoipCalls) Done(_ context.Context, key, op string, ttl time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	k := key + ":" + op
	f.marks[k], f.ttl[k] = "done", ttl

	return nil
}

func (f *fakeVoipCalls) Once(_ context.Context, key, op string, ttl time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	k := key + ":" + op
	if f.marks[k] != "" {
		return false, nil
	}

	f.marks[k], f.ttl[k] = "done", ttl

	return true, nil
}

func (f *fakeVoipCalls) Seen(_ context.Context, key, op string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.marks[key+":"+op] != "", nil
}

func (f *fakeVoipCalls) Forget(_ context.Context, key, op string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.marks, key+":"+op)

	return nil
}

// mark : as another node left it (pending: in progress -or- died).
func (f *fakeVoipCalls) mark(key, op, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if state == "" {
		delete(f.marks, key+":"+op)

		return
	}

	f.marks[key+":"+op] = state
}

func newTestVoipPush(devices VoipDeviceProvider, senders map[string]VoipSender, calls *fakeVoipCalls) *VoipPushService {
	cfg := &config.Config{Voip: config.VoipConfig{
		DeviceTimeout:  200 * time.Millisecond,
		IdempotencyTTL: 30 * time.Second,
		MaxVarSize:     64,
	}}

	return NewVoipPushService(devices, senders, calls, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func testVoipCall() *model.VoipCall {
	return &model.VoipCall{Dc: 1, CallId: uuid.NewString(), To: model.VoipPeer{ContactID: uuid.New()}, Timeout: 30 * time.Second}
}

func TestVoipPushOriginate(t *testing.T) {
	devices := &fakeVoipDevices{devices: []model.VoipDevice{
		{SessionID: "ios", PushType: ProviderAPNS},
		{SessionID: "android", PushType: ProviderFCM},
		{SessionID: "android-gone", PushType: ProviderFCM},
		{SessionID: "web", PushType: ProviderWEB}, // NO driver
	}}
	apns := &fakeVoipSender{}
	fcm := &fakeVoipSender{fail: map[string]error{"android-gone": model.ErrVoipTokenInvalid}}
	calls := newFakeVoipCalls()

	svc := newTestVoipPush(devices, map[string]VoipSender{ProviderAPNS: apns, ProviderFCM: fcm}, calls)

	call := testVoipCall()

	report, err := svc.PushOriginate(context.Background(), call)
	if err != nil {
		t.Fatal(err)
	}

	if report.Duplicate || len(report.Results) != 4 || report.Success() != 2 {
		t.Fatalf("report %+v ; want 4 results, 2 success", report)
	}

	for _, res := range report.Results {
		switch res.SessionID {
		case "ios", "android":
			if res.Err != nil {
				t.Errorf("%s: %v", res.SessionID, res.Err)
			}
		case "android-gone":
			if !errors.Is(res.Err, model.ErrVoipTokenInvalid) {
				t.Errorf("%s: %v ; want token invalid", res.SessionID, res.Err)
			}
		case "web":
			if !errors.Is(res.Err, ErrVoipNoSender) {
				t.Errorf("%s: %v ; want no sender", res.SessionID, res.Err)
			}
		}

		// the provider message ID: on failure as well ; NOT sent - none
		want := "mid-" + res.SessionID
		if res.SessionID == "web" {
			want = ""
		}

		if res.MessageID != want {
			t.Errorf("%s: message id %q ; want %q", res.SessionID, res.MessageID, want)
		}
	}

	if call.ExpiresAt.IsZero() || time.Until(call.ExpiresAt) > call.Timeout {
		t.Errorf("expires_at %v ; want now + timeout", call.ExpiresAt)
	}

	if ttl := calls.ttl[voipCallKey(call.CallId, call.To)+":originate"]; ttl != call.Timeout+30*time.Second {
		t.Errorf("idempotency ttl %v ; want timeout + idempotency_ttl", ttl)
	}

	// [IDEMPOTENT] the same call_id again: nothing sent
	report, err = svc.PushOriginate(context.Background(), call)
	if err != nil || !report.Duplicate {
		t.Fatalf("again: %+v, %v ; want duplicate", report, err)
	}

	// the devices looked up BEFORE the mark (no mark to forget on the lookup failure)
	if len(apns.calls) != 1 || devices.calls != 2 {
		t.Errorf("again: sent %v, lookups %d ; want nothing sent", apns.calls, devices.calls)
	}
}

func TestVoipPushOriginateLookupFailedRetry(t *testing.T) {
	devices := &fakeVoipDevices{err: errors.New("im-account: unavailable")}
	apns := &fakeVoipSender{}
	svc := newTestVoipPush(devices, map[string]VoipSender{ProviderAPNS: apns}, newFakeVoipCalls())

	call := testVoipCall()
	if _, err := svc.PushOriginate(context.Background(), call); err == nil {
		t.Fatal("want error")
	}

	// the retry (event redelivery) is NOT a duplicate
	devices.err, devices.devices = nil, []model.VoipDevice{{SessionID: "ios", PushType: ProviderAPNS}}

	report, err := svc.PushOriginate(context.Background(), call)
	if err != nil || report.Duplicate || report.Success() != 1 {
		t.Fatalf("retry: %+v, %v", report, err)
	}
}

func TestVoipPushOriginateInvalid(t *testing.T) {
	svc := newTestVoipPush(&fakeVoipDevices{}, nil, newFakeVoipCalls())

	call := testVoipCall()
	call.CallId = "not-uuid"

	if _, err := svc.PushOriginate(context.Background(), call); !errors.Is(err, ErrVoipInvalid) {
		t.Errorf("%v ; want invalid", err)
	}

	call = testVoipCall()
	call.Var = map[string]string{"big": strings.Repeat("x", 100)}

	if _, err := svc.PushOriginate(context.Background(), call); !errors.Is(err, ErrVoipInvalid) {
		t.Errorf("var size: %v ; want invalid", err)
	}
}

func TestVoipPushOriginateExpired(t *testing.T) {
	devices := &fakeVoipDevices{}
	svc := newTestVoipPush(devices, nil, newFakeVoipCalls())

	call := testVoipCall()
	call.ExpiresAt = time.Now().Add(-time.Second)

	report, err := svc.PushOriginate(context.Background(), call)
	if err != nil || len(report.Results) != 0 || devices.calls != 0 {
		t.Errorf("%+v, %v ; want nothing done", report, err)
	}
}

func TestVoipPushOriginateDeviceTimeout(t *testing.T) {
	devices := &fakeVoipDevices{devices: []model.VoipDevice{{SessionID: "slow", PushType: ProviderFCM}}}
	svc := newTestVoipPush(devices, map[string]VoipSender{ProviderFCM: &fakeVoipSender{block: true}}, newFakeVoipCalls())

	start := time.Now()

	// NO device got it (transient): ErrVoipNotSent, the event retried
	report, err := svc.PushOriginate(context.Background(), testVoipCall())
	if !errors.Is(err, ErrVoipNotSent) {
		t.Fatalf("%v ; want not sent", err)
	}

	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("took %v ; want bounded by device_timeout", elapsed)
	}

	if !errors.Is(report.Results[0].Err, context.DeadlineExceeded) {
		t.Errorf("%v ; want deadline exceeded", report.Results[0].Err)
	}
}

func TestVoipPushCancel(t *testing.T) {
	devices := &fakeVoipDevices{devices: []model.VoipDevice{
		{SessionID: "answered", PushType: ProviderAPNS},
		{SessionID: "other-ios", PushType: ProviderAPNS},
		{SessionID: "other-android", PushType: ProviderFCM},
	}}
	apns, fcm := &fakeVoipSender{}, &fakeVoipSender{}
	svc := newTestVoipPush(devices, map[string]VoipSender{ProviderAPNS: apns, ProviderFCM: fcm}, newFakeVoipCalls())

	cancel := &model.VoipCancel{
		Dc: 1, CallId: uuid.NewString(), To: model.VoipPeer{ContactID: uuid.New()},
		Reason: model.VoipCancelAnsweredElsewhere, ExceptSessionID: "answered",
	}

	report, err := svc.PushCancel(context.Background(), cancel)
	if err != nil {
		t.Fatal(err)
	}

	if report.Success() != 2 || len(apns.cancels) != 1 || apns.cancels[0] != "other-ios" || len(fcm.cancels) != 1 {
		t.Errorf("report %+v ; apns %v fcm %v ; want all but [answered]", report, apns.cancels, fcm.cancels)
	}

	// [IDEMPOTENT]
	if report, _ = svc.PushCancel(context.Background(), cancel); !report.Duplicate {
		t.Error("again: want duplicate")
	}

	// the provider's devices NOT modified (except_session_id filter)
	if got := devices.devices; got[0].SessionID != "answered" || got[1].SessionID != "other-ios" || got[2].SessionID != "other-android" {
		t.Errorf("provider devices modified: %+v", got)
	}
}

// the cancel handled first (the originate redelivered / slower node): the originate MUST NOT ring.
func TestVoipPushOriginateAfterCancel(t *testing.T) {
	apns := &fakeVoipSender{}
	devices := &fakeVoipDevices{devices: []model.VoipDevice{{SessionID: "ios", PushType: ProviderAPNS}}}
	svc := newTestVoipPush(devices, map[string]VoipSender{ProviderAPNS: apns}, newFakeVoipCalls())

	call := testVoipCall()
	if _, err := svc.PushCancel(context.Background(), &model.VoipCancel{
		Dc: call.Dc, CallId: call.CallId, To: call.To, Reason: model.VoipCancelMissed,
	}); err != nil {
		t.Fatal(err)
	}

	report, err := svc.PushOriginate(context.Background(), call)
	if err != nil || len(report.Results) != 0 || len(apns.calls) != 0 {
		t.Errorf("%+v, %v, calls %v ; want NO originate PUSH", report, err, apns.calls)
	}
}

// one App's broken PUSH config trips its own breaker only: the other App's devices still ring.
func TestVoipPushBreakerPerApp(t *testing.T) {
	broken := errors.New("apns: client: missing p8 key")
	apns := &fakeVoipSender{fail: map[string]error{}}
	devices := &fakeVoipDevices{}
	svc := newTestVoipPush(devices, map[string]VoipSender{ProviderAPNS: apns}, newFakeVoipCalls())

	for i := range 12 {
		sid := fmt.Sprintf("x%d", i)
		apns.fail[sid] = broken
		devices.devices = []model.VoipDevice{{SessionID: sid, AppID: "app-x", PushType: ProviderAPNS}}

		if _, err := svc.PushOriginate(context.Background(), testVoipCall()); !errors.Is(err, ErrVoipNotSent) {
			t.Fatalf("%v ; want not sent", err)
		}
	}

	devices.devices = []model.VoipDevice{
		{SessionID: "x-next", AppID: "app-x", PushType: ProviderAPNS},
		{SessionID: "y", AppID: "app-y", PushType: ProviderAPNS},
	}

	report, err := svc.PushOriginate(context.Background(), testVoipCall())
	if err != nil {
		t.Fatal(err)
	}

	for _, res := range report.Results {
		switch res.SessionID {
		case "x-next":
			if !errors.Is(res.Err, gobreaker.ErrOpenState) {
				t.Errorf("app-x: %v ; want the breaker open", res.Err)
			}
		case "y":
			if res.Err != nil {
				t.Errorf("app-y: %v ; want sent", res.Err)
			}
		}
	}
}

// the cancel handled while the originate looks up the devices: NOT rung.
func TestVoipPushOriginateCancelledMeanwhile(t *testing.T) {
	apns := &fakeVoipSender{}
	calls := newFakeVoipCalls()
	call := testVoipCall()
	devices := &fakeVoipDevices{
		devices: []model.VoipDevice{{SessionID: "ios", PushType: ProviderAPNS}},
		during: func() {
			_, _ = calls.Once(context.Background(), voipCallKey(call.CallId, call.To), voipOpCancelled, time.Minute)
		},
	}
	svc := newTestVoipPush(devices, map[string]VoipSender{ProviderAPNS: apns}, calls)

	report, err := svc.PushOriginate(context.Background(), call)
	if err != nil || len(report.Results) != 0 || len(apns.calls) != 0 {
		t.Errorf("%+v, %v, calls %v ; want NO originate PUSH", report, err, apns.calls)
	}
}

// NO device got it (transient): the mark dropped, the retry is NOT a duplicate ;
// the device rejected (token) only: NOT retried.
func TestVoipPushOriginateNotSentRetry(t *testing.T) {
	fcm := &fakeVoipSender{fail: map[string]error{"a": errors.New("fcm: unavailable")}}
	devices := &fakeVoipDevices{devices: []model.VoipDevice{{SessionID: "a", PushType: ProviderFCM}}}
	svc := newTestVoipPush(devices, map[string]VoipSender{ProviderFCM: fcm}, newFakeVoipCalls())

	call := testVoipCall()
	if _, err := svc.PushOriginate(context.Background(), call); !errors.Is(err, ErrVoipNotSent) {
		t.Fatalf("%v ; want not sent", err)
	}

	delete(fcm.fail, "a")

	report, err := svc.PushOriginate(context.Background(), call)
	if err != nil || report.Duplicate || report.Success() != 1 {
		t.Fatalf("retry: %+v, %v ; want sent", report, err)
	}

	// token rejected: NOT the transient failure
	fcm.fail["a"] = model.ErrVoipTokenInvalid
	if _, err := svc.PushOriginate(context.Background(), testVoipCall()); err != nil {
		t.Errorf("token invalid: %v ; want NOT retried", err)
	}
}

// our context (shutdown, the retry window over) NOT counted against the provider breaker.
func TestVoipPushBreakerOwnContext(t *testing.T) {
	fcm := &fakeVoipSender{block: true}
	devices := &fakeVoipDevices{devices: []model.VoipDevice{{SessionID: "a", AppID: "app", PushType: ProviderFCM}}}
	svc := newTestVoipPush(devices, map[string]VoipSender{ProviderFCM: fcm}, newFakeVoipCalls())

	for range 12 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
		_, _ = svc.PushOriginate(ctx, testVoipCall())

		cancel()
	}

	if st := svc.breaker(devices.devices[0]).State(); st != gobreaker.StateClosed {
		t.Errorf("breaker %s ; want closed", st)
	}
}

// the same call_id to another callee (Contact): NOT a duplicate ; the cancel of one leg
// does NOT suppress the other.
func TestVoipPushCallKeyPerCallee(t *testing.T) {
	apns := &fakeVoipSender{}
	devices := &fakeVoipDevices{devices: []model.VoipDevice{{SessionID: "ios", PushType: ProviderAPNS}}}
	svc := newTestVoipPush(devices, map[string]VoipSender{ProviderAPNS: apns}, newFakeVoipCalls())

	a := testVoipCall()
	if _, err := svc.PushCancel(context.Background(), &model.VoipCancel{
		Dc: a.Dc, CallId: a.CallId, To: a.To, Reason: model.VoipCancelMissed,
	}); err != nil {
		t.Fatal(err)
	}

	b := testVoipCall()
	b.CallId = a.CallId // another callee

	report, err := svc.PushOriginate(context.Background(), b)
	if err != nil || report.Duplicate || report.Success() != 1 {
		t.Errorf("%+v, %v ; want B rung", report, err)
	}
}

// the App config broken (permanent): one try per call, NOT retried ; NOT tripping the breaker
// (the open breaker is transient: the calls would be retried in a loop).
func TestVoipPushConfigErrorNotTripping(t *testing.T) {
	apns := &fakeVoipSender{fail: map[string]error{}}
	devices := &fakeVoipDevices{}
	svc := newTestVoipPush(devices, map[string]VoipSender{ProviderAPNS: apns}, newFakeVoipCalls())

	for i := range 12 {
		sid := fmt.Sprintf("x%d", i)
		apns.fail[sid] = fmt.Errorf("%w: apns: rejected: 403 InvalidProviderToken", model.ErrVoipConfig)
		devices.devices = []model.VoipDevice{{SessionID: sid, AppID: "app-x", PushType: ProviderAPNS}}

		if _, err := svc.PushOriginate(context.Background(), testVoipCall()); err != nil {
			t.Fatalf("%v ; want NOT retried (permanent)", err)
		}
	}

	if st := svc.breaker(devices.devices[0]).State(); st != gobreaker.StateClosed {
		t.Errorf("breaker %s ; want closed", st)
	}
}

// two-phase mark: in progress on another node - retried (NOT a duplicate) ; that node died
// (the pending mark expired) - sent by this one ; done - the duplicate.
func TestVoipPushOriginatePending(t *testing.T) {
	apns := &fakeVoipSender{}
	calls := newFakeVoipCalls()
	devices := &fakeVoipDevices{devices: []model.VoipDevice{{SessionID: "ios", PushType: ProviderAPNS}}}
	svc := newTestVoipPush(devices, map[string]VoipSender{ProviderAPNS: apns}, calls)

	call := testVoipCall()
	key := voipCallKey(call.CallId, call.To)

	calls.mark(key, voipOpOriginate, "pending") // another node: in progress
	if _, err := svc.PushOriginate(context.Background(), call); !errors.Is(err, ErrVoipInProgress) || len(apns.calls) != 0 {
		t.Fatalf("%v, sent %v ; want in progress, NOT sent", err, apns.calls)
	}

	calls.mark(key, voipOpOriginate, "") // that node died: the pending mark expired
	report, err := svc.PushOriginate(context.Background(), call)
	if err != nil || report.Success() != 1 {
		t.Fatalf("%+v, %v ; want sent", report, err)
	}

	// done: the pending TTL bounded by the device timeout ; then the full TTL
	k := key + ":" + voipOpOriginate
	if calls.marks[k] != "done" || calls.ttl[k] != call.Timeout+30*time.Second {
		t.Errorf("mark %q ttl %v ; want done, timeout + idempotency_ttl", calls.marks[k], calls.ttl[k])
	}

	if report, err = svc.PushOriginate(context.Background(), call); err != nil || !report.Duplicate {
		t.Errorf("%+v, %v ; want duplicate", report, err)
	}
}

// the pending mark TTL: over the device timeout (the fanout bound) ; NOT the full one.
func TestVoipPushPendingTTL(t *testing.T) {
	calls := newFakeVoipCalls()
	devices := &fakeVoipDevices{devices: []model.VoipDevice{{SessionID: "slow", PushType: ProviderFCM}}}
	svc := newTestVoipPush(devices, map[string]VoipSender{ProviderFCM: &fakeVoipSender{block: true}}, calls)

	call := testVoipCall()
	_, _ = svc.PushOriginate(context.Background(), call) // NOT sent: the mark forgotten

	k := voipCallKey(call.CallId, call.To) + ":" + voipOpOriginate
	if calls.ttl[k] != 200*time.Millisecond+voipPendingMargin {
		t.Errorf("pending ttl %v ; want device_timeout + margin", calls.ttl[k])
	}

	if calls.marks[k] != "" {
		t.Errorf("mark %q ; want forgotten (NOT sent)", calls.marks[k])
	}
}
