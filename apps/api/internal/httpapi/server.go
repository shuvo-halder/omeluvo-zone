// Package httpapi exposes the Omeluvo Zone JSON API.
//
// Auth: "Authorization: Bearer <token>" or the "oz_session" cookie for
// users; "Authorization: Bearer <agent_token>" for agents. All errors use
// the shape {"error":{"code":"...","message":"..."}}.
package httpapi

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/billing"
	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

// Version is reported by /healthz.
const Version = "0.6.0"

const sessionCookieName = "oz_session"

// Server wires configuration and storage to HTTP handlers.
type Server struct {
	cfg      config.Config
	store    store.Store
	logger   *log.Logger
	mux      *http.ServeMux
	hub      *Hub
	gateways *billing.Registry
	limiter  *rateLimiter
	// loginGuard is the per-account login backoff (audit #69).
	loginGuard *loginGuard
	ca         *agentCA
	// trustedProxies is parsed TRUSTED_PROXIES (empty = trust nobody,
	// X-Forwarded-For ignored). See clientip.go.
	trustedProxies []netip.Prefix
	// wsTickets holds issued browser WebSocket tickets by token hash
	// (audit #5; in-memory, see wsticket.go for the multi-instance note).
	wsTicketsMu sync.Mutex
	wsTickets   map[string]wsTicket
	startedAt   time.Time
	// mailer sends one email; nil = SMTP config / dev log (dunning,
	// audit #9). Tests inject a fake.
	mailer func(to, subject, body string) error
	// lastStatusCheck throttles the 5-minute status self-check.
	lastStatusCheck time.Time
	// lastStalePaymentCheck throttles the stale-pending payment
	// reconcile (#66) inside the 30s billing tick.
	lastStalePaymentCheck time.Time
	// forgotLast is the per-email forgot-password cooldown (#77):
	// last reset-mail send per normalized email, in-memory.
	forgotMu   sync.Mutex
	forgotLast map[string]time.Time
}

