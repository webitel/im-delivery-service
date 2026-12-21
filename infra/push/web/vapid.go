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
	"strings"
	"time"

	"github.com/SherClockHolmes/webpush-go"

	authv1 "github.com/webitel/im-delivery-service/gen/go/auth/v1"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

const (
	directKind  = "web"
	sealedMark  = "cbox:"
	jwtTTL      = 12 * time.Hour
	pushSeconds = 86400
)

// Decrypter opens the app's `cbox:` private key; a nil decrypter disables direct mode.
type Decrypter interface {
	DecryptText(ctx context.Context, text string) (data []byte, encrypted bool, err error)
}

// WithDecrypter enables direct (VAPID) mode.
func (p *Provider) WithDecrypter(dec Decrypter) *Provider {
	p.decrypter = dec

	return p
}

// sendDirect encrypts and posts the notification to the browser's push service.
// Skips (missing keys, no keyring, bad key) are logged and are not errors.
func (p *Provider) sendDirect(ctx context.Context, device model.Device, msg outgoing) error {
	cfg := device.PushConfig
	if cfg.VAPIDPublic == "" || cfg.VAPIDPrivate == "" || cfg.VAPIDSubject == "" {
		p.log.Warn("WEB_VAPID_NOT_CONFIGURED", slog.String("app_id", device.AppID))

		return nil
	}

	if p.decrypter == nil {
		return nil
	}

	var sub authv1.WebPushSubscription
	if err := json.Unmarshal([]byte(device.PushToken), &sub); err != nil || sub.GetEndpoint() == "" {
		p.log.Warn("WEB_SUBSCRIPTION_INVALID", slog.String("app_id", device.AppID))

		return nil
	}

	private, err := p.vapidKey(ctx, device)
	if err != nil {
		p.log.Error("WEB_VAPID_KEY_FAILED", slog.String("app_id", device.AppID), slog.Any("error", err))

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

// vapidKey returns the base64url private key, decrypting it once per app and sealed value.
func (p *Provider) vapidKey(ctx context.Context, device model.Device) (string, error) {
	sealed := device.PushConfig.VAPIDPrivate
	id := device.AppID + "\x00" + sealed

	if cached, ok := p.signers.Load(id); ok {
		if key, ok := cached.(string); ok {
			return key, nil
		}
	}

	if !strings.HasPrefix(sealed, sealedMark) {
		return "", errors.New("vapid private key is not encrypted")
	}

	raw, encrypted, err := p.decrypter.DecryptText(ctx, sealed)
	if err != nil {
		return "", fmt.Errorf("decrypt vapid key: %w", err)
	}

	if !encrypted {
		return "", errors.New("vapid private key cannot be decrypted, possible keyring mismatch")
	}

	key := base64.RawURLEncoding.EncodeToString(raw)
	p.signers.Store(id, key)

	return key, nil
}
