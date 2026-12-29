package httpapi

import (
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

// #51: Free user must not obtain a paid plan via the downgrade endpoint.
func TestDowngradeEndpointRejectsUpgrade(t *testing.T) {
	_, st, h := phase4Server(t)
	token, userID := registerUser(t, h, "free-rider@example.com")
	for _, slug := range []string{"pro", "team"} {
		code, body := doJSON(t, h, "POST", "/api/v1/billing/downgrade", token,
			map[string]any{"plan_slug": slug})
		if code != http.StatusBadRequest {
			t.Fatalf("downgrade to %s: got %d %v, want 400", slug, code, body)
		}
	}
	if u, _ := st.UserByID(userID); u.PlanSlug != "free" {
		t.Fatalf("plan changed without payment: %s", u.PlanSlug)
	}
	// Downgrade to free (equal/lower) still works.
	code, body := doJSON(t, h, "POST", "/api/v1/billing/downgrade", token,
		map[string]any{"plan_slug": "free"})
	if code != http.StatusOK {
		t.Fatalf("downgrade to free: %d %v", code, body)
	}
}

// #53: void/refunded invoice payments and double charges must not
// grant, must not stay silently pending, and must audit-alarm.
func TestApplyPaidInvoiceNonOpenAndDoubleCharge(t *testing.T) {
	srv, st, h := phase4Server(t)
	_, userID := registerUser(t, h, "void-pay@example.com")
	now := time.Now().UTC()
	mk := func(status string) (store.Invoice, store.Payment) {
		inv, err := st.CreateInvoice(store.Invoice{
			ID: auth.NewID(), UserID: userID, PlanSlug: "pro", Description: "Pro",
			AmountMinor: 499, Currency: "USD", Status: status,
			IdempotencyKey: "inv-" + auth.NewID(), CreatedAt: now, UpdatedAt: now,
		})
		if err != nil {
			t.Fatal(err)
		}
		pay := store.Payment{
			ID: auth.NewID(), InvoiceID: inv.ID, UserID: userID, Gateway: "stripe",
			Currency: "USD", AmountMinor: 499, Status: "pending",
			IdempotencyKey: "pay-" + auth.NewID(), CreatedAt: now, UpdatedAt: now,
		}
		if err := st.CreatePayment(pay); err != nil {
			t.Fatal(err)
		}
		return inv, pay
	}
	auditHas := func(action string) bool {
		for _, e := range st.AuditEntries() {
			if e.Action == action {
				return true
			}
		}
		return false
	}
	for _, status := range []string{"void", "refunded"} {
		inv, pay := mk(status)
		if srv.applyPaidInvoice(inv, pay, now) {
			t.Fatalf("%s invoice granted plan", status)
		}
		if p, _ := st.PaymentByID(pay.ID); p.Status != "paid" {
			t.Fatalf("%s: payment left %q, want paid (refundable)", status, p.Status)
		}
		if u, _ := st.UserByID(userID); u.PlanSlug != "free" {
			t.Fatalf("%s: plan granted: %s", status, u.PlanSlug)
		}
	}
	if !auditHas("billing.paid_non_open_invoice") {
		t.Fatal("missing paid_non_open_invoice audit alarm")
	}
	// Double charge: second payment on a paid invoice.
	inv, pay1 := mk("open")
	if !srv.applyPaidInvoice(inv, pay1, now) {
		t.Fatal("open invoice should grant")
	}
	pay2 := store.Payment{
		ID: auth.NewID(), InvoiceID: inv.ID, UserID: userID, Gateway: "stripe",
		Currency: "USD", AmountMinor: 499, Status: "pending",
		IdempotencyKey: "pay-" + auth.NewID(), CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreatePayment(pay2); err != nil {
		t.Fatal(err)
	}
	paidInv, _ := st.InvoiceByID(inv.ID)
	if srv.applyPaidInvoice(paidInv, pay2, now) {
		t.Fatal("double charge granted again")
	}
	if p, _ := st.PaymentByID(pay2.ID); p.Status != "paid" {
		t.Fatalf("double-charge payment left %q, want paid", p.Status)
	}
	if !auditHas("billing.double_charge") {
		t.Fatal("missing double_charge audit alarm")
	}
}

// #54: a grant webhook that fails processing returns 500 and is NOT
// recorded, so the gateway retry (same event id) can still grant.
func TestStripeWebhookFailureRetriesAndGrants(t *testing.T) {
	_, st, h := phase4Server(t)
	_, userID := registerUser(t, h, "retry@example.com")
	now := time.Now().UTC()
	invoice, err := st.CreateInvoice(store.Invoice{
		ID: auth.NewID(), UserID: userID, PlanSlug: "pro", AmountMinor: 499,
		Currency: "USD", Status: "open", Gateway: "stripe",
		IdempotencyKey: "inv-" + auth.NewID(), CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreatePayment(store.Payment{
		ID: auth.NewID(), InvoiceID: invoice.ID, UserID: userID, Gateway: "stripe",
		Currency: "USD", AmountMinor: 499, Status: "pending",
		GatewayTxnID: "cs_retry", IdempotencyKey: "pay-" + auth.NewID(),
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	mk := func(amount int) []byte {
		return []byte(fmt.Sprintf(
			`{"id":"evt_retry","type":"checkout.session.completed","data":{"object":{"id":"cs_retry","payment_status":"paid","amount_total":%d,"currency":"usd","metadata":{"invoice_id":%q}}}}`,
			amount, invoice.ID))
	}
	if code := stripeWebhook(t, h, mk(1), "whsec_test"); code != http.StatusInternalServerError {
		t.Fatalf("mismatch webhook: %d want 500", code)
	}
	if got := len(st.ListWebhookEvents(10)); got != 0 {
		t.Fatalf("failed event recorded (%d); retry would dedupe and lose grant", got)
	}
	if code := stripeWebhook(t, h, mk(499), "whsec_test"); code != http.StatusOK {
		t.Fatalf("retry webhook: %d want 200", code)
	}
	if u, _ := st.UserByID(userID); u.PlanSlug != "pro" {
		t.Fatalf("plan=%q want pro after retry", u.PlanSlug)
	}
	// Replay after success: 200, no double grant/alarm.
	if code := stripeWebhook(t, h, mk(499), "whsec_test"); code != http.StatusOK {
		t.Fatalf("replay: %d want 200", code)
	}
	for _, e := range st.AuditEntries() {
		if e.Action == "billing.double_charge" {
			t.Fatal("replay raised double_charge alarm")
		}
	}
}

// #65: concurrent applyPaidInvoice grants exactly once (no double
// period extension); full refund schedules Free at period end.
func TestApplyPaidInvoiceConcurrentAndRefundDowngrade(t *testing.T) {
	srv, st, h := phase4Server(t)
	_, userID := registerUser(t, h, "race@example.com")
	now := time.Now().UTC()
	inv, err := st.CreateInvoice(store.Invoice{
		ID: auth.NewID(), UserID: userID, PlanSlug: "pro", Description: "Pro",
		AmountMinor: 499, Currency: "USD", Status: "open",
		IdempotencyKey: "inv-" + auth.NewID(), CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	mkPay := func() store.Payment {
		pay := store.Payment{
			ID: auth.NewID(), InvoiceID: inv.ID, UserID: userID, Gateway: "stripe",
			Currency: "USD", AmountMinor: 499, Status: "pending",
			IdempotencyKey: "pay-" + auth.NewID(), CreatedAt: now, UpdatedAt: now,
		}
		if err := st.CreatePayment(pay); err != nil {
			t.Fatal(err)
		}
		return pay
	}
	pays := []store.Payment{mkPay(), mkPay(), mkPay(), mkPay()}
	grants := make([]bool, len(pays))
	var wg sync.WaitGroup
	for i, pay := range pays {
		wg.Add(1)
		go func(i int, pay store.Payment) {
			defer wg.Done()
			grants[i] = srv.applyPaidInvoice(inv, pay, now)
		}(i, pay)
	}
	wg.Wait()
	won := 0
	for _, g := range grants {
		if g {
			won++
		}
	}
	if won != 1 {
		t.Fatalf("grants = %d, want exactly 1", won)
	}
	sub, _ := st.SubscriptionByUser(userID)
	if sub.PlanSlug != "pro" || sub.CurrentPeriodEnd == nil ||
		sub.CurrentPeriodEnd.After(now.AddDate(0, 1, 1)) {
		t.Fatalf("subscription after race: %+v", sub)
	}
	// #76: refunding one of several paid payments (the race losers
	// are double charges) must not cancel the legitimate
	// subscription; only refunding every paid payment schedules
	// Free at period end.
	var granting store.Payment
	refunded := 0
	for _, pay := range pays {
		p, _ := st.PaymentByID(pay.ID)
		if p.Status != "paid" {
			continue
		}
		granting = p
		_, _ = srv.applyRefund(&p, p.AmountMinor, "", "", now)
		refunded++
		sub, _ = st.SubscriptionByUser(userID)
		if refunded < len(pays) && sub.CancelAtPeriodEnd {
			t.Fatalf("refund %d/%d cancelled legitimate subscription", refunded, len(pays))
		}
	}
	sub, _ = st.SubscriptionByUser(userID)
	if sub.PlanSlug != "pro" || !sub.CancelAtPeriodEnd || sub.PendingPlanSlug != "free" {
		t.Fatalf("refund must schedule Free at period end: %+v", sub)
	}
	if inv2, _ := st.InvoiceByID(inv.ID); inv2.Status != "refunded" {
		t.Fatalf("invoice status = %s, want refunded", inv2.Status)
	}
	// Dispute: immediate Free.
	srv.downgradeForRefundOrDispute(granting, now, true)
	if u, _ := st.UserByID(userID); u.PlanSlug != "free" {
		t.Fatalf("dispute must downgrade immediately, plan = %s", u.PlanSlug)
	}
}
