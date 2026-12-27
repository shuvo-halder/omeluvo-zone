package billing

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/omeluvo-zone/api/internal/config"
)

// Nagad adapter: PG checkout initialize → complete → verify, with the
// documented RSA scheme (sensitive data encrypted with the Nagad PG
// public key, signed with the merchant private key; SHA256withRSA).
// Default base URL is Nagad production (#64); sandbox only when
// NAGAD_BASE_URL is set explicitly. Merchant onboarding + key
// exchange are owner steps (docs/PHASE4.md); without env credentials the
// adapter reports not-configured instead of pretending to work.
type Nagad struct {
	cfg  config.Config
	http *http.Client
}

func (g *Nagad) Name() string { return "nagad" }

// SupportsStatusQuery: VerifyPayment queries Nagad server-side, so
// the stale-pending reconcile job may query before expiring (#66).
func (g *Nagad) SupportsStatusQuery() bool { return true }
func (g *Nagad) Currency() string          { return "BDT" }
func (g *Nagad) Configured() bool {
	return g.cfg.NagadMerchantID != "" && g.cfg.NagadPublicKeyPEM != "" && g.cfg.NagadPrivateKeyPEM != ""
}

func parseRSAPublicKey(pemText string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		return nil, fmt.Errorf("nagad public key: invalid PEM")
	}
	if pub, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
		if rsaPub, ok := pub.(*rsa.PublicKey); ok {
			return rsaPub, nil
		}
		return nil, fmt.Errorf("nagad public key: not RSA")
	}
	return x509.ParsePKCS1PublicKey(block.Bytes)
}

func parseRSAPrivateKey(pemText string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		return nil, fmt.Errorf("nagad private key: invalid PEM")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("nagad private key: %w", err)
	}
	rsaKey, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("nagad private key: not RSA")
	}
	return rsaKey, nil
}

// sensitive encrypts+signs a JSON payload per the Nagad PG spec.
func (g *Nagad) sensitive(payload any) (encrypted, signature string, err error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", "", err
	}
	pub, err := parseRSAPublicKey(g.cfg.NagadPublicKeyPEM)
	if err != nil {
		return "", "", err
	}
	priv, err := parseRSAPrivateKey(g.cfg.NagadPrivateKeyPEM)
	if err != nil {
		return "", "", err
	}
	cipher, err := rsa.EncryptPKCS1v15(rand.Reader, pub, raw)
	if err != nil {
		return "", "", fmt.Errorf("nagad encrypt: %w", err)
	}
	digest := sha256.Sum256(raw)
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
	if err != nil {
		return "", "", fmt.Errorf("nagad sign: %w", err)
	}
	return base64.StdEncoding.EncodeToString(cipher),
		base64.StdEncoding.EncodeToString(sig), nil
}

func (g *Nagad) post(ctx context.Context, path string, payload any, out any) error {
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.cfg.NagadBaseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-KM-Api-Version", "v-0.2.0")
	req.Header.Set("X-KM-IP-V4", "127.0.0.1")
	req.Header.Set("X-KM-Client-Type", "PC_WEB")
	resp, err := g.http.Do(req)
	if err != nil {
		return fmt.Errorf("nagad %s: %w", path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("nagad %s: status %d: %s", path, resp.StatusCode, truncate(string(raw), 300))
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("nagad %s: decode: %w", path, err)
		}
	}
	return nil
}

