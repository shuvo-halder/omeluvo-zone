package httpapi

import (
	"strings"
	"testing"
	"time"
)

func TestBuildEmailMessageHeaders(t *testing.T) {
	msg := string(buildEmailMessage("no-reply@omeluvo.online", "user@example.com",
		"Verify your Omeluvo Zone email", "line one\nline two", time.Unix(1766500000, 0)))
	for _, want := range []string{
		"From: \"Omeluvo Zone\" <no-reply@omeluvo.online>\r\n",
		"To: user@example.com\r\n",
		"Subject: Verify your Omeluvo Zone email\r\n",
		"Date: ",
		"Message-ID: <",
		"@omeluvo.online>\r\n",
		"MIME-Version: 1.0\r\n",
		"Content-Type: text/plain; charset=utf-8\r\n",
		"\r\n\r\nline one\r\nline two\r\n",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message missing %q:\n%s", want, msg)
		}
	}
}

func TestBuildEmailMessageHeaderInjection(t *testing.T) {
	msg := string(buildEmailMessage("no-reply@omeluvo.online\r\nBcc: evil@example.com",
		"user@example.com\r\nBcc: evil@example.com",
		"Hi\r\nBcc: evil@example.com", "body", time.Now()))
	if strings.Contains(msg, "\r\nBcc:") {
		t.Fatalf("header injection not sanitized:\n%s", msg)
	}
	if got := sanitizeHeader("a\r\nb\x00c"); got != "abc" {
		t.Fatalf("sanitizeHeader = %q", got)
	}
}

func TestSMTPModeForPort(t *testing.T) {
	if smtpModeForPort("465") != smtpImplicitTLS {
		t.Fatal("465 must be implicit TLS")
	}
	for _, p := range []string{"587", "25", "2525", ""} {
		if smtpModeForPort(p) != smtpStartTLS {
			t.Fatalf("port %q must be STARTTLS", p)
		}
	}
	if !isLoopbackHost("localhost") || !isLoopbackHost("127.0.0.1") || isLoopbackHost("smtp.example.com") {
		t.Fatal("loopback detection wrong")
	}
}

func TestSendEmailUnconfigured(t *testing.T) {
	s := &Server{}
	if err := s.sendEmail("user@example.com", "x", "y"); err == nil {
		t.Fatal("unset SMTP_HOST must error, not silently succeed")
	}
}

func TestAdminTestEmailGatesAndHealthz(t *testing.T) {
	_, st, h := phase4Server(t) // SMTP unset in test config
	userToken, _ := registerUser(t, h, "plain@example.com")
	code, _ := doJSON(t, h, "POST", "/api/v1/admin/test-email", userToken,
		map[string]any{"to": "x@example.com"})
	if code != 403 {
		t.Fatalf("non-admin test-email: %d, want 403", code)
	}
	code, _ = doJSON(t, h, "POST", "/api/v1/admin/test-email", "",
		map[string]any{"to": "x@example.com"})
	if code != 401 {
		t.Fatalf("anon test-email: %d, want 401", code)
	}
	makeAdmin(t, st, "boss@example.com")
	adminTok := login(t, h, "boss@example.com")
	code, body := doJSON(t, h, "POST", "/api/v1/admin/test-email", adminTok,
		map[string]any{"to": "x@example.com"})
	if code != 503 || body["smtp_configured"] != false || body["ok"] != false {
		t.Fatalf("admin test-email SMTP unset: %d %v", code, body)
	}
	code, body = doJSON(t, h, "GET", "/healthz", "", nil)
	if code != 200 || body["smtp_configured"] != false {
		t.Fatalf("healthz smtp_configured: %d %v", code, body)
	}
}
