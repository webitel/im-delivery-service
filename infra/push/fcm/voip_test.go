package fcm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/model"
)

type fcmRequest struct {
	path string
	msg  struct {
		Token        string            `json:"token"`
		Data         map[string]string `json:"data"`
		Notification json.RawMessage   `json:"notification"`
		Android      struct {
			Priority     string          `json:"priority"`
			TTL          string          `json:"ttl"`
			Notification json.RawMessage `json:"notification"`
		} `json:"android"`
	}
}

// fcmStub is the FCM v1 (proxy) stub ; errorCode != "" - the FCM error response.
func fcmStub(t *testing.T, status int, errorCode string) (*httptest.Server, *[]fcmRequest) {
	t.Helper()

	var got []fcmRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Message json.RawMessage `json:"message"`
		}

		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("body: %v: %s", err, raw)
		}

		req := fcmRequest{path: r.URL.Path}
		if err := json.Unmarshal(body.Message, &req.msg); err != nil {
			t.Errorf("message: %v: %s", err, body.Message)
		}

		got = append(got, req)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)

		if errorCode == "" {
			_, _ = w.Write([]byte(`{"name":"projects/proxy/messages/1"}`))

			return
		}

		_, _ = w.Write([]byte(`{"error":{"code":` + strconv.Itoa(status) + `,"message":"test","status":"` + fcmStatus(errorCode) + `",` +
			`"details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"` + errorCode + `"}]}}`))
	}))
	t.Cleanup(srv.Close)

	return srv, &got
}

func voipDevice(proxy string) model.VoipDevice {
	return model.VoipDevice{
		SessionID:  uuid.NewString(),
		AppID:      uuid.NewString(),
		PushType:   Name,
		VoipToken:  "voip-token",
		PushToken:  "push-token",
		PushConfig: model.PushConfig{Proxy: proxy},
	}
}

func newTestProvider() *Provider {
	return NewProvider(slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestSendVoipCall(t *testing.T) {
	srv, got := fcmStub(t, http.StatusOK, "")
	call := &model.VoipCall{
		CallId:    uuid.NewString(),
		To:        model.VoipPeer{ContactID: uuid.New()},
		From:      model.VoipCallerID{Name: "Operator"},
		ExpiresAt: time.Now().Add(30 * time.Second),
	}

	id, err := newTestProvider().SendVoipCall(context.Background(), voipDevice(srv.URL), call)
	if err != nil {
		t.Fatal(err)
	}

	if id != "projects/proxy/messages/1" {
		t.Errorf("message id %q ; want the message name", id)
	}

	if len(*got) != 1 {
		t.Fatalf("requests: %d", len(*got))
	}

	r := (*got)[0]
	if !strings.HasSuffix(r.path, "/messages:send") {
		t.Errorf("path %q", r.path)
	}

	m := r.msg
	if m.Token != "voip-token" {
		t.Errorf("token %q ; want the VoIP one", m.Token)
	}

	if len(m.Notification) != 0 || len(m.Android.Notification) != 0 {
		t.Errorf("notification: %s %s ; want data ONLY", m.Notification, m.Android.Notification)
	}

	if m.Android.Priority != "high" {
		t.Errorf("android.priority %q", m.Android.Priority)
	}

	// ttl: the ring timeout, ~30s
	if ttl, err := time.ParseDuration(m.Android.TTL); err != nil || ttl < 25*time.Second || ttl > 30*time.Second {
		t.Errorf("android.ttl %q ; want ~30s", m.Android.TTL)
	}

	if m.Data["type"] != model.VoipPushTypeCall || m.Data["call_id"] != call.CallId || m.Data["from.name"] != "Operator" || m.Data["video"] != "0" {
		t.Errorf("data %v", m.Data)
	}
}

func TestSendVoipCancel(t *testing.T) {
	srv, got := fcmStub(t, http.StatusOK, "")
	cancel := &model.VoipCancel{CallId: uuid.NewString(), Reason: model.VoipCancelMissed}

	dev := voipDevice(srv.URL)
	if _, err := newTestProvider().SendVoipCancel(context.Background(), dev, cancel); err != nil {
		t.Fatal(err)
	}

	// NO regular PUSH token: the VoIP one
	dev.PushToken = ""
	if _, err := newTestProvider().SendVoipCancel(context.Background(), dev, cancel); err != nil {
		t.Fatal(err)
	}

	for i, want := range []string{"push-token", "voip-token"} {
		m := (*got)[i].msg
		if m.Token != want {
			t.Errorf("#%d token %q ; want %q", i, m.Token, want)
		}

		if len(m.Notification) != 0 || m.Android.Priority != "high" {
			t.Errorf("#%d: %+v ; want data ONLY, high", i, m)
		}

		if m.Data["type"] != model.VoipPushTypeCancel || m.Data["call_id"] != cancel.CallId || m.Data["reason"] != "CANCEL_MISSED" {
			t.Errorf("#%d data %v", i, m.Data)
		}
	}
}

func TestSendVoipRejected(t *testing.T) {
	for _, tc := range []struct {
		status    int
		errorCode string
		invalid   bool
	}{
		{http.StatusNotFound, "UNREGISTERED", true},
		{http.StatusForbidden, "SENDER_ID_MISMATCH", true},
		{http.StatusBadRequest, "INVALID_ARGUMENT", false},
		{http.StatusServiceUnavailable, "UNAVAILABLE", false},
		{http.StatusUnauthorized, "THIRD_PARTY_AUTH_ERROR", false},
		{http.StatusUnauthorized, "UNAUTHENTICATED", false},
	} {
		t.Run(tc.errorCode, func(t *testing.T) {
			srv, _ := fcmStub(t, tc.status, tc.errorCode)
			call := &model.VoipCall{CallId: uuid.NewString(), ExpiresAt: time.Now().Add(time.Minute)}

			// [503] the SDK retries (backoff) until the deadline: the caller MUST bound it
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()

			_, err := newTestProvider().SendVoipCall(ctx, voipDevice(srv.URL), call)
			if err == nil {
				t.Fatal("want error")
			}

			if errors.Is(err, model.ErrVoipTokenInvalid) != tc.invalid {
				t.Errorf("%v ; want token invalid=%v", err, tc.invalid)
			}

			// permanent (NOT retried): all but UNAVAILABLE
			if want := tc.errorCode != "UNAVAILABLE"; model.VoipPermanent(err) != want {
				t.Errorf("%v ; want permanent=%v", err, want)
			}

			if want := tc.status == http.StatusUnauthorized; errors.Is(err, model.ErrVoipConfig) != want {
				t.Errorf("%v ; want config=%v", err, want)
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

// fcmStub [status] of the FCM error ; the canonical one as is, otherwise INVALID_ARGUMENT
// (+ the FcmError [errorCode] detail).
func fcmStatus(errorCode string) string {
	switch errorCode {
	case "UNAUTHENTICATED", "PERMISSION_DENIED", "UNAVAILABLE", "INTERNAL":
		return errorCode
	}

	return "INVALID_ARGUMENT"
}
