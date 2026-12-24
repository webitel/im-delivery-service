package grpc

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"

	voippb "github.com/webitel/im-delivery-service/gen/go/voip/v1"
	"github.com/webitel/im-delivery-service/internal/domain/model"
	"github.com/webitel/im-delivery-service/internal/service"
)

type fakeVoipPusher struct {
	call   *model.VoipCall
	cancel *model.VoipCancel
	report *service.VoipPushReport
	err    error
}

func (f *fakeVoipPusher) PushOriginate(_ context.Context, c *model.VoipCall) (*service.VoipPushReport, error) {
	f.call = c

	return f.report, f.err
}

func (f *fakeVoipPusher) PushCancel(_ context.Context, c *model.VoipCancel) (*service.VoipPushReport, error) {
	f.cancel = c

	return f.report, f.err
}

func TestVoipPeerFromProto(t *testing.T) {
	contact := uuid.MustParse("00010203-0405-0607-0809-0a0b0c0d0e0f")

	for name, tc := range map[string]struct {
		in   *voippb.InputPeer
		want model.VoipPeer
		ok   bool
	}{
		"aor":     {&voippb.InputPeer{Kind: &voippb.InputPeer_Id{Id: "AAECAwQFBgcICQoLDA0ODw"}}, model.VoipPeer{ContactID: contact}, true},
		"uuid":    {&voippb.InputPeer{Kind: &voippb.InputPeer_Id{Id: contact.String()}}, model.VoipPeer{ContactID: contact}, true},
		"user":    {&voippb.InputPeer{Kind: &voippb.InputPeer_User{User: &voippb.InputUser{Id: contact.String(), App: "app"}}}, model.VoipPeer{ContactID: contact, AppID: "app"}, true},
		"session": {&voippb.InputPeer{Kind: &voippb.InputPeer_SessionId{SessionId: "sid"}}, model.VoipPeer{SessionID: "sid"}, true},
		"bad id":  {&voippb.InputPeer{Kind: &voippb.InputPeer_Id{Id: "1001"}}, model.VoipPeer{}, false},
		"none":    {nil, model.VoipPeer{}, false},
	} {
		got, err := VoipPeerFromProto(tc.in)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("%s: %+v, %v ; want %+v ok=%v", name, got, err, tc.want, tc.ok)
		}
	}
}

func TestVoipLocationPushOriginate(t *testing.T) {
	pusher := &fakeVoipPusher{report: &service.VoipPushReport{Results: []model.VoipPushResult{
		{SessionID: "ok", SessionName: "iPhone", MessageID: "m1"},
		{SessionID: "gone", Err: model.ErrVoipTokenInvalid},
	}}}
	h := NewVoipLocationHandler(pusher)

	res, err := h.PushOriginate(context.Background(), &voippb.PushOriginateRequest{
		Dc: 1, CallId: "c", To: &voippb.InputPeer{Kind: &voippb.InputPeer_SessionId{SessionId: "s"}},
		From: &voippb.CallerId{Id: "f", Name: "Alice"}, Video: true, Timeout: 30,
	})
	if err != nil {
		t.Fatal(err)
	}

	if c := pusher.call; c.Timeout.Seconds() != 30 || !c.Video || c.From.Name != "Alice" || c.To.SessionID != "s" {
		t.Errorf("call %+v", c)
	}

	if len(res.GetData()) != 2 || res.GetSuccess() != 1 || res.GetFailure() != 1 {
		t.Errorf("response %v", res)
	}

	if d := res.GetData()[0]; d.GetSessionId() != "ok" || d.GetDevice() != "iPhone" || d.GetMessageId() != "m1" || !d.GetSuccess() {
		t.Errorf("data[0] %v", d)
	}

	if f := res.GetData()[1].GetFailure(); codes.Code(f.GetCode()) != codes.NotFound {
		t.Errorf("token invalid: %v ; want NotFound", f)
	}
}

func TestVoipLocationPushCancel(t *testing.T) {
	pusher := &fakeVoipPusher{report: &service.VoipPushReport{}}
	h := NewVoipLocationHandler(pusher)

	_, err := h.PushCancel(context.Background(), &voippb.PushCancelRequest{
		Dc: 1, CallId: "c", To: &voippb.InputPeer{Kind: &voippb.InputPeer_SessionId{SessionId: "s"}},
		Reason: voippb.CancelReason_CANCEL_ANSWERED_ELSEWHERE, ExceptSessionId: "x",
	})
	if err != nil {
		t.Fatal(err)
	}

	if pusher.cancel.Reason != model.VoipCancelAnsweredElsewhere || pusher.cancel.ExceptSessionID != "x" {
		t.Errorf("cancel %+v", pusher.cancel)
	}

	pusher.err = service.ErrVoipInvalid
	if _, err = h.PushCancel(context.Background(), &voippb.PushCancelRequest{To: &voippb.InputPeer{Kind: &voippb.InputPeer_SessionId{SessionId: "s"}}}); grpcstatus.Code(err) != codes.InvalidArgument {
		t.Errorf("%v ; want InvalidArgument", err)
	}

	pusher.err = errors.New("down")
	if _, err = h.PushCancel(context.Background(), &voippb.PushCancelRequest{To: &voippb.InputPeer{Kind: &voippb.InputPeer_SessionId{SessionId: "s"}}}); grpcstatus.Code(err) != codes.Unavailable {
		t.Errorf("%v ; want Unavailable", err)
	}
}
