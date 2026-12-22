package apns

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/model"
)

type apnsRequest struct {
	path   string
	header http.Header
	body   map[string]any
}

// apnsStub is the APNs (proxy) stub ; HTTP/1.1, NO token (custom proxy).
func apnsStub(t *testing.T, status int, reason string) (*httptest.Server, *[]apnsRequest) {
	t.Helper()

	var got []apnsRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)

		req := apnsRequest{path: r.URL.Path, header: r.Header.Clone()}
		if err := json.Unmarshal(raw, &req.body); err != nil {
			t.Errorf("body: %v: %s", err, raw)
		}

		got = append(got, req)

		w.Header().Set("apns-id", "test-id")
		w.WriteHeader(status)

		if reason != "" {
			_, _ = w.Write([]byte(`{"reason":"` + reason + `"}`))
		}
	}))
	t.Cleanup(srv.Close)

	return srv, &got
}

func voipDevice(proxy string) model.VoipDevice {
	return model.VoipDevice{
		SessionID: uuid.NewString(),
		AppID:     uuid.NewString(),
		PushType:  Name,
		VoipToken: "voip-token",
		PushToken: "push-token",
		PushConfig: model.PushConfig{
			Proxy: proxy,
			Proto: "http/1.1",
			Topic: "com.example.app",
		},
	}
}

