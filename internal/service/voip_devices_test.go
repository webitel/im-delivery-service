package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	adminv1 "github.com/webitel/im-delivery-service/gen/go/admin/v1"
	authv1 "github.com/webitel/im-delivery-service/gen/go/auth/v1"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

type fakeAuthorizations struct {
	pages [][]*authv1.Authorization
	err   error
	reqs  []*authv1.GetAuthorizationRequest
}

func (f *fakeAuthorizations) GetAuthorizations(_ context.Context, in *authv1.GetAuthorizationRequest, _ ...grpc.CallOption) (*authv1.AuthorizationList, error) {
	// copy: the caller reuses the request across pages
	f.reqs = append(f.reqs, proto.Clone(in).(*authv1.GetAuthorizationRequest))

	if f.err != nil {
		return nil, f.err
	}

	i := int(in.GetPage()) - 1
	if i < 0 || i >= len(f.pages) {
		return &authv1.AuthorizationList{}, nil
	}

	return &authv1.AuthorizationList{Data: f.pages[i], Page: in.GetPage(), Next: i+1 < len(f.pages)}, nil
}

type fakeApps map[string]*adminv1.PUSHServiceClient

// fakeAppsDown : im-admin unavailable.
type fakeAppsDown struct{}

func (fakeAppsDown) SearchApps(context.Context, *adminv1.SearchAppRequest, ...grpc.CallOption) (*adminv1.ApplicationList, error) {
	return nil, errors.New("im-admin: unavailable")
}

func (f fakeApps) SearchApps(_ context.Context, in *adminv1.SearchAppRequest, _ ...grpc.CallOption) (*adminv1.ApplicationList, error) {
	ps, ok := f[in.GetId()]
	if !ok {
		return &adminv1.ApplicationList{}, nil
	}

	return &adminv1.ApplicationList{Data: []*adminv1.Application{{
		Id: in.GetId(), Service: &adminv1.AppService{PushService: ps},
	}}}, nil
}

func voipAuthz(sid, app string, voip, push *authv1.PUSHSubscription) *authv1.Authorization {
	return &authv1.Authorization{
		Id: sid, Name: "dev-" + sid, AppId: app,
		Device: &authv1.Device{Id: "d-" + sid, Voip: voip, Push: push},
	}
}

func apn(token string) *authv1.PUSHSubscription {
	return &authv1.PUSHSubscription{Token: &authv1.PUSHSubscription_Apn{Apn: token}}
}

func fcm(token string) *authv1.PUSHSubscription {
	return &authv1.PUSHSubscription{Token: &authv1.PUSHSubscription_Fcm{Fcm: token}}
}

func TestVoipDevices(t *testing.T) {
	const appA, appB, appNone = "a0000000-0000-4000-8000-00000000000a", "b0000000-0000-4000-8000-00000000000b", "c0000000-0000-4000-8000-00000000000c"

	auth := &fakeAuthorizations{pages: [][]*authv1.Authorization{
		{
			voipAuthz("s-ios", appA, apn("voip-ios"), apn("push-ios")),
			voipAuthz("s-android", appB, fcm("fcm-1"), fcm("fcm-1")),
		},
		{
			voipAuthz("s-no-push", appA, apn("voip-2"), nil),                  // no regular push: cancel token empty
			voipAuthz("s-mixed", appA, apn("voip-3"), fcm("fcm-x")),           // regular push of another provider
			voipAuthz("s-web", appA, &authv1.PUSHSubscription{}, apn("push")), // NO voip token
			voipAuthz("s-app-none", appNone, apn("voip-4"), nil),              // App: NO PUSH service
			voipAuthz("s-no-fcm", appA, fcm("fcm-2"), nil),                    // App A: APNs ONLY ; NO FCM config
		},
	}}
	apps := fakeApps{
		appA: {Apn: &adminv1.PushAPNServiceClient{Topic: "com.example.a", VoipTopic: "com.example.a.voip"}},
		appB: {Fcm: &adminv1.PushFCMServiceClient{Account: []byte("{}")}},
	}

	svc := NewVoipDeviceService(auth, apps, slog.New(slog.NewTextHandler(io.Discard, nil)))
	contact := uuid.New()

	got, err := svc.VoipDevices(context.Background(), 7, model.VoipPeer{ContactID: contact, AppID: appA})
	if err != nil {
		t.Fatal(err)
	}

	// request: all the pages ; dc, voip=true, contact, app
	if len(auth.reqs) != 2 {
		t.Fatalf("requests: got %d, want 2 (pages)", len(auth.reqs))
	}

	for _, req := range auth.reqs {
		if req.GetDc() != 7 || !req.GetVoip().GetValue() || req.GetContact().GetId() != contact.String() || req.GetAppId() != appA {
			t.Errorf("request: %v", req)
		}
	}

	want := map[string]model.VoipDevice{
		"s-ios":     {PushType: ProviderAPNS, Platform: model.PlatformIOS, VoipToken: "voip-ios", PushToken: "push-ios"},
		"s-android": {PushType: ProviderFCM, Platform: model.PlatformAndroid, VoipToken: "fcm-1", PushToken: "fcm-1"},
		"s-no-push": {PushType: ProviderAPNS, Platform: model.PlatformIOS, VoipToken: "voip-2"},
		"s-mixed":   {PushType: ProviderAPNS, Platform: model.PlatformIOS, VoipToken: "voip-3"},
	}
	if len(got) != len(want) {
		t.Fatalf("devices: got %d %+v, want %d", len(got), got, len(want))
	}

	for _, dev := range got {
		w, ok := want[dev.SessionID]
		if !ok {
			t.Errorf("unexpected device %q", dev.SessionID)

			continue
		}

		if dev.PushType != w.PushType || dev.Platform != w.Platform || dev.VoipToken != w.VoipToken || dev.PushToken != w.PushToken {
			t.Errorf("%s: got %+v, want %+v", dev.SessionID, dev, w)
		}

		if dev.Name != "dev-"+dev.SessionID {
			t.Errorf("%s: name %q", dev.SessionID, dev.Name)
		}

		if dev.PushType == ProviderAPNS && (dev.PushConfig.Topic != "com.example.a" || dev.PushConfig.VoipTopic != "com.example.a.voip") {
			t.Errorf("%s: APNs config %+v", dev.SessionID, dev.PushConfig)
		}

		if dev.PushType == ProviderFCM && string(dev.PushConfig.Credentials) != "{}" {
			t.Errorf("%s: FCM config %+v", dev.SessionID, dev.PushConfig)
		}
	}
}

