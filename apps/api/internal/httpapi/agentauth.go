package httpapi

// Agent authentication (audit #8): bearer agent token + optional client
// certificate binding, in three shapes:
//
//   - direct mTLS: the API terminates TLS itself (API_TLS_CERT +
//     API_CLIENT_CA) and the verified peer certificate is on r.TLS.
//   - forwarded mTLS: Caddy terminates TLS in the production compose,
//     verifies the agent certificate against the panel CA
//     (deploy/Caddyfile: tls client_auth verify_if_given) and forwards
//     the verified identity as X-Client-Cert-Subject /
//     X-Client-Cert-Serial. Those headers are honoured ONLY when the
//     immediate peer is in TRUSTED_PROXIES — the same trust rule as
//     X-Forwarded-For (audit #2). From any other peer they are stripped
//     (see withClientCertHeaderGuard) and ignored, so a direct client
//     cannot spoof a certificate identity.
//   - token-only: no certificate presented (no CA configured, or the
//     agent has not been issued one yet). Existing installs keep
//     working; the mode is logged on agent connect so an operator can
//     tell whether mTLS is actually in force.
//
// When a certificate identity IS present it must belong to the node the
// token belongs to: subject CN = node ID (ca.go issues CN/URI = node
// ID) and, when the node has a recorded serial, the serial must match
// it. A mismatch is rejected and audited — a stolen token alone is not
// enough to impersonate a node that has a certificate, and one node's
// certificate cannot be paired with another node's token.
//
// The bearer token remains required in every mode: the certificate is
// a second factor binding the connection to the node, not a
// replacement credential. Owner token rotation/revocation lives here
// too (POST /api/v1/nodes/{id}/agent-token/rotate|revoke).

import (
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

// Forwarded client-certificate identity headers set by Caddy
// (deploy/Caddyfile header_up). Never trust them from untrusted peers.
const (
	headerClientCertSubject = "X-Client-Cert-Subject"
	headerClientCertSerial  = "X-Client-Cert-Serial"
)

// certIdentity is a verified client-certificate identity, from either
// the TLS handshake (direct) or a trusted proxy's forwarded headers.
type certIdentity struct {
	nodeID string // subject CN ("" when only a serial was forwarded)
	serial string // as presented (hex direct; decimal or hex forwarded)
	source string // "direct" | "forwarded"
}

// present reports whether any identity was presented.
func (c certIdentity) present() bool { return c.nodeID != "" || c.serial != "" }

// requestCertIdentity extracts the client-certificate identity for r.
// Forwarded headers count only from a trusted proxy peer; from anyone
// else they are ignored (and stripped earlier by middleware).
func (s *Server) requestCertIdentity(r *http.Request) certIdentity {
	if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
		cert := r.TLS.PeerCertificates[0]
		return certIdentity{
			nodeID: peerCertNodeID(r),
			serial: cert.SerialNumber.Text(16),
			source: "direct",
		}
	}
	peer, ok := peerIP(r)
	if !ok || !s.isTrustedProxy(peer) {
		return certIdentity{}
	}
	subject := strings.TrimSpace(r.Header.Get(headerClientCertSubject))
	serial := strings.TrimSpace(r.Header.Get(headerClientCertSerial))
	if subject == "" && serial == "" {
		return certIdentity{}
	}
	return certIdentity{nodeID: cnFromSubject(subject), serial: serial, source: "forwarded"}
}

// cnFromSubject extracts the CN from a certificate subject as forwarded
// by Caddy ({http.request.tls.client.subject}, e.g.
// "CN=<node-id>,O=Omeluvo Zone agent" — RDN order may vary). A bare
// value with no RDN syntax is taken as the CN itself.
func cnFromSubject(subject string) string {
	if subject == "" {
		return ""
	}
	if !strings.Contains(subject, "=") {
		return subject
	}
	for _, part := range strings.Split(subject, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) == 2 && strings.EqualFold(strings.TrimSpace(kv[0]), "CN") {
			return strings.TrimSpace(kv[1])
		}
	}
	return ""
}

