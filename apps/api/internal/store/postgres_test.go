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
	// Audit #7 password-reset store paths on the auth_tokens table
	// (kind=password_reset; no new migration) + session revocation.
	now := time.Now().UTC()
	user := User{
		ID: "00000000-0000-4000-8000-0000000000a1", Email: "pg-reset@example.com",
		Name: "PG Reset", PasswordHash: "old-hash", Role: RoleCustomer,
		PlanSlug: "free", CreatedAt: now,
	}
	if err := st.CreateUser(user); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	for i, hash := range []string{"sess-hash-1", "sess-hash-2"} {
		if err := st.CreateSession(Session{
			ID:     "00000000-0000-4000-8000-0000000000c" + string(rune('1'+i)),
			UserID: user.ID, TokenHash: hash, CreatedAt: now,
			ExpiresAt: now.Add(time.Hour),
		}); err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
	}
	tok := AuthToken{
		ID: "00000000-0000-4000-8000-0000000000b1", UserID: user.ID,
		Kind: "password_reset", TokenHash: "reset-hash",
		ExpiresAt: now.Add(time.Hour), CreatedAt: now,
	}
	if err := st.CreateAuthToken(tok); err != nil {
		t.Fatalf("CreateAuthToken: %v", err)
	}
	if peeked, err := st.PeekAuthToken("password_reset", "reset-hash", now); err != nil || peeked.UserID != user.ID {
		t.Fatalf("PeekAuthToken: %+v, %v", peeked, err)
	}
	if _, err := st.PeekAuthToken("email_verify", "reset-hash", now); err == nil {
		t.Fatal("PeekAuthToken accepted wrong kind")
	}
	if err := st.UpdateUserPassword(user.ID, "new-hash"); err != nil {
		t.Fatalf("UpdateUserPassword: %v", err)
	}
	if got, ok := st.UserByID(user.ID); !ok || got.PasswordHash != "new-hash" {
		t.Fatalf("password hash after update: %+v", got)
	}
	if err := st.RevokeAllSessions(user.ID, "sess-hash-1"); err != nil {
		t.Fatalf("RevokeAllSessions: %v", err)
	}
	if sess, ok := st.SessionByTokenHash("sess-hash-1"); !ok || sess.Revoked {
		t.Fatalf("kept session revoked: %+v", sess)
	}
	if sess, ok := st.SessionByTokenHash("sess-hash-2"); !ok || !sess.Revoked {
		t.Fatalf("other session not revoked: %+v", sess)
	}
	if err := st.InvalidateAuthTokens(user.ID, "password_reset", now); err != nil {
		t.Fatalf("InvalidateAuthTokens: %v", err)
	}
	if _, err := st.ConsumeAuthToken("password_reset", "reset-hash", now); err == nil {
		t.Fatal("invalidated reset token still consumable")
	}

	// Audit #9 (migration 0007): VAT invoice fields, refund tracking,
	// billing-reminder dedupe. Audit #8: node agent-token update.
	inv, err := st.CreateInvoice(Invoice{
		ID: "00000000-0000-4000-8000-0000000000d1", UserID: user.ID,
		PlanSlug: "pro", Description: "Pro plan", AmountMinor: 68885,
		SubtotalMinor: 59900, TaxMinor: 8985, TaxRateBps: 1500,
		Currency: "BDT", Status: "paid", Gateway: "bkash",
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("CreateInvoice VAT: %v", err)
	}
	if got, ok := st.InvoiceByID(inv.ID); !ok || got.SubtotalMinor != 59900 ||
		got.TaxMinor != 8985 || got.TaxRateBps != 1500 || got.AmountMinor != 68885 {
		t.Fatalf("invoice VAT round-trip: %+v", got)
	}
	pay := Payment{
		ID: "00000000-0000-4000-8000-0000000000d2", InvoiceID: inv.ID, UserID: user.ID,
		Gateway: "bkash", Currency: "BDT", AmountMinor: 68885, Status: "paid",
		GatewayTxnID: "PAY1", GatewayPaymentRef: "TRX1",
		IdempotencyKey: "pg-pay-1", CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreatePayment(pay); err != nil {
		t.Fatalf("CreatePayment: %v", err)
	}
	pay.Status = "refunded"
	pay.RefundStatus = "gateway_refunded"
	pay.RefundGatewayRef = "BKR1"
	pay.RefundAmountMinor = 68885
	pay.RefundedAt = &now
	pay.UpdatedAt = now
	if err := st.UpdatePayment(pay); err != nil {
		t.Fatalf("UpdatePayment refund: %v", err)
	}
	if got, ok := st.PaymentByID(pay.ID); !ok || got.GatewayPaymentRef != "TRX1" ||
		got.RefundStatus != "gateway_refunded" || got.RefundGatewayRef != "BKR1" ||
		got.RefundAmountMinor != 68885 || got.RefundedAt == nil {
		t.Fatalf("payment refund round-trip: %+v", got)
	}
	if st.HasBillingReminder("sub1:grace_started:1") {
		t.Fatal("reminder present before record")
	}
	inserted, err := st.RecordBillingReminder(
		"00000000-0000-4000-8000-0000000000d3", "sub1:grace_started:1", user.ID, "grace_started", now)
	if err != nil || !inserted || !st.HasBillingReminder("sub1:grace_started:1") {
		t.Fatalf("RecordBillingReminder: %v %v", inserted, err)
	}
	inserted, err = st.RecordBillingReminder(
		"00000000-0000-4000-8000-0000000000d4", "sub1:grace_started:1", user.ID, "grace_started", now)
	if err != nil || inserted {
		t.Fatalf("duplicate reminder inserted: %v %v", inserted, err)
	}
	node := Node{
		ID: "00000000-0000-4000-8000-0000000000e1", OwnerID: user.ID, Name: "pg-vps",
		Status: NodeStatusOnline, AgentTokenHash: "agent-hash-1", CreatedAt: now,
	}
	if err := st.CreateNode(node); err != nil {
		t.Fatalf("CreateNode: %v", err)
	}
	if err := st.UpdateNodeAgentToken(node.ID, ""); err != nil {
		t.Fatalf("UpdateNodeAgentToken revoke: %v", err)
	}
	if _, ok := st.NodeByAgentTokenHash("agent-hash-1"); ok {
		t.Fatal("revoked agent token still resolves")
	}
	if got, ok := st.NodeByID(node.ID); !ok || got.AgentTokenHash != "" || got.Status != NodeStatusOffline {
		t.Fatalf("revoked node: %+v", got)
	}
	if err := st.UpdateNodeAgentToken(node.ID, "agent-hash-2"); err != nil {
		t.Fatalf("UpdateNodeAgentToken rotate: %v", err)
	}
	if got, ok := st.NodeByAgentTokenHash("agent-hash-2"); !ok || got.ID != node.ID {
		t.Fatalf("rotated agent token lookup: %+v %v", got, ok)
	}

	// Audit #11 (migration 0008): team invite limit + accept round-trip.
	memberUser := User{
		ID: "00000000-0000-4000-8000-0000000000f1", Email: "pg-member@example.com",
		Name: "PG Member", PasswordHash: "hash", Role: RoleCustomer,
		PlanSlug: "free", CreatedAt: now,
	}
	if err := st.CreateUser(memberUser); err != nil {
		t.Fatalf("CreateUser member: %v", err)
	}
	teamInv := TeamInvite{
		ID: "00000000-0000-4000-8000-0000000000f2", OwnerID: user.ID,
		Email: "pg-member@example.com", Role: TeamRoleMember,
		TokenHash: "team-invite-hash", InvitedBy: user.ID,
		ExpiresAt: now.Add(7 * 24 * time.Hour), CreatedAt: now,
	}
	if err := st.CreateTeamInvite(teamInv, 2, now); err != nil {
		t.Fatalf("CreateTeamInvite: %v", err)
	}
	if err := st.CreateTeamInvite(teamInv, 2, now); err != ErrTeamMemberExists {
		t.Fatalf("duplicate invite err = %v", err)
	}
	if ownerID, ok := st.TeamInviteOwner("team-invite-hash"); !ok || ownerID != user.ID {
		t.Fatalf("TeamInviteOwner: %s %v", ownerID, ok)
	}
	member, err := st.AcceptTeamInvite("team-invite-hash", memberUser, 2, now,
		"00000000-0000-4000-8000-0000000000f3")
	if err != nil || member.Role != TeamRoleMember {
		t.Fatalf("AcceptTeamInvite: %+v %v", member, err)
	}
	if _, err := st.AcceptTeamInvite("team-invite-hash", memberUser, 2, now,
		"00000000-0000-4000-8000-0000000000f4"); err == nil {
		t.Fatal("invite reuse accepted")
	}
	if got, ok := st.TeamMemberFor(user.ID, memberUser.ID); !ok || got.Email != "pg-member@example.com" {
		t.Fatalf("TeamMemberFor: %+v %v", got, ok)
	}
	if got := st.ListTeamMembers(user.ID); len(got) != 1 {
		t.Fatalf("ListTeamMembers: %v", got)
	}
	if got := st.TeamMemberships(memberUser.ID); len(got) != 1 {
		t.Fatalf("TeamMemberships: %v", got)
	}
	if _, err := st.UpdateTeamMemberRole(user.ID, member.ID, TeamRoleViewer); err != nil {
		t.Fatalf("UpdateTeamMemberRole: %v", err)
	}
	if err := st.DeleteTeamMember(user.ID, member.ID); err != nil {
		t.Fatalf("DeleteTeamMember: %v", err)
	}

	// Audit #12 (migration 0009): host-tools opt-in round-trip.
	if got, ok := st.NodeByID(node.ID); !ok || got.HostToolsEnabled {
		t.Fatalf("host tools default on: %+v", got)
	}
	if err := st.SetNodeHostTools(node.ID, true); err != nil {
		t.Fatalf("SetNodeHostTools: %v", err)
	}
	if got, ok := st.NodeByID(node.ID); !ok || !got.HostToolsEnabled {
		t.Fatalf("host tools not enabled: %+v", got)
	}

	// Audit #13 (migration 0010): git config, degraded status,
	// deployment records round-trip.
	nodeTpl, _ := st.TemplateBySlug("node-app")
	gitSrv := Server{
		ID: "00000000-0000-4000-8000-0000000000d1", OwnerID: user.ID, NodeID: node.ID,
		TemplateID: nodeTpl.ID,
		Name:       "pg-git-app", TemplateSlug: "node-app", Status: ServerStatusInstalling,
		MemoryMB: 512, Port: 20001, Protocol: "tcp",
		Env: map[string]string{"PORT": "3000"},
		Stack: StackDefinition{Services: []ServiceDef{
			{Name: "node", Image: "oz-git-pg:latest", Main: true, ContainerPort: 3000},
		}},
		GitRepoURL: "https://github.com/example/app.git", GitBranch: "main",
		GitBuildCommand: "npm run build", GitStartCommand: "node index.js", GitPort: 3000,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateServer(gitSrv); err != nil {
		t.Fatalf("CreateServer git: %v", err)
	}
	if got, ok := st.ServerByID(gitSrv.ID); !ok || got.GitRepoURL != gitSrv.GitRepoURL || got.GitPort != 3000 {
		t.Fatalf("git config round-trip: %+v", got)
	}
	if err := st.SetServerStatus(gitSrv.ID, ServerStatusDegraded, "readiness timeout"); err != nil {
		t.Fatalf("SetServerStatus degraded: %v", err)
	}
	if got, _ := st.ServerByID(gitSrv.ID); got.Status != ServerStatusDegraded || got.StatusReason != "readiness timeout" {
		t.Fatalf("degraded round-trip: %+v", got)
	}
	dep := Deployment{ID: "00000000-0000-4000-8000-0000000000d2", ServerID: gitSrv.ID,
		Status: "running", StartedAt: now}
	if err := st.CreateDeployment(dep); err != nil {
		t.Fatalf("CreateDeployment: %v", err)
	}
	finished := now.Add(time.Minute)
	dep.Status, dep.CommitSHA, dep.Log, dep.FinishedAt = "succeeded", "abc123", "build ok", &finished
	if err := st.UpdateDeployment(dep); err != nil {
		t.Fatalf("UpdateDeployment: %v", err)
	}
	if got := st.ListDeployments(gitSrv.ID, 5); len(got) != 1 || got[0].CommitSHA != "abc123" || got[0].Log != "build ok" {
		t.Fatalf("ListDeployments: %+v", got)
	}
	gitSrv.GitBranch = "dev"
	if err := st.UpdateServerGit(gitSrv); err != nil {
		t.Fatalf("UpdateServerGit: %v", err)
	}
	if got, _ := st.ServerByID(gitSrv.ID); got.GitBranch != "dev" {
		t.Fatalf("git branch update: %+v", got)
	}
}

// Audit #69: checksum policy — backfill for pre-checksum databases,
// hard failure on a modified applied migration.
func TestDecideMigrationChecksum(t *testing.T) {
	sum := migrationChecksum([]byte("select 1;"))
	if sum == "" || sum != migrationChecksum([]byte("select 1;")) {
		t.Fatal("checksum not deterministic")
	}
	cases := []struct {
		applied bool
		stored  string
		want    migrationAction
	}{
		{false, "", migrationApply},
		{true, "", migrationBackfillChecksum}, // existing prod DB
		{true, sum, migrationSkip},
		{true, "deadbeef", migrationChecksumMismatch},
	}
	for _, tc := range cases {
		if got := decideMigration(tc.applied, tc.stored, sum); got != tc.want {
			t.Errorf("decideMigration(%v,%q)=%v want %v", tc.applied, tc.stored, got, tc.want)
		}
	}
}

// Audit #69: TOTP step claiming is monotonic (replay rejected).
func TestClaimTOTPStepMemory(t *testing.T) {
	st := NewMemoryStore()
	u := User{ID: "u1", Email: "u@example.com", CreatedAt: time.Now().UTC()}
	if err := st.CreateUser(u); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.ClaimTOTPStep("u1", 100); !ok || err != nil {
		t.Fatalf("first claim: %v %v", ok, err)
	}
	if ok, _ := st.ClaimTOTPStep("u1", 100); ok {
		t.Fatal("replay of same step claimed")
	}
	if ok, _ := st.ClaimTOTPStep("u1", 99); ok {
		t.Fatal("older step claimed")
	}
	if ok, _ := st.ClaimTOTPStep("u1", 101); !ok {
		t.Fatal("newer step rejected")
	}
	if _, err := st.ClaimTOTPStep("missing", 102); err == nil {
		t.Fatal("missing user claim should error")
	}
	// UpdateUserSecurity must not reset the claimed step.
	got, _ := st.UserByID("u1")
	got.TOTPEnabled = true
	if err := st.UpdateUserSecurity(got); err != nil {
		t.Fatal(err)
	}
	if ok, _ := st.ClaimTOTPStep("u1", 101); ok {
		t.Fatal("step reset by UpdateUserSecurity")
	}
}
