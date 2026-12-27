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
	"time"

	"github.com/omeluvo-zone/api/internal/config"
)

// Paddle Billing v2 adapter: merchant-of-record fallback if Stripe is
// unavailable from Bangladesh. One transaction per invoice (the panel
// owns the subscription lifecycle, same as Stripe) + signed webhooks.
// The hosted checkout URL comes from the transaction response, which
// requires a default payment link configured in the Paddle dashboard.
//
// UNTESTED against a real Paddle sandbox/production account — no
// merchant account exists yet. Shapes follow the public Paddle
// Billing API docs and are fake-server tested only. See
// docs/PHASE4.md.
type Paddle struct {
	cfg  config.Config
	http *http.Client
}

func (g *Paddle) Name() string     { return "paddle" }
func (g *Paddle) Currency() string { return "USD" }
func (g *Paddle) Configured() bool {
	return g.cfg.PaddleAPIKey != "" &&
		g.cfg.PaddlePricePro != "" && g.cfg.PaddlePriceTeam != "" &&
		g.cfg.PaddleWebhookSecret != "" // #64
}

func (g *Paddle) priceFor(planSlug string) string {
	switch planSlug {
	case "pro":
		return g.cfg.PaddlePricePro
	case "team":
		return g.cfg.PaddlePriceTeam
	}
	return ""
}

func (g *Paddle) CreateCheckout(ctx context.Context, req CheckoutRequest) (CheckoutResult, error) {
	if !g.Configured() {
		return CheckoutResult{}, ErrNotConfigured
	}
	priceID := g.priceFor(req.PlanSlug)
	if priceID == "" {
		return CheckoutResult{}, fmt.Errorf("paddle: no price configured for plan %q", req.PlanSlug)
	}
	// Price amount is fixed in the Paddle catalog and must equal the
	// invoice total (tax-inclusive) or the strict webhook amount
	// check will reject the payment — see docs/PHASE4.md.
	payload := map[string]any{
		"items":           []map[string]any{{"price_id": priceID, "quantity": 1}},
		"collection_mode": "automatic",
		"custom_data": map[string]string{
			"user_id":    req.UserID,
			"invoice_id": req.InvoiceID,
			"plan_slug":  req.PlanSlug,
		},
	}
	body, err := g.doJSON(ctx, http.MethodPost, "/transactions", payload)
	if err != nil {
		return CheckoutResult{}, err
	}
	var resp struct {
		Data struct {
			ID       string `json:"id"`
			Checkout struct {
				URL string `json:"url"`
			} `json:"checkout"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil || resp.Data.ID == "" || resp.Data.Checkout.URL == "" {
		return CheckoutResult{}, fmt.Errorf("paddle checkout: unexpected response (is a default payment link set in Paddle?)")
	}
	return CheckoutResult{RedirectURL: resp.Data.Checkout.URL, GatewayTxnID: resp.Data.ID}, nil
}

// VerifyPayment is webhook-driven for Paddle; direct lookup is not
// used (same as Stripe).
func (g *Paddle) VerifyPayment(ctx context.Context, ref string) (VerifyResult, error) {
	return VerifyResult{}, fmt.Errorf("paddle payments are verified via webhook, not lookup")
}

// VerifyPaddleSignature checks the Paddle-Signature header
// (ts=<unix>;h1=<hex hmac-sha256 of "ts:rawbody">) with a 5-minute
// tolerance, mirroring the Stripe verifier.
func VerifyPaddleSignature(payload []byte, header, secret string, now time.Time) error {
	if secret == "" {
		return ErrNotConfigured
	}
	var tsStr, sig string
	for _, part := range strings.Split(header, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch kv[0] {
		case "ts":
			tsStr = kv[1]
		case "h1":
			sig = kv[1]
		}
	}
	if tsStr == "" || sig == "" {
		return fmt.Errorf("missing paddle signature parts")
	}
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid paddle signature timestamp")
	}
	if diff := now.Unix() - ts; diff > 300 || diff < -300 {
		return fmt.Errorf("paddle signature timestamp outside tolerance")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(tsStr + ":"))
	mac.Write(payload)
	expected := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(sig)) {
		return fmt.Errorf("paddle signature mismatch")
	}
	return nil
}

// Refund creates a Paddle adjustment (POST /adjustments, action
// refund) against the transaction. Item ids are fetched from the
// transaction first; a partial amount is applied to the first item
// (single-item transactions in this integration).
func (g *Paddle) Refund(ctx context.Context, req RefundRequest) (RefundResult, error) {
	if !g.Configured() {
		return RefundResult{}, ErrNotConfigured
	}
	txnID := strings.TrimSpace(req.GatewayTxnID)
	if txnID == "" {
		txnID = strings.TrimSpace(req.PaymentRef)
	}
	if txnID == "" {
		return RefundResult{}, ErrRefundMissingRef
	}
	body, err := g.doJSON(ctx, http.MethodGet, "/transactions/"+txnID, nil)
	if err != nil {
		return RefundResult{}, err
	}
	var txn struct {
		Data struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
			Details struct {
				Totals struct {
					GrandTotal string `json:"grand_total"`
				} `json:"totals"`
			} `json:"details"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &txn); err != nil || len(txn.Data.Items) == 0 {
		return RefundResult{}, fmt.Errorf("paddle refund: transaction has no items")
	}
	items := make([]map[string]any, 0, len(txn.Data.Items))
	for i, item := range txn.Data.Items {
		entry := map[string]any{"item_id": item.ID, "type": "full"}
		if req.AmountMinor > 0 && i == 0 {
			if grand, err := parseMinorString(txn.Data.Details.Totals.GrandTotal); err != nil || req.AmountMinor < grand {
				entry = map[string]any{
					"item_id": item.ID, "type": "partial",
					"amount": strconv.FormatInt(req.AmountMinor, 10),
				}
			}
		} else if req.AmountMinor > 0 && i > 0 {
			continue // partial refund touches only the first item
		}
		items = append(items, entry)
	}
	reason := req.Reason
	if reason == "" {
		reason = "requested_by_customer"
	}
	body, err = g.doJSON(ctx, http.MethodPost, "/adjustments", map[string]any{
		"action":         "refund",
		"transaction_id": txnID,
		"reason":         truncate(reason, 200),
		"items":          items,
	})
	if err != nil {
		return RefundResult{}, err
	}
	var adj struct {
		Data struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Totals struct {
				Total string `json:"total"`
			} `json:"totals"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &adj); err != nil || adj.Data.ID == "" {
		return RefundResult{}, fmt.Errorf("paddle refund: unexpected response")
	}
	if adj.Data.Status == "rejected" {
		return RefundResult{}, fmt.Errorf("paddle refund %s: status rejected", adj.Data.ID)
	}
	amount, _ := parseMinorString(adj.Data.Totals.Total)
	if amount == 0 {
		amount = req.AmountMinor
	}
	return RefundResult{
		GatewayRefundID: adj.Data.ID, Status: adj.Data.Status,
		AmountMinor: amount, Raw: string(body),
	}, nil
}

func (g *Paddle) doJSON(ctx context.Context, method, path string, payload any) ([]byte, error) {
	var reader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(raw)
	}
	httpReq, err := http.NewRequestWithContext(ctx, method,
		g.cfg.PaddleBaseURL()+path, reader)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+g.cfg.PaddleAPIKey)
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := g.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("paddle %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("paddle %s %s: status %d: %s",
			method, path, resp.StatusCode, truncate(string(body), 300))
	}
	return body, nil
}