// New builds a Server with all routes registered.
func New(cfg config.Config, st store.Store, logger *log.Logger) *Server {
	if logger == nil {
		logger = log.Default()
	}
	s := &Server{cfg: cfg, store: st, logger: logger, mux: http.NewServeMux(), hub: NewHub(), gateways: billing.NewRegistry(cfg, nil), limiter: newRateLimiter(), loginGuard: newLoginGuard(), wsTickets: map[string]wsTicket{}, startedAt: time.Now().UTC()}
	if len(cfg.AllowedOrigins()) == 0 {
		logger.Printf("browser WebSocket Origin check: no WEB_ORIGIN/PANEL_PUBLIC_URL origin configured; allowing same-host origins only (dev fallback — set WEB_ORIGIN in production)")
	}
	if prefixes, err := config.ParseTrustedProxies(cfg.TrustedProxies); err != nil {
		// Fail closed: a typo must never widen trust. XFF stays ignored
		// until the operator fixes TRUSTED_PROXIES.
		logger.Printf("TRUSTED_PROXIES invalid (%v); trusting no proxies, X-Forwarded-For ignored", err)
	} else {
		s.trustedProxies = prefixes
		if len(prefixes) > 0 {
			logger.Printf("trusted proxies: %v (X-Forwarded-For honoured only from these)", prefixes)
		}
	}
	if ca, err := loadAgentCA(cfg); err != nil {
		logger.Printf("agent mTLS CA disabled: %v", err)
	} else if ca != nil {
		s.ca = ca
		logger.Printf("agent mTLS: certificate issuance enabled")
	}

	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET /api/v1/status", s.handlePublicStatus)
	// Public marketing catalog (issue #68): sanitized templates for the
	// /templates page. GET /api/v1/plans is already public (handlePlans
	// does not authenticate); the full template list stays authed.
	s.mux.HandleFunc("GET /api/v1/public/templates", s.handlePublicTemplates)
	s.mux.HandleFunc("GET /install-agent.sh", s.handleInstallAgentScript)

	s.mux.HandleFunc("POST /api/v1/auth/register", s.handleRegister)
	s.mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/v1/auth/logout", s.handleLogout)
	// Phase 5: email verification, 2FA, sessions.
	s.mux.HandleFunc("POST /api/v1/auth/forgot-password", s.handleForgotPassword)
	s.mux.HandleFunc("POST /api/v1/auth/reset-password", s.handleResetPassword)
	s.mux.HandleFunc("POST /api/v1/auth/change-password", s.handleChangePassword)
	s.mux.HandleFunc("POST /api/v1/auth/verify-email", s.handleVerifyEmail)
	s.mux.HandleFunc("POST /api/v1/auth/resend-verification", s.handleResendVerification)
	s.mux.HandleFunc("GET /api/v1/auth/2fa", s.handleTwoFactorStatus)
	s.mux.HandleFunc("POST /api/v1/auth/2fa/enroll", s.handleTwoFactorEnroll)
	s.mux.HandleFunc("POST /api/v1/auth/2fa/verify", s.handleTwoFactorVerify)
	s.mux.HandleFunc("POST /api/v1/auth/2fa/disable", s.handleTwoFactorDisable)
	s.mux.HandleFunc("GET /api/v1/auth/sessions", s.handleListSessions)
	s.mux.HandleFunc("DELETE /api/v1/auth/sessions/{id}", s.handleRevokeSession)

	// Team members/subusers (audit #11).
	s.mux.HandleFunc("GET /api/v1/team", s.handleListTeam)
	s.mux.HandleFunc("GET /api/v1/team/memberships", s.handleTeamMemberships)
	s.mux.HandleFunc("POST /api/v1/team/invites", s.handleCreateTeamInvite)
	s.mux.HandleFunc("POST /api/v1/team/invites/accept", s.handleAcceptTeamInvite)
	s.mux.HandleFunc("DELETE /api/v1/team/invites/{id}", s.handleDeleteTeamInvite)
	s.mux.HandleFunc("PUT /api/v1/team/members/{id}", s.handleUpdateTeamMember)
	s.mux.HandleFunc("DELETE /api/v1/team/members/{id}", s.handleDeleteTeamMember)

	// Developer API keys + outbound webhooks (session-only management;
	// API keys are blocked from these routes in authenticateAPIKey).
	s.mux.HandleFunc("POST /api/v1/api-keys", s.handleCreateAPIKey)
	s.mux.HandleFunc("GET /api/v1/api-keys", s.handleListAPIKeys)
	s.mux.HandleFunc("DELETE /api/v1/api-keys/{id}", s.handleRevokeAPIKey)
	s.mux.HandleFunc("POST /api/v1/webhooks", s.handleCreateWebhook)
	s.mux.HandleFunc("GET /api/v1/webhooks", s.handleListWebhooks)
	s.mux.HandleFunc("PUT /api/v1/webhooks/{id}", s.handleUpdateWebhook)
	s.mux.HandleFunc("DELETE /api/v1/webhooks/{id}", s.handleDeleteWebhook)
	s.mux.HandleFunc("POST /api/v1/webhooks/{id}/test", s.handleTestWebhook)
	s.mux.HandleFunc("POST /api/v1/webhooks/{id}/rotate-secret", s.handleRotateWebhookSecret)
	s.mux.HandleFunc("GET /api/v1/webhooks/{id}/deliveries", s.handleListWebhookDeliveries)

	s.mux.HandleFunc("POST /api/v1/ws-ticket", s.handleWSTicket)
	s.mux.HandleFunc("GET /api/v1/me", s.handleMe)
	s.mux.HandleFunc("PUT /api/v1/me", s.handleUpdateMe)
	s.mux.HandleFunc("GET /api/v1/activity", s.handleActivity)
	s.mux.HandleFunc("GET /api/v1/plans", s.handlePlans)
	s.mux.HandleFunc("GET /api/v1/nodes", s.handleListNodes)
	s.mux.HandleFunc("GET /api/v1/vps", s.handleListNodes)
	s.mux.HandleFunc("POST /api/v1/nodes/join-token", s.handleCreateJoinToken)
	s.mux.HandleFunc("GET /api/v1/templates", s.handleListTemplates)
	s.mux.HandleFunc("GET /api/v1/servers", s.handleListServersV1)
	s.mux.HandleFunc("POST /api/v1/servers", s.handleCreateServer)
	s.mux.HandleFunc("GET /api/v1/servers/{id}", s.handleGetServer)
	s.mux.HandleFunc("DELETE /api/v1/servers/{id}", s.handleDeleteServer)
	s.mux.HandleFunc("POST /api/v1/servers/{id}/power", s.handleServerPower)
	s.mux.HandleFunc("GET /api/v1/servers/{id}/stats", s.handleServerStats)
	s.mux.HandleFunc("GET /api/v1/servers/{id}/console", s.handleServerConsoleWS)
	s.mux.HandleFunc("POST /api/v1/servers/{id}/domains", s.handleAttachDomain)
	s.mux.HandleFunc("DELETE /api/v1/servers/{id}/domains/{hostname}", s.handleDetachDomain)
	s.mux.HandleFunc("PUT /api/v1/servers/{id}/env", s.handleUpdateEnv)
	s.mux.HandleFunc("POST /api/v1/servers/{id}/public-port", s.handlePublicPort)
	// Phase 2 app aliases (same handlers).
	s.mux.HandleFunc("GET /api/v1/apps", s.handleListServersV1)
	s.mux.HandleFunc("POST /api/v1/apps", s.handleCreateServer)
	s.mux.HandleFunc("GET /api/v1/apps/{id}", s.handleGetServer)
	s.mux.HandleFunc("DELETE /api/v1/apps/{id}", s.handleDeleteServer)
	s.mux.HandleFunc("POST /api/v1/apps/{id}/power", s.handleServerPower)
	s.mux.HandleFunc("GET /api/v1/apps/{id}/stats", s.handleServerStats)
	s.mux.HandleFunc("GET /api/v1/apps/{id}/console", s.handleServerConsoleWS)
	s.mux.HandleFunc("POST /api/v1/apps/{id}/domains", s.handleAttachDomain)
	s.mux.HandleFunc("DELETE /api/v1/apps/{id}/domains/{hostname}", s.handleDetachDomain)
	s.mux.HandleFunc("PUT /api/v1/apps/{id}/env", s.handleUpdateEnv)
	s.mux.HandleFunc("POST /api/v1/apps/{id}/public-port", s.handlePublicPort)

	// Phase 3: files, terminal, backups, monitoring, cron (apps + servers).
	for _, prefix := range []string{"/api/v1/apps", "/api/v1/servers"} {
		// Git deploy + per-service status (audit #13).
		s.mux.HandleFunc("POST "+prefix+"/{id}/redeploy", s.handleRedeploy)
		s.mux.HandleFunc("GET "+prefix+"/{id}/deployments", s.handleListDeployments)
		s.mux.HandleFunc("PUT "+prefix+"/{id}/git", s.handleUpdateGitConfig)
		s.mux.HandleFunc("GET "+prefix+"/{id}/services", s.handleAppServices)
		s.mux.HandleFunc("POST "+prefix+"/{id}/files", s.handleFileOp)
		s.mux.HandleFunc("GET "+prefix+"/{id}/terminal", s.handleTerminalWS)
		s.mux.HandleFunc("GET "+prefix+"/{id}/backups", s.handleListBackups)
		s.mux.HandleFunc("POST "+prefix+"/{id}/backups", s.handleCreateBackup)
		s.mux.HandleFunc("POST "+prefix+"/{id}/backups/{backupId}/restore", s.handleRestoreBackup)
		s.mux.HandleFunc("DELETE "+prefix+"/{id}/backups/{backupId}", s.handleDeleteBackup)
		s.mux.HandleFunc("GET "+prefix+"/{id}/backups/{backupId}/download", s.handleDownloadBackup)
		s.mux.HandleFunc("POST "+prefix+"/{id}/backup-schedules", s.handleCreateBackupSchedule)
		s.mux.HandleFunc("DELETE "+prefix+"/{id}/backup-schedules/{scheduleId}", s.handleDeleteBackupSchedule)
		s.mux.HandleFunc("GET "+prefix+"/{id}/metrics", s.handleAppMetrics)
		s.mux.HandleFunc("GET "+prefix+"/{id}/cron", s.handleListCronJobs)
		s.mux.HandleFunc("POST "+prefix+"/{id}/cron", s.handleCreateCronJob)
		s.mux.HandleFunc("DELETE "+prefix+"/{id}/cron/{jobId}", s.handleDeleteCronJob)
	}
	s.mux.HandleFunc("GET /api/v1/vps/{id}/metrics", s.handleVPSMetrics)
	s.mux.HandleFunc("GET /api/v1/settings/storage", s.handleGetStorageSettings)
	s.mux.HandleFunc("PUT /api/v1/settings/storage", s.handlePutStorageSettings)
	s.mux.HandleFunc("GET /api/v1/settings/alerts", s.handleGetAlertSettings)
	s.mux.HandleFunc("PUT /api/v1/settings/alerts", s.handlePutAlertSettings)
	s.mux.HandleFunc("GET /api/v1/alerts", s.handleListAlerts)
	s.mux.HandleFunc("POST /api/v1/alerts/test", s.handleTestAlert)

	s.mux.HandleFunc("POST /api/v1/agent/register", s.handleAgentRegister)
	s.mux.HandleFunc("POST /api/v1/agent/heartbeat", s.handleAgentHeartbeat)
	s.mux.HandleFunc("GET /api/v1/agent/ws", s.handleAgentWS)
	s.mux.HandleFunc("POST /api/v1/agent/cert/rotate", s.handleAgentCertRotate)
	// Host tools (audit #12): per-node opt-in, owner/admin, audited.
	for _, prefix := range []string{"/api/v1/nodes", "/api/v1/vps"} {
		s.mux.HandleFunc("GET "+prefix+"/{id}/host", s.handleHostStatus)
		s.mux.HandleFunc("PUT "+prefix+"/{id}/host", s.handleHostToggle)
		s.mux.HandleFunc("POST "+prefix+"/{id}/host/exec", s.handleHostExec)
		s.mux.HandleFunc("GET "+prefix+"/{id}/host/terminal", s.handleHostTerminalWS)
		s.mux.HandleFunc("GET "+prefix+"/{id}/host/firewall", s.handleHostFirewallList)
		s.mux.HandleFunc("POST "+prefix+"/{id}/host/firewall/rules", s.handleHostFirewallAdd)
		s.mux.HandleFunc("DELETE "+prefix+"/{id}/host/firewall/rules", s.handleHostFirewallRemove)
		s.mux.HandleFunc("GET "+prefix+"/{id}/host/ssh-keys", s.handleHostSSHKeysList)
		s.mux.HandleFunc("POST "+prefix+"/{id}/host/ssh-keys", s.handleHostSSHKeyAdd)
		s.mux.HandleFunc("DELETE "+prefix+"/{id}/host/ssh-keys", s.handleHostSSHKeyRemove)
	}

	// Audit #8: owner agent-token rotation / revocation.
	for _, prefix := range []string{"/api/v1/nodes", "/api/v1/vps"} {
		s.mux.HandleFunc("POST "+prefix+"/{id}/agent-token/rotate", s.handleRotateAgentToken)
		s.mux.HandleFunc("POST "+prefix+"/{id}/agent-token/revoke", s.handleRevokeAgentToken)
		// Agent auto-update (owner/team-admin; see agentupdate.go).
		s.mux.HandleFunc("POST "+prefix+"/{id}/agent-update", s.handleNodeAgentUpdate)
	}
	s.mux.HandleFunc("POST /api/v1/admin/nodes/{id}/agent-update", s.handleAdminNodeAgentUpdate)

	// Phase 4: billing + announcements + tickets.
	s.mux.HandleFunc("GET /api/v1/billing", s.handleBilling)
	s.mux.HandleFunc("POST /api/v1/billing/checkout", s.handleCheckout)
	s.mux.HandleFunc("POST /api/v1/billing/cancel", s.handleCancelSubscription)
	s.mux.HandleFunc("POST /api/v1/billing/downgrade", s.handleDowngrade)
	s.mux.HandleFunc("GET /api/v1/billing/invoices", s.handleListInvoices)
	s.mux.HandleFunc("GET /api/v1/billing/invoices/{id}", s.handleGetInvoice)
	s.mux.HandleFunc("POST /api/v1/billing/mock/complete", s.handleMockComplete)
	s.mux.HandleFunc("GET /api/v1/billing/bkash/callback", s.handleBkashCallback)
	s.mux.HandleFunc("GET /api/v1/billing/nagad/callback", s.handleNagadCallback)
	s.mux.HandleFunc("POST /api/v1/webhooks/stripe", s.handleStripeWebhook)
	s.mux.HandleFunc("POST /api/v1/webhooks/lemonsqueezy", s.handleLemonSqueezyWebhook)
	s.mux.HandleFunc("POST /api/v1/webhooks/paddle", s.handlePaddleWebhook)
	s.mux.HandleFunc("GET /api/v1/announcements", s.handleAnnouncements)
	s.mux.HandleFunc("GET /api/v1/tickets", s.handleListTickets)
	s.mux.HandleFunc("POST /api/v1/tickets", s.handleCreateTicket)
	s.mux.HandleFunc("GET /api/v1/tickets/{id}", s.handleGetTicket)
	s.mux.HandleFunc("POST /api/v1/tickets/{id}/replies", s.handleTicketReply)
	s.mux.HandleFunc("POST /api/v1/tickets/{id}/close", s.handleCloseTicket)

	s.mux.HandleFunc("GET /api/v1/admin/overview", s.handleAdminOverview)
	s.mux.HandleFunc("GET /api/v1/admin/users", s.handleAdminUsers)
	s.mux.HandleFunc("GET /api/v1/admin/users/{id}", s.handleAdminUserDetail)
	s.mux.HandleFunc("POST /api/v1/admin/users/{id}/plan", s.handleAdminSetUserPlan)
	s.mux.HandleFunc("POST /api/v1/admin/users/{id}/suspend", s.handleAdminSuspendUser)
	s.mux.HandleFunc("POST /api/v1/admin/users/{id}/unsuspend", s.handleAdminUnsuspendUser)
	s.mux.HandleFunc("POST /api/v1/admin/users/{id}/reset-link", s.handleAdminUserResetLink)
	s.mux.HandleFunc("GET /api/v1/admin/vps", s.handleAdminVPS)
	s.mux.HandleFunc("GET /api/v1/admin/apps", s.handleAdminApps)
	s.mux.HandleFunc("GET /api/v1/admin/plans", s.handleAdminPlans)
	s.mux.HandleFunc("POST /api/v1/admin/plans", s.handleAdminCreatePlan)
	s.mux.HandleFunc("PUT /api/v1/admin/plans/{slug}", s.handleAdminUpdatePlan)
	s.mux.HandleFunc("GET /api/v1/admin/templates", s.handleAdminTemplates)
	s.mux.HandleFunc("POST /api/v1/admin/templates/{slug}/toggle", s.handleAdminToggleTemplate)
	s.mux.HandleFunc("GET /api/v1/admin/invoices", s.handleAdminInvoices)
	s.mux.HandleFunc("POST /api/v1/admin/invoices/{id}/mark-paid", s.handleAdminMarkPaid)
	s.mux.HandleFunc("POST /api/v1/admin/invoices/{id}/void", s.handleAdminVoidInvoice)
	s.mux.HandleFunc("GET /api/v1/admin/payments", s.handleAdminPayments)
	s.mux.HandleFunc("POST /api/v1/admin/payments/{id}/refund", s.handleAdminRefundRecord)
	s.mux.HandleFunc("GET /api/v1/admin/announcements", s.handleAdminAnnouncements)
	s.mux.HandleFunc("POST /api/v1/admin/announcements", s.handleAdminCreateAnnouncement)
	s.mux.HandleFunc("PUT /api/v1/admin/announcements/{id}", s.handleAdminUpdateAnnouncement)
	s.mux.HandleFunc("DELETE /api/v1/admin/announcements/{id}", s.handleAdminDeleteAnnouncement)
	s.mux.HandleFunc("GET /api/v1/admin/tickets", s.handleAdminTickets)
	s.mux.HandleFunc("POST /api/v1/admin/tickets/{id}/replies", s.handleAdminTicketReply)
	s.mux.HandleFunc("POST /api/v1/admin/tickets/{id}/close", s.handleAdminCloseTicket)
	s.mux.HandleFunc("GET /api/v1/admin/audit", s.handleAdminAudit)
	s.mux.HandleFunc("GET /api/v1/admin/settings", s.handleAdminSettings)
	s.mux.HandleFunc("PUT /api/v1/admin/settings", s.handleAdminUpdateSettings)
	s.mux.HandleFunc("GET /api/v1/admin/webhooks", s.handleAdminWebhooks)
	s.mux.HandleFunc("POST /api/v1/admin/test-email", s.handleAdminTestEmail)
	s.mux.HandleFunc("GET /api/v1/admin/smtp", s.handleAdminGetSMTP)
	s.mux.HandleFunc("PUT /api/v1/admin/smtp", s.handleAdminUpdateSMTP)
	s.mux.HandleFunc("DELETE /api/v1/admin/smtp", s.handleAdminDeleteSMTP)
	s.mux.HandleFunc("GET /api/v1/admin/gateways", s.handleAdminGetGateways)
	s.mux.HandleFunc("PUT /api/v1/admin/gateways", s.handleAdminUpdateGateways)
	s.mux.HandleFunc("DELETE /api/v1/admin/gateways", s.handleAdminDeleteGateways)
	s.mux.HandleFunc("POST /api/v1/admin/nodes/{id}/terminal-ticket", s.handleAdminNodeTerminalTicket)
	s.mux.HandleFunc("GET /api/v1/admin/nodes/{id}/host/terminal", s.handleAdminHostTerminalWS)
	s.mux.HandleFunc("POST /api/v1/admin/apps/{id}/power", s.handleAdminAppPower)
	s.mux.HandleFunc("DELETE /api/v1/admin/apps/{id}", s.handleAdminDeleteApp)
	s.mux.HandleFunc("DELETE /api/v1/admin/nodes/{id}", s.handleAdminDeleteNode)
	s.mux.HandleFunc("POST /api/v1/admin/users/{id}/verify-email", s.handleAdminVerifyUserEmail)
	s.mux.HandleFunc("POST /api/v1/admin/users/{id}/role", s.handleAdminSetUserRole)
	s.mux.HandleFunc("POST /api/v1/admin/users/{id}/revoke-sessions", s.handleAdminRevokeUserSessions)
	s.mux.HandleFunc("DELETE /api/v1/admin/users/{id}", s.handleAdminDeleteUser)

	return s
}