func newTestProvider() *Provider {
	return NewProvider(slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestSendVoipCall(t *testing.T) {
	srv, got := apnsStub(t, http.StatusOK, "")
	p := newTestProvider()

	expires := time.Now().Add(30 * time.Second).Truncate(time.Second)
	call := &model.VoipCall{
		Dc:        1,
		CallId:    uuid.NewString(),
		To:        model.VoipPeer{ContactID: uuid.New()},
		From:      model.VoipCallerID{ID: "AAECAwQFBgcICQoLDA0ODw", Name: "Alice"},
		Video:     true,
		Timeout:   30 * time.Second,
		ExpiresAt: expires,
		Var:       map[string]string{"x": "1", "type": "spoofed"},
	}

	id, err := p.SendVoipCall(context.Background(), voipDevice(srv.URL), call)
	if err != nil {
		t.Fatal(err)
	}

	if id != "test-id" {
		t.Errorf("message id %q ; want the apns-id", id)
	}

	if len(*got) != 1 {
		t.Fatalf("requests: %d", len(*got))
	}

	r := (*got)[0]
	if r.path != "/3/device/voip-token" {
		t.Errorf("path %q ; want the PushKit token", r.path)
	}

	for k, want := range map[string]string{
		"apns-push-type":  "voip",
		"apns-topic":      "com.example.app.voip", // default: {topic}.voip
		"apns-priority":   "10",
		"apns-expiration": strconv.FormatInt(expires.Unix(), 10),
	} {
		if v := r.header.Get(k); v != want {
			t.Errorf("%s: %q ; want %q", k, v, want)
		}
	}

	if aps, _ := r.body["aps"].(map[string]any); len(aps) != 0 {
		t.Errorf("aps: %v ; want empty (NO alert)", aps)
	}

	for k, want := range map[string]string{
		"type":      model.VoipPushTypeCall, // [var] does NOT override
		"call_id":   call.CallId,
		"to":        call.To.ContactID.String(),
		"from.id":   "AAECAwQFBgcICQoLDA0ODw",
		"from.name": "Alice",
		"video":     "1",
		"x":         "1",
	} {
		if v := r.body[k]; v != want {
			t.Errorf("payload %s: %v ; want %q", k, v, want)
		}
	}
}

func TestSendVoipCallTopic(t *testing.T) {
	srv, got := apnsStub(t, http.StatusOK, "")
	dev := voipDevice(srv.URL)
	dev.PushConfig.VoipTopic = "com.example.custom.voip"

	call := &model.VoipCall{CallId: uuid.NewString(), ExpiresAt: time.Now().Add(time.Minute)}
	if _, err := newTestProvider().SendVoipCall(context.Background(), dev, call); err != nil {
		t.Fatal(err)
	}

	if v := (*got)[0].header.Get("apns-topic"); v != "com.example.custom.voip" {
		t.Errorf("apns-topic: %q", v)
	}
}

func TestSendVoipCancel(t *testing.T) {
	for _, tc := range []struct {
		reason   model.VoipCancelReason
		pushType string
		priority string
		alert    bool
	}{
		{model.VoipCancelMissed, "alert", "10", true},
		{model.VoipCancelAnsweredElsewhere, "background", "5", false},
		{model.VoipCancelDeclinedElsewhere, "background", "5", false},
	} {
		t.Run(string(tc.reason), func(t *testing.T) {
			srv, got := apnsStub(t, http.StatusOK, "")
			cancel := &model.VoipCancel{CallId: uuid.NewString(), Reason: tc.reason}

			if _, err := newTestProvider().SendVoipCancel(context.Background(), voipDevice(srv.URL), cancel); err != nil {
				t.Fatal(err)
			}

			r := (*got)[0]
			if r.path != "/3/device/push-token" {
				t.Errorf("path %q ; want the regular (NOT PushKit) token", r.path)
			}

			if v := r.header.Get("apns-topic"); v != "com.example.app" {
				t.Errorf("apns-topic %q ; want the App bundle id", v)
			}

			if v := r.header.Get("apns-push-type"); v != tc.pushType {
				t.Errorf("apns-push-type %q ; want %q", v, tc.pushType)
			}

			if v := r.header.Get("apns-priority"); v != tc.priority {
				t.Errorf("apns-priority %q ; want %q", v, tc.priority)
			}

			if v := r.header.Get("apns-collapse-id"); v != cancel.CallId {
				t.Errorf("apns-collapse-id %q", v)
			}

			aps, _ := r.body["aps"].(map[string]any)
			if _, alert := aps["alert"]; alert != tc.alert {
				t.Errorf("aps %v ; want alert=%v", aps, tc.alert)
			}

			if r.body["type"] != model.VoipPushTypeCancel || r.body["call_id"] != cancel.CallId || r.body["reason"] != string(tc.reason) {
				t.Errorf("payload %v", r.body)
			}
		})
	}
}

func TestSendVoipNoToken(t *testing.T) {
	dev := voipDevice("http://127.0.0.1:1")
	dev.VoipToken, dev.PushToken = "", ""

	p := newTestProvider()
	if _, err := p.SendVoipCall(context.Background(), dev, &model.VoipCall{}); !errors.Is(err, model.ErrVoipNoToken) {
		t.Errorf("call: %v", err)
	}

	if _, err := p.SendVoipCancel(context.Background(), dev, &model.VoipCancel{}); !errors.Is(err, model.ErrVoipNoToken) {
		t.Errorf("cancel: %v", err)
	}
}

func TestSendVoipRejected(t *testing.T) {
	for _, tc := range []struct {
		status  int
		reason  string
		invalid bool
	}{
		{http.StatusGone, "Unregistered", true},
		{http.StatusBadRequest, "BadDeviceToken", true},
		{http.StatusBadRequest, "DeviceTokenNotForTopic", true},
		{http.StatusRequestEntityTooLarge, "PayloadTooLarge", false},
		{http.StatusTooManyRequests, "TooManyRequests", false},
		{http.StatusForbidden, "InvalidProviderToken", false},
		{http.StatusBadRequest, "BadTopic", false},
		{http.StatusServiceUnavailable, "ServiceUnavailable", false},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			srv, _ := apnsStub(t, tc.status, tc.reason)
			call := &model.VoipCall{CallId: uuid.NewString(), ExpiresAt: time.Now().Add(time.Minute)}

			id, err := newTestProvider().SendVoipCall(context.Background(), voipDevice(srv.URL), call)
			if err == nil {
				t.Fatal("want error")
			}

			if id != "test-id" {
				t.Errorf("message id %q ; want the apns-id on rejection as well", id)
			}

			if errors.Is(err, model.ErrVoipTokenInvalid) != tc.invalid {
				t.Errorf("%v ; want token invalid=%v", err, tc.invalid)
			}

			// permanent (NOT retried): all but 429, 5xx
			if want := tc.status != http.StatusTooManyRequests && tc.status < 500; model.VoipPermanent(err) != want {
				t.Errorf("%v ; want permanent=%v", err, want)
			}

			// the App config: 403, topic
			if want := tc.status == http.StatusForbidden || tc.reason == "BadTopic"; errors.Is(err, model.ErrVoipConfig) != want {
				t.Errorf("%v ; want config=%v", err, want)
			}
		})
	}
}
