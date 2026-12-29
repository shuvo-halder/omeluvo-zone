package httpapi

// Regression tests for billing audit #75/#76/#80.

import (
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

// failingSubStore fails SaveSubscription to prove downgradeToFree
// does not ignore the error (#75).
type failingSubStore struct {
	store.Store
	err error
}

func (f failingSubStore) SaveSubscription(store.Subscription) error { return f.err }

func TestDowngradeToFreeSaveErrorNotIgnored(t *testing.T) {
	srv, st, h := phase4Server(t)
	_, userID := registerUser(t, h, "downgrade-fail@example.com")
	user, _ := st.UserByID(userID)
	// Put the user on pro first so a silent failure would be visible.
	_ = st.UpdateUserPlan(userID, "pro")
	user.PlanSlug = "pro"
	sub := srv.ensureSubscription(user)
	srv.store = failingSubStore{Store: st, err: errors.New("db down")}
	if srv.downgradeToFree(sub, user, time.Now().UTC(), "refunded") {
		t.Fatal("downgradeToFree reported success despite SaveSubscription error")
	}
	if u, _ := st.UserByID(userID); u.PlanSlug != "pro" {
		t.Fatalf("user plan changed to %q despite failed subscription save", u.PlanSlug)
	}
	found := false
	for _, e := range st.AuditEntries() {
		if e.Action == "billing.downgrade_failed" {
			found = true
		}
		if e.Action == "billing.downgraded_to_free" {
			t.Fatal("success audit written despite failed downgrade")
		}
	}
	if !found {
		t.Fatal("missing billing.downgrade_failed audit alarm")
	}
}

// seedPaidCoveringPayment creates a paid invoice+payment for planSlug
// created at `at` (covering a period starting around then).
func seedPaidCoveringPayment(t *testing.T, st *store.MemoryStore, userID, planSlug, currency string, amount int64, at time.Time, status string) (store.Invoice, store.Payment) {
	t.Helper()
	inv, err := st.CreateInvoice(store.Invoice{
		ID: auth.NewID(), UserID: userID, PlanSlug: planSlug, AmountMinor: amount,
		Currency: currency, Status: "paid", Gateway: "stripe",
		IdempotencyKey: "inv-" + auth.NewID(), CreatedAt: at, UpdatedAt: at,
	})
	if err != nil {
		t.Fatal(err)
	}
	pay := store.Payment{
		ID: auth.NewID(), InvoiceID: inv.ID, UserID: userID, Gateway: "stripe",
		Currency: currency, AmountMinor: amount, Status: status,
		GatewayTxnID: "cs_" + auth.NewID(), GatewayPaymentRef: "pi_" + auth.NewID(),
		IdempotencyKey: "pay-" + auth.NewID(), CreatedAt: at, UpdatedAt: at,
	}
	if status == "refunded" {
		pay.RefundAmountMinor = amount
		pay.RefundStatus = "gateway_refunded"
	}
	if err := st.CreatePayment(pay); err != nil {
		t.Fatal(err)
	}
	return inv, pay
}

func auditCount(st *store.MemoryStore, action string) int {
	n := 0
	for _, e := range st.AuditEntries() {
		if e.Action == action {
			n++
		}
	}
	return n
}

// #76(a): no proration credit after a full refund of the current
// period (double-dip); a legitimate covering payment keeps credit.
func TestProrationNoCreditAfterFullRefund(t *testing.T) {
	_, st, h := phase4Server(t)
	now := time.Now().UTC()
	token, userID := registerUser(t, h, "double-dip@example.com")
	start, end := now.Add(-15*24*time.Hour), now.Add(15*24*time.Hour)
	seedActiveSubscription(t, st, userID, "pro", "BDT", start, end)
	seedPaidCoveringPayment(t, st, userID, "pro", "BDT", 59900, start, "refunded")
	sub, _ := st.SubscriptionByUser(userID)
	sub.CancelAtPeriodEnd = true
	sub.PendingPlanSlug = "free"
	if err := st.SaveSubscription(sub); err != nil {
		t.Fatal(err)
	}
	code, body := doJSON(t, h, "POST", "/api/v1/billing/checkout", token, map[string]any{
		"plan_slug": "team", "gateway": "manual", "currency": "BDT", "idempotency_key": "dip-1"})
	if code != http.StatusCreated || body["proration_credit_minor"] != float64(0) {
		t.Fatalf("refunded period must earn no credit: %d %v", code, body)
	}
	if inv, _ := body["invoice"].(map[string]any); inv["amount_minor"] != float64(149900) {
		t.Fatalf("invoice amount=%v want full 149900", inv["amount_minor"])
	}

	// Duplicate-charge refund: legitimate payment still covers, so
	// credit applies (capped at net paid).
	token2, user2 := registerUser(t, h, "dip-legit@example.com")
	seedActiveSubscription(t, st, user2, "pro", "BDT", start, end)
	seedPaidCoveringPayment(t, st, user2, "pro", "BDT", 59900, start, "refunded")
	seedPaidCoveringPayment(t, st, user2, "pro", "BDT", 59900, start, "paid")
	code, body = doJSON(t, h, "POST", "/api/v1/billing/checkout", token2, map[string]any{
		"plan_slug": "team", "gateway": "manual", "currency": "BDT", "idempotency_key": "dip-2"})
	if code != http.StatusCreated || body["proration_credit_minor"] != float64(29950) {
		t.Fatalf("legit covering payment must keep credit: %d %v", code, body)
	}
}

// #76(b): refunding a duplicate payment must not cancel the
// legitimate subscription or refund its invoice.
func TestDuplicatePaymentRefundKeepsSubscription(t *testing.T) {
	srv, st, h := phase4Server(t)
	now := time.Now().UTC()
	_, userID := registerUser(t, h, "dup-refund@example.com")
	start, end := now.Add(-24*time.Hour), now.Add(29*24*time.Hour)
	seedActiveSubscription(t, st, userID, "pro", "USD", start, end)
	inv, granting := seedPaidCoveringPayment(t, st, userID, "pro", "USD", 499, start, "paid")
	dup := store.Payment{
		ID: auth.NewID(), InvoiceID: inv.ID, UserID: userID, Gateway: "stripe",
		Currency: "USD", AmountMinor: 499, Status: "paid",
		GatewayTxnID: "cs_dup", GatewayPaymentRef: "pi_dup",
		IdempotencyKey: "pay-dup", CreatedAt: start, UpdatedAt: start,
	}
	if err := st.CreatePayment(dup); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.applyRefund(&dup, 499, "", "re_dup", now); err != nil {
		t.Fatal(err)
	}
	sub, _ := st.SubscriptionByUser(userID)
	if sub.PlanSlug != "pro" || sub.Status != "active" || sub.CancelAtPeriodEnd {
		t.Fatalf("duplicate refund cancelled legitimate subscription: %+v", sub)
	}
	if got, _ := st.InvoiceByID(inv.ID); got.Status != "paid" {
		t.Fatalf("invoice status=%q want paid (legit payment remains)", got.Status)
	}
	if auditCount(st, "billing.downgrade_skipped_legit_payment") != 1 {
		t.Fatal("missing downgrade_skipped_legit_payment audit")
	}
	// Refunding the legitimate payment does schedule the downgrade.
	if _, err := srv.applyRefund(&granting, 499, "", "re_legit", now); err != nil {
		t.Fatal(err)
	}
	sub, _ = st.SubscriptionByUser(userID)
	if !sub.CancelAtPeriodEnd || sub.PendingPlanSlug != "free" {
		t.Fatalf("legit refund must schedule Free: %+v", sub)
	}
	if got, _ := st.InvoiceByID(inv.ID); got.Status != "refunded" {
		t.Fatalf("invoice status=%q want refunded", got.Status)
	}
}

// #76: a renewal invoice paid after its period ended grants
// now..now+1mo, not a past period.
func TestLateRenewalInvoiceGrantsFreshPeriod(t *testing.T) {
	srv, st, h := phase4Server(t)
	now := time.Now().UTC()
	_, userID := registerUser(t, h, "late-renewal@example.com")
	seedActiveSubscription(t, st, userID, "pro", "USD",
		now.Add(-40*24*time.Hour), now.Add(-10*24*time.Hour))
	ps, pe := now.Add(-40*24*time.Hour), now.Add(-10*24*time.Hour)
	inv, err := st.CreateInvoice(store.Invoice{
		ID: auth.NewID(), UserID: userID, PlanSlug: "pro", AmountMinor: 499,
		Currency: "USD", Status: "open", Gateway: "stripe",
		PeriodStart: &ps, PeriodEnd: &pe,
		IdempotencyKey: "inv-late", CreatedAt: ps, UpdatedAt: ps,
	})
	if err != nil {
		t.Fatal(err)
	}
	pay := store.Payment{
		ID: auth.NewID(), InvoiceID: inv.ID, UserID: userID, Gateway: "stripe",
		Currency: "USD", AmountMinor: 499, Status: "pending",
		IdempotencyKey: "pay-late", CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreatePayment(pay); err != nil {
		t.Fatal(err)
	}
	if !srv.applyPaidInvoice(inv, pay, now) {
		t.Fatal("late renewal should grant")
	}
	sub, _ := st.SubscriptionByUser(userID)
	if sub.CurrentPeriodStart == nil || sub.CurrentPeriodStart.Before(now.Add(-time.Minute)) ||
		sub.CurrentPeriodEnd == nil || !sub.CurrentPeriodEnd.After(now.AddDate(0, 1, -1)) {
		t.Fatalf("late renewal granted past period: start=%v end=%v now=%v",
			sub.CurrentPeriodStart, sub.CurrentPeriodEnd, now)
	}
}

// #76: payment_intent.succeeded duplicate delivery is a success
// no-op (lookup by gateway ref); ambiguous pending fallback fails
// for retry instead of picking an arbitrary payment.
func TestStripePaymentIntentDuplicateAndAmbiguous(t *testing.T) {
	_, st, h := phase4Server(t)
	now := time.Now().UTC()
	_, userID := registerUser(t, h, "pi-dup@example.com")
	inv, err := st.CreateInvoice(store.Invoice{
		ID: auth.NewID(), UserID: userID, PlanSlug: "pro", AmountMinor: 499,
		Currency: "USD", Status: "open", Gateway: "stripe",
		IdempotencyKey: "inv-pi", CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	pay := store.Payment{
		ID: auth.NewID(), InvoiceID: inv.ID, UserID: userID, Gateway: "stripe",
		Currency: "USD", AmountMinor: 499, Status: "pending",
		GatewayTxnID: "cs_pi", GatewayPaymentRef: "pi_dup1",
		IdempotencyKey: "pay-pi", CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreatePayment(pay); err != nil {
		t.Fatal(err)
	}
	piEvent := func(id string) []byte {
		return []byte(fmt.Sprintf(`{"id":%q,"type":"payment_intent.succeeded","data":{"object":{"id":"pi_dup1","status":"succeeded","amount_received":499,"currency":"usd","metadata":{"invoice_id":%q}}}}`, id, inv.ID))
	}
	if code := stripeWebhook(t, h, piEvent("evt_pi_1"), "whsec_test"); code != http.StatusOK {
		t.Fatalf("first PI webhook: %d", code)
	}
	sub1, _ := st.SubscriptionByUser(userID)
	if sub1.PlanSlug != "pro" {
		t.Fatalf("plan=%q want pro", sub1.PlanSlug)
	}
	// Duplicate delivery, new event id: 200, no double-charge alarm,
	// no period extension.
	if code := stripeWebhook(t, h, piEvent("evt_pi_2"), "whsec_test"); code != http.StatusOK {
		t.Fatalf("duplicate PI webhook: %d want 200", code)
	}
	if auditCount(st, "billing.double_charge") != 0 {
		t.Fatal("duplicate PI delivery raised double_charge alarm")
	}
	sub2, _ := st.SubscriptionByUser(userID)
	if !sub2.CurrentPeriodEnd.Equal(*sub1.CurrentPeriodEnd) {
		t.Fatalf("duplicate PI extended period: %v -> %v", sub1.CurrentPeriodEnd, sub2.CurrentPeriodEnd)
	}

	// Ambiguous: two pending attempts, PI ref unknown -> 500 retry,
	// neither payment marked paid, no grant.
	_, user2 := registerUser(t, h, "pi-ambig@example.com")
	inv2, err := st.CreateInvoice(store.Invoice{
		ID: auth.NewID(), UserID: user2, PlanSlug: "pro", AmountMinor: 499,
		Currency: "USD", Status: "open", Gateway: "stripe",
		IdempotencyKey: "inv-pi2", CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := st.CreatePayment(store.Payment{
			ID: auth.NewID(), InvoiceID: inv2.ID, UserID: user2, Gateway: "stripe",
			Currency: "USD", AmountMinor: 499, Status: "pending",
			GatewayTxnID:   fmt.Sprintf("cs_ambig_%d", i),
			IdempotencyKey: fmt.Sprintf("pay-ambig-%d", i), CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	ambig := []byte(fmt.Sprintf(`{"id":"evt_pi_ambig","type":"payment_intent.succeeded","data":{"object":{"id":"pi_unknown","status":"succeeded","amount_received":499,"currency":"usd","metadata":{"invoice_id":%q}}}}`, inv2.ID))
	if code := stripeWebhook(t, h, ambig, "whsec_test"); code != http.StatusInternalServerError {
		t.Fatalf("ambiguous PI webhook: %d want 500 (retry)", code)
	}
	for _, p := range st.ListPaymentsByInvoice(inv2.ID) {
		if p.Status != "pending" {
			t.Fatalf("arbitrary pending payment was marked %q", p.Status)
		}
	}
	if u, _ := st.UserByID(user2); u.PlanSlug != "free" {
		t.Fatalf("ambiguous PI granted plan %q", u.PlanSlug)
	}
}

// #76: concurrent delivery of the SAME granting payment grants once
// with no false double-charge alarm.
func TestConcurrentSamePaymentNoFalseDoubleCharge(t *testing.T) {
	srv, st, h := phase4Server(t)
	now := time.Now().UTC()
	_, userID := registerUser(t, h, "same-pay-race@example.com")
	inv, err := st.CreateInvoice(store.Invoice{
		ID: auth.NewID(), UserID: userID, PlanSlug: "pro", AmountMinor: 499,
		Currency: "USD", Status: "open", Gateway: "stripe",
		IdempotencyKey: "inv-race", CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	pay := store.Payment{
		ID: auth.NewID(), InvoiceID: inv.ID, UserID: userID, Gateway: "stripe",
		Currency: "USD", AmountMinor: 499, Status: "pending",
		IdempotencyKey: "pay-race", CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreatePayment(pay); err != nil {
		t.Fatal(err)
	}
	grants := make([]bool, 4)
	var wg sync.WaitGroup
	for i := range grants {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			grants[i] = srv.applyPaidInvoice(inv, pay, now)
		}(i)
	}
	wg.Wait()
	won := 0
	for _, g := range grants {
		if g {
			won++
		}
	}
	if won != 1 {
		t.Fatalf("grants=%d want 1", won)
	}
	if auditCount(st, "billing.double_charge") != 0 {
		t.Fatal("concurrent same-payment delivery raised false double_charge alarm")
	}
}

// #76: dispute downgrade is tied to the granting period and a won
// dispute restores the plan.
func TestDisputeTieToPeriodAndRestoreOnWon(t *testing.T) {
	_, st, h := phase4Server(t)
	now := time.Now().UTC()
	_, userID := registerUser(t, h, "dispute-restore@example.com")
	start, end := now.Add(-24*time.Hour), now.Add(29*24*time.Hour)
	seedActiveSubscription(t, st, userID, "pro", "USD", start, end)
	_, pay := seedPaidCoveringPayment(t, st, userID, "pro", "USD", 499, start, "paid")
	dispute := func(id, typ, status string) []byte {
		return []byte(fmt.Sprintf(`{"id":%q,"type":%q,"data":{"object":{"id":"dp_1","charge":"ch_1","payment_intent":%q,"amount":499,"currency":"usd","reason":"fraudulent","status":%q}}}`,
			id, typ, pay.GatewayPaymentRef, status))
	}
	if code := stripeWebhook(t, h, dispute("evt_dp_1", "charge.dispute.created", "needs_response"), "whsec_test"); code != http.StatusOK {
		t.Fatalf("dispute created: %d", code)
	}
	if u, _ := st.UserByID(userID); u.PlanSlug != "free" {
		t.Fatalf("dispute must downgrade immediately, plan=%q", u.PlanSlug)
	}
	if code := stripeWebhook(t, h, dispute("evt_dp_2", "charge.dispute.closed", "won"), "whsec_test"); code != http.StatusOK {
		t.Fatalf("dispute closed won: %d", code)
	}
	sub, _ := st.SubscriptionByUser(userID)
	if sub.PlanSlug != "pro" || sub.Status != "active" || sub.CurrentPeriodEnd == nil ||
		!sub.CurrentPeriodEnd.After(now) {
		t.Fatalf("won dispute must restore plan: %+v", sub)
	}
	if u, _ := st.UserByID(userID); u.PlanSlug != "pro" {
		t.Fatalf("user plan=%q want pro after restore", u.PlanSlug)
	}

	// Dispute on an OLD period's payment must not cancel the
	// current period.
	_, user2 := registerUser(t, h, "dispute-old@example.com")
	seedActiveSubscription(t, st, user2, "pro", "USD", start, end)
	seedPaidCoveringPayment(t, st, user2, "pro", "USD", 499, start, "paid")
	_, oldPay := seedPaidCoveringPayment(t, st, user2, "pro", "USD", 499, now.Add(-40*24*time.Hour), "paid")
	oldDispute := []byte(fmt.Sprintf(`{"id":"evt_dp_old","type":"charge.dispute.created","data":{"object":{"id":"dp_old","charge":"ch_old","payment_intent":%q,"amount":499,"currency":"usd","reason":"fraudulent","status":"needs_response"}}}`,
		oldPay.GatewayPaymentRef))
	if code := stripeWebhook(t, h, oldDispute, "whsec_test"); code != http.StatusOK {
		t.Fatalf("old dispute: %d", code)
	}
	if u, _ := st.UserByID(user2); u.PlanSlug != "pro" {
		t.Fatalf("old-period dispute cancelled current plan: %q", u.PlanSlug)
	}
}

// #76: replayed partial refund (same refund id, new event ids) and
// the charge.refunded echo must not double-count.
func TestReplayedPartialRefundNoDoubleCount(t *testing.T) {
	st, h, payment := seedPaidStripePayment(t)
	refundUpdated := func(eventID, refundID string, amount int) []byte {
		return []byte(fmt.Sprintf(`{"id":%q,"type":"refund.updated","data":{"object":{"id":%q,"charge":"ch_test_1","payment_intent":"pi_test_refund","amount":%d,"currency":"usd","status":"succeeded"}}}`,
			eventID, refundID, amount))
	}
	for _, ev := range []string{"evt_re_1", "evt_re_2", "evt_re_3"} {
		if code := stripeWebhook(t, h, refundUpdated(ev, "re_x", 200), "whsec_test"); code != http.StatusOK {
			t.Fatalf("refund.updated %s: %d", ev, code)
		}
	}
	if got, _ := st.PaymentByID(payment.ID); got.RefundAmountMinor != 200 {
		t.Fatalf("replayed partial refund double-counted: %d want 200", got.RefundAmountMinor)
	}
	// charge.refunded echo of the same cumulative total: no-op.
	echo := []byte(`{"id":"evt_re_echo","type":"charge.refunded","data":{"object":{"id":"ch_test_1","payment_intent":"pi_test_refund","amount":499,"amount_refunded":200,"currency":"usd","refunds":{"data":[{"id":"re_x"}]}}}}`)
	if code := stripeWebhook(t, h, echo, "whsec_test"); code != http.StatusOK {
		t.Fatalf("charge.refunded echo: %d", code)
	}
	if got, _ := st.PaymentByID(payment.ID); got.RefundAmountMinor != 200 {
		t.Fatalf("charge.refunded echo double-counted: %d want 200", got.RefundAmountMinor)
	}
	// A genuinely new partial refund still books.
	if code := stripeWebhook(t, h, refundUpdated("evt_re_4", "re_y", 100), "whsec_test"); code != http.StatusOK {
		t.Fatalf("second refund: %d", code)
	}
	if got, _ := st.PaymentByID(payment.ID); got.RefundAmountMinor != 300 || got.Status != "partially_refunded" {
		t.Fatalf("second partial refund: %+v", got)
	}
}
