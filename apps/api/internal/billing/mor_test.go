package billing

// Merchant-of-record adapters (Lemon Squeezy + Paddle): fake-server
// tests only — no real merchant accounts exist yet.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/config"
)

func TestLemonSqueezyCheckoutFakeServer(t *testing.T) {
	var gotPath, gotAuth, gotCT string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth, gotCT = r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		w.Header().Set("Content-Type", "application/vnd.api+json")
		_, _ = w.Write([]byte(`{"data":{"id":"chk_1","type":"checkouts","attributes":{"url":"https://store.lemonsqueezy.test/checkout/abc"}}}`))
	}))
	defer srv.Close()
	g := &LemonSqueezy{cfg: config.Config{
		LemonSqueezyAPIKey: "ls_key", LemonSqueezyStoreID: "42",
		LemonSqueezyVariantPro: "1001", LemonSqueezyVariantTeam: "1002", LemonSqueezyWebhookSecret: "ls_whsec",
		LemonSqueezyAPIBase: srv.URL,
	}, http: srv.Client()}
	if !g.Configured() {
		t.Fatal("should be configured")
	}
	res, err := g.CreateCheckout(context.Background(), CheckoutRequest{
		InvoiceID: "inv1", InvoiceNumber: "OZ-2026-000001", UserID: "u1",
		Email: "buyer@example.com", PlanSlug: "pro", PlanName: "Pro",
		AmountMinor: 499, Currency: "USD", SuccessURL: "https://panel/ok",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.GatewayTxnID != "chk_1" || !strings.Contains(res.RedirectURL, "lemonsqueezy") {
		t.Fatalf("bad result %+v", res)
	}
	if gotPath != "/v1/checkouts" || gotAuth != "Bearer ls_key" || gotCT != "application/vnd.api+json" {
		t.Fatalf("path=%q auth=%q ct=%q", gotPath, gotAuth, gotCT)
	}
	data := gotBody["data"].(map[string]any)
	attrs := data["attributes"].(map[string]any)
	if attrs["custom_price"] != float64(499) {
		t.Fatalf("custom_price=%v want 499", attrs["custom_price"])
	}
	custom := attrs["checkout_data"].(map[string]any)["custom"].(map[string]any)
	if custom["invoice_id"] != "inv1" || custom["user_id"] != "u1" || custom["plan_slug"] != "pro" {
		t.Fatalf("custom_data %+v", custom)
	}
	rels := data["relationships"].(map[string]any)
	if rels["store"].(map[string]any)["data"].(map[string]any)["id"] != "42" ||
		rels["variant"].(map[string]any)["data"].(map[string]any)["id"] != "1001" {
		t.Fatalf("relationships %+v", rels)
	}
	// Unknown plan / unconfigured must refuse, not fake.
	if _, err := g.CreateCheckout(context.Background(), CheckoutRequest{PlanSlug: "enterprise"}); err == nil {
		t.Fatal("unknown plan accepted")
	}
	g2 := &LemonSqueezy{cfg: config.Config{}, http: srv.Client()}
	if g2.Configured() {
		t.Fatal("empty config must be unconfigured")
	}
	if _, err := g2.CreateCheckout(context.Background(), CheckoutRequest{PlanSlug: "pro"}); err != ErrNotConfigured {
		t.Fatalf("expected ErrNotConfigured, got %v", err)
	}
}

func TestLemonSqueezySignature(t *testing.T) {
	payload := []byte(`{"meta":{"event_name":"order_created"}}`)
	mac := hmac.New(sha256.New, []byte("ls_secret"))
	mac.Write(payload)
	sig := hex.EncodeToString(mac.Sum(nil))
	if err := VerifyLemonSqueezySignature(payload, sig, "ls_secret"); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if err := VerifyLemonSqueezySignature(payload, sig, "wrong"); err == nil {
		t.Fatal("invalid signature accepted")
	}
	if err := VerifyLemonSqueezySignature(payload, "", "ls_secret"); err == nil {
		t.Fatal("missing signature accepted")
	}
	if err := VerifyLemonSqueezySignature(payload, sig, ""); err != ErrNotConfigured {
		t.Fatalf("empty secret: %v", err)
	}
}

func TestLemonSqueezyRefundFakeServer(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		_, _ = w.Write([]byte(`{"data":{"id":"777","attributes":{"status":"refunded","refunded_amount":499}}}`))
	}))
	defer srv.Close()
	g := &LemonSqueezy{cfg: config.Config{
		LemonSqueezyAPIKey: "k", LemonSqueezyStoreID: "1",
		LemonSqueezyVariantPro: "2", LemonSqueezyVariantTeam: "3", LemonSqueezyWebhookSecret: "ls_whsec",
		LemonSqueezyAPIBase: srv.URL,
	}, http: srv.Client()}
	res, err := g.Refund(context.Background(), RefundRequest{
		GatewayTxnID: "chk_1", PaymentRef: "777", AmountMinor: 499, Currency: "USD",
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/orders/777/refund" || gotBody["amount"] != float64(499) {
		t.Fatalf("path=%q body=%v", gotPath, gotBody)
	}
	if res.AmountMinor != 499 || res.Status != "refunded" {
		t.Fatalf("refund %+v", res)
	}
	if _, err := g.Refund(context.Background(), RefundRequest{GatewayTxnID: "chk_1"}); err != ErrRefundMissingRef {
		t.Fatalf("missing order ref: %v", err)
	}
}