// Handler returns the full middleware chain: logging, security headers,
// rate limiting, CORS.
func (s *Server) Handler() http.Handler {
	return s.withLogging(s.withClientCertHeaderGuard(s.withSecurityHeaders(s.withRateLimit(s.withCORS(s.withCSRF(s.mux))))))
}

// --- middleware -----------------------------------------------------------

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Hijack passes through so WebSocket upgrades work behind the logger.
func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("hijacking not supported")
	}
	r.status = http.StatusSwitchingProtocols
	return hj.Hijack()
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *Server) withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		reqID := r.Header.Get("X-Request-Id")
		if reqID == "" || len(reqID) > 64 {
			reqID = auth.NewID()
		}
		w.Header().Set("X-Request-Id", reqID)
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		// Structured key=value access log; never log tokens or bodies.
		s.logger.Printf("method=%s path=%s status=%d duration_ms=%d ip=%s request_id=%s",
			r.Method, r.URL.Path, rec.status, time.Since(start).Milliseconds(), s.clientIP(r), reqID)
	})
}

func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if normalized, ok := normalizeOrigin(origin); origin != "" && ok &&
			containsString(s.allowedBrowserOrigins(), normalized) {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			h.Add("Vary", "Origin")
			h.Add("Vary", "Access-Control-Request-Headers")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// withCSRF is the Origin/Referer check for cookie-authenticated
// mutations (audit #77). SameSite=Lax already keeps the session
// cookie off cross-site POSTs in modern browsers; this is defence in
// depth for same-site-but-cross-origin setups (panel and API on
// sibling subdomains, where Lax still sends the cookie).
//
// Scope: non-GET/HEAD/OPTIONS requests that carry the session cookie
// and no Authorization header (Bearer/API-key/agent callers are not
// ambient-authority and are exempt; gateway webhooks carry no cookie
// and are exempt). When Origin is present it must be allowlisted
// (WEB_ORIGIN / panel origin) or same-host as the API request;
// otherwise Referer is checked the same way. Both absent = a
// non-browser client, allowed (the cookie alone is not proof of a
// browser, and curl-style callers set no Origin).
func (s *Server) withCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead &&
			r.Method != http.MethodOptions && r.Header.Get("Authorization") == "" {
			if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
				if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
					if !s.csrfOriginAllowed(origin, r) {
						writeError(w, http.StatusForbidden, "csrf_forbidden",
							"Cross-origin request refused.")
						return
					}
				} else if referer := strings.TrimSpace(r.Header.Get("Referer")); referer != "" {
					if !s.csrfRefererAllowed(referer, r) {
						writeError(w, http.StatusForbidden, "csrf_forbidden",
							"Cross-origin request refused.")
						return
					}
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) csrfOriginAllowed(origin string, r *http.Request) bool {
	normalized, ok := normalizeOrigin(origin)
	if !ok {
		return false
	}
	if containsString(s.allowedBrowserOrigins(), normalized) {
		return true
	}
	u, err := url.Parse(normalized)
	return err == nil && strings.EqualFold(u.Host, r.Host)
}

func (s *Server) csrfRefererAllowed(referer string, r *http.Request) bool {
	u, err := url.Parse(referer)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	origin := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
	if containsString(s.allowedBrowserOrigins(), origin) {
		return true
	}
	return strings.EqualFold(u.Host, r.Host)
}

// --- helpers --------------------------------------------------------------

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{"code": code, "message": message},
	})
}

