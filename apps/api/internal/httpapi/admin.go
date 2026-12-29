package httpapi

// Phase 4 admin completion + support tickets. Every handler is
// admin-only (requireAdmin) except the customer ticket endpoints, and
// every admin mutation writes an audit entry. No impersonation.

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/billing"
	"github.com/omeluvo-zone/api/internal/store"
)

// --- overview KPIs -----------------------------------------------------------

func (s *Server) handleAdminOverview(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	users, nodesTotal, nodesOnline, servers := s.store.Counts()
	// MRR by currency from active/grace paid subscriptions.
	mrr := map[string]int64{"BDT": 0, "USD": 0}
	activeSubs := 0
	for _, sub := range s.store.ListSubscriptions() {
		if (sub.Status == "active" || sub.Status == "grace") && sub.PlanSlug != "free" {
			if plan, ok := s.store.PlanBySlug(sub.PlanSlug); ok {
				mrr[sub.Currency] += planPrice(plan, sub.Currency)
				activeSubs++
			}
		}
	}
	openInvoices := 0
	var openAmount = map[string]int64{"BDT": 0, "USD": 0}
	for _, inv := range s.store.ListAllInvoices() {
		if inv.Status == "open" || inv.Status == "overdue" {
			openInvoices++
			openAmount[inv.Currency] += inv.AmountMinor
		}
	}
	suspended := 0
	for _, u := range s.store.ListUsers() {
		if u.Suspended() {
			suspended++
		}
	}
	openTickets := 0
	for _, t := range s.store.ListAllTickets() {
		if t.Status != "closed" {
			openTickets++
		}
	}
	// Revenue last 30 days (paid payments), plan distribution, node
	// health and failed payments for the admin overview widgets.
	now := time.Now().UTC()
	since := now.AddDate(0, 0, -29)
	dayKey := func(t time.Time) string { return t.UTC().Format("2006-01-02") }
	daily := map[string]map[string]int64{}
	rev30 := map[string]int64{"BDT": 0, "USD": 0}
	failed30 := 0
	for _, pay := range s.store.ListAllPayments() {
		if pay.CreatedAt.Before(since) {
			continue
		}
		if pay.Status == "failed" {
			failed30++
		}
		if pay.Status != "paid" && pay.Status != "partially_refunded" {
			continue
		}
		rev30[pay.Currency] += pay.AmountMinor
		k := dayKey(pay.CreatedAt)
		if daily[k] == nil {
			daily[k] = map[string]int64{"BDT": 0, "USD": 0}
		}
		daily[k][pay.Currency] += pay.AmountMinor
	}
	series := make([]map[string]any, 0, 30)
	for i := 0; i < 30; i++ {
		d := since.AddDate(0, 0, i)
		k := dayKey(d)
		row := map[string]any{"date": k, "BDT": int64(0), "USD": int64(0)}
		if v, ok := daily[k]; ok {
			row["BDT"], row["USD"] = v["BDT"], v["USD"]
		}
		series = append(series, row)
	}
	planDist := map[string]int{}
	for _, u := range s.store.ListUsers() {
		planDist[u.PlanSlug]++
	}
	nodesOffline, agentsOutdated := 0, 0
	for _, n := range s.store.ListAllNodes() {
		if !s.hub.AgentOnline(n.ID) {
			nodesOffline++
		}
		if agentUpdateAvailable(n.AgentVersion, s.cfg.AgentLatestVersion) {
			agentsOutdated++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"revenue_30d_minor": rev30, "revenue_daily_30d": series,
		"plan_distribution": planDist, "failed_payments_30d": failed30,
		"nodes_offline": nodesOffline, "agents_outdated": agentsOutdated,
		"users": users, "nodes_total": nodesTotal, "nodes_online": nodesOnline,
		"vps_total": nodesTotal, "vps_online": nodesOnline,
		"servers": servers, "apps": servers,
		"plans":     s.store.ListAllPlans(),
		"mrr_minor": mrr, "active_subscriptions": activeSubs,
		"open_invoices": openInvoices, "open_invoice_amount_minor": openAmount,
		"suspended_users": suspended, "open_tickets": openTickets,
		"gateways": s.gatewayRegistry().Statuses(),
	})
}

// --- users -------------------------------------------------------------------

func adminUserJSON(s *Server, u store.User) map[string]any {
	out := map[string]any{
		"id": u.ID, "email": u.Email, "name": u.Name, "role": u.Role,
		"plan_slug": u.PlanSlug, "suspended": u.Suspended(),
		"suspension_reason": u.SuspensionReason,
		"created_at":        u.CreatedAt.UTC().Format(time.RFC3339),
		"email_verified":    u.EmailVerifiedAt != nil,
		"vps_count":         s.store.CountNodesByOwner(u.ID),
		"app_count":         s.store.CountServersByOwner(u.ID),
	}
	if sub, ok := s.store.SubscriptionByUser(u.ID); ok {
		out["subscription"] = subscriptionJSON(sub)
	}
	return out
}

func (s *Server) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	users := s.store.ListUsers()
	out := make([]map[string]any, 0, len(users))
	for _, u := range users {
		out = append(out, adminUserJSON(s, u))
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out})
}

