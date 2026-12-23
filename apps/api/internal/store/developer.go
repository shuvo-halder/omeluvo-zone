package store

// Developer API keys + outbound webhooks (migration 0011).

import (
	"sort"
	"strings"
	"time"
)

// API key scopes.
const (
	APIKeyScopeRead  = "read"
	APIKeyScopeWrite = "write"
)

// APIKey is a personal access key. Only the SHA-256 hash is stored; the
// plaintext is shown once at creation.
type APIKey struct {
	ID         string
	UserID     string
	Name       string
	KeyHash    string
	Prefix     string // e.g. oz_live_ab12cd (display only)
	Scopes     string // read | write
	LastUsedAt *time.Time
	ExpiresAt  *time.Time
	RevokedAt  *time.Time
	CreatedAt  time.Time
}

// Active reports whether the key can authenticate at now.
func (k APIKey) Active(now time.Time) bool {
	if k.RevokedAt != nil {
		return false
	}
	return k.ExpiresAt == nil || now.Before(*k.ExpiresAt)
}

// Webhook is a user-registered outbound endpoint. SecretEnc holds the
// signing secret AES-256-GCM encrypted (enc:v1:...) when a secret key is
// configured, else the plaintext (dev only, same as other secrets).
type Webhook struct {
	ID        string
	UserID    string
	URL       string
	SecretEnc string
	Events    []string
	Enabled   bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Webhook delivery statuses.
const (
	DeliveryPending   = "pending"
	DeliveryDelivered = "delivered"
	DeliveryRetrying  = "retrying"
	DeliveryFailed    = "failed"
)

// WebhookDelivery is one delivery attempt series for an event.
type WebhookDelivery struct {
	ID           string
	WebhookID    string
	Event        string
	Payload      string // exact JSON body (retries resend identical bytes)
	Status       string
	ResponseCode int
	Error        string
	Attempts     int
	NextRetryAt  *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func (s *MemoryStore) initDeveloperLocked() {
	if s.apiKeysByID == nil {
		s.apiKeysByID = make(map[string]APIKey)
	}
	if s.webhooksByID == nil {
		s.webhooksByID = make(map[string]Webhook)
	}
	if s.deliveriesByID == nil {
		s.deliveriesByID = make(map[string]WebhookDelivery)
	}
}

func (s *MemoryStore) CreateAPIKey(k APIKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initDeveloperLocked()
	s.apiKeysByID[k.ID] = k
	return nil
}

func (s *MemoryStore) ListAPIKeysByUser(userID string) []APIKey {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []APIKey{}
	for _, k := range s.apiKeysByID {
		if k.UserID == userID {
			out = append(out, k)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) APIKeyByHash(hash string) (APIKey, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, k := range s.apiKeysByID {
		if k.KeyHash == hash {
			return k, true
		}
	}
	return APIKey{}, false
}

func (s *MemoryStore) RevokeAPIKey(userID, id string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, ok := s.apiKeysByID[id]
	if !ok || k.UserID != userID || k.RevokedAt != nil {
		return false
	}
	k.RevokedAt = &now
	s.apiKeysByID[id] = k
	return true
}

func (s *MemoryStore) TouchAPIKey(id string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if k, ok := s.apiKeysByID[id]; ok {
		k.LastUsedAt = &now
		s.apiKeysByID[id] = k
	}
}

func (s *MemoryStore) CreateWebhook(v Webhook) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initDeveloperLocked()
	s.webhooksByID[v.ID] = v
	return nil
}

func (s *MemoryStore) ListWebhooksByUser(userID string) []Webhook {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Webhook{}
	for _, v := range s.webhooksByID {
		if v.UserID == userID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) WebhookByID(id string) (Webhook, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.webhooksByID[id]
	return v, ok
}

func (s *MemoryStore) UpdateWebhook(v Webhook) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initDeveloperLocked()
	s.webhooksByID[v.ID] = v
	return nil
}

func (s *MemoryStore) DeleteWebhook(userID, id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.webhooksByID[id]
	if !ok || v.UserID != userID {
		return false
	}
	delete(s.webhooksByID, id)
	for did, d := range s.deliveriesByID {
		if d.WebhookID == id {
			delete(s.deliveriesByID, did)
		}
	}
	return true
}

func (s *MemoryStore) CreateWebhookDelivery(d WebhookDelivery) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initDeveloperLocked()
	s.deliveriesByID[d.ID] = d
	return nil
}

func (s *MemoryStore) ListWebhookDeliveries(webhookID string, limit int) []WebhookDelivery {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []WebhookDelivery{}
	for _, d := range s.deliveriesByID {
		if d.WebhookID == webhookID {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (s *MemoryStore) ListDueWebhookDeliveries(now time.Time, limit int) []WebhookDelivery {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []WebhookDelivery{}
	for _, d := range s.deliveriesByID {
		if (d.Status == DeliveryPending || d.Status == DeliveryRetrying) &&
			d.NextRetryAt != nil && !d.NextRetryAt.After(now) {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NextRetryAt.Before(*out[j].NextRetryAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (s *MemoryStore) UpdateWebhookDelivery(d WebhookDelivery) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initDeveloperLocked()
	s.deliveriesByID[d.ID] = d
	return nil
}

// JoinEvents / SplitEvents persist the event list as CSV.
func JoinEvents(events []string) string { return strings.Join(events, ",") }

func SplitEvents(csv string) []string {
	if strings.TrimSpace(csv) == "" {
		return []string{}
	}
	parts := strings.Split(csv, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
