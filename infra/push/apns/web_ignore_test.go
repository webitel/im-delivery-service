package apns

import (
	"bytes"
	"context"
	"log/slog"
	"testing"

	"github.com/webitel/im-delivery-service/internal/domain/model"
)

// AC-S5-6: proxy-token devices are not touched by the apns driver.
func TestSendIgnoresWebProxyDevices(t *testing.T) {
	buf := &bytes.Buffer{}
	req := &model.PushRequest{Devices: []model.Device{{AppID: "app", PushType: "web_proxy", PushToken: "t"}}}

	if err := NewProvider(slog.New(slog.NewTextHandler(buf, nil))).Send(context.Background(), req); err != nil {
		t.Fatalf("send: %v", err)
	}

	if buf.Len() != 0 {
		t.Fatalf("driver must stay silent, logged: %s", buf)
	}
}
