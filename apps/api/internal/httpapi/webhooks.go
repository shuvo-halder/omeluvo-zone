package httpapi

// Outbound webhooks: user endpoints receive signed JSON events
// (X-Omeluvo-Signature: sha256=<hmac-sha256(body, secret)>).
// SSRF-guarded: https only (http allowed for loopback dev endpoints),
// every resolved IP must be public, redirects are not followed, and
// the dialer re-checks resolved IPs at connect time (DNS rebinding).
// Failures retry with backoff 1m/5m/30m, max 5 attempts.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

// WebhookEvents is the subscribable event catalogue.
var WebhookEvents = []string{
	"app.created", "app.deleted", "app.online", "app.offline",
	"node.online", "node.offline",
	"backup.completed", "backup.failed",
	"payment.succeeded", "subscription.changed",
}

const maxWebhooksPerUser = 10
const maxDeliveryAttempts = 5

// deliveryLease bounds one claimed attempt: the client timeout is
// 10s and DNS is capped at 3s, so 2m is generous; after it another
// tick may reclaim a delivery whose worker died (audit #79).
const deliveryLease = 2 * time.Minute

// webhookLookupIP resolves with a hard timeout so a hung resolver
// cannot stall validation/delivery (audit #79). Stubbed in tests.
var webhookLookupIP = func(host string) ([]net.IP, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

// interfaceIPs lists this host's own interface addresses; webhook
// targets resolving to one of them are the panel host itself, even
// when the address is public (audit #79 SSRF). Stubbed in tests.
var interfaceIPs = func() []net.IP {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	out := []net.IP{}
	for _, a := range addrs {
		switch v := a.(type) {
		case *net.IPNet:
			out = append(out, v.IP)
		case *net.IPAddr:
			out = append(out, v.IP)
		}
	}
	return out
}

func isLocalInterfaceIP(ip net.IP) bool {
	for _, local := range interfaceIPs() {
		if local.Equal(ip) {
			return true
		}
	}
	return false
}

// webhookPortAllowed: https webhooks may only target 443/8443, so a
// stored URL cannot be used to probe arbitrary services on a public
// host (audit #79). Dev loopback http keeps any port.
func webhookPortAllowed(port string) bool {
	return port == "" || port == "443" || port == "8443"
}

var deliveryBackoff = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 30 * time.Minute}

// webhookClient builds the delivery client. Loopback targets are
// allowed only outside production (#57: explicit dev env); in
// production the dialer rejects loopback/private at connect time too,
// so a stored dev webhook cannot SSRF the panel after go-live.
func (s *Server) webhookClient() *http.Client {
	allowLoopback := !s.cfg.IsProduction()
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				// Re-check the port at dial time too: a URL stored
				// before the allowlist (or in dev) must not reach an
				// arbitrary port in production.
				if _, port, err := net.SplitHostPort(addr); err == nil &&
					!allowLoopback && !webhookPortAllowed(port) {
					return nil, fmt.Errorf("webhook port %s is not allowed", port)
				}
				return dialGuardedEx(ctx, network, addr, allowLoopback, !allowLoopback)
			},
			TLSHandshakeTimeout: 5 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse // never follow into private space
		},
	}
}

