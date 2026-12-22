package httpapi

// Phase 5 agent mTLS: the panel runs a small private CA (configured via
// AGENT_CA_CERT_PEM / AGENT_CA_KEY_PEM or the *_FILE variants). At agent
// registration the panel issues a client certificate bound to the node
// ID; the agent presents it on the WSS channel and rotates it before
// expiry via POST /api/v1/agent/cert/rotate. The bearer agent token
// remains required — the certificate is a second factor binding the
// connection to the node, and token-only agents keep working when no CA
// is configured (documented fallback).

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/config"
)

const agentCertLifetime = 365 * 24 * time.Hour

type agentCA struct {
	cert    *x509.Certificate
	key     *ecdsa.PrivateKey
	certPEM string
}

// loadAgentCA parses the configured panel CA. Returns nil when no CA is
// configured (mTLS issuance disabled, token auth only).
func loadAgentCA(cfg config.Config) (*agentCA, error) {
	certPEM := cfg.AgentCACertPEM
	keyPEM := cfg.AgentCAKeyPEM
	if certPEM == "" && cfg.AgentCACertFile != "" {
		data, err := os.ReadFile(cfg.AgentCACertFile)
		if err != nil {
			return nil, fmt.Errorf("read AGENT_CA_CERT file: %w", err)
		}
		certPEM = string(data)
	}
	if keyPEM == "" && cfg.AgentCAKeyFile != "" {
		data, err := os.ReadFile(cfg.AgentCAKeyFile)
		if err != nil {
			return nil, fmt.Errorf("read AGENT_CA_KEY file: %w", err)
		}
		keyPEM = string(data)
	}
	if certPEM == "" && keyPEM == "" {
		return nil, nil
	}
	if certPEM == "" || keyPEM == "" {
		return nil, fmt.Errorf("AGENT_CA_CERT and AGENT_CA_KEY must both be set")
	}
	certBlock, _ := pem.Decode([]byte(certPEM))
	if certBlock == nil {
		return nil, fmt.Errorf("AGENT_CA_CERT: no PEM block found")
	}
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return nil, fmt.Errorf("AGENT_CA_CERT: %w", err)
	}
	if !cert.IsCA {
		return nil, fmt.Errorf("AGENT_CA_CERT: certificate is not a CA")
	}
	keyBlock, _ := pem.Decode([]byte(keyPEM))
	if keyBlock == nil {
		return nil, fmt.Errorf("AGENT_CA_KEY: no PEM block found")
	}
	keyAny, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	if err != nil {
		// Try EC SEC1 form.
		ecKey, ecErr := x509.ParseECPrivateKey(keyBlock.Bytes)
		if ecErr != nil {
			return nil, fmt.Errorf("AGENT_CA_KEY: %w", err)
		}
		keyAny = ecKey
	}
	key, ok := keyAny.(*ecdsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("AGENT_CA_KEY: only ECDSA keys are supported")
	}
	return &agentCA{cert: cert, key: key, certPEM: certPEM}, nil
}

type issuedCert struct {
	CertPEM   string    `json:"cert_pem"`
	KeyPEM    string    `json:"key_pem"`
	CAPEM     string    `json:"ca_pem"`
	Serial    string    `json:"serial"`
	ExpiresAt time.Time `json:"expires_at"`
}

// issue creates a client certificate for nodeID (CN + URI SAN).
func (ca *agentCA) issue(nodeID string, now time.Time) (issuedCert, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return issuedCert{}, err
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return issuedCert{}, err
	}
	expires := now.Add(agentCertLifetime)
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: nodeID, Organization: []string{"Omeluvo Zone agent"}},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     expires,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		URIs:         []*url.URL{{Scheme: "omeluvo", Host: "node", Path: "/" + nodeID}},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		return issuedCert{}, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return issuedCert{}, err
	}
	return issuedCert{
		CertPEM:   string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		KeyPEM:    string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})),
		CAPEM:     ca.certPEM,
		Serial:    serial.Text(16),
		ExpiresAt: expires,
	}, nil
}

// issueAgentCert issues + records a certificate when a CA is configured.
// Returns nil (no error) when mTLS issuance is disabled.
func (s *Server) issueAgentCert(nodeID string) *issuedCert {
	if s.ca == nil {
		return nil
	}
	issued, err := s.ca.issue(nodeID, time.Now().UTC())
	if err != nil {
		s.logger.Printf("issue agent cert node=%s: %v", nodeID, err)
		return nil
	}
	if err := s.store.UpdateNodeCert(nodeID, issued.Serial, issued.ExpiresAt); err != nil {
		s.logger.Printf("record agent cert node=%s: %v", nodeID, err)
	}
	return &issued
}

// handleAgentCertRotate re-issues the caller's client certificate.
// Authenticated by the agent bearer token, like heartbeat.
func (s *Server) handleAgentCertRotate(w http.ResponseWriter, r *http.Request) {
	token := bearerToken(r)
	node, ok := s.store.NodeByAgentTokenHash(auth.HashToken(token))
	if token == "" || !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Agent token is invalid.")
		return
	}
	if s.ca == nil {
		writeError(w, http.StatusServiceUnavailable, "mtls_not_configured",
			"Agent mTLS is not configured on this panel; token auth only.")
		return
	}
	issued := s.issueAgentCert(node.ID)
	if issued == nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not issue certificate.")
		return
	}
	s.audit(node.OwnerID, "agent.cert_rotated", node.ID)
	writeJSON(w, http.StatusOK, map[string]any{"mtls": issued})
}

// peerCertNodeID returns the node ID from a verified client certificate,
// or "" when none was presented. The TLS layer (VerifyClientCertIfGiven
// with the agent CA) has already validated the chain.
func peerCertNodeID(r *http.Request) string {
	if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		return ""
	}
	cert := r.TLS.PeerCertificates[0]
	for _, uri := range cert.URIs {
		if uri.Scheme == "omeluvo" && uri.Host == "node" {
			return strings.TrimPrefix(uri.Path, "/")
		}
	}
	return cert.Subject.CommonName
}
