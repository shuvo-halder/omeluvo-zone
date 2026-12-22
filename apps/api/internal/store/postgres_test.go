package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Embedded migration copies must stay byte-identical to db/migrations.
func TestEmbeddedMigrationsMatchRepo(t *testing.T) {
	repoDir := filepath.Join("..", "..", "..", "..", "db", "migrations")
	if _, err := os.Stat(repoDir); err != nil {
		t.Skipf("repo migrations not present: %v", err)
	}
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) < 2 {
		t.Fatalf("expected at least 2 embedded migrations, got %d", len(entries))
	}
	for _, e := range entries {
		embedded, err := migrationsFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		onDisk, err := os.ReadFile(filepath.Join(repoDir, e.Name()))
		if err != nil {
			t.Fatalf("%s missing in db/migrations: %v", e.Name(), err)
		}
		if !bytes.Equal(embedded, onDisk) {
			t.Fatalf("%s embedded copy differs from db/migrations copy", e.Name())
		}
	}
}

// Live Postgres round-trip; runs only when TEST_DATABASE_URL is set.
func TestPostgresStoreLive(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	st, err := OpenPostgres(url, nil)
	if err != nil {
		t.Fatalf("OpenPostgres: %v", err)
	}
	defer st.Close()
	// Idempotent second open (migrations+seeds re-run).
	st2, err := OpenPostgres(url, nil)
	if err != nil {
		t.Fatalf("second OpenPostgres: %v", err)
	}
	st2.Close()

	if plans := st.Plans(); len(plans) != 3 {
		t.Fatalf("plans=%d want 3", len(plans))
	}
	if catalog := st.ListTemplates(); len(catalog) != 10 {
		t.Fatalf("catalog=%d want 10", len(catalog))
	}
	wp, ok := st.TemplateBySlug("wordpress")
	if !ok || len(wp.Stack.Services) != 2 || len(wp.GeneratedSecretKeys()) != 2 {
		t.Fatalf("wordpress catalog entry wrong: %+v", wp)
	}
	if mc, ok := st.TemplateBySlug("minecraft-java"); !ok || mc.Active {
		t.Fatalf("minecraft must be inactive after 0003: %+v %v", mc, ok)
	}
	// Phase 3 (0004): plan backup limits seeded.
	free, ok := st.PlanBySlug("free")
	if !ok || free.BackupLimit != 3 {
		t.Fatalf("free backup_limit=%d want 3", free.BackupLimit)
	}
	// Phase 3 tables round-trip (metrics + alerts need only a user/node FK
	// chain, so exercise the empty-list paths + prune).
	st.PruneMetrics(time.Now().UTC())
	if got := st.ListMetrics("00000000-0000-4000-8000-000000000099", "", time.Now().Add(-time.Hour), 10); len(got) != 0 {
		t.Fatalf("metrics for unknown node: %v", got)
	}
	if _, found := st.LastAlertAt("00000000-0000-4000-8000-000000000099", "test", "", ""); found {
		t.Fatal("unexpected alert")
	}
}
