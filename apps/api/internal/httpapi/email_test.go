package httpapi

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"net"
	"strconv"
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

// fakeSMTPServer speaks just enough SMTP (AUTH PLAIN, MAIL/RCPT/DATA)
// on loopback and captures the auth payload + message data.
type fakeSMTPServer struct {
	addr string
	auth string
	data string
	done chan struct{}
}

func startFakeSMTP(t *testing.T) *fakeSMTPServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	f := &fakeSMTPServer{addr: ln.Addr().String(), done: make(chan struct{})}
	go func() {
		defer close(f.done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		fmt.Fprintf(conn, "220 fake ESMTP\r\n")
		inData := false
		var data strings.Builder
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if inData {
				if strings.TrimRight(line, "\r\n") == "." {
					inData = false
					f.data = data.String()
					fmt.Fprintf(conn, "250 queued\r\n")
					continue
				}
				data.WriteString(line)
				continue
			}
			upper := strings.ToUpper(line)
			switch {
			case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
				fmt.Fprintf(conn, "250-fake\r\n250 AUTH PLAIN\r\n")
			case strings.HasPrefix(upper, "AUTH PLAIN"):
				f.auth = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "AUTH PLAIN"))
				fmt.Fprintf(conn, "235 ok\r\n")
			case strings.HasPrefix(upper, "MAIL FROM"), strings.HasPrefix(upper, "RCPT TO"):
				fmt.Fprintf(conn, "250 ok\r\n")
			case strings.HasPrefix(upper, "DATA"):
				inData = true
				fmt.Fprintf(conn, "354 go\r\n")
			case strings.HasPrefix(upper, "QUIT"):
				fmt.Fprintf(conn, "221 bye\r\n")
				return
			default:
				fmt.Fprintf(conn, "250 ok\r\n")
			}
		}
	}()
	return f
}

