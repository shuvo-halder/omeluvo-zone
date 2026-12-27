// Package store defines the persistence interface for the Omeluvo Zone API
// plus an in-memory implementation (dev/tests) and a PostgreSQL
// implementation (postgres.go, selected via DATABASE_URL).
//
// Secrets are never stored in plaintext: password hashes come from
// internal/auth, and session / join / agent tokens are stored only as
// SHA-256 hashes.
package store

import (
	"errors"
	"sort"
	"sync"
	"time"
)

// Roles.
const (
	RoleCustomer = "customer"
	RoleAdmin    = "admin"
)

// Node statuses.
const (
	NodeStatusOnline  = "online"
	NodeStatusOffline = "offline"
)

// Errors returned by Store implementations.
var (
	ErrEmailTaken       = errors.New("email already taken")
	ErrInvalidJoinToken = errors.New("invalid join token")
	ErrNotFound         = errors.New("not found")
	ErrDomainTaken      = errors.New("domain already in use on this VPS")
	// ErrPlanLimitExceeded: owner is at their plan's node/server limit.
	ErrPlanLimitExceeded = errors.New("plan limit exceeded")
	// ErrAccountSuspended: owner account is suspended.
	ErrAccountSuspended = errors.New("account suspended")
)

// Plan is a freemium subscription tier.
type Plan struct {
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	NodeLimit     int    `json:"node_limit"`
	ServerLimit   int    `json:"server_limit"`
	SubuserLimit  int    `json:"subuser_limit"`
	BackupLimit   int    `json:"backup_limit"`
	PriceUSDCents int    `json:"price_usd_cents"`
	PriceBDTPaisa int    `json:"price_bdt_paisa"`
	IsActive      bool   `json:"is_active"`
}

// User is a panel account. PasswordHash is an encoded PBKDF2 hash.
type User struct {
	ID               string
	Email            string
	Name             string
	PasswordHash     string
	Role             string
	PlanSlug         string
	SuspendedAt      *time.Time
	SuspensionReason string
	// Phase 5 account security.
	EmailVerifiedAt *time.Time
	TOTPSecret      string // encrypted at rest (httpapi layer); "" = not enrolled
	TOTPEnabled     bool
	// TOTPLastUsedStep is the highest TOTP time-step already accepted
	// for authentication (audit #69 replay prevention); 0 = none.
	TOTPLastUsedStep   int64
	RecoveryCodeHashes []string // SHA-256 hashes, consumed on use
	CreatedAt          time.Time
}

// Suspended reports whether an admin has suspended the account.
func (u User) Suspended() bool { return u.SuspendedAt != nil }

// Session is a login session. TokenHash is the SHA-256 hash of the bearer
// token handed to the client.
type Session struct {
	ID        string
	UserID    string
	TokenHash string
	IP        string
	UserAgent string
	CreatedAt time.Time
	ExpiresAt time.Time
	Revoked   bool
}

// AuthToken is a single-use, expiring, hashed token (email verification).
type AuthToken struct {
	ID        string
	UserID    string
	Kind      string // "email_verify" | "password_reset"
	TokenHash string
	ExpiresAt time.Time
	UsedAt    *time.Time
	CreatedAt time.Time
}

// Capacity describes a node's hardware as reported by the agent.
type Capacity struct {
	CPUCores int   `json:"cpu_cores"`
	MemoryMB int64 `json:"memory_mb"`
	DiskMB   int64 `json:"disk_mb"`
}

// Node is a customer-owned VPS connected via the agent (BYOS).
// AgentTokenHash is the SHA-256 hash of the agent credential.
type Node struct {
	ID           string
	OwnerID      string
	Name         string
	Status       string
	Hostname     string
	OS           string
	Arch         string
	AgentVersion string
	// PublicIP is the address the agent connected from (DNS guidance).
	PublicIP       string
	Capacity       Capacity
	AgentTokenHash string
	// Phase 5 mTLS: issued client-certificate serial + expiry ("" = none).
	CertSerial    string
	CertExpiresAt *time.Time
	// HostToolsEnabled is the owner's per-node opt-in for host tools
	// (audit #12). Default false.
	HostToolsEnabled bool
	LastHeartbeatAt  *time.Time
	CreatedAt        time.Time
}

