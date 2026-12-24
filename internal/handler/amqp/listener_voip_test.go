package amqp

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/config"
	"github.com/webitel/im-delivery-service/internal/domain/model"
	"github.com/webitel/im-delivery-service/internal/service"
)

type fakeVoipPusher struct {
	call   *model.VoipCall
	cancel *model.VoipCancel
	err    error
	fails  int // the first [fails] attempts fail with [err] ; 0 - all
	tries  int
}

func (f *fakeVoipPusher) result() error {
	f.tries++
	if f.fails > 0 && f.tries > f.fails {
		return nil
	}

	return f.err
}

func (f *fakeVoipPusher) PushOriginate(_ context.Context, c *model.VoipCall) (*service.VoipPushReport, error) {
	f.call = c

	return &service.VoipPushReport{}, f.result()
}

func (f *fakeVoipPusher) PushCancel(_ context.Context, c *model.VoipCancel) (*service.VoipPushReport, error) {
	f.cancel = c

	return &service.VoipPushReport{}, f.result()
}

// as OpenSIPS im.cfg publishes (the local test stand, ../opensips/test)
const (
	testVoipOriginate = `{"jsonrpc":"2.0","method":"E_IM_PUSH_ORIGINATE","params":{"from_name":"Alice",` +
		`"from_id":"0c000000-0000-4000-8000-00000000000a","video":"1","timeout":"30","realm":"im.local",` +
		`"to":"DAAAAAAAQACAAAAAAAAACw","call_id":"b142d050-d8cc-441f-be7e-d673570d6729","dc":"1","ts":"1797856617"}}`
	testVoipCancel = `{"jsonrpc":"2.0","method":"E_IM_PUSH_CANCEL","params":{"except_session_id":"1b000000-0000-4000-8000-0000000000b1",` +
		`"reason":"CANCEL_ANSWERED_ELSEWHERE","to":"DAAAAAAAQACAAAAAAAAACw","call_id":"b142d050-d8cc-441f-be7e-d673570d6729","dc":"1","ts":"1797856619"}}`
)

var (
	testVoipTS      = time.Unix(1797856617, 0)
	testVoipContact = uuid.MustParse("0c000000-0000-4000-8000-00000000000b")
)