// internalError logs the detailed error server-side and returns only
// the generic public message (audit #69: no internal error leakage —
// store/gateway/crypto errors can carry DSNs, hosts and key hints).
func (s *Server) internalError(w http.ResponseWriter, status int, code, message string, err error) {
	s.logger.Printf("%s: %v", code, err)
	writeError(w, status, code, message)
}

// decodeJSON reads a JSON request body (capped at 1 MiB). An empty body is
// treated as {} so handlers with all-optional fields still work.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return true
		}
		writeError(w, http.StatusBadRequest, "invalid_json", "Request body must be valid JSON.")
		return false
	}
	return true
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// sessionToken extracts the user session token from the Authorization
// header first, then the oz_session cookie.
func sessionToken(r *http.Request) string {
	if t := bearerToken(r); t != "" {
		return t
	}
	if c, err := r.Cookie(sessionCookieName); err == nil {
		return c.Value
	}
	return ""
}

// sessionUser resolves the user behind a real login session (Bearer
// token or oz_session cookie) without writing a response. API keys do
// not count as a session (#66 gateway callbacks require the payment
// owner's browser session, not a developer key).
func (s *Server) sessionUser(r *http.Request) (store.User, bool) {
	token := sessionToken(r)
	if token == "" || strings.HasPrefix(token, apiKeyPrefix) {
		return store.User{}, false
	}
	sess, ok := s.store.SessionByTokenHash(auth.HashToken(token))
	if !ok || sess.Revoked || !time.Now().UTC().Before(sess.ExpiresAt) {
		return store.User{}, false
	}
	user, ok := s.store.UserByID(sess.UserID)
	if !ok {
		return store.User{}, false
	}
	return user, true
}

