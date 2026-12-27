package store

import (
	"errors"
	"testing"
	"time"
)

func TestSeedPlans(t *testing.T) {
	st := NewMemoryStore()
	plans := st.Plans()
	if len(plans) != 3 {
		t.Fatalf("expected 3 plans, got %d", len(plans))
	}
	free, ok := st.PlanBySlug("free")
	if !ok || free.NodeLimit != 1 || free.ServerLimit != 3 || free.PriceUSDCents != 0 {
		t.Fatalf("unexpected free plan: %+v", free)
	}
	pro, ok := st.PlanBySlug("pro")
	if !ok || pro.NodeLimit != 3 || pro.PriceUSDCents != 499 || pro.PriceBDTPaisa != 59900 {
		t.Fatalf("unexpected pro plan: %+v", pro)
	}
	team, ok := st.PlanBySlug("team")
	if !ok || team.NodeLimit != 10 || team.PriceUSDCents != 1299 {
		t.Fatalf("unexpected team plan: %+v", team)
	}
}

func TestCreateUserDuplicateEmail(t *testing.T) {
	st := NewMemoryStore()
	u := User{ID: "1", Email: "a@example.com", Role: RoleCustomer, PlanSlug: "free"}
	if err := st.CreateUser(u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	u.ID = "2"
	if err := st.CreateUser(u); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("expected ErrEmailTaken, got %v", err)
	}
}

func TestJoinTokenSingleUseAndExpiry(t *testing.T) {
	st := NewMemoryStore()
	now := time.Now().UTC()

	_ = st.CreateJoinToken(JoinToken{
		ID: "t1", OwnerID: "u1", NodeName: "vps-1", TokenHash: "hash-1",
		CreatedAt: now, ExpiresAt: now.Add(30 * time.Minute),
	})
	got, err := st.ConsumeJoinToken("hash-1", now)
	if err != nil {
		t.Fatalf("first consume: %v", err)
	}
	if got.OwnerID != "u1" || got.NodeName != "vps-1" || got.UsedAt == nil {
		t.Fatalf("unexpected consumed token: %+v", got)
	}
	if _, err := st.ConsumeJoinToken("hash-1", now); !errors.Is(err, ErrInvalidJoinToken) {
		t.Fatalf("second consume should fail with ErrInvalidJoinToken, got %v", err)
	}

	_ = st.CreateJoinToken(JoinToken{
		ID: "t2", OwnerID: "u1", NodeName: "vps-2", TokenHash: "hash-2",
		CreatedAt: now.Add(-time.Hour), ExpiresAt: now.Add(-time.Minute),
	})
	if _, err := st.ConsumeJoinToken("hash-2", now); !errors.Is(err, ErrInvalidJoinToken) {
		t.Fatalf("expired token should fail, got %v", err)
	}
	if _, err := st.ConsumeJoinToken("nope", now); !errors.Is(err, ErrInvalidJoinToken) {
		t.Fatalf("unknown token should fail, got %v", err)
	}
}

func TestSessionRevokeAndNodeHeartbeat(t *testing.T) {
	st := NewMemoryStore()
	now := time.Now().UTC()
	_ = st.CreateSession(Session{ID: "s1", UserID: "u1", TokenHash: "sh", ExpiresAt: now.Add(time.Hour)})
	if err := st.RevokeSessionByTokenHash("sh"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	sess, ok := st.SessionByTokenHash("sh")
	if !ok || !sess.Revoked {
		t.Fatalf("session should be revoked: %+v", sess)
	}

	_ = st.CreateNode(Node{ID: "n1", OwnerID: "u1", Name: "vps", Status: NodeStatusOffline, AgentTokenHash: "ah"})
	if err := st.UpdateNodeHeartbeat("n1", "0.1.0", Capacity{CPUCores: 4, MemoryMB: 8192, DiskMB: 102400}, now); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	node, ok := st.NodeByAgentTokenHash("ah")
	if !ok || node.Status != NodeStatusOnline || node.Capacity.CPUCores != 4 || node.LastHeartbeatAt == nil {
		t.Fatalf("unexpected node after heartbeat: %+v", node)
	}
	if st.CountNodesByOwner("u1") != 1 {
		t.Fatal("node count mismatch")
	}
}

// #70: hello/heartbeat OS refresh replaces bare "linux"; empty fields
// keep stored values.
func TestUpdateNodeOS(t *testing.T) {
	st := NewMemoryStore()
	_ = st.CreateNode(Node{ID: "n1", OwnerID: "u1", Name: "vps", OS: "linux", Arch: "amd64", AgentTokenHash: "ah"})
	if err := st.UpdateNodeOS("n1", "vps-1", "Ubuntu 24.04", "amd64"); err != nil {
		t.Fatal(err)
	}
	node, _ := st.NodeByAgentTokenHash("ah")
	if node.OS != "Ubuntu 24.04" || node.Hostname != "vps-1" || node.Arch != "amd64" {
		t.Fatalf("node after OS update: %+v", node)
	}
	if err := st.UpdateNodeOS("n1", "", "", ""); err != nil {
		t.Fatal(err)
	}
	node, _ = st.NodeByAgentTokenHash("ah")
	if node.OS != "Ubuntu 24.04" {
		t.Fatalf("empty OS update erased stored value: %+v", node)
	}
	if err := st.UpdateNodeOS("missing", "h", "Ubuntu 24.04", "amd64"); err == nil {
		t.Fatal("missing node must error")
	}
}
