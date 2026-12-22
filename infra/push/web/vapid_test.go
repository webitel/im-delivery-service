package web

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	adminv1 "github.com/webitel/im-delivery-service/gen/go/admin/v1"
	authv1 "github.com/webitel/im-delivery-service/gen/go/auth/v1"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

const (
	directType = "web"
	subject    = "mailto:push@example.com"
)

var b64 = base64.RawURLEncoding

// fakeKeys stands in for the account C7 call: it serves the key pair per app and counts calls.
type fakeKeys struct {
	keys  map[string]*adminv1.PushWebPushClient
	calls map[string]int
	err   error
}

func newKeys(keys map[string]*adminv1.PushWebPushClient) *fakeKeys {
	return &fakeKeys{keys: keys, calls: map[string]int{}}
}

func (f *fakeKeys) WebPushKey(_ context.Context, appID string) (*adminv1.PushWebPushClient, error) {
	f.calls[appID]++

	if f.err != nil {
		return nil, f.err
	}

	if key, ok := f.keys[appID]; ok {
		return key, nil
	}

	return nil, status.Error(codes.NotFound, "NO_WEB_PUSH_KEY")
}

// secret is the C7 answer for a key pair: base64url private scalar as account returns it.
func secret(keys vapidKeys) *adminv1.PushWebPushClient {
	return &adminv1.PushWebPushClient{PublicKey: keys.public, PrivateKey: b64.EncodeToString(keys.raw), Subject: subject}
}

// browser plays the subscribing browser: its ECDH key pair and auth secret are what
// a real browser puts into the push subscription.
type browser struct {
	key  *ecdh.PrivateKey
	auth []byte
}

func newBrowser(t *testing.T) browser {
	t.Helper()

	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	auth := make([]byte, 16)
	if _, err := rand.Read(auth); err != nil {
		t.Fatal(err)
	}

	return browser{key: key, auth: auth}
}

// token is the subscription JSON the browser registers as its push token.
func (b browser) token(t *testing.T, endpoint string) string {
	t.Helper()

	raw, err := json.Marshal(&authv1.WebPushSubscription{
		Endpoint: endpoint,
		Key:      &authv1.WebPushSubscription_Key{Auth: b.auth, P256Dh: b.key.PublicKey().Bytes()},
	})
	if err != nil {
		t.Fatal(err)
	}

	return string(raw)
}

// decrypt is a test-only RFC 8291 (aes128gcm) decoder: it reads the body the way the browser
// would, so a successful decrypt proves delivery encrypted it for this subscription.
func (b browser) decrypt(t *testing.T, body []byte) []byte {
	t.Helper()

	// Header: salt(16) | record size(4) | key id length(1) | sender public key.
	salt, idLen := body[:16], int(body[20])
	senderPub, data := body[21:21+idLen], body[21+idLen:]

	sender, err := ecdh.P256().NewPublicKey(senderPub)
	if err != nil {
		t.Fatalf("sender key: %v", err)
	}

	// Shared secret between the browser key and the one-off sender key.
	secret, err := b.key.ECDH(sender)
	if err != nil {
		t.Fatal(err)
	}

	info := append([]byte("WebPush: info\x00"), b.key.PublicKey().Bytes()...)
	info = append(info, senderPub...)

	// Derive the content key and nonce exactly as RFC 8291 prescribes.
	prk := must(hkdf.Extract(sha256.New, secret, b.auth))
	ikm := must(hkdf.Expand(sha256.New, prk, string(info), 32))
	prk = must(hkdf.Extract(sha256.New, ikm, salt))
	cek := must(hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16))
	nonce := must(hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12))

	block := must(aes.NewCipher(cek))
	gcm := must(cipher.NewGCM(block))

	plain, err := gcm.Open(nil, nonce, data, nil)
	if err != nil {
		t.Fatalf("decrypt body: %v", err)
	}

	// Strip padding and the 0x02 last-record delimiter.
	plain = bytes.TrimRight(plain, "\x00")

	return plain[:len(plain)-1]
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}

	return v
}