// JoinToken is a single-use, expiring, account-bound token that lets one
// agent register one node for its owner. TokenHash is the SHA-256 hash of
// the plaintext token shown once to the customer.
type JoinToken struct {
	ID        string
	OwnerID   string
	NodeName  string
	TokenHash string
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    *time.Time
}

// AuditEntry records a security-relevant event (register, login, node join,
// agent register, ...). Phase 0 keeps these in memory only.
type AuditEntry struct {
	ID        string
	ActorID   string // user ID, or "" when unknown
	Action    string
	Detail    string
	CreatedAt time.Time
}

// Store is the persistence contract used by the HTTP layer.
type Store interface {
	// Plans
	Plans() []Plan
	PlanBySlug(slug string) (Plan, bool)

	// Users
	CreateUser(u User) error // ErrEmailTaken on duplicate email
	UserByEmail(email string) (User, bool)
	UserByID(id string) (User, bool)
	ListUsers() []User

	// Sessions
	CreateSession(s Session) error
	SessionByTokenHash(hash string) (Session, bool)
	RevokeSessionByTokenHash(hash string) error

	// Nodes
	CountNodesByOwner(ownerID string) int
	ListNodesByOwner(ownerID string) []Node
	CreateNode(n Node) error
	NodeByAgentTokenHash(hash string) (Node, bool)
	UpdateNodeHeartbeat(nodeID, agentVersion string, capacity Capacity, now time.Time) error
	// UpdateNodeOS refreshes hostname/os/arch from agent hello/heartbeat
	// (#70: existing nodes stop showing bare "linux" after upgrade).
	// Empty fields keep the stored value.
	UpdateNodeOS(nodeID, hostname, osName, arch string) error

	// Join tokens
	CreateJoinToken(t JoinToken) error
	// ConsumeJoinToken atomically validates (exists, unused, unexpired at
	// now) and marks the token used. ErrInvalidJoinToken otherwise.
	ConsumeJoinToken(tokenHash string, now time.Time) (JoinToken, error)
	// RegisterNodeFromJoinToken atomically validates the join token,
	// re-checks the owner's suspension + plan node limit, consumes the
	// token and creates the node (OwnerID/Name taken from the token).
	// On ErrPlanLimitExceeded / ErrAccountSuspended the token is NOT
	// consumed, so it stays usable after an upgrade/unsuspension.
	// The returned Plan is the owner's current plan (for error copy).
	RegisterNodeFromJoinToken(tokenHash string, now time.Time, node Node) (JoinToken, Plan, error)

	NodeByID(id string) (Node, bool)
	SetNodeStatus(nodeID, status string) error

	// Templates & servers (Phase 1)
	ListTemplates() []Template
	TemplateBySlug(slug string) (Template, bool)
	TemplateByID(id string) (Template, bool)
	CreateServer(srv Server) error
	// CreateServerWithinLimit is CreateServer with the owner's app
	// count checked against limit under the same lock/transaction, so
	// concurrent creates cannot race past the plan server limit.
	// ErrPlanLimitExceeded when already at the limit.
	CreateServerWithinLimit(srv Server, limit int) error
	ServerByID(id string) (Server, bool)
	ListServersByOwner(ownerID string) []Server
	ListServersByNode(nodeID string) []Server
	CountServersByOwner(ownerID string) int
	UsedPortsByNode(nodeID string) map[int]bool
	UpdateServerState(serverID, status, containerID string) error
	DeleteServer(serverID string) error
	UpdateServerEnv(serverID string, env map[string]string) error
	// Git deploy (audit #13): deployments, git config, degraded status.
	CreateDeployment(d Deployment) error
	UpdateDeployment(d Deployment) error
	ListDeployments(serverID string, limit int) []Deployment
	UpdateServerGit(srv Server) error
	SetServerStatus(serverID, status, reason string) error
	UpdateServerPort(serverID string, port int, public bool) error
	UpdateNodePublicIP(nodeID, ip string) error

	// Domains (Phase 2 reverse proxy)
	CreateDomain(d Domain) error // ErrDomainTaken on (node, hostname) clash
	ListDomainsByServer(serverID string) []Domain
	ListDomainsByNode(nodeID string) []Domain
	DeleteDomain(serverID, hostname string) error
	SetDomainStatus(nodeID, hostname, status string) error

	// Phase 3: backups / metrics / alerts / cron
	CreateBackup(b Backup) error
	BackupByID(id string) (Backup, bool)
	ListBackupsByServer(serverID string) []Backup
	UpdateBackup(b Backup) error
	DeleteBackup(id string) error
	CreateBackupSchedule(v BackupSchedule) error
	ListBackupSchedulesByServer(serverID string) []BackupSchedule
	ListDueBackupSchedules(now time.Time) []BackupSchedule
	UpdateBackupSchedule(v BackupSchedule) error
	DeleteBackupSchedule(id, ownerID string) error
	StorageSettingsByOwner(ownerID string) (StorageSettings, bool)
	UpsertStorageSettings(v StorageSettings) error
	AddMetric(m Metric)
	ListMetrics(nodeID, serverID string, since time.Time, limit int) []Metric
	PruneMetrics(before time.Time)
	ListAllNodes() []Node
	AlertSettingsByOwner(ownerID string) (AlertSettings, bool)
	UpsertAlertSettings(v AlertSettings) error
	AddAlert(a Alert)
	ListAlertsByOwner(ownerID string, limit int) []Alert
	LastAlertAt(ownerID, kind, serverID, nodeID string) (time.Time, bool)
	CreateCronJob(v CronJob) error
	ListCronJobsByServer(serverID string) []CronJob
	ListDueCronJobs(now time.Time) []CronJob
	UpdateCronJob(v CronJob) error
	DeleteCronJob(id, ownerID string) error
	AddCronRun(r CronRun)
	UpdateCronRun(r CronRun)
	ListCronRuns(jobID string, limit int) []CronRun

	// Phase 4: billing, admin, tickets, announcements, settings
	ListAllPlans() []Plan
	UpdatePlan(p Plan) error
	CreatePlan(p Plan) error
	UpdateUserPlan(userID, planSlug string) error
	SetUserSuspended(userID string, suspended bool, reason string, now time.Time) error
	ListAllTemplates() []Template
	SetTemplateActive(slug string, active bool) error
	ListAllServers() []Server
	SubscriptionByUser(userID string) (Subscription, bool)
	ListSubscriptions() []Subscription
	SaveSubscription(v Subscription) error
	CreateInvoice(v Invoice) (Invoice, error)
	InvoiceByID(id string) (Invoice, bool)
	InvoiceByIdempotencyKey(key string) (Invoice, bool)
	ListInvoicesByUser(userID string) []Invoice
	ListAllInvoices() []Invoice
	UpdateInvoice(v Invoice) error
	ClaimInvoicePaid(id, gateway string, now time.Time) (Invoice, bool, error)
	CreatePayment(v Payment) error
	PaymentByID(id string) (Payment, bool)
	PaymentByIdempotencyKey(key string) (Payment, bool)
	PaymentByGatewayTxn(gateway, txnID string) (Payment, bool)
	PaymentByGatewayRef(gateway, ref string) (Payment, bool)
	ListPaymentsByUser(userID string) []Payment
	ListPaymentsByInvoice(invoiceID string) []Payment
	ListAllPayments() []Payment
	UpdatePayment(v Payment) error
	// Billing reminders (audit #9 dunning dedupe): HasBillingReminder
	// reports whether dedupeKey was already sent; RecordBillingReminder
	// records it (false = already existed).
	HasBillingReminder(dedupeKey string) bool
	RecordBillingReminder(id, dedupeKey, userID, stage string, now time.Time) (bool, error)
	RecordWebhookEvent(v WebhookEvent) (bool, error) // false = duplicate replay
	ListWebhookEvents(limit int) []WebhookEvent
	CreateAnnouncement(v Announcement) error
	UpdateAnnouncement(v Announcement) error
	DeleteAnnouncement(id string) error
	ListAnnouncements(activeOnly bool, now time.Time) []Announcement
	// Public status page history (migration 0013).
	RecordStatusCheck(c StatusCheck) error
	ListStatusChecks(since time.Time) []StatusCheck
	PruneStatusChecks(before time.Time)
	CreateTicket(v Ticket) error
	TicketByID(id string) (Ticket, bool)
	ListTicketsByUser(userID string) []Ticket
	ListAllTickets() []Ticket
	UpdateTicket(v Ticket) error
	AddTicketReply(v TicketReply) error
	ListTicketReplies(ticketID string) []TicketReply
	GetSetting(key string) (string, bool)
	SetSetting(key, value string) error
	DeleteSetting(key string) error

	// Phase 5: account security, sessions, agent certs, secret rotation
	UpdateUserSecurity(u User) error
	// ClaimTOTPStep atomically records step as used iff it is newer
	// than every previously claimed step (audit #69). False = replay.
	ClaimTOTPStep(userID string, step int64) (bool, error)
	ListSessionsByUser(userID string) []Session
	RevokeSessionByID(userID, sessionID string) error
	CreateAuthToken(t AuthToken) error
	ConsumeAuthToken(kind, tokenHash string, now time.Time) (AuthToken, error)
	// PeekAuthToken validates (kind, unused, unexpired) without
	// consuming, so callers can check e.g. password policy first.
	PeekAuthToken(kind, tokenHash string, now time.Time) (AuthToken, error)
	// InvalidateAuthTokens marks every unused token of kind for the
	// user as used (superseded reset links).
	InvalidateAuthTokens(userID, kind string, now time.Time) error
	// UpdateUserPassword replaces only the password hash.
	UpdateUserPassword(userID, passwordHash string) error
	// UpdateUserName sets the display name only.
	UpdateUserName(userID, name string) error
	// RevokeAllSessions revokes every session of the user except the
	// one with exceptTokenHash ("" revokes all).
	RevokeAllSessions(userID, exceptTokenHash string) error
	UpdateServerSecrets(serverID string, secrets map[string]string) error
	UpdateNodeCert(nodeID, serial string, expiresAt time.Time) error
	// UpdateNodeAgentToken replaces the agent credential hash (audit #8:
	// owner token rotation). Empty hash = revoked: no agent token
	// authenticates until the owner rotates (new token) or re-joins.
	// Also marks the node offline.
	UpdateNodeAgentToken(nodeID, tokenHash string) error
	// SetNodeHostTools flips the per-node host-tools opt-in (#12).
	SetNodeHostTools(nodeID string, enabled bool) error

	// Team members/subusers (audit #11). CreateTeamInvite and
	// AcceptTeamInvite enforce limit atomically (see team.go).
	CreateTeamInvite(inv TeamInvite, limit int, now time.Time) error
	ListTeamMembers(ownerID string) []TeamMember
	ListTeamInvites(ownerID string, now time.Time) []TeamInvite // pending only
	DeleteTeamInvite(ownerID, inviteID string) error
	TeamMemberFor(ownerID, userID string) (TeamMember, bool)
	TeamMemberships(userID string) []TeamMember
	CountTeamMembers(ownerID string) int
	UpdateTeamMemberRole(ownerID, memberID, role string) (TeamMember, error)
	DeleteTeamMember(ownerID, memberID string) error
	AcceptTeamInvite(tokenHash string, user User, limit int, now time.Time, memberID string) (TeamMember, error)
	// TeamInviteOwner resolves a pending invite's owner (for plan limit).
	TeamInviteOwner(tokenHash string) (string, bool)

	// Developer API keys + outbound webhooks (migration 0011).
	CreateAPIKey(k APIKey) error
	ListAPIKeysByUser(userID string) []APIKey
	APIKeyByHash(hash string) (APIKey, bool)
	RevokeAPIKey(userID, id string, now time.Time) bool
	TouchAPIKey(id string, now time.Time)
	CreateWebhook(v Webhook) error
	ListWebhooksByUser(userID string) []Webhook
	WebhookByID(id string) (Webhook, bool)
	UpdateWebhook(v Webhook) error
	DeleteWebhook(userID, id string) bool
	CreateWebhookDelivery(d WebhookDelivery) error
	ListWebhookDeliveries(webhookID string, limit int) []WebhookDelivery
	ListDueWebhookDeliveries(now time.Time, limit int) []WebhookDelivery
	UpdateWebhookDelivery(d WebhookDelivery) error

	// Superadmin full control (admin.go / postgres_admin.go).
	SetUserRole(userID, role string) error
	SetUserEmailVerified(userID string, now time.Time) error
	// DeleteUser cascades account-scoped rows; caller refuses when
	// the user still owns nodes/apps.
	DeleteUser(userID string) error
	// DeleteNode removes the node; caller handles apps on it first.
	DeleteNode(nodeID string) error

	// Aggregates for the admin overview.
	Counts() (users, nodesTotal, nodesOnline, servers int)
	// Ping checks backend health (deep /healthz).
	Ping() error

	// Audit
	AddAudit(e AuditEntry)
	AuditEntries() []AuditEntry
}

