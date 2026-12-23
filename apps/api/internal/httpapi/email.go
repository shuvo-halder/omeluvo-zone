package httpapi

// Outbound email (SMTP): verification, password reset, team invites,
// alerts, billing reminders, admin test mail.
//
// Production rules:
//   - Port 465 = implicit TLS from the first byte.
//   - Any other port = STARTTLS upgrade when the server offers it.
//   - Credentials are only ever sent over TLS, except to a loopback
//     relay (local dev / sidecar). If a remote server does not offer
//     STARTTLS and credentials are configured, sending fails instead
//     of leaking the password in cleartext.
//   - 15s dial + connection deadline so a hung relay cannot stall
//     request handlers or the scheduler.

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
)

const smtpTimeout = 15 * time.Second

// smtpTLSMode selects the transport security for a relay.
type smtpTLSMode int

const (
	smtpImplicitTLS smtpTLSMode = iota // port 465: TLS immediately
	smtpStartTLS                       // port 587/25: upgrade via STARTTLS
)

func smtpModeForPort(port string) smtpTLSMode {
	if strings.TrimSpace(port) == "465" {
		return smtpImplicitTLS
	}
	return smtpStartTLS
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// sanitizeHeader strips CR/LF (and other control chars) so user input
// can never inject extra headers.
func sanitizeHeader(v string) string {
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || (r < 0x20 && r != '\t') || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(v))
}

// buildEmailMessage renders a text/plain UTF-8 message with proper
// MIME headers. from is the envelope/header address; the display name
// is always "Omeluvo Zone".
func buildEmailMessage(from, to, subject, body string, now time.Time) []byte {
	from = sanitizeHeader(from)
	to = sanitizeHeader(to)
	subject = sanitizeHeader(subject)
	domain := "omeluvo.online"
	if at := strings.LastIndex(from, "@"); at >= 0 && at+1 < len(from) {
		domain = from[at+1:]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\n", (&mail.Address{Name: "Omeluvo Zone", Address: from}).String())
	fmt.Fprintf(&b, "To: %s\r\n", to)
	fmt.Fprintf(&b, "Subject: %s\r\n", subject)
	fmt.Fprintf(&b, "Date: %s\r\n", now.UTC().Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Message-ID: <%s@%s>\r\n", auth.NewID(), domain)
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("\r\n")
	// Normalize body line endings to CRLF for SMTP DATA.
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\n", "\r\n")
	b.WriteString(body)
	if !strings.HasSuffix(body, "\r\n") {
		b.WriteString("\r\n")
	}
	return []byte(b.String())
}

func (s *Server) smtpFrom() string {
	if s.cfg.SMTPFrom != "" {
		return s.cfg.SMTPFrom
	}
	if s.cfg.SMTPUser != "" && strings.Contains(s.cfg.SMTPUser, "@") {
		return s.cfg.SMTPUser
	}
	return "no-reply@omeluvo.online"
}

// sendEmail delivers one message via the configured relay. Callers
// check cfg.SMTPHost first for dev-log fallbacks; here an unset host
// is an error so misconfiguration is never silently swallowed.
func (s *Server) sendEmail(to, subject, body string) error {
	host := strings.TrimSpace(s.cfg.SMTPHost)
	if host == "" {
		return errors.New("SMTP is not configured (set SMTP_HOST)")
	}
	port := strings.TrimSpace(s.cfg.SMTPPort)
	if port == "" {
		port = "587"
	}
	from := s.smtpFrom()
	msg := buildEmailMessage(from, to, subject, body, time.Now())
	addr := net.JoinHostPort(host, port)
	tlsCfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}

	dialer := &net.Dialer{Timeout: smtpTimeout}
	var conn net.Conn
	var err error
	if smtpModeForPort(port) == smtpImplicitTLS {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("smtp dial %s: %w", addr, err)
	}
	_ = conn.SetDeadline(time.Now().Add(smtpTimeout))
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("smtp greeting: %w", err)
	}
	defer client.Close()

	encrypted := smtpModeForPort(port) == smtpImplicitTLS
	if !encrypted {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsCfg); err != nil {
				return fmt.Errorf("smtp starttls: %w", err)
			}
			encrypted = true
		}
	}
	if s.cfg.SMTPUser != "" {
		if !encrypted && !isLoopbackHost(host) {
			return errors.New("smtp server does not offer STARTTLS; refusing to send credentials in cleartext")
		}
		auth := smtp.PlainAuth("", s.cfg.SMTPUser, s.cfg.SMTPPassword, host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth: %w", err)
		}
	}
	if err := client.Mail(from); err != nil {
		return fmt.Errorf("smtp mail from: %w", err)
	}
	if err := client.Rcpt(sanitizeHeader(to)); err != nil {
		return fmt.Errorf("smtp rcpt: %w", err)
	}
	wc, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp data: %w", err)
	}
	if _, err := wc.Write(msg); err != nil {
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := wc.Close(); err != nil {
		return fmt.Errorf("smtp send: %w", err)
	}
	return client.Quit()
}

// handleAdminTestEmail sends one test message so the owner can verify
// SMTP credentials/DNS right after configuring them. Admin only,
// audited, rate-limited with the auth bucket (see ratelimit.go).
func (s *Server) handleAdminTestEmail(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		To string `json:"to"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	to := normalizeEmail(req.To)
	if to == "" {
		to = admin.Email
	}
	if !validEmail(to) {
		writeError(w, http.StatusBadRequest, "invalid_email", "Enter a valid recipient email address.")
		return
	}
	if s.cfg.SMTPHost == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"ok": false, "smtp_configured": false,
			"error": "SMTP is not configured. Set SMTP_HOST, SMTP_PORT, SMTP_USER, SMTP_PASSWORD and SMTP_FROM, then restart the API.",
		})
		return
	}
	body := "This is a test email from Omeluvo Zone.\n\n" +
		"If you received it, SMTP sending works: verification, password " +
		"reset, invite, alert and billing emails will be delivered.\n"
	if err := s.sendEmail(to, "Omeluvo Zone SMTP test", body); err != nil {
		s.audit(admin.ID, "admin.test_email_failed", to)
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok": false, "smtp_configured": true, "error": err.Error(),
		})
		return
	}
	s.audit(admin.ID, "admin.test_email", to)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "smtp_configured": true, "to": to,
	})
}
