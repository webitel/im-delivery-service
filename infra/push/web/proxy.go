package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/webitel/im-delivery-service/internal/domain/model"
)

const (
	proxyKind      = "web_proxy"
	requestTimeout = 5 * time.Second
	pushTTL        = "86400"
	pushUrgency    = "high"
)

// outgoing is the serialized payload and the thread id used as the RFC 8030 topic.
type outgoing struct {
	body  []byte
	topic string
}

// Send posts the notification to the app's web proxy for every proxy-token device.
func (p *Provider) Send(ctx context.Context, req *model.PushRequest) error {
	var failed error

	payload := model.NewWebPayload(req)

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal web payload: %w", err)
	}

	for _, device := range req.Devices {
		if device.PushType == directKind {
			if err := p.sendDirect(ctx, device, outgoing{body: body, topic: payload.ThreadID}); err != nil {
				failed = err
			}

			continue
		}

		if device.PushType != proxyKind {
			continue
		}

		if device.PushConfig.Proxy == "" {
			p.log.Warn("WEB_PROXY_NOT_CONFIGURED", slog.String("app_id", device.AppID))

			continue
		}

		if err := p.post(ctx, device, outgoing{body: body, topic: payload.ThreadID}); err != nil {
			failed = err
		}
	}

	return failed
}

// Dismiss does nothing: web clients have no remote cancel.
func (p *Provider) Dismiss(context.Context, *model.PushRequest) error { return nil }

func (p *Provider) post(ctx context.Context, device model.Device, msg outgoing) error {
	target := strings.TrimRight(device.PushConfig.Proxy, "/") + "/" + url.PathEscape(device.PushToken)

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(msg.body))
	if err != nil {
		return errors.New("build proxy request: invalid proxy url")
	}

	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("TTL", pushTTL)
	request.Header.Set("Urgency", pushUrgency)
	request.Header.Set("Topic", strings.ReplaceAll(msg.topic, "-", ""))

	resp, err := p.client.Do(request)
	if err != nil {
		// url.Error prints the full URL, and the device token in it is a secret.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}

		p.log.Error("WEBPUSH_FAILED", slog.String("app_id", device.AppID), slog.Any("error", err))

		return err
	}
	defer resp.Body.Close()

	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		return nil
	}

	p.log.Error("WEBPUSH_REJECTED",
		slog.String("app_id", device.AppID),
		slog.Int("status", resp.StatusCode),
		slog.Bool("gone", resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone),
	)

	return fmt.Errorf("web proxy rejected push: status %d", resp.StatusCode)
}
