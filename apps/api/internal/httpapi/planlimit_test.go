package httpapi

// Audit issue #3: the plan node limit must be re-checked at agent
// registration, not only when a join token is minted — otherwise a Free
// user mints several tokens at 0 nodes and connects several VPS.

import (
	"net/http"
	"testing"
)

func TestAgentRegisterEnforcesPlanLimitWithoutBurningToken(t *testing.T) {
	s, h := phase5Server(t, nil)
	token := registerPhase5(t, h, "free@example.com") // Free plan: 1 node

	// Mint 3 join tokens while at 0 nodes (all allowed at mint time).
	var joinTokens []string
	for i := 0; i < 3; i++ {
		code, body := doJSON(t, h, "POST", "/api/v1/nodes/join-token", token,
			map[string]any{"name": "vps"})
		if code != http.StatusCreated {
			t.Fatalf("mint token %d: %d %v", i, code, body)
		}
		jt, _ := body["join_token"].(string)
		joinTokens = append(joinTokens, jt)
	}
	register := func(jt string) (int, map[string]any) {
		return doJSON(t, h, "POST", "/api/v1/agent/register", "", map[string]any{
			"join_token": jt, "hostname": "vps", "os": "linux", "arch": "amd64",
			"agent_version": "0.1.0",
			"capacity":      map[string]any{"cpu_cores": 1, "memory_mb": 1024, "disk_mb": 10240},
		})
	}

	if code, body := register(joinTokens[0]); code != http.StatusCreated {
		t.Fatalf("1st register: %d %v", code, body)
	}
	// Second node exceeds the Free limit of 1.
	code, body := register(joinTokens[1])
	if code != http.StatusForbidden {
		t.Fatalf("2nd register over limit: %d %v, want 403", code, body)
	}
	if errObj, _ := body["error"].(map[string]any); errObj["code"] != "plan_limit_exceeded" {
		t.Fatalf("2nd register error: %v, want plan_limit_exceeded", body)
	}
	user, _ := s.store.UserByEmail("free@example.com")
	if got := s.store.CountNodesByOwner(user.ID); got != 1 {
		t.Fatalf("nodes=%d want 1 after rejected registration", got)
	}

	// The rejected token was not burned: after upgrading to Pro the
	// very same token registers successfully.
	if err := s.store.UpdateUserPlan(user.ID, "pro"); err != nil {
		t.Fatal(err)
	}
	if code, body := register(joinTokens[1]); code != http.StatusCreated {
		t.Fatalf("register same token after upgrade: %d %v", code, body)
	}
	if got := s.store.CountNodesByOwner(user.ID); got != 2 {
		t.Fatalf("nodes=%d want 2 after upgrade registration", got)
	}
	// Third token still works under Pro (limit 3), and reuse of a
	// consumed token is still rejected.
	if code, _ := register(joinTokens[2]); code != http.StatusCreated {
		t.Fatalf("3rd register under pro: %d", code)
	}
	if code, _ := register(joinTokens[2]); code != http.StatusUnauthorized {
		t.Fatalf("consumed token reuse: %d want 401", code)
	}
}
