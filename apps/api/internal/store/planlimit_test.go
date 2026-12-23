package store

// Audit issue #3 (store level): limit check + create must be atomic so
// concurrent registrations / app creates cannot race past plan limits,
// and a limit-rejected join token must not be consumed.

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestRegisterNodeFromJoinTokenLimitAndTokenNotBurned(t *testing.T) {
	st := NewMemoryStore()
	now := time.Now().UTC()
	if err := st.CreateUser(User{ID: "u1", Email: "u1@example.com", PlanSlug: "free", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := st.CreateJoinToken(JoinToken{
			ID: fmt.Sprint(i), OwnerID: "u1", NodeName: "vps",
			TokenHash: fmt.Sprintf("hash-%d", i),
			CreatedAt: now, ExpiresAt: now.Add(time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}
	node := func(id string) Node {
		return Node{ID: id, Status: NodeStatusOnline, AgentTokenHash: "ah-" + id, CreatedAt: now}
	}
	if _, _, err := st.RegisterNodeFromJoinToken("hash-0", now, node("n1")); err != nil {
		t.Fatalf("1st register: %v", err)
	}
	if _, plan, err := st.RegisterNodeFromJoinToken("hash-1", now, node("n2")); !errors.Is(err, ErrPlanLimitExceeded) {
		t.Fatalf("2nd register: err=%v plan=%+v, want ErrPlanLimitExceeded", err, plan)
	}
	if got := st.CountNodesByOwner("u1"); got != 1 {
		t.Fatalf("nodes=%d want 1", got)
	}
	// Token not burned: upgrade, then the same token succeeds.
	if err := st.UpdateUserPlan("u1", "pro"); err != nil {
		t.Fatal(err)
	}
	jt, _, err := st.RegisterNodeFromJoinToken("hash-1", now, node("n2"))
	if err != nil {
		t.Fatalf("register after upgrade with same token: %v", err)
	}
	if jt.OwnerID != "u1" || st.CountNodesByOwner("u1") != 2 {
		t.Fatalf("after upgrade: token=%+v nodes=%d", jt, st.CountNodesByOwner("u1"))
	}
}

func TestCreateServerWithinLimitConcurrent(t *testing.T) {
	st := NewMemoryStore()
	const limit, attempts = 3, 12
	var wg sync.WaitGroup
	results := make(chan error, attempts)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results <- st.CreateServerWithinLimit(Server{
				ID: fmt.Sprintf("srv-%d", i), OwnerID: "u1", NodeID: "n1",
				Name: "app", Status: ServerStatusInstalling,
			}, limit)
		}(i)
	}
	wg.Wait()
	close(results)
	ok, limited := 0, 0
	for err := range results {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrPlanLimitExceeded):
			limited++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if ok != limit || limited != attempts-limit {
		t.Fatalf("ok=%d limited=%d, want %d/%d", ok, limited, limit, attempts-limit)
	}
	if got := st.CountServersByOwner("u1"); got != limit {
		t.Fatalf("servers=%d want %d", got, limit)
	}
}

func TestRegisterNodeConcurrentSameOwner(t *testing.T) {
	st := NewMemoryStore()
	now := time.Now().UTC()
	if err := st.CreateUser(User{ID: "u1", Email: "u1@example.com", PlanSlug: "free", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	const attempts = 8 // Free limit is 1 node.
	for i := 0; i < attempts; i++ {
		_ = st.CreateJoinToken(JoinToken{
			ID: fmt.Sprint(i), OwnerID: "u1", NodeName: "vps",
			TokenHash: fmt.Sprintf("hash-%d", i),
			CreatedAt: now, ExpiresAt: now.Add(time.Hour),
		})
	}
	var wg sync.WaitGroup
	results := make(chan error, attempts)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, err := st.RegisterNodeFromJoinToken(fmt.Sprintf("hash-%d", i), now,
				Node{ID: fmt.Sprintf("n%d", i), Status: NodeStatusOnline, CreatedAt: now})
			results <- err
		}(i)
	}
	wg.Wait()
	close(results)
	ok := 0
	for err := range results {
		if err == nil {
			ok++
		} else if !errors.Is(err, ErrPlanLimitExceeded) {
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if ok != 1 || st.CountNodesByOwner("u1") != 1 {
		t.Fatalf("ok=%d nodes=%d, want exactly 1", ok, st.CountNodesByOwner("u1"))
	}
}
