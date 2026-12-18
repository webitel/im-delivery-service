package service

import (
	"testing"

	adminv1 "github.com/webitel/im-delivery-service/gen/go/admin/v1"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

// AC-S10 (mapping): app web_push keys reach the direct device config; proxy fields stay out.
func TestApplyWebPush(t *testing.T) {
	svc := &DeviceService{}
	dev := model.Device{PushType: ProviderWEB, PushToken: `{"endpoint":"https://push"}`}

	// The app has both a proxy and VAPID keys; the browser device is a direct one.
	svc.apply(&dev, &adminv1.PUSHServiceClient{
		Web: &adminv1.PushWebProxyClient{Proxy: "https://p/x"},
		WebPush: &adminv1.PushWebPushClient{
			PublicKey:  "pub",
			PrivateKey: "cbox:sealed",
			Subject:    "mailto:push@example.com",
		},
	})

	cfg := dev.PushConfig
	if cfg.VAPIDPublic != "pub" || cfg.VAPIDPrivate != "cbox:sealed" || cfg.VAPIDSubject != "mailto:push@example.com" {
		t.Fatalf("vapid config = %+v", cfg)
	}

	// Direct devices never go through the proxy.
	if cfg.Proxy != "" {
		t.Fatalf("proxy = %q, direct device must not get proxy", cfg.Proxy)
	}
}

// AC-S10-3 (config side): an app without web_push leaves the VAPID config empty.
func TestApplyWebPushMissing(t *testing.T) {
	svc := &DeviceService{}
	dev := model.Device{PushType: ProviderWEB, PushToken: `{"endpoint":"https://push"}`}

	// The app has only FCM configured, no web_push.
	svc.apply(&dev, &adminv1.PUSHServiceClient{Fcm: &adminv1.PushFCMServiceClient{Proxy: "https://fcm"}})

	if cfg := dev.PushConfig; cfg.VAPIDPublic != "" || cfg.VAPIDPrivate != "" || cfg.VAPIDSubject != "" {
		t.Fatalf("vapid config = %+v, want empty", cfg)
	}
}

// AC-S10 (mapping): a proxy-token device does not receive VAPID keys.
func TestApplyWebProxyIgnoresWebPush(t *testing.T) {
	svc := &DeviceService{}
	dev := model.Device{PushType: ProviderWEBProxy, PushToken: "tok"}

	svc.apply(&dev, &adminv1.PUSHServiceClient{
		Web:     &adminv1.PushWebProxyClient{Proxy: "https://p/x"},
		WebPush: &adminv1.PushWebPushClient{PublicKey: "pub", PrivateKey: "cbox:sealed", Subject: "mailto:a@b.c"},
	})

	// The proxy device gets only the proxy URL; VAPID keys are not handed to it.
	if dev.PushConfig.Proxy != "https://p/x" || dev.PushConfig.VAPIDPrivate != "" {
		t.Fatalf("config = %+v", dev.PushConfig)
	}
}
