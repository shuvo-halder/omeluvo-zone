package store

// Audit #79 regression tests: atomic webhook/cron/backup claims,
// caps, retention prunes, cron output cap (memory store; the
// Postgres side uses the same predicates in conditional UPDATEs).

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestClaimWebhookDeliveryAtomic(t *testing.T) {
	st := NewMemoryStore()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	_ = st.CreateWebhookDelivery(WebhookDelivery{
		ID: "d1", WebhookID: "w1", Status: DeliveryPending,
		NextRetryAt: &now, CreatedAt: now, UpdatedAt: now,
	})
	lease := now.Add(2 * time.Minute)
	// Concurrent claimants: exactly one wins, attempts increments once.
	var wg sync.WaitGroup
	wins := make(chan bool, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok := st.ClaimWebhookDelivery("d1", now, lease)
			wins <- ok
		}()
	}
	wg.Wait()
	close(wins)
	n := 0
	for ok := range wins {
		if ok {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("claim winners = %d, want 1", n)
	}
	d := st.ListWebhookDeliveries("w1", 1)[0]
	if d.Status != DeliveryDelivering || d.Attempts != 1 || !d.NextRetryAt.Equal(lease) {
		t.Fatalf("claimed row: %+v", d)
	}
	// Not reclaimable before lease expiry; reclaimable after.
	if _, ok := st.ClaimWebhookDelivery("d1", now.Add(time.Minute), lease.Add(time.Minute)); ok {
		t.Fatal("claimed before lease expiry")
	}
	claimed, ok := st.ClaimWebhookDelivery("d1", lease.Add(time.Second), lease.Add(2*time.Minute))
	if !ok || claimed.Attempts != 2 {
		t.Fatalf("lease-expired reclaim: %+v %v", claimed, ok)
	}
	// Stale finisher (old lease) cannot overwrite; current lease can.
	stale := claimed
	stale.Status = DeliveryDelivered
	stale.NextRetryAt = nil
	if st.FinishWebhookDelivery(stale, lease) {
		t.Fatal("stale-lease finish accepted")
	}
	if !st.FinishWebhookDelivery(stale, lease.Add(2*time.Minute)) {
		t.Fatal("current-lease finish rejected")
	}
	// Terminal rows are not claimable, future rows are not due.
	if _, ok := st.ClaimWebhookDelivery("d1", lease.Add(time.Hour), lease.Add(2*time.Hour)); ok {
		t.Fatal("delivered row claimed")
	}
	future := now.Add(time.Hour)
	_ = st.CreateWebhookDelivery(WebhookDelivery{
		ID: "d2", WebhookID: "w1", Status: DeliveryRetrying,
		NextRetryAt: &future, CreatedAt: now, UpdatedAt: now,
	})
	if _, ok := st.ClaimWebhookDelivery("d2", now, lease); ok {
		t.Fatal("not-yet-due row claimed")
	}
	// Due list includes expired-lease delivering rows only.
	_ = st.CreateWebhookDelivery(WebhookDelivery{
		ID: "d3", WebhookID: "w1", Status: DeliveryDelivering,
		NextRetryAt: &now, CreatedAt: now, UpdatedAt: now,
	})
	due := st.ListDueWebhookDeliveries(now, 50)
	if len(due) != 1 || due[0].ID != "d3" {
		t.Fatalf("due list: %+v", due)
	}
}

func TestClaimCronAndBackupSkipIfRunning(t *testing.T) {
	st := NewMemoryStore()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	next := now.Add(time.Minute)
	_ = st.CreateCronJob(CronJob{ID: "j1", ServerID: "a1", OwnerID: "u1",
		Active: true, NextRunAt: &now, CreatedAt: now})
	stale := now.Add(-15 * time.Minute)
	if !st.ClaimCronJob("j1", now, next, now, stale) {
		t.Fatal("first cron claim rejected")
	}
	// Second tick with the same expectedNext loses (already advanced).
	if st.ClaimCronJob("j1", now, next, now, stale) {
		t.Fatal("double cron claim")
	}
	// Even at the new due time, skip while running.
	if st.ClaimCronJob("j1", next, next.Add(time.Minute), next, next.Add(-15*time.Minute)) {
		t.Fatal("claimed while running")
	}
	// Finish with wrong claim time is a no-op; right one records
	// last_* without touching next_run_at.
	if st.FinishCronJob("j1", next, "completed", "x") {
		t.Fatal("finish with wrong claimedAt accepted")
	}
	if !st.FinishCronJob("j1", now, "completed", "done") {
		t.Fatal("finish rejected")
	}
	job := st.ListCronJobsByServer("a1")[0]
	if job.LastStatus != "completed" || job.LastOutput != "done" ||
		job.RunningSince != nil || !job.NextRunAt.Equal(next) {
		t.Fatalf("after finish: %+v", job)
	}
	// Crashed run (stale marker) is reclaimable.
	_ = st.CreateCronJob(CronJob{ID: "j2", ServerID: "a1", OwnerID: "u1",
		Active: true, NextRunAt: &now, RunningSince: &stale, CreatedAt: now})
	if !st.ClaimCronJob("j2", now, next, now, stale.Add(time.Second)) {
		t.Fatal("stale running marker not reclaimable")
	}
	// Disable is conditional and one-shot.
	_ = st.CreateCronJob(CronJob{ID: "j3", ServerID: "a1", OwnerID: "u1",
		Active: true, NextRunAt: &now, CreatedAt: now})
	if !st.DisableCronJob("j3", now) || st.DisableCronJob("j3", now) {
		t.Fatal("disable not one-shot conditional")
	}

	_ = st.CreateBackupSchedule(BackupSchedule{ID: "s1", ServerID: "a1",
		OwnerID: "u1", Active: true, NextRunAt: &now, CreatedAt: now})
	if !st.ClaimBackupSchedule("s1", now, next, now, stale) {
		t.Fatal("first backup claim rejected")
	}
	if st.ClaimBackupSchedule("s1", next, next.Add(time.Minute), next, next.Add(-45*time.Minute)) {
		t.Fatal("backup claimed while running")
	}
	if !st.FinishBackupSchedule("s1", now) {
		t.Fatal("backup finish rejected")
	}
	if !st.ClaimBackupSchedule("s1", next, next.Add(time.Minute), next, next.Add(-45*time.Minute)) {
		t.Fatal("backup claim after finish rejected")
	}
}

