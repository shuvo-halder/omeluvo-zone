package httpapi

// Audit issue #4: every payment must verify amount AND currency
// exactly against the invoice; a completed-but-unpaid Stripe Checkout
// Session must grant nothing.

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/billing"
	"github.com/omeluvo-zone/api/internal/store"
)

// seedStripePayment creates a Free user with an open USD invoice and a
// pending Stripe payment for it. Returns store, handler, userID, invoice.
func seedStripePayment(t *testing.T, email, sessionID string) (*store.MemoryStore, http.Handler, string, store.Invoice) {
	t.Helper()
	_, st, h := phase4Server(t)
	_, userID := registerUser(t, h, email)
	now := time.Now().UTC()
	invoice, err := st.CreateInvoice(store.Invoice{
		ID: auth.NewID(), UserID: userID, PlanSlug: "pro", AmountMinor: 499,
		Currency: "USD", Status: "open", Gateway: "stripe",
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreatePayment(store.Payment{
		ID: auth.NewID(), InvoiceID: invoice.ID, UserID: userID, Gateway: "stripe",
		Currency: "USD", AmountMinor: 499, Status: "pending",
		GatewayTxnID: sessionID, IdempotencyKey: "seed-" + sessionID,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	return st, h, userID, invoice
}

func assertNotGranted(t *testing.T, st *store.MemoryStore, userID string, invoice store.Invoice) {
	t.Helper()
	user, _ := st.UserByID(userID)
	if user.PlanSlug != "free" {
		t.Fatalf("plan=%q, want free (nothing should have been granted)", user.PlanSlug)
	}
	inv, _ := st.InvoiceByID(invoice.ID)
	if inv.Status == "paid" {
		t.Fatalf("invoice marked paid: %+v", inv)
	}
}

func TestStripeUnpaidCompleteGrantsNothing(t *testing.T) {
	st, h, userID, invoice := seedStripePayment(t, "unpaid@example.com", "cs_unpaid")
	// Async payment method: session complete, payment_status unpaid,
	// correct amount/currency — the old code granted the plan here.
	payload := []byte(fmt.Sprintf(`{"id":"evt_unpaid","type":"checkout.session.completed","data":{"object":{"id":"cs_unpaid","status":"complete","payment_status":"unpaid","amount_total":499,"currency":"usd","metadata":{"invoice_id":%q}}}}`, invoice.ID))
	if code := stripeWebhook(t, h, payload, "whsec_test"); code != http.StatusOK {
		t.Fatalf("webhook: %d want 200", code)
	}
	assertNotGranted(t, st, userID, invoice)
	// Payment must not be failed either: async success may still come.
	payment, _ := st.PaymentByGatewayTxn("stripe", "cs_unpaid")
	if payment.Status != "pending" {
		t.Fatalf("payment status=%q want pending", payment.Status)
	}
}

func TestStripeAsyncPaymentSucceededGrants(t *testing.T) {
	st, h, userID, invoice := seedStripePayment(t, "async@example.com", "cs_async")
	unpaid := []byte(fmt.Sprintf(`{"id":"evt_async_1","type":"checkout.session.completed","data":{"object":{"id":"cs_async","status":"complete","payment_status":"unpaid","amount_total":499,"currency":"usd","metadata":{"invoice_id":%q}}}}`, invoice.ID))
	if code := stripeWebhook(t, h, unpaid, "whsec_test"); code != http.StatusOK {
		t.Fatalf("unpaid webhook: %d", code)
	}
	assertNotGranted(t, st, userID, invoice)
	succeeded := []byte(fmt.Sprintf(`{"id":"evt_async_2","type":"checkout.session.async_payment_succeeded","data":{"object":{"id":"cs_async","status":"complete","payment_status":"paid","amount_total":499,"currency":"usd","metadata":{"invoice_id":%q}}}}`, invoice.ID))
	if code := stripeWebhook(t, h, succeeded, "whsec_test"); code != http.StatusOK {
		t.Fatalf("async succeeded webhook: %d", code)
	}
	user, _ := st.UserByID(userID)
	if user.PlanSlug != "pro" {
		t.Fatalf("plan=%q want pro after async_payment_succeeded", user.PlanSlug)
	}
	inv, _ := st.InvoiceByID(invoice.ID)
	if inv.Status != "paid" {
		t.Fatalf("invoice status=%q want paid", inv.Status)
	}
}

func TestStripeAsyncPaymentFailedGrantsNothing(t *testing.T) {
	st, h, userID, invoice := seedStripePayment(t, "asyncfail@example.com", "cs_asyncfail")
	payload := []byte(fmt.Sprintf(`{"id":"evt_af","type":"checkout.session.async_payment_failed","data":{"object":{"id":"cs_asyncfail","status":"complete","payment_status":"unpaid","amount_total":499,"currency":"usd","metadata":{"invoice_id":%q}}}}`, invoice.ID))
	if code := stripeWebhook(t, h, payload, "whsec_test"); code != http.StatusOK {
		t.Fatalf("webhook: %d", code)
	}
	assertNotGranted(t, st, userID, invoice)
	payment, _ := st.PaymentByGatewayTxn("stripe", "cs_asyncfail")
	if payment.Status != "failed" {
		t.Fatalf("payment status=%q want failed", payment.Status)
	}
}

func TestStripeZeroAmountAndCurrencyMismatchRejected(t *testing.T) {
	// Paid but amount_total missing/0: old code skipped the amount check.
	st, h, userID, invoice := seedStripePayment(t, "zero@example.com", "cs_zero")
	payload := []byte(fmt.Sprintf(`{"id":"evt_zero","type":"checkout.session.completed","data":{"object":{"id":"cs_zero","status":"complete","payment_status":"paid","amount_total":0,"currency":"usd","metadata":{"invoice_id":%q}}}}`, invoice.ID))
	// #54: processing failure = 500, event unrecorded for retry.
	if code := stripeWebhook(t, h, payload, "whsec_test"); code != http.StatusInternalServerError {
		t.Fatalf("webhook: %d want 500", code)
	}
	assertNotGranted(t, st, userID, invoice)

	// Paid, right amount, wrong currency.
	st, h, userID, invoice = seedStripePayment(t, "eur@example.com", "cs_eur")
	payload = []byte(fmt.Sprintf(`{"id":"evt_eur","type":"checkout.session.completed","data":{"object":{"id":"cs_eur","status":"complete","payment_status":"paid","amount_total":499,"currency":"eur","metadata":{"invoice_id":%q}}}}`, invoice.ID))
	if code := stripeWebhook(t, h, payload, "whsec_test"); code != http.StatusInternalServerError {
		t.Fatalf("webhook: %d", code)
	}
	assertNotGranted(t, st, userID, invoice)

	// Paid, wrong amount.
	st, h, userID, invoice = seedStripePayment(t, "short@example.com", "cs_short")
	payload = []byte(fmt.Sprintf(`{"id":"evt_short","type":"checkout.session.completed","data":{"object":{"id":"cs_short","status":"complete","payment_status":"paid","amount_total":100,"currency":"usd","metadata":{"invoice_id":%q}}}}`, invoice.ID))
	if code := stripeWebhook(t, h, payload, "whsec_test"); code != http.StatusInternalServerError {
		t.Fatalf("webhook: %d", code)
	}
	assertNotGranted(t, st, userID, invoice)
}

// Direct verifyAndApply checks: the same strict gate guards the
// bKash/Nagad callback path (gatewayCallback -> verifyAndApply).
func TestVerifyAndApplyStrictAmountAndCurrency(t *testing.T) {
	cases := []struct {
		name string
		res  billing.VerifyResult
		want bool
	}{
		{"correct", billing.VerifyResult{Paid: true, AmountMinor: 59900, Currency: "BDT"}, true},
		{"zero amount", billing.VerifyResult{Paid: true, AmountMinor: 0, Currency: "BDT"}, false},
		{"missing amount and currency", billing.VerifyResult{Paid: true}, false},
		{"amount mismatch", billing.VerifyResult{Paid: true, AmountMinor: 100, Currency: "BDT"}, false},
		{"currency mismatch", billing.VerifyResult{Paid: true, AmountMinor: 59900, Currency: "USD"}, false},
		{"missing currency", billing.VerifyResult{Paid: true, AmountMinor: 59900}, false},
		{"not paid", billing.VerifyResult{Paid: false, AmountMinor: 59900, Currency: "BDT"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, st, h := phase4Server(t)
			_, userID := registerUser(t, h, "verify@example.com")
			now := time.Now().UTC()
			invoice, err := st.CreateInvoice(store.Invoice{
				ID: auth.NewID(), UserID: userID, PlanSlug: "pro", AmountMinor: 59900,
				Currency: "BDT", Status: "open", Gateway: "bkash",
				CreatedAt: now, UpdatedAt: now,
			})
			if err != nil {
				t.Fatal(err)
			}
			payment := store.Payment{
				ID: auth.NewID(), InvoiceID: invoice.ID, UserID: userID, Gateway: "bkash",
				Currency: "BDT", AmountMinor: 59900, Status: "pending",
				GatewayTxnID: "bkash-1", IdempotencyKey: "verify-1",
				CreatedAt: now, UpdatedAt: now,
			}
			if err := st.CreatePayment(payment); err != nil {
				t.Fatal(err)
			}
			if got := srv.verifyAndApply(payment, tc.res); got != tc.want {
				t.Fatalf("verifyAndApply=%v want %v", got, tc.want)
			}
			user, _ := st.UserByID(userID)
			inv, _ := st.InvoiceByID(invoice.ID)
			if tc.want && (user.PlanSlug != "pro" || inv.Status != "paid") {
				t.Fatalf("correct payment not applied: plan=%q invoice=%q", user.PlanSlug, inv.Status)
			}
			if !tc.want && (user.PlanSlug != "free" || inv.Status == "paid") {
				t.Fatalf("bad payment applied: plan=%q invoice=%q", user.PlanSlug, inv.Status)
			}
		})
	}
}
