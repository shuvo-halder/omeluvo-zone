package store

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// Phase 4 types: billing lifecycle, gateway webhooks, admin completion.

type Subscription struct {
	ID                    string
	UserID                string
	PlanSlug              string
	Status                string // trialing|active|past_due|grace|canceled|expired|refunded|disputed
	Gateway               string // bkash|nagad|stripe|manual|mock|lemonsqueezy|paddle
	Currency              string // BDT|USD
	GatewayCustomerID     string
	GatewaySubscriptionID string
	CurrentPeriodStart    *time.Time
	CurrentPeriodEnd      *time.Time
	GraceEndsAt           *time.Time
	CancelAtPeriodEnd     bool
	PendingPlanSlug       string
	// Version is the optimistic-concurrency token (#76, migration
	// 0017): SaveSubscription on an existing row requires a match.
	Version   int64
	CreatedAt time.Time
	UpdatedAt time.Time
}

type Invoice struct {
	ID             string
	Number         string
	UserID         string
	SubscriptionID string
	PlanSlug       string
	Description    string
	// AmountMinor is the invoice TOTAL (subtotal + tax) — the amount
	// charged and verified against the gateway (audit #9 VAT).
	AmountMinor int64
	// SubtotalMinor is the pre-VAT amount; TaxMinor the VAT part;
	// TaxRateBps the VAT rate at issue time (1500 = 15.00%).
	// Pre-0007 invoices: subtotal = total, tax = 0.
	SubtotalMinor  int64
	TaxMinor       int64
	TaxRateBps     int
	Currency       string
	Status         string // draft|open|paid|void|overdue|failed|refunded
	Gateway        string
	GatewayInvoice string
	// GrantingPaymentID is the payment that claimed this invoice
	// paid (#76); "" for legacy/open invoices.
	GrantingPaymentID string
	IdempotencyKey    string
	DueAt          *time.Time
	PaidAt         *time.Time
	PeriodStart    *time.Time
	PeriodEnd      *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type Payment struct {
	ID           string
	InvoiceID    string
	UserID       string
	Gateway      string
	Currency     string
	AmountMinor  int64
	Status       string // pending|paid|failed|refunded|partially_refunded
	GatewayTxnID string
	// GatewayPaymentRef is the gateway-side payment reference needed
	// for refunds: Stripe payment_intent/charge id, bKash trxID
	// (GatewayTxnID is the checkout reference). "" when unknown —
	// refunds then fall back to labelled manual (audit #9).
	GatewayPaymentRef string
	IdempotencyKey    string
	Reference         string
	RawPayload        string
	// Refund tracking (audit #9): RefundStatus is "" |
	// gateway_refunded | manual_refund_recorded | refund_failed.
	RefundStatus      string
	RefundGatewayRef  string
	RefundAmountMinor int64
	RefundedAt        *time.Time
	// Dispute tracking (Stripe charge.dispute.* webhooks):
	// DisputeStatus is "" | disputed | dispute_closed:<status>.
	DisputeStatus string
	DisputeRef    string
	DisputedAt    *time.Time
	// ProcessedRefundIDs is a JSON array of gateway refund ids
	// already booked (#76, migration 0017); only ApplyPaymentRefund
	// appends to it, UpdatePayment never erases it.
	ProcessedRefundIDs string
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// processedRefundIDs parses the JSON ledger ("" / invalid = empty).
func processedRefundIDs(raw string) []string {
	var out []string
	if json.Unmarshal([]byte(raw), &out) != nil {
		return nil
	}
	return out
}

func refundIDProcessed(raw, refundID string) bool {
	if refundID == "" {
		return false
	}
	for _, id := range processedRefundIDs(raw) {
		if id == refundID {
			return true
		}
	}
	return false
}

func appendProcessedRefundID(raw, refundID string) string {
	ids := processedRefundIDs(raw)
	if refundID != "" && !refundIDProcessed(raw, refundID) {
		ids = append(ids, refundID)
	}
	if ids == nil {
		ids = []string{}
	}
	b, _ := json.Marshal(ids)
	return string(b)
}

// invoiceTransitionAllowed gates UpdateInvoice (#76): a stale copy
// must never move a paid/refunded invoice back to open/overdue/void,
// nor a void invoice anywhere. Same-status metadata updates pass.
func invoiceTransitionAllowed(from, to string) bool {
	if from == to {
		return true
	}
	switch from {
	case "draft":
		return to == "open" || to == "void" || to == "failed"
	case "open", "overdue":
		return to == "open" || to == "overdue" || to == "paid" || to == "void" || to == "failed"
	case "failed":
		return to == "open" || to == "void"
	case "paid":
		return to == "refunded"
	}
	return false // refunded, void, unknown: terminal
}

// paymentTransitionAllowed gates UpdatePayment (#76). failed -> paid
// stays legal: a late gateway webhook grants after stale-pending
// expiry. paid/partially_refunded/refunded never go back.
func paymentTransitionAllowed(from, to string) bool {
	if from == to {
		return true
	}
	switch from {
	case "pending":
		return to == "paid" || to == "failed"
	case "failed":
		return to == "paid"
	case "paid":
		return to == "partially_refunded" || to == "refunded"
	case "partially_refunded":
		return to == "refunded"
	}
	return false // refunded, unknown: terminal
}

type WebhookEvent struct {
	ID          string
	Gateway     string
	EventID     string
	EventType   string
	Payload     string
	ProcessedAt *time.Time
	CreatedAt   time.Time
}

type Announcement struct {
	ID        string
	Title     string
	Body      string
	Kind      string // announcement|incident|maintenance (0013)
	Status    string // incident: investigating|identified|monitoring|resolved
	Active    bool
	StartsAt  *time.Time
	EndsAt    *time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
}

type Ticket struct {
	ID        string
	UserID    string
	Subject   string
	Status    string // open|pending|answered|closed
	CreatedAt time.Time
	UpdatedAt time.Time
}

type TicketReply struct {
	ID        string
	TicketID  string
	UserID    string
	Body      string
	IsAdmin   bool
	CreatedAt time.Time
}

func invoiceNumber(now time.Time, seq int64) string {
	return fmt.Sprintf("OZ-%04d-%06d", now.UTC().Year(), seq)
}

// --- MemoryStore Phase 4 ---------------------------------------------------

func (s *MemoryStore) phase4Init() {
	if s.subsByID == nil {
		s.subsByID = map[string]Subscription{}
		s.invoicesByID = map[string]Invoice{}
		s.paymentsByID = map[string]Payment{}
		s.announceByID = map[string]Announcement{}
		s.ticketsByID = map[string]Ticket{}
		s.settings = map[string]string{}
	}
	if s.billingReminders == nil {
		s.billingReminders = map[string]bool{}
	}
}

func (s *MemoryStore) ListAllPlans() []Plan {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Plan, len(s.plans))
	copy(out, s.plans)
	return out
}

func (s *MemoryStore) UpdatePlan(p Plan) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.plans {
		if s.plans[i].Slug == p.Slug {
			s.plans[i] = p
			return nil
		}
	}
	return ErrNotFound
}