func (s *Server) handleAdminUserDetail(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	user, ok := s.store.UserByID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "User not found.")
		return
	}
	nodes := s.store.ListNodesByOwner(user.ID)
	nodeOut := make([]nodeJSON, 0, len(nodes))
	for _, n := range nodes {
		nodeOut = append(nodeOut, s.nodeJSONFor(n))
	}
	servers := s.store.ListServersByOwner(user.ID)
	appOut := make([]map[string]any, 0, len(servers))
	for _, srv := range servers {
		appOut = append(appOut, map[string]any{
			"id": srv.ID, "name": srv.Name, "status": srv.Status,
			"template_slug": srv.TemplateSlug, "node_id": srv.NodeID,
		})
	}
	invoices := s.store.ListInvoicesByUser(user.ID)
	invOut := make([]map[string]any, 0, len(invoices))
	for _, inv := range invoices {
		invOut = append(invOut, invoiceJSON(inv))
	}
	tickets := s.store.ListTicketsByUser(user.ID)
	ticketOut := make([]map[string]any, 0, len(tickets))
	for _, t := range tickets {
		ticketOut = append(ticketOut, ticketJSON(s, t, false))
	}
	activity := make([]map[string]any, 0)
	for _, e := range s.store.AuditEntries() {
		if e.ActorID != user.ID {
			continue
		}
		activity = append(activity, map[string]any{
			"id": e.ID, "action": e.Action, "detail": e.Detail,
			"created_at": e.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	if len(activity) > 30 {
		activity = activity[len(activity)-30:]
	}
	for i, j := 0, len(activity)-1; i < j; i, j = i+1, j-1 {
		activity[i], activity[j] = activity[j], activity[i]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user": adminUserJSON(s, user), "vps": nodeOut, "apps": appOut, "invoices": invOut,
		"tickets": ticketOut, "activity": activity,
	})
}

type adminPlanRequest struct {
	PlanSlug string `json:"plan_slug"`
}

func (s *Server) handleAdminSetUserPlan(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	user, ok := s.store.UserByID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "User not found.")
		return
	}
	var req adminPlanRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	plan, found := s.store.PlanBySlug(strings.TrimSpace(req.PlanSlug))
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "Plan not found.")
		return
	}
	now := time.Now().UTC()
	sub := s.ensureSubscription(user)
	sub.PlanSlug = plan.Slug
	sub.Status = "active"
	sub.Gateway = "manual"
	sub.CancelAtPeriodEnd = false
	sub.PendingPlanSlug = ""
	sub.GraceEndsAt = nil
	if plan.Slug != "free" {
		start := now
		end := now.AddDate(0, 1, 0)
		sub.CurrentPeriodStart = &start
		sub.CurrentPeriodEnd = &end
	}
	sub.UpdatedAt = now
	if err := s.store.SaveSubscription(sub); err != nil {
		writeError(w, http.StatusConflict, "conflict", "Subscription changed concurrently; please retry.")
		return
	}
	_ = s.store.UpdateUserPlan(user.ID, plan.Slug)
	s.audit(admin.ID, "admin.user_plan_override", user.Email+" -> "+plan.Slug)
	updated, _ := s.store.UserByID(user.ID)
	writeJSON(w, http.StatusOK, map[string]any{"user": adminUserJSON(s, updated)})
}

type suspendRequest struct {
	Reason string `json:"reason"`
}

func (s *Server) handleAdminSuspendUser(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	user, ok := s.store.UserByID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "User not found.")
		return
	}
	if user.Role == store.RoleAdmin {
		writeError(w, http.StatusBadRequest, "validation_error", "Admin accounts cannot be suspended.")
		return
	}
	var req suspendRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if err := s.store.SetUserSuspended(user.ID, true, reason, time.Now().UTC()); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not suspend user.")
		return
	}
	s.audit(admin.ID, "admin.user_suspended", user.Email+" "+reason)
	updated, _ := s.store.UserByID(user.ID)
	writeJSON(w, http.StatusOK, map[string]any{"user": adminUserJSON(s, updated)})
}

func (s *Server) handleAdminUnsuspendUser(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	user, ok := s.store.UserByID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "User not found.")
		return
	}
	if err := s.store.SetUserSuspended(user.ID, false, "", time.Now().UTC()); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not unsuspend user.")
		return
	}
	s.audit(admin.ID, "admin.user_unsuspended", user.Email)
	updated, _ := s.store.UserByID(user.ID)
	writeJSON(w, http.StatusOK, map[string]any{"user": adminUserJSON(s, updated)})
}

// --- VPS / apps oversight ------------------------------------------------------

