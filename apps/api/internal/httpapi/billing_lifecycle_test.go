package httpapi

// Audit #9: gateway refunds (Stripe/bKash), labelled manual refunds,
// VAT, and renewal/dunning reminder dedupe.

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

func lifecycleServer(t *testing.T, mutate func(*config.Config)) (*Server, *store.MemoryStore, http.Handler) {
	t.Helper()
	cfg := config.Config{
		WebOrigin: "http://localhost:3000", SessionTTL: time.Hour,
		JoinTokenTTL: 30 * time.Minute, PanelPublicURL: "http://localhost:3000",
		APIPublicURL: "http://localhost:8080", AppEnv: "test",
		BillingMockEnabled: true,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	st := store.NewMemoryStore()
	srv := New(cfg, st, log.New(io.Discard, "", 0))
	return srv, st, srv.Handler()
}

// seedPaidPayment creates user+invoice+paid payment directly in store.
func seedPaidPayment(t *testing.T, st *store.MemoryStore, gateway, txnID, paymentRef string) (userID, invoiceID, paymentID string) {
	t.Helper()
	now := time.Now().UTC()
	userID = auth.NewID()
	hash, _ := auth.HashPassword("password123")
	if err := st.CreateUser(store.User{
		ID: userID, Email: userID + "@example.com", Name: "Buyer",
		PasswordHash: hash, Role: store.RoleCustomer, PlanSlug: "pro", CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	invoiceID = auth.NewID()
	if _, err := st.CreateInvoice(store.Invoice{
		ID: invoiceID, UserID: userID, PlanSlug: "pro", Description: "Pro plan",
		AmountMinor: 499, SubtotalMinor: 499, Currency: "USD", Status: "paid",
		Gateway: gateway, PaidAt: &now, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	paymentID = auth.NewID()
	if err := st.CreatePayment(store.Payment{
		ID: paymentID, InvoiceID: invoiceID, UserID: userID, Gateway: gateway,
		Currency: "USD", AmountMinor: 499, Status: "paid",
		GatewayTxnID: txnID, GatewayPaymentRef: paymentRef,
		IdempotencyKey: "seed-" + paymentID, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	return userID, invoiceID, paymentID
}

func adminToken(t *testing.T, st *store.MemoryStore, h http.Handler) string {
	t.Helper()
	makeAdmin(t, st, "admin-"+auth.NewID()+"@example.com")
	// makeAdmin registers a fixed password; find the email via store.
	for _, u := range st.ListUsers() {
		if u.Role == store.RoleAdmin {
			return login(t, h, u.Email)
		}
	}
	t.Fatal("no admin")
	return ""
}

func TestStripeGatewayRefundSuccessAndIdempotentRepeat(t *testing.T) {
	var calls atomic.Int32
	var gotForm, gotIdem string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		gotForm = string(body)
		gotIdem = r.Header.Get("Idempotency-Key")
		if r.URL.Path != "/v1/refunds" {
			t.Errorf("path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"re_123","status":"succeeded","amount":499}`)
	}))
	defer fake.Close()
	_, st, h := lifecycleServer(t, func(cfg *config.Config) {
		cfg.StripeSecretKey = "sk_test_x"
		cfg.StripeWebhookSecret = "whsec_test"
		cfg.StripeAPIBase = fake.URL
	})
	_, invoiceID, paymentID := seedPaidPayment(t, st, "stripe", "cs_123", "pi_123")
	token := adminToken(t, st, h)

	code, body := doJSON(t, h, "POST", "/api/v1/admin/payments/"+paymentID+"/refund", token,
		map[string]any{"note": "customer asked"})
	if code != http.StatusOK {
		t.Fatalf("refund: %d %v", code, body)
	}
	refund, _ := body["refund"].(map[string]any)
	if refund["mode"] != "gateway" || refund["gateway_ref"] != "re_123" {
		t.Fatalf("refund body: %v", body)
	}
	if !strings.Contains(gotForm, "payment_intent=pi_123") || !strings.Contains(gotForm, "amount=499") {
		t.Fatalf("stripe form: %s", gotForm)
	}
	if gotIdem == "" {
		t.Fatal("no idempotency key sent to Stripe")
	}
	payment, _ := st.PaymentByID(paymentID)
	if payment.Status != "refunded" || payment.RefundStatus != "gateway_refunded" ||
		payment.RefundAmountMinor != 499 || payment.RefundedAt == nil {
		t.Fatalf("payment after refund: %+v", payment)
	}
	if inv, _ := st.InvoiceByID(invoiceID); inv.Status != "refunded" {
		t.Fatalf("invoice status %q", inv.Status)
	}
	// Repeat: idempotent, no second gateway call.
	code, body = doJSON(t, h, "POST", "/api/v1/admin/payments/"+paymentID+"/refund", token, nil)
	if code != http.StatusOK || body["already_refunded"] != true || calls.Load() != 1 {
		t.Fatalf("repeat refund: %d %v calls=%d", code, body, calls.Load())
	}
}

func TestStripeGatewayRefundFailureLeavesPaymentPaid(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusPaymentRequired)
			fmt.Fprint(w, `{"error":{"message":"charge already refunded elsewhere"}}`)
			return
		}
		fmt.Fprint(w, `{"id":"re_retry","status":"pending","amount":499}`)
	}))
	defer fake.Close()
	_, st, h := lifecycleServer(t, func(cfg *config.Config) {
		cfg.StripeSecretKey = "sk_test_x"
		cfg.StripeWebhookSecret = "whsec_test"
		cfg.StripeAPIBase = fake.URL
	})
	_, _, paymentID := seedPaidPayment(t, st, "stripe", "cs_9", "pi_9")
	token := adminToken(t, st, h)

	code, body := doJSON(t, h, "POST", "/api/v1/admin/payments/"+paymentID+"/refund", token, nil)
	if code != http.StatusBadGateway {
		t.Fatalf("failed refund: %d %v, want 502", code, body)
	}
	payment, _ := st.PaymentByID(paymentID)
	if payment.Status != "paid" || payment.RefundStatus != "refund_failed" {
		t.Fatalf("payment after failed refund: %+v", payment)
	}
	// Retry succeeds.
	fail.Store(false)
	code, body = doJSON(t, h, "POST", "/api/v1/admin/payments/"+paymentID+"/refund", token, nil)
	if code != http.StatusOK {
		t.Fatalf("retry refund: %d %v", code, body)
	}
	payment, _ = st.PaymentByID(paymentID)
	if payment.Status != "refunded" || payment.RefundGatewayRef != "re_retry" {
		t.Fatalf("payment after retry: %+v", payment)
	}
}

func TestManualLabelledRefunds(t *testing.T) {
	_, st, h := lifecycleServer(t, func(cfg *config.Config) {
		cfg.StripeSecretKey = "sk_test_x"
		cfg.StripeWebhookSecret = "whsec_test"
		cfg.StripeAPIBase = "http://127.0.0.1:1" // must not be called
	})
	token := adminToken(t, st, h)

	// Nagad: manual-only gateway.
	_, _, nagadPayment := seedPaidPayment(t, st, "nagad", "nagad-ref", "issuer-ref")
	code, body := doJSON(t, h, "POST", "/api/v1/admin/payments/"+nagadPayment+"/refund", token,
		map[string]any{"note": "sent back via Nagad app"})
	if code != http.StatusOK {
		t.Fatalf("nagad refund: %d %v", code, body)
	}
	refund, _ := body["refund"].(map[string]any)
	if refund["mode"] != "manual" || body["warning"] == nil || body["warning"] == "" {
		t.Fatalf("nagad refund not labelled manual: %v", body)
	}
	if p, _ := st.PaymentByID(nagadPayment); p.RefundStatus != "manual_refund_recorded" || p.Status != "refunded" {
		t.Fatalf("nagad payment: %+v", p)
	}

	// Stripe payment recorded before payment_intent capture: manual.
	_, _, legacyStripe := seedPaidPayment(t, st, "stripe", "cs_legacy", "")
	code, body = doJSON(t, h, "POST", "/api/v1/admin/payments/"+legacyStripe+"/refund", token, nil)
	if code != http.StatusOK {
		t.Fatalf("legacy stripe refund: %d %v", code, body)
	}
	refund, _ = body["refund"].(map[string]any)
	if refund["mode"] != "manual" || !strings.Contains(fmt.Sprint(refund["manual_reason"]), "no gateway refund reference") {
		t.Fatalf("legacy stripe refund: %v", body)
	}
}

func TestBkashGatewayRefund(t *testing.T) {
	var refundBody map[string]any
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tokenized/checkout/token/grant":
			fmt.Fprint(w, `{"id_token":"tok","expires_in":3600}`)
		case "/tokenized/checkout/payment/refund":
			_ = json.NewDecoder(r.Body).Decode(&refundBody)
			fmt.Fprint(w, `{"refundTrxID":"BKR123","transactionStatus":"Completed","amount":"4.99","statusCode":"0000","statusMessage":"Successful"}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer fake.Close()
	_, st, h := lifecycleServer(t, func(cfg *config.Config) {
		cfg.BkashBaseURL = fake.URL
		cfg.BkashAppKey, cfg.BkashAppSecret = "k", "s"
		cfg.BkashUsername, cfg.BkashPassword = "u", "p"
	})
	_, _, paymentID := seedPaidPayment(t, st, "bkash", "PAY123", "TRX123")
	token := adminToken(t, st, h)
	code, body := doJSON(t, h, "POST", "/api/v1/admin/payments/"+paymentID+"/refund", token, nil)
	if code != http.StatusOK {
		t.Fatalf("bkash refund: %d %v", code, body)
	}
	if refundBody["paymentID"] != "PAY123" || refundBody["trxID"] != "TRX123" || refundBody["amount"] != "4.99" {
		t.Fatalf("bkash refund payload: %v", refundBody)
	}
	if p, _ := st.PaymentByID(paymentID); p.RefundStatus != "gateway_refunded" || p.RefundGatewayRef != "BKR123" {
		t.Fatalf("bkash payment: %+v", p)
	}
}

func TestVATMathAndCheckoutInvoice(t *testing.T) {
	s, st, h := lifecycleServer(t, func(cfg *config.Config) { cfg.VATRatePercent = 15 })
	// Unit math: 15% of 59900 = 8985; rounding half-up.
	if tax, total, bps := s.vatTotals(59900); tax != 8985 || total != 68885 || bps != 1500 {
		t.Fatalf("vatTotals(59900) = %d/%d/%d", tax, total, bps)
	}
	if tax, total, _ := s.vatTotals(333); tax != 50 || total != 383 { // 49.95 -> 50
		t.Fatalf("vatTotals(333) = %d/%d", tax, total)
	}
	token, userID := registerUser(t, h, "vat@example.com")
	code, body := doJSON(t, h, "POST", "/api/v1/billing/checkout", token, map[string]any{
		"plan_slug": "pro", "gateway": "mock", "idempotency_key": "vat-1"})
	if code != http.StatusCreated {
		t.Fatalf("checkout: %d %v", code, body)
	}
	invoice, _ := body["invoice"].(map[string]any)
	if invoice["subtotal_minor"] != float64(59900) || invoice["tax_minor"] != float64(8985) ||
		invoice["amount_minor"] != float64(68885) || invoice["tax_rate_percent"] != float64(15) {
		t.Fatalf("invoice VAT fields: %v", invoice)
	}
	payment, _ := body["payment"].(map[string]any)
	if payment["amount_minor"] != float64(68885) {
		t.Fatalf("payment amount should be total incl VAT: %v", payment)
	}
	// Mock completion verifies against the total and applies.
	code, _ = doJSON(t, h, "POST", "/api/v1/billing/mock/complete", token,
		map[string]any{"payment_id": payment["id"]})
	if code != http.StatusOK {
		t.Fatalf("mock complete with VAT total: %d", code)
	}
	if user, _ := st.UserByID(userID); user.PlanSlug != "pro" {
		t.Fatalf("plan %q", user.PlanSlug)
	}
	// Pre-VAT invoice shape: subtotal falls back to total, tax 0.
	legacy := invoiceJSON(store.Invoice{AmountMinor: 59900, Currency: "BDT"})
	if legacy["subtotal_minor"] != int64(59900) || legacy["tax_minor"] != int64(0) {
		t.Fatalf("legacy invoice JSON: %v", legacy)
	}
	// VAT_RATE=0 default: no tax.
	s0, _, _ := lifecycleServer(t, nil)
	if tax, total, _ := s0.vatTotals(59900); tax != 0 || total != 59900 {
		t.Fatalf("zero VAT: %d/%d", tax, total)
	}
}

func TestDunningReminderDedupe(t *testing.T) {
	s, st, h := lifecycleServer(t, nil)
	_ = h
	now := time.Now().UTC()
	userID := auth.NewID()
	hash, _ := auth.HashPassword("password123")
	if err := st.CreateUser(store.User{
		ID: userID, Email: "dun@example.com", Name: "Dun", PasswordHash: hash,
		Role: store.RoleCustomer, PlanSlug: "pro", CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	periodEnd := now.Add(2 * 24 * time.Hour)
	sub := store.Subscription{
		ID: auth.NewID(), UserID: userID, PlanSlug: "pro", Status: "active",
		Gateway: "manual", Currency: "BDT",
		CurrentPeriodStart: &now, CurrentPeriodEnd: &periodEnd,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := st.SaveSubscription(sub); err != nil {
		t.Fatal(err)
	}
	var sent []string
	s.mailer = func(to, subject, body string) error {
		sent = append(sent, subject)
		return nil
	}
	// Two ticks inside the 3-day window: exactly one renewal email.
	s.billingTick(now)
	s.billingTick(now.Add(time.Hour))
	if len(sent) != 1 || !strings.Contains(sent[0], "renews soon") {
		t.Fatalf("renewal reminders sent: %v", sent)
	}
	// Move into grace ending in 1 day: grace + downgrade emails, once each.
	graceEnd := now.Add(24 * time.Hour)
	sub.Status = "grace"
	sub.GraceEndsAt = &graceEnd
	sub.UpdatedAt = now
	_ = st.SaveSubscription(sub)
	s.billingTick(now)
	s.billingTick(now.Add(time.Hour))
	if len(sent) != 3 {
		t.Fatalf("after grace ticks sent=%v, want 3 total", sent)
	}
	// Failing mailer: not recorded, retried next tick.
	sub2End := now.Add(48 * time.Hour)
	user2 := auth.NewID()
	_ = st.CreateUser(store.User{
		ID: user2, Email: "dun2@example.com", Name: "Dun2", PasswordHash: hash,
		Role: store.RoleCustomer, PlanSlug: "pro", CreatedAt: now,
	})
	_ = st.SaveSubscription(store.Subscription{
		ID: auth.NewID(), UserID: user2, PlanSlug: "pro", Status: "active",
		Gateway: "manual", Currency: "BDT", CurrentPeriodEnd: &sub2End,
		CreatedAt: now, UpdatedAt: now,
	})
	attempts := 0
	s.mailer = func(to, subject, body string) error {
		attempts++
		if attempts == 1 {
			return fmt.Errorf("smtp down")
		}
		sent = append(sent, subject)
		return nil
	}
	s.billingTick(now)
	s.billingTick(now)
	s.billingTick(now)
	if attempts != 2 || len(sent) != 4 {
		t.Fatalf("retry behaviour: attempts=%d sent=%v", attempts, sent)
	}
}
