package store

// Superadmin full-control store operations (memory implementation).
// Postgres equivalents live in postgres_admin.go. DeleteUser refuses
// nothing itself — the HTTP layer refuses when the user still owns
// nodes/apps, so no running workload is silently orphaned.

import "time"

// SetUserRole sets the platform role (customer|admin).
func (s *MemoryStore) SetUserRole(userID, role string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.usersByID[userID]
	if !ok {
		return ErrNotFound
	}
	u.Role = role
	s.usersByID[userID] = u
	return nil
}

// SetUserEmailVerified marks the email verified at now (idempotent:
// an existing verification time is kept).
func (s *MemoryStore) SetUserEmailVerified(userID string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.usersByID[userID]
	if !ok {
		return ErrNotFound
	}
	if u.EmailVerifiedAt == nil {
		t := now
		u.EmailVerifiedAt = &t
		s.usersByID[userID] = u
	}
	return nil
}

// DeleteUser removes the account and its account-scoped records
// (sessions, auth tokens, API keys, webhooks, tickets, team rows,
// join tokens, subscriptions/invoices/payments, alerts, storage and
// alert settings). Nodes/apps are NOT cascaded here; the caller must
// refuse first when the user owns any.
func (s *MemoryStore) DeleteUser(userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.usersByID[userID]
	if !ok {
		return ErrNotFound
	}
	delete(s.usersByID, userID)
	delete(s.userIDByMail, u.Email)
	for hash, sess := range s.sessions {
		if sess.UserID == userID {
			delete(s.sessions, hash)
		}
	}
	for hash, tok := range s.authTokens {
		if tok.UserID == userID {
			delete(s.authTokens, hash)
		}
	}
	for hash, jt := range s.joinTokens {
		if jt.OwnerID == userID {
			delete(s.joinTokens, hash)
		}
	}
	for id, k := range s.apiKeysByID {
		if k.UserID == userID {
			delete(s.apiKeysByID, id)
		}
	}
	webhookIDs := map[string]bool{}
	for id, wh := range s.webhooksByID {
		if wh.UserID == userID {
			webhookIDs[id] = true
			delete(s.webhooksByID, id)
		}
	}
	for id, d := range s.deliveriesByID {
		if webhookIDs[d.WebhookID] {
			delete(s.deliveriesByID, id)
		}
	}
	ticketIDs := map[string]bool{}
	for id, t := range s.ticketsByID {
		if t.UserID == userID {
			ticketIDs[id] = true
			delete(s.ticketsByID, id)
		}
	}
	keptReplies := s.ticketReplies[:0]
	for _, rep := range s.ticketReplies {
		if !ticketIDs[rep.TicketID] && rep.UserID != userID {
			keptReplies = append(keptReplies, rep)
		}
	}
	s.ticketReplies = keptReplies
	for id, m := range s.teamMembersByID {
		if m.OwnerID == userID || m.UserID == userID {
			delete(s.teamMembersByID, id)
		}
	}
	for id, inv := range s.teamInvitesByID {
		if inv.OwnerID == userID {
			delete(s.teamInvitesByID, id)
		}
	}
	for id, sub := range s.subsByID {
		if sub.UserID == userID {
			delete(s.subsByID, id)
		}
	}
	for id, inv := range s.invoicesByID {
		if inv.UserID == userID {
			delete(s.invoicesByID, id)
		}
	}
	for id, pay := range s.paymentsByID {
		if pay.UserID == userID {
			delete(s.paymentsByID, id)
		}
	}
	keptAlerts := s.alerts[:0]
	for _, a := range s.alerts {
		if a.OwnerID != userID {
			keptAlerts = append(keptAlerts, a)
		}
	}
	s.alerts = keptAlerts
	delete(s.storageByOwner, userID)
	delete(s.alertSetByOwner, userID)
	return nil
}

// DeleteNode removes a node record. Apps on the node are NOT removed;
// the caller deletes/refuses first (Postgres FK is RESTRICT).
func (s *MemoryStore) DeleteNode(nodeID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.nodesByID[nodeID]
	if !ok {
		return ErrNotFound
	}
	if n.AgentTokenHash != "" {
		delete(s.nodeIDByHash, n.AgentTokenHash)
	}
	delete(s.nodesByID, nodeID)
	for id, d := range s.domainsByID {
		if d.NodeID == nodeID {
			delete(s.domainsByID, id)
		}
	}
	return nil
}