// validateWebhookURL enforces https and public IPs. http loopback is
// a dev convenience only: allowLoopback must be false in production
// (#57), where loopback/private targets are SSRF into the panel host.
func validateWebhookURL(raw string, allowLoopback bool) (string, string) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", "Webhook URL must be a valid https URL."
	}
	host := u.Hostname()
	if u.Scheme == "http" {
		if !allowLoopback || !isLoopbackHost(host) {
			return "", "Webhook URL must use https."
		}
		return raw, ""
	}
	if u.Scheme != "https" {
		return "", "Webhook URL must use https."
	}
	if u.User != nil {
		return "", "Webhook URL must not contain credentials."
	}
	if !webhookPortAllowed(u.Port()) {
		return "", "Webhook URL port must be 443 or 8443."
	}
	if isLoopbackHost(host) || strings.HasSuffix(strings.ToLower(host), ".local") ||
		strings.HasSuffix(strings.ToLower(host), ".internal") {
		return "", "Webhook host must be a public host."
	}
	if ip := net.ParseIP(host); ip != nil {
		if !isPublicIP(ip) || isLocalInterfaceIP(ip) {
			return "", "Webhook host must be a public IP address."
		}
	} else {
		ips, err := webhookLookupIP(host)
		if err != nil || len(ips) == 0 {
			return "", "Webhook host does not resolve."
		}
		for _, ip := range ips {
			if !isPublicIP(ip) || isLocalInterfaceIP(ip) {
				return "", "Webhook host resolves to a non-public address."
			}
		}
	}
	return raw, ""
}

// validateWebhookTarget is validateWebhookURL plus, in production,
// refusal to target the panel's own public host (by name or by
// resolved-IP overlap) — the panel must never POST to itself
// (audit #79). Dev loopback panels are exempt so local test
// endpoints keep working.
func (s *Server) validateWebhookTarget(raw string) (string, string) {
	out, msg := validateWebhookURL(raw, !s.cfg.IsProduction())
	if msg != "" || !s.cfg.IsProduction() {
		return out, msg
	}
	u, err := url.Parse(out)
	if err != nil {
		return "", "Webhook URL must be a valid https URL."
	}
	host := strings.ToLower(u.Hostname())
	targetIPs := resolveHostIPs(host)
	for _, base := range []string{s.cfg.PanelPublicURL, s.cfg.APIPublicURL} {
		bu, err := url.Parse(base)
		if err != nil || bu.Host == "" {
			continue
		}
		panelHost := strings.ToLower(bu.Hostname())
		if host == panelHost {
			return "", "Webhook URL must not point at the panel itself."
		}
		for _, pip := range resolveHostIPs(panelHost) {
			for _, tip := range targetIPs {
				if pip.Equal(tip) {
					return "", "Webhook URL must not point at the panel itself."
				}
			}
		}
	}
	return out, ""
}

// resolveHostIPs returns literal or resolved IPs, nil on failure
// (callers treat unknown as no-overlap; the name check still ran).
func resolveHostIPs(host string) []net.IP {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}
	}
	ips, err := webhookLookupIP(host)
	if err != nil {
		return nil
	}
	return ips
}

// guardedDialContext resolves the host, rejects non-public answers
// (loopback allowed only when the target itself is loopback), and
// dials a checked IP directly so DNS cannot rebind between check
// and connect.
// strictGuardedDialContext is guardedDialContext with loopback allowed
// only when allowLoopback (non-production dev mirrors).
func strictGuardedDialContext(allowLoopback bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return dialGuarded(ctx, network, addr, allowLoopback)
	}
}

func dialGuarded(ctx context.Context, network, addr string, allowLoopback bool) (net.Conn, error) {
	return dialGuardedEx(ctx, network, addr, allowLoopback, false)
}