// handleAdminUserResetLink mints a single-use password reset link for
// a user and returns it to the admin (for support cases where email is
// broken). Audited; the link itself is never logged.
func (s *Server) handleAdminUserResetLink(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	user, ok := s.store.UserByID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "User not found.")
		return
	}
	now := time.Now().UTC()
	_ = s.store.InvalidateAuthTokens(user.ID, passwordResetKind, now)
	token, err := auth.GenerateToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create reset link.")
		return
	}
	if err := s.store.CreateAuthToken(store.AuthToken{
		ID: auth.NewID(), UserID: user.ID, Kind: passwordResetKind,
		TokenHash: auth.HashToken(token), ExpiresAt: now.Add(passwordResetTTL),
		CreatedAt: now,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create reset link.")
		return
	}
	s.audit(admin.ID, "admin.user_reset_link", user.Email)
	writeJSON(w, http.StatusOK, map[string]any{
		"reset_link": s.cfg.PanelPublicURL + "/reset-password?token=" + url.QueryEscape(token),
		"expires_at": now.Add(passwordResetTTL).UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleAdminVPS(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	nodes := s.store.ListAllNodes()
	out := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		owner, _ := s.store.UserByID(n.OwnerID)
		out = append(out, map[string]any{
			"node": s.nodeJSONFor(n), "owner_email": owner.Email, "owner_id": n.OwnerID,
			"app_count":    len(s.store.ListServersByNode(n.ID)),
			"agent_online": s.hub.AgentOnline(n.ID),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"vps": out, "nodes": out})
}

func (s *Server) handleAdminApps(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	servers := s.store.ListAllServers()
	out := make([]map[string]any, 0, len(servers))
	for _, srv := range servers {
		owner, _ := s.store.UserByID(srv.OwnerID)
		node, _ := s.store.NodeByID(srv.NodeID)
		out = append(out, map[string]any{
			"id": srv.ID, "name": srv.Name, "status": srv.Status,
			"template_slug": srv.TemplateSlug, "owner_email": owner.Email,
			"owner_id": srv.OwnerID, "vps_name": node.Name, "node_id": srv.NodeID,
			"created_at": srv.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"apps": out})
}

// --- plans CRUD ------------------------------------------------------------------

var planSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,31}$`)

type planRequest struct {
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	NodeLimit     int    `json:"node_limit"`
	ServerLimit   int    `json:"server_limit"`
	SubuserLimit  int    `json:"subuser_limit"`
	BackupLimit   int    `json:"backup_limit"`
	PriceUSDCents int    `json:"price_usd_cents"`
	PriceBDTPaisa int    `json:"price_bdt_paisa"`
	IsActive      *bool  `json:"is_active"`
}

func (req planRequest) toPlan(slug string) (store.Plan, string) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return store.Plan{}, "Plan name is required."
	}
	if req.NodeLimit < 0 || req.ServerLimit < 0 || req.SubuserLimit < 0 ||
		req.BackupLimit < 0 || req.PriceUSDCents < 0 || req.PriceBDTPaisa < 0 {
		return store.Plan{}, "Limits and prices cannot be negative."
	}
	active := true
	if req.IsActive != nil {
		active = *req.IsActive
	}
	return store.Plan{
		Slug: slug, Name: name, NodeLimit: req.NodeLimit, ServerLimit: req.ServerLimit,
		SubuserLimit: req.SubuserLimit, BackupLimit: req.BackupLimit,
		PriceUSDCents: req.PriceUSDCents, PriceBDTPaisa: req.PriceBDTPaisa, IsActive: active,
	}, ""
}

func (s *Server) handleAdminPlans(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"plans": s.store.ListAllPlans(), "prices_are_draft": true})
}

func (s *Server) handleAdminCreatePlan(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req planRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	slug := strings.ToLower(strings.TrimSpace(req.Slug))
	if !planSlugRe.MatchString(slug) {
		writeError(w, http.StatusBadRequest, "validation_error", "Slug must be lowercase letters, numbers, dashes (2-32 chars).")
		return
	}
	plan, msg := req.toPlan(slug)
	if msg != "" {
		writeError(w, http.StatusBadRequest, "validation_error", msg)
		return
	}
	if err := s.store.CreatePlan(plan); err != nil {
		writeError(w, http.StatusConflict, "conflict", "A plan with this slug already exists.")
		return
	}
	s.audit(admin.ID, "admin.plan_created", slug)
	writeJSON(w, http.StatusCreated, map[string]any{"plan": plan})
}

func (s *Server) handleAdminUpdatePlan(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req planRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	plan, msg := req.toPlan(r.PathValue("slug"))
	if msg != "" {
		writeError(w, http.StatusBadRequest, "validation_error", msg)
		return
	}
	if err := s.store.UpdatePlan(plan); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Plan not found.")
		return
	}
	s.audit(admin.ID, "admin.plan_updated", plan.Slug)
	writeJSON(w, http.StatusOK, map[string]any{"plan": plan})
}

// --- catalog templates -------------------------------------------------------------

func (s *Server) handleAdminTemplates(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	templates := s.store.ListAllTemplates()
	out := make([]map[string]any, 0, len(templates))
	for _, t := range templates {
		out = append(out, map[string]any{
			"slug": t.Slug, "name": t.Name, "description": t.Description,
			"category": t.Category, "active": t.Active, "docker_image": t.DockerImage,
			"default_port": t.DefaultPort, "needs_domain": t.NeedsDomain,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": out})
}

func (s *Server) handleAdminToggleTemplate(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	tpl, found := s.store.TemplateBySlug(slug)
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "Template not found.")
		return
	}
	if err := s.store.SetTemplateActive(slug, !tpl.Active); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not toggle template.")
		return
	}
	s.audit(admin.ID, "admin.template_toggled", fmt.Sprintf("%s active=%v", slug, !tpl.Active))
	writeJSON(w, http.StatusOK, map[string]any{"slug": slug, "active": !tpl.Active})
}

// --- invoices / payments admin -------------------------------------------------------

func (s *Server) handleAdminInvoices(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	invoices := s.store.ListAllInvoices()
	out := make([]map[string]any, 0, len(invoices))
	for _, inv := range invoices {
		m := invoiceJSON(inv)
		if owner, ok := s.store.UserByID(inv.UserID); ok {
			m["owner_email"] = owner.Email
		}
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"invoices": out})
}

type markPaidRequest struct {
	Reference string `json:"reference"`
}

func (s *Server) handleAdminMarkPaid(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	invoice, ok := s.store.InvoiceByID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "Invoice not found.")
		return
	}
	if invoice.Status == "paid" {
		writeJSON(w, http.StatusOK, map[string]any{"invoice": invoiceJSON(invoice), "already_paid": true})
		return
	}
	if invoice.Status == "void" || invoice.Status == "refunded" {
		writeError(w, http.StatusBadRequest, "validation_error", "Void/refunded invoices cannot be marked paid.")
		return
	}
	var req markPaidRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	now := time.Now().UTC()
	payment := store.Payment{
		ID: auth.NewID(), InvoiceID: invoice.ID, UserID: invoice.UserID,
		Gateway: "manual", Currency: invoice.Currency, AmountMinor: invoice.AmountMinor,
		Status: "pending", GatewayTxnID: "manual-" + invoice.Number,
		IdempotencyKey: "manual-mark-" + invoice.ID,
		Reference:      strings.TrimSpace(req.Reference),
		CreatedAt:      now, UpdatedAt: now,
	}
	if existing, ok := s.store.PaymentByIdempotencyKey(payment.IdempotencyKey); ok {
		payment = existing
	} else if err := s.store.CreatePayment(payment); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not record payment.")
		return
	}
	s.applyPaidInvoice(invoice, payment, now)
	s.audit(admin.ID, "admin.invoice_marked_paid", invoice.Number+" ref="+payment.Reference)
	updated, _ := s.store.InvoiceByID(invoice.ID)
	writeJSON(w, http.StatusOK, map[string]any{"invoice": invoiceJSON(updated)})
}

func (s *Server) handleAdminVoidInvoice(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	invoice, ok := s.store.InvoiceByID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "Invoice not found.")
		return
	}
	if invoice.Status == "paid" {
		writeError(w, http.StatusBadRequest, "validation_error", "Paid invoices cannot be voided; record a refund instead.")
		return
	}
	invoice.Status = "void"
	invoice.UpdatedAt = time.Now().UTC()
	if err := s.store.UpdateInvoice(invoice); err != nil {
		writeError(w, http.StatusConflict, "conflict", "Invoice changed concurrently (already paid?); please retry.")
		return
	}
	s.audit(admin.ID, "admin.invoice_voided", invoice.Number)
	writeJSON(w, http.StatusOK, map[string]any{"invoice": invoiceJSON(invoice)})
}

func (s *Server) handleAdminPayments(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	payments := s.store.ListAllPayments()
	out := make([]map[string]any, 0, len(payments))
	for _, p := range payments {
		m := paymentJSON(p)
		if owner, ok := s.store.UserByID(p.UserID); ok {
			m["owner_email"] = owner.Email
		}
		if inv, ok := s.store.InvoiceByID(p.InvoiceID); ok {
			m["invoice_number"] = inv.Number
		}
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"payments": out})
}

type refundRequest struct {
	Note string `json:"note"`
	// AmountMinor optionally refunds part of the payment; 0 = full.
	AmountMinor int64 `json:"amount_minor"`
	// Manual forces a labelled manual refund record even when the
	// gateway could refund (money already moved outside the panel).
	Manual bool `json:"manual"`
}

// handleAdminRefundRecord refunds a paid payment (audit #9):
//
//   - Stripe/bKash with a captured refund reference: calls the
//     gateway refund API (idempotency key per payment+amount).
//     Gateway failure records refund_status=refund_failed, leaves the
//     payment paid, audits, and returns 502 so the admin can retry.
//   - Nagad/manual/mock, a missing refund reference, or manual=true:
//     records a clearly labelled manual refund — no money moves in
//     the panel and the response says so.
//
// Repeating a completed refund is an idempotent no-op.
func (s *Server) handleAdminRefundRecord(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	payment, ok := s.store.PaymentByID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "Payment not found.")
		return
	}
	var req refundRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if payment.Status == "refunded" {
		writeJSON(w, http.StatusOK, map[string]any{
			"payment": paymentJSON(payment), "already_refunded": true,
			"refund": refundJSON(payment, ""),
		})
		return
	}
	if payment.Status != "paid" && payment.Status != "partially_refunded" {
		writeError(w, http.StatusBadRequest, "validation_error", "Only paid payments can be refunded.")
		return
	}
	amount := req.AmountMinor
	if amount == 0 {
		amount = payment.AmountMinor - payment.RefundAmountMinor
	}
	if amount <= 0 || payment.RefundAmountMinor+amount > payment.AmountMinor {
		writeError(w, http.StatusBadRequest, "validation_error",
			"Refund amount must be positive and no more than the unrefunded remainder.")
		return
	}
	now := time.Now().UTC()
	note := strings.TrimSpace(req.Note)

	// Decide gateway vs manual.
	manualReason := "gateway has no refund API in this integration; refund the customer outside the panel"
	var refunder billing.Refunder
	if !req.Manual {
		if gw, found := s.gatewayRegistry().Get(payment.Gateway); found {
			if rf, isRefunder := gw.(billing.Refunder); isRefunder && gw.Configured() {
				refunder = rf
			}
		}
	} else {
		manualReason = "admin recorded a refund done outside the panel"
	}

	if refunder != nil {
		result, err := refunder.Refund(r.Context(), billing.RefundRequest{
			GatewayTxnID:   payment.GatewayTxnID,
			PaymentRef:     payment.GatewayPaymentRef,
			AmountMinor:    amount,
			Currency:       payment.Currency,
			Reason:         note,
			IdempotencyKey: fmt.Sprintf("refund-%s-%d", payment.ID, payment.RefundAmountMinor+amount),
		})
		switch {
		case errors.Is(err, billing.ErrRefundMissingRef), errors.Is(err, billing.ErrRefundManualOnly):
			// Fall through to labelled manual below.
			manualReason = "payment has no gateway refund reference (recorded before it was captured); refund the customer outside the panel"
		case err != nil:
			payment.RefundStatus = "refund_failed"
			payment.UpdatedAt = now
			_ = s.store.UpdatePayment(payment)
			s.audit(admin.ID, "admin.payment_refund_failed", payment.ID+" "+payment.Gateway+" "+err.Error())
			s.logger.Printf("gateway refund failed payment=%s: %v", payment.ID, err)
			writeError(w, http.StatusBadGateway, "gateway_error",
				"Gateway refund failed (payment unchanged, safe to retry). Details are in the server log and audit trail.")
			return
		default:
			payment.RefundStatus = "gateway_refunded"
			payment.RefundGatewayRef = result.GatewayRefundID
			if result.Raw != "" {
				payment.RawPayload = result.Raw
			}
			if _, err := s.applyRefund(&payment, amount, note, result.GatewayRefundID, now); err != nil {
				writeError(w, http.StatusConflict, "conflict",
					"Gateway refund was made but booking conflicted with a concurrent refund; check the payment and audit trail.")
				return
			}
			s.audit(admin.ID, "admin.payment_refunded_gateway",
				fmt.Sprintf("%s %s amount=%d %s refund_ref=%s %s",
					payment.ID, payment.Gateway, amount, payment.Currency, result.GatewayRefundID, note))
			writeJSON(w, http.StatusOK, map[string]any{
				"payment": paymentJSON(payment), "refund": refundJSON(payment, ""),
			})
			return
		}
	}

	// Labelled manual refund: record only, no money moves here.
	payment.RefundStatus = "manual_refund_recorded"
	if _, err := s.applyRefund(&payment, amount, note, "", now); err != nil {
		writeError(w, http.StatusConflict, "conflict",
			"Payment was already fully refunded by a concurrent refund; nothing recorded.")
		return
	}
	s.audit(admin.ID, "admin.payment_refund_manual",
		fmt.Sprintf("%s %s amount=%d %s %s", payment.ID, payment.Gateway, amount, payment.Currency, note))
	writeJSON(w, http.StatusOK, map[string]any{
		"payment": paymentJSON(payment),
		"refund":  refundJSON(payment, manualReason),
		"warning": "Manual refund recorded only — no gateway refund was made. " + manualReason + ".",
	})
}

// applyRefund books a gateway/manual/webhook refund of amount
// atomically in the store (#76): refundID replays book zero,
// concurrent partial refunds serialize and cap at the remainder.
// On full refund the invoice is marked refunded only when no other
// paid payment remains on it, and the subscription downgrade is
// skipped when another legitimate payment covers the period
// (duplicate-charge refund). Returns the amount actually booked.
func (s *Server) applyRefund(payment *store.Payment, amount int64, note, refundID string, now time.Time) (int64, error) {
	updated, applied, err := s.store.ApplyPaymentRefund(*payment, amount, refundID, note, now)
	if err != nil {
		s.audit(payment.UserID, "billing.refund_booking_conflict",
			fmt.Sprintf("payment=%s amount=%d %s refund_id=%s error=%v",
				payment.ID, amount, payment.Currency, refundID, err))
		s.logger.Printf("billing: refund booking conflict payment=%s amount=%d: %v", payment.ID, amount, err)
		return 0, err
	}
	*payment = updated
	if applied == 0 {
		return 0, nil // replay of an already-booked refund
	}
	if applied < amount {
		s.audit(payment.UserID, "billing.refund_capped",
			fmt.Sprintf("payment=%s requested=%d booked=%d %s (concurrent refund booked the rest)",
				payment.ID, amount, applied, payment.Currency))
	}
	if payment.Status == "refunded" {
		if invoice, ok := s.store.InvoiceByID(payment.InvoiceID); ok && invoice.Status == "paid" {
			otherPaid := false
			for _, other := range s.store.ListPaymentsByInvoice(invoice.ID) {
				if other.ID != payment.ID &&
					(other.Status == "paid" || other.Status == "partially_refunded") {
					otherPaid = true
					break
				}
			}
			if !otherPaid {
				invoice.Status = "refunded"
				invoice.UpdatedAt = now
				if err := s.store.UpdateInvoice(invoice); err != nil {
					s.logger.Printf("billing: mark invoice %s refunded: %v", invoice.Number, err)
				}
			}
		}
		// #65: full refund schedules Free at period end (guarded
		// against duplicate-payment / stale-period refunds, #76).
		s.downgradeForRefundOrDispute(*payment, now, false)
	}
	return applied, nil
}

func refundJSON(payment store.Payment, manualReason string) map[string]any {
	mode := "gateway"
	if payment.RefundStatus == "manual_refund_recorded" {
		mode = "manual"
	}
	out := map[string]any{
		"mode": mode, "status": payment.RefundStatus,
		"gateway_ref":  payment.RefundGatewayRef,
		"amount_minor": payment.RefundAmountMinor,
		"currency":     payment.Currency, "refunded_at": tsPtr(payment.RefundedAt),
	}
	if manualReason != "" {
		out["manual_reason"] = manualReason
	}
	return out
}

// --- announcements admin -------------------------------------------------------------

type announcementRequest struct {
	Title    string  `json:"title"`
	Body     string  `json:"body"`
	Kind     string  `json:"kind"`   // announcement|incident|maintenance
	Status   string  `json:"status"` // incident lifecycle, see validIncidentStatus
	Active   *bool   `json:"active"`
	StartsAt *string `json:"starts_at"`
	EndsAt   *string `json:"ends_at"`
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// validAnnouncementKindStatus normalizes kind/status; ok=false on bad input.
func validAnnouncementKindStatus(kind, status string) (string, string, bool) {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = "announcement"
	}
	if kind != "announcement" && kind != "incident" && kind != "maintenance" {
		return "", "", false
	}
	status = strings.TrimSpace(status)
	if kind == "announcement" {
		return kind, "", true
	}
	if status == "" {
		status = "investigating"
	}
	switch status {
	case "investigating", "identified", "monitoring", "resolved":
		return kind, status, true
	}
	return "", "", false
}

func parseOptionalTime(v *string) (*time.Time, bool) {
	if v == nil || strings.TrimSpace(*v) == "" {
		return nil, true
	}
	t, err := time.Parse(time.RFC3339, *v)
	if err != nil {
		return nil, false
	}
	t = t.UTC()
	return &t, true
}

func (s *Server) handleAdminAnnouncements(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	list := s.store.ListAnnouncements(false, time.Now().UTC())
	out := make([]map[string]any, 0, len(list))
	for _, a := range list {
		out = append(out, announcementJSON(a))
	}
	writeJSON(w, http.StatusOK, map[string]any{"announcements": out})
}

func (s *Server) handleAdminCreateAnnouncement(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req announcementRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		writeError(w, http.StatusBadRequest, "validation_error", "Title is required.")
		return
	}
	starts, ok1 := parseOptionalTime(req.StartsAt)
	ends, ok2 := parseOptionalTime(req.EndsAt)
	if !ok1 || !ok2 {
		writeError(w, http.StatusBadRequest, "validation_error", "starts_at/ends_at must be RFC3339.")
		return
	}
	active := true
	if req.Active != nil {
		active = *req.Active
	}
	kind, status, ok := validAnnouncementKindStatus(req.Kind, req.Status)
	if !ok {
		writeError(w, http.StatusBadRequest, "validation_error", "kind must be announcement|incident|maintenance and status investigating|identified|monitoring|resolved.")
		return
	}
	now := time.Now().UTC()
	a := store.Announcement{
		ID: auth.NewID(), Title: title, Body: strings.TrimSpace(req.Body),
		Kind: kind, Status: status,
		Active: active, StartsAt: starts, EndsAt: ends, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.store.CreateAnnouncement(a); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create announcement.")
		return
	}
	s.invalidateStatusCache()
	s.audit(admin.ID, "admin.announcement_created", title)
	writeJSON(w, http.StatusCreated, map[string]any{"announcement": announcementJSON(a)})
}

func (s *Server) handleAdminUpdateAnnouncement(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req announcementRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	// Find existing.
	var existing *store.Announcement
	for _, a := range s.store.ListAnnouncements(false, time.Now().UTC()) {
		if a.ID == r.PathValue("id") {
			cp := a
			existing = &cp
			break
		}
	}
	if existing == nil {
		writeError(w, http.StatusNotFound, "not_found", "Announcement not found.")
		return
	}
	if strings.TrimSpace(req.Title) != "" {
		existing.Title = strings.TrimSpace(req.Title)
	}
	existing.Body = strings.TrimSpace(req.Body)
	if strings.TrimSpace(req.Kind) != "" || strings.TrimSpace(req.Status) != "" {
		kind, status, ok := validAnnouncementKindStatus(
			firstNonEmpty(req.Kind, existing.Kind), firstNonEmpty(req.Status, existing.Status))
		if !ok {
			writeError(w, http.StatusBadRequest, "validation_error", "kind must be announcement|incident|maintenance and status investigating|identified|monitoring|resolved.")
			return
		}
		existing.Kind, existing.Status = kind, status
	}
	if req.Active != nil {
		existing.Active = *req.Active
	}
	starts, ok1 := parseOptionalTime(req.StartsAt)
	ends, ok2 := parseOptionalTime(req.EndsAt)
	if !ok1 || !ok2 {
		writeError(w, http.StatusBadRequest, "validation_error", "starts_at/ends_at must be RFC3339.")
		return
	}
	existing.StartsAt, existing.EndsAt = starts, ends
	existing.UpdatedAt = time.Now().UTC()
	if err := s.store.UpdateAnnouncement(*existing); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not update announcement.")
		return
	}
	s.invalidateStatusCache()
	s.audit(admin.ID, "admin.announcement_updated", existing.Title)
	writeJSON(w, http.StatusOK, map[string]any{"announcement": announcementJSON(*existing)})
}

func (s *Server) handleAdminDeleteAnnouncement(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteAnnouncement(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Announcement not found.")
		return
	}
	s.invalidateStatusCache()
	s.audit(admin.ID, "admin.announcement_deleted", r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- audit / settings / webhooks -------------------------------------------------------

func (s *Server) handleAdminAudit(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	entries := s.store.AuditEntries()
	// Memory store returns chronological; Postgres newest-first. Normalize
	// to newest-first and cap.
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		if entries[i].CreatedAt.Before(entries[j].CreatedAt) {
			entries[i], entries[j] = entries[j], entries[i]
		}
	}
	if len(entries) > 200 {
		entries = entries[:200]
	}
	out := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		actor := ""
		if e.ActorID != "" {
			if u, ok := s.store.UserByID(e.ActorID); ok {
				actor = u.Email
			}
		}
		out = append(out, map[string]any{
			"id": e.ID, "actor": actor, "actor_id": e.ActorID,
			"action": e.Action, "detail": e.Detail,
			"created_at": e.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"audit": out})
}

func maskSecret(v string) string {
	if v == "" {
		return ""
	}
	if len(v) <= 4 {
		return "••••"
	}
	return "••••" + v[len(v)-4:]
}

func (s *Server) adminSettingsView() map[string]any {
	banner, _ := s.store.GetSetting("announcement_banner")
	siteName, _ := s.store.GetSetting("site_name")
	if siteName == "" {
		siteName = "Omeluvo Zone"
	}
	eff := s.effectiveGatewayConfig()
	return map[string]any{
		"site_name":           siteName,
		"announcement_banner": banner,
		"app_env":             s.cfg.AppEnv,
		"system": map[string]any{
			"version": Version, "uptime_seconds": int(time.Since(s.startedAt).Seconds()),
			"database":      map[bool]string{true: "ok", false: "error"}[s.store.Ping() == nil],
			"mtls_issuance": s.ca != nil, "smtp_configured": s.smtpConfigured(),
			"agent_latest_version": s.cfg.AgentLatestVersion,
		},
		"gateways": s.gatewayRegistry().Statuses(),
		"gateway_config_masked": map[string]any{
			"stripe_secret_key":       maskSecret(eff.StripeSecretKey),
			"stripe_webhook_secret":   maskSecret(eff.StripeWebhookSecret),
			"bkash_app_key":           maskSecret(eff.BkashAppKey),
			"bkash_username":          maskSecret(eff.BkashUsername),
			"nagad_merchant_id":       maskSecret(eff.NagadMerchantID),
			"manual_instructions_set": s.cfg.ManualPaymentInstructions != "",
		},
		"webhook_urls": map[string]any{
			"stripe":         s.cfg.APIPublicURL + "/api/v1/webhooks/stripe",
			"lemonsqueezy":   s.cfg.APIPublicURL + "/api/v1/webhooks/lemonsqueezy",
			"paddle":         s.cfg.APIPublicURL + "/api/v1/webhooks/paddle",
			"bkash_callback": s.cfg.APIPublicURL + "/api/v1/billing/bkash/callback",
			"nagad_callback": s.cfg.APIPublicURL + "/api/v1/billing/nagad/callback",
		},
	}
}

func (s *Server) handleAdminSettings(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.adminSettingsView())
}

type settingsRequest struct {
	SiteName           *string `json:"site_name"`
	AnnouncementBanner *string `json:"announcement_banner"`
}

func (s *Server) handleAdminUpdateSettings(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req settingsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.SiteName != nil {
		_ = s.store.SetSetting("site_name", strings.TrimSpace(*req.SiteName))
	}
	if req.AnnouncementBanner != nil {
		_ = s.store.SetSetting("announcement_banner", strings.TrimSpace(*req.AnnouncementBanner))
	}
	s.audit(admin.ID, "admin.settings_updated", "")
	writeJSON(w, http.StatusOK, s.adminSettingsView())
}

func (s *Server) handleAdminWebhooks(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	events := s.store.ListWebhookEvents(100)
	out := make([]map[string]any, 0, len(events))
	for _, e := range events {
		out = append(out, map[string]any{
			"id": e.ID, "gateway": e.Gateway, "event_id": e.EventID,
			"event_type": e.EventType, "processed_at": tsPtr(e.ProcessedAt),
			"created_at": e.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"webhooks": out})
}

// --- support tickets (customer + admin) ----------------------------------------------

func ticketJSON(s *Server, t store.Ticket, withReplies bool) map[string]any {
	out := map[string]any{
		"id": t.ID, "user_id": t.UserID, "subject": t.Subject, "status": t.Status,
		"created_at": t.CreatedAt.UTC().Format(time.RFC3339),
		"updated_at": t.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if owner, ok := s.store.UserByID(t.UserID); ok {
		out["owner_email"] = owner.Email
	}
	if withReplies {
		replies := s.store.ListTicketReplies(t.ID)
		rout := make([]map[string]any, 0, len(replies))
		for _, rep := range replies {
			author := ""
			if u, ok := s.store.UserByID(rep.UserID); ok {
				author = u.Email
			}
			rout = append(rout, map[string]any{
				"id": rep.ID, "body": rep.Body, "is_admin": rep.IsAdmin,
				"author": author, "created_at": rep.CreatedAt.UTC().Format(time.RFC3339),
			})
		}
		out["replies"] = rout
	}
	return out
}

type ticketCreateRequest struct {
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

func (s *Server) handleListTickets(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	tickets := s.store.ListTicketsByUser(user.ID)
	out := make([]map[string]any, 0, len(tickets))
	for _, t := range tickets {
		out = append(out, ticketJSON(s, t, false))
	}
	writeJSON(w, http.StatusOK, map[string]any{"tickets": out})
}

func (s *Server) handleCreateTicket(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req ticketCreateRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	subject := strings.TrimSpace(req.Subject)
	body := strings.TrimSpace(req.Body)
	if subject == "" || body == "" {
		writeError(w, http.StatusBadRequest, "validation_error", "Subject and message are required.")
		return
	}
	now := time.Now().UTC()
	t := store.Ticket{
		ID: auth.NewID(), UserID: user.ID, Subject: subject,
		Status: "open", CreatedAt: now, UpdatedAt: now,
	}
	if err := s.store.CreateTicket(t); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create ticket.")
		return
	}
	_ = s.store.AddTicketReply(store.TicketReply{
		ID: auth.NewID(), TicketID: t.ID, UserID: user.ID, Body: body, CreatedAt: now,
	})
	s.audit(user.ID, "ticket.created", subject)
	writeJSON(w, http.StatusCreated, map[string]any{"ticket": ticketJSON(s, t, true)})
}

func (s *Server) ownTicket(w http.ResponseWriter, r *http.Request, user store.User) (store.Ticket, bool) {
	t, ok := s.store.TicketByID(r.PathValue("id"))
	if !ok || (t.UserID != user.ID && user.Role != store.RoleAdmin) {
		writeError(w, http.StatusNotFound, "not_found", "Ticket not found.")
		return store.Ticket{}, false
	}
	return t, true
}

func (s *Server) handleGetTicket(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	t, ok := s.ownTicket(w, r, user)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ticket": ticketJSON(s, t, true)})
}

type replyRequest struct {
	Body string `json:"body"`
}

func (s *Server) addReply(w http.ResponseWriter, r *http.Request, user store.User, t store.Ticket, isAdmin bool) bool {
	var req replyRequest
	if !decodeJSON(w, r, &req) {
		return false
	}
	body := strings.TrimSpace(req.Body)
	if body == "" {
		writeError(w, http.StatusBadRequest, "validation_error", "Message is required.")
		return false
	}
	if t.Status == "closed" {
		writeError(w, http.StatusBadRequest, "validation_error", "Ticket is closed.")
		return false
	}
	now := time.Now().UTC()
	_ = s.store.AddTicketReply(store.TicketReply{
		ID: auth.NewID(), TicketID: t.ID, UserID: user.ID, Body: body,
		IsAdmin: isAdmin, CreatedAt: now,
	})
	if isAdmin {
		t.Status = "answered"
	} else {
		t.Status = "open"
	}
	t.UpdatedAt = now
	_ = s.store.UpdateTicket(t)
	return true
}

func (s *Server) handleTicketReply(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	t, ok := s.ownTicket(w, r, user)
	if !ok {
		return
	}
	if !s.addReply(w, r, user, t, user.Role == store.RoleAdmin) {
		return
	}
	updated, _ := s.store.TicketByID(t.ID)
	writeJSON(w, http.StatusOK, map[string]any{"ticket": ticketJSON(s, updated, true)})
}

func (s *Server) handleCloseTicket(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	t, ok := s.ownTicket(w, r, user)
	if !ok {
		return
	}
	t.Status = "closed"
	t.UpdatedAt = time.Now().UTC()
	_ = s.store.UpdateTicket(t)
	writeJSON(w, http.StatusOK, map[string]any{"ticket": ticketJSON(s, t, true)})
}

func (s *Server) handleAdminTickets(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	tickets := s.store.ListAllTickets()
	out := make([]map[string]any, 0, len(tickets))
	for _, t := range tickets {
		out = append(out, ticketJSON(s, t, false))
	}
	writeJSON(w, http.StatusOK, map[string]any{"tickets": out})
}

func (s *Server) handleAdminTicketReply(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	t, ok := s.store.TicketByID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "Ticket not found.")
		return
	}
	if !s.addReply(w, r, admin, t, true) {
		return
	}
	s.audit(admin.ID, "admin.ticket_replied", t.Subject)
	updated, _ := s.store.TicketByID(t.ID)
	writeJSON(w, http.StatusOK, map[string]any{"ticket": ticketJSON(s, updated, true)})
}

func (s *Server) handleAdminCloseTicket(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	t, ok := s.store.TicketByID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "Ticket not found.")
		return
	}
	t.Status = "closed"
	t.UpdatedAt = time.Now().UTC()
	_ = s.store.UpdateTicket(t)
	s.audit(admin.ID, "admin.ticket_closed", t.Subject)
	writeJSON(w, http.StatusOK, map[string]any{"ticket": ticketJSON(s, t, true)})
}
