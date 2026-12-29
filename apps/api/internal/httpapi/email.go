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
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"strconv"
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

// --- SMTP settings: admin UI (DB) overrides env -----------------------------
//
// The owner can configure SMTP in Admin → Settings; those settings are
// stored as JSON under the "smtp" key in the settings table with the
// password AES-256-GCM encrypted (encryptSecret). Resolution order:
// DB settings (when a host is set) → SMTP_* env config → unconfigured.
// Read per send: settings change rarely and this keeps updates instant
// with no cache invalidation.

const smtpSettingKey = "smtp"

type storedSMTPSettings struct {
	Host        string `json:"host"`
	Port        string `json:"port"`
	User        string `json:"user"`
	From        string `json:"from"`
	PasswordEnc string `json:"password_enc"`
}

// effectiveSMTP is the resolved relay config plus where it came from
// ("db", "env" or "none"). Password is decrypted; a decrypt failure is
// reported so sending fails loudly instead of trying an empty password.
type effectiveSMTP struct {
	Host, Port, User, Password, From, Source string
	PasswordSet                              bool
}

func (s *Server) dbSMTPSettings() (storedSMTPSettings, bool) {
	if s.store == nil {
		return storedSMTPSettings{}, false
	}
	raw, ok := s.store.GetSetting(smtpSettingKey)
	if !ok || strings.TrimSpace(raw) == "" {
		return storedSMTPSettings{}, false
	}
	var v storedSMTPSettings
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		if s.logger != nil {
			s.logger.Printf("smtp settings in DB are unreadable: %v", err)
		}
		return storedSMTPSettings{}, false
	}
	v.Host = strings.TrimSpace(v.Host)
	return v, v.Host != ""
}

func (s *Server) effectiveSMTP() (effectiveSMTP, error) {
	if v, ok := s.dbSMTPSettings(); ok {
		pw, err := s.decryptSecret(v.PasswordEnc)
		if err != nil {
			return effectiveSMTP{Source: "db"}, fmt.Errorf("stored SMTP password cannot be decrypted: %w", err)
		}
		port := strings.TrimSpace(v.Port)
		if port == "" {
			port = "587"
		}
		return effectiveSMTP{
			Host: v.Host, Port: port, User: strings.TrimSpace(v.User),
			Password: pw, From: strings.TrimSpace(v.From), Source: "db",
			PasswordSet: v.PasswordEnc != "",
		}, nil
	}
	if host := strings.TrimSpace(s.cfg.SMTPHost); host != "" {
		port := strings.TrimSpace(s.cfg.SMTPPort)
		if port == "" {
			port = "587"
		}
		return effectiveSMTP{
			Host: host, Port: port, User: strings.TrimSpace(s.cfg.SMTPUser),
			Password: s.cfg.SMTPPassword, From: strings.TrimSpace(s.cfg.SMTPFrom),
			Source: "env", PasswordSet: s.cfg.SMTPPassword != "",
		}, nil
	}
	return effectiveSMTP{Source: "none"}, nil
}

// smtpConfigured reports whether any relay (DB or env) is set. Callers
// use it for dev-log fallbacks instead of checking cfg.SMTPHost, so
// admin-UI settings count everywhere.
func (s *Server) smtpConfigured() bool {
	if _, ok := s.dbSMTPSettings(); ok {
		return true
	}
	return strings.TrimSpace(s.cfg.SMTPHost) != ""
}

func smtpFromAddress(cfg effectiveSMTP) string {
	if cfg.From != "" {
		return cfg.From
	}
	if cfg.User != "" && strings.Contains(cfg.User, "@") {
		return cfg.User
	}
	return "no-reply@omeluvo.online"
}

// sendEmail delivers one message via the configured relay (DB settings
// first, then env). Callers check smtpConfigured() first for dev-log
// fallbacks; here an unset host is an error so misconfiguration is
// never silently swallowed.
func (s *Server) sendEmail(to, subject, body string) error {
	cfg, err := s.effectiveSMTP()
	if err != nil {
		return err
	}
	host := cfg.Host
	if host == "" {
		return errors.New("SMTP is not configured (Admin → Settings, or set SMTP_HOST)")
	}
	port := cfg.Port
	from := smtpFromAddress(cfg)
	msg := buildEmailMessage(from, to, subject, body, time.Now())
	addr := net.JoinHostPort(host, port)
	tlsCfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}

	dialer := &net.Dialer{Timeout: smtpTimeout}
	var conn net.Conn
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
	if cfg.User != "" {
		if !encrypted && !isLoopbackHost(host) {
			return errors.New("smtp server does not offer STARTTLS; refusing to send credentials in cleartext")
		}
		auth := smtp.PlainAuth("", cfg.User, cfg.Password, host)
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
	if !s.smtpConfigured() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"ok": false, "smtp_configured": false,
			"error": "SMTP is not configured. Add it in Admin → Settings → Email (SMTP), or set SMTP_HOST/SMTP_PORT/SMTP_USER/SMTP_PASSWORD/SMTP_FROM in the server env.",
		})
		return
	}
	body := "This is a test email from Omeluvo Zone.\n\n" +
		"If you received it, SMTP sending works: verification, password " +
		"reset, invite, alert and billing emails will be delivered.\n"
	if err := s.sendEmail(to, "Omeluvo Zone SMTP test", body); err != nil {
		s.audit(admin.ID, "admin.test_email_failed", to)
		s.logger.Printf("admin test email to %s failed: %v", to, err)
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok": false, "smtp_configured": true,
			"error": "SMTP test failed. Check the SMTP settings; details are in the server log.",
		})
		return
	}
	s.audit(admin.ID, "admin.test_email", to)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "smtp_configured": true, "to": to,
	})
}