func (s *MemoryStore) CreatePlan(p Plan) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.plans {
		if e.Slug == p.Slug {
			return ErrEmailTaken // generic conflict; handler maps to 409
		}
	}
	s.plans = append(s.plans, p)
	return nil
}

func (s *MemoryStore) UpdateUserPlan(userID, planSlug string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.usersByID[userID]
	if !ok {
		return ErrNotFound
	}
	u.PlanSlug = planSlug
	s.usersByID[userID] = u
	return nil
}

func (s *MemoryStore) SetUserSuspended(userID string, suspended bool, reason string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.usersByID[userID]
	if !ok {
		return ErrNotFound
	}
	if suspended {
		t := now
		u.SuspendedAt = &t
		u.SuspensionReason = reason
	} else {
		u.SuspendedAt = nil
		u.SuspensionReason = ""
	}
	s.usersByID[userID] = u
	return nil
}

func (s *MemoryStore) ListAllTemplates() []Template {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Template, len(s.templates))
	copy(out, s.templates)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (s *MemoryStore) SetTemplateActive(slug string, active bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.templates {
		if s.templates[i].Slug == slug {
			s.templates[i].Active = active
			return nil
		}
	}
	return ErrNotFound
}

func (s *MemoryStore) ListAllServers() []Server {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Server, 0, len(s.serversByID))
	for _, v := range s.serversByID {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) SubscriptionByUser(userID string) (Subscription, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var best Subscription
	found := false
	for _, v := range s.subsByID {
		if v.UserID != userID {
			continue
		}
		if !found || v.CreatedAt.After(best.CreatedAt) {
			best, found = v, true
		}
	}
	return best, found
}