// vapidKeys is an app VAPID key pair as account generates it (public base64url, raw private scalar).
type vapidKeys struct {
	public string
	raw    []byte
}

func newVAPID(t *testing.T) vapidKeys {
	t.Helper()

	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	return vapidKeys{public: b64.EncodeToString(key.PublicKey().Bytes()), raw: key.Bytes()}
}

// directDevice is a browser device of app appID; the private key is never part of the device.
func directDevice(token, appID string, keys vapidKeys) model.Device {
	return model.Device{
		AppID:     appID,
		PushType:  directType,
		PushToken: token,
		Platform:  model.PlatformWeb,
		PushConfig: model.PushConfig{
			VAPIDPublic:  keys.public,
			VAPIDSubject: subject,
		},
	}
}

type claims struct {
	Aud string `json:"aud"`
	Sub string `json:"sub"`
	Exp int64  `json:"exp"`
}

// verifyAuth checks `vapid t=<JWT>, k=<key>` and the ES256 signature, returns the claims;
// this is what the push service does to identify the sender.
func verifyAuth(t *testing.T, header, public string) claims {
	t.Helper()

	rest, ok := strings.CutPrefix(header, "vapid ")
	if !ok {
		t.Fatalf("Authorization = %q", header)
	}

	var jwt, key string

	for _, part := range strings.Split(rest, ",") {
		part = strings.TrimSpace(part)
		if v, ok := strings.CutPrefix(part, "t="); ok {
			jwt = v
		}

		if v, ok := strings.CutPrefix(part, "k="); ok {
			key = v
		}
	}

	// k= must be the app's public key, so the push service can check the signature.
	if key != public {
		t.Fatalf("k = %q, want %q", key, public)
	}

	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt = %q", jwt)
	}

	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), must(b64.DecodeString(public)))
	if err != nil {
		t.Fatalf("public key: %v", err)
	}

	// JWS ES256 signature is raw r||s; convert to ASN.1 for ecdsa.VerifyASN1.
	sig := must(b64.DecodeString(parts[2]))
	der, _ := asn1.Marshal(struct{ R, S *big.Int }{new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])})

	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.VerifyASN1(pub, digest[:], der) {
		t.Fatal("jwt signature invalid")
	}

	var c claims
	if err := json.Unmarshal(must(b64.DecodeString(parts[1])), &c); err != nil {
		t.Fatal(err)
	}

	return c
}

// AC-S10-1, AC-S14-1: one encrypted, VAPID-signed POST to the subscription endpoint; the browser can
// decrypt the body back to the same JSON the proxy mode sends.
func TestDirectSendVAPID(t *testing.T) {
	push := newFakeProxy(t, http.StatusCreated)
	keys, br := newVAPID(t), newBrowser(t)
	// The browser is subscribed at the fake push service; account serves the app key.
	endpoint := push.URL + "/wpush/abc"
	req := request(directDevice(br.token(t, endpoint), "app", keys))
	src := newKeys(map[string]*adminv1.PushWebPushClient{"app": secret(keys)})

	if err := NewProvider(logger(&bytes.Buffer{})).WithKeys(src).Send(context.Background(), req); err != nil {
		t.Fatalf("send: %v", err)
	}

	// Exactly one POST to the subscription path.
	got := push.requests()
	if len(got) != 1 {
		t.Fatalf("requests = %d, want 1", len(got))
	}

	r := got[0]
	if r.method != http.MethodPost || r.rawURL != "/wpush/abc" {
		t.Fatalf("request = %s %s", r.method, r.rawURL)
	}

	// RFC 8030/8291 headers; TTL and Urgency are the D9 constants.
	want := map[string]string{
		"Content-Encoding": "aes128gcm",
		"Ttl":              "86400",
		"Urgency":          "high",
		"Topic":            strings.ReplaceAll(threadID, "-", ""),
	}
	for k, v := range want {
		if r.header.Get(k) != v {
			t.Errorf("header %s = %q, want %q", k, r.header.Get(k), v)
		}
	}

	// VAPID JWT: signed by the app key, audience = push service origin, subject from account.
	c := verifyAuth(t, r.header.Get("Authorization"), keys.public)
	if c.Aud != push.URL || c.Sub != subject {
		t.Errorf("claims = %+v, want aud %s sub %s", c, push.URL, subject)
	}

	if exp := time.Unix(c.Exp, 0); exp.After(time.Now().Add(24*time.Hour)) || exp.Before(time.Now()) {
		t.Errorf("exp = %v, want within 24h", exp)
	}

	// The browser decrypts the body to the same JSON payload as in proxy mode.
	wantBody, _ := json.Marshal(model.NewWebPayload(req))
	if plain := br.decrypt(t, r.body); !bytes.Equal(plain, wantBody) {
		t.Errorf("body = %s, want %s", plain, wantBody)
	}
}

