package billing

import (
	"context"
	"fmt"

	"github.com/omeluvo-zone/api/internal/config"
)

// Manual payment: customer pays by bank transfer / mobile banking outside
// the panel quoting the invoice number; an admin marks the invoice paid.
// Always available as the fallback while merchant accounts are pending.
type Manual struct{ cfg config.Config }

func (g *Manual) Name() string     { return "manual" }
func (g *Manual) Currency() string { return "" } // BDT or USD
func (g *Manual) Configured() bool { return true }

func (g *Manual) CreateCheckout(ctx context.Context, req CheckoutRequest) (CheckoutResult, error) {
	instructions := g.cfg.ManualPaymentInstructions
	if instructions == "" {
		instructions = "Pay by bank transfer or mobile banking and quote your invoice number as the reference. " +
			"An admin will confirm the payment and activate your plan."
	}
	return CheckoutResult{
		GatewayTxnID: "manual-" + req.InvoiceNumber,
		Instructions: fmt.Sprintf("%s\nReference: %s\nAmount: %s %s",
			instructions, req.InvoiceNumber, AmountDecimal(req.AmountMinor), req.Currency),
	}, nil
}

func (g *Manual) VerifyPayment(ctx context.Context, ref string) (VerifyResult, error) {
	return VerifyResult{}, fmt.Errorf("manual payments are confirmed by an admin, not verified online")
}

// Mock gateway: dev/test only, clearly labelled. Disabled unless
// BILLING_MOCK_ENABLED=true AND APP_ENV is not production. It never
// represents a real payment.
type Mock struct{ cfg config.Config }

func (g *Mock) Name() string     { return "mock" }
func (g *Mock) Currency() string { return "" }
func (g *Mock) Configured() bool {
	return g.cfg.BillingMockEnabled && g.cfg.AppEnv != "production"
}

func (g *Mock) CreateCheckout(ctx context.Context, req CheckoutRequest) (CheckoutResult, error) {
	if !g.Configured() {
		return CheckoutResult{}, ErrNotConfigured
	}
	return CheckoutResult{
		RedirectURL:  req.SuccessURL,
		GatewayTxnID: "mock-" + req.InvoiceID,
		Instructions: "MOCK checkout (dev/test only) — no real money moves.",
	}, nil
}

func (g *Mock) VerifyPayment(ctx context.Context, ref string) (VerifyResult, error) {
	if !g.Configured() {
		return VerifyResult{}, ErrNotConfigured
	}
	return VerifyResult{Paid: true, GatewayTxnID: ref, Raw: `{"mock":true}`}, nil
}
