package billing

import (
	"testing"

	"github.com/omeluvo-zone/api/internal/config"
)

// #64: webhook secret is part of "configured" for Stripe/LS/Paddle.
func TestConfiguredRequiresWebhookSecret(t *testing.T) {
	reg := NewRegistry(config.Config{
		StripeSecretKey:    "sk", // no webhook secret
		LemonSqueezyAPIKey: "k", LemonSqueezyStoreID: "1",
		LemonSqueezyVariantPro: "2", LemonSqueezyVariantTeam: "3",
		PaddleAPIKey: "k", PaddlePricePro: "p1", PaddlePriceTeam: "p2",
	}, nil)
	for _, name := range []string{"stripe", "lemonsqueezy", "paddle"} {
		gw, ok := reg.Get(name)
		if !ok || gw.Configured() {
			t.Fatalf("%s configured without webhook secret", name)
		}
	}
	reg = NewRegistry(config.Config{
		StripeSecretKey: "sk", StripeWebhookSecret: "whsec",
		LemonSqueezyAPIKey: "k", LemonSqueezyStoreID: "1",
		LemonSqueezyVariantPro: "2", LemonSqueezyVariantTeam: "3",
		LemonSqueezyWebhookSecret: "s",
		PaddleAPIKey:              "k", PaddlePricePro: "p1", PaddlePriceTeam: "p2",
		PaddleWebhookSecret: "s",
	}, nil)
	for _, name := range []string{"stripe", "lemonsqueezy", "paddle"} {
		gw, _ := reg.Get(name)
		if !gw.Configured() {
			t.Fatalf("%s not configured with webhook secret", name)
		}
	}
}
