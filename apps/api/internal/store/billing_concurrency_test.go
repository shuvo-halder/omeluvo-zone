package store

// #76 store-layer regressions: conditional invoice/payment
// transitions, subscription optimistic concurrency, atomic refund
// booking with processed-refund-id dedupe.

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"
)

func seedBillingRow(t *testing.T, st *MemoryStore) (Invoice, Payment) {
	t.Helper()
	now := time.Now().UTC()
	inv, err := st.CreateInvoice(Invoice{
		ID: "inv-1", UserID: "u1", PlanSlug: "pro", AmountMinor: 499,
		Currency: "USD", Status: "open", Gateway: "stripe",
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	pay := Payment{
		ID: "pay-1", InvoiceID: inv.ID, UserID: "u1", Gateway: "stripe",
		Currency: "USD", AmountMinor: 499, Status: "pending",
		GatewayTxnID: "cs_1", CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreatePayment(pay); err != nil {
		t.Fatal(err)
	}
	return inv, pay
}

func TestUpdateInvoiceConditionalTransitions(t *testing.T) {
	st := NewMemoryStore()
	inv, _ := seedBillingRow(t, st)
	now := time.Now().UTC()
	claimed, won, err := st.ClaimInvoicePaid(inv.ID, "stripe", "pay-1", now)
	if err != nil || !won || claimed.GrantingPaymentID != "pay-1" {
		t.Fatalf("claim: %+v won=%v err=%v", claimed, won, err)
	}
	// Stale open copy must not resurrect the paid invoice.
	stale := inv
	stale.Status = "overdue"
	stale.UpdatedAt = now
	if err := st.UpdateInvoice(stale); !errors.Is(err, ErrConflict) {
		t.Fatalf("paid->overdue stale update: err=%v want ErrConflict", err)
	}
	stale.Status = "void"
	if err := st.UpdateInvoice(stale); !errors.Is(err, ErrConflict) {
		t.Fatalf("paid->void stale update: err=%v want ErrConflict", err)
	}
	if got, _ := st.InvoiceByID(inv.ID); got.Status != "paid" || got.GrantingPaymentID != "pay-1" {
		t.Fatalf("invoice mutated by stale update: %+v", got)
	}
	// paid -> refunded is legal; refunded is terminal.
	paid, _ := st.InvoiceByID(inv.ID)
	paid.Status = "refunded"
	if err := st.UpdateInvoice(paid); err != nil {
		t.Fatalf("paid->refunded: %v", err)
	}
	paid.Status = "open"
	if err := st.UpdateInvoice(paid); !errors.Is(err, ErrConflict) {
		t.Fatalf("refunded->open: err=%v want ErrConflict", err)
	}
	// Amount cannot change once paid/refunded.
	paid.Status = "refunded"
	paid.AmountMinor = 1
	if err := st.UpdateInvoice(paid); !errors.Is(err, ErrConflict) {
		t.Fatalf("refunded amount change: err=%v want ErrConflict", err)
	}
}

func TestUpdatePaymentConditionalTransitions(t *testing.T) {
	st := NewMemoryStore()
	_, pay := seedBillingRow(t, st)
	now := time.Now().UTC()
	pay.Status = "paid"
	pay.GatewayPaymentRef = "pi_1"
	pay.UpdatedAt = now
	if err := st.UpdatePayment(pay); err != nil {
		t.Fatal(err)
	}
	// Stale pending copy cannot un-pay or erase the payment ref.
	stale := pay
	stale.Status = "failed"
	stale.GatewayPaymentRef = ""
	if err := st.UpdatePayment(stale); !errors.Is(err, ErrConflict) {
		t.Fatalf("paid->failed stale update: err=%v want ErrConflict", err)
	}
	// Book a partial refund, then a stale paid copy (refund amount 0)
	// must not un-book it.
	if _, applied, err := st.ApplyPaymentRefund(pay, 200, "re_1", "", now); err != nil || applied != 200 {
		t.Fatalf("partial refund: applied=%d err=%v", applied, err)
	}
	stale = pay // status paid, refund 0
	if err := st.UpdatePayment(stale); !errors.Is(err, ErrConflict) {
		t.Fatalf("partially_refunded->paid stale update: err=%v want ErrConflict", err)
	}
	if got, _ := st.PaymentByID(pay.ID); got.Status != "partially_refunded" ||
		got.RefundAmountMinor != 200 || got.GatewayPaymentRef != "pi_1" {
		t.Fatalf("payment mutated by stale update: %+v", got)
	}
}

func TestApplyPaymentRefundReplayAndCap(t *testing.T) {
	st := NewMemoryStore()
	_, pay := seedBillingRow(t, st)
	pay.Status = "paid"
	if err := st.UpdatePayment(pay); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	// Replayed partial refund (same refund id) books once.
	for i := 0; i < 3; i++ {
		got, applied, err := st.ApplyPaymentRefund(pay, 200, "re_1", "", now)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 && applied != 200 {
			t.Fatalf("first applied=%d want 200", applied)
		}
		if i > 0 && applied != 0 {
			t.Fatalf("replay %d applied=%d want 0", i, applied)
		}
		if got.RefundAmountMinor != 200 {
			t.Fatalf("refund total=%d want 200", got.RefundAmountMinor)
		}
	}
	// A distinct refund larger than the remainder is capped.
	got, applied, err := st.ApplyPaymentRefund(pay, 400, "re_2", "", now)
	if err != nil || applied != 299 || got.Status != "refunded" || got.RefundAmountMinor != 499 {
		t.Fatalf("cap: applied=%d got=%+v err=%v", applied, got, err)
	}
	// Further distinct refunds conflict; replay of re_2 is idempotent.
	if _, _, err := st.ApplyPaymentRefund(pay, 1, "re_3", "", now); !errors.Is(err, ErrConflict) {
		t.Fatalf("over-refund: err=%v want ErrConflict", err)
	}
	if _, applied, err := st.ApplyPaymentRefund(pay, 400, "re_2", "", now); err != nil || applied != 0 {
		t.Fatalf("replay after full: applied=%d err=%v", applied, err)
	}
}

func TestApplyPaymentRefundConcurrent(t *testing.T) {
	st := NewMemoryStore()
	_, pay := seedBillingRow(t, st)
	pay.Status = "paid"
	if err := st.UpdatePayment(pay); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	// 10 concurrent partial refunds of 100 against 499: total booked
	// must be exactly 499, never more, no lost updates.
	var wg sync.WaitGroup
	applied := make([]int64, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, a, _ := st.ApplyPaymentRefund(pay, 100, string(rune('a'+i)), "", now)
			applied[i] = a
		}(i)
	}
	wg.Wait()
	var total int64
	for _, a := range applied {
		total += a
	}
	if total != 499 {
		t.Fatalf("concurrent applied total=%d want 499", total)
	}
	if got, _ := st.PaymentByID(pay.ID); got.RefundAmountMinor != 499 || got.Status != "refunded" {
		t.Fatalf("final payment: %+v", got)
	}
}

func TestSaveSubscriptionOptimisticConcurrency(t *testing.T) {
	st := NewMemoryStore()
	now := time.Now().UTC()
	sub := Subscription{
		ID: "sub-1", UserID: "u1", PlanSlug: "pro", Status: "active",
		Gateway: "stripe", Currency: "USD", CreatedAt: now, UpdatedAt: now,
	}
	if err := st.SaveSubscription(sub); err != nil {
		t.Fatal(err)
	}
	// Fresh read saves fine and bumps the version.
	fresh, _ := st.SubscriptionByUser("u1")
	fresh.Status = "refunded"
	fresh.PlanSlug = "free"
	if err := st.SaveSubscription(fresh); err != nil {
		t.Fatal(err)
	}
	// The stale pre-downgrade copy must not resurrect pro/active.
	stale := sub
	stale.Status = "grace"
	if err := st.SaveSubscription(stale); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale save: err=%v want ErrConflict", err)
	}
	if got, _ := st.SubscriptionByUser("u1"); got.PlanSlug != "free" || got.Status != "refunded" {
		t.Fatalf("subscription resurrected by stale save: %+v", got)
	}
}

// Live Postgres parity for the #75/#76 store paths; runs only when
// TEST_DATABASE_URL is set (same gate as TestPostgresStoreLive).
func TestPostgresBillingConcurrencyLive(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	st, err := OpenPostgres(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UTC()
	user := User{
		ID: pgTestUUID(), Email: "pg-billing-" + pgTestUUID()[:8] + "@example.com",
		Name: "PG", PasswordHash: "x", Role: RoleCustomer, PlanSlug: "pro", CreatedAt: now,
	}
	if err := st.CreateUser(user); err != nil {
		t.Fatal(err)
	}
	// #75: lemonsqueezy gateway + refunded status pass the CHECKs.
	sub := Subscription{
		ID: pgTestUUID(), UserID: user.ID, PlanSlug: "pro", Status: "active",
		Gateway: "lemonsqueezy", Currency: "USD", CreatedAt: now, UpdatedAt: now,
	}
	if err := st.SaveSubscription(sub); err != nil {
		t.Fatalf("save lemonsqueezy subscription: %v", err)
	}
	fresh, ok := st.SubscriptionByUser(user.ID)
	if !ok {
		t.Fatal("subscription not found")
	}
	fresh.Status = "refunded"
	fresh.PlanSlug = "free"
	if err := st.SaveSubscription(fresh); err != nil {
		t.Fatalf("save refunded status: %v", err)
	}
	// Stale copy (old version) must conflict, not resurrect.
	stale := sub
	stale.Status = "active"
	stale.PlanSlug = "pro"
	if err := st.SaveSubscription(stale); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale subscription save: err=%v want ErrConflict", err)
	}

	inv, err := st.CreateInvoice(Invoice{
		ID: pgTestUUID(), UserID: user.ID, PlanSlug: "pro", AmountMinor: 499,
		Currency: "USD", Status: "open", Gateway: "paddle",
		IdempotencyKey: "pg-inv-" + pgTestUUID(), CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("create paddle invoice: %v", err)
	}
	pay := Payment{
		ID: pgTestUUID(), InvoiceID: inv.ID, UserID: user.ID, Gateway: "paddle",
		Currency: "USD", AmountMinor: 499, Status: "pending",
		IdempotencyKey: "pg-pay-" + pgTestUUID(), CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreatePayment(pay); err != nil {
		t.Fatalf("create paddle payment: %v", err)
	}
	claimed, won, err := st.ClaimInvoicePaid(inv.ID, "paddle", pay.ID, now)
	if err != nil || !won || claimed.GrantingPaymentID != pay.ID {
		t.Fatalf("claim: %+v won=%v err=%v", claimed, won, err)
	}
	// Stale invoice copy cannot move paid -> overdue.
	staleInv := inv
	staleInv.Status = "overdue"
	if err := st.UpdateInvoice(staleInv); !errors.Is(err, ErrConflict) {
		t.Fatalf("paid->overdue: err=%v want ErrConflict", err)
	}
	pay.Status = "paid"
	if err := st.UpdatePayment(pay); err != nil {
		t.Fatal(err)
	}
	// Atomic refund: replay dedupes, cap applies.
	if _, applied, err := st.ApplyPaymentRefund(pay, 200, "adj_1", "", now); err != nil || applied != 200 {
		t.Fatalf("partial refund: applied=%d err=%v", applied, err)
	}
	if _, applied, err := st.ApplyPaymentRefund(pay, 200, "adj_1", "", now); err != nil || applied != 0 {
		t.Fatalf("replayed refund: applied=%d err=%v", applied, err)
	}
	got, applied, err := st.ApplyPaymentRefund(pay, 400, "adj_2", "", now)
	if err != nil || applied != 299 || got.Status != "refunded" || got.RefundAmountMinor != 499 {
		t.Fatalf("capped refund: applied=%d got=%+v err=%v", applied, got, err)
	}
	// Stale payment copy cannot un-refund.
	stalePay := pay
	stalePay.Status = "paid"
	stalePay.RefundAmountMinor = 0
	if err := st.UpdatePayment(stalePay); !errors.Is(err, ErrConflict) {
		t.Fatalf("refunded->paid stale: err=%v want ErrConflict", err)
	}
}

func pgTestUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
