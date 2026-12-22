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
	"net/http"
	"time"

	"github.com/omeluvo-zone/api/internal/config"
)

// ErrNotConfigured is returned when a gateway has no credentials in env.
var ErrNotConfigured = errors.New("gateway not configured")

// CheckoutRequest describes one invoice payment attempt.
type CheckoutRequest struct {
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
	Raw          string
}

// Gateway is the adapter contract.
type Gateway interface {
	Name() string     // stripe | bkash | nagad | manual | mock
	Currency() string // USD | BDT (manual: either, reported as "")
	Configured() bool
	CreateCheckout(ctx context.Context, req CheckoutRequest) (CheckoutResult, error)
	// VerifyPayment checks a payment server-side by gateway reference
	// (bKash paymentID, Nagad payment_ref_id). Stripe verifies via webhook.
	VerifyPayment(ctx context.Context, ref string) (VerifyResult, error)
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

// ParseDecimalMinor parses "599.00" / "599" into minor units.
func ParseDecimalMinor(s string) (int64, error) {
	var whole, frac int64
	var fracStr string
	n, err := fmt.Sscanf(s, "%d.%s", &whole, &fracStr)
	if err != nil && n == 0 {
		return 0, fmt.Errorf("invalid amount %q", s)
	}
	if n == 2 {
		for len(fracStr) < 2 {
			fracStr += "0"
		}
		if len(fracStr) > 2 {
			fracStr = fracStr[:2]
		}
		if _, err := fmt.Sscanf(fracStr, "%d", &frac); err != nil {
			return 0, fmt.Errorf("invalid amount %q", s)
		}
	}
	return whole*100 + frac, nil
}
