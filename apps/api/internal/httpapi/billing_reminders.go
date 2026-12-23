package httpapi

// Renewal / dunning reminder emails (audit #9).
//
// Renewal is manual re-checkout (no stored-card auto-charge — see
// docs/PHASE4.md), so the customer must be told before the period
// ends, when grace starts, and before the downgrade to Free:
//
//   - renewal_3d:        active paid plan, period ends within 3 days
//   - grace_started:     subscription in grace (renewal invoice open)
//   - downgrade_warning: grace ends within 2 days
//
// Each stage is sent at most once per subscription+period: the
// dedupe key is recorded in billing_reminders (migration 0007) after
// a successful send (or dev log), so the 30s scheduler tick and
// restarts cannot re-send it. A failed send is NOT recorded and is
// retried on the next tick. Without SMTP the reminder is logged
// (dev) and recorded, so enabling SMTP later does not unleash a
// backlog of stale reminders.

import (
	"fmt"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/billing"
	"github.com/omeluvo-zone/api/internal/store"
)

const (
	renewalReminderWindow  = 3 * 24 * time.Hour
	downgradeWarningWindow = 2 * 24 * time.Hour
	reminderStageRenewal   = "renewal_3d"
	reminderStageGrace     = "grace_started"
	reminderStageDowngrade = "downgrade_warning"
)

// billingRemindersTick scans subscriptions and sends due reminders.
// Called at the end of billingTick (after lifecycle transitions, so a
// subscription that just entered grace gets its grace email same tick).
func (s *Server) billingRemindersTick(now time.Time) {
	for _, sub := range s.store.ListSubscriptions() {
		if sub.PlanSlug == "free" {
			continue
		}
		user, ok := s.store.UserByID(sub.UserID)
		if !ok || user.Email == "" {
			continue
		}
		switch sub.Status {
		case "active", "trialing":
			if sub.CancelAtPeriodEnd || sub.CurrentPeriodEnd == nil {
				continue
			}
			end := *sub.CurrentPeriodEnd
			if end.After(now) && !end.After(now.Add(renewalReminderWindow)) {
				key := fmt.Sprintf("%s:%s:%d", sub.ID, reminderStageRenewal, end.Unix())
				plan, _ := s.store.PlanBySlug(sub.PlanSlug)
				_, total, _ := s.vatTotals(planPrice(plan, sub.Currency))
				s.sendBillingReminder(key, user, reminderStageRenewal,
					"Your Omeluvo Zone plan renews soon",
					fmt.Sprintf("Hi %s,\n\nYour %s plan period ends on %s. Renewal is manual (we do not auto-charge): pay the renewal invoice of %s %s from your billing page to keep your plan without interruption. If it is not paid by then, you get a 7-day grace period before moving to Free limits (your apps and data are kept).\n\n%s/dashboard/billing\n",
						user.Name, plan.Name, end.Format("2006-01-02"),
						billing.AmountDecimal(total), sub.Currency, s.cfg.PanelPublicURL))
			}
		case "grace", "past_due":
			if sub.GraceEndsAt == nil {
				continue
			}
			graceEnd := *sub.GraceEndsAt
			invoice := s.openInvoiceFor(user.ID)
			amountLine := ""
			if invoice.ID != "" {
				amountLine = fmt.Sprintf("Invoice %s for %s %s is open. ",
					invoice.Number, billing.AmountDecimal(invoice.AmountMinor), invoice.Currency)
			}
			graceKey := fmt.Sprintf("%s:%s:%d", sub.ID, reminderStageGrace, graceEnd.Unix())
			s.sendBillingReminder(graceKey, user, reminderStageGrace,
				"Action needed: your Omeluvo Zone plan is in its grace period",
				fmt.Sprintf("Hi %s,\n\nYour plan period has ended and your subscription is in its grace period until %s. %sPay it from your billing page to keep your plan; after grace you move to Free limits (your apps and data are kept, new creation is limited).\n\n%s/dashboard/billing\n",
					user.Name, graceEnd.Format("2006-01-02"), amountLine, s.cfg.PanelPublicURL))
			if graceEnd.After(now) && !graceEnd.After(now.Add(downgradeWarningWindow)) {
				key := fmt.Sprintf("%s:%s:%d", sub.ID, reminderStageDowngrade, graceEnd.Unix())
				s.sendBillingReminder(key, user, reminderStageDowngrade,
					"Final reminder: your Omeluvo Zone plan moves to Free soon",
					fmt.Sprintf("Hi %s,\n\nYour grace period ends on %s. %sIf it stays unpaid, your account moves to Free limits. Your apps and data are kept — pay any time to restore your plan.\n\n%s/dashboard/billing\n",
						user.Name, graceEnd.Format("2006-01-02"), amountLine, s.cfg.PanelPublicURL))
			}
		}
	}
}

// openInvoiceFor returns the user's newest open/overdue invoice, if any.
func (s *Server) openInvoiceFor(userID string) store.Invoice {
	for _, inv := range s.store.ListInvoicesByUser(userID) { // newest first
		if inv.Status == "open" || inv.Status == "overdue" {
			return inv
		}
	}
	return store.Invoice{}
}

// sendBillingReminder sends one deduped reminder. Already-sent keys
// are skipped; send failures are logged and left unrecorded for the
// next tick; SMTP-unset dev-logs and records (see file comment).
func (s *Server) sendBillingReminder(key string, user store.User, stage, subject, body string) {
	if s.store.HasBillingReminder(key) {
		return
	}
	now := time.Now().UTC()
	switch {
	case s.mailer != nil:
		if err := s.mailer(user.Email, subject, body); err != nil {
			s.logger.Printf("billing reminder %s to %s failed (will retry): %v", stage, user.Email, err)
			return
		}
	case s.cfg.SMTPHost != "":
		if err := s.sendEmail(user.Email, subject, body); err != nil {
			s.logger.Printf("billing reminder %s to %s failed (will retry): %v", stage, user.Email, err)
			return
		}
	default:
		s.logger.Printf("billing reminder %s for %s (SMTP unset, dev log): %s", stage, user.Email, subject)
	}
	if _, err := s.store.RecordBillingReminder(auth.NewID(), key, user.ID, stage, now); err != nil {
		s.logger.Printf("billing reminder record %s: %v", key, err)
		return
	}
	s.audit(user.ID, "billing.reminder_sent", stage)
}