// serialMatches compares a presented serial against the recorded one
// (hex, from ca.go issue) numerically, so a decimal serial forwarded
// by Caddy and a hex serial from a direct handshake both match.
// Unparseable input never matches.
func serialMatches(presented, recorded string) bool {
	recordedInt, ok := new(big.Int).SetString(strings.TrimSpace(recorded), 16)
	if !ok {
		return false
	}
	p := strings.TrimSpace(presented)
	for _, base := range []int{10, 16} {
		if v, ok := new(big.Int).SetString(p, base); ok && v.Cmp(recordedInt) == 0 {
			return true
		}
	}
	return false
}

// authenticateAgent resolves the agent bearer token and enforces the
// certificate-to-node binding when a certificate identity is present.
// It writes the 401 itself. The returned mode is "mtls-direct",
// "mtls-forwarded" or "token-only" (for connect logging).
func (s *Server) authenticateAgent(w http.ResponseWriter, r *http.Request) (store.Node, string, bool) {
	node, mode, _, _, ok := s.authenticateAgentFull(w, r)
	return node, mode, ok
}

// authenticateAgentFull additionally returns the credential hash and
// certificate identity that were verified, so the WebSocket handler
// can revalidate them at registration time (#78 token-rotation race).
func (s *Server) authenticateAgentFull(w http.ResponseWriter, r *http.Request) (store.Node, string, string, certIdentity, bool) {
	return s.authenticateAgentModeFull(w, r, false)
}

// agentStillAuthorized re-checks, at hub registration, that the
// credential verified moments earlier is still the node's current
// one: same token hash still resolves to the same node, the
// recorded certificate serial has not changed, and a presented
// identity still matches. Callers hold hub.mu (see handleAgentWS).
func (s *Server) agentStillAuthorized(tokenHash string, node store.Node, identity certIdentity) bool {
	current, ok := s.store.NodeByAgentTokenHash(tokenHash)
	if !ok || current.ID != node.ID {
		return false
	}
	if current.CertSerial != node.CertSerial {
		return false
	}
	if identity.present() {
		if identity.nodeID != "" && identity.nodeID != current.ID {
			return false
		}
		if identity.serial != "" && current.CertSerial != "" &&
			!serialMatches(identity.serial, current.CertSerial) {
			return false
		}
	} else if current.CertSerial != "" {
		return false // cert issued since auth: token-only no longer enough
	}
	return true
}

// authenticateAgentMode: certRotate allows the token-only recovery
// grace for an expired/expiring cert (see authenticateAgent docs).
func (s *Server) authenticateAgentMode(w http.ResponseWriter, r *http.Request, certRotate bool) (store.Node, string, bool) {
	node, mode, _, _, ok := s.authenticateAgentModeFull(w, r, certRotate)
	return node, mode, ok
}

func (s *Server) authenticateAgentModeFull(w http.ResponseWriter, r *http.Request, certRotate bool) (store.Node, string, string, certIdentity, bool) {
	token := bearerToken(r)
	if token == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Agent token required.")
		return store.Node{}, "", "", certIdentity{}, false
	}
	tokenHash := auth.HashToken(token)
	node, ok := s.store.NodeByAgentTokenHash(tokenHash)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Agent token is invalid.")
		return store.Node{}, "", "", certIdentity{}, false
	}
	identity := s.requestCertIdentity(r)
	if !identity.present() {
		if node.CertSerial != "" {
			expired := node.CertExpiresAt != nil && time.Until(*node.CertExpiresAt) < 30*24*time.Hour
			if !(certRotate && expired) {
				s.audit(node.OwnerID, "agent.cert_required", node.ID+" token-only rejected (cert issued)")
				writeError(w, http.StatusUnauthorized, "unauthorized",
					"This node has an mTLS certificate; token-only agent auth is not accepted. Re-join the VPS or rotate the certificate.")
				return store.Node{}, "", "", certIdentity{}, false
			}
		}
		return node, "token-only", tokenHash, identity, true
	}
	mismatch := ""
	switch {
	case identity.nodeID != "" && identity.nodeID != node.ID:
		mismatch = "cert node " + identity.nodeID
	case identity.serial != "" && node.CertSerial != "" &&
		!serialMatches(identity.serial, node.CertSerial):
		mismatch = "cert serial mismatch"
	}
	if mismatch != "" {
		s.audit(node.OwnerID, "agent.cert_mismatch", node.ID+" "+mismatch+" via "+identity.source)
		writeError(w, http.StatusUnauthorized, "unauthorized", "Agent certificate does not match this node.")
		return store.Node{}, "", "", certIdentity{}, false
	}
	return node, "mtls-" + identity.source, tokenHash, identity, true
}

