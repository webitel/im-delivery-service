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
	"errors"
	"math/big"
	"net/http"
	"strings"
	"testing"
	"time"

	authv1 "github.com/webitel/im-delivery-service/gen/go/auth/v1"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

const (
	directType = "web"
	subject    = "mailto:push@example.com"
	sealedKey  = "cbox:sealed"
)

var b64 = base64.RawURLEncoding

// fakeDecrypter stands in for the keyring: known `cbox:` values decrypt to a raw key,
// anything else is reported as not encrypted; calls are counted per value.
type fakeDecrypter struct {
	keys  map[string][]byte
	calls map[string]int
	err   error
}

func newDecrypter(keys map[string][]byte) *fakeDecrypter {
	return &fakeDecrypter{keys: keys, calls: map[string]int{}}
}

func (f *fakeDecrypter) DecryptText(_ context.Context, text string) ([]byte, bool, error) {
	f.calls[text]++

	if f.err != nil {
		return nil, false, f.err
	}

	if key, ok := f.keys[text]; ok {
		return key, true, nil
	}

	return []byte(text), false, nil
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

// directDevice is a browser device of app appID; private is the stored private key (`cbox:` or not).
func directDevice(token, appID string, keys vapidKeys, private string) model.Device {
	return model.Device{
		AppID:     appID,
		PushType:  directType,
		PushToken: token,
		Platform:  model.PlatformWeb,
		PushConfig: model.PushConfig{
			VAPIDPublic:  keys.public,
			VAPIDPrivate: private,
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

// AC-S10-1: one encrypted, VAPID-signed POST to the subscription endpoint; the browser can
// decrypt the body back to the same JSON the proxy mode sends.
func TestDirectSendVAPID(t *testing.T) {
	push := newFakeProxy(t, http.StatusCreated)
	keys, br := newVAPID(t), newBrowser(t)
	// The browser is subscribed at the fake push service; the app key is stored sealed.
	endpoint := push.URL + "/wpush/abc"
	req := request(directDevice(br.token(t, endpoint), "app", keys, sealedKey))
	dec := newDecrypter(map[string][]byte{sealedKey: keys.raw})

	if err := NewProvider(logger(&bytes.Buffer{})).WithDecrypter(dec).Send(context.Background(), req); err != nil {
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

// AC-S10-2: the private key is decrypted once per app/key and then served from the cache.
func TestDirectSendDecryptsOncePerKey(t *testing.T) {
	push := newFakeProxy(t, http.StatusCreated)
	first, second, br := newVAPID(t), newVAPID(t), newBrowser(t)
	dec := newDecrypter(map[string][]byte{"cbox:one": first.raw, "cbox:two": second.raw})
	prov := NewProvider(logger(&bytes.Buffer{})).WithDecrypter(dec)
	token := br.token(t, push.URL+"/p")

	// Three sends for app a1 with the same sealed key.
	for range 3 {
		if err := prov.Send(context.Background(), request(directDevice(token, "a1", first, "cbox:one"))); err != nil {
			t.Fatalf("send: %v", err)
		}
	}

	// The key was decrypted once; later sends used the cached signer.
	if dec.calls["cbox:one"] != 1 {
		t.Fatalf("decrypt calls = %d, want 1", dec.calls["cbox:one"])
	}

	// Another app/key is decrypted separately and does not reuse a1's key.
	if err := prov.Send(context.Background(), request(directDevice(token, "a2", second, "cbox:two"))); err != nil {
		t.Fatalf("send: %v", err)
	}

	if dec.calls["cbox:two"] != 1 || len(push.requests()) != 4 {
		t.Fatalf("calls = %v, requests = %d", dec.calls, len(push.requests()))
	}
}

// AC-S10-2: a private key without the `cbox:` frame is an error, not a legacy value.
func TestDirectSendPlaintextKeyRejected(t *testing.T) {
	push, proxy := newFakeProxy(t, http.StatusCreated), newFakeProxy(t, http.StatusCreated)
	buf := &bytes.Buffer{}
	keys, br := newVAPID(t), newBrowser(t)
	// The stored private key is plain base64url, without the `cbox:` frame.
	plain := b64.EncodeToString(keys.raw)
	direct := directDevice(br.token(t, push.URL+"/p"), "app", keys, plain)

	// The same user also has a proxy device; one event goes to both.
	prov := NewProvider(logger(buf)).WithDecrypter(newDecrypter(nil))
	if err := prov.Send(context.Background(), request(direct, device(proxy.URL, "tok"))); err != nil {
		t.Fatalf("send: %v", err)
	}

	// Direct is refused, proxy still delivered, and the reason is logged as an error.
	if len(push.requests()) != 0 {
		t.Fatal("plaintext private key must not be used")
	}

	if len(proxy.requests()) != 1 {
		t.Fatalf("proxy requests = %d, want 1", len(proxy.requests()))
	}

	if !strings.Contains(buf.String(), `"level":"ERROR"`) {
		t.Fatalf("error expected: %s", buf)
	}
}

// AC-S10-3: an app without keys or subject skips direct push with a warning; the user's
// proxy device is still sent.
func TestDirectSendSkipped(t *testing.T) {
	keys := newVAPID(t)

	tests := map[string]func(d *model.Device){
		"no keys":       func(d *model.Device) { d.PushConfig.VAPIDPublic, d.PushConfig.VAPIDPrivate = "", "" },
		"empty subject": func(d *model.Device) { d.PushConfig.VAPIDSubject = "" },
	}

	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			push, proxy := newFakeProxy(t, http.StatusCreated), newFakeProxy(t, http.StatusCreated)
			buf := &bytes.Buffer{}
			br := newBrowser(t)

			// Start from a valid direct device, then remove keys or subject.
			direct := directDevice(br.token(t, push.URL+"/p"), "app", keys, sealedKey)
			mutate(&direct)

			dec := newDecrypter(map[string][]byte{sealedKey: keys.raw})
			prov := NewProvider(logger(buf)).WithDecrypter(dec)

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

			if !strings.Contains(buf.String(), `"level":"WARN"`) {
				t.Fatalf("warning expected: %s", buf)
			}
		})
	}
}

// AC-S10-3: a keyring failure logs an error and skips direct push; proxy devices are unaffected.
func TestDirectSendDecryptFailure(t *testing.T) {
	push, proxy := newFakeProxy(t, http.StatusCreated), newFakeProxy(t, http.StatusCreated)
	buf := &bytes.Buffer{}
	keys, br := newVAPID(t), newBrowser(t)

	// The keyring cannot open the sealed key.
	dec := newDecrypter(nil)
	dec.err = errors.New("bad keyring")

	direct := directDevice(br.token(t, push.URL+"/p"), "app", keys, sealedKey)
	_ = NewProvider(logger(buf)).WithDecrypter(dec).Send(context.Background(), request(direct, device(proxy.URL, "tok")))

	// No direct request, proxy device still sent, error logged.
	if len(push.requests()) != 0 {
		t.Fatal("no request expected on decryption failure")
	}

	if len(proxy.requests()) != 1 {
		t.Fatalf("proxy requests = %d, want 1", len(proxy.requests()))
	}

	if !strings.Contains(buf.String(), `"level":"ERROR"`) {
		t.Fatalf("error expected: %s", buf)
	}
}

// AC-S10-4: push services answer 201 Created on success.
func TestDirectSendCreatedIsSuccess(t *testing.T) {
	push := newFakeProxy(t, http.StatusCreated)
	keys, br := newVAPID(t), newBrowser(t)
	dev := directDevice(br.token(t, push.URL+"/p"), "app", keys, sealedKey)
	dec := newDecrypter(map[string][]byte{sealedKey: keys.raw})

	if err := NewProvider(logger(&bytes.Buffer{})).WithDecrypter(dec).Send(context.Background(), request(dev)); err != nil {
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
			dev := directDevice(br.token(t, push.URL+"/p"), "app", keys, sealedKey)
			dec := newDecrypter(map[string][]byte{sealedKey: keys.raw})

			// The fake push service answers with tt.code.
			if err := NewProvider(logger(buf)).WithDecrypter(dec).Send(context.Background(), request(dev)); err == nil {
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

// AC-S10-5 (provider side): without a decrypter direct devices are skipped, proxy devices still sent.
func TestDirectSendWithoutDecrypter(t *testing.T) {
	push, proxy := newFakeProxy(t, http.StatusCreated), newFakeProxy(t, http.StatusCreated)
	keys, br := newVAPID(t), newBrowser(t)
	direct := directDevice(br.token(t, push.URL+"/p"), "app", keys, sealedKey)

	// No WithDecrypter: delivery started without a keyring (D6).
	if err := NewProvider(logger(&bytes.Buffer{})).Send(context.Background(), request(direct, device(proxy.URL, "tok"))); err != nil {
		t.Fatalf("send: %v", err)
	}

	if len(push.requests()) != 0 {
		t.Fatal("direct push must be skipped without a keyring")
	}

	if len(proxy.requests()) != 1 {
		t.Fatalf("proxy requests = %d, want 1", len(proxy.requests()))
	}
}
