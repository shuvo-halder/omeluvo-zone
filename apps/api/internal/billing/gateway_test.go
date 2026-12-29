package billing

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/config"
)

func TestStripeWebhookSignature(t *testing.T) {
	secret := "whsec_test"
	payload := []byte(`{"id":"evt_1","type":"checkout.session.completed"}`)
	now := time.Now()
	ts := fmt.Sprint(now.Unix())
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(payload)
	header := "t=" + ts + ",v1=" + hex.EncodeToString(mac.Sum(nil))
	if err := VerifyWebhookSignature(payload, header, secret, now); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if err := VerifyWebhookSignature(payload, header, "wrong", now); err == nil {
		t.Fatal("invalid signature accepted")
	}
	if err := VerifyWebhookSignature(payload, header, secret, now.Add(10*time.Minute)); err == nil {
		t.Fatal("stale signature accepted")
	}
}

func TestStripeCheckoutFakeServer(t *testing.T) {
	var gotAuth, gotIdem string
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotIdem = r.Header.Get("Idempotency-Key")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cs_test_1","url":"https://checkout.stripe.test/pay"}`))
	}))
	defer srv.Close()
	g := &Stripe{cfg: config.Config{StripeSecretKey: "sk_test_x", StripeWebhookSecret: "whsec_test", StripeAPIBase: srv.URL}, http: srv.Client()}
	res, err := g.CreateCheckout(context.Background(), CheckoutRequest{
		InvoiceID: "inv1", InvoiceNumber: "OZ-2026-000001", UserID: "u1", PlanName: "Pro",
		AmountMinor: 499, Currency: "USD", SuccessURL: "https://panel/ok", CancelURL: "https://panel/no",
		IdempotencyKey: "key-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.GatewayTxnID != "cs_test_1" || !strings.Contains(res.RedirectURL, "checkout") {
		t.Fatalf("bad result %+v", res)
	}
	if gotAuth != "Bearer sk_test_x" || gotIdem != "key-1" {
		t.Fatalf("headers auth=%q idem=%q", gotAuth, gotIdem)
	}
	if !strings.Contains(gotBody, "unit_amount") || !strings.Contains(gotBody, "499") {
		t.Fatalf("body missing amount: %s", gotBody)
	}
	// Unconfigured gateway must refuse, not fake.
	g2 := &Stripe{cfg: config.Config{}, http: srv.Client()}
	if _, err := g2.CreateCheckout(context.Background(), CheckoutRequest{}); err != ErrNotConfigured {
		t.Fatalf("expected ErrNotConfigured, got %v", err)
	}
}

