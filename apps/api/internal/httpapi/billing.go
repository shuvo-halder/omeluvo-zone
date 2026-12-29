package httpapi

// Phase 4 billing: subscription lifecycle, checkout, gateway callbacks
// and webhooks, grace period, suspension enforcement.
//
// Money rules: amounts are minor units; an invoice is only marked paid
// after server-side verification (webhook signature, gateway query, mock
// completion in dev, or an admin marking a manual payment). Callback
// query parameters alone are never trusted. Prices are drafts until the
// owner approves them (UI copy says so).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/billing"
	"github.com/omeluvo-zone/api/internal/store"
)

const gracePeriod = 7 * 24 * time.Hour

// requireNotSuspended blocks creation actions for suspended accounts.
// Login stays allowed; existing apps keep running.
func (s *Server) requireNotSuspended(w http.ResponseWriter, user store.User) bool {
	if user.Suspended() {
		writeError(w, http.StatusForbidden, "account_suspended",
			"Your account is suspended. Existing apps keep running, but creating new VPS/apps is disabled. Contact support.")
		return false
	}
	return true
}

// --- JSON shapes -----------------------------------------------------------

func tsPtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	v := t.UTC().Format(time.RFC3339)
	return &v
}

func subscriptionJSON(v store.Subscription) map[string]any {
	return map[string]any{
		"id": v.ID, "plan_slug": v.PlanSlug, "status": v.Status,
		"gateway": v.Gateway, "currency": v.Currency,
		"current_period_start": tsPtr(v.CurrentPeriodStart),
		"current_period_end":   tsPtr(v.CurrentPeriodEnd),
		"grace_ends_at":        tsPtr(v.GraceEndsAt),
		"cancel_at_period_end": v.CancelAtPeriodEnd,
		"pending_plan_slug":    v.PendingPlanSlug,
	}
}

