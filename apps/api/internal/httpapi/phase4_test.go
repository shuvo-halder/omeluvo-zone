package httpapi

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

func phase4Server(t *testing.T) (*Server, *store.MemoryStore, http.Handler) {
	t.Helper()
	cfg := config.Config{
		WebOrigin: "http://localhost:3000", SessionTTL: time.Hour,
		JoinTokenTTL: 30 * time.Minute, PanelPublicURL: "http://localhost:3000",
		APIPublicURL: "http://localhost:8080", AppEnv: "test",
		BillingMockEnabled: true, StripeWebhookSecret: "whsec_test",
		StripeSecretKey:           "sk_test_x",
		LemonSqueezyWebhookSecret: "ls_whsec", PaddleWebhookSecret: "pdl_whsec",
	}
	st := store.NewMemoryStore()
	srv := New(cfg, st, log.New(io.Discard, "", 0))
	return srv, st, srv.Handler()
}

func registerUser(t *testing.T, h http.Handler, email string) (string, string) {
	t.Helper()
	code, body := doJSON(t, h, "POST", "/api/v1/auth/register", "", map[string]any{
		"email": email, "password": "password123", "name": "Test"})
	if code != http.StatusCreated {
		t.Fatalf("register %s: %d %v", email, code, body)
	}
	token, _ := body["token"].(string)
	user, _ := body["user"].(map[string]any)
	id, _ := user["id"].(string)
	return token, id
}

func makeAdmin(t *testing.T, st *store.MemoryStore, email string) string {
	t.Helper()
	hash, _ := auth.HashPassword("password123")
	admin := store.User{
		ID: auth.NewID(), Email: email, Name: "Admin", PasswordHash: hash,
		Role: store.RoleAdmin, PlanSlug: "team", CreatedAt: time.Now().UTC(),
	}
	if err := st.CreateUser(admin); err != nil {
		t.Fatal(err)
	}
	return admin.ID
}

func login(t *testing.T, h http.Handler, email string) string {
	t.Helper()
	code, body := doJSON(t, h, "POST", "/api/v1/auth/login", "", map[string]any{
		"email": email, "password": "password123"})
	if code != http.StatusOK {
		t.Fatalf("login %s: %d %v", email, code, body)
	}
	token, _ := body["token"].(string)
	return token
}

func TestMockCheckoutUpgradeAndIdempotency(t *testing.T) {
	_, st, h := phase4Server(t)
	token, userID := registerUser(t, h, "buyer@example.com")

	code, body := doJSON(t, h, "POST", "/api/v1/billing/checkout", token, map[string]any{
		"plan_slug": "pro", "gateway": "mock", "idempotency_key": "order-1"})
	if code != http.StatusCreated {
		t.Fatalf("checkout: %d %v", code, body)
	}
	invoice, _ := body["invoice"].(map[string]any)
	payment, _ := body["payment"].(map[string]any)
	if invoice["number"] == "" || invoice["status"] != "open" {
		t.Fatalf("invoice %+v", invoice)
	}
	if invoice["amount_minor"] != float64(59900) || invoice["currency"] != "BDT" {
		t.Fatalf("amount %+v", invoice)
	}
	// Replay same idempotency key: same payment, no duplicate invoice.
	code, body = doJSON(t, h, "POST", "/api/v1/billing/checkout", token, map[string]any{
		"plan_slug": "pro", "gateway": "mock", "idempotency_key": "order-1"})
	if code != http.StatusOK || body["idempotent_replay"] != true {
		t.Fatalf("replay: %d %v", code, body)
	}
	if got := len(st.ListInvoicesByUser(userID)); got != 1 {
		t.Fatalf("invoices=%d want 1", got)
	}
	// Complete mock payment -> plan upgraded, limits raised.
	paymentID, _ := payment["id"].(string)
	code, body = doJSON(t, h, "POST", "/api/v1/billing/mock/complete", token, map[string]any{
		"payment_id": paymentID})
	if code != http.StatusOK {
		t.Fatalf("mock complete: %d %v", code, body)
	}
	user, _ := st.UserByID(userID)
	if user.PlanSlug != "pro" {
		t.Fatalf("plan=%q want pro", user.PlanSlug)
	}
	code, body = doJSON(t, h, "GET", "/api/v1/me", token, nil)
	usage, _ := body["usage"].(map[string]any)
	if usage["node_limit"] != float64(3) || usage["server_limit"] != float64(15) {
		t.Fatalf("limits not raised: %v", usage)
	}
	// Completing again is a no-op (invoice already paid).
	code, _ = doJSON(t, h, "POST", "/api/v1/billing/mock/complete", token, map[string]any{
		"payment_id": paymentID})
	if code != http.StatusOK {
		t.Fatalf("second complete: %d", code)
	}
	// Unconfigured gateway refuses.
	code, body = doJSON(t, h, "POST", "/api/v1/billing/checkout", token, map[string]any{
		"plan_slug": "team", "gateway": "bkash"})
	if code != http.StatusServiceUnavailable {
		t.Fatalf("bkash unconfigured: %d %v", code, body)
	}
}