// SeedPlans returns the Phase 0 freemium tiers. BDT prices are drafts.
func SeedPlans() []Plan {
	return []Plan{
		{Slug: "free", Name: "Free", NodeLimit: 1, ServerLimit: 3, SubuserLimit: 2, BackupLimit: 3, PriceUSDCents: 0, PriceBDTPaisa: 0, IsActive: true},
		{Slug: "pro", Name: "Pro", NodeLimit: 3, ServerLimit: 15, SubuserLimit: 10, BackupLimit: 10, PriceUSDCents: 499, PriceBDTPaisa: 59900, IsActive: true},
		{Slug: "team", Name: "Team", NodeLimit: 10, ServerLimit: 50, SubuserLimit: 50, BackupLimit: 30, PriceUSDCents: 1299, PriceBDTPaisa: 149900, IsActive: true},
	}
}

// MemoryStore is a concurrency-safe in-memory Store. Data is lost on
// restart; that is acceptable for Phase 0 and replaced by Postgres later.
type MemoryStore struct {
	mu               sync.RWMutex
	plans            []Plan
	usersByID        map[string]User
	userIDByMail     map[string]string
	sessions         map[string]Session // by token hash
	nodesByID        map[string]Node
	nodeIDByHash     map[string]string    // agent token hash -> node ID
	joinTokens       map[string]JoinToken // by token hash
	templates        []Template
	serversByID      map[string]Server
	domainsByID      map[string]Domain
	audit            []AuditEntry
	backupsByID      map[string]Backup
	backupSchedByID  map[string]BackupSchedule
	storageByOwner   map[string]StorageSettings
	metrics          []Metric
	alertSetByOwner  map[string]AlertSettings
	alerts           []Alert
	cronByID         map[string]CronJob
	cronRuns         []CronRun
	subsByID         map[string]Subscription
	invoicesByID     map[string]Invoice
	paymentsByID     map[string]Payment
	webhooks         []WebhookEvent
	announceByID     map[string]Announcement
	ticketsByID      map[string]Ticket
	ticketReplies    []TicketReply
	settings         map[string]string
	authTokens       map[string]AuthToken // by token hash
	billingReminders map[string]bool      // dunning dedupe keys sent
	teamMembersByID  map[string]TeamMember
	deploymentsByID  map[string]Deployment
	apiKeysByID      map[string]APIKey
	webhooksByID     map[string]Webhook
	deliveriesByID   map[string]WebhookDelivery
	statusChecks     []StatusCheck
	teamInvitesByID  map[string]TeamInvite
	invoiceSeq       int64
}