func TestCreateWithinLimitsCaps(t *testing.T) {
	st := NewMemoryStore()
	now := time.Now().UTC()
	for i := 0; i < 2; i++ {
		err := st.CreateCronJobWithinLimits(CronJob{
			ID: fmt.Sprintf("j%d", i), ServerID: "a1", OwnerID: "u1", CreatedAt: now,
		}, 2, 3)
		if err != nil {
			t.Fatalf("create %d: %v", i, err)
		}
	}
	// Per-app cap.
	if err := st.CreateCronJobWithinLimits(CronJob{
		ID: "jX", ServerID: "a1", OwnerID: "u1", CreatedAt: now,
	}, 2, 3); !errors.Is(err, ErrPlanLimitExceeded) {
		t.Fatalf("per-app cap: %v", err)
	}
	// Per-owner cap across apps.
	_ = st.CreateCronJobWithinLimits(CronJob{
		ID: "jY", ServerID: "a2", OwnerID: "u1", CreatedAt: now,
	}, 2, 3)
	if err := st.CreateCronJobWithinLimits(CronJob{
		ID: "jZ", ServerID: "a3", OwnerID: "u1", CreatedAt: now,
	}, 2, 3); !errors.Is(err, ErrPlanLimitExceeded) {
		t.Fatalf("per-owner cap: %v", err)
	}
	// Other owner unaffected; backup schedules capped the same way.
	if err := st.CreateBackupScheduleWithinLimits(BackupSchedule{
		ID: "s1", ServerID: "a1", OwnerID: "u2", CreatedAt: now,
	}, 1, 1); err != nil {
		t.Fatalf("backup create: %v", err)
	}
	if err := st.CreateBackupScheduleWithinLimits(BackupSchedule{
		ID: "s2", ServerID: "a9", OwnerID: "u2", CreatedAt: now,
	}, 1, 1); !errors.Is(err, ErrPlanLimitExceeded) {
		t.Fatalf("backup per-owner cap: %v", err)
	}
}

func TestRetentionPrunesAndOutputCap(t *testing.T) {
	st := NewMemoryStore()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	old := now.Add(-100 * 24 * time.Hour)
	st.AddAudit(AuditEntry{ID: "a-old", CreatedAt: old})
	st.AddAudit(AuditEntry{ID: "a-new", CreatedAt: now})
	st.PruneAuditEntries(now.Add(-90 * 24 * time.Hour))
	if got := st.AuditEntries(); len(got) != 1 || got[0].ID != "a-new" {
		t.Fatalf("audit prune: %+v", got)
	}
	st.AddAlert(Alert{ID: "al-old", OwnerID: "u1", CreatedAt: old})
	st.AddAlert(Alert{ID: "al-new", OwnerID: "u1", CreatedAt: now})
	st.PruneAlerts(now.Add(-90 * 24 * time.Hour))
	if got := st.ListAlertsByOwner("u1", 10); len(got) != 1 || got[0].ID != "al-new" {
		t.Fatalf("alert prune: %+v", got)
	}
	_ = st.CreateWebhookDelivery(WebhookDelivery{ID: "d-old", WebhookID: "w1",
		Status: DeliveryDelivered, CreatedAt: old, UpdatedAt: old})
	_ = st.CreateWebhookDelivery(WebhookDelivery{ID: "d-pending-old", WebhookID: "w1",
		Status: DeliveryPending, CreatedAt: old, UpdatedAt: old})
	st.PruneWebhookDeliveries(now.Add(-90 * 24 * time.Hour))
	if got := st.ListWebhookDeliveries("w1", 10); len(got) != 1 || got[0].ID != "d-pending-old" {
		t.Fatalf("delivery prune kept wrong rows: %+v", got)
	}
	fin := old
	st.AddCronRun(CronRun{ID: "r-old", JobID: "j1", Status: "completed",
		StartedAt: old, FinishedAt: &fin})
	st.AddCronRun(CronRun{ID: "r-running", JobID: "j1", Status: "running",
		StartedAt: old})
	st.PruneCronRuns(now.Add(-90 * 24 * time.Hour))
	if got := st.ListCronRuns("j1", 10); len(got) != 1 || got[0].ID != "r-running" {
		t.Fatalf("cron run prune: %+v", got)
	}
	// Output cap at the store boundary.
	big := strings.Repeat("x", MaxCronOutputBytes+1000)
	st.AddCronRun(CronRun{ID: "r-big", JobID: "j2", Output: big, StartedAt: now})
	got := st.ListCronRuns("j2", 1)[0].Output
	if len(got) > MaxCronOutputBytes+64 || !strings.HasSuffix(got, "output truncated") {
		t.Fatalf("output not capped: %d bytes", len(got))
	}
	if TruncateCronOutput("short") != "short" {
		t.Fatal("short output modified")
	}
}
