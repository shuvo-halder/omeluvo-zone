// Package auth provides password hashing (PBKDF2-HMAC-SHA256 implemented
// with the standard library only), opaque token generation, token hashing,
// and random ID generation.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

const (
	// PasswordIterations is the PBKDF2 iteration count for new hashes.
	PasswordIterations = 210_000

	passwordSaltBytes = 16
	passwordKeyBytes  = 32
	tokenBytes        = 32
)

// HashPassword returns an encoded PBKDF2-HMAC-SHA256 hash:
//
//	pbkdf2-sha256$<iterations>$<base64 salt>$<base64 derived key>
func HashPassword(password string) (string, error) {
	salt := make([]byte, passwordSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}
	key := pbkdf2SHA256([]byte(password), salt, PasswordIterations, passwordKeyBytes)
	return strings.Join([]string{
		"pbkdf2-sha256",
		strconv.Itoa(PasswordIterations),
		base64.StdEncoding.EncodeToString(salt),
		base64.StdEncoding.EncodeToString(key),
	}, "$"), nil
}

// DummyPasswordHash is a valid PBKDF2 hash of a throwaway password at
// the current iteration count. Login verifies against it when the
// account does not exist so unknown-email and wrong-password attempts
// take the same time (audit #69; no account-enumeration timing oracle).
const DummyPasswordHash = "pbkdf2-sha256$210000$b21lbHV2by1kdW1teS0xNg==$/1xUTAGTFPTGz8BeS0m8ndPAUD77XPA27G7zu4ixco4="

// VerifyPassword reports whether password matches the encoded hash produced
// by HashPassword. Malformed hashes never verify.
func VerifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations <= 0 {
		return false
	}
	salt, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil || len(salt) == 0 {
		return false
	}
	want, err := base64.StdEncoding.DecodeString(parts[3])
	if err != nil || len(want) == 0 {
		return false
	}
	got := pbkdf2SHA256([]byte(password), salt, iterations, len(want))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// pbkdf2SHA256 is a stdlib-only PBKDF2 (RFC 2898) using HMAC-SHA256 as PRF.
func pbkdf2SHA256(password, salt []byte, iterations, keyLen int) []byte {
	const hashLen = sha256.Size
	numBlocks := (keyLen + hashLen - 1) / hashLen

	var dk []byte
	for block := 1; block <= numBlocks; block++ {
		mac := hmac.New(sha256.New, password)
		mac.Write(salt)
		var blockNum [4]byte
		binary.BigEndian.PutUint32(blockNum[:], uint32(block))
		mac.Write(blockNum[:])
		u := mac.Sum(nil)

		t := make([]byte, len(u))
		copy(t, u)
		for i := 1; i < iterations; i++ {
			mac = hmac.New(sha256.New, password)
			mac.Write(u)
			u = mac.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

// GenerateToken returns a new opaque, URL-safe random token. Only its
// SHA-256 hash (see HashToken) should ever be stored.
func GenerateToken() (string, error) {
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// HashToken returns the hex-encoded SHA-256 hash of a token, suitable for
// storage and lookup.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NewID returns a random UUID-like identifier (version 4 layout).
func NewID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failure is effectively fatal; fall back to a hash of
		// zero bytes would collide, so panic rather than issue duplicate IDs.
		panic(fmt.Sprintf("crypto/rand unavailable: %v", err))
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10xx
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// ValidatePassword enforces the account password policy: 10+ chars, a
// letter and a digit, not the email local part. Returns "" when
// acceptable. Shared by registration, password reset/change and the
// production ADMIN_PASSWORD startup check.
func ValidatePassword(password, email string) string {
	if len(password) < 10 {
		return "Password must be at least 10 characters."
	}
	var hasLetter, hasDigit bool
	for _, r := range password {
		if unicode.IsLetter(r) {
			hasLetter = true
		}
		if unicode.IsDigit(r) {
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		return "Password must contain both letters and numbers."
	}
	if local := strings.SplitN(email, "@", 2)[0]; local != "" &&
		strings.EqualFold(password, local) {
		return "Password must not be your email name."
	}
	return ""
}
