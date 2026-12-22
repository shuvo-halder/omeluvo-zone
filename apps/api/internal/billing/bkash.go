package billing

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/omeluvo-zone/api/internal/config"
)

// Bkash adapter: tokenized checkout (grant token → create payment →
// customer authorizes on bKash page → callback → execute → query).
// Default base URL is the bKash sandbox; production needs merchant
// credentials + the production base URL in env (docs/PHASE4.md).
type Bkash struct {
	cfg  config.Config
	http *http.Client

	mu       sync.Mutex
	idToken  string
	tokenExp time.Time
}

func (g *Bkash) Name() string     { return "bkash" }
func (g *Bkash) Currency() string { return "BDT" }
func (g *Bkash) Configured() bool {
	return g.cfg.BkashAppKey != "" && g.cfg.BkashAppSecret != "" &&
		g.cfg.BkashUsername != "" && g.cfg.BkashPassword != ""
}

func (g *Bkash) post(ctx context.Context, path string, headers map[string]string, payload any, out any) error {
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.cfg.BkashBaseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := g.http.Do(req)
	if err != nil {
		return fmt.Errorf("bkash %s: %w", path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("bkash %s: status %d: %s", path, resp.StatusCode, truncate(string(raw), 300))
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("bkash %s: decode: %w", path, err)
		}
	}
	return nil
}

// grantToken fetches/caches the id_token (valid ~1h; refreshed early).
func (g *Bkash) grantToken(ctx context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.idToken != "" && time.Until(g.tokenExp) > 5*time.Minute {
		return g.idToken, nil
	}
	var res struct {
		IDToken   string `json:"id_token"`
		ExpiresIn int    `json:"expires_in"`
		Msg       string `json:"msg"`
	}
	err := g.post(ctx, "/tokenized/checkout/token/grant",
		map[string]string{"username": g.cfg.BkashUsername, "password": g.cfg.BkashPassword},
		map[string]string{"app_key": g.cfg.BkashAppKey, "app_secret": g.cfg.BkashAppSecret}, &res)
	if err != nil {
		return "", err
	}
	if res.IDToken == "" {
		return "", fmt.Errorf("bkash grant token: %s", res.Msg)
	}
	g.idToken = res.IDToken
	ttl := res.ExpiresIn
	if ttl <= 0 {
		ttl = 3600
	}
	g.tokenExp = time.Now().Add(time.Duration(ttl) * time.Second)
	return g.idToken, nil
}

func (g *Bkash) authHeaders(ctx context.Context) (map[string]string, error) {
	token, err := g.grantToken(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"Authorization": token,
		"X-APP-Key":     g.cfg.BkashAppKey,
	}, nil
}

func (g *Bkash) CreateCheckout(ctx context.Context, req CheckoutRequest) (CheckoutResult, error) {
	if !g.Configured() {
		return CheckoutResult{}, ErrNotConfigured
	}
	headers, err := g.authHeaders(ctx)
	if err != nil {
		return CheckoutResult{}, err
	}
	var res struct {
		PaymentID string `json:"paymentID"`
		BkashURL  string `json:"bkashURL"`
		StatusMsg string `json:"statusMessage"`
	}
	err = g.post(ctx, "/tokenized/checkout/create", headers, map[string]any{
		"mode":                  "0011",
		"payerReference":        req.UserID,
		"callbackURL":           req.CallbackURL,
		"amount":                AmountDecimal(req.AmountMinor),
		"currency":              "BDT",
		"intent":                "sale",
		"merchantInvoiceNumber": req.InvoiceNumber,
	}, &res)
	if err != nil {
		return CheckoutResult{}, err
	}
	if res.PaymentID == "" || res.BkashURL == "" {
		return CheckoutResult{}, fmt.Errorf("bkash create: %s", res.StatusMsg)
	}
	return CheckoutResult{RedirectURL: res.BkashURL, GatewayTxnID: res.PaymentID}, nil
}

// VerifyPayment executes then queries the payment server-side. The
// callback query params alone are never trusted.
func (g *Bkash) VerifyPayment(ctx context.Context, paymentID string) (VerifyResult, error) {
	if !g.Configured() {
		return VerifyResult{}, ErrNotConfigured
	}
	headers, err := g.authHeaders(ctx)
	if err != nil {
		return VerifyResult{}, err
	}
	var exec struct {
		PaymentID     string `json:"paymentID"`
		TrxID         string `json:"trxID"`
		Amount        string `json:"amount"`
		Currency      string `json:"currency"`
		StatusCode    string `json:"statusCode"`
		StatusMessage string `json:"statusMessage"`
	}
	// Execute can fail if already executed (callback retry) — query decides.
	_ = g.post(ctx, "/tokenized/checkout/execute", headers,
		map[string]string{"paymentID": paymentID}, &exec)
	var query struct {
		PaymentID         string `json:"paymentID"`
		TrxID             string `json:"trxID"`
		Amount            string `json:"amount"`
		Currency          string `json:"currency"`
		TransactionStatus string `json:"transactionStatus"`
		StatusCode        string `json:"statusCode"`
		StatusMessage     string `json:"statusMessage"`
	}
	if err := g.post(ctx, "/tokenized/checkout/payment/status", headers,
		map[string]string{"paymentID": paymentID}, &query); err != nil {
		return VerifyResult{}, err
	}
	amount, _ := ParseDecimalMinor(query.Amount)
	raw, _ := json.Marshal(query)
	return VerifyResult{
		Paid:         query.TransactionStatus == "Completed",
		AmountMinor:  amount,
		Currency:     "BDT",
		GatewayTxnID: paymentID,
		Raw:          string(raw),
	}, nil
}
