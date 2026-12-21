package crypto_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/webitel/im-delivery-service/internal/crypto"
)

const (
	testKeyring = "correct-horse-battery-staple!"
	childEnv    = "CRYPTO_TEST_CHILD"
)

// A value sealed with the keyring (`cbox:`) opens back to the same text.
func TestFromKeyringRoundTrip(t *testing.T) {
	codec, err := crypto.FromKeyring(testKeyring)
	if err != nil {
		t.Fatalf("FromKeyring: %v", err)
	}

	// Seal like account does: the result carries the `cbox:` prefix.
	text, err := codec.EncryptText(context.Background(), []byte("vapid-private-key"))
	if err != nil || !strings.HasPrefix(text, "cbox:") {
		t.Fatalf("EncryptText = %q, %v", text, err)
	}

	// Open it back: same bytes, reported as encrypted.
	got, encrypted, err := codec.DecryptText(context.Background(), text)
	if err != nil || !encrypted || string(got) != "vapid-private-key" {
		t.Fatalf("DecryptText = %q, %v, %v", got, encrypted, err)
	}
}

// An empty keyring is a configuration error.
func TestFromKeyringEmpty(t *testing.T) {
	if _, err := crypto.FromKeyring(""); err == nil {
		t.Fatal("empty keyring must fail")
	}
}

// AC-S10-2: plaintext values are reported as not encrypted so the caller can reject them.
func TestNewDecrypterPlaintext(t *testing.T) {
	t.Setenv("CRYPTO_CIPHER_KEYRING", testKeyring)

	dec := crypto.NewDecrypter(slog.New(slog.DiscardHandler))
	if dec == nil {
		t.Fatal("decrypter expected with a keyring")
	}

	// A value without `cbox:` is returned as is with encrypted=false; the sender rejects it.
	got, encrypted, err := dec.DecryptText(context.Background(), "legacy")
	if err != nil || encrypted || string(got) != "legacy" {
		t.Fatalf("DecryptText = %q, %v, %v", got, encrypted, err)
	}
}

// AC-S10-5: without a keyring there is no decrypter and exactly one startup error.
// The default keyring is resolved once per process, so the check runs in a fresh child process.
func TestNewDecrypterWithoutKeyring(t *testing.T) {
	if os.Getenv(childEnv) == "" {
		runChild(t, "^TestNewDecrypterWithoutKeyring$")

		return
	}

	buf := &bytes.Buffer{}

	if dec := crypto.NewDecrypter(slog.New(slog.NewJSONHandler(buf, nil))); dec != nil {
		t.Fatalf("decrypter = %v, want nil", dec)
	}

	// Count ERROR records: the missing keyring is reported exactly once.
	errs := 0

	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) == nil && rec["level"] == "ERROR" {
			errs++
		}
	}

	if errs != 1 {
		t.Fatalf("error records = %d, want 1: %s", errs, buf)
	}
}

// runChild reruns one test in a new process with no keyring: no inline value, no key file
// and an empty crypto dir, so the system `.cipher` file is not found either.
func runChild(t *testing.T, pattern string) {
	t.Helper()

	cmd := exec.Command(os.Args[0], "-test.run="+pattern, "-test.v")

	cmd.Env = append(os.Environ(),
		childEnv+"=1",
		"CRYPTO_CIPHER_KEYRING=",
		"CRYPTO_CIPHER_KEYFILE=",
		"CRYPTO_DIR="+t.TempDir(),
	)

	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child test failed: %v\n%s", err, out)
	}
}
