package httpapi

// Audit #79 regressions: leap-day cron, create caps, disable on
// uncomputable cron, subsystem isolation (panic/hang/skip).

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/store"
)

func TestNextCronLeapDay(t *testing.T) {
	cases := []struct{ expr, from, want string }{
		{"0 0 29 2 *", "2027-03-01T00:00:00Z", "2028-02-29T00:00:00Z"},
		{"0 0 29 2 *", "2028-03-01T00:00:00Z", "2032-02-29T00:00:00Z"},
		// Non-leap century: 2096 -> 2104 is an 8-year gap.
		{"0 0 29 2 *", "2096-03-01T00:00:00Z", "2104-02-29T00:00:00Z"},
		{"30 2 29 2 *", "2028-02-29T02:29:00Z", "2028-02-29T02:30:00Z"},
	}
	for _, c := range cases {
		from, _ := time.Parse(time.RFC3339, c.from)
		next, err := nextCron(c.expr, from)
		if err != nil || next.Format(time.RFC3339) != c.want {
			t.Errorf("nextCron(%q, %s) = %s, %v; want %s", c.expr, c.from, next.Format(time.RFC3339), err, c.want)
		}
	}
	if err := validCron("0 0 29 2 *"); err != nil {
		t.Errorf("leap-day cron rejected at create: %v", err)
	}
	if err := validCron("0 0 30 2 *"); err == nil {
		t.Error("Feb 30 cron accepted")
	}
}

func TestCronAndBackupScheduleCaps(t *testing.T) {
	_, st, h := developerServer(t)
	token, userID := registerUser(t, h, "caps@example.com")
	app := store.Server{ID: "app-caps", OwnerID: userID, NodeID: "node-caps", Name: "Caps"}
	if err := st.CreateServer(app); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	next := now.Add(time.Hour)
	for i := 0; i < maxCronJobsPerApp; i++ {
		_ = st.CreateCronJob(store.CronJob{ID: fmt.Sprintf("cj-%d", i),
			ServerID: app.ID, OwnerID: userID, Cron: "0 3 * * *", Action: "restart",
			Active: true, NextRunAt: &next, CreatedAt: now})
	}
	if code, body := doJSON(t, h, "POST", "/api/v1/apps/"+app.ID+"/cron", token,
		map[string]any{"cron": "0 4 * * *", "action": "restart"}); code != http.StatusForbidden {
		t.Fatalf("cron over per-app cap: %d %v, want 403", code, body)
	}
	for i := 0; i < maxBackupSchedulesPerApp; i++ {
		_ = st.CreateBackupSchedule(store.BackupSchedule{ID: fmt.Sprintf("bs-%d", i),
			ServerID: app.ID, OwnerID: userID, Cron: "0 3 * * *", Storage: "local",
			Retention: 3, Active: true, NextRunAt: &next, CreatedAt: now})
	}
	if code, body := doJSON(t, h, "POST", "/api/v1/apps/"+app.ID+"/backup-schedules", token,
		map[string]any{"cron": "0 4 * * *", "storage": "local"}); code != http.StatusForbidden {
		t.Fatalf("backup schedule over per-app cap: %d %v, want 403", code, body)
	}
	// Leap-day schedule creation is accepted.
	app2 := store.Server{ID: "app-leap", OwnerID: userID, NodeID: "node-caps", Name: "Leap"}
	_ = st.CreateServer(app2)
	if code, body := doJSON(t, h, "POST", "/api/v1/apps/"+app2.ID+"/cron", token,
		map[string]any{"cron": "0 0 29 2 *", "action": "restart"}); code != http.StatusCreated {
		t.Fatalf("leap-day cron create: %d %v, want 201", code, body)
	}
}

func TestSchedulerDisablesUncomputableCron(t *testing.T) {
	srv, st, h := developerServer(t)
	_, userID := registerUser(t, h, "disable@example.com")
	now := time.Now().UTC()
	due := now.Add(-time.Minute)
	// Feb 30 never fires: previously nextCron errored, next_run_at
	// stayed due, and the job refired every 30s tick forever.
	_ = st.CreateCronJob(store.CronJob{ID: "cj-bad", ServerID: "app-x", OwnerID: userID,
		Cron: "0 0 30 2 *", Action: "restart", Active: true, NextRunAt: &due, CreatedAt: now})
	_ = st.CreateServer(store.Server{ID: "app-x", OwnerID: userID, NodeID: "n-x"})
	_ = st.CreateBackupSchedule(store.BackupSchedule{ID: "bs-bad", ServerID: "app-x",
		OwnerID: userID, Cron: "0 0 30 2 *", Storage: "local", Retention: 3,
		Active: true, NextRunAt: &due, CreatedAt: now})
	srv.cronTick(now)
	srv.backupScheduleTick(now)
	job := st.ListCronJobsByServer("app-x")[0]
	if job.Active || job.NextRunAt != nil {
		t.Fatalf("bad cron job not disabled: %+v", job)
	}
	sched := st.ListBackupSchedulesByServer("app-x")[0]
	if sched.Active || sched.NextRunAt != nil {
		t.Fatalf("bad backup schedule not disabled: %+v", sched)
	}
	// Second tick: nothing due, no repeat audit.
	srv.cronTick(now.Add(time.Minute))
	disabled := 0
	for _, e := range st.AuditEntries() {
		if e.Action == "cron.disabled" || e.Action == "backup.schedule.disabled" {
			disabled++
		}
	}
	if disabled != 2 {
		t.Fatalf("disable audit entries = %d, want 2", disabled)
	}
	if runs := st.ListCronRuns("cj-bad", 5); len(runs) != 0 {
		t.Fatalf("disabled job ran: %+v", runs)
	}
}

func TestSchedulerSubsystemIsolation(t *testing.T) {
	srv, _, _ := developerServer(t)
	var ran atomic.Int32
	// Panicking subsystem does not crash the process or block others.
	srv.runSubsystem("test-panic", time.Second, func() { panic("boom") })
	srv.runSubsystem("test-ok", time.Second, func() { ran.Add(1) })
	deadline := time.Now().Add(2 * time.Second)
	for ran.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if ran.Load() != 1 {
		t.Fatal("healthy subsystem blocked by panicking one")
	}
	// Skip-if-running: second run of a blocked subsystem is dropped,
	// and it can run again after finishing.
	release := make(chan struct{})
	var starts atomic.Int32
	srv.runSubsystem("test-block", 50*time.Millisecond, func() {
		starts.Add(1)
		<-release
	})
	time.Sleep(20 * time.Millisecond)
	srv.runSubsystem("test-block", 50*time.Millisecond, func() { starts.Add(100) })
	time.Sleep(20 * time.Millisecond)
	if starts.Load() != 1 {
		t.Fatalf("blocked subsystem started %d times, want 1", starts.Load())
	}
	close(release)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		srv.runSubsystem("test-block", time.Second, func() { starts.Add(1) })
		if starts.Load() == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if starts.Load() != 2 {
		t.Fatalf("subsystem did not rerun after finish: %d", starts.Load())
	}
}