func newTestVoipEvents(pusher service.VoipPusher, now time.Time) *VoipEventHandler {
	h := NewVoipEventHandler(pusher, &config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.now = func() time.Time { return now }
	h.retryWindow, h.retryMin, h.retryMax = 50*time.Millisecond, time.Millisecond, 5*time.Millisecond

	return h
}

func voipMsg(payload string) *message.Message {
	return message.NewMessage("", []byte(payload))
}

func TestVoipEventOriginate(t *testing.T) {
	pusher := &fakeVoipPusher{}
	h := newTestVoipEvents(pusher, testVoipTS.Add(time.Second))

	if err := h.Handle(voipMsg(testVoipOriginate)); err != nil {
		t.Fatal(err)
	}

	c := pusher.call
	if c == nil {
		t.Fatal("NOT pushed")
	}

	want := model.VoipCall{
		Dc:        1,
		CallId:    "b142d050-d8cc-441f-be7e-d673570d6729",
		To:        model.VoipPeer{ContactID: testVoipContact},
		From:      model.VoipCallerID{ID: "0c000000-0000-4000-8000-00000000000a", Name: "Alice"},
		Video:     true,
		Timeout:   30 * time.Second,
		ExpiresAt: testVoipTS.Add(30 * time.Second),
	}
	if c.Dc != want.Dc || c.CallId != want.CallId || c.To != want.To || c.From != want.From ||
		c.Video != want.Video || c.Timeout != want.Timeout || !c.ExpiresAt.Equal(want.ExpiresAt) {
		t.Errorf("call %+v ; want %+v", c, want)
	}
}

func TestVoipEventOriginateStale(t *testing.T) {
	pusher := &fakeVoipPusher{}
	h := newTestVoipEvents(pusher, testVoipTS.Add(31*time.Second)) // ts + timeout < now

	if err := h.Handle(voipMsg(testVoipOriginate)); err != nil || pusher.call != nil {
		t.Errorf("err=%v pushed=%v ; want dropped", err, pusher.call != nil)
	}
}

func TestVoipEventCancel(t *testing.T) {
	pusher := &fakeVoipPusher{}
	h := newTestVoipEvents(pusher, testVoipTS.Add(time.Minute))

	if err := h.Handle(voipMsg(testVoipCancel)); err != nil {
		t.Fatal(err)
	}

	c := pusher.cancel
	if c == nil || c.Reason != model.VoipCancelAnsweredElsewhere || c.ExceptSessionID != "1b000000-0000-4000-8000-0000000000b1" ||
		c.To.ContactID != testVoipContact || c.Dc != 1 {
		t.Errorf("cancel %+v", c)
	}

	// stale
	pusher.cancel = nil
	h.now = func() time.Time { return testVoipTS.Add(10 * time.Minute) }

	if err := h.Handle(voipMsg(testVoipCancel)); err != nil || pusher.cancel != nil {
		t.Errorf("stale: err=%v pushed=%v ; want dropped", err, pusher.cancel != nil)
	}
}

func TestVoipEventErrors(t *testing.T) {
	now := testVoipTS.Add(time.Second)

	for name, tc := range map[string]struct {
		payload string
		pushErr error
		retry   bool
	}{
		"not json":       {`{`, nil, false},
		"unknown method": {`{"method":"E_UL_AOR_REGISTER","params":{}}`, nil, false},
		"bad to":         {`{"method":"E_IM_PUSH_ORIGINATE","params":{"ts":"1797856617","dc":"1","to":"1001","timeout":"30"}}`, nil, false},
		"bad dc":         {`{"method":"E_IM_PUSH_CANCEL","params":{"ts":"1797856617","dc":"x","to":"DAAAAAAAQACAAAAAAAAACw"}}`, nil, false},
		"no ts":          {`{"method":"E_IM_PUSH_CANCEL","params":{"dc":"1","to":"DAAAAAAAQACAAAAAAAAACw"}}`, nil, false},
		"no timeout":     {`{"method":"E_IM_PUSH_ORIGINATE","params":{"ts":"1797856617","dc":"1","to":"DAAAAAAAQACAAAAAAAAACw"}}`, nil, false},
		"invalid":        {testVoipOriginate, service.ErrVoipInvalid, false},
		"transient":      {testVoipOriginate, errors.New("im-account: unavailable"), true},
	} {
		h := newTestVoipEvents(&fakeVoipPusher{err: tc.pushErr}, now)

		if err := h.Handle(voipMsg(tc.payload)); (err != nil) != tc.retry {
			t.Errorf("%s: %v ; want retry=%v", name, err, tc.retry)
		}
	}
}

// the transient failure: retried (backoff) by the node ; NOT NACKed at once.
func TestVoipEventRetry(t *testing.T) {
	pusher := &fakeVoipPusher{err: errors.New("im-account: unavailable"), fails: 2}
	h := newTestVoipEvents(pusher, testVoipTS.Add(time.Second))

	if err := h.Handle(voipMsg(testVoipOriginate)); err != nil || pusher.tries != 3 {
		t.Errorf("%v, tries %d ; want done on the 3rd try", err, pusher.tries)
	}
}

// the event gone stale while retried: dropped (ACK), NOT requeued.
func TestVoipEventRetryStale(t *testing.T) {
	pusher := &fakeVoipPusher{err: errors.New("im-account: unavailable")}
	h := newTestVoipEvents(pusher, testVoipTS.Add(time.Second))

	start := time.Now()
	h.now = func() time.Time { // 1s of the event time per 1ms
		return testVoipTS.Add(time.Second + time.Since(start)*1000)
	}
	h.retryWindow = time.Hour // bounded by the event [expires_at] only

	if err := h.Handle(voipMsg(testVoipOriginate)); err != nil || pusher.tries < 2 {
		t.Errorf("%v, tries %d ; want dropped (nil) after retries", err, pusher.tries)
	}
}