// dialGuardedEx additionally rejects this host's own interface IPs
// when rejectLocal (webhook delivery in production, audit #79);
// the shared agent-update dialer keeps its previous semantics.
func dialGuardedEx(ctx context.Context, network, addr string, allowLoopback, rejectLocal bool) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	if ip := net.ParseIP(host); ip != nil {
		if !isPublicIP(ip) && !(allowLoopback && ip.IsLoopback()) {
			return nil, fmt.Errorf("target %s is not public", host)
		}
		if rejectLocal && isLocalInterfaceIP(ip) {
			return nil, fmt.Errorf("target %s is a local interface address", host)
		}
		return dialer.DialContext(ctx, network, addr)
	}
	if allowLoopback && strings.EqualFold(host, "localhost") {
		return dialer.DialContext(ctx, network, addr)
	}
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("host %s does not resolve", host)
	}
	for _, ip := range ips {
		if !isPublicIP(ip) || (rejectLocal && isLocalInterfaceIP(ip)) {
			return nil, fmt.Errorf("host %s resolves to a non-public address", host)
		}
	}
	var lastErr error
	for _, ip := range ips {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func signWebhookBody(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func generateWebhookSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "whsec_" + base64.RawURLEncoding.EncodeToString(b), nil
}

func webhookJSON(v store.Webhook) map[string]any {
	return map[string]any{
		"id": v.ID, "url": v.URL, "events": v.Events, "enabled": v.Enabled,
		"created_at": v.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func deliveryJSON(d store.WebhookDelivery) map[string]any {
	out := map[string]any{
		"id": d.ID, "webhook_id": d.WebhookID, "event": d.Event,
		"status": d.Status, "response_code": d.ResponseCode,
		"attempts": d.Attempts, "error": d.Error,
		"created_at": d.CreatedAt.UTC().Format(time.RFC3339),
	}
	if d.NextRetryAt != nil {
		out["next_retry_at"] = d.NextRetryAt.UTC().Format(time.RFC3339)
	}
	return out
}

func validEvents(events []string) ([]string, string) {
	if len(events) == 0 {
		return nil, "Select at least one event."
	}
	seen := map[string]bool{}
	out := []string{}
	for _, e := range events {
		e = strings.TrimSpace(e)
		if !containsString(WebhookEvents, e) {
			return nil, "Unknown event: " + e
		}
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	return out, ""
}

type webhookRequest struct {
	URL     string   `json:"url"`
	Events  []string `json:"events"`
	Enabled *bool    `json:"enabled"`
}

func (s *Server) handleCreateWebhook(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req webhookRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	rawURL, msg := s.validateWebhookTarget(req.URL)
	if msg != "" {
		writeError(w, http.StatusBadRequest, "validation_error", msg)
		return
	}
	events, msg := validEvents(req.Events)
	if msg != "" {
		writeError(w, http.StatusBadRequest, "validation_error", msg)
		return
	}
	if len(s.store.ListWebhooksByUser(user.ID)) >= maxWebhooksPerUser {
		writeError(w, http.StatusForbidden, "plan_limit_exceeded", "You already have 10 webhooks. Delete one first.")
		return
	}
	secret, err := generateWebhookSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create webhook.")
		return
	}
	enc, err := s.encryptSecret(secret)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create webhook.")
		return
	}
	now := time.Now().UTC()
	v := store.Webhook{
		ID: auth.NewID(), UserID: user.ID, URL: rawURL, SecretEnc: enc,
		Events: events, Enabled: true, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.store.CreateWebhook(v); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create webhook.")
		return
	}
	s.audit(user.ID, "webhook.create", v.ID+" "+rawURL)
	out := webhookJSON(v)
	out["secret"] = secret // shown once
	writeJSON(w, http.StatusCreated, map[string]any{"webhook": out})
}

func (s *Server) handleListWebhooks(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	out := []map[string]any{}
	for _, v := range s.store.ListWebhooksByUser(user.ID) {
		out = append(out, webhookJSON(v))
	}
	writeJSON(w, http.StatusOK, map[string]any{"webhooks": out, "events": WebhookEvents})
}

func (s *Server) ownedWebhook(w http.ResponseWriter, r *http.Request) (store.User, store.Webhook, bool) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return store.User{}, store.Webhook{}, false
	}
	v, found := s.store.WebhookByID(r.PathValue("id"))
	if !found || v.UserID != user.ID {
		writeError(w, http.StatusNotFound, "not_found", "Webhook not found.")
		return store.User{}, store.Webhook{}, false
	}
	return user, v, true
}

