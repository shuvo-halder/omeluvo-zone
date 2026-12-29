package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// PostgreSQL Phase 4: billing, admin, tickets, announcements, settings.

const planCols = `slug,name,node_limit,server_limit,subuser_limit,backup_limit,price_usd_cents,price_bdt_paisa,is_active`

func scanPlan(row interface{ Scan(...any) error }) (Plan, error) {
	var p Plan
	err := row.Scan(&p.Slug, &p.Name, &p.NodeLimit, &p.ServerLimit, &p.SubuserLimit,
		&p.BackupLimit, &p.PriceUSDCents, &p.PriceBDTPaisa, &p.IsActive)
	return p, err
}

func (s *PostgresStore) ListAllPlans() []Plan {
	rows, err := s.db.Query(`SELECT ` + planCols + ` FROM plans ORDER BY price_usd_cents, slug`)
	if err != nil {
		s.logErr("ListAllPlans", err)
		return nil
	}
	defer rows.Close()
	var out []Plan
	for rows.Next() {
		if p, err := scanPlan(rows); err == nil {
			out = append(out, p)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListAllPlans", err)
	}
	return out
}

func (s *PostgresStore) UpdatePlan(p Plan) error {
	res, err := s.db.Exec(`UPDATE plans SET name=$2,node_limit=$3,server_limit=$4,subuser_limit=$5,
		backup_limit=$6,price_usd_cents=$7,price_bdt_paisa=$8,is_active=$9,updated_at=now() WHERE slug=$1`,
		p.Slug, p.Name, p.NodeLimit, p.ServerLimit, p.SubuserLimit, p.BackupLimit,
		p.PriceUSDCents, p.PriceBDTPaisa, p.IsActive)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) CreatePlan(p Plan) error {
	_, err := s.db.Exec(`INSERT INTO plans(slug,name,node_limit,server_limit,subuser_limit,backup_limit,
		price_usd_cents,price_bdt_paisa,is_active) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		p.Slug, p.Name, p.NodeLimit, p.ServerLimit, p.SubuserLimit, p.BackupLimit,
		p.PriceUSDCents, p.PriceBDTPaisa, p.IsActive)
	if err != nil && strings.Contains(err.Error(), "duplicate key") {
		return ErrEmailTaken
	}
	return err
}

func (s *PostgresStore) UpdateUserPlan(userID, planSlug string) error {
	res, err := s.db.Exec(`UPDATE users SET plan_id=(SELECT id FROM plans WHERE slug=$2),updated_at=now()
		WHERE id=$1`, userID, planSlug)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) SetUserSuspended(userID string, suspended bool, reason string, now time.Time) error {
	var res sql.Result
	var err error
	if suspended {
		res, err = s.db.Exec(`UPDATE users SET suspended_at=$2,suspension_reason=$3,updated_at=now() WHERE id=$1`,
			userID, now, reason)
	} else {
		res, err = s.db.Exec(`UPDATE users SET suspended_at=NULL,suspension_reason='',updated_at=now() WHERE id=$1`, userID)
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) ListAllTemplates() []Template {
	rows, err := s.db.Query(`SELECT ` + templateCols + ` FROM templates ORDER BY name`)
	if err != nil {
		s.logErr("ListAllTemplates", err)
		return nil
	}
	var out []Template
	for rows.Next() {
		if t, err := scanTemplate(rows); err == nil {
			out = append(out, t)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListAllTemplates", err)
	}
	rows.Close()
	for i := range out {
		s.loadVariables(&out[i])
	}
	return out
}

func (s *PostgresStore) SetTemplateActive(slug string, active bool) error {
	res, err := s.db.Exec(`UPDATE templates SET is_public=$2,updated_at=now() WHERE slug=$1`, slug, active)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) ListAllServers() []Server {
	rows, err := s.db.Query(`SELECT ` + serverCols + ` ` + serverJoin + ` ORDER BY sv.created_at`)
	if err != nil {
		s.logErr("ListAllServers", err)
		return nil
	}
	defer rows.Close()
	var out []Server
	for rows.Next() {
		if srv, err := scanServer(rows); err == nil {
			out = append(out, srv)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListAllServers", err)
	}
	return out
}

// --- Subscriptions ---------------------------------------------------------

const subCols = `sb.id::text,sb.user_id::text,COALESCE(p.slug,''),sb.status,sb.gateway,sb.currency,
	COALESCE(sb.gateway_customer_id,''),COALESCE(sb.gateway_subscription_id,''),
	sb.current_period_start,sb.current_period_end,sb.grace_ends_at,sb.cancel_at_period_end,
	sb.pending_plan_slug,sb.created_at,sb.updated_at,sb.version`
const subJoin = `FROM subscriptions sb LEFT JOIN plans p ON p.id=sb.plan_id`

func scanSubscription(row interface{ Scan(...any) error }) (Subscription, error) {
	var v Subscription
	var start, end, grace sql.NullTime
	err := row.Scan(&v.ID, &v.UserID, &v.PlanSlug, &v.Status, &v.Gateway, &v.Currency,
		&v.GatewayCustomerID, &v.GatewaySubscriptionID, &start, &end, &grace,
		&v.CancelAtPeriodEnd, &v.PendingPlanSlug, &v.CreatedAt, &v.UpdatedAt, &v.Version)
	if start.Valid {
		v.CurrentPeriodStart = &start.Time
	}
	if end.Valid {
		v.CurrentPeriodEnd = &end.Time
	}
	if grace.Valid {
		v.GraceEndsAt = &grace.Time
	}
	return v, err
}

func (s *PostgresStore) SubscriptionByUser(userID string) (Subscription, bool) {
	v, err := scanSubscription(s.db.QueryRow(`SELECT `+subCols+` `+subJoin+`
		WHERE sb.user_id=$1 ORDER BY sb.created_at DESC LIMIT 1`, userID))
	if err != nil {
		s.logErr("SubscriptionByUser", err)
		return Subscription{}, false
	}
	return v, true
}

func (s *PostgresStore) ListSubscriptions() []Subscription {
	rows, err := s.db.Query(`SELECT ` + subCols + ` ` + subJoin + ` ORDER BY sb.created_at`)
	if err != nil {
		s.logErr("ListSubscriptions", err)
		return nil
	}
	defer rows.Close()
	var out []Subscription
	for rows.Next() {
		if v, err := scanSubscription(rows); err == nil {
			out = append(out, v)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListSubscriptions", err)
	}
	return out
}

func (s *PostgresStore) SaveSubscription(v Subscription) error {
	// Optimistic concurrency (#76): the ON CONFLICT update only
	// applies when the stored version matches v.Version; a stale
	// copy updates zero rows and gets ErrConflict instead of
	// resurrecting a downgraded/refunded subscription.
	var version int64
	err := s.db.QueryRow(`INSERT INTO subscriptions(id,user_id,plan_id,status,gateway,currency,
		gateway_customer_id,gateway_subscription_id,current_period_start,current_period_end,
		grace_ends_at,cancel_at_period_end,pending_plan_slug,created_at,updated_at,version)
		VALUES($1,$2,(SELECT id FROM plans WHERE slug=$3),$4,$5,$6,NULLIF($7,''),NULLIF($8,''),
		$9,$10,$11,$12,$13,$14,$15,$16)
		ON CONFLICT(id) DO UPDATE SET plan_id=EXCLUDED.plan_id,status=EXCLUDED.status,
		gateway=EXCLUDED.gateway,currency=EXCLUDED.currency,
		gateway_customer_id=EXCLUDED.gateway_customer_id,
		gateway_subscription_id=EXCLUDED.gateway_subscription_id,
		current_period_start=EXCLUDED.current_period_start,current_period_end=EXCLUDED.current_period_end,
		grace_ends_at=EXCLUDED.grace_ends_at,cancel_at_period_end=EXCLUDED.cancel_at_period_end,
		pending_plan_slug=EXCLUDED.pending_plan_slug,updated_at=EXCLUDED.updated_at,
		version=subscriptions.version+1
		WHERE subscriptions.version=EXCLUDED.version
		RETURNING version`,
		v.ID, v.UserID, v.PlanSlug, v.Status, v.Gateway, v.Currency,
		v.GatewayCustomerID, v.GatewaySubscriptionID, v.CurrentPeriodStart, v.CurrentPeriodEnd,
		v.GraceEndsAt, v.CancelAtPeriodEnd, v.PendingPlanSlug, v.CreatedAt, v.UpdatedAt, v.Version).Scan(&version)
	if err == sql.ErrNoRows {
		return ErrConflict
	}
	return err
}

// --- Invoices --------------------------------------------------------------

const invoiceCols = `id::text,number,user_id::text,COALESCE(subscription_id::text,''),plan_slug,
	description,amount_minor,subtotal_minor,tax_minor,tax_rate_bps,currency,status,COALESCE(gateway,''),COALESCE(gateway_invoice_id,''),
	COALESCE(idempotency_key,''),due_at,paid_at,period_start,period_end,created_at,updated_at,granting_payment_id`

func scanInvoice(row interface{ Scan(...any) error }) (Invoice, error) {
	var v Invoice
	var due, paid, ps, pe sql.NullTime
	err := row.Scan(&v.ID, &v.Number, &v.UserID, &v.SubscriptionID, &v.PlanSlug, &v.Description,
		&v.AmountMinor, &v.SubtotalMinor, &v.TaxMinor, &v.TaxRateBps, &v.Currency, &v.Status, &v.Gateway, &v.GatewayInvoice, &v.IdempotencyKey,
		&due, &paid, &ps, &pe, &v.CreatedAt, &v.UpdatedAt, &v.GrantingPaymentID)
	if due.Valid {
		v.DueAt = &due.Time
	}
	if paid.Valid {
		v.PaidAt = &paid.Time
	}
	if ps.Valid {
		v.PeriodStart = &ps.Time
	}
	if pe.Valid {
		v.PeriodEnd = &pe.Time
	}
	return v, err
}

func (s *PostgresStore) CreateInvoice(v Invoice) (Invoice, error) {
	if v.IdempotencyKey != "" {
		if existing, ok := s.InvoiceByIdempotencyKey(v.IdempotencyKey); ok {
			return existing, nil
		}
	}
	if v.Number == "" {
		var seq int64
		if err := s.db.QueryRow(`SELECT nextval('invoice_number_seq')`).Scan(&seq); err != nil {
			return Invoice{}, err
		}
		v.Number = invoiceNumber(v.CreatedAt, seq)
	}
	if v.SubtotalMinor == 0 {
		v.SubtotalMinor = v.AmountMinor - v.TaxMinor
	}
	_, err := s.db.Exec(`INSERT INTO invoices(id,number,user_id,subscription_id,plan_slug,description,
		amount_minor,subtotal_minor,tax_minor,tax_rate_bps,currency,status,gateway,gateway_invoice_id,idempotency_key,due_at,paid_at,
		period_start,period_end,created_at,updated_at,granting_payment_id)
		VALUES($1,$2,$3,NULLIF($4,'')::uuid,$5,$6,$7,$8,$9,$10,$11,$12,NULLIF($13,''),NULLIF($14,''),
		NULLIF($15,''),$16,$17,$18,$19,$20,$21,$22)`,
		v.ID, v.Number, v.UserID, v.SubscriptionID, v.PlanSlug, v.Description, v.AmountMinor,
		v.SubtotalMinor, v.TaxMinor, v.TaxRateBps,
		v.Currency, v.Status, v.Gateway, v.GatewayInvoice, v.IdempotencyKey, v.DueAt, v.PaidAt,
		v.PeriodStart, v.PeriodEnd, v.CreatedAt, v.UpdatedAt, v.GrantingPaymentID)
	if err != nil {
		if v.IdempotencyKey != "" && strings.Contains(err.Error(), "duplicate key") {
			if existing, ok := s.InvoiceByIdempotencyKey(v.IdempotencyKey); ok {
				return existing, nil
			}
		}
		return Invoice{}, err
	}
	return v, nil
}

func (s *PostgresStore) InvoiceByID(id string) (Invoice, bool) {
	v, err := scanInvoice(s.db.QueryRow(`SELECT `+invoiceCols+` FROM invoices WHERE id=$1`, id))
	if err != nil {
		s.logErr("InvoiceByID", err)
		return Invoice{}, false
	}
	return v, true
}

func (s *PostgresStore) InvoiceByIdempotencyKey(key string) (Invoice, bool) {
	if key == "" {
		return Invoice{}, false
	}
	v, err := scanInvoice(s.db.QueryRow(`SELECT `+invoiceCols+` FROM invoices WHERE idempotency_key=$1`, key))
	if err != nil {
		return Invoice{}, false
	}
	return v, true
}

func (s *PostgresStore) listInvoices(where string, args ...any) []Invoice {
	rows, err := s.db.Query(`SELECT `+invoiceCols+` FROM invoices `+where+` ORDER BY created_at DESC`, args...)
	if err != nil {
		s.logErr("listInvoices", err)
		return nil
	}
	defer rows.Close()
	var out []Invoice
	for rows.Next() {
		if v, err := scanInvoice(rows); err == nil {
			out = append(out, v)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("listInvoices", err)
	}
	return out
}

func (s *PostgresStore) ListInvoicesByUser(userID string) []Invoice {
	return s.listInvoices(`WHERE user_id=$1`, userID)
}
func (s *PostgresStore) ListAllInvoices() []Invoice { return s.listInvoices(``) }

func (s *PostgresStore) UpdateInvoice(v Invoice) error {
	// Conditional transition (#76, mirrors invoiceTransitionAllowed):
	// a stale copy cannot move paid/refunded back to open/overdue/
	// void, change the amount once paid, or erase paid_at/granting
	// payment. Zero rows = ErrConflict (or ErrNotFound).
	res, err := s.db.Exec(`UPDATE invoices SET subscription_id=NULLIF($2,'')::uuid,plan_slug=$3,
		description=$4,amount_minor=$5,subtotal_minor=$6,tax_minor=$7,tax_rate_bps=$8,currency=$9,status=$10,gateway=NULLIF($11,''),
		gateway_invoice_id=NULLIF($12,''),due_at=$13,paid_at=COALESCE($14,paid_at),period_start=$15,period_end=$16,
		updated_at=$17,
		granting_payment_id=CASE WHEN $18='' THEN granting_payment_id ELSE $18 END
		WHERE id=$1
		AND (status=$10
			OR (status='draft' AND $10 IN ('open','void','failed'))
			OR (status IN ('open','overdue') AND $10 IN ('open','overdue','paid','void','failed'))
			OR (status='failed' AND $10 IN ('open','void'))
			OR (status='paid' AND $10='refunded'))
		AND NOT (status IN ('paid','refunded') AND amount_minor<>$5)`,
		v.ID, v.SubscriptionID, v.PlanSlug, v.Description, v.AmountMinor, v.SubtotalMinor, v.TaxMinor, v.TaxRateBps, v.Currency, v.Status,
		v.Gateway, v.GatewayInvoice, v.DueAt, v.PaidAt, v.PeriodStart, v.PeriodEnd, v.UpdatedAt, v.GrantingPaymentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, ok := s.InvoiceByID(v.ID); ok {
			return ErrConflict
		}
		return ErrNotFound
	}
	return nil
}

// ClaimInvoicePaid: conditional UPDATE, one winner under concurrency
// (#65); records the granting payment (#76).
func (s *PostgresStore) ClaimInvoicePaid(id, gateway, paymentID string, now time.Time) (Invoice, bool, error) {
	res, err := s.db.Exec(`UPDATE invoices SET status='paid',paid_at=$2,gateway=$3,updated_at=$2,
		granting_payment_id=$4
		WHERE id=$1 AND status IN ('open','overdue')`, id, now, gateway, paymentID)
	if err != nil {
		return Invoice{}, false, err
	}
	v, ok := s.InvoiceByID(id)
	if !ok {
		return Invoice{}, false, ErrNotFound
	}
	n, _ := res.RowsAffected()
	return v, n == 1, nil
}

// --- Payments --------------------------------------------------------------

const paymentCols = `id::text,invoice_id::text,user_id::text,gateway,currency,amount_minor,status,
	COALESCE(gateway_txn_id,''),gateway_payment_ref,idempotency_key,reference,raw_payload::text,
	refund_status,refund_gateway_ref,refund_amount_minor,refunded_at,created_at,updated_at,
	dispute_status,dispute_ref,disputed_at,processed_refund_ids`

func scanPayment(row interface{ Scan(...any) error }) (Payment, error) {
	var v Payment
	var refundedAt, disputedAt sql.NullTime
	err := row.Scan(&v.ID, &v.InvoiceID, &v.UserID, &v.Gateway, &v.Currency, &v.AmountMinor,
		&v.Status, &v.GatewayTxnID, &v.GatewayPaymentRef, &v.IdempotencyKey, &v.Reference, &v.RawPayload,
		&v.RefundStatus, &v.RefundGatewayRef, &v.RefundAmountMinor, &refundedAt,
		&v.CreatedAt, &v.UpdatedAt, &v.DisputeStatus, &v.DisputeRef, &disputedAt, &v.ProcessedRefundIDs)
	if refundedAt.Valid {
		v.RefundedAt = &refundedAt.Time
	}
	if disputedAt.Valid {
		v.DisputedAt = &disputedAt.Time
	}
	return v, err
}

func rawJSON(raw string) []byte {
	if raw == "" || !json.Valid([]byte(raw)) {
		return []byte("{}")
	}
	return []byte(raw)
}

func (s *PostgresStore) CreatePayment(v Payment) error {
	_, err := s.db.Exec(`INSERT INTO payments(id,invoice_id,user_id,gateway,currency,amount_minor,
		status,gateway_txn_id,gateway_payment_ref,idempotency_key,reference,raw_payload,
		refund_status,refund_gateway_ref,refund_amount_minor,refunded_at,created_at,updated_at,
		dispute_status,dispute_ref,disputed_at,processed_refund_ids)
		VALUES($1,$2,$3,$4,$5,$6,$7,NULLIF($8,''),$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22)`,
		v.ID, v.InvoiceID, v.UserID, v.Gateway, v.Currency, v.AmountMinor, v.Status,
		v.GatewayTxnID, v.GatewayPaymentRef, v.IdempotencyKey, v.Reference, rawJSON(v.RawPayload),
		v.RefundStatus, v.RefundGatewayRef, v.RefundAmountMinor, v.RefundedAt, v.CreatedAt, v.UpdatedAt,
		v.DisputeStatus, v.DisputeRef, v.DisputedAt, appendProcessedRefundID(v.ProcessedRefundIDs, ""))
	return err
}

func (s *PostgresStore) PaymentByID(id string) (Payment, bool) {
	v, err := scanPayment(s.db.QueryRow(`SELECT `+paymentCols+` FROM payments WHERE id=$1`, id))
	if err != nil {
		s.logErr("PaymentByID", err)
		return Payment{}, false
	}
	return v, true
}

func (s *PostgresStore) PaymentByIdempotencyKey(key string) (Payment, bool) {
	if key == "" {
		return Payment{}, false
	}
	v, err := scanPayment(s.db.QueryRow(`SELECT `+paymentCols+` FROM payments WHERE idempotency_key=$1`, key))
	if err != nil {
		return Payment{}, false
	}
	return v, true
}

func (s *PostgresStore) PaymentByGatewayTxn(gateway, txnID string) (Payment, bool) {
	if txnID == "" {
		return Payment{}, false
	}
	v, err := scanPayment(s.db.QueryRow(`SELECT `+paymentCols+` FROM payments
		WHERE gateway=$1 AND gateway_txn_id=$2`, gateway, txnID))
	if err != nil {
		return Payment{}, false
	}
	return v, true
}

func (s *PostgresStore) PaymentByGatewayRef(gateway, ref string) (Payment, bool) {
	if ref == "" {
		return Payment{}, false
	}
	v, err := scanPayment(s.db.QueryRow(`SELECT `+paymentCols+` FROM payments
		WHERE gateway=$1 AND (gateway_payment_ref=$2 OR gateway_txn_id=$2)
		ORDER BY created_at DESC LIMIT 1`, gateway, ref))
	if err != nil {
		s.logErr("PaymentByGatewayRef", err)
		return Payment{}, false
	}
	return v, true
}

func (s *PostgresStore) listPayments(where string, args ...any) []Payment {
	rows, err := s.db.Query(`SELECT `+paymentCols+` FROM payments `+where+` ORDER BY created_at DESC`, args...)
	if err != nil {
		s.logErr("listPayments", err)
		return nil
	}
	defer rows.Close()
	var out []Payment
	for rows.Next() {
		if v, err := scanPayment(rows); err == nil {
			out = append(out, v)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("listPayments", err)
	}
	return out
}

func (s *PostgresStore) ListPaymentsByUser(userID string) []Payment {
	return s.listPayments(`WHERE user_id=$1`, userID)
}
func (s *PostgresStore) ListPaymentsByInvoice(invoiceID string) []Payment {
	return s.listPayments(`WHERE invoice_id=$1`, invoiceID)
}
func (s *PostgresStore) ListAllPayments() []Payment { return s.listPayments(``) }

func (s *PostgresStore) UpdatePayment(v Payment) error {
	// Conditional transition (#76, mirrors paymentTransitionAllowed):
	// stale copies cannot un-pay/un-refund a payment, regress the
	// booked refund amount, or erase captured references.
	// processed_refund_ids is only touched by ApplyPaymentRefund.
	res, err := s.db.Exec(`UPDATE payments SET status=$2,
		gateway_txn_id=CASE WHEN $3='' THEN gateway_txn_id ELSE $3 END,
		gateway_payment_ref=CASE WHEN $4='' THEN gateway_payment_ref ELSE $4 END,
		reference=$5,raw_payload=$6,
		refund_status=CASE WHEN $7='' THEN refund_status ELSE $7 END,
		refund_gateway_ref=CASE WHEN $8='' THEN refund_gateway_ref ELSE $8 END,
		refund_amount_minor=$9,refunded_at=COALESCE($10,refunded_at),updated_at=$11,
		dispute_status=CASE WHEN $12='' THEN dispute_status ELSE $12 END,
		dispute_ref=CASE WHEN $13='' THEN dispute_ref ELSE $13 END,
		disputed_at=COALESCE($14,disputed_at)
		WHERE id=$1 AND refund_amount_minor<=$9
		AND (status=$2
			OR (status='pending' AND $2 IN ('paid','failed'))
			OR (status='failed' AND $2='paid')
			OR (status='paid' AND $2 IN ('partially_refunded','refunded'))
			OR (status='partially_refunded' AND $2='refunded'))`,
		v.ID, v.Status, v.GatewayTxnID, v.GatewayPaymentRef, v.Reference, rawJSON(v.RawPayload),
		v.RefundStatus, v.RefundGatewayRef, v.RefundAmountMinor, v.RefundedAt, v.UpdatedAt,
		v.DisputeStatus, v.DisputeRef, v.DisputedAt)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, ok := s.PaymentByID(v.ID); ok {
			return ErrConflict
		}
		return ErrNotFound
	}
	return nil
}

// ApplyPaymentRefund: see Store interface. A transaction with
// SELECT ... FOR UPDATE serializes concurrent refunds on the row,
// so the delta cap and processed-id ledger are exact.
func (s *PostgresStore) ApplyPaymentRefund(v Payment, delta int64, refundID, note string, now time.Time) (Payment, int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Payment{}, 0, err
	}
	defer tx.Rollback()
	cur, err := scanPayment(tx.QueryRow(`SELECT `+paymentCols+` FROM payments WHERE id=$1 FOR UPDATE`, v.ID))
	if err == sql.ErrNoRows {
		return Payment{}, 0, ErrNotFound
	}
	if err != nil {
		return Payment{}, 0, err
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
	if _, err := tx.Exec(`UPDATE payments SET status=$2,reference=$3,raw_payload=$4,
		refund_status=$5,refund_gateway_ref=$6,refund_amount_minor=$7,refunded_at=$8,
		updated_at=$9,processed_refund_ids=$10 WHERE id=$1`,
		cur.ID, cur.Status, cur.Reference, rawJSON(cur.RawPayload), cur.RefundStatus,
		cur.RefundGatewayRef, cur.RefundAmountMinor, cur.RefundedAt, cur.UpdatedAt,
		cur.ProcessedRefundIDs); err != nil {
		return Payment{}, 0, err
	}
	if err := tx.Commit(); err != nil {
		return Payment{}, 0, err
	}
	return cur, applied, nil
}

// --- Webhook events ----------------------------------------------------------

func (s *PostgresStore) RecordWebhookEvent(v WebhookEvent) (bool, error) {
	res, err := s.db.Exec(`INSERT INTO webhook_events(id,gateway,event_id,event_type,payload,processed_at,created_at)
		VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(gateway,event_id) DO NOTHING`,
		v.ID, v.Gateway, v.EventID, v.EventType, rawJSON(v.Payload), v.ProcessedAt, v.CreatedAt)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *PostgresStore) ListWebhookEvents(limit int) []WebhookEvent {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT id::text,gateway,event_id,event_type,payload::text,processed_at,created_at
		FROM webhook_events ORDER BY created_at DESC LIMIT $1`, limit)
	if err != nil {
		s.logErr("ListWebhookEvents", err)
		return nil
	}
	defer rows.Close()
	var out []WebhookEvent
	for rows.Next() {
		var v WebhookEvent
		var processed sql.NullTime
		if err := rows.Scan(&v.ID, &v.Gateway, &v.EventID, &v.EventType, &v.Payload, &processed, &v.CreatedAt); err == nil {
			if processed.Valid {
				v.ProcessedAt = &processed.Time
			}
			out = append(out, v)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListWebhookEvents", err)
	}
	return out
}

// --- Announcements -----------------------------------------------------------

const announcementCols = `id::text,title,body,kind,status,is_active,starts_at,ends_at,created_at,updated_at`

func scanAnnouncement(row interface{ Scan(...any) error }) (Announcement, error) {
	var v Announcement
	var starts, ends sql.NullTime
	err := row.Scan(&v.ID, &v.Title, &v.Body, &v.Kind, &v.Status, &v.Active, &starts, &ends, &v.CreatedAt, &v.UpdatedAt)
	if starts.Valid {
		v.StartsAt = &starts.Time
	}
	if ends.Valid {
		v.EndsAt = &ends.Time
	}
	return v, err
}

func (s *PostgresStore) CreateAnnouncement(v Announcement) error {
	if v.Kind == "" {
		v.Kind = "announcement"
	}
	_, err := s.db.Exec(`INSERT INTO announcements(id,title,body,kind,status,is_active,starts_at,ends_at,created_at,updated_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		v.ID, v.Title, v.Body, v.Kind, v.Status, v.Active, v.StartsAt, v.EndsAt, v.CreatedAt, v.UpdatedAt)
	return err
}

func (s *PostgresStore) UpdateAnnouncement(v Announcement) error {
	if v.Kind == "" {
		v.Kind = "announcement"
	}
	res, err := s.db.Exec(`UPDATE announcements SET title=$2,body=$3,kind=$4,status=$5,is_active=$6,starts_at=$7,
		ends_at=$8,updated_at=$9 WHERE id=$1`,
		v.ID, v.Title, v.Body, v.Kind, v.Status, v.Active, v.StartsAt, v.EndsAt, v.UpdatedAt)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) DeleteAnnouncement(id string) error {
	res, err := s.db.Exec(`DELETE FROM announcements WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) ListAnnouncements(activeOnly bool, now time.Time) []Announcement {
	q := `SELECT ` + announcementCols + ` FROM announcements`
	var rows *sql.Rows
	var err error
	if activeOnly {
		rows, err = s.db.Query(q+` WHERE is_active AND (starts_at IS NULL OR starts_at<=$1)
			AND (ends_at IS NULL OR ends_at>$1) ORDER BY created_at DESC`, now)
	} else {
		rows, err = s.db.Query(q + ` ORDER BY created_at DESC`)
	}
	if err != nil {
		s.logErr("ListAnnouncements", err)
		return nil
	}
	defer rows.Close()
	var out []Announcement
	for rows.Next() {
		if v, err := scanAnnouncement(rows); err == nil {
			out = append(out, v)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListAnnouncements", err)
	}
	return out
}

// --- Tickets -----------------------------------------------------------------

const ticketCols = `id::text,user_id::text,subject,status,created_at,updated_at`

func scanTicket(row interface{ Scan(...any) error }) (Ticket, error) {
	var v Ticket
	err := row.Scan(&v.ID, &v.UserID, &v.Subject, &v.Status, &v.CreatedAt, &v.UpdatedAt)
	return v, err
}

func (s *PostgresStore) CreateTicket(v Ticket) error {
	_, err := s.db.Exec(`INSERT INTO tickets(id,user_id,subject,status,created_at,updated_at)
		VALUES($1,$2,$3,$4,$5,$6)`, v.ID, v.UserID, v.Subject, v.Status, v.CreatedAt, v.UpdatedAt)
	return err
}

func (s *PostgresStore) TicketByID(id string) (Ticket, bool) {
	v, err := scanTicket(s.db.QueryRow(`SELECT `+ticketCols+` FROM tickets WHERE id=$1`, id))
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			s.logErr("TicketByID", err)
		}
		return Ticket{}, false
	}
	return v, true
}

func (s *PostgresStore) listTickets(where string, args ...any) []Ticket {
	rows, err := s.db.Query(`SELECT `+ticketCols+` FROM tickets `+where+` ORDER BY updated_at DESC`, args...)
	if err != nil {
		s.logErr("listTickets", err)
		return nil
	}
	defer rows.Close()
	var out []Ticket
	for rows.Next() {
		if v, err := scanTicket(rows); err == nil {
			out = append(out, v)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("listTickets", err)
	}
	return out
}

func (s *PostgresStore) ListTicketsByUser(userID string) []Ticket {
	return s.listTickets(`WHERE user_id=$1`, userID)
}
func (s *PostgresStore) ListAllTickets() []Ticket { return s.listTickets(``) }

func (s *PostgresStore) UpdateTicket(v Ticket) error {
	res, err := s.db.Exec(`UPDATE tickets SET subject=$2,status=$3,updated_at=$4 WHERE id=$1`,
		v.ID, v.Subject, v.Status, v.UpdatedAt)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) AddTicketReply(v TicketReply) error {
	_, err := s.db.Exec(`INSERT INTO ticket_replies(id,ticket_id,user_id,body,is_admin,created_at)
		VALUES($1,$2,$3,$4,$5,$6)`, v.ID, v.TicketID, v.UserID, v.Body, v.IsAdmin, v.CreatedAt)
	return err
}

func (s *PostgresStore) ListTicketReplies(ticketID string) []TicketReply {
	rows, err := s.db.Query(`SELECT id::text,ticket_id::text,user_id::text,body,is_admin,created_at
		FROM ticket_replies WHERE ticket_id=$1 ORDER BY created_at`, ticketID)
	if err != nil {
		s.logErr("ListTicketReplies", err)
		return nil
	}
	defer rows.Close()
	var out []TicketReply
	for rows.Next() {
		var v TicketReply
		if err := rows.Scan(&v.ID, &v.TicketID, &v.UserID, &v.Body, &v.IsAdmin, &v.CreatedAt); err == nil {
			out = append(out, v)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListTicketReplies", err)
	}
	return out
}

// --- Settings ------------------------------------------------------------------

func (s *PostgresStore) GetSetting(key string) (string, bool) {
	var raw []byte
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key=$1`, key).Scan(&raw)
	if err != nil {
		return "", false
	}
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return string(raw), true
	}
	return v, true
}

func (s *PostgresStore) SetSetting(key, value string) error {
	raw, _ := json.Marshal(value)
	_, err := s.db.Exec(`INSERT INTO settings(key,value,updated_at) VALUES($1,$2,now())
		ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value,updated_at=now()`, key, raw)
	return err
}

func (s *PostgresStore) DeleteSetting(key string) error {
	_, err := s.db.Exec(`DELETE FROM settings WHERE key=$1`, key)
	return err
}

// --- Billing reminders (audit #9 dunning dedupe) ---------------------------

func (s *PostgresStore) HasBillingReminder(dedupeKey string) bool {
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM billing_reminders WHERE dedupe_key=$1`, dedupeKey).Scan(&n); err != nil {
		s.logErr("HasBillingReminder", err)
		return false
	}
	return n > 0
}

func (s *PostgresStore) RecordBillingReminder(id, dedupeKey, userID, stage string, now time.Time) (bool, error) {
	res, err := s.db.Exec(`INSERT INTO billing_reminders(id,dedupe_key,user_id,stage,created_at)
		VALUES($1,$2,NULLIF($3,'')::uuid,$4,$5) ON CONFLICT(dedupe_key) DO NOTHING`,
		id, dedupeKey, userID, stage, now)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}