func stripeWebhook(t *testing.T, h http.Handler, payload []byte, secret string) int {
	t.Helper()
	ts := fmt.Sprint(time.Now().Unix())
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(payload)
	req := httptest.NewRequest("POST", "/api/v1/webhooks/stripe", bytes.NewReader(payload))
	req.Header.Set("Stripe-Signature", "t="+ts+",v1="+hex.EncodeToString(mac.Sum(nil)))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func TestStripeWebhookSignatureAndReplay(t *testing.T) {
	srv, st, h := phase4Server(t)
	_ = srv
	token, userID := registerUser(t, h, "stripe@example.com")
	// Seed a pending stripe payment + open invoice directly.
	now := time.Now().UTC()
	invoice, err := st.CreateInvoice(store.Invoice{
		ID: auth.NewID(), UserID: userID, PlanSlug: "pro", AmountMinor: 499,
		Currency: "USD", Status: "open", Gateway: "stripe",
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	payment := store.Payment{
		ID: auth.NewID(), InvoiceID: invoice.ID, UserID: userID, Gateway: "stripe",
		Currency: "USD", AmountMinor: 499, Status: "pending",
		GatewayTxnID: "cs_test_123", IdempotencyKey: "stripe-1",
		CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreatePayment(payment); err != nil {
		t.Fatal(err)
	}
	payload := []byte(fmt.Sprintf(`{"id":"evt_1","type":"checkout.session.completed","data":{"object":{"id":"cs_test_123","payment_status":"paid","amount_total":499,"currency":"usd","metadata":{"invoice_id":%q}}}}`, invoice.ID))
	if code := stripeWebhook(t, h, payload, "wrong-secret"); code != http.StatusBadRequest {
		t.Fatalf("bad signature: %d want 400", code)
	}
	if code := stripeWebhook(t, h, payload, "whsec_test"); code != http.StatusOK {
		t.Fatalf("webhook: %d want 200", code)
	}
	user, _ := st.UserByID(userID)
	if user.PlanSlug != "pro" {
		t.Fatalf("plan=%q want pro after webhook", user.PlanSlug)
	}
	// Replay: duplicate event, still 200, no double-apply.
	if code := stripeWebhook(t, h, payload, "whsec_test"); code != http.StatusOK {
		t.Fatalf("replay: %d want 200", code)
	}
	if got := len(st.ListWebhookEvents(10)); got != 1 {
		t.Fatalf("webhook events=%d want 1", got)
	}
	_ = token
}

func TestGracePeriodDowngradeAndRenewalInvoice(t *testing.T) {
	srv, st, h := phase4Server(t)
	token, userID := registerUser(t, h, "grace@example.com")
	// Upgrade via mock.
	_, body := doJSON(t, h, "POST", "/api/v1/billing/checkout", token, map[string]any{
		"plan_slug": "pro", "gateway": "mock", "idempotency_key": "grace-1"})
	payment, _ := body["payment"].(map[string]any)
	doJSON(t, h, "POST", "/api/v1/billing/mock/complete", token, map[string]any{
		"payment_id": payment["id"]})

	// Move period end into the past, tick: renewal invoice + grace.
	sub, _ := st.SubscriptionByUser(userID)
	past := time.Now().UTC().Add(-time.Hour)
	sub.CurrentPeriodEnd = &past
	_ = st.SaveSubscription(sub)
	srv.billingTick(time.Now().UTC())
	sub, _ = st.SubscriptionByUser(userID)
	if sub.Status != "grace" || sub.GraceEndsAt == nil {
		t.Fatalf("expected grace, got %+v", sub)
	}
	user, _ := st.UserByID(userID)
	if user.PlanSlug != "pro" {
		t.Fatalf("grace must keep paid plan, got %q", user.PlanSlug)
	}
	open := 0
	for _, inv := range st.ListInvoicesByUser(userID) {
		if inv.Status == "open" {
			open++
		}
	}
	if open != 1 {
		t.Fatalf("renewal open invoices=%d want 1", open)
	}
	// Tick again: no duplicate renewal invoice.
	srv.billingTick(time.Now().UTC())
	open = 0
	for _, inv := range st.ListInvoicesByUser(userID) {
		if inv.Status == "open" {
			open++
		}
	}
	if open != 1 {
		t.Fatalf("after second tick open=%d want 1", open)
	}
	// Grace expires: downgrade to Free, invoice overdue, data kept.
	srv.billingTick(time.Now().UTC().Add(8 * 24 * time.Hour))
	user, _ = st.UserByID(userID)
	if user.PlanSlug != "free" {
		t.Fatalf("after grace plan=%q want free", user.PlanSlug)
	}
	overdue := 0
	for _, inv := range st.ListInvoicesByUser(userID) {
		if inv.Status == "overdue" {
			overdue++
		}
	}
	if overdue != 1 {
		t.Fatalf("overdue=%d want 1", overdue)
	}
}

func TestAdminAuthzSuspensionAndMarkPaid(t *testing.T) {
	_, st, h := phase4Server(t)
	token, userID := registerUser(t, h, "cust@example.com")
	makeAdmin(t, st, "admin@example.com")
	adminToken := login(t, h, "admin@example.com")

	// Customer cannot use admin endpoints.
	for _, path := range []string{"/api/v1/admin/overview", "/api/v1/admin/users",
		"/api/v1/admin/plans", "/api/v1/admin/invoices", "/api/v1/admin/audit",
		"/api/v1/admin/settings", "/api/v1/admin/tickets"} {
		if code, _ := doJSON(t, h, "GET", path, token, nil); code != http.StatusForbidden {
			t.Fatalf("customer GET %s = %d want 403", path, code)
		}
	}
	// Admin overview has KPIs.
	code, body := doJSON(t, h, "GET", "/api/v1/admin/overview", adminToken, nil)
	if code != http.StatusOK || body["users"] != float64(2) {
		t.Fatalf("overview %d %v", code, body)
	}
	// Suspend: join-token + app creation blocked, login still works.
	code, _ = doJSON(t, h, "POST", "/api/v1/admin/users/"+userID+"/suspend", adminToken,
		map[string]any{"reason": "abuse test"})
	if code != http.StatusOK {
		t.Fatalf("suspend %d", code)
	}
	code, body = doJSON(t, h, "POST", "/api/v1/nodes/join-token", token, map[string]any{"name": "vps"})
	if code != http.StatusForbidden {
		t.Fatalf("suspended join-token %d %v", code, body)
	}
	if errObj, _ := body["error"].(map[string]any); errObj["code"] != "account_suspended" {
		t.Fatalf("error code %v", errObj)
	}
	code, _ = doJSON(t, h, "POST", "/api/v1/apps", token, map[string]any{
		"name": "app1", "node_id": "x", "template_slug": "n8n"})
	if code != http.StatusForbidden {
		t.Fatalf("suspended app create %d", code)
	}
	if tok := login(t, h, "cust@example.com"); tok == "" {
		t.Fatal("suspended user should still log in")
	}
	// Unsuspend restores creation path (join token works).
	doJSON(t, h, "POST", "/api/v1/admin/users/"+userID+"/unsuspend", adminToken, nil)
	code, _ = doJSON(t, h, "POST", "/api/v1/nodes/join-token", token, map[string]any{"name": "vps"})
	if code != http.StatusCreated {
		t.Fatalf("unsuspended join-token %d", code)
	}
	// Manual checkout + admin mark-paid upgrades plan.
	code, body = doJSON(t, h, "POST", "/api/v1/billing/checkout", token, map[string]any{
		"plan_slug": "team", "gateway": "manual", "idempotency_key": "manual-1"})
	if code != http.StatusCreated {
		t.Fatalf("manual checkout %d %v", code, body)
	}
	invoice, _ := body["invoice"].(map[string]any)
	if body["instructions"] == "" {
		t.Fatal("manual instructions missing")
	}
	code, _ = doJSON(t, h, "POST", "/api/v1/admin/invoices/"+invoice["id"].(string)+"/mark-paid",
		adminToken, map[string]any{"reference": "bank-txn-9"})
	if code != http.StatusOK {
		t.Fatalf("mark paid %d", code)
	}
	user, _ := st.UserByID(userID)
	if user.PlanSlug != "team" {
		t.Fatalf("plan=%q want team", user.PlanSlug)
	}
	// Plan CRUD + template toggle.
	code, _ = doJSON(t, h, "PUT", "/api/v1/admin/plans/pro", adminToken, map[string]any{
		"name": "Pro", "node_limit": 4, "server_limit": 20, "subuser_limit": 10,
		"backup_limit": 10, "price_usd_cents": 599, "price_bdt_paisa": 69900, "is_active": true})
	if code != http.StatusOK {
		t.Fatalf("plan update %d", code)
	}
	if plan, _ := st.PlanBySlug("pro"); plan.NodeLimit != 4 || plan.PriceBDTPaisa != 69900 {
		t.Fatalf("plan not updated %+v", plan)
	}
	code, body = doJSON(t, h, "POST", "/api/v1/admin/templates/n8n/toggle", adminToken, nil)
	if code != http.StatusOK || body["active"] != false {
		t.Fatalf("template toggle %d %v", code, body)
	}
	code, body = doJSON(t, h, "GET", "/api/v1/templates", token, nil)
	if strings.Contains(fmt.Sprint(body), "n8n") {
		t.Fatal("disabled template still listed for customers")
	}
	// Announcement + ticket flow.
	code, _ = doJSON(t, h, "POST", "/api/v1/admin/announcements", adminToken, map[string]any{
		"title": "Maintenance", "body": "Sunday 2am", "active": true})
	if code != http.StatusCreated {
		t.Fatalf("announcement %d", code)
	}
	code, body = doJSON(t, h, "GET", "/api/v1/announcements", token, nil)
	if code != http.StatusOK || !strings.Contains(fmt.Sprint(body), "Maintenance") {
		t.Fatalf("customer announcements %d %v", code, body)
	}
	code, body = doJSON(t, h, "POST", "/api/v1/tickets", token, map[string]any{
		"subject": "Help", "body": "My VPS is offline"})
	if code != http.StatusCreated {
		t.Fatalf("ticket create %d %v", code, body)
	}
	ticket, _ := body["ticket"].(map[string]any)
	ticketID, _ := ticket["id"].(string)
	code, body = doJSON(t, h, "POST", "/api/v1/admin/tickets/"+ticketID+"/replies", adminToken,
		map[string]any{"body": "Checking now"})
	if code != http.StatusOK {
		t.Fatalf("admin reply %d %v", code, body)
	}
	code, body = doJSON(t, h, "GET", "/api/v1/tickets/"+ticketID, token, nil)
	if !strings.Contains(fmt.Sprint(body), "Checking now") {
		t.Fatalf("customer cannot see admin reply: %v", body)
	}
	// Audit contains admin actions.
	code, body = doJSON(t, h, "GET", "/api/v1/admin/audit", adminToken, nil)
	if code != http.StatusOK || !strings.Contains(fmt.Sprint(body), "admin.user_suspended") {
		t.Fatalf("audit %d %v", code, body)
	}
	// Settings masked.
	code, body = doJSON(t, h, "GET", "/api/v1/admin/settings", adminToken, nil)
	if code != http.StatusOK || strings.Contains(fmt.Sprint(body), "sk_test_x") {
		t.Fatalf("settings leak or error %d %v", code, body)
	}
}