// withClientCertHeaderGuard strips forwarded client-certificate
// identity headers unless the immediate peer is a trusted proxy, so
// no downstream handler can accidentally believe a spoofed identity.
// (requestCertIdentity re-checks the peer; this is defence in depth.)
func (s *Server) withClientCertHeaderGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if peer, ok := peerIP(r); !ok || !s.isTrustedProxy(peer) {
			r.Header.Del(headerClientCertSubject)
			r.Header.Del(headerClientCertSerial)
		}
		next.ServeHTTP(w, r)
	})
}

// --- owner agent-token rotation / revocation ------------------------------

// ownedNode resolves {id} for the authenticated OWNER only (agent-token
// rotate/revoke stay owner-only even for team admins, audit #11).
// Another owner's node — including a team member's view of it — is a
// 404, not a 403, so node IDs cannot be probed.
func (s *Server) ownedNode(w http.ResponseWriter, r *http.Request) (store.User, store.Node, bool) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return store.User{}, store.Node{}, false
	}
	node, found := s.store.NodeByID(r.PathValue("id"))
	if !found || node.OwnerID != user.ID {
		writeError(w, http.StatusNotFound, "not_found", "VPS not found.")
		return store.User{}, store.Node{}, false
	}
	return user, node, true
}

// handleRotateAgentToken issues a fresh agent token for the owner's
// node. The old token stops working immediately and any live agent
// connection is dropped; the new token is shown exactly once. The
// agent must be updated with it (state file agent_token, then restart
// zone-agent) — or the VPS re-joined with a fresh join token. Rotating
// a revoked node is also how it is un-revoked without re-joining.
func (s *Server) handleRotateAgentToken(w http.ResponseWriter, r *http.Request) {
	user, node, ok := s.ownedNode(w, r)
	if !ok {
		return
	}
	token, err := auth.GenerateToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not rotate agent token.")
		return
	}
	if err := s.store.UpdateNodeAgentToken(node.ID, auth.HashToken(token)); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not rotate agent token.")
		return
	}
	disconnected := s.hub.DisconnectAgent(node.ID)
	s.audit(user.ID, "agent.token_rotated", node.ID+" "+node.Name+" ip="+s.clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"node_id":      node.ID,
		"agent_token":  token,
		"disconnected": disconnected,
		"instructions": "Shown once. The old token is already invalid. Put this token in the agent state file (/var/lib/omeluvo-zone/agent.json, field agent_token) and restart the agent (systemctl restart zone-agent), or re-join the VPS with a fresh join token.",
	})
}

// handleRevokeAgentToken revokes the node's agent token: the live
// connection is dropped and no agent credential authenticates for this
// node until the owner rotates (new token) or re-joins the VPS.
func (s *Server) handleRevokeAgentToken(w http.ResponseWriter, r *http.Request) {
	user, node, ok := s.ownedNode(w, r)
	if !ok {
		return
	}
	if err := s.store.UpdateNodeAgentToken(node.ID, ""); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not revoke agent token.")
		return
	}
	disconnected := s.hub.DisconnectAgent(node.ID)
	s.audit(user.ID, "agent.token_revoked", node.ID+" "+node.Name+" ip="+s.clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"node_id":      node.ID,
		"revoked":      true,
		"disconnected": disconnected,
		"instructions": "The agent is disconnected and its token no longer works. Rotate the token to issue a new one, or re-join the VPS with a fresh join token.",
	})
}
