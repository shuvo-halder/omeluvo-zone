package httpapi

// Stripe dashboard refunds + disputes via webhook: charge.refunded
// cumulative delta, refund.updated dedupe, currency mismatch audit,
// replay safety, dispute flag on the payment.

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

func seedPaidStripePayment(t *testing.T) (*store.MemoryStore, http.Handler, store.Payment) {
	t.Helper()
	_, st, h := phase4Server(t)
	_, userID := registerUser(t, h, "refund@example.com")
	now := time.Now().UTC()
	invoice, err := st.CreateInvoice(store.Invoice{
		ID: auth.NewID(), UserID: userID, PlanSlug: "pro", AmountMinor: 499,
		Currency: "USD", Status: "paid", Gateway: "stripe",
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	payment := store.Payment{
		ID: auth.NewID(), InvoiceID: invoice.ID, UserID: userID, Gateway: "stripe",
		Currency: "USD", AmountMinor: 499, Status: "paid",
		GatewayTxnID: "cs_test_refund", GatewayPaymentRef: "pi_test_refund",
		IdempotencyKey: "stripe-refund-1", CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreatePayment(payment); err != nil {
		t.Fatal(err)
	}
	return st, h, payment
}

func TestStripeChargeRefundedWebhook(t *testing.T) {
	st, h, payment := seedPaidStripePayment(t)

	partial := []byte(`{"id":"evt_refund_1","type":"charge.refunded","data":{"object":{` +
		`"id":"ch_test_1","payment_intent":"pi_test_refund","amount":499,` +
		`"amount_refunded":200,"currency":"usd","refunds":{"data":[{"id":"re_test_1"}]}}}}`)
	if code := stripeWebhook(t, h, partial, "wrong-secret"); code != http.StatusBadRequest {
		t.Fatalf("bad signature: %d want 400", code)
	}
	if code := stripeWebhook(t, h, partial, "whsec_test"); code != http.StatusOK {
		t.Fatalf("partial refund webhook: %d", code)
	}
	got, _ := st.PaymentByID(payment.ID)
	if got.RefundAmountMinor != 200 || got.Status != "partially_refunded" ||
		got.RefundGatewayRef != "re_test_1" || got.RefundStatus != "gateway_refunded" {
		t.Fatalf("after partial refund: %+v", got)
	}
	// Replay same event: duplicate, no double count.
	if code := stripeWebhook(t, h, partial, "whsec_test"); code != http.StatusOK {
		t.Fatalf("replay: %d", code)
	}
	// refund.updated for the same refund: also a no-op.
	updated := []byte(`{"id":"evt_refund_2","type":"refund.updated","data":{"object":{` +
		`"id":"re_test_1","charge":"ch_test_1","payment_intent":"pi_test_refund",` +
		`"amount":200,"currency":"usd","status":"succeeded"}}}`)
	if code := stripeWebhook(t, h, updated, "whsec_test"); code != http.StatusOK {
		t.Fatalf("refund.updated: %d", code)
	}
	got, _ = st.PaymentByID(payment.ID)
	if got.RefundAmountMinor != 200 {
		t.Fatalf("double-counted refund: %+v", got)
	}

	// Second dashboard refund: cumulative 499 -> delta 299, full refund.
	full := []byte(`{"id":"evt_refund_3","type":"charge.refunded","data":{"object":{` +
		`"id":"ch_test_1","payment_intent":"pi_test_refund","amount":499,` +
		`"amount_refunded":499,"currency":"usd","refunds":{"data":[{"id":"re_test_2"}]}}}}`)
	if code := stripeWebhook(t, h, full, "whsec_test"); code != http.StatusOK {
		t.Fatalf("full refund webhook: %d", code)
	}
	got, _ = st.PaymentByID(payment.ID)
	if got.RefundAmountMinor != 499 || got.Status != "refunded" {
		t.Fatalf("after full refund: %+v", got)
	}
}

func TestStripeRefundCurrencyMismatchAndDispute(t *testing.T) {
	st, h, payment := seedPaidStripePayment(t)

	mismatch := []byte(`{"id":"evt_refund_eur","type":"charge.refunded","data":{"object":{` +
		`"id":"ch_test_1","payment_intent":"pi_test_refund","amount":499,` +
		`"amount_refunded":499,"currency":"eur","refunds":{"data":[{"id":"re_eur"}]}}}}`)
	if code := stripeWebhook(t, h, mismatch, "whsec_test"); code != http.StatusOK {
		t.Fatalf("mismatch webhook: %d", code)
	}
	got, _ := st.PaymentByID(payment.ID)
	if got.RefundAmountMinor != 0 || got.Status != "paid" {
		t.Fatalf("currency mismatch applied refund: %+v", got)
	}
	foundMismatchAudit := false
	for _, e := range st.AuditEntries() {
		if e.Action == "billing.stripe_refund_mismatch" {
			foundMismatchAudit = true
		}
	}
	if !foundMismatchAudit {
		t.Fatal("currency mismatch not audited")
	}

	dispute := []byte(fmt.Sprintf(`{"id":"evt_dispute_1","type":"charge.dispute.created","data":{"object":{` +
		`"id":"dp_test_1","charge":"ch_test_1","payment_intent":"pi_test_refund",` +
		`"amount":499,"currency":"usd","reason":"fraudulent","status":"needs_response"}}}`))
	if code := stripeWebhook(t, h, dispute, "whsec_test"); code != http.StatusOK {
		t.Fatalf("dispute webhook: %d", code)
	}
	got, _ = st.PaymentByID(payment.ID)
	if got.DisputeStatus != "disputed" || got.DisputeRef != "dp_test_1" || got.DisputedAt == nil {
		t.Fatalf("dispute flag missing: %+v", got)
	}
	if pj := paymentJSON(got); pj["dispute_status"] != "disputed" {
		t.Fatalf("payment JSON dispute flag: %v", pj)
	}

	closed := []byte(`{"id":"evt_dispute_2","type":"charge.dispute.closed","data":{"object":{` +
		`"id":"dp_test_1","charge":"ch_test_1","payment_intent":"pi_test_refund",` +
		`"amount":499,"currency":"usd","reason":"fraudulent","status":"won"}}}`)
	if code := stripeWebhook(t, h, closed, "whsec_test"); code != http.StatusOK {
		t.Fatalf("dispute closed webhook: %d", code)
	}
	got, _ = st.PaymentByID(payment.ID)
	if got.DisputeStatus != "dispute_closed:won" {
		t.Fatalf("dispute close not recorded: %+v", got)
	}
}
