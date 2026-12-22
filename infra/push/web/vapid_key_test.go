package web

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"

	adminv1 "github.com/webitel/im-delivery-service/gen/go/admin/v1"
)

func TestDirectSendMalformedKey(t *testing.T) {
	keys := newVAPID(t)
	short := b64.EncodeToString(keys.raw[:16])

	for name, private := range map[string]string{
		"sealed":    "cbox:AAAA",
		"too short": short,
		"padded":    short + "==",
	} {
		t.Run(name, func(t *testing.T) {
			push := newFakeProxy(t, http.StatusCreated)
			buf := &bytes.Buffer{}
			src := newKeys(map[string]*adminv1.PushWebPushClient{
				"app": {PublicKey: keys.public, PrivateKey: private, Subject: subject},
			})
			direct := directDevice(newBrowser(t).token(t, push.URL+"/p"), "app", keys)
			prov := NewProvider(logger(buf)).WithKeys(src)

			for range 2 {
				if err := prov.Send(context.Background(), request(direct)); err != nil {
					t.Fatalf("send: %v", err)
				}
			}

			if !strings.Contains(buf.String(), "WEB_VAPID_KEY_FAILED") {
				t.Fatalf("error expected: %s", buf.String())
			}

			if src.calls["app"] != 1 || len(push.requests()) != 0 {
				t.Fatalf("calls = %d, requests = %d, want 1 and 0", src.calls["app"], len(push.requests()))
			}
		})
	}
}
