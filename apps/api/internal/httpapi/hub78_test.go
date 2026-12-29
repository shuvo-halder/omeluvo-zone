package httpapi

// Audit #78 regression tests: hub broadcast leak, rate limit/field
// caps, token-rotation revalidation, minimal spec, telegram redaction.

import (
	"encoding/json"
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

func hub78Server(t *testing.T) (*Server, *store.MemoryStore, store.Node, store.Server) {
	t.Helper()
	st := store.NewMemoryStore()
	s := New(config.Config{AppEnv: "test"}, st, log.New(io.Discard, "", 0))
	node := store.Node{ID: "node-78", OwnerID: "u1", AgentTokenHash: auth.HashToken("tok-old")}
	if err := st.CreateNode(node); err != nil {
		t.Fatal(err)
	}
	srv := store.Server{ID: "app-78", OwnerID: "u1", NodeID: node.ID, Name: "App",
		Status: store.ServerStatusOnline,
		Env:    map[string]string{"API_KEY": "sekrit"},
		Stack: store.StackDefinition{Services: []store.ServiceDef{{
			Name: "main", Image: "nginx", Main: true, ContainerPort: 80,
			Env:     map[string]string{"DB_PASSWORD": "${SECRET:db}"},
			Command: []string{"run", "--secret"},
			Volumes: []store.VolumeDef{{Name: "data", Mount: "/data"}},
		}}},
		Secrets: map[string]string{"db": "dbpass"},
	}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	return s, st, node, srv
}

// captureSub returns a consoleSub whose queue can be inspected
// without a live WebSocket writer.
func captureSub() *consoleSub {
	sub := &consoleSub{}
	sub.startOnce.Do(func() {
		sub.queue = make(chan AgentMessage, 64)
		sub.done = make(chan struct{})
	})
	return sub
}

func drainSub(sub *consoleSub) []AgentMessage {
	var out []AgentMessage
	for {
		select {
		case msg := <-sub.queue:
			out = append(out, msg)
		default:
			return out
		}
	}
}

func TestHub78UnmatchedStreamAndResultNotBroadcast(t *testing.T) {
	s, _, node, srv := hub78Server(t)
	sub := captureSub()
	s.hub.subs[srv.ID] = map[*consoleSub]bool{sub: true}

	// Unmatched backup_chunk (stream closed/never existed): dropped.
	s.handleAgentMessage(node, AgentMessage{Type: "event", Event: "backup_chunk",
		ServerID: srv.ID, CommandID: "gone", DataB64: "U0VDUkVU"})
	// Unmatched backup_download_start: dropped.
	s.handleAgentMessage(node, AgentMessage{Type: "event", Event: "backup_download_start",
		ServerID: srv.ID, CommandID: "gone", Data: json.RawMessage(`{"x":1}`)})
	// Unmatched Phase 3 command_result (no status): dropped.
	ok := true
	s.handleAgentMessage(node, AgentMessage{Type: "event", Event: "command_result",
		ServerID: srv.ID, CommandID: "gone", OK: &ok, Data: json.RawMessage(`{"content":"file"}`)})
	// Invented event type: dropped.
	s.handleAgentMessage(node, AgentMessage{Type: "event", Event: "whatever",
		ServerID: srv.ID, DataB64: "U0VDUkVU"})
	if got := drainSub(sub); len(got) != 0 {
		t.Fatalf("leaked %d messages to console viewers: %+v", len(got), got)
	}

	// Status command_result still broadcasts, but stripped of payloads.
	s.handleAgentMessage(node, AgentMessage{Type: "event", Event: "command_result",
		ServerID: srv.ID, CommandID: "c1", OK: &ok, Status: store.ServerStatusOnline,
		Data: json.RawMessage(`{"secret":1}`), DataB64: "U0VDUkVU"})
	// Plain status/console also stripped.
	s.handleAgentMessage(node, AgentMessage{Type: "event", Event: "console",
		ServerID: srv.ID, Line: "hello", DataB64: "U0VDUkVU"})
	got := drainSub(sub)
	if len(got) != 2 {
		t.Fatalf("want 2 broadcasts, got %d: %+v", len(got), got)
	}
	for _, msg := range got {
		if msg.Data != nil || msg.DataB64 != "" {
			t.Fatalf("broadcast carried payload: %+v", msg)
		}
	}
}

func TestHub78RateLimiterAndFieldCaps(t *testing.T) {
	now := time.Now()
	lim := newAgentRateLimiter(now)
	for i := 0; i < int(agentMsgBurst); i++ {
		if !lim.allow(now) {
			t.Fatalf("burst message %d rejected", i)
		}
	}
	if lim.allow(now) {
		t.Fatal("message beyond burst allowed")
	}
	if !lim.allow(now.Add(time.Second)) {
		t.Fatal("limiter did not refill after 1s")
	}

	msg := AgentMessage{
		Error: strings.Repeat("e", 100000), Line: strings.Repeat("l", 200000),
		Hostname: strings.Repeat("h", 1000), Status: strings.Repeat("s", 1000),
		AppMetrics: make([]AppMetric, 500),
		Capacity:   store.Capacity{CPUCores: -5, MemoryMB: -1, DiskMB: 1 << 50},
	}
	capAgentMessage(&msg)
	if len(msg.Error) > 4096 || len(msg.Line) > 64<<10 || len(msg.Hostname) > 255 || len(msg.Status) > 64 {
		t.Fatalf("fields not capped: err=%d line=%d host=%d status=%d",
			len(msg.Error), len(msg.Line), len(msg.Hostname), len(msg.Status))
	}
	if len(msg.AppMetrics) != 50 {
		t.Fatalf("AppMetrics = %d, want 50", len(msg.AppMetrics))
	}
	if msg.Capacity.CPUCores != 0 || msg.Capacity.MemoryMB != 0 || msg.Capacity.DiskMB > 1<<40 {
		t.Fatalf("capacity not clamped: %+v", msg.Capacity)
	}
}

func TestHub78SlowViewerDoesNotBlockBroadcast(t *testing.T) {
	s, _, _, srv := hub78Server(t)
	sub := captureSub() // queue 64, nobody draining
	s.hub.subs[srv.ID] = map[*consoleSub]bool{sub: true}
	done := make(chan struct{})
	go func() {
		for i := 0; i < 10000; i++ {
			s.hub.broadcast(srv.ID, AgentMessage{Type: "event", Event: "console", Line: "x"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("broadcast blocked on slow viewer")
	}
	if len(sub.queue) != consoleSubQueueSize {
		t.Fatalf("queue = %d, want capped %d", len(sub.queue), consoleSubQueueSize)
	}
}

func TestHub78AgentStillAuthorizedAfterRotation(t *testing.T) {
	s, st, node, _ := hub78Server(t)
	oldHash := auth.HashToken("tok-old")
	if !s.agentStillAuthorized(oldHash, node, certIdentity{}) {
		t.Fatal("current credential rejected")
	}
	// Rotate: the hash verified at auth time no longer resolves.
	if err := st.UpdateNodeAgentToken(node.ID, auth.HashToken("tok-new")); err != nil {
		t.Fatal(err)
	}
	if s.agentStillAuthorized(oldHash, node, certIdentity{}) {
		t.Fatal("rotated-out credential still authorized at registration")
	}
	if !s.agentStillAuthorized(auth.HashToken("tok-new"), node, certIdentity{}) {
		t.Fatal("new credential rejected")
	}
	// Revoke.
	if err := st.UpdateNodeAgentToken(node.ID, ""); err != nil {
		t.Fatal(err)
	}
	if s.agentStillAuthorized(auth.HashToken("tok-new"), node, certIdentity{}) {
		t.Fatal("revoked credential still authorized")
	}
}

func TestHub78SpecForActionStripsSecrets(t *testing.T) {
	s, _, _, srv := hub78Server(t)
	for _, action := range []string{"console_input", "terminal_start", "file_op", "exec_command", "stats", "backup_create"} {
		spec := s.specForAction(srv, action)
		raw, _ := json.Marshal(spec)
		if strings.Contains(string(raw), "dbpass") || strings.Contains(string(raw), "sekrit") {
			t.Fatalf("%s spec leaked secrets: %s", action, raw)
		}
		if len(spec.Services) != 1 || spec.Services[0].Name != "main" ||
			len(spec.Services[0].Volumes) != 1 {
			t.Fatalf("%s minimal spec lost structure: %+v", action, spec)
		}
	}
	// Recreate-capable actions keep the full spec.
	for _, action := range []string{"create", "start", "restart", "backup_restore", "unknown_future"} {
		spec := s.specForAction(srv, action)
		raw, _ := json.Marshal(spec)
		if !strings.Contains(string(raw), "dbpass") {
			t.Fatalf("%s spec should be full: %s", action, raw)
		}
	}
}

func TestHub78TelegramTokenRedaction(t *testing.T) {
	token := "123456:ABC-DEF_secret"
	in := `Post "https://api.telegram.org/bot` + token + `/sendMessage": dial tcp: i/o timeout`
	out := redactTelegramToken(in, token)
	if strings.Contains(out, token) || strings.Contains(out, "ABC-DEF") {
		t.Fatalf("token not redacted: %s", out)
	}
	// Even without knowing the exact token, /bot<segment>/ is scrubbed.
	out = redactTelegramToken(in, "")
	if strings.Contains(out, "ABC-DEF") {
		t.Fatalf("bot segment not redacted: %s", out)
	}
}