func TestBkashFakeServerFlow(t *testing.T) {
	var paths []string
	var merchantInvoiceNumbers []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/token/grant"):
			if r.Header.Get("username") != "user" {
				t.Errorf("grant username header missing")
			}
			_, _ = w.Write([]byte(`{"id_token":"tok123","expires_in":3600}`))
		case strings.HasSuffix(r.URL.Path, "/create"):
			var createBody map[string]any
			_ = json.NewDecoder(r.Body).Decode(&createBody)
			if v, _ := createBody["merchantInvoiceNumber"].(string); v != "" {
				merchantInvoiceNumbers = append(merchantInvoiceNumbers, v)
			}
			if r.Header.Get("Authorization") != "tok123" || r.Header.Get("X-APP-Key") != "appkey" {
				t.Errorf("create auth headers wrong")
			}
			_, _ = w.Write([]byte(`{"paymentID":"PAY1","bkashURL":"https://bkash.test/pay"}`))
		case strings.HasSuffix(r.URL.Path, "/execute"):
			_, _ = w.Write([]byte(`{"paymentID":"PAY1","trxID":"TRX1","amount":"599.00","statusCode":"0000"}`))
		case strings.HasSuffix(r.URL.Path, "/payment/status"):
			_, _ = w.Write([]byte(`{"paymentID":"PAY1","trxID":"TRX1","amount":"599.00","currency":"BDT","transactionStatus":"Completed"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	g := &Bkash{cfg: config.Config{
		BkashBaseURL: srv.URL, BkashAppKey: "appkey", BkashAppSecret: "secret",
		BkashUsername: "user", BkashPassword: "pass",
	}, http: srv.Client()}
	res, err := g.CreateCheckout(context.Background(), CheckoutRequest{
		PaymentID: "pay-1111-aaaa1111", InvoiceNumber: "OZ-2026-000001", UserID: "u1", AmountMinor: 59900, CallbackURL: "https://panel/cb",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.GatewayTxnID != "PAY1" {
		t.Fatalf("payment id %q", res.GatewayTxnID)
	}
	verify, err := g.VerifyPayment(context.Background(), "PAY1")
	if err != nil {
		t.Fatal(err)
	}
	if !verify.Paid || verify.AmountMinor != 59900 {
		t.Fatalf("verify %+v", verify)
	}
	if len(paths) != 4 {
		t.Fatalf("expected grant+create+execute+status, got %v", paths)
	}
	// #66: merchant invoice number is unique per attempt (payment-id
	// suffix), never the bare invoice number reused across retries.
	if len(merchantInvoiceNumbers) != 1 || merchantInvoiceNumbers[0] != "OZ-2026-000001-aaaa1111" {
		t.Fatalf("merchantInvoiceNumber %v, want payment-suffixed", merchantInvoiceNumbers)
	}
	if _, err := g.CreateCheckout(context.Background(), CheckoutRequest{
		PaymentID: "pay-2222-bbbb2222", InvoiceNumber: "OZ-2026-000001", UserID: "u1", AmountMinor: 59900, CallbackURL: "https://panel/cb",
	}); err != nil {
		t.Fatal(err)
	}
	if len(merchantInvoiceNumbers) != 2 || merchantInvoiceNumbers[1] == merchantInvoiceNumbers[0] {
		t.Fatalf("retry reused merchantInvoiceNumber %v", merchantInvoiceNumbers)
	}
}

func pemEncode(blockType string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der}))
}

func TestNagadFakeServerFlow(t *testing.T) {
	merchantKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pgKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	merchantPubDER, _ := x509.MarshalPKIXPublicKey(&merchantKey.PublicKey)
	pgPubDER, _ := x509.MarshalPKIXPublicKey(&pgKey.PublicKey)

	var initPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case strings.Contains(r.URL.Path, "/check-out/initialize/"):
			initPaths = append(initPaths, r.URL.Path)
			// Verify signature over decrypted sensitive data (PG private key).
			enc, _ := base64.StdEncoding.DecodeString(body["sensitiveData"].(string))
			plain, err := rsa.DecryptPKCS1v15(rand.Reader, pgKey, enc)
			if err != nil {
				t.Errorf("init decrypt: %v", err)
			}
			sig, _ := base64.StdEncoding.DecodeString(body["signature"].(string))
			digest := sha256.Sum256(plain)
			if err := rsa.VerifyPKCS1v15(&merchantKey.PublicKey, crypto.SHA256, digest[:], sig); err != nil {
				t.Errorf("init signature invalid: %v", err)
			}
			// Respond with paymentReferenceId+challenge encrypted to merchant.
			respPlain, _ := json.Marshal(map[string]string{
				"paymentReferenceId": "REF123", "challenge": "chal-1",
			})
			cipher, _ := rsa.EncryptPKCS1v15(rand.Reader, &merchantKey.PublicKey, respPlain)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"sensitiveData": base64.StdEncoding.EncodeToString(cipher),
				"signature":     "unused",
			})
		case strings.Contains(r.URL.Path, "/check-out/complete/REF123"):
			enc, _ := base64.StdEncoding.DecodeString(body["sensitiveData"].(string))
			plain, err := rsa.DecryptPKCS1v15(rand.Reader, pgKey, enc)
			if err != nil {
				t.Errorf("complete decrypt: %v", err)
			}
			if !strings.Contains(string(plain), `"amount":"599.00"`) {
				t.Errorf("complete amount missing: %s", plain)
			}
			_, _ = w.Write([]byte(`{"callBackUrl":"https://nagad.test/pay","status":"Success"}`))
		case strings.Contains(r.URL.Path, "/verify/payment/REF123"):
			_, _ = w.Write([]byte(`{"amount":"599.00","status":"Success","paymentRefId":"REF123"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	g := &Nagad{cfg: config.Config{
		NagadBaseURL:       srv.URL,
		NagadMerchantID:    "683002007104225",
		NagadPublicKeyPEM:  pemEncode("PUBLIC KEY", pgPubDER),
		NagadPrivateKeyPEM: pemEncode("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(merchantKey)),
	}, http: srv.Client()}
	_ = merchantPubDER
	res, err := g.CreateCheckout(context.Background(), CheckoutRequest{
		PaymentID: "pay-3333-cccc3333", InvoiceID: "inv1", InvoiceNumber: "OZ-2026-000001", AmountMinor: 59900,
		CallbackURL: "https://panel/cb",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.GatewayTxnID != "REF123" || res.RedirectURL == "" {
		t.Fatalf("result %+v", res)
	}
	verify, err := g.VerifyPayment(context.Background(), "REF123")
	if err != nil || !verify.Paid || verify.AmountMinor != 59900 {
		t.Fatalf("verify %+v err %v", verify, err)
	}
	// #66: Nagad orderId carries the payment-id suffix, unique per attempt.
	if len(initPaths) != 1 || !strings.HasSuffix(initPaths[0], "/OZ-2026-000001-cccc3333") {
		t.Fatalf("nagad initialize paths %v, want payment-suffixed order id", initPaths)
	}
}

func TestMockDisabledInProduction(t *testing.T) {
	prod := &Mock{cfg: config.Config{BillingMockEnabled: true, AppEnv: "production"}}
	if prod.Configured() {
		t.Fatal("mock must be disabled in production")
	}
	dev := &Mock{cfg: config.Config{BillingMockEnabled: true, AppEnv: "development"}}
	if !dev.Configured() {
		t.Fatal("mock should be enabled in dev when flag set")
	}
	off := &Mock{cfg: config.Config{AppEnv: "development"}}
	if off.Configured() {
		t.Fatal("mock must require explicit flag")
	}
}

func TestAmountDecimal(t *testing.T) {
	if AmountDecimal(59900) != "599.00" || AmountDecimal(499) != "4.99" {
		t.Fatal("decimal render wrong")
	}
	for in, want := range map[string]int64{"599.00": 59900, "599": 59900, "4.9": 490, "0.05": 5, "0": 0, " 12.30 ": 1230} {
		got, err := ParseDecimalMinor(in)
		if err != nil || got != want {
			t.Fatalf("ParseDecimalMinor(%q)=%d,%v want %d", in, got, err, want)
		}
	}
	// #66 strictness: negative, >2dp (never truncated), empty,
	// malformed and overflowing amounts are errors, not amounts.
	for _, in := range []string{
		"", "   ", "-1", "-0.01", "+5", "1.234", "599.999", "1.", ".5",
		"1,000.00", "1e3", "abc", "12a", "1.2.3", "99999999999999999999",
		"92233720368547758.08", // one minor unit over int64 max
	} {
		if got, err := ParseDecimalMinor(in); err == nil {
			t.Fatalf("ParseDecimalMinor(%q)=%d, want error", in, got)
		}
	}
	if got, err := ParseDecimalMinor("92233720368547758.07"); err != nil || got != 9223372036854775807 {
		t.Fatalf("ParseDecimalMinor(int64 max)=%d,%v", got, err)
	}
}

// #80: during webhook-secret rotation Stripe sends multiple v1
// signatures; any matching one must verify.
func TestStripeWebhookSignatureMultipleV1(t *testing.T) {
	secret := "whsec_rotation"
	payload := []byte(`{"id":"evt_rot","type":"checkout.session.completed"}`)
	now := time.Now()
	ts := fmt.Sprint(now.Unix())
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(payload)
	good := hex.EncodeToString(mac.Sum(nil))
	bad := strings.Repeat("0", len(good))
	for _, header := range []string{
		"t=" + ts + ",v1=" + bad + ",v1=" + good,
		"t=" + ts + ",v1=" + good + ",v1=" + bad,
		"t=" + ts + ",v0=" + bad + ",v1=" + bad + ",v1=" + good,
	} {
		if err := VerifyWebhookSignature(payload, header, secret, now); err != nil {
			t.Fatalf("header %q rejected: %v", header, err)
		}
	}
	if err := VerifyWebhookSignature(payload, "t="+ts+",v1="+bad+",v1="+bad, secret, now); err == nil {
		t.Fatal("all-bad v1 signatures accepted")
	}
}