func TestAdminSMTPSettingsLifecycle(t *testing.T) {
	srv, st, h := phase4Server(t)
	srv.cfg.SecretEncryptionKey = "test-encryption-key-for-smtp"
	userToken, _ := registerUser(t, h, "plain2@example.com")
	makeAdmin(t, st, "boss2@example.com")
	adminTok := login(t, h, "boss2@example.com")

	// Authz: non-admin and anon refused on every verb.
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		if code, _ := doJSON(t, h, method, "/api/v1/admin/smtp", userToken, map[string]any{}); code != 403 {
			t.Fatalf("non-admin %s smtp: %d, want 403", method, code)
		}
		if code, _ := doJSON(t, h, method, "/api/v1/admin/smtp", "", map[string]any{}); code != 401 {
			t.Fatalf("anon %s smtp: %d, want 401", method, code)
		}
	}

	// Initially unconfigured.
	code, body := doJSON(t, h, "GET", "/api/v1/admin/smtp", adminTok, nil)
	if code != 200 || body["source"] != "none" || body["password_set"] != false {
		t.Fatalf("initial smtp view: %d %v", code, body)
	}

	// Validation.
	for name, payload := range map[string]map[string]any{
		"bad host": {"host": "https://smtp.gmail.com", "port": 587},
		"bad port": {"host": "smtp.gmail.com", "port": 70000},
		"bad from": {"host": "smtp.gmail.com", "port": 587, "from": "not-an-email"},
	} {
		if code, _ := doJSON(t, h, "PUT", "/api/v1/admin/smtp", adminTok, payload); code != 400 {
			t.Fatalf("%s: %d, want 400", name, code)
		}
	}

	// Save pointing at the fake relay; password must be encrypted at
	// rest and never returned.
	fake := startFakeSMTP(t)
	_, portStr, _ := net.SplitHostPort(fake.addr)
	port, _ := strconv.Atoi(portStr)
	const secret = "gmail-app-password-xyz"
	code, body = doJSON(t, h, "PUT", "/api/v1/admin/smtp", adminTok, map[string]any{
		"host": "127.0.0.1", "port": port, "user": "owner@gmail.com",
		"password": secret, "from": "owner@gmail.com",
	})
	if code != 200 || body["source"] != "db" || body["password_set"] != true || body["host"] != "127.0.0.1" {
		t.Fatalf("put smtp: %d %v", code, body)
	}
	if _, leaked := body["password"]; leaked {
		t.Fatalf("password returned in view: %v", body)
	}
	raw, ok := st.GetSetting(smtpSettingKey)
	if !ok || strings.Contains(raw, secret) || !strings.Contains(raw, "enc:v1:") {
		t.Fatalf("stored setting not encrypted: %q", raw)
	}
	code, body = doJSON(t, h, "GET", "/healthz", "", nil)
	if code != 200 || body["smtp_configured"] != true {
		t.Fatalf("healthz after DB smtp: %d %v", code, body)
	}

	// sendEmail (via admin test-email) uses DB settings + decrypted pw.
	code, body = doJSON(t, h, "POST", "/api/v1/admin/test-email", adminTok,
		map[string]any{"to": "dest@example.com"})
	if code != 200 || body["ok"] != true {
		t.Fatalf("test-email via DB smtp: %d %v", code, body)
	}
	select {
	case <-fake.done:
	case <-time.After(5 * time.Second):
		t.Fatal("fake smtp server did not finish")
	}
	authRaw, err := base64.StdEncoding.DecodeString(fake.auth)
	if err != nil || !strings.Contains(string(authRaw), "owner@gmail.com") ||
		!strings.Contains(string(authRaw), secret) {
		t.Fatalf("auth payload wrong: %q err=%v", authRaw, err)
	}
	if !strings.Contains(fake.data, "Subject: Omeluvo Zone SMTP test") ||
		!strings.Contains(fake.data, "To: dest@example.com") {
		t.Fatalf("message data wrong:\n%s", fake.data)
	}

	// Empty password on re-save keeps the stored one when host/user
	// are unchanged (audit #80 clears it only on host/user change).
	code, body = doJSON(t, h, "PUT", "/api/v1/admin/smtp", adminTok, map[string]any{
		"host": "127.0.0.1", "port": "587", "user": "owner@gmail.com",
		"password": "", "from": "owner@gmail.com",
	})
	if code != 200 || body["password_set"] != true || body["port"] != float64(587) {
		t.Fatalf("re-save keep password: %d %v", code, body)
	}
	if raw2, _ := st.GetSetting(smtpSettingKey); !strings.Contains(raw2, "enc:v1:") {
		t.Fatalf("password lost on empty re-save: %q", raw2)
	}

	// Audit recorded without the secret.
	found := false
	for _, e := range st.AuditEntries() {
		if e.Action == "admin.smtp_update" {
			found = true
			if strings.Contains(e.Detail, secret) {
				t.Fatal("secret leaked into audit detail")
			}
		}
	}
	if !found {
		t.Fatal("admin.smtp_update audit entry missing")
	}

	// Clear falls back to env; with env set, source=env.
	srv.cfg.SMTPHost = "smtp.env.example"
	srv.cfg.SMTPPort = "2525"
	srv.cfg.SMTPUser = "env@example.com"
	srv.cfg.SMTPPassword = "env-secret"
	srv.cfg.SMTPFrom = "env@example.com"
	code, body = doJSON(t, h, "DELETE", "/api/v1/admin/smtp", adminTok, nil)
	if code != 200 || body["source"] != "env" || body["host"] != "smtp.env.example" ||
		body["password_set"] != true {
		t.Fatalf("clear to env: %d %v", code, body)
	}
	// PUT clear flag also works; env removed -> none.
	srv.cfg.SMTPHost = ""
	code, body = doJSON(t, h, "PUT", "/api/v1/admin/smtp", adminTok, map[string]any{
		"host": "smtp.gmail.com", "port": 587, "user": "owner@gmail.com", "password": "x",
	})
	if code != 200 || body["source"] != "db" {
		t.Fatalf("re-put: %d %v", code, body)
	}
	code, body = doJSON(t, h, "PUT", "/api/v1/admin/smtp", adminTok, map[string]any{"clear": true})
	if code != 200 || body["source"] != "none" || body["configured"] != false {
		t.Fatalf("put clear: %d %v", code, body)
	}
}