// authenticate resolves the current user or writes a 401 and returns false.
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (store.User, bool) {
	token := sessionToken(r)
	if token == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Authentication required.")
		return store.User{}, false
	}
	if strings.HasPrefix(token, apiKeyPrefix) {
		return s.authenticateAPIKey(w, r, token)
	}
	user, ok := s.sessionUser(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Session is invalid or expired.")
		return store.User{}, false
	}
	return user, true
}

// requireAdmin authenticates and additionally requires the admin role.
func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) (store.User, bool) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return store.User{}, false
	}
	if user.Role != store.RoleAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "Admin access required.")
		return store.User{}, false
	}
	return user, true
}

func (s *Server) audit(actorID, action, detail string) {
	s.store.AddAudit(store.AuditEntry{
		ID:        auth.NewID(),
		ActorID:   actorID,
		Action:    action,
		Detail:    detail,
		CreatedAt: time.Now().UTC(),
	})
}

// issueSession creates a session for user, sets the cookie, and returns the
// plaintext token (only its hash is stored).
func (s *Server) issueSession(w http.ResponseWriter, r *http.Request, user store.User) (string, error) {
	token, err := auth.GenerateToken()
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	if err := s.store.CreateSession(store.Session{
		ID:        auth.NewID(),
		UserID:    user.ID,
		TokenHash: auth.HashToken(token),
		IP:        s.clientIP(r),
		UserAgent: r.UserAgent(),
		CreatedAt: now,
		ExpiresAt: now.Add(s.cfg.SessionTTL),
	}); err != nil {
		return "", err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		// Secure whenever the panel is served over HTTPS (production);
		// plain-http localhost dev keeps working without it.
		Secure:   strings.HasPrefix(s.cfg.PanelPublicURL, "https://") || r.TLS != nil,
		SameSite: http.SameSiteLaxMode,
		Expires:  now.Add(s.cfg.SessionTTL),
		MaxAge:   int(s.cfg.SessionTTL.Seconds()),
	})
	return token, nil
}
