package main

import "testing"

// #48: an explicitly presented fresh join token must replace a saved
// (possibly rotated/revoked) credential; the same consumed token
// persisted in agent.env must not re-register on every restart.
func TestShouldRegister(t *testing.T) {
	saved := state{NodeID: "n1", AgentToken: "cred", JoinTokenHash: joinTokenHash("old-token")}
	if shouldRegister(saved, "old-token") {
		t.Fatal("consumed token presented again must use saved credential")
	}
	if shouldRegister(saved, "") {
		t.Fatal("no token must use saved credential")
	}
	if !shouldRegister(saved, "fresh-token") {
		t.Fatal("fresh explicit token must re-register (rotate/revoke recovery)")
	}
	if !shouldRegister(state{}, "any") {
		t.Fatal("no saved state must register")
	}
	// Legacy state without a hash: the presented token is the stale,
	// already-consumed JOIN_TOKEN from agent.env and must be ignored —
	// re-registering with it crash-loops the node (live regression).
	// Explicit re-join clears the state file via the installer instead.
	legacy := state{NodeID: "n1", AgentToken: "cred"}
	if shouldRegister(legacy, "stale-consumed-token") {
		t.Fatal("legacy state must ignore presented token and use saved credential")
	}
	if shouldRegister(legacy, "") {
		t.Fatal("legacy state without token must use saved credential")
	}
	if joinTokenHash("") != "" || joinTokenHash("x") == "x" {
		t.Fatal("hash must be empty for empty and never the token itself")
	}
}
