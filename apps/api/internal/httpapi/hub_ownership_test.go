package httpapi

import (
	"io"
	"log"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

// #63: an agent must not inject command_result/stream/terminal
// messages for another node's command/session IDs.
func TestHubRejectsForeignAgentMessages(t *testing.T) {
	st := store.NewMemoryStore()
	s := New(config.Config{AppEnv: "test"}, st, log.New(io.Discard, "", 0))
	owner := store.Node{ID: "node-a", OwnerID: "u1"}
	foreign := store.Node{ID: "node-b", OwnerID: "u2"}

	// Pending command owned by node-a.
	ch := make(chan AgentMessage, 1)
	s.hub.pending["cmd-1"] = &pendingRequest{nodeID: owner.ID, ch: ch}
	s.handleAgentMessage(foreign, AgentMessage{Type: "event", Event: "command_result", CommandID: "cmd-1"})
	select {
	case msg := <-ch:
		t.Fatalf("foreign command_result delivered: %+v", msg)
	case <-time.After(50 * time.Millisecond):
	}
	s.handleAgentMessage(owner, AgentMessage{Type: "event", Event: "command_result", CommandID: "cmd-1"})
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("owner command_result not delivered")
	}

	// Backup stream owned by node-a.
	stream := s.hub.OpenStream("cmd-2", owner.ID)
	defer s.hub.CloseStream("cmd-2")
	s.handleAgentMessage(foreign, AgentMessage{Type: "event", Event: "backup_chunk", CommandID: "cmd-2"})
	select {
	case msg := <-stream.ch:
		t.Fatalf("foreign backup_chunk delivered: %+v", msg)
	case <-time.After(50 * time.Millisecond):
	}
}