func (s *MemoryStore) ListSubscriptions() []Subscription {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Subscription, 0, len(s.subsByID))
	for _, v := range s.subsByID {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) SaveSubscription(v Subscription) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase4Init()
	if cur, ok := s.subsByID[v.ID]; ok {
		if v.Version != cur.Version {
			return ErrConflict
		}
		v.Version = cur.Version + 1
	}
	s.subsByID[v.ID] = v
	return nil
}

func (s *MemoryStore) CreateInvoice(v Invoice) (Invoice, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase4Init()
	if v.IdempotencyKey != "" {
		for _, e := range s.invoicesByID {
			if e.IdempotencyKey == v.IdempotencyKey {
				return e, nil
			}
		}
	}
	if v.SubtotalMinor == 0 {
		v.SubtotalMinor = v.AmountMinor - v.TaxMinor
	}
	if v.Number == "" {
		s.invoiceSeq++
		v.Number = invoiceNumber(v.CreatedAt, s.invoiceSeq)
	}
	s.invoicesByID[v.ID] = v
	return v, nil
}

func (s *MemoryStore) InvoiceByID(id string) (Invoice, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.invoicesByID[id]
	return v, ok
}

func (s *MemoryStore) InvoiceByIdempotencyKey(key string) (Invoice, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, v := range s.invoicesByID {
		if key != "" && v.IdempotencyKey == key {
			return v, true
		}
	}
	return Invoice{}, false
}

func (s *MemoryStore) ListInvoicesByUser(userID string) []Invoice {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Invoice{}
	for _, v := range s.invoicesByID {
		if v.UserID == userID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) ListAllInvoices() []Invoice {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Invoice, 0, len(s.invoicesByID))
	for _, v := range s.invoicesByID {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) UpdateInvoice(v Invoice) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase4Init()
	cur, ok := s.invoicesByID[v.ID]
	if !ok {
		return ErrNotFound
	}
	if !invoiceTransitionAllowed(cur.Status, v.Status) {
		return ErrConflict
	}
	// Money fields are immutable once paid/refunded.
	if (cur.Status == "paid" || cur.Status == "refunded") && v.AmountMinor != cur.AmountMinor {
		return ErrConflict
	}
	// A stale copy must not erase identity/grant fields.
	if v.Number == "" {
		v.Number = cur.Number
	}
	if v.IdempotencyKey == "" {
		v.IdempotencyKey = cur.IdempotencyKey
	}
	if v.GrantingPaymentID == "" {
		v.GrantingPaymentID = cur.GrantingPaymentID
	}
	if v.PaidAt == nil {
		v.PaidAt = cur.PaidAt
	}
	s.invoicesByID[v.ID] = v
	return nil
}

// ClaimInvoicePaid atomically transitions open/overdue -> paid (#65):
// exactly one concurrent caller wins and may grant the subscription.
// The granting payment is recorded (#76) so a concurrent duplicate
// delivery of that same payment is not mistaken for a double charge.
func (s *MemoryStore) ClaimInvoicePaid(id, gateway, paymentID string, now time.Time) (Invoice, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase4Init()
	v, ok := s.invoicesByID[id]
	if !ok {
		return Invoice{}, false, ErrNotFound
	}
	if v.Status != "open" && v.Status != "overdue" {
		return v, false, nil
	}
	v.Status = "paid"
	v.PaidAt = &now
	v.Gateway = gateway
	v.GrantingPaymentID = paymentID
	v.UpdatedAt = now
	s.invoicesByID[id] = v
	return v, true, nil
}