func (g *Nagad) CreateCheckout(ctx context.Context, req CheckoutRequest) (CheckoutResult, error) {
	if !g.Configured() {
		return CheckoutResult{}, ErrNotConfigured
	}
	now := time.Now()
	orderID := merchantOrderID(req) // unique per attempt (#66)
	// Step 1: initialize.
	initSensitive, initSig, err := g.sensitive(map[string]string{
		"merchantId": g.cfg.NagadMerchantID,
		"datetime":   now.Format("20060102150405"),
		"orderId":    orderID,
		"challenge":  req.InvoiceID,
	})
	if err != nil {
		return CheckoutResult{}, err
	}
	var initRes struct {
		SensitiveData string `json:"sensitiveData"`
		Signature     string `json:"signature"`
	}
	if err := g.post(ctx, "/check-out/initialize/"+g.cfg.NagadMerchantID+"/"+orderID, map[string]any{
		"accountNumber": "N/A",
		"dateTime":      now.Format("20060102150405"),
		"sensitiveData": initSensitive,
		"signature":     initSig,
	}, &initRes); err != nil {
		return CheckoutResult{}, err
	}
	// The initialize response sensitiveData decrypts (merchant private key)
	// to {paymentReferenceId, challenge}. Decrypt to continue.
	paymentRef, challenge, err := g.decryptInit(initRes.SensitiveData)
	if err != nil {
		return CheckoutResult{}, err
	}
	// Step 2: complete checkout -> callBackUrl.
	completeSensitive, completeSig, err := g.sensitive(map[string]string{
		"merchantId":   g.cfg.NagadMerchantID,
		"orderId":      orderID,
		"currencyCode": "050", // BDT
		"amount":       AmountDecimal(req.AmountMinor),
		"challenge":    challenge,
	})
	if err != nil {
		return CheckoutResult{}, err
	}
	var completeRes struct {
		CallBackURL string `json:"callBackUrl"`
		Status      string `json:"status"`
	}
	if err := g.post(ctx, "/check-out/complete/"+paymentRef, map[string]any{
		"sensitiveData":       completeSensitive,
		"signature":           completeSig,
		"merchantCallbackURL": req.CallbackURL,
		"additionalMerchantInfo": map[string]string{
			"invoice_id": req.InvoiceID,
			"user_id":    req.UserID,
		},
	}, &completeRes); err != nil {
		return CheckoutResult{}, err
	}
	if completeRes.CallBackURL == "" {
		return CheckoutResult{}, fmt.Errorf("nagad complete: status %s, no callBackUrl", completeRes.Status)
	}
	return CheckoutResult{RedirectURL: completeRes.CallBackURL, GatewayTxnID: paymentRef}, nil
}

func (g *Nagad) decryptInit(encoded string) (paymentRef, challenge string, err error) {
	priv, err := parseRSAPrivateKey(g.cfg.NagadPrivateKeyPEM)
	if err != nil {
		return "", "", err
	}
	cipher, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", "", fmt.Errorf("nagad init response: %w", err)
	}
	plain, err := rsa.DecryptPKCS1v15(rand.Reader, priv, cipher)
	if err != nil {
		return "", "", fmt.Errorf("nagad init decrypt: %w", err)
	}
	var out struct {
		PaymentReferenceID string `json:"paymentReferenceId"`
		Challenge          string `json:"challenge"`
	}
	if err := json.Unmarshal(plain, &out); err != nil || out.PaymentReferenceID == "" {
		return "", "", fmt.Errorf("nagad init response: unexpected payload")
	}
	return out.PaymentReferenceID, out.Challenge, nil
}

// VerifyPayment queries Nagad server-side by payment reference id.
func (g *Nagad) VerifyPayment(ctx context.Context, paymentRef string) (VerifyResult, error) {
	if !g.Configured() {
		return VerifyResult{}, ErrNotConfigured
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		g.cfg.NagadBaseURL+"/verify/payment/"+paymentRef, nil)
	if err != nil {
		return VerifyResult{}, err
	}
	req.Header.Set("X-KM-Api-Version", "v-0.2.0")
	req.Header.Set("X-KM-IP-V4", "127.0.0.1")
	req.Header.Set("X-KM-Client-Type", "PC_WEB")
	resp, err := g.http.Do(req)
	if err != nil {
		return VerifyResult{}, fmt.Errorf("nagad verify: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return VerifyResult{}, fmt.Errorf("nagad verify: status %d: %s", resp.StatusCode, truncate(string(raw), 300))
	}
	var out struct {
		Amount             string `json:"amount"`
		Status             string `json:"status"`
		PaymentRefID       string `json:"paymentRefId"`
		IssuerPaymentRefNo string `json:"issuerPaymentRefNo"`
		// Present in some Nagad responses; parsed when available so a
		// non-BDT value is caught by the strict invoice check.
		Currency     string `json:"currency"`
		CurrencyCode string `json:"currencyCode"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return VerifyResult{}, fmt.Errorf("nagad verify: decode: %w", err)
	}
	amount, _ := ParseDecimalMinor(out.Amount)
	// Nagad's verify response does not reliably carry a currency, and
	// this integration is BDT-only by construction: checkout pins
	// currencyCode "050" (BDT) in CreateCheckout, so a payment created
	// by us cannot settle in another currency. Report BDT unless Nagad
	// explicitly says otherwise (then the strict check rejects). The
	// amount is always strictly checked against the invoice; a parse
	// failure yields 0 and is rejected there (audit issue #4).
	currency := "BDT"
	switch {
	case out.Currency != "":
		currency = out.Currency
	case out.CurrencyCode != "" && out.CurrencyCode != "050":
		currency = out.CurrencyCode // numeric non-BDT code: mismatch on purpose
	}
	return VerifyResult{
		Paid:              out.Status == "Success",
		AmountMinor:       amount,
		Currency:          currency,
		GatewayTxnID:      paymentRef,
		GatewayPaymentRef: out.IssuerPaymentRefNo,
		Raw:               string(raw),
	}, nil
}
