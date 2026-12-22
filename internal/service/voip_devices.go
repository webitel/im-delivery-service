package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/wrapperspb"

	adminv1 "github.com/webitel/im-delivery-service/gen/go/admin/v1"
	authv1 "github.com/webitel/im-delivery-service/gen/go/auth/v1"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

const (
	// voipDevicesPageSize : the devices of a single Contact ; a few, normally.
	voipDevicesPageSize = 64
	// voipDevicesMaxPages : the safety limit.
	voipDevicesMaxPages = 8
)

// VoipDeviceProvider resolves the IM end-User device(s) to wake up by the VoIP PUSH.
type VoipDeviceProvider interface {
	VoipDevices(ctx context.Context, dc int64, to model.VoipPeer) ([]model.VoipDevice, error)
}

// AuthorizationSearcher is the narrow im-auth client contract: Account.GetAuthorizations.
type AuthorizationSearcher interface {
	GetAuthorizations(ctx context.Context, in *authv1.GetAuthorizationRequest, opts ...grpc.CallOption) (*authv1.AuthorizationList, error)
}

// VoipDeviceService resolves the VoIP PUSH devices from im-account-service.
//
// NO devices cache (unlike the regular PUSH UserDevices): calls are rare and the
// freshness matters: the revoked session must NOT ring. GetAuthorizations(voip=true)
// returns exactly the devices that can be woken up (im-account-service
// sqlVoipCanPushOriginate ; the same condition as the OpenSIPS im.cfg and the
// voip.Contact [push_originate]).
type VoipDeviceService struct {
	auth  AuthorizationSearcher
	admin AdminAppSearcher
	log   *slog.Logger
}

var _ VoipDeviceProvider = (*VoipDeviceService)(nil)

func NewVoipDeviceService(auth AuthorizationSearcher, admin AdminAppSearcher, log *slog.Logger) *VoipDeviceService {
	return &VoipDeviceService{
		auth:  auth,
		admin: admin,
		log:   log.With("component", "voip_device_service"),
	}
}

// VoipDevices returns the callee devices to PUSH to, with the App PUSH configuration applied.
// Devices of an App with NO PUSH service configured (for the device token type) are skipped.
func (s *VoipDeviceService) VoipDevices(ctx context.Context, dc int64, to model.VoipPeer) ([]model.VoipDevice, error) {
	req := &authv1.GetAuthorizationRequest{
		Dc:   dc,
		Size: voipDevicesPageSize,
		Voip: wrapperspb.Bool(true),
	}

	switch {
	case to.SessionID != "":
		req.Id = to.SessionID
	default: // [ContactID] ; validated
		req.Contact = &authv1.InputContact{Input: &authv1.InputContact_Id{Id: to.ContactID.String()}}
		req.AppId = to.AppID // [VIA] the App, if any
	}

	var devices []model.VoipDevice

	for page := int32(1); page <= voipDevicesMaxPages; page++ {
		req.Page = page

		res, err := s.auth.GetAuthorizations(ctx, req)
		if err != nil {
			return nil, voipLookupError("get authorizations", err)
		}

		for _, a := range res.GetData() {
			if dev, ok := voipDevice(a); ok {
				devices = append(devices, dev)
			}
		}

		if !res.GetNext() {
			break
		}
	}

	return s.enrich(ctx, devices)
}

// enrich applies the App PUSH configuration ; drops the devices of the App with none.
// The App lookup failure (im-admin unavailable) fails all: the event is retried ;
// NOT the devices dropped: the call would be lost (the call_id marked done).
func (s *VoipDeviceService) enrich(ctx context.Context, devices []model.VoipDevice) ([]model.VoipDevice, error) {
	memo := make(map[string]*adminv1.PUSHServiceClient)
	dst := devices[:0]

	for _, dev := range devices {
		ps, seen := memo[dev.AppID]
		if !seen {
			var err error

			ps, err = s.appPushService(ctx, dev.AppID)
			if err != nil && !errors.Is(err, errVoipAppNoPush) {
				return nil, err
			}

			memo[dev.AppID] = ps
		}

		if ps == nil {
			s.log.Warn("VOIP_APP_NO_PUSH_SERVICE",
				slog.String("app_id", dev.AppID),
				slog.String("session_id", dev.SessionID))

			continue
		}

		// the App PUSH service of the device provider (token type) ; NOT the empty config:
		// the PUSH would fail on each call (retried, counted against the breaker)
		if !voipProviderConfigured(ps, dev.PushType) {
			s.log.Warn("VOIP_APP_NO_PROVIDER",
				slog.String("app_id", dev.AppID),
				slog.String("push_type", dev.PushType),
				slog.String("session_id", dev.SessionID))

			continue
		}

		applyPushConfig(&dev.PushConfig, dev.PushType, ps)
		dst = append(dst, dev)
	}

	return dst, nil
}

