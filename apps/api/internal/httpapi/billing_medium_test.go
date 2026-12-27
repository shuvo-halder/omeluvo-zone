package httpapi

// Audit issue #66 (billing medium): proration credit on mid-cycle
// upgrade, manual gateway USD+BDT, bKash/Nagad callback owner-session
// requirement, and the stale-pending payment reconcile job.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

// seedActiveSubscription puts the user on planSlug with a running
// period [start, end] in the given currency.
func seedActiveSubscription(t *testing.T, st *store.MemoryStore, userID, planSlug, currency string, start, end time.Time) {
	t.Helper()
	now := time.Now().UTC()
	if err := st.SaveSubscription(store.Subscription{
		ID: auth.NewID(), UserID: userID, PlanSlug: planSlug, Status: "active",
		Gateway: "manual", Currency: currency,
		CurrentPeriodStart: &start, CurrentPeriodEnd: &end,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateUserPlan(userID, planSlug); err != nil {
		t.Fatal(err)
	}
}

func TestProrationCreditOnMidCycleUpgrade(t *testing.T) {
	_, st, h := phase4Server(t)
	token, userID := registerUser(t, h, "prorate@example.com")
	now := time.Now().UTC()
	// Pro (599.00 BDT) halfway through a 30-day period: 15/30 left.
	seedActiveSubscription(t, st, userID, "pro", "BDT", now.Add(-15*24*time.Hour), now.Add(15*24*time.Hour))

	code, body := doJSON(t, h, "POST", "/api/v1/billing/checkout", token, map[string]any{
		"plan_slug": "team", "gateway": "manual", "currency": "BDT", "idempotency_key": "prorate-1"})
	if code != http.StatusCreated {
		t.Fatalf("checkout: %d %v", code, body)
	}
	// Team 149900 - credit 59900*15/30=29950 => 119950.
	if body["proration_credit_minor"] != float64(29950) {
		t.Fatalf("proration_credit_minor=%v want 29950 (%v)", body["proration_credit_minor"], body)
	}
	invoice, _ := body["invoice"].(map[string]any)
	if invoice["amount_minor"] != float64(119950) {
		t.Fatalf("invoice amount=%v want 119950", invoice["amount_minor"])
	}
	if desc, _ := invoice["description"].(string); !strings.Contains(desc, "proration credit 299.50 BDT from pro (15/30 days remaining)") {
		t.Fatalf("invoice description lacks credit record: %q", desc)
	}
	payment, _ := body["payment"].(map[string]any)
	if payment["amount_minor"] != float64(119950) {
		t.Fatalf("payment amount=%v want 119950", payment["amount_minor"])
	}
	stored, _ := st.PaymentByID(payment["id"].(string))
	if got := paymentProrationCredit(stored); got != 29950 {
		t.Fatalf("payment metadata credit=%d want 29950 (raw %q)", got, stored.RawPayload)
	}
}

func TestProrationCreditGuards(t *testing.T) {
	_, st, h := phase4Server(t)
	token, userID := registerUser(t, h, "prorate-guards@example.com")
	now := time.Now().UTC()
	seedActiveSubscription(t, st, userID, "pro", "BDT", now.Add(-15*24*time.Hour), now.Add(15*24*time.Hour))

	// Different currency (USD mock vs BDT subscription): no credit,
	// no FX conversion.
	code, body := doJSON(t, h, "POST", "/api/v1/billing/checkout", token, map[string]any{
		"plan_slug": "team", "gateway": "mock", "currency": "USD", "idempotency_key": "prorate-usd"})
	if code != http.StatusCreated || body["proration_credit_minor"] != float64(0) {
		t.Fatalf("usd checkout: %d %v", code, body)
	}
	if inv, _ := body["invoice"].(map[string]any); inv["amount_minor"] != float64(1299) {
		t.Fatalf("usd invoice amount=%v want full 1299", inv["amount_minor"])
	}
	// Same-plan renewal: no credit.
	code, body = doJSON(t, h, "POST", "/api/v1/billing/checkout", token, map[string]any{
		"plan_slug": "pro", "gateway": "manual", "currency": "BDT", "idempotency_key": "prorate-renew"})
	if code != http.StatusCreated || body["proration_credit_minor"] != float64(0) {
		t.Fatalf("renewal checkout: %d %v", code, body)
	}
	if inv, _ := body["invoice"].(map[string]any); inv["amount_minor"] != float64(59900) {
		t.Fatalf("renewal invoice amount=%v want full 59900", inv["amount_minor"])
	}
}

func TestProrationCreditCoversFullAmount(t *testing.T) {
	_, st, h := phase4Server(t)
	token, userID := registerUser(t, h, "prorate-zero@example.com")
	now := time.Now().UTC()
	// Higher-ranked plan priced below the remaining credit.
	if err := st.CreatePlan(store.Plan{
		Slug: "enterprise", Name: "Enterprise", NodeLimit: 20, ServerLimit: 60,
		SubuserLimit: 50, BackupLimit: 50, PriceUSDCents: 2000, PriceBDTPaisa: 1000, IsActive: true,
	}); err != nil {
		t.Fatal(err)
	}
	seedActiveSubscription(t, st, userID, "team", "BDT", now.Add(-15*24*time.Hour), now.Add(15*24*time.Hour))

	code, body := doJSON(t, h, "POST", "/api/v1/billing/checkout", token, map[string]any{
		"plan_slug": "enterprise", "gateway": "manual", "currency": "BDT", "idempotency_key": "prorate-zero"})
	if code != http.StatusCreated {
		t.Fatalf("checkout: %d %v", code, body)
	}
	invoice, _ := body["invoice"].(map[string]any)
	payment, _ := body["payment"].(map[string]any)
	// Credit 149900*15/30=74950 capped at the 1000 price: amount 0,
	// granted immediately with no gateway charge.
	if invoice["amount_minor"] != float64(0) || invoice["status"] != "paid" || payment["status"] != "paid" {
		t.Fatalf("zero-amount invoice/payment: %v / %v", invoice, payment)
	}
	if body["proration_credit_minor"] != float64(1000) {
		t.Fatalf("applied credit=%v want capped 1000", body["proration_credit_minor"])
	}
	user, _ := st.UserByID(userID)
	if user.PlanSlug != "enterprise" {
		t.Fatalf("plan=%q want enterprise after zero-amount upgrade", user.PlanSlug)
	}
}

func TestManualGatewayUSDAndBDT(t *testing.T) {
	_, st, h := phase4Server(t)
	token, _ := registerUser(t, h, "manual-usd@example.com")

	code, body := doJSON(t, h, "POST", "/api/v1/billing/checkout", token, map[string]any{
		"plan_slug": "pro", "gateway": "manual", "currency": "USD", "idempotency_key": "manual-usd-1"})
	if code != http.StatusCreated {
		t.Fatalf("manual USD checkout: %d %v", code, body)
	}
	invoice, _ := body["invoice"].(map[string]any)
	if invoice["currency"] != "USD" || invoice["amount_minor"] != float64(499) {
		t.Fatalf("manual USD invoice %+v want 499 USD", invoice)
	}
	if ins, _ := body["instructions"].(string); !strings.Contains(ins, "4.99 USD") {
		t.Fatalf("manual USD instructions %q", ins)
	}
	// Default stays BDT.
	code, body = doJSON(t, h, "POST", "/api/v1/billing/checkout", token, map[string]any{
		"plan_slug": "team", "gateway": "manual", "idempotency_key": "manual-bdt-1"})
	if code != http.StatusCreated {
		t.Fatalf("manual BDT checkout: %d %v", code, body)
	}
	if invoice, _ := body["invoice"].(map[string]any); invoice["currency"] != "BDT" {
		t.Fatalf("manual default invoice %+v want BDT", invoice)
	}
	// Unsupported currency and fixed-gateway mismatch are rejected.
	code, _ = doJSON(t, h, "POST", "/api/v1/billing/checkout", token, map[string]any{
		"plan_slug": "pro", "gateway": "manual", "currency": "EUR", "idempotency_key": "manual-eur"})
	if code != http.StatusBadRequest {
		t.Fatalf("manual EUR: %d want 400", code)
	}
	code, _ = doJSON(t, h, "POST", "/api/v1/billing/checkout", token, map[string]any{
		"plan_slug": "pro", "gateway": "stripe", "currency": "BDT", "idempotency_key": "stripe-bdt"})
	if code != http.StatusBadRequest {
		t.Fatalf("stripe BDT: %d want 400", code)
	}
	_ = st
}

// fakeBkashServer serves grant/execute/status; statusBody decides the
// query outcome. executeCalls counts money-moving execute calls.
func fakeBkashServer(t *testing.T, statusBody string, executeCalls *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/token/grant"):
			_, _ = w.Write([]byte(`{"id_token":"tok","expires_in":3600}`))
		case strings.HasSuffix(r.URL.Path, "/execute"):
			executeCalls.Add(1)
			_, _ = w.Write([]byte(`{"paymentID":"PAY1","trxID":"TRX1","amount":"599.00","currency":"BDT","statusCode":"0000"}`))
		case strings.HasSuffix(r.URL.Path, "/payment/status"):
			_, _ = w.Write([]byte(statusBody))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func configureBkash(srv *Server, baseURL string) {
	srv.cfg.BkashBaseURL = baseURL
	srv.cfg.BkashAppKey = "appkey"
	srv.cfg.BkashAppSecret = "secret"
	srv.cfg.BkashUsername = "user"
	srv.cfg.BkashPassword = "pass"
}

func seedBkashPayment(t *testing.T, st *store.MemoryStore, userID string, createdAt time.Time) (store.Invoice, store.Payment) {
	t.Helper()
	invoice, err := st.CreateInvoice(store.Invoice{
		ID: auth.NewID(), UserID: userID, PlanSlug: "pro", AmountMinor: 59900,
		Currency: "BDT", Status: "open", Gateway: "bkash",
		CreatedAt: createdAt, UpdatedAt: createdAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	payment := store.Payment{
		ID: auth.NewID(), InvoiceID: invoice.ID, UserID: userID, Gateway: "bkash",
		Currency: "BDT", AmountMinor: 59900, Status: "pending",
		GatewayTxnID: "PAY1", IdempotencyKey: "bkash-seed-" + invoice.ID,
		CreatedAt: createdAt, UpdatedAt: createdAt,
	}
	if err := st.CreatePayment(payment); err != nil {
		t.Fatal(err)
	}
	return invoice, payment
}

func TestBkashCallbackRequiresOwnerSession(t *testing.T) {
	srv, st, h := phase4Server(t)
	var executeCalls atomic.Int32
	gw := fakeBkashServer(t, `{"paymentID":"PAY1","trxID":"TRX1","amount":"599.00","currency":"BDT","transactionStatus":"Completed"}`, &executeCalls)
	configureBkash(srv, gw.URL)
	ownerToken, ownerID := registerUser(t, h, "bkash-owner@example.com")
	otherToken, _ := registerUser(t, h, "bkash-other@example.com")
	invoice, payment := seedBkashPayment(t, st, ownerID, time.Now().UTC())

	callback := func(token string) string {
		req := httptest.NewRequest("GET", "/api/v1/billing/bkash/callback?paymentID=PAY1&status=success", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Header().Get("Location")
	}
	// No session and someone else's session: execute must not run.
	if loc := callback(""); !strings.Contains(loc, "checkout=failed") {
		t.Fatalf("anonymous callback redirect %q", loc)
	}
	if loc := callback(otherToken); !strings.Contains(loc, "checkout=failed") {
		t.Fatalf("other-user callback redirect %q", loc)
	}
	if executeCalls.Load() != 0 {
		t.Fatalf("execute ran %d times without owner session", executeCalls.Load())
	}
	if p, _ := st.PaymentByID(payment.ID); p.Status != "pending" {
		t.Fatalf("payment status=%q want pending", p.Status)
	}
	// Owner session: executes, verifies, grants.
	if loc := callback(ownerToken); !strings.Contains(loc, "checkout=success") {
		t.Fatalf("owner callback redirect %q", loc)
	}
	if executeCalls.Load() != 1 {
		t.Fatalf("execute calls=%d want 1", executeCalls.Load())
	}
	if inv, _ := st.InvoiceByID(invoice.ID); inv.Status != "paid" {
		t.Fatalf("invoice status=%q want paid", inv.Status)
	}
	user, _ := st.UserByID(ownerID)
	if user.PlanSlug != "pro" {
		t.Fatalf("plan=%q want pro", user.PlanSlug)
	}
}

func TestStalePendingPaymentsExpireAndReconcile(t *testing.T) {
	srv, st, h := phase4Server(t)
	var executeCalls atomic.Int32
	gw := fakeBkashServer(t, `{"paymentID":"PAY1","trxID":"TRX1","amount":"599.00","currency":"BDT","transactionStatus":"Completed"}`, &executeCalls)
	configureBkash(srv, gw.URL)
	_, userID := registerUser(t, h, "stale@example.com")
	now := time.Now().UTC()
	stale := now.Add(-25 * time.Hour)

	// bKash stale pending that actually completed: queried + granted.
	bkashInvoice, bkashPayment := seedBkashPayment(t, st, userID, stale)
	// Webhook-only (stripe) and manual stale pendings: expired.
	seedPending := func(gateway, currency string, amount int64, createdAt time.Time) store.Payment {
		inv, err := st.CreateInvoice(store.Invoice{
			ID: auth.NewID(), UserID: userID, PlanSlug: "pro", AmountMinor: amount,
			Currency: currency, Status: "open", Gateway: gateway,
			CreatedAt: createdAt, UpdatedAt: createdAt,
		})
		if err != nil {
			t.Fatal(err)
		}
		p := store.Payment{
			ID: auth.NewID(), InvoiceID: inv.ID, UserID: userID, Gateway: gateway,
			Currency: currency, AmountMinor: amount, Status: "pending",
			GatewayTxnID: gateway + "-txn-" + inv.ID, IdempotencyKey: "stale-" + inv.ID,
			CreatedAt: createdAt, UpdatedAt: createdAt,
		}
		if err := st.CreatePayment(p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	stripePayment := seedPending("stripe", "USD", 499, stale)
	manualPayment := seedPending("manual", "BDT", 59900, stale)
	freshPayment := seedPending("stripe", "USD", 499, now.Add(-time.Hour))

	srv.reconcileStalePayments(now)

	if p, _ := st.PaymentByID(bkashPayment.ID); p.Status != "paid" {
		t.Fatalf("bkash stale payment status=%q want paid (reconciled)", p.Status)
	}
	if inv, _ := st.InvoiceByID(bkashInvoice.ID); inv.Status != "paid" {
		t.Fatalf("bkash invoice status=%q want paid", inv.Status)
	}
	for name, p := range map[string]store.Payment{"stripe": stripePayment, "manual": manualPayment} {
		got, _ := st.PaymentByID(p.ID)
		if got.Status != "failed" || !strings.Contains(got.RawPayload, "expired_reason") {
			t.Fatalf("%s stale payment %+v want failed with expiry record", name, got)
		}
		// Invoice stays open for a retry.
		if inv, _ := st.InvoiceByID(p.InvoiceID); inv.Status != "open" {
			t.Fatalf("%s invoice status=%q want open", name, inv.Status)
		}
	}
	if p, _ := st.PaymentByID(freshPayment.ID); p.Status != "pending" {
		t.Fatalf("fresh payment status=%q want pending (untouched)", p.Status)
	}
	expired, reconciled := 0, 0
	for _, e := range st.AuditEntries() {
		switch e.Action {
		case "billing.payment_expired":
			expired++
		case "billing.payment_reconciled":
			reconciled++
		}
	}
	if expired != 2 || reconciled != 1 {
		t.Fatalf("audit expired=%d reconciled=%d want 2/1", expired, reconciled)
	}
	// Idempotent: a second run changes nothing.
	srv.reconcileStalePayments(now.Add(time.Hour))
	if p, _ := st.PaymentByID(freshPayment.ID); p.Status != "pending" {
		t.Fatalf("fresh payment after second run status=%q want pending", p.Status)
	}
}

func TestStaleBkashUnpaidExpires(t *testing.T) {
	srv, st, h := phase4Server(t)
	var executeCalls atomic.Int32
	gw := fakeBkashServer(t, `{"paymentID":"PAY1","amount":"599.00","currency":"BDT","transactionStatus":"Initiated"}`, &executeCalls)
	configureBkash(srv, gw.URL)
	_, userID := registerUser(t, h, "stale-unpaid@example.com")
	now := time.Now().UTC()
	invoice, payment := seedBkashPayment(t, st, userID, now.Add(-48*time.Hour))

	srv.reconcileStalePayments(now)

	if p, _ := st.PaymentByID(payment.ID); p.Status != "failed" {
		t.Fatalf("unpaid stale bkash payment status=%q want failed", p.Status)
	}
	if inv, _ := st.InvoiceByID(invoice.ID); inv.Status != "open" {
		t.Fatalf("invoice status=%q want open", inv.Status)
	}
	user, _ := st.UserByID(userID)
	if user.PlanSlug != "free" {
		t.Fatalf("plan=%q want free (nothing granted)", user.PlanSlug)
	}
}
