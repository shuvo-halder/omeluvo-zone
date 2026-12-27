package httpapi

// Merchant-of-record webhooks (Lemon Squeezy + Paddle): signed
// payloads against the real handlers — grant, bad signature, amount
// mismatch, duplicate replay, refund. Fake payloads only; no real
// merchant account exists yet.

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

func seedGatewayPayment(t *testing.T, email, gateway, txnID string) (*store.MemoryStore, http.Handler, string, store.Invoice) {
	t.Helper()
	_, st, h := phase4Server(t)
	_, userID := registerUser(t, h, email)
	now := time.Now().UTC()
	invoice, err := st.CreateInvoice(store.Invoice{
		ID: auth.NewID(), UserID: userID, PlanSlug: "pro", AmountMinor: 499,
		Currency: "USD", Status: "open", Gateway: gateway,
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreatePayment(store.Payment{
		ID: auth.NewID(), InvoiceID: invoice.ID, UserID: userID, Gateway: gateway,
		Currency: "USD", AmountMinor: 499, Status: "pending",
		GatewayTxnID: txnID, IdempotencyKey: "seed-" + gateway + "-" + txnID,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	return st, h, userID, invoice
}

func lemonSqueezyWebhook(t *testing.T, h http.Handler, payload []byte, secret string) int {
	t.Helper()
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	req := httptest.NewRequest("POST", "/api/v1/webhooks/lemonsqueezy", bytes.NewReader(payload))
	req.Header.Set("X-Signature", hex.EncodeToString(mac.Sum(nil)))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func paddleWebhook(t *testing.T, h http.Handler, payload []byte, secret string) int {
	t.Helper()
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + ":"))
	mac.Write(payload)
	req := httptest.NewRequest("POST", "/api/v1/webhooks/paddle", bytes.NewReader(payload))
	req.Header.Set("Paddle-Signature", "ts="+ts+";h1="+hex.EncodeToString(mac.Sum(nil)))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func lsOrderPayload(invoiceID, status string, total int64) []byte {
	return []byte(fmt.Sprintf(
		`{"meta":{"event_name":"order_created","custom_data":{"user_id":"u1","invoice_id":%q,"plan_slug":"pro"}},"data":{"id":"777","type":"orders","attributes":{"status":%q,"total":%d,"currency":"USD"}}}`,
		invoiceID, status, total))
}

func TestLemonSqueezyWebhookGrantReplayAndRefund(t *testing.T) {
	st, h, userID, invoice := seedGatewayPayment(t, "ls@example.com", "lemonsqueezy", "chk_1")

	// Bad signature: rejected, nothing granted.
	if code := lemonSqueezyWebhook(t, h, lsOrderPayload(invoice.ID, "paid", 499), "wrong"); code != http.StatusBadRequest {
		t.Fatalf("bad signature: %d want 400", code)
	}
	assertNotGranted(t, st, userID, invoice)

	// Amount mismatch: grant rejected by strict check; 500 so the
	// gateway retries and the event stays unrecorded (#54).
	if code := lemonSqueezyWebhook(t, h, lsOrderPayload(invoice.ID, "paid", 100), "ls_whsec"); code != http.StatusInternalServerError {
		t.Fatalf("mismatch webhook: %d", code)
	}
	assertNotGranted(t, st, userID, invoice)

	// Correct paid order grants. (Different total => different dedupe
	// key, so the corrected event still applies.)
	if code := lemonSqueezyWebhook(t, h, lsOrderPayload(invoice.ID, "paid", 499), "ls_whsec"); code != http.StatusOK {
		t.Fatalf("paid webhook: %d", code)
	}
	user, _ := st.UserByID(userID)
	if user.PlanSlug != "pro" {
		t.Fatalf("plan=%q want pro", user.PlanSlug)
	}
	payment, _ := st.PaymentByGatewayTxn("lemonsqueezy", "chk_1")
	if payment.Status != "paid" || payment.GatewayPaymentRef != "777" {
		t.Fatalf("payment %+v", payment)
	}

	// Duplicate replay: idempotent no-op.
	if code := lemonSqueezyWebhook(t, h, lsOrderPayload(invoice.ID, "paid", 499), "ls_whsec"); code != http.StatusOK {
		t.Fatalf("replay webhook: %d", code)
	}
	payment, _ = st.PaymentByGatewayTxn("lemonsqueezy", "chk_1")
	if payment.Status != "paid" || payment.RefundAmountMinor != 0 {
		t.Fatalf("after replay %+v", payment)
	}

	// Full refund event records through the refund bookkeeping.
	refund := []byte(fmt.Sprintf(
		`{"meta":{"event_name":"order_refunded","custom_data":{"invoice_id":%q}},"data":{"id":"777","type":"orders","attributes":{"status":"refunded","total":499,"refunded_amount":499,"currency":"USD"}}}`,
		invoice.ID))
	if code := lemonSqueezyWebhook(t, h, refund, "ls_whsec"); code != http.StatusOK {
		t.Fatalf("refund webhook: %d", code)
	}
	payment, _ = st.PaymentByGatewayTxn("lemonsqueezy", "chk_1")
	if payment.Status != "refunded" || payment.RefundAmountMinor != 499 ||
		payment.RefundStatus != "gateway_refunded" {
		t.Fatalf("after refund %+v", payment)
	}
	inv, _ := st.InvoiceByID(invoice.ID)
	if inv.Status != "refunded" {
		t.Fatalf("invoice status=%q want refunded", inv.Status)
	}
	// Refund replay does not double-apply.
	if code := lemonSqueezyWebhook(t, h, refund, "ls_whsec"); code != http.StatusOK {
		t.Fatalf("refund replay: %d", code)
	}
	payment, _ = st.PaymentByGatewayTxn("lemonsqueezy", "chk_1")
	if payment.RefundAmountMinor != 499 {
		t.Fatalf("refund double-applied %+v", payment)
	}
}

func paddleTxnPayload(eventID, invoiceID, status, grandTotal string) []byte {
	return []byte(fmt.Sprintf(
		`{"event_id":%q,"event_type":"transaction.completed","data":{"id":"txn_01","status":%q,"currency_code":"USD","custom_data":{"user_id":"u1","invoice_id":%q,"plan_slug":"pro"},"details":{"totals":{"grand_total":%q}}}}`,
		eventID, status, invoiceID, grandTotal))
}

func TestPaddleWebhookGrantReplayAndRefund(t *testing.T) {
	st, h, userID, invoice := seedGatewayPayment(t, "paddle@example.com", "paddle", "txn_01")

	if code := paddleWebhook(t, h, paddleTxnPayload("evt_p1", invoice.ID, "completed", "499"), "wrong"); code != http.StatusBadRequest {
		t.Fatalf("bad signature: %d want 400", code)
	}
	assertNotGranted(t, st, userID, invoice)

	// Amount mismatch (tax added on top, say): strict check rejects,
	// 500 for gateway retry (#54).
	if code := paddleWebhook(t, h, paddleTxnPayload("evt_p2", invoice.ID, "completed", "549"), "pdl_whsec"); code != http.StatusInternalServerError {
		t.Fatalf("mismatch webhook: %d", code)
	}
	assertNotGranted(t, st, userID, invoice)

	if code := paddleWebhook(t, h, paddleTxnPayload("evt_p3", invoice.ID, "completed", "499"), "pdl_whsec"); code != http.StatusOK {
		t.Fatalf("paid webhook: %d", code)
	}
	user, _ := st.UserByID(userID)
	if user.PlanSlug != "pro" {
		t.Fatalf("plan=%q want pro", user.PlanSlug)
	}

	// Duplicate event_id replay: idempotent.
	if code := paddleWebhook(t, h, paddleTxnPayload("evt_p3", invoice.ID, "completed", "499"), "pdl_whsec"); code != http.StatusOK {
		t.Fatalf("replay webhook: %d", code)
	}

	// Approved refund adjustment records; created+updated for the same
	// adjustment must not double-apply.
	adj := func(eventID, eventType string) []byte {
		return []byte(fmt.Sprintf(
			`{"event_id":%q,"event_type":%q,"data":{"id":"adj_1","action":"refund","status":"approved","transaction_id":"txn_01","totals":{"total":"499"}}}`,
			eventID, eventType))
	}
	if code := paddleWebhook(t, h, adj("evt_p4", "adjustment.created"), "pdl_whsec"); code != http.StatusOK {
		t.Fatalf("adjustment webhook: %d", code)
	}
	if code := paddleWebhook(t, h, adj("evt_p5", "adjustment.updated"), "pdl_whsec"); code != http.StatusOK {
		t.Fatalf("adjustment updated webhook: %d", code)
	}
	payment, _ := st.PaymentByGatewayTxn("paddle", "txn_01")
	if payment.Status != "refunded" || payment.RefundAmountMinor != 499 ||
		payment.RefundGatewayRef != "adj_1" {
		t.Fatalf("after refund %+v", payment)
	}
}