func TestPaddleCheckoutFakeServer(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		_, _ = w.Write([]byte(`{"data":{"id":"txn_01","status":"ready","checkout":{"url":"https://checkout.paddle.test/txn_01"}}}`))
	}))
	defer srv.Close()
	g := &Paddle{cfg: config.Config{
		PaddleAPIKey: "pdl_key", PaddlePricePro: "pri_pro", PaddlePriceTeam: "pri_team", PaddleWebhookSecret: "pdl_whsec",
		PaddleEnv: "sandbox", PaddleAPIBase: srv.URL,
	}, http: srv.Client()}
	if !g.Configured() {
		t.Fatal("should be configured")
	}
	res, err := g.CreateCheckout(context.Background(), CheckoutRequest{
		InvoiceID: "inv1", UserID: "u1", PlanSlug: "team", PlanName: "Team",
		AmountMinor: 1299, Currency: "USD", SuccessURL: "https://panel/ok",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.GatewayTxnID != "txn_01" || !strings.Contains(res.RedirectURL, "paddle") {
		t.Fatalf("bad result %+v", res)
	}
	if gotPath != "/transactions" || gotAuth != "Bearer pdl_key" {
		t.Fatalf("path=%q auth=%q", gotPath, gotAuth)
	}
	items := gotBody["items"].([]any)
	if items[0].(map[string]any)["price_id"] != "pri_team" {
		t.Fatalf("items %+v", items)
	}
	custom := gotBody["custom_data"].(map[string]any)
	if custom["invoice_id"] != "inv1" || custom["plan_slug"] != "team" {
		t.Fatalf("custom_data %+v", custom)
	}
	g2 := &Paddle{cfg: config.Config{}, http: srv.Client()}
	if _, err := g2.CreateCheckout(context.Background(), CheckoutRequest{PlanSlug: "pro"}); err != ErrNotConfigured {
		t.Fatalf("expected ErrNotConfigured, got %v", err)
	}
}

func TestPaddleBaseURL(t *testing.T) {
	if got := (config.Config{PaddleEnv: "production"}).PaddleBaseURL(); got != "https://api.paddle.com" {
		t.Fatalf("production base %q", got)
	}
	if got := (config.Config{PaddleEnv: "sandbox"}).PaddleBaseURL(); got != "https://sandbox-api.paddle.com" {
		t.Fatalf("sandbox base %q", got)
	}
	if got := (config.Config{PaddleEnv: "typo"}).PaddleBaseURL(); got != "https://sandbox-api.paddle.com" {
		t.Fatalf("unknown env must fall back to sandbox, got %q", got)
	}
}

func TestPaddleSignature(t *testing.T) {
	payload := []byte(`{"event_id":"evt_1","event_type":"transaction.completed"}`)
	now := time.Now()
	ts := strconv.FormatInt(now.Unix(), 10)
	mac := hmac.New(sha256.New, []byte("pdl_secret"))
	mac.Write([]byte(ts + ":"))
	mac.Write(payload)
	header := "ts=" + ts + ";h1=" + hex.EncodeToString(mac.Sum(nil))
	if err := VerifyPaddleSignature(payload, header, "pdl_secret", now); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if err := VerifyPaddleSignature(payload, header, "wrong", now); err == nil {
		t.Fatal("invalid signature accepted")
	}
	if err := VerifyPaddleSignature(payload, header, "pdl_secret", now.Add(10*time.Minute)); err == nil {
		t.Fatal("stale signature accepted")
	}
	if err := VerifyPaddleSignature(payload, "", "pdl_secret", now); err == nil {
		t.Fatal("missing signature accepted")
	}
}

func TestPaddleRefundFakeServer(t *testing.T) {
	var paths []string
	var adjBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/transactions/txn_01":
			_, _ = w.Write([]byte(`{"data":{"id":"txn_01","items":[{"id":"txnitm_1"}],"details":{"totals":{"grand_total":"499"}}}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/adjustments":
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &adjBody)
			_, _ = w.Write([]byte(`{"data":{"id":"adj_1","action":"refund","status":"approved","totals":{"total":"499"}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	g := &Paddle{cfg: config.Config{
		PaddleAPIKey: "k", PaddlePricePro: "pri_pro", PaddlePriceTeam: "pri_team", PaddleWebhookSecret: "pdl_whsec",
		PaddleAPIBase: srv.URL,
	}, http: srv.Client()}
	res, err := g.Refund(context.Background(), RefundRequest{
		GatewayTxnID: "txn_01", AmountMinor: 499, Currency: "USD", Reason: "customer asked",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.GatewayRefundID != "adj_1" || res.AmountMinor != 499 || res.Status != "approved" {
		t.Fatalf("refund %+v", res)
	}
	if adjBody["action"] != "refund" || adjBody["transaction_id"] != "txn_01" {
		t.Fatalf("adjustment %+v", adjBody)
	}
	items := adjBody["items"].([]any)
	if items[0].(map[string]any)["type"] != "full" {
		t.Fatalf("full refund item %+v", items)
	}
	if len(paths) != 2 {
		t.Fatalf("paths %v", paths)
	}
	if _, err := g.Refund(context.Background(), RefundRequest{}); err != ErrRefundMissingRef {
		t.Fatalf("missing txn ref: %v", err)
	}
}
