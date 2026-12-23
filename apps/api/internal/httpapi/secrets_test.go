package httpapi

// Audit #6: the plain: fallback is development-only.

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/omeluvo-zone/api/internal/config"
)

func TestPlainSecretFallbackDevOnly(t *testing.T) {
	dev, _ := phase5Server(t, nil) // no key, not production
	enc, err := dev.encryptSecret("s3cr3t-value")
	if err != nil || !strings.HasPrefix(enc, "plain:") {
		t.Fatalf("dev encrypt without key: %q, %v", enc, err)
	}
	if got, err := dev.decryptSecret(enc); err != nil || got != "s3cr3t-value" {
		t.Fatalf("dev decrypt plain:: %q, %v", got, err)
	}

	// Production without a key: encrypting is an error and produces no
	// plain: value; decrypting an existing plain: value is an error.
	prod, _ := phase5Server(t, func(cfg *config.Config) { cfg.AppEnv = "production" })
	if enc, err := prod.encryptSecret("s3cr3t-value"); err == nil || enc != "" {
		t.Fatalf("prod encrypt without key: %q, %v — want error, no value", enc, err)
	}
	plainStored := "plain:" + base64.StdEncoding.EncodeToString([]byte("s3cr3t-value"))
	if got, err := prod.decryptSecret(plainStored); err == nil || got != "" {
		t.Fatalf("prod decrypt plain:: %q, %v — want error", got, err)
	}
	if _, err := prod.encryptSecretsMap(map[string]string{"k": "v"}); err == nil {
		t.Fatal("prod encryptSecretsMap without key accepted")
	}

	// Production with a key round-trips through enc:v1: as before.
	prodKey, _ := phase5Server(t, func(cfg *config.Config) {
		cfg.AppEnv = "production"
		cfg.SecretEncryptionKey = "0123456789abcdef0123456789abcdef"
	})
	enc, err = prodKey.encryptSecret("s3cr3t-value")
	if err != nil || !strings.HasPrefix(enc, "enc:v1:") {
		t.Fatalf("prod encrypt with key: %q, %v", enc, err)
	}
	if got, err := prodKey.decryptSecret(enc); err != nil || got != "s3cr3t-value" {
		t.Fatalf("prod decrypt enc:v1:: %q, %v", got, err)
	}
	// Empty stays empty in every mode.
	if enc, err := prod.encryptSecret(""); err != nil || enc != "" {
		t.Fatalf("empty secret: %q, %v", enc, err)
	}
}
