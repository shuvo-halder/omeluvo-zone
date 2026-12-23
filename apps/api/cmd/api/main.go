// Command api runs the Omeluvo Zone panel API. With DATABASE_URL set it
// uses PostgreSQL (migrations+seeds applied at boot); otherwise an
// in-memory store for local dev/tests.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/httpapi"
	"github.com/omeluvo-zone/api/internal/store"
)

func main() {
	logger := log.New(os.Stdout, "omeluvo-zone-api ", log.LstdFlags|log.LUTC)
	cfg := config.Load()
	// Audit #6: in production, placeholder/missing secrets are fatal
	// before anything else starts (no in-memory fallback, no plain:
	// secret obfuscation, no example admin password).
	if err := cfg.ValidateProduction(); err != nil {
		logger.Fatalf("%v", err)
	}
	logger.Printf("app_env=%s secret_encryption=%s", cfg.AppEnv, cfg.EncryptionMode())
	var st store.Store
	if cfg.DatabaseURL != "" {
		pg, err := store.OpenPostgres(cfg.DatabaseURL, logger)
		if err != nil {
			logger.Fatalf("postgres store: %v", err)
		}
		defer pg.Close()
		st = pg
		logger.Printf("store: PostgreSQL (DATABASE_URL set)")
	} else {
		st = store.NewMemoryStore()
		logger.Printf("store: in-memory (DATABASE_URL unset; data resets on restart)")
	}

	if err := seedAdmin(cfg, st, logger); err != nil {
		logger.Fatalf("seed admin: %v", err)
	}

	server := httpapi.New(cfg, st, logger)
	if n := server.MigratePlaintextSecrets(); n > 0 {
		logger.Printf("encrypted %d app(s) with legacy plaintext secrets", n)
	}
	httpServer := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	useTLS := cfg.TLSCertFile != "" && cfg.TLSKeyFile != ""
	// Client CA: explicit API_CLIENT_CA file, else the agent-issuance CA
	// (AGENT_CA_CERT_PEM / AGENT_CA_CERT) so issued certs verify here.
	clientCAPEM := cfg.AgentCACertPEM
	if cfg.ClientCAFile != "" {
		data, err := os.ReadFile(cfg.ClientCAFile)
		if err != nil {
			logger.Fatalf("read API_CLIENT_CA: %v", err)
		}
		clientCAPEM = string(data)
	} else if clientCAPEM == "" && cfg.AgentCACertFile != "" {
		data, err := os.ReadFile(cfg.AgentCACertFile)
		if err != nil {
			logger.Fatalf("read AGENT_CA_CERT: %v", err)
		}
		clientCAPEM = string(data)
	}
	if clientCAPEM != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(clientCAPEM)) {
			logger.Fatalf("client CA: no certificates parsed")
		}
		// VerifyClientCertIfGiven: agents with a cert are verified and
		// bound to their node; token-only agents still work (fallback).
		httpServer.TLSConfig = &tls.Config{
			ClientAuth: tls.VerifyClientCertIfGiven,
			ClientCAs:  pool,
			MinVersion: tls.VersionTLS12,
		}
		logger.Printf("mTLS: client certificates verified when presented")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	server.StartBackground(ctx) // Phase 3 scheduler: backups, cron, alerts

	errCh := make(chan error, 1)
	go func() {
		logger.Printf("listening on :%s tls=%v (web origin %s, panel %s)", cfg.Port, useTLS, cfg.WebOrigin, cfg.PanelPublicURL)
		if useTLS {
			errCh <- httpServer.ListenAndServeTLS(cfg.TLSCertFile, cfg.TLSKeyFile)
		} else {
			errCh <- httpServer.ListenAndServe()
		}
	}()

	select {
	case <-ctx.Done():
		logger.Printf("shutdown signal received, draining connections")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			logger.Fatalf("graceful shutdown failed: %v", err)
		}
		logger.Printf("shutdown complete")
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Fatalf("server error: %v", err)
		}
	}
}

// seedAdmin creates the platform-owner admin account when ADMIN_EMAIL and
// ADMIN_PASSWORD are both set and no such user exists yet. The admin gets
// the Team plan so plan limits never block platform-owner testing.
func seedAdmin(cfg config.Config, st store.Store, logger *log.Logger) error {
	if cfg.AdminEmail == "" || cfg.AdminPassword == "" {
		logger.Printf("ADMIN_EMAIL/ADMIN_PASSWORD not both set; skipping admin seed")
		return nil
	}
	if _, exists := st.UserByEmail(cfg.AdminEmail); exists {
		logger.Printf("admin %s already exists; skipping seed", cfg.AdminEmail)
		return nil
	}
	hash, err := auth.HashPassword(cfg.AdminPassword)
	if err != nil {
		return err
	}
	name := cfg.AdminName
	if name == "" {
		name = strings.SplitN(cfg.AdminEmail, "@", 2)[0]
	}
	now := time.Now().UTC()
	admin := store.User{
		EmailVerifiedAt: &now,
		ID:              auth.NewID(),
		Email:           cfg.AdminEmail,
		Name:            name,
		PasswordHash:    hash,
		Role:            store.RoleAdmin,
		PlanSlug:        "team",
		CreatedAt:       time.Now().UTC(),
	}
	if err := st.CreateUser(admin); err != nil {
		if errors.Is(err, store.ErrEmailTaken) {
			return nil
		}
		return err
	}
	st.AddAudit(store.AuditEntry{
		ID:        auth.NewID(),
		ActorID:   admin.ID,
		Action:    "admin.seeded",
		Detail:    cfg.AdminEmail,
		CreatedAt: time.Now().UTC(),
	})
	logger.Printf("seeded admin account %s", cfg.AdminEmail)
	return nil
}
