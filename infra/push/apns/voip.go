package apns

import (
	"context"
	"fmt"
	"net/http"

	"github.com/sideshow/apns2"
	"github.com/sideshow/apns2/payload"

	"github.com/webitel/im-delivery-service/internal/domain/model"
)

// VoipTopicSuffix : the APNs PushKit topic default: {bundle-id}.voip
const VoipTopicSuffix = ".voip"

// MissedCallTitle : the cancel (CANCEL_MISSED) alert title.
// TODO: localization (loc-key) ; agree with the mobile team.
const MissedCallTitle = "Missed call"

// SendVoipCall sends the VoIP PUSH (PushKit) for the incoming call to the device.
//
// iOS MUST report the call to the CallKit on each PushKit PUSH, otherwise the app
// is terminated (and finally gets no VoIP PUSH at all): so NO alert here and the
// cancel is the regular (NOT VoIP) PUSH (see SendVoipCancel).
func (p *Provider) SendVoipCall(ctx context.Context, dev model.VoipDevice, call *model.VoipCall) (string, error) {
	if dev.VoipToken == "" {
		return "", model.ErrVoipNoToken
	}

	pl := payload.NewPayload() // {"aps":{}} ; NO alert
	for k, v := range call.PushData() {
		pl.Custom(k, v)
	}

	n := &apns2.Notification{
		DeviceToken: dev.VoipToken,
		Topic:       VoipTopic(dev.PushConfig),
		PushType:    apns2.PushTypeVOIP,
		Priority:    apns2.PriorityHigh,
		Expiration:  call.ExpiresAt, // apns-expiration: NOT delivered late
		Payload:     pl,
	}

	return p.pushVoip(ctx, dev, n)
}

// SendVoipCancel sends the regular PUSH (the device [PushToken]) that the incoming call is over:
//   - CANCEL_MISSED : alert "Missed call" (replaces the one of the same call, if any) ;
//   - *_ELSEWHERE   : background (content-available) ; NOT guaranteed by iOS.
func (p *Provider) SendVoipCancel(ctx context.Context, dev model.VoipDevice, cancel *model.VoipCancel) (string, error) {
	if dev.PushToken == "" {
		return "", model.ErrVoipNoToken // NOT the PushKit token: see SendVoipCall
	}

	pl := payload.NewPayload()
	for k, v := range cancel.PushData() {
		pl.Custom(k, v)
	}

	n := &apns2.Notification{
		DeviceToken: dev.PushToken,
		Topic:       dev.PushConfig.Topic,
		CollapseID:  cancel.CallId,
		Payload:     pl,
	}

	if cancel.Reason.Missed() {
		pl.AlertTitle(MissedCallTitle)
		pl.Sound("default")
		pl.ThreadID(cancel.CallId)

		n.PushType = apns2.PushTypeAlert
		n.Priority = apns2.PriorityHigh
	} else {
		pl.ContentAvailable()

		n.PushType = apns2.PushTypeBackground
		n.Priority = apns2.PriorityLow // background: MUST be 5
	}

	return p.pushVoip(ctx, dev, n)
}

// VoipTopic is the APNs PushKit topic of the App.
func VoipTopic(c model.PushConfig) string {
	if c.VoipTopic != "" {
		return c.VoipTopic
	}

	return c.Topic + VoipTopicSuffix
}

// pushVoip returns the apns-id: APNs generated (UUID) ; on rejection as well.
func (p *Provider) pushVoip(ctx context.Context, dev model.VoipDevice, n *apns2.Notification) (string, error) {
	client, err := p.registry.resolve(
		dev.AppID,
		dev.PushConfig.Proxy,
		dev.PushConfig.Proto,
		dev.PushConfig.Credentials,
		dev.PushConfig.KeyID,
		dev.PushConfig.TeamID,
	)
	if err != nil {
		return "", model.VoipClientError("apns", err)
	}

	res, err := client.PushWithContext(ctx, n)
	if err != nil {
		return "", fmt.Errorf("apns: transport: %w", err)
	}

	if !res.Sent() {
		return res.ApnsID, rejected(res)
	}

	return res.ApnsID, nil
}

// rejected classifies the APNs rejection:
//   - model.ErrVoipTokenInvalid : the token no longer valid (410, BadDeviceToken, DeviceTokenNotForTopic) ;
//   - model.ErrVoipConfig       : the App credentials / topic (403, BadTopic, MissingTopic, TopicDisallowed) ;
//   - model.ErrVoipRejected     : the request itself (other 4xx: PayloadTooLarge, ...) ;
//   - transient                 : 429, 5xx.
//
// https://developer.apple.com/documentation/usernotifications/handling-notification-responses-from-apns
func rejected(res *apns2.Response) error {
	err := fmt.Errorf("apns: rejected: %d %s", res.StatusCode, res.Reason)

	switch {
	case res.StatusCode == http.StatusGone, // 410 Unregistered / ExpiredToken
		res.Reason == apns2.ReasonBadDeviceToken,
		res.Reason == apns2.ReasonDeviceTokenNotForTopic:
		return fmt.Errorf("%w: %w", model.ErrVoipTokenInvalid, err)
	case res.StatusCode == http.StatusForbidden, // certificate / provider token
		res.Reason == apns2.ReasonBadTopic,
		res.Reason == apns2.ReasonMissingTopic,
		res.Reason == apns2.ReasonTopicDisallowed:
		return fmt.Errorf("%w: %w", model.ErrVoipConfig, err)
	case res.StatusCode == http.StatusTooManyRequests, res.StatusCode >= http.StatusInternalServerError:
		return err // transient
	case res.StatusCode >= http.StatusBadRequest:
		return fmt.Errorf("%w: %w", model.ErrVoipRejected, err)
	}

	return err
}