// errVoipAppNoPush : the App (its PUSH service) NOT found ; the devices skipped, NOT retried.
var errVoipAppNoPush = errors.New("voip: app: no PUSH service")

// appPushService : errVoipAppNoPush - NOT found ; other error - the lookup failed (retry).
func (s *VoipDeviceService) appPushService(ctx context.Context, appID string) (*adminv1.PUSHServiceClient, error) {
	if appID == "" {
		return nil, errVoipAppNoPush
	}

	res, err := s.admin.SearchApps(ctx, &adminv1.SearchAppRequest{Id: appID})
	if status.Code(err) == codes.NotFound {
		s.log.Warn("VOIP_APP_NOT_FOUND", slog.String("app_id", appID), slog.Any("err", err))

		return nil, errVoipAppNoPush
	}

	if err != nil {
		return nil, voipLookupError(fmt.Sprintf("app %q lookup", appID), err)
	}

	if len(res.GetData()) == 0 {
		s.log.Warn("VOIP_APP_NOT_FOUND", slog.String("app_id", appID))

		return nil, errVoipAppNoPush
	}

	app := res.GetData()[0]
	if app.GetId() != appID { // see AppConfigService.resolve [IDENTITY_CHECK]
		s.log.Warn("VOIP_APP_LOOKUP_MISMATCH", slog.String("app_id", appID), slog.String("returned_id", app.GetId()))

		return nil, errVoipAppNoPush
	}

	ps := app.GetService().GetPushService()
	if ps == nil {
		return nil, errVoipAppNoPush
	}

	return ps, nil
}

// voipLookupError classifies the im-account / im-admin call failure: the permanent gRPC
// codes - ErrVoipInvalid (NOT retried: the same request fails again ; PermissionDenied,
// Unauthenticated: the deploy misconfigured) ; others (Unavailable, DeadlineExceeded, ...) - transient.
func voipLookupError(op string, err error) error {
	switch status.Code(err) {
	case codes.InvalidArgument, codes.NotFound, codes.PermissionDenied, codes.Unauthenticated,
		codes.FailedPrecondition, codes.OutOfRange, codes.Unimplemented:
		return fmt.Errorf("%w: %s: %w", ErrVoipInvalid, op, err)
	}

	return fmt.Errorf("voip: %s: %w", op, err)
}

// voipProviderConfigured : the App PUSH service has the provider (device token type) config.
func voipProviderConfigured(ps *adminv1.PUSHServiceClient, pushType string) bool {
	switch pushType {
	case ProviderAPNS:
		return ps.GetApn() != nil
	case ProviderFCM:
		return ps.GetFcm() != nil
	}

	return false
}

// voipDevice maps the authorization with the VoIP PUSH registration ; web: NOT supported.
func voipDevice(a *authv1.Authorization) (model.VoipDevice, bool) {
	dev := model.VoipDevice{
		SessionID: a.GetId(),
		Name:      a.GetName(),
		AppID:     a.GetAppId(),
	}

	switch t := a.GetDevice().GetVoip().GetToken().(type) {
	case *authv1.PUSHSubscription_Fcm:
		dev.PushType, dev.Platform, dev.VoipToken = ProviderFCM, model.PlatformAndroid, t.Fcm
	case *authv1.PUSHSubscription_Apn:
		dev.PushType, dev.Platform, dev.VoipToken = ProviderAPNS, model.PlatformIOS, t.Apn
	default:
		return dev, false
	}

	if dev.VoipToken == "" || dev.SessionID == "" {
		return dev, false
	}

	// [CANCEL] the regular PUSH token of the same provider, if any
	switch t := a.GetDevice().GetPush().GetToken().(type) {
	case *authv1.PUSHSubscription_Fcm:
		if dev.PushType == ProviderFCM {
			dev.PushToken = t.Fcm
		}
	case *authv1.PUSHSubscription_Apn:
		if dev.PushType == ProviderAPNS {
			dev.PushToken = t.Apn
		}
	}

	return dev, true
}