func TestVoipDevicesSession(t *testing.T) {
	auth := &fakeAuthorizations{}
	svc := NewVoipDeviceService(auth, fakeApps{}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	sid := uuid.NewString()
	if _, err := svc.VoipDevices(context.Background(), 1, model.VoipPeer{SessionID: sid}); err != nil {
		t.Fatal(err)
	}

	if req := auth.reqs[0]; req.GetId() != sid || req.GetContact() != nil {
		t.Errorf("request: %v ; want [id] only", req)
	}
}

func TestVoipDevicesError(t *testing.T) {
	auth := &fakeAuthorizations{err: errors.New("unavailable")}
	svc := NewVoipDeviceService(auth, fakeApps{}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	if _, err := svc.VoipDevices(context.Background(), 1, model.VoipPeer{ContactID: uuid.New()}); err == nil {
		t.Error("want error")
	}
}

// im-admin unavailable: NOT the devices dropped (the call lost) ; the error: the event is retried.
func TestVoipDevicesAppLookupError(t *testing.T) {
	auth := &fakeAuthorizations{pages: [][]*authv1.Authorization{{voipAuthz("s1", "app", apn("t1"), nil)}}}
	svc := NewVoipDeviceService(auth, fakeAppsDown{}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	if got, err := svc.VoipDevices(context.Background(), 1, model.VoipPeer{ContactID: uuid.New()}); err == nil {
		t.Errorf("%+v ; want error", got)
	}
}

// the permanent gRPC failure (im-account / im-admin): NOT retried (ErrVoipInvalid) ; the transient one is.
func TestVoipDevicesLookupErrorClass(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	for code, permanent := range map[codes.Code]bool{
		codes.InvalidArgument:  true,
		codes.PermissionDenied: true,
		codes.Unauthenticated:  true,
		codes.NotFound:         true,
		codes.Unavailable:      false,
		codes.DeadlineExceeded: false,
		codes.Internal:         false,
	} {
		auth := &fakeAuthorizations{err: status.Error(code, "test")}
		svc := NewVoipDeviceService(auth, fakeApps{}, log)

		_, err := svc.VoipDevices(context.Background(), 1, model.VoipPeer{ContactID: uuid.New()})
		if errors.Is(err, ErrVoipInvalid) != permanent {
			t.Errorf("%s: %v ; want permanent=%v", code, err, permanent)
		}
	}
}

// im-admin: the App NOT found (gRPC NotFound) - the devices skipped, NOT the call failed.
func TestVoipDevicesAppNotFound(t *testing.T) {
	auth := &fakeAuthorizations{pages: [][]*authv1.Authorization{{voipAuthz("s1", "app", apn("t1"), nil)}}}
	svc := NewVoipDeviceService(auth, fakeAppsErr{status.Error(codes.NotFound, "no app")}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	got, err := svc.VoipDevices(context.Background(), 1, model.VoipPeer{ContactID: uuid.New()})
	if err != nil || len(got) != 0 {
		t.Errorf("%+v, %v ; want NO devices, NO error", got, err)
	}
}

type fakeAppsErr struct{ err error }

func (f fakeAppsErr) SearchApps(context.Context, *adminv1.SearchAppRequest, ...grpc.CallOption) (*adminv1.ApplicationList, error) {
	return nil, f.err
}