func invoiceJSON(v store.Invoice) map[string]any {
	subtotal := v.SubtotalMinor
	if subtotal == 0 { // pre-VAT invoice
		subtotal = v.AmountMinor - v.TaxMinor
	}
	return map[string]any{
		"id": v.ID, "number": v.Number, "user_id": v.UserID,
		"subscription_id": v.SubscriptionID, "plan_slug": v.PlanSlug,
		"description": v.Description, "amount_minor": v.AmountMinor,
		"subtotal_minor": subtotal, "tax_minor": v.TaxMinor,
		"tax_rate_percent": float64(v.TaxRateBps) / 100,
		"currency":         v.Currency, "status": v.Status, "gateway": v.Gateway,
		"due_at": tsPtr(v.DueAt), "paid_at": tsPtr(v.PaidAt),
		"period_start": tsPtr(v.PeriodStart), "period_end": tsPtr(v.PeriodEnd),
		"created_at": v.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func paymentJSON(v store.Payment) map[string]any {
	return map[string]any{
		"id": v.ID, "invoice_id": v.InvoiceID, "user_id": v.UserID,
		"gateway": v.Gateway, "currency": v.Currency,
		"amount_minor": v.AmountMinor, "status": v.Status,
		"gateway_txn_id": v.GatewayTxnID, "reference": v.Reference,
		"refund_status": v.RefundStatus, "refund_gateway_ref": v.RefundGatewayRef,
		"refund_amount_minor": v.RefundAmountMinor, "refunded_at": tsPtr(v.RefundedAt),
		"dispute_status": v.DisputeStatus, "dispute_ref": v.DisputeRef,
		"disputed_at": tsPtr(v.DisputedAt),
		"created_at":  v.CreatedAt.UTC().Format(time.RFC3339),
	}
}

// ensureSubscription returns the user's subscription, creating a Free
// default on first sight (every account starts on Free).
func (s *Server) ensureSubscription(user store.User) store.Subscription {
	if sub, ok := s.store.SubscriptionByUser(user.ID); ok {
		return sub
	}
	now := time.Now().UTC()
	sub := store.Subscription{
		ID: auth.NewID(), UserID: user.ID, PlanSlug: user.PlanSlug,
		Status: "active", Gateway: "manual", Currency: "BDT",
		CreatedAt: now, UpdatedAt: now,
	}
	if user.PlanSlug == "" {
		sub.PlanSlug = "free"
	}
	if err := s.store.SaveSubscription(sub); err != nil {
		s.logger.Printf("billing: ensure subscription user=%s: %v", user.ID, err)
	}
	return sub
}

// vatTotals splits a plan price (subtotal) into VAT + total at the
// configured VAT_RATE (audit #9). Tax rounds half-up to minor units.
// Rate 0 (default) = tax 0, total = subtotal, as before.
func (s *Server) vatTotals(subtotal int64) (tax, total int64, rateBps int) {
	rateBps = s.cfg.VATRateBps()
	if rateBps == 0 || subtotal <= 0 {
		return 0, subtotal, rateBps
	}
	tax = (subtotal*int64(rateBps) + 5000) / 10000
	return tax, subtotal + tax, rateBps
}

func planPrice(plan store.Plan, currency string) int64 {
	if currency == "USD" {
		return int64(plan.PriceUSDCents)
	}
	return int64(plan.PriceBDTPaisa)
}

func (s *Server) handleBilling(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	plan, found := s.store.PlanBySlug(user.PlanSlug)
	if !found {
		plan, _ = s.store.PlanBySlug("free")
	}
	sub := s.ensureSubscription(user)
	invoices := s.store.ListInvoicesByUser(user.ID)
	invOut := make([]map[string]any, 0, len(invoices))
	for _, inv := range invoices {
		invOut = append(invOut, invoiceJSON(inv))
	}
	payments := s.store.ListPaymentsByUser(user.ID)
	payOut := make([]map[string]any, 0, len(payments))
	for _, p := range payments {
		payOut = append(payOut, paymentJSON(p))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"plan":         plan,
		"plans":        s.store.Plans(),
		"subscription": subscriptionJSON(sub),
		"usage": map[string]any{
			"nodes": s.store.CountNodesByOwner(user.ID), "node_limit": plan.NodeLimit,
			"servers": s.store.CountServersByOwner(user.ID), "server_limit": plan.ServerLimit,
		},
		"gateways":         s.gatewayRegistry().Statuses(),
		"invoices":         invOut,
		"payments":         payOut,
		"suspended":        user.Suspended(),
		"prices_are_draft": true,
	})
}

// --- checkout --------------------------------------------------------------

type checkoutRequest struct {
	PlanSlug string `json:"plan_slug"`
	Gateway  string `json:"gateway"`
	// Currency is only honoured for gateways that charge in either
	// currency (manual/mock: USD or BDT, #66); fixed-currency
	// gateways reject a mismatched value.
	Currency       string `json:"currency"`
	IdempotencyKey string `json:"idempotency_key"`
}

// prorationCredit is the unused-current-plan credit applied to a
// mid-cycle upgrade checkout (#66).
type prorationCredit struct {
	AmountMinor   int64
	FromPlan      string
	RemainingDays int
	PeriodDays    int
}

// prorationCreditFor computes the credit for upgrading from the
// subscription's current paid plan to target mid-cycle: remaining
// days / period days * current plan price, in the checkout currency.
// Zero unless it is a genuine upgrade (higher-ranked plan) on an
// active subscription whose period is still running and whose
// currency matches the checkout currency (no FX conversion). A
// partial remaining day counts as a full remaining day, so upgrading
// right after paying credits (nearly) the whole current price.
func (s *Server) prorationCreditFor(sub store.Subscription, target store.Plan, currency string, now time.Time) prorationCredit {
	if sub.Status != "active" || sub.PlanSlug == "" || sub.PlanSlug == "free" ||
		sub.PlanSlug == target.Slug || !strings.EqualFold(sub.Currency, currency) ||
		sub.CurrentPeriodEnd == nil || !sub.CurrentPeriodEnd.After(now) {
		return prorationCredit{}
	}
	current, found := s.store.PlanBySlug(sub.PlanSlug)
	if !found || planRankCompare(target, current) <= 0 {
		return prorationCredit{}
	}
	// #76 double-dip: a fully refunded / disputed current period
	// (CancelAtPeriodEnd scheduled by downgradeForRefundOrDispute)
	// earns no credit — the customer already got that money back.
	// A legitimate covering payment (duplicate-charge refund case)
	// keeps the credit, capped at the net amount actually paid.
	badCover, legitNet, hasLegit := s.coveringPaymentSummary(sub)
	if badCover && !hasLegit {
		return prorationCredit{}
	}
	price := planPrice(current, currency)
	if price <= 0 {
		return prorationCredit{}
	}
	start := sub.CurrentPeriodEnd.AddDate(0, -1, 0)
	if sub.CurrentPeriodStart != nil {
		start = *sub.CurrentPeriodStart
	}
	periodDays := int((sub.CurrentPeriodEnd.Sub(start) + 24*time.Hour - 1) / (24 * time.Hour))
	if periodDays <= 0 {
		return prorationCredit{}
	}
	remainingDays := int((sub.CurrentPeriodEnd.Sub(now) + 24*time.Hour - 1) / (24 * time.Hour))
	if remainingDays > periodDays {
		remainingDays = periodDays
	}
	if remainingDays <= 0 {
		return prorationCredit{}
	}
	// Round half-up to minor units.
	amount := (price*int64(remainingDays) + int64(periodDays)/2) / int64(periodDays)
	if hasLegit && amount > legitNet {
		amount = legitNet // never credit more than net cash paid
	}
	if amount <= 0 {
		return prorationCredit{}
	}
	return prorationCredit{
		AmountMinor: amount, FromPlan: current.Slug,
		RemainingDays: remainingDays, PeriodDays: periodDays,
	}
}

// paymentProrationCredit reads the credit recorded in a payment's
// metadata at checkout (0 when none).
func paymentProrationCredit(payment store.Payment) int64 {
	var meta struct {
		ProrationCreditMinor int64 `json:"proration_credit_minor"`
	}
	if json.Unmarshal([]byte(payment.RawPayload), &meta) == nil {
		return meta.ProrationCreditMinor
	}
	return 0
}

// paymentCoversPeriod reports whether payment/invoice paid for the
// subscription's current period: renewal invoices carry the period
// explicitly; checkout invoices have no period and their payment was
// created at (approx.) the period start.
func paymentCoversPeriod(payment store.Payment, invoice store.Invoice, sub store.Subscription) bool {
	if invoice.PlanSlug != sub.PlanSlug || sub.CurrentPeriodEnd == nil {
		return false
	}
	end := *sub.CurrentPeriodEnd
	start := end.AddDate(0, -1, 0)
	if sub.CurrentPeriodStart != nil {
		start = *sub.CurrentPeriodStart
	}
	if invoice.PeriodStart != nil && invoice.PeriodEnd != nil {
		return invoice.PeriodStart.Before(end) && invoice.PeriodEnd.After(start)
	}
	return !payment.CreatedAt.Before(start.Add(-24*time.Hour)) && payment.CreatedAt.Before(end)
}

// coveringPaymentSummary scans the user's payments covering the
// current period: badCover = a refunded/disputed covering payment
// exists; legitNet/hasLegit = best net (amount - refunded) of a
// paid, undisputed covering payment.
func (s *Server) coveringPaymentSummary(sub store.Subscription) (badCover bool, legitNet int64, hasLegit bool) {
	for _, payment := range s.store.ListPaymentsByUser(sub.UserID) {
		invoice, ok := s.store.InvoiceByID(payment.InvoiceID)
		if !ok || !paymentCoversPeriod(payment, invoice, sub) {
			continue
		}
		if payment.Status == "refunded" || payment.DisputeStatus == "disputed" {
			badCover = true
		}
		if (payment.Status == "paid" || payment.Status == "partially_refunded") &&
			payment.DisputeStatus != "disputed" {
			if net := payment.AmountMinor - payment.RefundAmountMinor; !hasLegit || net > legitNet {
				legitNet, hasLegit = net, true
			}
		}
	}
	return badCover, legitNet, hasLegit
}

// legitCoveringPayment returns another paid, undisputed payment that
// covers the current period (#76: refunding/disputing a duplicate
// payment must not cancel the legitimate subscription).
func (s *Server) legitCoveringPayment(sub store.Subscription, excludePaymentID string) (store.Payment, bool) {
	for _, payment := range s.store.ListPaymentsByUser(sub.UserID) {
		if payment.ID == excludePaymentID {
			continue
		}
		if payment.Status != "paid" && payment.Status != "partially_refunded" {
			continue
		}
		if payment.DisputeStatus == "disputed" {
			continue
		}
		invoice, ok := s.store.InvoiceByID(payment.InvoiceID)
		if ok && paymentCoversPeriod(payment, invoice, sub) {
			return payment, true
		}
	}
	return store.Payment{}, false
}

func (s *Server) handleCheckout(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req checkoutRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	plan, found := s.store.PlanBySlug(strings.TrimSpace(req.PlanSlug))
	if !found || !plan.IsActive {
		writeError(w, http.StatusNotFound, "not_found", "Plan not found.")
		return
	}
	if plan.Slug == "free" {
		writeError(w, http.StatusBadRequest, "validation_error", "Free plan needs no checkout. Use downgrade to schedule it.")
		return
	}
	gw, found := s.gatewayRegistry().Get(strings.ToLower(strings.TrimSpace(req.Gateway)))
	if !found {
		writeError(w, http.StatusBadRequest, "validation_error", "Unknown payment gateway.")
		return
	}
	if !gw.Configured() {
		writeError(w, http.StatusServiceUnavailable, "gateway_not_configured",
			fmt.Sprintf("%s payments are not configured yet. Try manual payment or contact support.", gw.Name()))
		return
	}
	currency := gw.Currency()
	requestedCurrency := strings.ToUpper(strings.TrimSpace(req.Currency))
	if currency == "" {
		// Manual/mock charge in either currency (#66): honour the
		// customer's choice, BDT default (BD-first).
		currency = requestedCurrency
		if currency == "" {
			currency = "BDT"
		}
		if currency != "USD" && currency != "BDT" {
			writeError(w, http.StatusBadRequest, "validation_error", "Manual payment currency must be USD or BDT.")
			return
		}
	} else if requestedCurrency != "" && requestedCurrency != currency {
		writeError(w, http.StatusBadRequest, "validation_error",
			fmt.Sprintf("%s charges in %s, not %s.", gw.Name(), currency, requestedCurrency))
		return
	}
	subtotal := planPrice(plan, currency)
	if subtotal <= 0 {
		writeError(w, http.StatusBadRequest, "validation_error", "This plan has no price in "+currency+" yet (draft pricing).")
		return
	}
	now := time.Now().UTC()
	sub := s.ensureSubscription(user)
	// Mid-cycle upgrade proration (#66): credit the unused value of
	// the current plan against the new plan's price. VAT is charged
	// on the credited (taxable) remainder; the invoice total never
	// goes below 0 and any excess credit is not carried over.
	credit := s.prorationCreditFor(sub, plan, currency, now)
	taxable := subtotal - credit.AmountMinor
	if taxable < 0 {
		taxable = 0
	}
	tax, _, rateBps := s.vatTotals(taxable)
	amount := subtotal - credit.AmountMinor + tax
	if amount < 0 {
		credit.AmountMinor = subtotal + tax
		amount = 0
	}
	idem := strings.TrimSpace(req.IdempotencyKey)
	if idem == "" {
		idem = "checkout-" + auth.NewID()
	}
	// Idempotent replay: same key returns the existing attempt.
	if existing, ok := s.store.PaymentByIdempotencyKey(idem); ok && existing.UserID == user.ID {
		inv, _ := s.store.InvoiceByID(existing.InvoiceID)
		if existing.Gateway != gw.Name() || existing.Currency != currency || inv.PlanSlug != plan.Slug {
			writeError(w, http.StatusConflict, "idempotency_conflict",
				"This idempotency key was already used for a different checkout.")
			return
		}
		if existing.Status == "failed" {
			// Definitive failure: tell the client to start a fresh
			// attempt (new key) instead of replaying a dead payment.
			writeError(w, http.StatusBadGateway, "gateway_error",
				"The previous checkout attempt failed. Please try again.")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"invoice": invoiceJSON(inv), "payment": paymentJSON(existing),
			"redirect_url": existing.Reference, "idempotent_replay": true,
			"proration_credit_minor": paymentProrationCredit(existing),
			"gateway":                existing.Gateway,
		})
		return
	}
	// Reuse an open invoice for the same plan+currency (e.g. renewal).
	var invoice store.Invoice
	for _, inv := range s.store.ListInvoicesByUser(user.ID) {
		if inv.PlanSlug == plan.Slug && inv.Currency == currency &&
			(inv.Status == "open" || inv.Status == "overdue") && inv.AmountMinor == amount &&
			// A credited amount must not silently reuse an unrelated
			// (e.g. renewal) invoice that lacks the credit record.
			(credit.AmountMinor == 0 || strings.Contains(inv.Description, "proration credit")) {
			invoice = inv
			break
		}
	}
	if invoice.ID == "" {
		due := now.Add(gracePeriod)
		description := plan.Name + " plan — 1 month (draft price)"
		if credit.AmountMinor > 0 {
			// Record the credit on the invoice itself (no schema
			// change): description note + payment metadata below.
			description += fmt.Sprintf("; proration credit %s %s from %s (%d/%d days remaining)",
				billing.AmountDecimal(credit.AmountMinor), currency, credit.FromPlan,
				credit.RemainingDays, credit.PeriodDays)
		}
		created, err := s.store.CreateInvoice(store.Invoice{
			ID: auth.NewID(), UserID: user.ID, SubscriptionID: sub.ID,
			PlanSlug: plan.Slug, Description: description,
			AmountMinor: amount, SubtotalMinor: subtotal, TaxMinor: tax, TaxRateBps: rateBps,
			Currency: currency, Status: "open",
			Gateway: gw.Name(), IdempotencyKey: "invoice-" + idem,
			DueAt: &due, CreatedAt: now, UpdatedAt: now,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Could not create invoice.")
			return
		}
		invoice = created
	}
	payment := store.Payment{
		ID: auth.NewID(), InvoiceID: invoice.ID, UserID: user.ID,
		Gateway: gw.Name(), Currency: currency, AmountMinor: amount,
		Status: "pending", IdempotencyKey: idem, CreatedAt: now, UpdatedAt: now,
	}
	if credit.AmountMinor > 0 {
		meta, _ := json.Marshal(map[string]any{
			"proration_credit_minor":   credit.AmountMinor,
			"proration_from_plan":      credit.FromPlan,
			"proration_remaining_days": credit.RemainingDays,
			"proration_period_days":    credit.PeriodDays,
		})
		payment.RawPayload = string(meta)
	}
	if err := s.store.CreatePayment(payment); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create payment.")
		return
	}
	if amount == 0 {
		// Fully covered by proration credit: no gateway charge.
		s.applyPaidInvoice(invoice, payment, now)
		s.audit(user.ID, "billing.proration_zero_amount",
			fmt.Sprintf("%s credit=%d %s from %s", invoice.Number, credit.AmountMinor, currency, credit.FromPlan))
		paidInvoice, _ := s.store.InvoiceByID(invoice.ID)
		paidPayment, _ := s.store.PaymentByID(payment.ID)
		writeJSON(w, http.StatusCreated, map[string]any{
			"invoice": invoiceJSON(paidInvoice), "payment": paymentJSON(paidPayment),
			"instructions":           "Covered in full by proration credit from your current plan — no payment needed.",
			"proration_credit_minor": credit.AmountMinor,
			"gateway":                gw.Name(),
		})
		return
	}
	result, err := gw.CreateCheckout(r.Context(), billing.CheckoutRequest{
		PaymentID: payment.ID,
		InvoiceID: invoice.ID, InvoiceNumber: invoice.Number,
		UserID: user.ID, Email: user.Email, PlanSlug: plan.Slug, PlanName: plan.Name,
		AmountMinor: amount, Currency: currency,
		SuccessURL:     s.cfg.PanelPublicURL + "/dashboard/billing?checkout=success",
		CancelURL:      s.cfg.PanelPublicURL + "/dashboard/billing?checkout=cancelled",
		CallbackURL:    s.cfg.APIPublicURL + "/api/v1/billing/" + gw.Name() + "/callback",
		IdempotencyKey: idem,
	})
	if err != nil {
		payment.Status = "failed"
		payment.UpdatedAt = time.Now().UTC()
		_ = s.store.UpdatePayment(payment)
		s.internalError(w, http.StatusBadGateway, "gateway_error", "The payment gateway could not start checkout. Please try again.", err)
		return
	}
	payment.GatewayTxnID = result.GatewayTxnID
	payment.Reference = result.RedirectURL
	if result.Instructions != "" {
		payment.Reference = result.Instructions
	}
	payment.UpdatedAt = time.Now().UTC()
	_ = s.store.UpdatePayment(payment)
	s.audit(user.ID, "billing.checkout_created", invoice.Number+" "+gw.Name())
	writeJSON(w, http.StatusCreated, map[string]any{
		"invoice":                invoiceJSON(invoice),
		"payment":                paymentJSON(payment),
		"redirect_url":           result.RedirectURL,
		"instructions":           result.Instructions,
		"proration_credit_minor": credit.AmountMinor,
		"gateway":                gw.Name(),
	})
}