// NewMemoryStore returns an empty store with the freemium plans seeded.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		plans:           SeedPlans(),
		usersByID:       make(map[string]User),
		userIDByMail:    make(map[string]string),
		sessions:        make(map[string]Session),
		nodesByID:       make(map[string]Node),
		nodeIDByHash:    make(map[string]string),
		joinTokens:      make(map[string]JoinToken),
		templates:       SeedTemplates(),
		serversByID:     make(map[string]Server),
		domainsByID:     make(map[string]Domain),
		authTokens:      make(map[string]AuthToken),
		teamMembersByID: make(map[string]TeamMember),
		teamInvitesByID: make(map[string]TeamInvite),
	}
}

func (s *MemoryStore) Plans() []Plan {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Plan, 0, len(s.plans))
	for _, p := range s.plans {
		if p.IsActive {
			out = append(out, p)
		}
	}
	return out
}

func (s *MemoryStore) PlanBySlug(slug string) (Plan, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.plans {
		if p.Slug == slug {
			return p, true
		}
	}
	return Plan{}, false
}

func (s *MemoryStore) CreateUser(u User) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.userIDByMail[u.Email]; exists {
		return ErrEmailTaken
	}
	s.usersByID[u.ID] = u
	s.userIDByMail[u.Email] = u.ID
	return nil
}

