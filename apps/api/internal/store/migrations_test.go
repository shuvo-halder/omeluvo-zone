package store

import (
	"strings"
	"testing"
)

// #75: migration 0016 must widen every gateway CHECK to include
// lemonsqueezy/paddle and the subscription status CHECK to include
// refunded/disputed (values the billing code already writes).
func TestMigration0016GatewayAndStatusChecks(t *testing.T) {
	body, err := migrationsFS.ReadFile("migrations/0016_billing_gateway_status_checks.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(body)
	for _, want := range []string{
		"subscriptions_status_check", "'refunded'", "'disputed'",
		"subscriptions_gateway_check", "invoices_gateway_check", "payments_gateway_check",
		"'lemonsqueezy'", "'paddle'",
		"DROP CONSTRAINT IF EXISTS subscriptions_status_check",
		"DROP CONSTRAINT IF EXISTS subscriptions_gateway_check",
		"DROP CONSTRAINT IF EXISTS invoices_gateway_check",
		"DROP CONSTRAINT IF EXISTS payments_gateway_check",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("0016 missing %q", want)
		}
	}
	if n := strings.Count(sql, "'lemonsqueezy'"); n != 3 {
		t.Errorf("lemonsqueezy in %d gateway checks, want 3 (subscriptions/invoices/payments)", n)
	}
	if n := strings.Count(sql, "'paddle'"); n != 3 {
		t.Errorf("paddle in %d gateway checks, want 3 (subscriptions/invoices/payments)", n)
	}
}