// applyPaidInvoice activates/renews the subscription for a paid invoice.
// Only open/overdue invoices grant (#53): a payment landing on a void or
// refunded invoice, or a second payment on an already-paid invoice
// (double charge), is recorded as paid and audit-alarmed for refund —
// never silently left pending, never granted. Returns true when the
// subscription was granted/renewed.
func (s *Server) applyPaidInvoice(invoice store.Invoice, payment store.Payment, now time.Time) bool {
	// #65 atomic claim: conditional open/overdue -> paid transition;
	// exactly one concurrent webhook/callback/admin caller wins the
	// grant, losers fall into the non-open handling below.
	claimed, won, err := s.store.ClaimInvoicePaid(invoice.ID, payment.Gateway, payment.ID, now)
	if err == nil {
		invoice = claimed
	}
	if err != nil || !won {
		if fresh, ok := s.store.InvoiceByID(invoice.ID); ok {
			invoice = fresh
		}
		// #76 false double-charge alarm: fresh re-reads decide. A
		// concurrent duplicate delivery of the granting payment
		// (granting_payment_id == this payment) is a replay, not a
		// second charge; legacy invoices without a granting id fall
		// back to the fresh payment status.
		freshPayment, hasFresh := s.store.PaymentByID(payment.ID)
		if invoice.Status == "paid" &&
			(invoice.GrantingPaymentID == payment.ID ||
				(invoice.GrantingPaymentID == "" && hasFresh &&
					(freshPayment.Status == "paid" || freshPayment.Status == "partially_refunded" ||
						freshPayment.Status == "refunded"))) {
			return false // replay/concurrent delivery of granting payment
		}
		if hasFresh && freshPayment.Status == "refunded" {
			return false // already refunded; no alarm, no grant
		}
		// Record the money as paid (refundable), merging gateway
		// refs captured by this delivery onto the fresh row.
		record := payment
		if hasFresh {
			record = freshPayment
			if payment.GatewayPaymentRef != "" {
				record.GatewayPaymentRef = payment.GatewayPaymentRef
			}
			if payment.RawPayload != "" {
				record.RawPayload = payment.RawPayload
			}
		}
		if record.Status != "paid" && record.Status != "partially_refunded" {
			record.Status = "paid"
			record.UpdatedAt = now
			if uerr := s.store.UpdatePayment(record); uerr != nil {
				s.logger.Printf("billing: record non-open payment %s: %v", record.ID, uerr)
			}
		}
		action := "billing.paid_non_open_invoice"
		if invoice.Status == "paid" {
			action = "billing.double_charge"
		}
		s.audit(payment.UserID, action,
			fmt.Sprintf("%s invoice_status=%s payment=%s gateway=%s amount=%d %s — refund required, no grant",
				invoice.Number, invoice.Status, payment.ID, payment.Gateway, payment.AmountMinor, payment.Currency))
		s.logger.Printf("billing: %s invoice=%s status=%s payment=%s", action, invoice.Number, invoice.Status, payment.ID)
		return false
	}
	payment.Status = "paid"
	payment.UpdatedAt = now
	if uerr := s.store.UpdatePayment(payment); uerr != nil {
		// Concurrent duplicate may have marked it paid already;
		// anything else is logged, the grant below still proceeds
		// (invoice claim is the grant gate).
		if fresh, ok := s.store.PaymentByID(payment.ID); !ok || fresh.Status != "paid" {
			s.logger.Printf("billing: mark granting payment %s paid: %v", payment.ID, uerr)
		}
	}

	user, ok := s.store.UserByID(invoice.UserID)
	if !ok {
		return false
	}
	// Grant with optimistic-concurrency retry (#76): a concurrent
	// cancel/downgrade must not silently eat the paid grant, and
	// the grant must not silently eat that change either — re-read
	// and re-apply the grant fields on the fresh row.
	for attempt := 0; attempt < 3; attempt++ {
		sub := s.ensureSubscription(user)
		start := now
		end := start.AddDate(0, 1, 0)
		switch {
		case invoice.PeriodEnd != nil && !invoice.PeriodEnd.After(now):
			// #76 late renewal: the invoice period already ended
			// (paid after grace / long outage) — grant a fresh
			// month from now, not a period in the past.
			start, end = now, now.AddDate(0, 1, 0)
		case invoice.PeriodStart != nil:
			start = *invoice.PeriodStart
			if invoice.PeriodEnd != nil {
				end = *invoice.PeriodEnd
			} else {
				end = start.AddDate(0, 1, 0)
			}
		case sub.CurrentPeriodEnd != nil && sub.CurrentPeriodEnd.After(now) && sub.PlanSlug == invoice.PlanSlug:
			start = *sub.CurrentPeriodEnd // renewal extends from current period end
			end = start.AddDate(0, 1, 0)
		}
		sub.PlanSlug = invoice.PlanSlug
		sub.Status = "active"
		sub.Gateway = payment.Gateway
		sub.Currency = invoice.Currency
		sub.CurrentPeriodStart = &start
		sub.CurrentPeriodEnd = &end
		sub.GraceEndsAt = nil
		sub.CancelAtPeriodEnd = false
		sub.PendingPlanSlug = ""
		sub.UpdatedAt = now
		err := s.store.SaveSubscription(sub)
		if err == nil {
			if uerr := s.store.UpdateUserPlan(user.ID, invoice.PlanSlug); uerr != nil {
				s.logger.Printf("billing: grant user-plan update user=%s: %v", user.ID, uerr)
			}
			s.audit(user.ID, "billing.invoice_paid", invoice.Number+" plan="+invoice.PlanSlug)
			s.emitWebhook(user.ID, "payment.succeeded", map[string]any{"invoice_id": invoice.ID, "invoice_number": invoice.Number, "amount_minor": invoice.AmountMinor, "currency": invoice.Currency, "gateway": payment.Gateway, "plan": invoice.PlanSlug})
			s.emitWebhook(user.ID, "subscription.changed", map[string]any{"plan": invoice.PlanSlug, "status": "active"})
			return true
		}
		if !errors.Is(err, store.ErrConflict) {
			s.logger.Printf("billing: grant subscription user=%s invoice=%s: %v", user.ID, invoice.Number, err)
			s.audit(user.ID, "billing.grant_failed", invoice.Number+" error="+err.Error())
			return false
		}
	}
	s.logger.Printf("billing: grant subscription user=%s invoice=%s: conflict after retries", user.ID, invoice.Number)
	s.audit(user.ID, "billing.grant_failed", invoice.Number+" error=subscription conflict after retries")
	return false
}

func (s *Server) failPayment(payment store.Payment, raw string) {
	if payment.Status == "paid" {
		return
	}
	payment.Status = "failed"
	if raw != "" {
		payment.RawPayload = raw
	}
	payment.UpdatedAt = time.Now().UTC()
	_ = s.store.UpdatePayment(payment)
}