// --- Admin SMTP settings API -------------------------------------------------
//
// GET    /api/v1/admin/smtp  effective settings (password never returned)
// PUT    /api/v1/admin/smtp  save DB settings (empty password = keep saved)
// DELETE /api/v1/admin/smtp  remove DB settings (fall back to env)

func (s *Server) smtpSettingsView() map[string]any {
	cfg, err := s.effectiveSMTP()
	if err != nil && s.logger != nil {
		s.logger.Printf("smtp settings view: %v", err)
	}
	port, _ := strconv.Atoi(cfg.Port)
	return map[string]any{
		"host": cfg.Host, "port": port, "user": cfg.User,
		"from": cfg.From, "password_set": cfg.PasswordSet,
		"source": cfg.Source, "configured": cfg.Host != "",
	}
}

func (s *Server) handleAdminGetSMTP(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.smtpSettingsView())
}

type smtpSettingsRequest struct {
	Host          string `json:"host"`
	Port          any    `json:"port"` // number or numeric string
	User          string `json:"user"`
	From          string `json:"from"`
	Password      string `json:"password"`
	Clear         bool   `json:"clear"`
	ClearPassword bool   `json:"clear_password"`
}

func parseSMTPPort(v any) (int, bool) {
	switch p := v.(type) {
	case nil:
		return 587, true
	case float64:
		if p == float64(int(p)) && p >= 1 && p <= 65535 {
			return int(p), true
		}
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil && n >= 1 && n <= 65535 {
			return n, true
		}
	}
	return 0, false
}

func (s *Server) handleAdminUpdateSMTP(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req smtpSettingsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Clear {
		s.clearSMTPSettings(w, admin.ID)
		return
	}
	host := strings.TrimSpace(req.Host)
	if host == "" || strings.ContainsAny(host, " \t\r\n/") || strings.Contains(host, "://") {
		writeError(w, http.StatusBadRequest, "invalid_smtp_host",
			"Enter the SMTP host only, e.g. smtp.gmail.com (no scheme, no port).")
		return
	}
	port, ok := parseSMTPPort(req.Port)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_smtp_port", "Port must be between 1 and 65535.")
		return
	}
	user := strings.TrimSpace(req.User)
	from := normalizeEmail(req.From)
	if from != "" && !validEmail(from) {
		writeError(w, http.StatusBadRequest, "invalid_from_email", "From must be a valid email address.")
		return
	}
	if from == "" && validEmail(user) {
		from = user
	}
	existing, _ := s.dbSMTPSettings()
	passwordEnc := existing.PasswordEnc
	switch {
	case req.ClearPassword:
		passwordEnc = ""
	case req.Password == "" && existing.PasswordEnc != "" &&
		(!strings.EqualFold(host, existing.Host) || user != strings.TrimSpace(existing.User)):
		// Audit #80: the stored password belongs to the old
		// host/user pair. Keeping it would send that credential to
		// the new host (or as the new user) on the next mail.
		// Require re-entry instead of silently reusing it.
		passwordEnc = ""
	case req.Password != "":
		enc, err := s.encryptSecret(req.Password)
		if err != nil {
			s.internalError(w, http.StatusInternalServerError, "encrypt_failed", "Could not store the secret. Check the server encryption key configuration.", err)
			return
		}
		passwordEnc = enc
	}
	raw, _ := json.Marshal(storedSMTPSettings{
		Host: host, Port: strconv.Itoa(port), User: user, From: from,
		PasswordEnc: passwordEnc,
	})
	if err := s.store.SetSetting(smtpSettingKey, string(raw)); err != nil {
		writeError(w, http.StatusInternalServerError, "store_failed", "Could not save SMTP settings.")
		return
	}
	s.audit(admin.ID, "admin.smtp_update", host+":"+strconv.Itoa(port))
	writeJSON(w, http.StatusOK, s.smtpSettingsView())
}

func (s *Server) clearSMTPSettings(w http.ResponseWriter, adminID string) {
	if err := s.store.DeleteSetting(smtpSettingKey); err != nil {
		writeError(w, http.StatusInternalServerError, "store_failed", "Could not clear SMTP settings.")
		return
	}
	s.audit(adminID, "admin.smtp_update", "cleared")
	writeJSON(w, http.StatusOK, s.smtpSettingsView())
}

func (s *Server) handleAdminDeleteSMTP(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	s.clearSMTPSettings(w, admin.ID)
}
