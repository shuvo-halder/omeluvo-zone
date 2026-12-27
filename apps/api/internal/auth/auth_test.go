package auth

import (
	"strings"
	"testing"
	"time"
)

func TestHashAndVerifyPassword(t *testing.T) {
	hash, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(hash, "pbkdf2-sha256$210000$") {
		t.Fatalf("unexpected hash format: %q", hash)
	}
	if !VerifyPassword("correct horse battery staple", hash) {
		t.Fatal("correct password did not verify")
	}
	if VerifyPassword("wrong password", hash) {
		t.Fatal("wrong password verified")
	}
	// Same password hashes differently each time (random salt).
	other, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if other == hash {
		t.Fatal("two hashes of same password are identical; salt not random")
	}
}

func TestVerifyPasswordMalformed(t *testing.T) {
	for _, bad := range []string{"", "plaintext", "pbkdf2-sha256$x$y$z", "bcrypt$10$abc$def"} {
		if VerifyPassword("whatever", bad) {
			t.Fatalf("malformed hash %q verified", bad)
		}
	}
}

func TestTokens(t *testing.T) {
	a, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	b, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	if a == "" || a == b {
		t.Fatal("tokens must be non-empty and unique")
	}
	if HashToken(a) == a {
		t.Fatal("token hash must differ from plaintext")
	}
	if HashToken(a) != HashToken(a) {
		t.Fatal("token hash must be deterministic")
	}
	if len(HashToken(a)) != 64 {
		t.Fatalf("sha256 hex hash should be 64 chars, got %d", len(HashToken(a)))
	}
}

func TestNewID(t *testing.T) {
	id := NewID()
	if len(id) != 36 || strings.Count(id, "-") != 4 {
		t.Fatalf("unexpected ID format: %q", id)
	}
	if NewID() == id {
		t.Fatal("IDs must be unique")
	}
}

func TestVerifyTOTPStepAndDummyHash(t *testing.T) {
	secret, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_700_000_000, 0).UTC()
	code, err := TOTPCode(secret, now)
	if err != nil {
		t.Fatal(err)
	}
	step, ok := VerifyTOTPStep(secret, code, now)
	if !ok || step != now.Unix()/30 {
		t.Fatalf("step=%d ok=%v", step, ok)
	}
	// Same code one period later matches the original (older) step,
	// which is what replay claiming rejects.
	step2, ok := VerifyTOTPStep(secret, code, now.Add(30*time.Second))
	if !ok || step2 != step {
		t.Fatalf("skew step=%d ok=%v want %d", step2, ok, step)
	}
	if _, ok := VerifyTOTPStep(secret, "000000", now); ok && code != "000000" {
		t.Fatal("wrong code verified")
	}
	// Dummy hash: valid format at current cost, never matches a guess.
	if VerifyPassword("password123", DummyPasswordHash) {
		t.Fatal("dummy hash matched a real password guess")
	}
	parts := strings.Split(DummyPasswordHash, "$")
	if len(parts) != 4 || parts[1] != "210000" {
		t.Fatalf("dummy hash shape: %q", DummyPasswordHash)
	}
}