// verifyAndApply checks amount AND currency against the invoice before
// applying (audit issue #4). Both must be present and exactly equal:
// a missing/zero amount or a missing/mismatched currency is audited
// and rejected, never treated as "gateway didn't say, assume paid".
// The payment is left pending (not failed) on mismatch so a corrected
// gateway event can still apply; the audit entry is the alarm.
func (s *Server) verifyAndApply(payment store.Payment, res billing.VerifyResult) bool {
	invoice, ok := s.store.InvoiceByID(payment.InvoiceID)
	if !ok {
		return false
	}
	if !res.Paid {
		s.failPayment(payment, res.Raw)
		return false
	}
	if res.AmountMinor <= 0 || res.AmountMinor != invoice.AmountMinor {
		s.audit(payment.UserID, "billing.amount_mismatch",
			fmt.Sprintf("%s gateway=%s invoice_amount=%d %s gateway_amount=%d",
				invoice.Number, payment.Gateway, invoice.AmountMinor, invoice.Currency, res.AmountMinor))
		s.logger.Printf("billing: amount mismatch invoice=%s gateway=%s want=%d got=%d",
			invoice.Number, payment.Gateway, invoice.AmountMinor, res.AmountMinor)
		return false
	}
	if currency := strings.ToUpper(strings.TrimSpace(res.Currency)); currency == "" || currency != strings.ToUpper(invoice.Currency) {
		s.audit(payment.UserID, "billing.currency_mismatch",
			fmt.Sprintf("%s gateway=%s invoice_currency=%s gateway_currency=%q",
				invoice.Number, payment.Gateway, invoice.Currency, res.Currency))
		s.logger.Printf("billing: currency mismatch invoice=%s gateway=%s want=%s got=%q",
			invoice.Number, payment.Gateway, invoice.Currency, res.Currency)
		return false
	}
	if res.Raw != "" {
		payment.RawPayload = res.Raw
	}
	if res.GatewayPaymentRef != "" {
		payment.GatewayPaymentRef = res.GatewayPaymentRef
	}
	s.applyPaidInvoice(invoice, payment, time.Now().UTC())
	return true
}

type mockCompleteRequest struct {
	PaymentID string `json:"payment_id"`
}

func (s *Server) handleMockComplete(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	gw, _ := s.gatewayRegistry().Get("mock")
	if gw == nil || !gw.Configured() {
		writeError(w, http.StatusServiceUnavailable, "gateway_not_configured", "Mock gateway is disabled.")
		return
	}
	var req mockCompleteRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	payment, ok := s.store.PaymentByID(strings.TrimSpace(req.PaymentID))
	if !ok || payment.UserID != user.ID || payment.Gateway != "mock" {
		writeError(w, http.StatusNotFound, "not_found", "Mock payment not found.")
		return
	}
	res, _ := gw.VerifyPayment(r.Context(), payment.GatewayTxnID)
	// Mock gateway moves no money and reports no amount/currency; the
	// dev-only completion echoes the payment record so the strict
	// verifyAndApply checks still run end to end.
	res.AmountMinor = payment.AmountMinor
	res.Currency = payment.Currency
	if !s.verifyAndApply(payment, res) {
		writeError(w, http.StatusBadRequest, "payment_failed", "Mock payment could not be applied.")
		return
	}
	invoice, _ := s.store.InvoiceByID(payment.InvoiceID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "invoice": invoiceJSON(invoice), "mock": true})
}

func (s *Server) handleBkashCallback(w http.ResponseWriter, r *http.Request) {
	s.gatewayCallback(w, r, "bkash", r.URL.Query().Get("paymentID"))
}

func (s *Server) handleNagadCallback(w http.ResponseWriter, r *http.Request) {
	ref := r.URL.Query().Get("payment_ref_id")
	if ref == "" {
		ref = r.URL.Query().Get("paymentRefId")
	}
	s.gatewayCallback(w, r, "nagad", ref)
}

func (s *Server) gatewayCallback(w http.ResponseWriter, r *http.Request, gateway, ref string) {
	redirect := s.cfg.PanelPublicURL + "/dashboard/billing?checkout=failed"
	defer func() { http.Redirect(w, r, redirect, http.StatusSeeOther) }()
	if ref == "" {
		return
	}
	payment, ok := s.store.PaymentByGatewayTxn(gateway, ref)
	if !ok {
		return
	}
	// #66: executing a bKash/Nagad callback moves money, so it
	// requires the payment owner's authenticated session. Anyone who
	// learns a gateway payment id must not be able to trigger the
	// execute/query (or probe its outcome) without logging in as the
	// owner. A missed callback is still reconciled by the
	// stale-pending job, which queries the gateway server-side.
	user, ok := s.sessionUser(r)
	if !ok || user.ID != payment.UserID {
		s.audit(payment.UserID, "billing.callback_unauthorized",
			fmt.Sprintf("gateway=%s payment=%s ref=%s", gateway, payment.ID, ref))
		s.logger.Printf("billing: %s callback for payment %s without owner session, not executed", gateway, payment.ID)
		return
	}
	gw, ok := s.gatewayRegistry().Get(gateway)
	if !ok || !gw.Configured() {
		return
	}
	res, err := gw.VerifyPayment(r.Context(), ref)
	if err != nil {
		s.logger.Printf("%s verify %s: %v", gateway, ref, err)
		return
	}
	if s.verifyAndApply(payment, res) {
		redirect = s.cfg.PanelPublicURL + "/dashboard/billing?checkout=success"
	}
}

// --- Stripe webhook ----------------------------------------------------------