// AC-S14-2: the key is fetched once per app/public key and then served from the cache.
func TestDirectSendFetchesOncePerKey(t *testing.T) {
	push := newFakeProxy(t, http.StatusCreated)
	first, second, br := newVAPID(t), newVAPID(t), newBrowser(t)
	src := newKeys(map[string]*adminv1.PushWebPushClient{"a1": secret(first), "a2": secret(second)})
	prov := NewProvider(logger(&bytes.Buffer{})).WithKeys(src)
	token := br.token(t, push.URL+"/p")

	// Three sends for app a1 with the same public key.
	for range 3 {
		if err := prov.Send(context.Background(), request(directDevice(token, "a1", first))); err != nil {
			t.Fatalf("send: %v", err)
		}
	}

	if src.calls["a1"] != 1 {
		t.Fatalf("C7 calls = %d, want 1", src.calls["a1"])
	}

	// Another app is fetched separately.
	if err := prov.Send(context.Background(), request(directDevice(token, "a2", second))); err != nil {
		t.Fatalf("send: %v", err)
	}

	if src.calls["a2"] != 1 || len(push.requests()) != 4 {
		t.Fatalf("calls = %v, requests = %d", src.calls, len(push.requests()))
	}
}

// AC-S14-2: a rotated public key for the same app is a cache miss and triggers a new C7 call.
func TestDirectSendRotatedKeyRefetches(t *testing.T) {
	push := newFakeProxy(t, http.StatusCreated)
	old, rotated, br := newVAPID(t), newVAPID(t), newBrowser(t)
	src := newKeys(map[string]*adminv1.PushWebPushClient{"app": secret(old)})
	prov := NewProvider(logger(&bytes.Buffer{})).WithKeys(src)
	token := br.token(t, push.URL+"/p")

	if err := prov.Send(context.Background(), request(directDevice(token, "app", old))); err != nil {
		t.Fatalf("send: %v", err)
	}

	// Account now holds the rotated pair and the device config carries the new public key.
	src.keys["app"] = secret(rotated)

	if err := prov.Send(context.Background(), request(directDevice(token, "app", rotated))); err != nil {
		t.Fatalf("send: %v", err)
	}

	if src.calls["app"] != 2 || len(push.requests()) != 2 {
		t.Fatalf("calls = %d, requests = %d, want 2 and 2", src.calls["app"], len(push.requests()))
	}

	last := push.requests()[1]
	verifyAuth(t, last.header.Get("Authorization"), rotated.public)
}

