// Command api runs the Omeluvo Zone panel API (Phase 0, in-memory store).
package main

import (
	"context"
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
	st := store.NewMemoryStore()

	if err := seedAdmin(cfg, st, logger); err != nil {
		logger.Fatalf("seed admin: %v", err)
	}

	server := httpapi.New(cfg, st, logger)
	httpServer := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Printf("listening on :%s (web origin %s, panel %s)", cfg.Port, cfg.WebOrigin, cfg.PanelPublicURL)
		errCh <- httpServer.ListenAndServe()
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
	admin := store.User{
		ID:           auth.NewID(),
		Email:        cfg.AdminEmail,
		Name:         strings.SplitN(cfg.AdminEmail, "@", 2)[0],
		PasswordHash: hash,
		Role:         store.RoleAdmin,
		PlanSlug:     "team",
		CreatedAt:    time.Now().UTC(),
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