func (s *Server) handleStripeWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Could not read webhook body.")
		return
	}
	if err := billing.VerifyWebhookSignature(body, r.Header.Get("Stripe-Signature"),
		s.effectiveGatewayConfig().StripeWebhookSecret, time.Now()); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_signature", "Webhook signature verification failed.")
		return
	}
	var event struct {
		ID   string `json:"id"`
		Type string `json:"type"`
		Data struct {
			Object struct {
				ID             string            `json:"id"`
				PaymentStatus  string            `json:"payment_status"`
				Status         string            `json:"status"`
				AmountTotal    int64             `json:"amount_total"`
				AmountPaid     int64             `json:"amount_paid"`
				Amount         int64             `json:"amount"`
				AmountReceived int64             `json:"amount_received"`
				Currency       string            `json:"currency"`
				PaymentIntent  string            `json:"payment_intent"`
				Metadata       map[string]string `json:"metadata"`
				// charge.refunded / refund.* / charge.dispute.*
				AmountRefunded int64  `json:"amount_refunded"`
				Charge         string `json:"charge"`
				Reason         string `json:"reason"`
				Refunds        struct {
					Data []struct {
						ID string `json:"id"`
					} `json:"data"`
				} `json:"refunds"`
			} `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &event); err != nil || event.ID == "" {
		writeError(w, http.StatusBadRequest, "invalid_event", "Webhook event is malformed.")
		return
	}
	// #54 process-then-record: recording first meant a crash/mismatch
	// lost the grant forever (retry deduped as duplicate). Processing
	// is idempotent (paid-payment replay guard, cumulative refund
	// deltas), so replays are safe; failures return 500 unrecorded so
	// Stripe retries.
	obj := event.Data.Object
	processingFailed := false
	// Granting events and what "paid" means for each (audit issue #4):
	// a completed Checkout Session is NOT necessarily paid — delayed
	// payment methods complete with payment_status="unpaid" and only
	// later fire async_payment_succeeded. Granting on status="complete"
	// alone gave the plan away for free.
	grant := false
	var amount int64
	switch event.Type {
	case "checkout.session.completed", "checkout.session.async_payment_succeeded":
		grant = obj.PaymentStatus == "paid"
		amount = obj.AmountTotal
	case "invoice.paid":
		grant = obj.Status == "paid"
		amount = obj.AmountPaid
	case "payment_intent.succeeded":
		grant = obj.Status == "succeeded"
		amount = obj.AmountReceived
		if amount == 0 {
			amount = obj.Amount
		}
	}
	switch {
	case grant:
		payment, state := s.stripeGrantPayment(event.Type, obj.ID, obj.Metadata["invoice_id"])
		if state == grantAlreadyRecorded {
			break // duplicate delivery of an already-recorded payment
		}
		if state != grantFound {
			s.logger.Printf("stripe webhook %s: no matching payment (object %s)", event.ID, obj.ID)
			processingFailed = true
			break
		}
		// Capture the refund reference: checkout sessions carry
		// payment_intent; payment_intent events ARE the intent.
		paymentRef := obj.PaymentIntent
		if paymentRef == "" && strings.HasPrefix(obj.ID, "pi_") {
			paymentRef = obj.ID
		}
		// Strict amount+currency check inside; mismatch = audit+reject
		// and 500 so Stripe retries (event stays unrecorded).
		if !s.verifyAndApply(payment, billing.VerifyResult{
			Paid: true, AmountMinor: amount, Currency: strings.ToUpper(obj.Currency),
			GatewayTxnID: obj.ID, GatewayPaymentRef: paymentRef, Raw: string(body),
		}) {
			processingFailed = true
		}
	case event.Type == "checkout.session.completed" ||
		event.Type == "checkout.session.async_payment_succeeded":
		// Completed but not paid (async method pending/failed): grant
		// nothing, fail nothing yet — async_payment_succeeded may
		// still arrive. Audit so the attempt is visible.
		if payment, ok := s.store.PaymentByGatewayTxn("stripe", obj.ID); ok {
			s.audit(payment.UserID, "billing.stripe_unpaid_complete",
				fmt.Sprintf("event=%s session=%s payment_status=%q", event.Type, obj.ID, obj.PaymentStatus))
		}
		s.logger.Printf("stripe webhook %s: %s not paid (payment_status=%q), no grant",
			event.ID, event.Type, obj.PaymentStatus)
	case event.Type == "charge.refunded":
		// Dashboard/API refund: amount_refunded is cumulative on the
		// charge, so apply only the delta over what we already booked
		// (admin-initiated refunds also fire this — delta prevents
		// double counting). Event-id dedupe above handles replays.
		payment, ok := s.findStripePayment(obj.PaymentIntent, obj.ID)
		if !ok {
			s.logger.Printf("stripe webhook %s: refund for unknown charge %s", event.ID, obj.ID)
			break
		}
		if !strings.EqualFold(obj.Currency, payment.Currency) {
			s.audit(payment.UserID, "billing.stripe_refund_mismatch",
				fmt.Sprintf("event=%s charge=%s currency=%s payment_currency=%s",
					event.ID, obj.ID, obj.Currency, payment.Currency))
			break
		}
		refundRef := obj.ID
		dedupeID := "" // charge id repeats across partial refunds
		if len(obj.Refunds.Data) > 0 {
			refundRef = obj.Refunds.Data[0].ID
			dedupeID = refundRef
		}
		s.applyWebhookRefund(payment, obj.AmountRefunded-payment.RefundAmountMinor, refundRef, dedupeID, body)
	case event.Type == "refund.created" || event.Type == "refund.updated":
		// Per-refund object: amount is this refund only. charge.refunded
		// fires for the same refund; whichever lands second is a no-op
		// (same refund ref here, zero cumulative delta there).
		if obj.Status != "succeeded" {
			break
		}
		payment, ok := s.findStripePayment(obj.PaymentIntent, obj.Charge)
		if !ok {
			s.logger.Printf("stripe webhook %s: refund %s for unknown charge %s", event.ID, obj.ID, obj.Charge)
			break
		}
		if !strings.EqualFold(obj.Currency, payment.Currency) {
			s.audit(payment.UserID, "billing.stripe_refund_mismatch",
				fmt.Sprintf("event=%s refund=%s currency=%s payment_currency=%s",
					event.ID, obj.ID, obj.Currency, payment.Currency))
			break
		}
		// Per-refund id is the dedupe key (#76 ledger): whichever of
		// refund.updated / charge.refunded lands second books zero.
		s.applyWebhookRefund(payment, obj.Amount, obj.ID, obj.ID, body)
	case event.Type == "charge.dispute.created" || event.Type == "charge.dispute.updated" ||
		event.Type == "charge.dispute.closed":
		payment, ok := s.findStripePayment(obj.PaymentIntent, obj.Charge)
		if !ok {
			s.logger.Printf("stripe webhook %s: dispute %s for unknown charge %s", event.ID, obj.ID, obj.Charge)
			break
		}
		now := time.Now().UTC()
		if fresh, ok := s.store.PaymentByID(payment.ID); ok {
			payment = fresh // never overwrite refund booking with a stale copy
		}
		payment.DisputeRef = obj.ID
		if event.Type == "charge.dispute.closed" {
			payment.DisputeStatus = "dispute_closed:" + obj.Status
		} else {
			payment.DisputeStatus = "disputed"
			if payment.DisputedAt == nil {
				payment.DisputedAt = &now
			}
		}
		payment.RawPayload = string(body)
		payment.UpdatedAt = now
		if err := s.store.UpdatePayment(payment); err != nil {
			s.logger.Printf("billing: dispute update payment=%s: %v", payment.ID, err)
		}
		switch {
		case event.Type == "charge.dispute.created":
			// #65 policy: dispute = immediate downgrade to Free
			// (tied to the granting period, #76).
			s.downgradeForRefundOrDispute(payment, now, true)
		case event.Type == "charge.dispute.closed" && obj.Status == "won":
			s.restoreDisputeWon(payment, now)
		case event.Type == "charge.dispute.closed" && obj.Status == "lost":
			s.downgradeForRefundOrDispute(payment, now, true)
		}
		s.audit(payment.UserID, "billing.stripe_dispute",
			fmt.Sprintf("%s event=%s dispute=%s charge=%s amount=%d %s reason=%s status=%s",
				payment.ID, event.Type, obj.ID, obj.Charge, obj.Amount, obj.Currency, obj.Reason, obj.Status))
	case event.Type == "checkout.session.expired" ||
		event.Type == "checkout.session.async_payment_failed" ||
		event.Type == "invoice.payment_failed" ||
		event.Type == "payment_intent.payment_failed":
		if payment, ok := s.store.PaymentByGatewayTxn("stripe", obj.ID); ok {
			s.failPayment(payment, string(body))
		}
	}
	if processingFailed {
		writeError(w, http.StatusInternalServerError, "processing_failed", "Webhook processing failed; please retry.")
		return
	}
	s.finishGatewayEvent(w, "stripe", event.ID, event.Type, body)
}

type grantLookup int

const (
	grantNotFound grantLookup = iota
	grantFound
	grantAlreadyRecorded
)

// stripeGrantPayment resolves the payment a Stripe granting event
// belongs to (#76). payment_intent.succeeded is looked up by the
// payment_intent reference first: if that payment is already paid /
// refunded the event is a duplicate delivery (success, no alarm,
// no re-grant). The metadata invoice fallback never picks an
// arbitrary pending payment for a payment_intent event — with
// several pending attempts it fails for retry, by which time
// checkout.session.completed has recorded the intent reference.
func (s *Server) stripeGrantPayment(eventType, objectID, invoiceID string) (store.Payment, grantLookup) {
	isPI := eventType == "payment_intent.succeeded"
	if isPI {
		if payment, ok := s.store.PaymentByGatewayRef("stripe", objectID); ok {
			if payment.Status == "paid" || payment.Status == "partially_refunded" ||
				payment.Status == "refunded" {
				return payment, grantAlreadyRecorded
			}
			return payment, grantFound
		}
	} else if payment, ok := s.store.PaymentByGatewayTxn("stripe", objectID); ok {
		if invoice, invOK := s.store.InvoiceByID(payment.InvoiceID); invOK &&
			invoice.Status == "paid" && invoice.GrantingPaymentID == payment.ID &&
			payment.Status == "paid" {
			return payment, grantAlreadyRecorded
		}
		return payment, grantFound
	}
	if invoiceID == "" {
		return store.Payment{}, grantNotFound
	}
	var pendings []store.Payment
	alreadyPaid := false
	for _, p := range s.store.ListPaymentsByInvoice(invoiceID) {
		if p.Gateway != "stripe" {
			continue
		}
		switch p.Status {
		case "pending", "failed":
			pendings = append(pendings, p)
		case "paid", "partially_refunded":
			alreadyPaid = true
		}
	}
	if isPI && len(pendings) != 1 {
		if len(pendings) == 0 && alreadyPaid {
			return store.Payment{}, grantAlreadyRecorded
		}
		return store.Payment{}, grantNotFound // ambiguous: retry later
	}
	if len(pendings) > 0 {
		return pendings[0], grantFound
	}
	if alreadyPaid {
		return store.Payment{}, grantAlreadyRecorded
	}
	return store.Payment{}, grantNotFound
}

// findStripePayment locates a payment by payment_intent / charge ref
// (refund + dispute webhooks carry those, not the checkout session id).
func (s *Server) findStripePayment(refs ...string) (store.Payment, bool) {
	for _, ref := range refs {
		if ref == "" {
			continue
		}
		if payment, ok := s.store.PaymentByGatewayRef("stripe", ref); ok {
			return payment, true
		}
	}
	return store.Payment{}, false
}

// --- cancel / downgrade ------------------------------------------------------

type cancelRequest struct {
	Immediate bool `json:"immediate"`
}

func (s *Server) handleCancelSubscription(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req cancelRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	sub := s.ensureSubscription(user)
	now := time.Now().UTC()
	if req.Immediate || sub.CurrentPeriodEnd == nil || !sub.CurrentPeriodEnd.After(now) {
		sub.PlanSlug = "free"
		sub.Status = "canceled"
		sub.CancelAtPeriodEnd = false
		sub.PendingPlanSlug = ""
		sub.GraceEndsAt = nil
		sub.UpdatedAt = now
		if err := s.store.SaveSubscription(sub); err != nil {
			writeError(w, http.StatusConflict, "conflict", "Subscription changed concurrently; please retry.")
			return
		}
		_ = s.store.UpdateUserPlan(user.ID, "free")
		s.audit(user.ID, "billing.canceled_immediate", "")
	} else {
		sub.CancelAtPeriodEnd = true
		sub.PendingPlanSlug = "free"
		sub.UpdatedAt = now
		if err := s.store.SaveSubscription(sub); err != nil {
			writeError(w, http.StatusConflict, "conflict", "Subscription changed concurrently; please retry.")
			return
		}
		s.audit(user.ID, "billing.cancel_scheduled", sub.CurrentPeriodEnd.Format(time.RFC3339))
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscription": subscriptionJSON(sub)})
}

// planRankCompare orders plans for upgrade/downgrade decisions:
// price first (USD cents, then BDT paisa), then resource limits.
func planRankCompare(a, b store.Plan) int {
	for _, pair := range [][2]int{
		{a.PriceUSDCents, b.PriceUSDCents},
		{a.PriceBDTPaisa, b.PriceBDTPaisa},
		{a.NodeLimit, b.NodeLimit},
		{a.ServerLimit, b.ServerLimit},
		{a.SubuserLimit, b.SubuserLimit},
		{a.BackupLimit, b.BackupLimit},
	} {
		if pair[0] != pair[1] {
			if pair[0] > pair[1] {
				return 1
			}
			return -1
		}
	}
	return 0
}

type downgradeRequest struct {
	PlanSlug string `json:"plan_slug"`
}

func (s *Server) handleDowngrade(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req downgradeRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	plan, found := s.store.PlanBySlug(strings.TrimSpace(req.PlanSlug))
	if !found || !plan.IsActive {
		writeError(w, http.StatusNotFound, "not_found", "Plan not found.")
		return
	}
	sub := s.ensureSubscription(user)
	// #51 paywall bypass: this endpoint must never grant a higher plan.
	// Rank by price (USD, then BDT), then limits; upgrades go through
	// checkout. Equal rank (same plan) is allowed as a no-op/schedule.
	current, found := s.store.PlanBySlug(sub.PlanSlug)
	if !found {
		current, _ = s.store.PlanBySlug("free")
	}
	if planRankCompare(plan, current) > 0 {
		writeError(w, http.StatusBadRequest, "validation_error",
			"That is an upgrade, not a downgrade. Use checkout to upgrade your plan.")
		return
	}
	now := time.Now().UTC()
	// Downgrades apply at period end (no refunds/proration in Phase 4);
	// data is never deleted — limits just block new creation afterwards.
	if sub.CurrentPeriodEnd == nil || !sub.CurrentPeriodEnd.After(now) || plan.Slug == user.PlanSlug {
		sub.PlanSlug = plan.Slug
		sub.PendingPlanSlug = ""
		sub.CancelAtPeriodEnd = plan.Slug == "free"
		if plan.Slug == "free" {
			sub.Status = "canceled"
		}
		sub.UpdatedAt = now
		if err := s.store.SaveSubscription(sub); err != nil {
			writeError(w, http.StatusConflict, "conflict", "Subscription changed concurrently; please retry.")
			return
		}
		_ = s.store.UpdateUserPlan(user.ID, plan.Slug)
	} else {
		sub.PendingPlanSlug = plan.Slug
		sub.CancelAtPeriodEnd = plan.Slug == "free"
		sub.UpdatedAt = now
		if err := s.store.SaveSubscription(sub); err != nil {
			writeError(w, http.StatusConflict, "conflict", "Subscription changed concurrently; please retry.")
			return
		}
	}
	s.audit(user.ID, "billing.downgrade", plan.Slug)
	writeJSON(w, http.StatusOK, map[string]any{"subscription": subscriptionJSON(sub)})
}

// --- invoices ----------------------------------------------------------------

func (s *Server) handleListInvoices(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	invoices := s.store.ListInvoicesByUser(user.ID)
	out := make([]map[string]any, 0, len(invoices))
	for _, inv := range invoices {
		out = append(out, invoiceJSON(inv))
	}
	writeJSON(w, http.StatusOK, map[string]any{"invoices": out})
}

func (s *Server) handleGetInvoice(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	invoice, ok := s.store.InvoiceByID(r.PathValue("id"))
	if !ok || (invoice.UserID != user.ID && user.Role != store.RoleAdmin) {
		writeError(w, http.StatusNotFound, "not_found", "Invoice not found.")
		return
	}
	payments := s.store.ListPaymentsByInvoice(invoice.ID)
	payOut := make([]map[string]any, 0, len(payments))
	for _, p := range payments {
		payOut = append(payOut, paymentJSON(p))
	}
	owner, _ := s.store.UserByID(invoice.UserID)
	writeJSON(w, http.StatusOK, map[string]any{
		"invoice":  invoiceJSON(invoice),
		"payments": payOut,
		"receipt": map[string]any{
			"billed_to": owner.Email, "billed_name": owner.Name,
			"seller": "Omeluvo Zone", "prices_are_draft": true,
		},
	})
}

// --- announcements (customer view) -------------------------------------------

func announcementJSON(v store.Announcement) map[string]any {
	return map[string]any{
		"id": v.ID, "title": v.Title, "body": v.Body, "active": v.Active,
		"kind": v.Kind, "status": v.Status,
		"starts_at": tsPtr(v.StartsAt), "ends_at": tsPtr(v.EndsAt),
		"created_at": v.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func (s *Server) handleAnnouncements(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticate(w, r); !ok {
		return
	}
	list := s.store.ListAnnouncements(true, time.Now().UTC())
	out := make([]map[string]any, 0, len(list))
	for _, a := range list {
		out = append(out, announcementJSON(a))
	}
	banner, _ := s.store.GetSetting("announcement_banner")
	writeJSON(w, http.StatusOK, map[string]any{"announcements": out, "banner": banner})
}

// --- billing scheduler ---------------------------------------------------------

// stalePendingAfter is how long a payment may stay pending before
// the reconcile job queries/expires it (#66).
const stalePendingAfter = 24 * time.Hour

// expireStalePayment fails a stale pending payment and audits it.
// The invoice stays open so the customer can retry checkout; a late
// gateway webhook can still grant via applyPaidInvoice.
func (s *Server) expireStalePayment(payment store.Payment, now time.Time, reason string) {
	payment.Status = "failed"
	meta := map[string]any{}
	_ = json.Unmarshal([]byte(payment.RawPayload), &meta)
	meta["expired_reason"] = reason
	meta["expired_at"] = now.UTC().Format(time.RFC3339)
	if raw, err := json.Marshal(meta); err == nil {
		payment.RawPayload = string(raw)
	}
	payment.UpdatedAt = now
	_ = s.store.UpdatePayment(payment)
	s.audit(payment.UserID, "billing.payment_expired",
		fmt.Sprintf("payment=%s gateway=%s invoice_id=%s amount=%d %s age_hours=%.0f reason=%s",
			payment.ID, payment.Gateway, payment.InvoiceID, payment.AmountMinor,
			payment.Currency, now.Sub(payment.CreatedAt).Hours(), reason))
}

// reconcileStalePayments handles pending payments older than 24h
// (#66): adapters with a server-side status query (bKash/Nagad) are
// queried first — a payment the customer actually completed (missed
// callback) is granted through the strict verifyAndApply checks, an
// unpaid one is failed. Everything else (webhook-only gateways,
// manual, mock, unconfigured adapter, missing gateway reference)
// expires with an audit entry. A gateway query error leaves the
// payment pending for the next hourly run instead of expiring a
// possibly-paid payment on a transient failure.
func (s *Server) reconcileStalePayments(now time.Time) {
	registry := s.gatewayRegistry()
	payments := s.store.ListAllPayments() // newest first
	processed := 0
	for i := len(payments) - 1; i >= 0 && processed < 50; i-- {
		payment := payments[i]
		if payment.Status != "pending" || payment.CreatedAt.After(now.Add(-stalePendingAfter)) {
			continue
		}
		processed++
		gw, found := registry.Get(payment.Gateway)
		querier, supports := gw.(billing.StatusQuerier)
		switch {
		case !found || !supports || !querier.SupportsStatusQuery():
			s.expireStalePayment(payment, now, "stale_pending_no_status_query")
		case !gw.Configured():
			s.expireStalePayment(payment, now, "stale_pending_gateway_not_configured")
		case payment.GatewayTxnID == "":
			s.expireStalePayment(payment, now, "stale_pending_missing_gateway_ref")
		default:
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			res, err := gw.VerifyPayment(ctx, payment.GatewayTxnID)
			cancel()
			if err != nil {
				s.logger.Printf("billing: stale %s payment %s query failed, will retry: %v",
					payment.Gateway, payment.ID, err)
				continue
			}
			if s.verifyAndApply(payment, res) {
				s.audit(payment.UserID, "billing.payment_reconciled",
					fmt.Sprintf("payment=%s gateway=%s amount=%d %s",
						payment.ID, payment.Gateway, payment.AmountMinor, payment.Currency))
				continue
			}
			// Not paid (already failed by verifyAndApply) or amount/
			// currency mismatch (left pending there): expire either
			// way so it is not re-queried forever.
			reason := "stale_pending_gateway_not_paid"
			if res.Paid {
				reason = "stale_pending_amount_or_currency_mismatch"
			}
			if fresh, ok := s.store.PaymentByID(payment.ID); ok {
				payment = fresh
			}
			s.expireStalePayment(payment, now, reason)
		}
	}
}

// billingTick drives renewals, grace expiry and overdue marking. Called
// from the Phase 3 scheduler every 30s; safe to call repeatedly.
func (s *Server) billingTick(now time.Time) {
	// Stale-pending reconcile (#66), throttled to hourly: gateway
	// status queries are network calls, not 30s-tick work.
	if s.lastStalePaymentCheck.IsZero() || !now.Before(s.lastStalePaymentCheck.Add(time.Hour)) {
		s.lastStalePaymentCheck = now
		s.reconcileStalePayments(now)
	}
	for _, sub := range s.store.ListSubscriptions() {
		user, ok := s.store.UserByID(sub.UserID)
		if !ok {
			continue
		}
		switch sub.Status {
		case "active", "trialing":
			if sub.CurrentPeriodEnd == nil || sub.CurrentPeriodEnd.After(now) || sub.PlanSlug == "free" {
				continue
			}
			// Period ended.
			if sub.CancelAtPeriodEnd || sub.PendingPlanSlug == "free" {
				s.downgradeToFree(sub, user, now, "canceled")
				continue
			}
			target := sub.PlanSlug
			if sub.PendingPlanSlug != "" {
				target = sub.PendingPlanSlug
			}
			plan, found := s.store.PlanBySlug(target)
			if !found {
				continue
			}
			subtotal := planPrice(plan, sub.Currency)
			tax, amount, rateBps := s.vatTotals(subtotal)
			periodStart := *sub.CurrentPeriodEnd
			periodEnd := periodStart.AddDate(0, 1, 0)
			graceEnd := periodEnd.Add(-time.Duration(0)) // placeholder, set below
			graceEnd = now.Add(gracePeriod)
			// Renewal invoice (idempotent per subscription+period).
			idem := fmt.Sprintf("renewal-%s-%d", sub.ID, periodStart.Unix())
			invoice, err := s.store.CreateInvoice(store.Invoice{
				ID: auth.NewID(), UserID: user.ID, SubscriptionID: sub.ID,
				PlanSlug: target, Description: plan.Name + " plan renewal — 1 month (draft price)",
				AmountMinor: amount, SubtotalMinor: subtotal, TaxMinor: tax, TaxRateBps: rateBps,
				Currency: sub.Currency, Status: "open",
				Gateway: sub.Gateway, IdempotencyKey: idem,
				DueAt: &graceEnd, PeriodStart: &periodStart, PeriodEnd: &periodEnd,
				CreatedAt: now, UpdatedAt: now,
			})
			if err != nil {
				s.logger.Printf("billing renewal invoice %s: %v", sub.ID, err)
				continue
			}
			_ = invoice
			sub.Status = "grace"
			sub.GraceEndsAt = &graceEnd
			sub.PendingPlanSlug = ""
			sub.UpdatedAt = now
			if err := s.store.SaveSubscription(sub); err != nil {
				// Concurrent change (cancel/payment): next tick
				// re-reads and re-decides; renewal invoice is
				// idempotent per period.
				s.logger.Printf("billing: grace transition sub=%s: %v", sub.ID, err)
				continue
			}
			s.audit(user.ID, "billing.grace_started", invoice.Number+" until "+graceEnd.Format(time.RFC3339))
		case "grace", "past_due":
			if sub.GraceEndsAt != nil && !sub.GraceEndsAt.After(now) {
				// Grace expired: downgrade to Free limits, keep all data.
				for _, inv := range s.store.ListInvoicesByUser(user.ID) {
					if inv.Status == "open" {
						inv.Status = "overdue"
						inv.UpdatedAt = now
						_ = s.store.UpdateInvoice(inv)
					}
				}
				s.downgradeToFree(sub, user, now, "expired")
			}
		}
	}
	// Renewal/dunning emails (audit #9), after transitions so a
	// just-graced subscription is reminded in the same tick.
	s.billingRemindersTick(now)
	// Mark stale open invoices overdue (outside grace handling above).
	for _, inv := range s.store.ListAllInvoices() {
		if inv.Status == "open" && inv.DueAt != nil && inv.DueAt.Before(now.Add(-gracePeriod)) {
			inv.Status = "overdue"
			inv.UpdatedAt = now
			_ = s.store.UpdateInvoice(inv)
		}
	}
}

// downgradeForRefundOrDispute applies the #65 plan policy: full refund
// keeps the plan until period end (cancel scheduled), dispute drops to
// Free immediately. Only when the subscription still runs the refunded
// invoice's plan (a later upgrade is not clobbered), the payment
// actually covers the current period, and no other legitimate payment
// covers it (#76: duplicate-payment refund/dispute must not cancel
// the legitimate subscription; an old period's refund/dispute must
// not cancel the current one).
func (s *Server) downgradeForRefundOrDispute(payment store.Payment, now time.Time, immediate bool) {
	invoice, ok := s.store.InvoiceByID(payment.InvoiceID)
	if !ok {
		return
	}
	user, ok := s.store.UserByID(payment.UserID)
	if !ok {
		return
	}
	sub := s.ensureSubscription(user)
	if sub.PlanSlug != invoice.PlanSlug || sub.PlanSlug == "free" {
		return
	}
	if legit, ok := s.legitCoveringPayment(sub, payment.ID); ok {
		s.audit(user.ID, "billing.downgrade_skipped_legit_payment",
			fmt.Sprintf("%s refunded/disputed payment=%s legit_payment=%s covers current period",
				invoice.Number, payment.ID, legit.ID))
		return
	}
	periodRunning := sub.CurrentPeriodEnd != nil && sub.CurrentPeriodEnd.After(now)
	if periodRunning && !paymentCoversPeriod(payment, invoice, sub) {
		s.audit(user.ID, "billing.downgrade_skipped_stale_period",
			fmt.Sprintf("%s payment=%s does not cover current period", invoice.Number, payment.ID))
		return
	}
	if immediate || !periodRunning {
		status := "refunded"
		if immediate {
			status = "disputed"
		}
		if s.downgradeToFree(sub, user, now, status) {
			s.audit(user.ID, "billing.downgrade_"+status, invoice.Number+" immediate")
		}
		return
	}
	// Schedule Free at period end, retrying on version conflict with
	// a fresh read (re-checking the plan still matches).
	for attempt := 0; attempt < 3; attempt++ {
		sub.CancelAtPeriodEnd = true
		sub.PendingPlanSlug = "free"
		sub.UpdatedAt = now
		err := s.store.SaveSubscription(sub)
		if err == nil {
			s.audit(user.ID, "billing.downgrade_refunded_scheduled",
				invoice.Number+" at "+sub.CurrentPeriodEnd.Format(time.RFC3339))
			return
		}
		if !errors.Is(err, store.ErrConflict) {
			s.logger.Printf("billing: schedule refund downgrade user=%s: %v", user.ID, err)
			s.audit(user.ID, "billing.downgrade_failed", invoice.Number+" schedule error="+err.Error())
			return
		}
		fresh, ok := s.store.SubscriptionByUser(user.ID)
		if !ok || fresh.PlanSlug != invoice.PlanSlug || fresh.PlanSlug == "free" {
			return
		}
		sub = fresh
	}
	s.audit(user.ID, "billing.downgrade_failed", invoice.Number+" schedule conflict after retries")
}

// restoreDisputeWon reinstates the plan after a dispute is won (#76):
// only a subscription this dispute downgraded (status disputed, plan
// free) is restored, with the period extended by the dispute
// duration so paid time lost during the dispute is returned. If the
// extended period already ended, nothing is restored.
func (s *Server) restoreDisputeWon(payment store.Payment, now time.Time) {
	invoice, ok := s.store.InvoiceByID(payment.InvoiceID)
	if !ok || invoice.PlanSlug == "" || invoice.PlanSlug == "free" ||
		payment.Status == "refunded" {
		return
	}
	user, ok := s.store.UserByID(payment.UserID)
	if !ok {
		return
	}
	for attempt := 0; attempt < 3; attempt++ {
		sub, ok := s.store.SubscriptionByUser(user.ID)
		if !ok || sub.Status != "disputed" || sub.PlanSlug != "free" ||
			sub.CurrentPeriodEnd == nil {
			return
		}
		end := *sub.CurrentPeriodEnd
		if payment.DisputedAt != nil && now.After(*payment.DisputedAt) {
			end = end.Add(now.Sub(*payment.DisputedAt))
		}
		if !end.After(now) {
			s.audit(user.ID, "billing.dispute_won_no_restore",
				invoice.Number+" period already ended")
			return
		}
		sub.PlanSlug = invoice.PlanSlug
		sub.Status = "active"
		sub.CurrentPeriodEnd = &end
		sub.CancelAtPeriodEnd = false
		sub.PendingPlanSlug = ""
		sub.GraceEndsAt = nil
		sub.UpdatedAt = now
		err := s.store.SaveSubscription(sub)
		if err == nil {
			_ = s.store.UpdateUserPlan(user.ID, invoice.PlanSlug)
			s.audit(user.ID, "billing.dispute_won_restored",
				invoice.Number+" plan="+invoice.PlanSlug+" until "+end.Format(time.RFC3339))
			s.emitWebhook(user.ID, "subscription.changed", map[string]any{"plan": invoice.PlanSlug, "status": "active"})
			return
		}
		if !errors.Is(err, store.ErrConflict) {
			s.logger.Printf("billing: dispute-won restore user=%s: %v", user.ID, err)
			s.audit(user.ID, "billing.dispute_won_restore_failed", invoice.Number+" error="+err.Error())
			return
		}
	}
}

// downgradeToFree persists the Free downgrade. A SaveSubscription
// failure must not be ignored (#75): the user plan is left untouched
// (so plan and subscription stay consistent), the failure is logged
// and audit-alarmed, and false is returned for callers that care.
func (s *Server) downgradeToFree(sub store.Subscription, user store.User, now time.Time, status string) bool {
	sub.PlanSlug = "free"
	sub.Status = status
	sub.CancelAtPeriodEnd = false
	sub.PendingPlanSlug = ""
	sub.GraceEndsAt = nil
	sub.UpdatedAt = now
	if err := s.store.SaveSubscription(sub); err != nil {
		s.logger.Printf("billing: downgrade to free failed user=%s status=%s: %v", user.ID, status, err)
		s.audit(user.ID, "billing.downgrade_failed",
			fmt.Sprintf("status=%s subscription=%s error=%v", status, sub.ID, err))
		return false
	}
	if err := s.store.UpdateUserPlan(user.ID, "free"); err != nil {
		s.logger.Printf("billing: downgrade user-plan update failed user=%s status=%s: %v", user.ID, status, err)
		s.audit(user.ID, "billing.downgrade_failed",
			fmt.Sprintf("status=%s user_plan_update error=%v", status, err))
		return false
	}
	s.audit(user.ID, "billing.downgraded_to_free", status)
	s.emitWebhook(user.ID, "subscription.changed", map[string]any{"plan": "free", "status": status})
	return true
}

// --- Lemon Squeezy + Paddle webhooks (merchant-of-record fallback) -------
//
// Same money rules as Stripe: signature verified on the raw body,
// event recorded for replay dedupe, strict amount+currency check in
// verifyAndApply before any grant. Refund events go through the same
// applyRefund bookkeeping as admin gateway refunds.

// finishGatewayEvent records the event AFTER successful processing
// (#54) and writes the ack. A duplicate here means a replay that was
// reprocessed idempotently.
func (s *Server) finishGatewayEvent(w http.ResponseWriter, gateway, eventID, eventType string, body []byte) {
	now := time.Now().UTC()
	inserted, err := s.store.RecordWebhookEvent(store.WebhookEvent{
		ID: auth.NewID(), Gateway: gateway, EventID: eventID, EventType: eventType,
		Payload: string(body), ProcessedAt: &now, CreatedAt: now,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not record webhook.")
		return
	}
	if !inserted {
		writeJSON(w, http.StatusOK, map[string]any{"received": true, "duplicate": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"received": true})
}

// findGatewayPayment locates a payment by gateway txn id, else by the
// invoice id round-tripped in checkout custom_data. statuses filters
// the invoice fallback (empty = any).
func (s *Server) findGatewayPayment(gateway, txnID, invoiceID string, statuses ...string) (store.Payment, bool) {
	if txnID != "" {
		if payment, ok := s.store.PaymentByGatewayTxn(gateway, txnID); ok {
			return payment, true
		}
	}
	if invoiceID == "" {
		return store.Payment{}, false
	}
	for _, p := range s.store.ListPaymentsByInvoice(invoiceID) {
		if p.Gateway != gateway {
			continue
		}
		if len(statuses) == 0 {
			return p, true
		}
		for _, status := range statuses {
			if p.Status == status {
				return p, true
			}
		}
	}
	return store.Payment{}, false
}

// applyWebhookRefund records a gateway-reported refund of delta minor
// units. Booking is atomic in the store (#76): dedupeID replays book
// zero, concurrent partial refunds serialize and cap at the
// remainder. Callers pass cumulative deltas (charge.refunded, Lemon
// Squeezy) or per-refund amounts (refund.updated, Paddle adjustment)
// with a dedupeID that is stable per refund, not per order/charge.
func (s *Server) applyWebhookRefund(payment store.Payment, delta int64, refundRef, dedupeID string, body []byte) {
	if delta <= 0 {
		return
	}
	// Fresh status check: a stale copy must not re-book a refund
	// another delivery already completed.
	if fresh, ok := s.store.PaymentByID(payment.ID); ok {
		payment = fresh
	}
	if payment.Status != "paid" && payment.Status != "partially_refunded" {
		return
	}
	payment.RefundStatus = "gateway_refunded"
	if refundRef != "" {
		payment.RefundGatewayRef = refundRef
	}
	payment.RawPayload = string(body)
	applied, err := s.applyRefund(&payment, delta, "", dedupeID, time.Now().UTC())
	if err != nil {
		s.logger.Printf("billing: webhook refund booking payment=%s delta=%d: %v", payment.ID, delta, err)
		return
	}
	if applied == 0 {
		return // replay, already booked
	}
	s.audit(payment.UserID, "billing."+payment.Gateway+"_refund_webhook",
		fmt.Sprintf("%s amount=%d %s refund_ref=%s", payment.ID, applied, payment.Currency, refundRef))
}

func (s *Server) handleLemonSqueezyWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Could not read webhook body.")
		return
	}
	if err := billing.VerifyLemonSqueezySignature(body, r.Header.Get("X-Signature"),
		s.effectiveGatewayConfig().LemonSqueezyWebhookSecret); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_signature", "Webhook signature verification failed.")
		return
	}
	var event struct {
		Meta struct {
			EventName  string            `json:"event_name"`
			CustomData map[string]string `json:"custom_data"`
		} `json:"meta"`
		Data struct {
			ID         string `json:"id"`
			Type       string `json:"type"`
			Attributes struct {
				Status         string `json:"status"`
				Total          int64  `json:"total"`
				Currency       string `json:"currency"`
				RefundedAmount int64  `json:"refunded_amount"`
				OrderID        int64  `json:"order_id"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &event); err != nil || event.Meta.EventName == "" || event.Data.ID == "" {
		writeError(w, http.StatusBadRequest, "invalid_event", "Webhook event is malformed.")
		return
	}
	// Lemon Squeezy sends no event id: dedupe on event+object+state,
	// including refunded_amount so partial-refund updates still apply.
	eventID := fmt.Sprintf("%s:%s:%s:%d:%d", event.Meta.EventName, event.Data.ID,
		event.Data.Attributes.Status, event.Data.Attributes.Total,
		event.Data.Attributes.RefundedAmount)
	processingFailed := false
	attrs := event.Data.Attributes
	invoiceID := event.Meta.CustomData["invoice_id"]
	switch event.Meta.EventName {
	case "order_created", "subscription_payment_success":
		if attrs.Status != "paid" {
			if attrs.Status == "failed" {
				if payment, ok := s.findGatewayPayment("lemonsqueezy", "", invoiceID, "pending"); ok {
					s.failPayment(payment, string(body))
				}
			} else {
				s.logger.Printf("lemonsqueezy webhook %s: status %q, no grant", eventID, attrs.Status)
			}
			break
		}
		payment, ok := s.findGatewayPayment("lemonsqueezy", "", invoiceID, "pending")
		if !ok {
			// Already-paid payment = replay, fine; otherwise retry.
			if _, paid := s.findGatewayPayment("lemonsqueezy", "", invoiceID, "paid"); !paid {
				s.logger.Printf("lemonsqueezy webhook %s: no matching pending payment (invoice %s)", eventID, invoiceID)
				processingFailed = true
			}
			break
		}
		// Refund reference: the order id (subscription invoices carry
		// their order_id; orders are their own id).
		paymentRef := event.Data.ID
		if attrs.OrderID != 0 {
			paymentRef = fmt.Sprintf("%d", attrs.OrderID)
		}
		if !s.verifyAndApply(payment, billing.VerifyResult{
			Paid: true, AmountMinor: attrs.Total, Currency: strings.ToUpper(attrs.Currency),
			GatewayTxnID: event.Data.ID, GatewayPaymentRef: paymentRef, Raw: string(body),
		}) {
			processingFailed = true
		}
	case "order_refunded":
		payment, ok := s.findGatewayPayment("lemonsqueezy", "", invoiceID, "paid", "partially_refunded")
		if !ok {
			s.logger.Printf("lemonsqueezy webhook %s: no matching paid payment (invoice %s)", eventID, invoiceID)
			break
		}
		// refunded_amount is cumulative: apply only the new delta.
		// The order id repeats across partial refunds, so the
		// dedupe key includes the cumulative total (#76).
		total := attrs.RefundedAmount
		if total == 0 {
			total = attrs.Total
		}
		s.applyWebhookRefund(payment, total-payment.RefundAmountMinor, event.Data.ID,
			fmt.Sprintf("lemonsqueezy:%s:%d", event.Data.ID, total), body)
	}
	if processingFailed {
		writeError(w, http.StatusInternalServerError, "processing_failed", "Webhook processing failed; please retry.")
		return
	}
	s.finishGatewayEvent(w, "lemonsqueezy", eventID, event.Meta.EventName, body)
}

