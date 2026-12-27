package billing

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/omeluvo-zone/api/internal/config"
)

// Lemon Squeezy adapter: merchant-of-record fallback if Stripe is
// unavailable from Bangladesh. Hosted checkout per invoice (the panel
// owns the subscription lifecycle, same as Stripe) + signed webhooks.
//
// UNTESTED against a real Lemon Squeezy store/sandbox — no merchant
// account exists yet. Shapes follow the public API docs
// (JSON:API checkouts, X-Signature HMAC-SHA256 webhook signing) and
// are fake-server tested only. See docs/PHASE4.md.
type LemonSqueezy struct {
	cfg  config.Config
	http *http.Client
}

func (g *LemonSqueezy) Name() string     { return "lemonsqueezy" }
func (g *LemonSqueezy) Currency() string { return "USD" }
func (g *LemonSqueezy) Configured() bool {
	return g.cfg.LemonSqueezyAPIKey != "" && g.cfg.LemonSqueezyStoreID != "" &&
		g.cfg.LemonSqueezyVariantPro != "" && g.cfg.LemonSqueezyVariantTeam != "" &&
		g.cfg.LemonSqueezyWebhookSecret != "" // #64
}

func (g *LemonSqueezy) variantFor(planSlug string) string {
	switch planSlug {
	case "pro":
		return g.cfg.LemonSqueezyVariantPro
	case "team":
		return g.cfg.LemonSqueezyVariantTeam
	}
	return ""
}

func (g *LemonSqueezy) CreateCheckout(ctx context.Context, req CheckoutRequest) (CheckoutResult, error) {
	if !g.Configured() {
		return CheckoutResult{}, ErrNotConfigured
	}
	variantID := g.variantFor(req.PlanSlug)
	if variantID == "" {
		return CheckoutResult{}, fmt.Errorf("lemonsqueezy: no variant configured for plan %q", req.PlanSlug)
	}
	// JSON:API checkout. custom_price (cents) pins the charged amount
	// to the invoice total (incl. any VAT) so the strict webhook
	// amount check can pass; custom_data round-trips in webhooks.
	payload := map[string]any{
		"data": map[string]any{
			"type": "checkouts",
			"attributes": map[string]any{
				"custom_price": req.AmountMinor,
				"product_options": map[string]any{
					"redirect_url":        req.SuccessURL,
					"receipt_button_text": "Return to Omeluvo Zone",
					"receipt_link_url":    req.SuccessURL,
				},
				"checkout_data": map[string]any{
					"email": req.Email,
					"custom": map[string]string{
						"user_id":    req.UserID,
						"invoice_id": req.InvoiceID,
						"plan_slug":  req.PlanSlug,
					},
				},
			},
			"relationships": map[string]any{
				"store":   map[string]any{"data": map[string]any{"type": "stores", "id": g.cfg.LemonSqueezyStoreID}},
				"variant": map[string]any{"data": map[string]any{"type": "variants", "id": variantID}},
			},
		},
	}
	body, err := g.doJSON(ctx, http.MethodPost, "/v1/checkouts", payload)
	if err != nil {
		return CheckoutResult{}, err
	}
	var resp struct {
		Data struct {
			ID         string `json:"id"`
			Attributes struct {
				URL string `json:"url"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil || resp.Data.Attributes.URL == "" {
		return CheckoutResult{}, fmt.Errorf("lemonsqueezy checkout: unexpected response")
	}
	return CheckoutResult{RedirectURL: resp.Data.Attributes.URL, GatewayTxnID: resp.Data.ID}, nil
}

// VerifyPayment is webhook-driven for Lemon Squeezy; direct lookup is
// not used (same as Stripe).
func (g *LemonSqueezy) VerifyPayment(ctx context.Context, ref string) (VerifyResult, error) {
	return VerifyResult{}, fmt.Errorf("lemonsqueezy payments are verified via webhook, not lookup")
}

// VerifyLemonSqueezySignature checks the X-Signature header: hex
// HMAC-SHA256 of the raw body with the webhook signing secret.
func VerifyLemonSqueezySignature(payload []byte, header, secret string) error {
	if secret == "" {
		return ErrNotConfigured
	}
	sig := strings.TrimSpace(header)
	if sig == "" {
		return fmt.Errorf("missing lemonsqueezy signature")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	expected := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(sig)) {
		return fmt.Errorf("lemonsqueezy signature mismatch")
	}
	return nil
}

// Refund refunds a Lemon Squeezy order (POST /v1/orders/{id}/refund).
// PaymentRef is the order id captured from the order_created webhook;
// a checkout id alone cannot be refunded.
func (g *LemonSqueezy) Refund(ctx context.Context, req RefundRequest) (RefundResult, error) {
	if !g.Configured() {
		return RefundResult{}, ErrNotConfigured
	}
	orderID := strings.TrimSpace(req.PaymentRef)
	if orderID == "" {
		return RefundResult{}, ErrRefundMissingRef
	}
	payload := map[string]any{}
	if req.AmountMinor > 0 {
		payload["amount"] = req.AmountMinor // cents
	}
	body, err := g.doJSON(ctx, http.MethodPost, "/v1/orders/"+orderID+"/refund", payload)
	if err != nil {
		return RefundResult{}, err
	}
	var resp struct {
		Data struct {
			ID         string `json:"id"`
			Attributes struct {
				Status         string `json:"status"`
				RefundedAmount int64  `json:"refunded_amount"`
			} `json:"attributes"`
		} `json:"data"`
	}
	_ = json.Unmarshal(body, &resp)
	amount := resp.Data.Attributes.RefundedAmount
	if amount == 0 {
		amount = req.AmountMinor
	}
	status := resp.Data.Attributes.Status
	if status == "" {
		status = "refunded"
	}
	return RefundResult{
		GatewayRefundID: firstNonEmptyStr(resp.Data.ID, orderID),
		Status:          status, AmountMinor: amount, Raw: string(body),
	}, nil
}

func firstNonEmptyStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func (g *LemonSqueezy) doJSON(ctx context.Context, method, path string, payload any) ([]byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, method,
		g.cfg.LemonSqueezyAPIBase+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+g.cfg.LemonSqueezyAPIKey)
	httpReq.Header.Set("Accept", "application/vnd.api+json")
	httpReq.Header.Set("Content-Type", "application/vnd.api+json")
	resp, err := g.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("lemonsqueezy %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("lemonsqueezy %s %s: status %d: %s",
			method, path, resp.StatusCode, truncate(string(body), 300))
	}
	return body, nil
}

// parseMinorString parses a gateway minor-unit amount that may arrive
// as a JSON string ("499") — Paddle sends amounts as strings.
func parseMinorString(s string) (int64, error) {
	return strconv.ParseInt(strings.TrimSpace(s), 10, 64)
}

// ParseMinorAmount is parseMinorString for webhook handlers.
func ParseMinorAmount(s string) (int64, error) { return parseMinorString(s) }
