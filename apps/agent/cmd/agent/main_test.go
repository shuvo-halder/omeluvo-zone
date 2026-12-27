package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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

// #70: after registration the consumed join token is scrubbed from
// agent.env; a different (fresh) token there is never erased.
func TestScrubJoinTokenFromEnvFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.env")
	t.Setenv("OZ_AGENT_ENV", path)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	_ = os.WriteFile(path, []byte("PANEL_URL=https://zone.example.com\nJOIN_TOKEN=consumed-123\n"), 0o600)
	scrubJoinTokenFromEnvFile(logger, "consumed-123")
	body, _ := os.ReadFile(path)
	if strings.Contains(string(body), "consumed-123") ||
		!strings.Contains(string(body), "JOIN_TOKEN=\n") ||
		!strings.Contains(string(body), "PANEL_URL=https://zone.example.com") {
		t.Fatalf("env after scrub: %q", body)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("env mode after scrub: %v %v", info, err)
	}

	// Fresh token in the file + different consumed token: untouched.
	_ = os.WriteFile(path, []byte("JOIN_TOKEN=fresh-456\n"), 0o600)
	scrubJoinTokenFromEnvFile(logger, "consumed-123")
	body, _ = os.ReadFile(path)
	if !strings.Contains(string(body), "JOIN_TOKEN=fresh-456") {
		t.Fatalf("fresh token erased: %q", body)
	}
	// Missing file / empty token: no-op, no panic.
	scrubJoinTokenFromEnvFile(logger, "")
	t.Setenv("OZ_AGENT_ENV", filepath.Join(dir, "nope", "agent.env"))
	scrubJoinTokenFromEnvFile(logger, "consumed-123")
}
