package web

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	adminv1 "github.com/webitel/im-delivery-service/gen/go/admin/v1"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

const secretPart = "device-secret"

var errDial = errors.New("dial refused")

type brokenTransport struct{}

func (brokenTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, errDial }

func TestSendErrorHidesURL(t *testing.T) {
	keys := newVAPID(t)
	source := newKeys(map[string]*adminv1.PushWebPushClient{"app": secret(keys)})
	direct := func(endpoint string) model.Device {
		return directDevice(newBrowser(t).token(t, endpoint), "app", keys)
	}

	tests := []struct {
		name   string
		device model.Device
		cause  error
	}{
		{"proxy transport", device("https://proxy.example.com/push", secretPart), errDial},
		{"proxy bad url", device("https://proxy.example.com:bad", secretPart), nil},
		{"direct transport", direct("https://push.example.com/" + secretPart), errDial},
		{"direct bad url", direct("https://push.example.com:bad/" + secretPart), nil},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var logs bytes.Buffer

			provider := NewProvider(logger(&logs)).WithKeys(source)
			provider.client.Transport = brokenTransport{}
			provider.direct.Transport = brokenTransport{}

			err := provider.Send(context.Background(), request(test.device))
			if err == nil {
				t.Fatal("Send() error = nil, want a failure")
			}

			if test.cause != nil && !errors.Is(err, test.cause) {
				t.Errorf("Send() error = %v, want cause %v", err, test.cause)
			}

			if strings.Contains(err.Error(), secretPart) {
				t.Errorf("returned error leaks the URL: %v", err)
			}

			if strings.Contains(logs.String(), secretPart) {
				t.Errorf("log leaks the URL: %s", logs.String())
			}
		})
	}
}
