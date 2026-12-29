package httpapi

// Encryption for customer-provided secrets at rest (app secrets, TOTP
// secrets, S3 secret keys, Telegram bot tokens). With
// SECRET_ENCRYPTION_KEY set: AES-256-GCM, key = SHA-256(passphrase),
// stored as "enc:v1:<base64>". Without it (development only):
// "plain:<base64>" — obfuscation only.
//
// Production (APP_ENV=production) refuses to start without a strong
// key (config.ValidateProduction, audit #6), and this layer is the
// second line of defence: encrypting without a key, or decrypting a
// "plain:" value, is an error in production — the fallback is
// unreachable there even if startup validation is bypassed. A crypto
// failure never falls back to "plain:" in any environment.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
)

// encryptSecret encrypts one secret for storage. Empty stays empty.
func (s *Server) encryptSecret(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	if s.cfg.SecretEncryptionKey == "" {
		if s.cfg.IsProduction() {
			return "", fmt.Errorf("SECRET_ENCRYPTION_KEY is required in production; refusing to store a secret with plain: obfuscation")
		}
		return "plain:" + base64.StdEncoding.EncodeToString([]byte(plain)), nil
	}
	key := sha256.Sum256([]byte(s.cfg.SecretEncryptionKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", fmt.Errorf("encrypt secret: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("encrypt secret: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("encrypt secret: %w", err)
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return "enc:v1:" + base64.StdEncoding.EncodeToString(sealed), nil
}

func (s *Server) decryptSecret(stored string) (string, error) {
	if stored == "" {
		return "", nil
	}
	if strings.HasPrefix(stored, "plain:") {
		if s.cfg.IsProduction() {
			// Written by a dev instance without a key. Refuse rather
			// than silently trusting obfuscated storage in production;
			// the owner must re-enter the secret (or migrate it with
			// the key set outside production).
			return "", fmt.Errorf("stored secret uses plain: obfuscation, which is not accepted in production; re-enter it in Settings")
		}
		data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, "plain:"))
		return string(data), err
	}
	if strings.HasPrefix(stored, "enc:v1:") {
		if s.cfg.SecretEncryptionKey == "" {
			return "", fmt.Errorf("SECRET_ENCRYPTION_KEY required to decrypt stored secret")
		}
		data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, "enc:v1:"))
		if err != nil {
			return "", err
		}
		key := sha256.Sum256([]byte(s.cfg.SecretEncryptionKey))
		block, err := aes.NewCipher(key[:])
		if err != nil {
			return "", err
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return "", err
		}
		if len(data) < gcm.NonceSize() {
			return "", fmt.Errorf("stored secret too short")
		}
		plain, err := gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], nil)
		return string(plain), err
	}
	// Legacy plaintext (pre-Phase 5, no prefix). The startup sweep
	// (MigratePlaintextSecrets) re-encrypts these; anything still
	// unprefixed in production was written outside the panel or the
	// sweep could not run — refuse it like plain: (audit #80)
	// instead of silently trusting plaintext at rest.
	if s.cfg.IsProduction() {
		return "", fmt.Errorf("stored secret is legacy plaintext, which is not accepted in production; re-enter it in Settings")
	}
	return stored, nil
}