func (s *Server) handleUpdateWebhook(w http.ResponseWriter, r *http.Request) {
	user, v, ok := s.ownedWebhook(w, r)
	if !ok {
		return
	}
	var req webhookRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.URL) != "" {
		rawURL, msg := s.validateWebhookTarget(req.URL)
		if msg != "" {
			writeError(w, http.StatusBadRequest, "validation_error", msg)
			return
		}
		v.URL = rawURL
	}
	if req.Events != nil {
		events, msg := validEvents(req.Events)
		if msg != "" {
			writeError(w, http.StatusBadRequest, "validation_error", msg)
			return
		}
		v.Events = events
	}
	if req.Enabled != nil {
		v.Enabled = *req.Enabled
	}
	v.UpdatedAt = time.Now().UTC()
	if err := s.store.UpdateWebhook(v); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not update webhook.")
		return
	}
	s.audit(user.ID, "webhook.update", v.ID)
	writeJSON(w, http.StatusOK, map[string]any{"webhook": webhookJSON(v)})
}

func (s *Server) handleDeleteWebhook(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !s.store.DeleteWebhook(user.ID, id) {
		writeError(w, http.StatusNotFound, "not_found", "Webhook not found.")
		return
	}
	s.audit(user.ID, "webhook.delete", id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleRotateWebhookSecret(w http.ResponseWriter, r *http.Request) {
	user, v, ok := s.ownedWebhook(w, r)
	if !ok {
		return
	}
	secret, err := generateWebhookSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not rotate secret.")
		return
	}
	enc, err := s.encryptSecret(secret)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not rotate secret.")
		return
	}
	v.SecretEnc = enc
	v.UpdatedAt = time.Now().UTC()
	if err := s.store.UpdateWebhook(v); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not rotate secret.")
		return
	}
	s.audit(user.ID, "webhook.rotate_secret", v.ID)
	out := webhookJSON(v)
	out["secret"] = secret // shown once
	writeJSON(w, http.StatusOK, map[string]any{"webhook": out})
}

func (s *Server) handleListWebhookDeliveries(w http.ResponseWriter, r *http.Request) {
	_, v, ok := s.ownedWebhook(w, r)
	if !ok {
		return
	}
	out := []map[string]any{}
	for _, d := range s.store.ListWebhookDeliveries(v.ID, 50) {
		out = append(out, deliveryJSON(d))
	}
	writeJSON(w, http.StatusOK, map[string]any{"deliveries": out})
}

