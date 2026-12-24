package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/SherClockHolmes/webpush-go"
	"google.golang.org/grpc/status"

	adminv1 "github.com/webitel/im-delivery-service/gen/go/admin/v1"
	authv1 "github.com/webitel/im-delivery-service/gen/go/auth/v1"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

const (
	directKind  = "web"
	keyCache    = 256
	failTTL     = 30 * time.Second
	jwtTTL      = 12 * time.Hour
	pushSeconds = 86400
	scalarSize  = 32
	fetchTTL    = 10 * time.Second
)

// KeySource returns the app's VAPID key pair (account GetWebPushSecret).
type KeySource interface {
	WebPushKey(ctx context.Context, appID string) (*adminv1.PushWebPushClient, error)
}

// WithKeys enables direct (VAPID) mode with keys fetched from account.
func (p *Provider) WithKeys(src KeySource) *Provider {
	p.keys = src

	return p
}

// WithClock replaces the time source of the key cache.
func (p *Provider) WithClock(now func() time.Time) *Provider {
	p.now = now

	return p
}

// sendDirect encrypts and posts the notification to the browser's push service.
// Skips (missing keys, no key source, bad key) are logged and are not errors.
func (p *Provider) sendDirect(ctx context.Context, device model.Device, msg outgoing) error {
	cfg := device.PushConfig
	if cfg.VAPIDPublic == "" || cfg.VAPIDSubject == "" {
		p.log.Warn("WEB_VAPID_NOT_CONFIGURED", slog.String("app_id", device.AppID))

		return nil
	}

	if p.keys == nil {
		return nil
	}

	var sub authv1.WebPushSubscription
	if err := json.Unmarshal([]byte(device.PushToken), &sub); err != nil || sub.GetEndpoint() == "" {
		p.log.Warn("WEB_SUBSCRIPTION_INVALID", slog.String("app_id", device.AppID))

		return nil
	}

	private, err := p.vapidKey(ctx, device)
	if err != nil {
		p.log.Error("WEB_VAPID_KEY_FAILED", slog.String("app_id", device.AppID),
			slog.String("code", status.Code(err).String()), slog.Any("error", err))

		return nil
	}

	resp, err := webpush.SendNotificationWithContext(ctx, msg.body, &webpush.Subscription{
		Endpoint: sub.GetEndpoint(),
		Keys: webpush.Keys{
			Auth:   base64.RawURLEncoding.EncodeToString(sub.GetKey().GetAuth()),
			P256dh: base64.RawURLEncoding.EncodeToString(sub.GetKey().GetP256Dh()),
		},
	}, &webpush.Options{
		HTTPClient: p.direct,
		// The library prepends "mailto:" to any non-https subject.
		Subscriber:      strings.TrimPrefix(cfg.VAPIDSubject, "mailto:"),
		VAPIDPublicKey:  cfg.VAPIDPublic,
		VAPIDPrivateKey: private,
		VapidExpiration: time.Now().Add(jwtTTL),
		TTL:             pushSeconds,
		Urgency:         webpush.UrgencyHigh,
		Topic:           strings.ReplaceAll(msg.topic, "-", ""),
	})
	if err != nil {
		// url.Error prints the full URL, and the push endpoint is a secret.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}

		p.log.Error("WEBPUSH_FAILED", slog.String("app_id", device.AppID), slog.Any("error", err))

		return err
	}
	defer resp.Body.Close()

	_, _ = io.Copy(io.Discard, resp.Body)

	return p.check(device, resp.StatusCode)
}

func (p *Provider) check(device model.Device, status int) error {
	if status >= http.StatusOK && status < http.StatusMultipleChoices {
		return nil
	}

	p.log.Error("WEBPUSH_REJECTED",
		slog.String("app_id", device.AppID),
		slog.Int("status", status),
		slog.Bool("gone", status == http.StatusNotFound || status == http.StatusGone),
	)

	return fmt.Errorf("web push rejected: status %d", status)
}

// vapidKey returns the base64url private key; successes are cached per app and public key,
// failures per app for failTTL so a broken app does not hammer account.
func (p *Provider) vapidKey(ctx context.Context, device model.Device) (string, error) {
	id := device.AppID + "\x00" + device.PushConfig.VAPIDPublic

	if key, ok := p.signers.Get(id); ok {
		return key, nil
	}

	if until, ok := p.failed.Get(device.AppID); ok {
		if p.now().Before(until.at) {
			return "", until.err
		}

		p.failed.Remove(device.AppID)
	}

	key, err := p.shared(ctx, id, device)
	if err != nil {
		// A caller that gave up says nothing about the app's key: retry on the next send.
		if ctx.Err() != nil {
			return "", err
		}

		p.failed.Add(device.AppID, failure{at: p.now().Add(failTTL), err: err})

		return "", err
	}

	p.signers.Add(id, key)

	return key, nil
}

// shared collapses concurrent fetches of one key; the fetch outlives any single caller.
func (p *Provider) shared(ctx context.Context, id string, device model.Device) (string, error) {
	ch := p.flight.DoChan(id, func() (any, error) {
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fetchTTL)
		defer cancel()

		return p.fetchKey(fetchCtx, device)
	})

	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return "", res.Err
		}

		key, ok := res.Val.(string)
		if !ok {
			return "", errors.New("vapid key fetch failed")
		}

		return key, nil
	}
}

func (p *Provider) fetchKey(ctx context.Context, device model.Device) (string, error) {
	pair, err := p.keys.WebPushKey(ctx, device.AppID)
	if err != nil {
		return "", err
	}

	if pair.GetPrivateKey() == "" {
		return "", errors.New("empty vapid private key")
	}

	if pair.GetPublicKey() != device.PushConfig.VAPIDPublic {
		return "", errors.New("vapid public key mismatch")
	}

	// A sealed "cbox:" value is not base64url, so it is rejected here instead of being cached.
	if raw, err := base64.RawURLEncoding.DecodeString(pair.GetPrivateKey()); err != nil || len(raw) != scalarSize {
		return "", errors.New("invalid vapid private key")
	}

	return pair.GetPrivateKey(), nil
}