func (s *Server) handlePaddleWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Could not read webhook body.")
		return
	}
	if err := billing.VerifyPaddleSignature(body, r.Header.Get("Paddle-Signature"),
		s.effectiveGatewayConfig().PaddleWebhookSecret, time.Now()); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_signature", "Webhook signature verification failed.")
		return
	}
	var event struct {
		EventID   string `json:"event_id"`
		EventType string `json:"event_type"`
		Data      struct {
			ID            string            `json:"id"`
			Status        string            `json:"status"`
			Action        string            `json:"action"`
			TransactionID string            `json:"transaction_id"`
			CurrencyCode  string            `json:"currency_code"`
			CustomData    map[string]string `json:"custom_data"`
			Details       struct {
				Totals struct {
					GrandTotal string `json:"grand_total"`
				} `json:"totals"`
			} `json:"details"`
			Totals struct {
				Total string `json:"total"`
			} `json:"totals"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &event); err != nil || event.EventID == "" || event.EventType == "" {
		writeError(w, http.StatusBadRequest, "invalid_event", "Webhook event is malformed.")
		return
	}
	processingFailed := false
	data := event.Data
	invoiceID := data.CustomData["invoice_id"]
	switch event.EventType {
	case "transaction.completed", "transaction.paid":
		if data.Status != "completed" && data.Status != "paid" {
			s.logger.Printf("paddle webhook %s: status %q, no grant", event.EventID, data.Status)
			break
		}
		payment, ok := s.findGatewayPayment("paddle", data.ID, invoiceID, "pending")
		if !ok {
			if _, paid := s.findGatewayPayment("paddle", data.ID, invoiceID, "paid"); !paid {
				s.logger.Printf("paddle webhook %s: no matching pending payment (txn %s)", event.EventID, data.ID)
				processingFailed = true
			}
			break
		}
		amount, err := billing.ParseMinorAmount(data.Details.Totals.GrandTotal)
		if err != nil {
			amount = 0 // strict check in verifyAndApply rejects + audits
		}
		if !s.verifyAndApply(payment, billing.VerifyResult{
			Paid: true, AmountMinor: amount, Currency: strings.ToUpper(data.CurrencyCode),
			GatewayTxnID: data.ID, GatewayPaymentRef: data.ID, Raw: string(body),
		}) {
			processingFailed = true
		}
	case "transaction.payment_failed", "transaction.canceled":
		if payment, ok := s.findGatewayPayment("paddle", data.ID, invoiceID, "pending"); ok {
			s.failPayment(payment, string(body))
		}
	case "adjustment.created", "adjustment.updated":
		if data.Action != "refund" || data.Status != "approved" {
			break
		}
		payment, ok := s.findGatewayPayment("paddle", data.TransactionID, invoiceID, "paid", "partially_refunded")
		if !ok {
			s.logger.Printf("paddle webhook %s: no matching paid payment (txn %s)", event.EventID, data.TransactionID)
			break
		}
		amount, err := billing.ParseMinorAmount(data.Totals.Total)
		if err != nil || amount <= 0 {
			s.logger.Printf("paddle webhook %s: bad refund total %q", event.EventID, data.Totals.Total)
			break
		}
		// Adjustment id dedupes created+updated replays (#76 ledger).
		s.applyWebhookRefund(payment, amount, data.ID, data.ID, body)
	}
	if processingFailed {
		writeError(w, http.StatusInternalServerError, "processing_failed", "Webhook processing failed; please retry.")
		return
	}
	s.finishGatewayEvent(w, "paddle", event.EventID, event.EventType, body)
}
