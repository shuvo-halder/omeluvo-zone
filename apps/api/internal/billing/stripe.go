package billing

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/config"
)

// Stripe adapter: Checkout Sessions (one-time payment per invoice; the
// panel owns the subscription lifecycle) + signed webhooks.
// NOTE: Stripe merchant/payout eligibility for a Bangladesh-based owner
// is unverified — see docs/PHASE4.md (Paddle/Lemon Squeezy fallback).
type Stripe struct {
	cfg  config.Config
	http *http.Client
}

func (g *Stripe) Name() string     { return "stripe" }
func (g *Stripe) Currency() string { return "USD" }
func (g *Stripe) Configured() bool {
	// #64: without the webhook secret payments succeed at Stripe but
	// grants never land — report unconfigured instead.
	return g.cfg.StripeSecretKey != "" && g.cfg.StripeWebhookSecret != ""
}

func (g *Stripe) CreateCheckout(ctx context.Context, req CheckoutRequest) (CheckoutResult, error) {
	if !g.Configured() {
		return CheckoutResult{}, ErrNotConfigured
	}
	form := url.Values{}
	form.Set("mode", "payment")
	form.Set("success_url", req.SuccessURL)
	form.Set("cancel_url", req.CancelURL)
	form.Set("client_reference_id", req.InvoiceID)
	if req.Email != "" {
		form.Set("customer_email", req.Email)
	}
	form.Set("line_items[0][quantity]", "1")
	form.Set("line_items[0][price_data][currency]", strings.ToLower(req.Currency))
	form.Set("line_items[0][price_data][unit_amount]", strconv.FormatInt(req.AmountMinor, 10))
	form.Set("line_items[0][price_data][product_data][name]",
		fmt.Sprintf("Omeluvo Zone %s plan — invoice %s", req.PlanName, req.InvoiceNumber))
	form.Set("metadata[invoice_id]", req.InvoiceID)
	form.Set("metadata[user_id]", req.UserID)
	form.Set("metadata[plan_slug]", req.PlanSlug)
	form.Set("payment_intent_data[metadata][invoice_id]", req.InvoiceID)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		g.cfg.StripeAPIBase+"/v1/checkout/sessions", strings.NewReader(form.Encode()))
	if err != nil {
		return CheckoutResult{}, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+g.cfg.StripeSecretKey)
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if req.IdempotencyKey != "" {
		httpReq.Header.Set("Idempotency-Key", req.IdempotencyKey)
	}
	resp, err := g.http.Do(httpReq)
	if err != nil {
		return CheckoutResult{}, fmt.Errorf("stripe checkout: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return CheckoutResult{}, fmt.Errorf("stripe checkout: status %d: %s", resp.StatusCode, truncate(string(body), 300))
	}
	var session struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	if err := json.Unmarshal(body, &session); err != nil || session.URL == "" {
		return CheckoutResult{}, fmt.Errorf("stripe checkout: unexpected response")
	}
	return CheckoutResult{RedirectURL: session.URL, GatewayTxnID: session.ID}, nil
}

// VerifyPayment is webhook-driven for Stripe; direct lookup is not used.
func (g *Stripe) VerifyPayment(ctx context.Context, ref string) (VerifyResult, error) {
	return VerifyResult{}, fmt.Errorf("stripe payments are verified via webhook, not lookup")
}

// VerifyWebhookSignature checks a Stripe-Signature header
// (t=<unix>,v1=<hex hmac-sha256 of "t.payload">) with a 5-minute tolerance.
func VerifyWebhookSignature(payload []byte, header, secret string, now time.Time) error {
	if secret == "" {
		return ErrNotConfigured
	}
	var tsStr string
	var sigs []string
	for _, part := range strings.Split(header, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch kv[0] {
		case "t":
			tsStr = kv[1]
		case "v1":
			// Secret rotation sends several v1 signatures (#80):
			// any one matching is valid.
			sigs = append(sigs, kv[1])
		}
	}
	if tsStr == "" || len(sigs) == 0 {
		return fmt.Errorf("missing stripe signature parts")
	}
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid stripe signature timestamp")
	}
	if diff := now.Unix() - ts; diff > 300 || diff < -300 {
		return fmt.Errorf("stripe signature timestamp outside tolerance")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(tsStr + "."))
	mac.Write(payload)
	expected := hex.EncodeToString(mac.Sum(nil))
	for _, sig := range sigs {
		if hmac.Equal([]byte(expected), []byte(sig)) {
			return nil
		}
	}
	return fmt.Errorf("stripe signature mismatch")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// Refund creates a Stripe refund (POST /v1/refunds) against the
// payment_intent (or charge) captured from the webhook. A checkout
// session id alone cannot be refunded — payments recorded before the
// payment_intent was captured return ErrRefundMissingRef and the
// admin handler falls back to a labelled manual refund.
func (g *Stripe) Refund(ctx context.Context, req RefundRequest) (RefundResult, error) {
	if !g.Configured() {
		return RefundResult{}, ErrNotConfigured
	}
	form := url.Values{}
	switch {
	case strings.HasPrefix(req.PaymentRef, "pi_"):
		form.Set("payment_intent", req.PaymentRef)
	case strings.HasPrefix(req.PaymentRef, "ch_"):
		form.Set("charge", req.PaymentRef)
	default:
		return RefundResult{}, ErrRefundMissingRef
	}
	if req.AmountMinor > 0 {
		form.Set("amount", strconv.FormatInt(req.AmountMinor, 10))
	}
	form.Set("reason", "requested_by_customer")
	if req.Reason != "" {
		form.Set("metadata[reason]", truncate(req.Reason, 200))
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		g.cfg.StripeAPIBase+"/v1/refunds", strings.NewReader(form.Encode()))
	if err != nil {
		return RefundResult{}, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+g.cfg.StripeSecretKey)
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if req.IdempotencyKey != "" {
		httpReq.Header.Set("Idempotency-Key", req.IdempotencyKey)
	}
	resp, err := g.http.Do(httpReq)
	if err != nil {
		return RefundResult{}, fmt.Errorf("stripe refund: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return RefundResult{}, fmt.Errorf("stripe refund: status %d: %s", resp.StatusCode, truncate(string(body), 300))
	}
	var refund struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Amount int64  `json:"amount"`
	}
	if err := json.Unmarshal(body, &refund); err != nil || refund.ID == "" {
		return RefundResult{}, fmt.Errorf("stripe refund: unexpected response")
	}
	if refund.Status == "failed" || refund.Status == "canceled" {
		return RefundResult{}, fmt.Errorf("stripe refund %s: status %s", refund.ID, refund.Status)
	}
	return RefundResult{
		GatewayRefundID: refund.ID, Status: refund.Status,
		AmountMinor: refund.Amount, Raw: string(body),
	}, nil
}