func (s *MemoryStore) UserByEmail(email string) (User, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.userIDByMail[email]
	if !ok {
		return User{}, false
	}
	u, ok := s.usersByID[id]
	return u, ok
}

func (s *MemoryStore) UserByID(id string) (User, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.usersByID[id]
	return u, ok
}

func (s *MemoryStore) ListUsers() []User {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]User, 0, len(s.usersByID))
	for _, u := range s.usersByID {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) CreateSession(sess Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[sess.TokenHash] = sess
	return nil
}

func (s *MemoryStore) SessionByTokenHash(hash string) (Session, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sess, ok := s.sessions[hash]
	return sess, ok
}

func (s *MemoryStore) RevokeSessionByTokenHash(hash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[hash]
	if !ok {
		return ErrNotFound
	}
	sess.Revoked = true
	s.sessions[hash] = sess
	return nil
}

func (s *MemoryStore) CountNodesByOwner(ownerID string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, node := range s.nodesByID {
		if node.OwnerID == ownerID {
			n++
		}
	}
	return n
}

func (s *MemoryStore) ListNodesByOwner(ownerID string) []Node {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Node, 0)
	for _, node := range s.nodesByID {
		if node.OwnerID == ownerID {
			out = append(out, node)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) CreateNode(n Node) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nodesByID[n.ID] = n
	if n.AgentTokenHash != "" {
		s.nodeIDByHash[n.AgentTokenHash] = n.ID
	}
	return nil
}