func (s *MemoryStore) CreatePayment(v Payment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase4Init()
	s.paymentsByID[v.ID] = v
	return nil
}

func (s *MemoryStore) PaymentByID(id string) (Payment, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.paymentsByID[id]
	return v, ok
}

func (s *MemoryStore) PaymentByIdempotencyKey(key string) (Payment, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, v := range s.paymentsByID {
		if key != "" && v.IdempotencyKey == key {
			return v, true
		}
	}
	return Payment{}, false
}

func (s *MemoryStore) PaymentByGatewayTxn(gateway, txnID string) (Payment, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, v := range s.paymentsByID {
		if txnID != "" && v.Gateway == gateway && v.GatewayTxnID == txnID {
			return v, true
		}
	}
	return Payment{}, false
}

// PaymentByGatewayRef matches the gateway payment reference (Stripe
// payment_intent/charge) or the gateway txn id — refund/dispute
// webhooks reference the charge/intent, not the checkout session.
func (s *MemoryStore) PaymentByGatewayRef(gateway, ref string) (Payment, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, v := range s.paymentsByID {
		if ref != "" && v.Gateway == gateway &&
			(v.GatewayPaymentRef == ref || v.GatewayTxnID == ref) {
			return v, true
		}
	}
	return Payment{}, false
}

func (s *MemoryStore) ListPaymentsByUser(userID string) []Payment {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Payment{}
	for _, v := range s.paymentsByID {
		if v.UserID == userID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) ListPaymentsByInvoice(invoiceID string) []Payment {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Payment{}
	for _, v := range s.paymentsByID {
		if v.InvoiceID == invoiceID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) ListAllPayments() []Payment {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Payment, 0, len(s.paymentsByID))
	for _, v := range s.paymentsByID {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) UpdatePayment(v Payment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase4Init()
	cur, ok := s.paymentsByID[v.ID]
	if !ok {
		return ErrNotFound
	}
	if !paymentTransitionAllowed(cur.Status, v.Status) {
		return ErrConflict
	}
	// Refund booking is monotonic: a stale copy must not un-book it.
	if v.RefundAmountMinor < cur.RefundAmountMinor {
		return ErrConflict
	}
	// Captured references/statuses are never erased by a stale copy.
	if v.GatewayTxnID == "" {
		v.GatewayTxnID = cur.GatewayTxnID
	}
	if v.GatewayPaymentRef == "" {
		v.GatewayPaymentRef = cur.GatewayPaymentRef
	}
	if v.RefundStatus == "" {
		v.RefundStatus = cur.RefundStatus
	}
	if v.RefundGatewayRef == "" {
		v.RefundGatewayRef = cur.RefundGatewayRef
	}
	if v.DisputeStatus == "" {
		v.DisputeStatus = cur.DisputeStatus
	}
	if v.DisputeRef == "" {
		v.DisputeRef = cur.DisputeRef
	}
	if v.RefundedAt == nil {
		v.RefundedAt = cur.RefundedAt
	}
	if v.DisputedAt == nil {
		v.DisputedAt = cur.DisputedAt
	}
	v.ProcessedRefundIDs = cur.ProcessedRefundIDs
	s.paymentsByID[v.ID] = v
	return nil
}

// ApplyPaymentRefund: see Store interface. The whole booking happens
// under the store lock, so concurrent partial refunds serialize and
// a replayed refund id books exactly once.
func (s *MemoryStore) ApplyPaymentRefund(v Payment, delta int64, refundID, note string, now time.Time) (Payment, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase4Init()
	cur, ok := s.paymentsByID[v.ID]
	if !ok {
		return Payment{}, 0, ErrNotFound
	}
	if refundIDProcessed(cur.ProcessedRefundIDs, refundID) {
		return cur, 0, nil // replay: already booked
	}
	if delta <= 0 || (cur.Status != "paid" && cur.Status != "partially_refunded") {
		return cur, 0, ErrConflict
	}
	applied := delta
	if remainder := cur.AmountMinor - cur.RefundAmountMinor; applied > remainder {
		applied = remainder
	}
	if applied <= 0 {
		return cur, 0, ErrConflict
	}
	cur.RefundAmountMinor += applied
	if cur.RefundAmountMinor >= cur.AmountMinor {
		cur.Status = "refunded"
	} else {
		cur.Status = "partially_refunded"
	}
	if v.RefundStatus != "" {
		cur.RefundStatus = v.RefundStatus
	}
	if v.RefundGatewayRef != "" {
		cur.RefundGatewayRef = v.RefundGatewayRef
	}
	if v.RawPayload != "" {
		cur.RawPayload = v.RawPayload
	}
	if note != "" {
		cur.Reference = note
	}
	cur.RefundedAt = &now
	cur.ProcessedRefundIDs = appendProcessedRefundID(cur.ProcessedRefundIDs, refundID)
	cur.UpdatedAt = now
	s.paymentsByID[cur.ID] = cur
	return cur, applied, nil
}

func (s *MemoryStore) RecordWebhookEvent(v WebhookEvent) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.webhooks {
		if e.Gateway == v.Gateway && e.EventID == v.EventID {
			return false, nil
		}
	}
	s.webhooks = append(s.webhooks, v)
	return true, nil
}

func (s *MemoryStore) ListWebhookEvents(limit int) []WebhookEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]WebhookEvent, len(s.webhooks))
	copy(out, s.webhooks)
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (s *MemoryStore) CreateAnnouncement(v Announcement) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase4Init()
	if v.Kind == "" {
		v.Kind = "announcement"
	}
	s.announceByID[v.ID] = v
	return nil
}

