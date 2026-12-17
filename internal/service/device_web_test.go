package service

import (
	"testing"

	adminv1 "github.com/webitel/im-delivery-service/gen/go/admin/v1"
	authv1 "github.com/webitel/im-delivery-service/gen/go/auth/v1"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

func authorizations(subs ...*authv1.PUSHSubscription) *authv1.AuthorizationList {
	list := &authv1.AuthorizationList{}
	for i, sub := range subs {
		list.Data = append(list.Data, &authv1.Authorization{
			AppId:  "app",
			Device: &authv1.Device{Id: string(rune('a' + i)), Push: sub},
		})
	}

	return list
}

// AC-S5-1 (mapping), AC-S5-6
func TestToDomainWebProxyToken(t *testing.T) {
	svc := &DeviceService{}

	got := svc.toDomain(authorizations(
		&authv1.PUSHSubscription{Token: &authv1.PUSHSubscription_WebProxyToken{WebProxyToken: "a/b c"}},
		&authv1.PUSHSubscription{Token: &authv1.PUSHSubscription_Fcm{Fcm: "fcm-token"}},
	))

	if len(got) != 2 {
		t.Fatalf("devices = %d, want 2", len(got))
	}

	if got[0].PushType != ProviderWEBProxy || got[0].PushToken != "a/b c" || got[0].Platform != model.PlatformWeb {
		t.Fatalf("proxy device = %+v", got[0])
	}

	if got[1].PushType != ProviderFCM {
		t.Fatalf("fcm device = %+v", got[1])
	}
}

func TestToDomainEmptyProxyTokenSkipped(t *testing.T) {
	svc := &DeviceService{}

	got := svc.toDomain(authorizations(
		&authv1.PUSHSubscription{Token: &authv1.PUSHSubscription_WebProxyToken{WebProxyToken: ""}},
	))

	if len(got) != 0 {
		t.Fatalf("devices = %+v, want none", got)
	}
}

// AC-S5-1: the app's web.proxy reaches the device config; the token stays untouched.
func TestApplyWebProxy(t *testing.T) {
	svc := &DeviceService{}
	dev := model.Device{PushType: ProviderWEBProxy, PushToken: "tok"}

	svc.apply(&dev, &adminv1.PUSHServiceClient{
		Web: &adminv1.PushWebProxyClient{Proxy: "https://p/x", Token: []byte("unused")},
	})

	if dev.PushConfig.Proxy != "https://p/x" {
		t.Fatalf("proxy = %q", dev.PushConfig.Proxy)
	}

	if dev.PushToken != "tok" || len(dev.PushConfig.Credentials) != 0 {
		t.Fatalf("token/credentials must stay unchanged: %+v", dev)
	}
}

// AC-S5-4 (config side): without web.proxy the device keeps an empty proxy.
func TestApplyWebProxyWithoutService(t *testing.T) {
	svc := &DeviceService{}
	dev := model.Device{PushType: ProviderWEBProxy, PushToken: "tok"}

	svc.apply(&dev, &adminv1.PUSHServiceClient{Fcm: &adminv1.PushFCMServiceClient{Proxy: "https://fcm"}})

	if dev.PushConfig.Proxy != "" {
		t.Fatalf("proxy = %q, want empty", dev.PushConfig.Proxy)
	}
}