// AC-S14-3: every C7 failure skips the direct push with ERROR WEB_VAPID_KEY_FAILED and the gRPC
// code, keeps proxy devices working, returns nil and is not retried within the negative cache.
func TestDirectSendKeyFailure(t *testing.T) {
	keys := newVAPID(t)
	other := newVAPID(t)

	tests := map[string]struct {
		src  func() *fakeKeys
		code string
	}{
		"unavailable": {func() *fakeKeys {
			k := newKeys(nil)
			k.err = status.Error(codes.Unavailable, "down")

			return k
		}, "Unavailable"},
		"not found": {func() *fakeKeys { return newKeys(nil) }, "NotFound"},
		"permission denied": {func() *fakeKeys {
			k := newKeys(nil)
			k.err = status.Error(codes.PermissionDenied, "no")

			return k
		}, "PermissionDenied"},
		"empty key": {func() *fakeKeys {
			return newKeys(map[string]*adminv1.PushWebPushClient{"app": {PublicKey: keys.public, Subject: subject}})
		}, ""},
		"public key mismatch": {func() *fakeKeys {
			return newKeys(map[string]*adminv1.PushWebPushClient{"app": secret(other)})
		}, ""},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			push, proxy := newFakeProxy(t, http.StatusCreated), newFakeProxy(t, http.StatusCreated)
			buf := &bytes.Buffer{}
			br := newBrowser(t)
			src := tt.src()
			direct := directDevice(br.token(t, push.URL+"/p"), "app", keys)
			prov := NewProvider(logger(buf)).WithKeys(src)

			if err := prov.Send(context.Background(), request(direct, device(proxy.URL, "tok"))); err != nil {
				t.Fatalf("send must return nil, got %v", err)
			}

			if len(push.requests()) != 0 {
				t.Fatal("no direct request expected")
			}

			if len(proxy.requests()) != 1 {
				t.Fatalf("proxy requests = %d, want 1", len(proxy.requests()))
			}

			out := buf.String()
			if !strings.Contains(out, "WEB_VAPID_KEY_FAILED") || !strings.Contains(out, `"level":"ERROR"`) {
				t.Fatalf("error expected: %s", out)
			}

			if tt.code != "" && !strings.Contains(out, tt.code) {
				t.Fatalf("gRPC code %s missing in log: %s", tt.code, out)
			}

			// A second event within 30 s does not call C7 again.
			if err := prov.Send(context.Background(), request(direct)); err != nil {
				t.Fatalf("send: %v", err)
			}

			if src.calls["app"] != 1 || len(push.requests()) != 0 {
				t.Fatalf("calls = %d, requests = %d, want 1 and 0", src.calls["app"], len(push.requests()))
			}
		})
	}
}

// AC-S14-3: the negative cache lasts 30 s; after that C7 is called again and a recovered key is used.
func TestDirectSendNegativeCacheExpires(t *testing.T) {
	push := newFakeProxy(t, http.StatusCreated)
	keys, br := newVAPID(t), newBrowser(t)
	src := newKeys(nil)
	src.err = status.Error(codes.Unavailable, "down")

	now := time.Now()
	prov := NewProvider(logger(&bytes.Buffer{})).WithKeys(src).WithClock(func() time.Time { return now })
	req := request(directDevice(br.token(t, push.URL+"/p"), "app", keys))

	send := func() {
		t.Helper()

		if err := prov.Send(context.Background(), req); err != nil {
			t.Fatalf("send: %v", err)
		}
	}

	send()
	send()

	if src.calls["app"] != 1 {
		t.Fatalf("calls = %d, want 1", src.calls["app"])
	}

	now = now.Add(29 * time.Second)

	send()

	if src.calls["app"] != 1 {
		t.Fatalf("calls after 29s = %d, want 1", src.calls["app"])
	}

	// Account recovers and the window has passed.
	src.err = nil
	src.keys = map[string]*adminv1.PushWebPushClient{"app": secret(keys)}
	now = now.Add(2 * time.Second)

	send()

	if src.calls["app"] != 2 || len(push.requests()) != 1 {
		t.Fatalf("calls = %d, requests = %d, want 2 and 1", src.calls["app"], len(push.requests()))
	}
}