func (s *MemoryStore) UpdateAnnouncement(v Announcement) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase4Init()
	if _, ok := s.announceByID[v.ID]; !ok {
		return ErrNotFound
	}
	s.announceByID[v.ID] = v
	return nil
}

func (s *MemoryStore) DeleteAnnouncement(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.announceByID[id]; !ok {
		return ErrNotFound
	}
	delete(s.announceByID, id)
	return nil
}

func (s *MemoryStore) ListAnnouncements(activeOnly bool, now time.Time) []Announcement {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Announcement{}
	for _, v := range s.announceByID {
		if activeOnly {
			if !v.Active || (v.StartsAt != nil && now.Before(*v.StartsAt)) ||
				(v.EndsAt != nil && !now.Before(*v.EndsAt)) {
				continue
			}
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) CreateTicket(v Ticket) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase4Init()
	s.ticketsByID[v.ID] = v
	return nil
}

func (s *MemoryStore) TicketByID(id string) (Ticket, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.ticketsByID[id]
	return v, ok
}

func (s *MemoryStore) ListTicketsByUser(userID string) []Ticket {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Ticket{}
	for _, v := range s.ticketsByID {
		if v.UserID == userID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

func (s *MemoryStore) ListAllTickets() []Ticket {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Ticket, 0, len(s.ticketsByID))
	for _, v := range s.ticketsByID {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

func (s *MemoryStore) UpdateTicket(v Ticket) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase4Init()
	if _, ok := s.ticketsByID[v.ID]; !ok {
		return ErrNotFound
	}
	s.ticketsByID[v.ID] = v
	return nil
}

func (s *MemoryStore) AddTicketReply(v TicketReply) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ticketReplies = append(s.ticketReplies, v)
	return nil
}

func (s *MemoryStore) ListTicketReplies(ticketID string) []TicketReply {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []TicketReply{}
	for _, v := range s.ticketReplies {
		if v.TicketID == ticketID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) GetSetting(key string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.settings[key]
	return v, ok
}

func (s *MemoryStore) SetSetting(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase4Init()
	s.settings[key] = value
	return nil
}

func (s *MemoryStore) DeleteSetting(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase4Init()
	delete(s.settings, key)
	return nil
}

func (s *MemoryStore) HasBillingReminder(dedupeKey string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.billingReminders[dedupeKey]
}

func (s *MemoryStore) RecordBillingReminder(id, dedupeKey, userID, stage string, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase4Init()
	if s.billingReminders[dedupeKey] {
		return false, nil
	}
	s.billingReminders[dedupeKey] = true
	return true, nil
}
