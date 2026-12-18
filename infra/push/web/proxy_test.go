package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/webitel/im-delivery-service/internal/domain/model"
)

const (
	proxyType = "web_proxy"
	threadID  = "0b4f7c3e-8a1d-4c55-9e0a-2f6d1b7a9c10"
)

type recorded struct {
	method string
	rawURL string
	header http.Header
	body   []byte
}

type fakeProxy struct {
	*httptest.Server

	mu    sync.Mutex
	reqs  []recorded
	conns atomic.Int32
	code  int
}

func newFakeProxy(t *testing.T, code int) *fakeProxy {
	t.Helper()

	p := &fakeProxy{code: code}
	p.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)

		p.mu.Lock()
		p.reqs = append(p.reqs, recorded{r.Method, r.RequestURI, r.Header.Clone(), body})
		p.mu.Unlock()

		w.WriteHeader(p.code)
	}))
	p.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			p.conns.Add(1)
		}
	}
	p.Start()
	t.Cleanup(p.Close)

	return p
}

func (p *fakeProxy) requests() []recorded {
	p.mu.Lock()
	defer p.mu.Unlock()

	return append([]recorded(nil), p.reqs...)
}

func logger(buf *bytes.Buffer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func request(devices ...model.Device) *model.PushRequest {
	return &model.PushRequest{
		UserID:     "user",
		Devices:    devices,
		CollapseID: "event-1",
		Metadata: map[string]string{
			"chat.id":            threadID,
			"message.id":         "msg-1",
			"message.type":       "text",
			"message.text":       "hello",
			"message.created_at": "1734441600000",
			"sender.id":          "user-1",
			"sender_name":        "Ihor",
		},
	}
}

func device(proxy, token string) model.Device {
	return model.Device{
		AppID:      "app",
		PushType:   proxyType,
		PushToken:  token,
		Platform:   model.PlatformWeb,
		PushConfig: model.PushConfig{Proxy: proxy},
	}
}

// AC-S5-1
func TestSendProxyRequest(t *testing.T) {
	srv := newFakeProxy(t, http.StatusCreated)
	req := request(device(srv.URL+"/x", "a/b c"))

	if err := NewProvider(logger(&bytes.Buffer{})).Send(context.Background(), req); err != nil {
		t.Fatalf("send: %v", err)
	}

	got := srv.requests()
	if len(got) != 1 {
		t.Fatalf("requests = %d, want 1", len(got))
	}

	r := got[0]
	if r.method != http.MethodPost || r.rawURL != "/x/a%2Fb%20c" {
		t.Fatalf("request = %s %s", r.method, r.rawURL)
	}

	want := map[string]string{
		"Content-Type": "application/json",
		"Ttl":          "86400",
		"Urgency":      "high",
		"Topic":        strings.ReplaceAll(threadID, "-", ""),
	}
	for k, v := range want {
		if r.header.Get(k) != v {
			t.Errorf("header %s = %q, want %q", k, r.header.Get(k), v)
		}
	}

	if len(r.header.Get("Topic")) != 32 {
		t.Errorf("Topic must be 32 chars")
	}

	for _, k := range []string{"Authorization", "X-Webitel-Push-Token"} {
		if r.header.Get(k) != "" {
			t.Errorf("header %s must be absent", k)
		}
	}

	wantBody, _ := json.Marshal(model.NewWebPayload(req))
	if !bytes.Equal(r.body, wantBody) {
		t.Errorf("body = %s, want %s", r.body, wantBody)
	}
}

// AC-S5-2
func TestSendCreatedIsSuccess(t *testing.T) {
	srv := newFakeProxy(t, http.StatusCreated)

	if err := NewProvider(logger(&bytes.Buffer{})).Send(context.Background(), request(device(srv.URL, "t"))); err != nil {
		t.Fatalf("201 must succeed, got %v", err)
	}
}

// AC-S5-3
func TestSendRejected(t *testing.T) {
	tests := []struct {
		code int
		gone bool
	}{
		{http.StatusNotFound, true},
		{http.StatusGone, true},
		{http.StatusBadRequest, false},
		{http.StatusRequestEntityTooLarge, false},
		{http.StatusTooManyRequests, false},
		{http.StatusInternalServerError, false},
		{http.StatusServiceUnavailable, false},
	}

	for _, tt := range tests {
		t.Run(http.StatusText(tt.code), func(t *testing.T) {
			srv := newFakeProxy(t, tt.code)
			buf := &bytes.Buffer{}

			err := NewProvider(logger(buf)).Send(context.Background(), request(device(srv.URL, "t")))
			if err == nil {
				t.Fatal("rejected push must return an error")
			}

			var rec map[string]any

			for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
				var m map[string]any
				if json.Unmarshal([]byte(line), &m) == nil && m["msg"] == "WEBPUSH_REJECTED" {
					rec = m
				}
			}

			if rec == nil {
				t.Fatalf("WEBPUSH_REJECTED not logged: %s", buf)
			}

			if rec["level"] != "ERROR" || rec["status"] != float64(tt.code) {
				t.Errorf("record = %v", rec)
			}

			if gone, _ := rec["gone"].(bool); gone != tt.gone {
				t.Errorf("gone = %v, want %v", rec["gone"], tt.gone)
			}

			if len(srv.requests()) != 1 {
				t.Errorf("no retries expected, requests = %d", len(srv.requests()))
			}
		})
	}
}

// AC-S5-4
func TestSendWithoutProxy(t *testing.T) {
	srv := newFakeProxy(t, http.StatusCreated)
	buf := &bytes.Buffer{}

	_ = NewProvider(logger(buf)).Send(context.Background(), request(device("", "t")))

	if len(srv.requests()) != 0 {
		t.Fatal("no request expected without web.proxy")
	}

	if !strings.Contains(buf.String(), `"level":"WARN"`) {
		t.Fatalf("warning expected: %s", buf)
	}
}

// AC-S5-5
func TestDismissSendsNothing(t *testing.T) {
	srv := newFakeProxy(t, http.StatusCreated)

	direct := model.Device{AppID: "app", PushType: Name, PushToken: `{"endpoint":"` + srv.URL + `"}`}
	req := request(device(srv.URL, "t"), direct)

	if err := NewProvider(logger(&bytes.Buffer{})).Dismiss(context.Background(), req); err != nil {
		t.Fatalf("dismiss: %v", err)
	}

	if len(srv.requests()) != 0 {
		t.Fatal("dismiss must not send requests")
	}
}

// AC-S5-6
func TestSendIgnoresOtherDevices(t *testing.T) {
	srv := newFakeProxy(t, http.StatusCreated)

	fcm := device(srv.URL, "t")
	fcm.PushType = "fcm"
	apn := device(srv.URL, "t")
	apn.PushType = "apn"

	if err := NewProvider(logger(&bytes.Buffer{})).Send(context.Background(), request(fcm, apn)); err != nil {
		t.Fatalf("send: %v", err)
	}

	if len(srv.requests()) != 0 {
		t.Fatal("fcm/apn devices must be ignored")
	}
}

// AC-S5-7: a reused client keeps the connection alive across sends.
func TestSendReusesClient(t *testing.T) {
	srv := newFakeProxy(t, http.StatusCreated)
	p := NewProvider(logger(&bytes.Buffer{}))

	for range 3 {
		if err := p.Send(context.Background(), request(device(srv.URL, "t"))); err != nil {
			t.Fatalf("send: %v", err)
		}
	}

	if n := srv.conns.Load(); n != 1 {
		t.Fatalf("connections = %d, want 1 (client reused)", n)
	}
}