func (s *Server) handleTestWebhook(w http.ResponseWriter, r *http.Request) {
	user, v, ok := s.ownedWebhook(w, r)
	if !ok {
		return
	}
	d := s.queueDelivery(v, "ping", map[string]any{
		"message": "Test event from Omeluvo Zone", "webhook_id": v.ID,
	})
	s.deliverWebhook(d)
	s.audit(user.ID, "webhook.test", v.ID)
	// Re-read for the post-attempt state.
	for _, got := range s.store.ListWebhookDeliveries(v.ID, 1) {
		writeJSON(w, http.StatusOK, map[string]any{"delivery": deliveryJSON(got)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"delivery": deliveryJSON(d)})
}

// --- emission + delivery ----------------------------------------------------

// emitWebhook queues deliveries for every enabled webhook of userID
// subscribed to event, and attempts the first delivery immediately in
// the background. Safe to call from any handler/background path.
func (s *Server) emitWebhook(userID, event string, data map[string]any) {
	if userID == "" {
		return
	}
	for _, v := range s.store.ListWebhooksByUser(userID) {
		if !v.Enabled || !containsString(v.Events, event) {
			continue
		}
		d := s.queueDelivery(v, event, data)
		s.goRecover("webhook-delivery", func() { s.deliverWebhook(d) })
	}
}

func (s *Server) queueDelivery(v store.Webhook, event string, data map[string]any) store.WebhookDelivery {
	now := time.Now().UTC()
	body, _ := json.Marshal(map[string]any{
		"event": event, "created_at": now.Format(time.RFC3339), "data": data,
	})
	d := store.WebhookDelivery{
		ID: auth.NewID(), WebhookID: v.ID, Event: event, Payload: string(body),
		Status: store.DeliveryPending, NextRetryAt: &now,
		CreatedAt: now, UpdatedAt: now,
	}
	_ = s.store.CreateWebhookDelivery(d)
	return d
}

// deliverWebhook performs one attempt if this goroutine wins the
// atomic claim; a racing first attempt / retry tick loses and
// returns without sending (audit #79).
func (s *Server) deliverWebhook(d store.WebhookDelivery) {
	s.deliverWebhookAt(d, time.Now().UTC())
}

func (s *Server) deliverWebhookAt(d store.WebhookDelivery, now time.Time) {
	lease := now.Add(deliveryLease)
	claimed, ok := s.store.ClaimWebhookDelivery(d.ID, now, lease)
	if !ok {
		return // not due, or another worker claimed it
	}
	d = claimed // attempts already incremented by the claim
	d.UpdatedAt = now
	fail := func(code int, msg string) {
		d.ResponseCode = code
		d.Error = msg
		if d.Attempts >= maxDeliveryAttempts {
			d.Status = store.DeliveryFailed
			d.NextRetryAt = nil
		} else {
			d.Status = store.DeliveryRetrying
			next := now.Add(deliveryBackoff[min(d.Attempts-1, len(deliveryBackoff)-1)])
			d.NextRetryAt = &next
		}
		_ = s.store.FinishWebhookDelivery(d, lease)
	}
	v, ok := s.store.WebhookByID(d.WebhookID)
	if !ok {
		d.Status = store.DeliveryFailed
		d.Error = "webhook no longer exists"
		d.NextRetryAt = nil
		_ = s.store.FinishWebhookDelivery(d, lease)
		return
	}
	if _, msg := s.validateWebhookTarget(v.URL); msg != "" {
		fail(0, msg)
		return
	}
	secret, err := s.decryptSecret(v.SecretEnc)
	if err != nil {
		fail(0, "could not decrypt webhook secret")
		return
	}
	req, err := http.NewRequest(http.MethodPost, v.URL, bytes.NewReader([]byte(d.Payload)))
	if err != nil {
		fail(0, err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "OmeluvoZone-Webhooks/1.0")
	req.Header.Set("X-Omeluvo-Event", d.Event)
	req.Header.Set("X-Omeluvo-Delivery", d.ID)
	req.Header.Set("X-Omeluvo-Signature", signWebhookBody(secret, []byte(d.Payload)))
	resp, err := s.webhookClient().Do(req)
	if err != nil {
		fail(0, err.Error())
		return
	}
	defer resp.Body.Close() //nolint:errcheck
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		d.Status = store.DeliveryDelivered
		d.ResponseCode = resp.StatusCode
		d.Error = ""
		d.NextRetryAt = nil
		_ = s.store.FinishWebhookDelivery(d, lease)
		return
	}
	fail(resp.StatusCode, fmt.Sprintf("endpoint returned HTTP %d", resp.StatusCode))
}

// webhookRetryTick delivers due retries; called from the scheduler.
// The claim inside deliverWebhookAt is the synchronization — no
// read-modify-write claim here (audit #79).
func (s *Server) webhookRetryTick(now time.Time) {
	for _, d := range s.store.ListDueWebhookDeliveries(now, 50) {
		d := d
		s.goRecover("webhook-delivery", func() { s.deliverWebhookAt(d, now) })
	}
}

// emitBackupWebhook fires backup.completed / backup.failed.
func (s *Server) emitBackupWebhook(b store.Backup) {
	event := "backup.failed"
	if b.Status == "completed" {
		event = "backup.completed"
	}
	s.emitWebhook(b.OwnerID, event, map[string]any{
		"backup_id": b.ID, "app_id": b.ServerID, "node_id": b.NodeID,
		"storage": b.Storage, "size_bytes": b.SizeBytes, "error": b.Error,
	})
}
