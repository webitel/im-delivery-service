package fcm

import (
	"context"
	"fmt"
	"time"

	"firebase.google.com/go/v4/errorutils"
	"firebase.google.com/go/v4/messaging"

	"github.com/webitel/im-delivery-service/internal/domain/model"
)

// voipCancelTTL : the cancel is useless after the call is over for a while.
const voipCancelTTL = 5 * time.Minute

// SendVoipCall sends the incoming call PUSH: data ONLY (NO notification: the app
// shows the call UI itself, ConnectionService), high priority, TTL: the ring timeout.
func (p *Provider) SendVoipCall(ctx context.Context, dev model.VoipDevice, call *model.VoipCall) (string, error) {
	if dev.VoipToken == "" {
		return "", model.ErrVoipNoToken
	}

	ttl := time.Until(call.ExpiresAt)
	if ttl <= 0 {
		ttl = time.Second // [FCM] 0 means "now or never" ; expired anyway
	}

	return p.sendVoip(ctx, dev, &messaging.Message{
		Token: dev.VoipToken,
		Data:  call.PushData(),
		Android: &messaging.AndroidConfig{
			Priority: "high",
			TTL:      &ttl,
		},
		FCMOptions: &messaging.FCMOptions{AnalyticsLabel: AnalyticsLabel},
	})
}

// SendVoipCancel sends the data PUSH that the incoming call is over ; the regular
// PUSH token, if registered, otherwise the VoIP one (FCM: the same token, normally).
func (p *Provider) SendVoipCancel(ctx context.Context, dev model.VoipDevice, cancel *model.VoipCancel) (string, error) {
	token := dev.PushToken
	if token == "" {
		token = dev.VoipToken
	}

	if token == "" {
		return "", model.ErrVoipNoToken
	}

	ttl := voipCancelTTL

	return p.sendVoip(ctx, dev, &messaging.Message{
		Token: token,
		Data:  cancel.PushData(),
		Android: &messaging.AndroidConfig{
			Priority: "high",
			TTL:      &ttl,
		},
		FCMOptions: &messaging.FCMOptions{AnalyticsLabel: AnalyticsLabel},
	})
}

// sendVoip returns the FCM message name (projects/{project}/messages/{id}) ; on success only.
func (p *Provider) sendVoip(ctx context.Context, dev model.VoipDevice, msg *messaging.Message) (string, error) {
	client, err := p.registry.resolve(ctx, dev.AppID, dev.PushConfig.Proxy, dev.PushConfig.Credentials)
	if err != nil {
		return "", model.VoipClientError("fcm", err)
	}

	id, err := client.Send(ctx, msg)
	if err != nil {
		return "", rejected(err)
	}

	return id, nil
}

// rejected classifies the FCM error:
//   - model.ErrVoipTokenInvalid : UNREGISTERED, SENDER_ID_MISMATCH ;
//   - model.ErrVoipConfig       : UNAUTHENTICATED, PERMISSION_DENIED, THIRD_PARTY_AUTH_ERROR (APNs credentials) ;
//   - model.ErrVoipRejected     : INVALID_ARGUMENT (the payload ; the token format as well) ;
//   - transient                 : QUOTA_EXCEEDED, UNAVAILABLE, INTERNAL, ...
//
// https://firebase.google.com/docs/reference/fcm/rest/v1/ErrorCode
func rejected(err error) error {
	switch {
	case messaging.IsUnregistered(err) || messaging.IsSenderIDMismatch(err):
		return fmt.Errorf("%w: fcm: %w", model.ErrVoipTokenInvalid, err)
	case errorutils.IsUnauthenticated(err) || errorutils.IsPermissionDenied(err) || messaging.IsThirdPartyAuthError(err):
		return fmt.Errorf("%w: fcm: %w", model.ErrVoipConfig, err)
	case messaging.IsInvalidArgument(err):
		return fmt.Errorf("%w: fcm: %w", model.ErrVoipRejected, err)
	}

	return fmt.Errorf("fcm: %w", err)
}