// AC-S10-3: an app without keys or subject skips direct push with a warning; the user's
// proxy device is still sent.
func TestDirectSendSkipped(t *testing.T) {
	keys := newVAPID(t)

	tests := map[string]func(d *model.Device){
		"no keys":       func(d *model.Device) { d.PushConfig.VAPIDPublic = "" },
		"empty subject": func(d *model.Device) { d.PushConfig.VAPIDSubject = "" },
	}

	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			push, proxy := newFakeProxy(t, http.StatusCreated), newFakeProxy(t, http.StatusCreated)
			buf := &bytes.Buffer{}
			br := newBrowser(t)

			// Start from a valid direct device, then remove keys or subject.
			direct := directDevice(br.token(t, push.URL+"/p"), "app", keys)
			mutate(&direct)

			src := newKeys(map[string]*adminv1.PushWebPushClient{"app": secret(keys)})
			prov := NewProvider(logger(buf)).WithKeys(src)

			if err := prov.Send(context.Background(), request(direct, device(proxy.URL, "tok"))); err != nil {
				t.Fatalf("send: %v", err)
			}

			// Direct skipped with a warning; the proxy device is still sent.
			if len(push.requests()) != 0 {
				t.Fatal("direct push must be skipped")
			}

			if len(proxy.requests()) != 1 {
				t.Fatalf("proxy requests = %d, want 1", len(proxy.requests()))
			}

			if src.calls["app"] != 0 {
				t.Fatalf("C7 must not be called for an unconfigured app, calls = %d", src.calls["app"])
			}

			if !strings.Contains(buf.String(), `"level":"WARN"`) {
				t.Fatalf("warning expected: %s", buf)
			}
		})
	}
}

// AC-S10-4: push services answer 201 Created on success.
func TestDirectSendCreatedIsSuccess(t *testing.T) {
	push := newFakeProxy(t, http.StatusCreated)
	keys, br := newVAPID(t), newBrowser(t)
	dev := directDevice(br.token(t, push.URL+"/p"), "app", keys)
	src := newKeys(map[string]*adminv1.PushWebPushClient{"app": secret(keys)})

	if err := NewProvider(logger(&bytes.Buffer{})).WithKeys(src).Send(context.Background(), request(dev)); err != nil {
		t.Fatalf("201 must succeed, got %v", err)
	}

	if len(push.requests()) != 1 {
		t.Fatalf("requests = %d, want 1", len(push.requests()))
	}
}

// AC-S10-4: a rejection returns an error and logs WEBPUSH_REJECTED once, without retries;
// gone=true only for 404/410 (the subscription no longer exists).
func TestDirectSendRejected(t *testing.T) {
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
			push := newFakeProxy(t, tt.code)
			buf := &bytes.Buffer{}
			keys, br := newVAPID(t), newBrowser(t)
			dev := directDevice(br.token(t, push.URL+"/p"), "app", keys)
			src := newKeys(map[string]*adminv1.PushWebPushClient{"app": secret(keys)})

			// The fake push service answers with tt.code.
			if err := NewProvider(logger(buf)).WithKeys(src).Send(context.Background(), request(dev)); err == nil {
				t.Fatal("rejected push must return an error")
			}

			// Find the WEBPUSH_REJECTED record among the JSON log lines.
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

			// One attempt only: retries are not part of this task.
			if len(push.requests()) != 1 {
				t.Errorf("no retries expected, requests = %d", len(push.requests()))
			}
		})
	}
}

// AC-S14-5: a provider without a key source (no C7 client) skips direct devices; proxy devices still sent.
func TestDirectSendWithoutKeySource(t *testing.T) {
	push, proxy := newFakeProxy(t, http.StatusCreated), newFakeProxy(t, http.StatusCreated)
	keys, br := newVAPID(t), newBrowser(t)
	direct := directDevice(br.token(t, push.URL+"/p"), "app", keys)

	if err := NewProvider(logger(&bytes.Buffer{})).Send(context.Background(), request(direct, device(proxy.URL, "tok"))); err != nil {
		t.Fatalf("send: %v", err)
	}

	if len(push.requests()) != 0 {
		t.Fatal("direct push must be skipped without a key source")
	}

	if len(proxy.requests()) != 1 {
		t.Fatalf("proxy requests = %d, want 1", len(proxy.requests()))
	}
}