func (s *MemoryStore) NodeByAgentTokenHash(hash string) (Node, bool) {
	if hash == "" {
		return Node{}, false // revoked nodes store an empty hash
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.nodeIDByHash[hash]
	if !ok {
		return Node{}, false
	}
	n, ok := s.nodesByID[id]
	return n, ok
}

func (s *MemoryStore) UpdateNodeHeartbeat(nodeID, agentVersion string, capacity Capacity, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.nodesByID[nodeID]
	if !ok {
		return ErrNotFound
	}
	if agentVersion != "" {
		n.AgentVersion = agentVersion
	}
	// Only overwrite capacity fields the agent actually reported, so a
	// best-effort zero from an unsupported platform cannot erase good data.
	if capacity.CPUCores > 0 {
		n.Capacity.CPUCores = capacity.CPUCores
	}
	if capacity.MemoryMB > 0 {
		n.Capacity.MemoryMB = capacity.MemoryMB
	}
	if capacity.DiskMB > 0 {
		n.Capacity.DiskMB = capacity.DiskMB
	}
	n.Status = NodeStatusOnline
	heartbeat := now
	n.LastHeartbeatAt = &heartbeat
	s.nodesByID[nodeID] = n
	return nil
}

// UpdateNodeOS: see Store interface.
func (s *MemoryStore) UpdateNodeOS(nodeID, hostname, osName, arch string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.nodesByID[nodeID]
	if !ok {
		return ErrNotFound
	}
	if hostname != "" {
		n.Hostname = hostname
	}
	if osName != "" {
		n.OS = osName
	}
	if arch != "" {
		n.Arch = arch
	}
	s.nodesByID[nodeID] = n
	return nil
}

func (s *MemoryStore) CreateJoinToken(t JoinToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.joinTokens[t.TokenHash] = t
	return nil
}

func (s *MemoryStore) ConsumeJoinToken(tokenHash string, now time.Time) (JoinToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.joinTokens[tokenHash]
	if !ok || t.UsedAt != nil || !now.Before(t.ExpiresAt) {
		return JoinToken{}, ErrInvalidJoinToken
	}
	used := now
	t.UsedAt = &used
	s.joinTokens[tokenHash] = t
	return t, nil
}

// RegisterNodeFromJoinToken: see Store interface. One lock covers
// token validation, limit check, token consumption and node creation.
func (s *MemoryStore) RegisterNodeFromJoinToken(tokenHash string, now time.Time, node Node) (JoinToken, Plan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.joinTokens[tokenHash]
	if !ok || t.UsedAt != nil || !now.Before(t.ExpiresAt) {
		return JoinToken{}, Plan{}, ErrInvalidJoinToken
	}
	owner, ok := s.usersByID[t.OwnerID]
	if !ok {
		return JoinToken{}, Plan{}, ErrInvalidJoinToken
	}
	plan := Plan{Slug: "free", Name: "Free", NodeLimit: 1}
	for _, p := range s.plans {
		if p.Slug == owner.PlanSlug {
			plan = p
			break
		}
	}
	if owner.Suspended() {
		return t, plan, ErrAccountSuspended
	}
	count := 0
	for _, n := range s.nodesByID {
		if n.OwnerID == t.OwnerID {
			count++
		}
	}
	if count >= plan.NodeLimit {
		return t, plan, ErrPlanLimitExceeded
	}
	used := now
	t.UsedAt = &used
	s.joinTokens[tokenHash] = t
	node.OwnerID = t.OwnerID
	node.Name = t.NodeName
	s.nodesByID[node.ID] = node
	if node.AgentTokenHash != "" {
		s.nodeIDByHash[node.AgentTokenHash] = node.ID
	}
	return t, plan, nil
}

func (s *MemoryStore) Counts() (users, nodesTotal, nodesOnline, servers int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	users = len(s.usersByID)
	nodesTotal = len(s.nodesByID)
	for _, n := range s.nodesByID {
		if n.Status == NodeStatusOnline {
			nodesOnline++
		}
	}
	servers = len(s.serversByID)
	return users, nodesTotal, nodesOnline, servers
}

func (s *MemoryStore) AddAudit(e AuditEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audit = append(s.audit, e)
}

func (s *MemoryStore) AuditEntries() []AuditEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]AuditEntry, len(s.audit))
	copy(out, s.audit)
	return out
}

// UpdateNodePublicIP records the address the agent connected from.
func (s *MemoryStore) UpdateNodePublicIP(nodeID, ip string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.nodesByID[nodeID]
	if !ok {
		return ErrNotFound
	}
	if ip != "" {
		n.PublicIP = ip
		s.nodesByID[nodeID] = n
	}
	return nil
}

// UpdateNodeAgentToken: see Store interface.
func (s *MemoryStore) UpdateNodeAgentToken(nodeID, tokenHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.nodesByID[nodeID]
	if !ok {
		return ErrNotFound
	}
	if n.AgentTokenHash != "" {
		delete(s.nodeIDByHash, n.AgentTokenHash)
	}
	n.AgentTokenHash = tokenHash
	n.Status = NodeStatusOffline
	s.nodesByID[nodeID] = n
	if tokenHash != "" {
		s.nodeIDByHash[tokenHash] = nodeID
	}
	return nil
}

// Ping for the in-memory store is always healthy.
func (s *MemoryStore) Ping() error { return nil }
