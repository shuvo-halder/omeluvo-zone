// Package billing holds payment-gateway adapters behind one interface.
//
// No real merchant credentials exist yet (Phase 4): every gateway is
// config-gated via env and reports Configured()=false until the owner
// supplies credentials. Nothing here fakes a live payment — the mock
// gateway is explicitly labelled, dev/test only, and disabled when
// APP_ENV=production.
package billing

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/config"
)

// ErrNotConfigured is returned when a gateway has no credentials in env.
var ErrNotConfigured = errors.New("gateway not configured")

// ErrRefundManualOnly means the gateway has no refund API in this
// integration (Nagad/manual/mock): the admin must move the money
// outside the panel and the refund is recorded as manual-only,
// never presented as a gateway refund (audit #9).
var ErrRefundManualOnly = errors.New("gateway refunds are manual-only for this gateway")

// ErrRefundMissingRef means the payment lacks the gateway-side
// reference a refund needs (Stripe payment_intent/charge, bKash
// trxID) — e.g. payments recorded before audit #9 captured it.
// The refund falls back to labelled manual.
var ErrRefundMissingRef = errors.New("payment has no gateway refund reference")

// CheckoutRequest describes one invoice payment attempt.
type CheckoutRequest struct {
	// PaymentID is our payment-attempt id; bKash/Nagad merchant order
	// ids append a suffix of it so every attempt is unique at the
	// gateway even when the same invoice is retried (#66).
	PaymentID      string
	InvoiceID      string
	InvoiceNumber  string
	UserID         string
	Email          string
	PlanSlug       string
	PlanName       string
	AmountMinor    int64  // cents (USD) / paisa (BDT)
	Currency       string // USD | BDT
	SuccessURL     string
	CancelURL      string
	CallbackURL    string // server callback (bKash/Nagad redirect target)
	IdempotencyKey string
}

// CheckoutResult is what the customer does next.
type CheckoutResult struct {
	RedirectURL  string // send the browser here (empty for manual)
	GatewayTxnID string // session/payment id at the gateway
	Instructions string // manual payment instructions
}

// VerifyResult is a server-side payment verification outcome.
type VerifyResult struct {
	Paid         bool
	AmountMinor  int64
	Currency     string
	GatewayTxnID string
	// GatewayPaymentRef is the refund reference (Stripe
	// payment_intent/charge id, bKash trxID), when the gateway
	// reports one during verification.
	GatewayPaymentRef string
	Raw               string
}

// RefundRequest describes one admin-initiated refund (audit #9).
type RefundRequest struct {
	// GatewayTxnID is the checkout reference (Stripe session id,
	// bKash paymentID).
	GatewayTxnID string
	// PaymentRef is the refund reference (Stripe pi_/ch_, bKash trxID).
	PaymentRef     string
	AmountMinor    int64
	Currency       string
	Reason         string
	IdempotencyKey string
}

// RefundResult is the gateway's refund outcome.
type RefundResult struct {
	GatewayRefundID string
	Status          string // gateway-reported status, e.g. succeeded|pending
	AmountMinor     int64
	Raw             string
}

// Refunder is implemented by gateways with a refund API (Stripe,
// bKash). Others return ErrRefundManualOnly via the admin handler's
// type assertion failing — see httpapi refund handling.
type Refunder interface {
	Refund(ctx context.Context, req RefundRequest) (RefundResult, error)
}

// Gateway is the adapter contract.
type Gateway interface {
	Name() string     // stripe | lemonsqueezy | paddle | bkash | nagad | manual | mock
	Currency() string // USD | BDT (manual: either, reported as "")
	Configured() bool
	CreateCheckout(ctx context.Context, req CheckoutRequest) (CheckoutResult, error)
	// VerifyPayment checks a payment server-side by gateway reference
	// (bKash paymentID, Nagad payment_ref_id). Stripe verifies via webhook.
	VerifyPayment(ctx context.Context, ref string) (VerifyResult, error)
}

// StatusQuerier is implemented by adapters that can look up a
// payment's status server-side by gateway reference (bKash query,
// Nagad verify). The stale-pending reconcile job (#66) queries those
// before expiring; webhook-only/manual/mock gateways do not implement
// it and their stale pending payments simply expire.
type StatusQuerier interface {
	SupportsStatusQuery() bool
}

