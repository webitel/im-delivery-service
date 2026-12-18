package crypto

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/webitel/crypto/cryptobox"
	"github.com/webitel/crypto/cryptostore"
)

const keyringEnv = "CRYPTO_CIPHER_KEYRING"

// Decrypter opens a `cbox:` text frame; encrypted is false for a plaintext legacy value.
type Decrypter interface {
	DecryptText(ctx context.Context, text string) (data []byte, encrypted bool, err error)
}

// FromKeyring builds a codec from a CRYPTO_CIPHER_KEYRING value.
func FromKeyring(keyring string) (*cryptostore.Codec, error) {
	if keyring == "" {
		return nil, errors.New("crypto: CRYPTO_CIPHER_KEYRING is empty")
	}

	ring, err := cryptobox.ParseKeyring(keyring)
	if err != nil {
		return nil, fmt.Errorf("crypto: CRYPTO_CIPHER_KEYRING: %w", err)
	}

	return cryptostore.NewCodec(cryptobox.NewBox(nil, ring), nil)
}

// NewDecrypter builds the decrypter from the environment; without a keyring it logs one error and returns nil.
func NewDecrypter(log *slog.Logger) Decrypter {
	codec, err := FromKeyring(os.Getenv(keyringEnv))
	if err != nil {
		log.Error("CRYPTO_DISABLED: web push direct mode is off", slog.Any("error", err))

		return nil
	}

	return codec
}
