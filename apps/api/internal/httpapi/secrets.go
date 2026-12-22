package httpapi

// Encryption for customer-provided secrets at rest (S3 secret key,
// Telegram bot token). With SECRET_ENCRYPTION_KEY set: AES-256-GCM,
// key = SHA-256(passphrase), stored as "enc:v1:<base64>". Without it:
// "plain:<base64>" — obfuscation only, documented in docs/PHASE3.md;
// production deployments must set the key.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
)

func (s *Server) encryptSecret(plain string) string {
	if plain == "" {
		return ""
	}
	if s.cfg.SecretEncryptionKey == "" {
		return "plain:" + base64.StdEncoding.EncodeToString([]byte(plain))
	}
	key := sha256.Sum256([]byte(s.cfg.SecretEncryptionKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "plain:" + base64.StdEncoding.EncodeToString([]byte(plain))
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "plain:" + base64.StdEncoding.EncodeToString([]byte(plain))
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "plain:" + base64.StdEncoding.EncodeToString([]byte(plain))
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return "enc:v1:" + base64.StdEncoding.EncodeToString(sealed)
}

func (s *Server) decryptSecret(stored string) (string, error) {
	if stored == "" {
		return "", nil
	}
	if strings.HasPrefix(stored, "plain:") {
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
	return stored, nil // legacy plaintext
}