// merchantOrderID builds the gateway-side merchant order/invoice id
// for one checkout attempt: the invoice number plus a suffix of the
// payment id, unique per attempt (#66). Retrying the same invoice
// must not reuse the previous attempt's merchant id (bKash/Nagad
// reject or confuse duplicate order ids). Falls back to the
// idempotency key suffix when no payment id was supplied.
func merchantOrderID(req CheckoutRequest) string {
	base := req.InvoiceNumber
	if base == "" {
		base = req.InvoiceID
	}
	suffix := alnumSuffix(req.PaymentID, 8)
	if suffix == "" {
		suffix = alnumSuffix(req.IdempotencyKey, 8)
	}
	if suffix == "" || strings.HasSuffix(base, "-"+suffix) {
		return base
	}
	return base + "-" + suffix
}

// alnumSuffix returns the last n alphanumeric characters of s.
func alnumSuffix(s string, n int) string {
	var b []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
			b = append(b, c)
		}
	}
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return string(b)
}

// Registry holds all adapters built from config.
type Registry struct {
	byName map[string]Gateway
	order  []string
}

// NewRegistry builds adapters from env config. httpClient may be nil.
func NewRegistry(cfg config.Config, httpClient *http.Client) *Registry {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}
	r := &Registry{byName: map[string]Gateway{}}
	for _, g := range []Gateway{
		&Stripe{cfg: cfg, http: httpClient},
		&LemonSqueezy{cfg: cfg, http: httpClient},
		&Paddle{cfg: cfg, http: httpClient},
		&Bkash{cfg: cfg, http: httpClient},
		&Nagad{cfg: cfg, http: httpClient},
		&Manual{cfg: cfg},
		&Mock{cfg: cfg},
	} {
		r.byName[g.Name()] = g
		r.order = append(r.order, g.Name())
	}
	return r
}

// Get returns an adapter by name.
func (r *Registry) Get(name string) (Gateway, bool) {
	g, ok := r.byName[name]
	return g, ok
}

// Status is the public/admin view of one gateway (no secrets).
type Status struct {
	Name       string `json:"name"`
	Currency   string `json:"currency"`
	Configured bool   `json:"configured"`
}

// Statuses lists every gateway with its configured flag.
func (r *Registry) Statuses() []Status {
	out := make([]Status, 0, len(r.order))
	for _, name := range r.order {
		g := r.byName[name]
		out = append(out, Status{Name: g.Name(), Currency: g.Currency(), Configured: g.Configured()})
	}
	return out
}

// AmountDecimal renders minor units as a decimal string ("599.00").
func AmountDecimal(minor int64) string {
	sign := ""
	if minor < 0 {
		sign, minor = "-", -minor
	}
	return fmt.Sprintf("%s%d.%02d", sign, minor/100, minor%100)
}

// ParseDecimalMinor parses "599.00" / "599" / "4.9" into minor units.
// Strict (#66): empty, signed (negative amounts must never parse as a
// payable amount), more than 2 decimal places (never silently
// truncated), non-digit characters and int64 overflow are all errors.
// Callers treat a parse error as amount 0, which the strict invoice
// check in verifyAndApply then rejects and audits.
func ParseDecimalMinor(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("invalid amount %q", s)
	}
	whole, frac, hasFrac := s, "", false
	if i := strings.IndexByte(s, '.'); i >= 0 {
		whole, frac, hasFrac = s[:i], s[i+1:], true
	}
	if whole == "" || hasFrac && (frac == "" || len(frac) > 2) {
		return 0, fmt.Errorf("invalid amount %q", s)
	}
	var wholeVal int64
	for i := 0; i < len(whole); i++ {
		c := whole[i]
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("invalid amount %q", s)
		}
		d := int64(c - '0')
		if wholeVal > (math.MaxInt64-d)/10 {
			return 0, fmt.Errorf("amount %q overflows", s)
		}
		wholeVal = wholeVal*10 + d
	}
	var fracVal int64
	for i := 0; i < len(frac); i++ {
		c := frac[i]
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("invalid amount %q", s)
		}
		fracVal = fracVal*10 + int64(c-'0')
	}
	if len(frac) == 1 {
		fracVal *= 10
	}
	if wholeVal > (math.MaxInt64-fracVal)/100 {
		return 0, fmt.Errorf("amount %q overflows", s)
	}
	return wholeVal*100 + fracVal, nil
}
