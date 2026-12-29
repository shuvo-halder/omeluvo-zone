package channel

// Audit #78: bounded command execution, per-server serialization,
// session cleanup on disconnect, terminal caps, host() race.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/omeluvo-zone/agent/internal/docker"
)

func mgr78(emit func(Message)) *Manager {
	return NewManager(docker.New(""), slog.New(slog.NewTextHandler(io.Discard, nil)), emit)
}

func TestDispatchRejectsWhenBusy(t *testing.T) {
	var mu sync.Mutex
	var events []Message
	mgr := mgr78(func(msg Message) { mu.Lock(); events = append(events, msg); mu.Unlock() })
	// Saturate the semaphore.
	for i := 0; i < maxConcurrentCommands; i++ {
		mgr.cmdSem <- struct{}{}
	}
	mgr.dispatch(context.Background(), Command{Action: "exec_command", CommandID: "c1",
		Server: ServerSpec{ID: "app1"}})
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 1 || events[0].OK == nil || *events[0].OK {
		t.Fatalf("busy command not rejected with error result: %+v", events)
	}
	// Session actions are exempt (no rejection result, handler runs).
	events = nil
	mu.Unlock()
	mgr.dispatch(context.Background(), Command{Action: "terminal_input",
		Payload: json.RawMessage(`{"session_id":"nope","data":"aGk="}`)})
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	if len(events) != 0 {
		t.Fatalf("session action should not be busy-rejected: %+v", events)
	}
}

func TestMutatingActionsSerializePerServer(t *testing.T) {
	if mutatingLockKey(Command{Action: "create", Server: ServerSpec{ID: "a"}}) ==
		mutatingLockKey(Command{Action: "create", Server: ServerSpec{ID: "b"}}) {
		t.Fatal("different servers must not share a lock")
	}
	if mutatingLockKey(Command{Action: "stats", Server: ServerSpec{ID: "a"}}) != "" {
		t.Fatal("read-only action must not serialize")
	}
	mgr := mgr78(func(Message) {})
	lock := mgr.serverLock("server:a")
	if mgr.serverLock("server:a") != lock {
		t.Fatal("serverLock not stable")
	}
	// A second mutating command for the same server blocks in Handle
	// until the lock is released; another server proceeds.
	lock.Lock()
	done := make(chan struct{})
	go func() {
		mgr.Handle(context.Background(), Command{Action: "backup_delete",
			Server: ServerSpec{ID: "a"}, Payload: json.RawMessage(`{"storage":"local","path":"/nope"}`)})
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("mutating command ran while server lock held")
	case <-time.After(100 * time.Millisecond):
	}
	lock.Unlock()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("mutating command did not run after lock release")
	}
}

func TestCloseSessionsKillsTerminals(t *testing.T) {
	mgr := mgr78(func(Message) {})
	client, server := net.Pipe()
	_, cancel := context.WithCancel(context.Background())
	mgr.terminals["s1"] = &termSession{execID: "e1", conn: client, cancel: cancel}
	logCancelled := make(chan struct{})
	mgr.logStops["app1"] = func() { close(logCancelled) }
	mgr.CloseSessions()
	if len(mgr.terminals) != 0 || len(mgr.logStops) != 0 {
		t.Fatal("sessions not cleared")
	}
	select {
	case <-logCancelled:
	default:
		t.Fatal("log stream not cancelled")
	}
	// Pipe peer sees the close.
	_ = server.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := server.Read(make([]byte, 1)); err == nil {
		t.Fatal("terminal conn not closed")
	}
	server.Close()
}

func TestHostTerminalCapRaceAndHostRace(t *testing.T) {
	var mu sync.Mutex
	results := 0
	mgr := mgr78(func(msg Message) {
		if msg.Event == "command_result" {
			mu.Lock()
			results++
			mu.Unlock()
		}
	})
	// host() concurrent lazy init (run with -race in CI).
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = mgr.host() }()
	}
	wg.Wait()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			raw, _ := json.Marshal(map[string]any{"session_id": fmt.Sprintf("s%d", i)})
			mgr.handleHostTerminalStart(ctx, Command{Action: "host_terminal_start", Payload: raw})
		}(i)
	}
	wg.Wait()
	mgr.mu.Lock()
	n := len(mgr.hostTerminals)
	mgr.mu.Unlock()
	if n > hostTermMaxSessions {
		t.Fatalf("host terminal cap exceeded: %d sessions", n)
	}
	mgr.CloseSessions()
	mgr.mu.Lock()
	n = len(mgr.hostTerminals)
	mgr.mu.Unlock()
	if n != 0 {
		t.Fatalf("CloseSessions left %d host terminals", n)
	}
}

func TestContainerTerminalCap(t *testing.T) {
	var mu sync.Mutex
	var results []Message
	mgr := mgr78(func(msg Message) {
		if msg.Event == "command_result" {
			mu.Lock()
			results = append(results, msg)
			mu.Unlock()
		}
	})
	// Pre-fill to the cap with live sessions.
	for i := 0; i < termMaxSessions; i++ {
		client, server := net.Pipe()
		defer server.Close()
		_, cancel := context.WithCancel(context.Background())
		mgr.terminals[fmt.Sprintf("t%d", i)] = &termSession{conn: client, cancel: cancel}
	}
	raw, _ := json.Marshal(map[string]any{"session_id": "one-too-many"})
	mgr.handleTerminalStart(context.Background(),
		Command{Action: "terminal_start", Server: ServerSpec{ID: "app1"}, Payload: raw})
	mu.Lock()
	defer mu.Unlock()
	if len(results) != 1 || results[0].OK == nil || *results[0].OK {
		t.Fatalf("over-cap terminal not rejected: %+v", results)
	}
	mgr.CloseSessions()
}

func TestValidateSpec78(t *testing.T) {
	good := ServerSpec{ID: "app1", MemoryMB: 512, Services: []ServiceSpec{
		{Name: "db", Image: "mysql:8", Volumes: []VolumeDef{{Name: "db-data", Mount: "/var/lib/mysql"}}},
		{Name: "main", Image: "wordpress", Main: true, ContainerPort: 80, DependsOn: []string{"db"}},
	}}
	if err := validateSpec(good); err != nil {
		t.Fatalf("good spec rejected: %v", err)
	}
	dup := good
	dup.Services = append(append([]ServiceSpec{}, good.Services...), good.Services[0])
	if err := validateSpec(dup); err == nil {
		t.Fatal("duplicate service names accepted")
	}
	// orderedServices must terminate even on duplicates (old hang).
	done := make(chan []ServiceSpec, 1)
	go func() { done <- orderedServices(dup.Services) }()
	select {
	case out := <-done:
		if len(out) != len(dup.Services) {
			t.Fatalf("ordered %d of %d", len(out), len(dup.Services))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("orderedServices hung on duplicate names")
	}
	bad := []ServerSpec{
		{ID: "a", Services: []ServiceSpec{{Name: "Bad Name", Image: "x", Main: true}}},
		{ID: "a", Services: []ServiceSpec{{Name: "main", Image: "x", Main: true},
			{Name: "other", Image: "y", Main: true}}},
		{ID: "a", Services: []ServiceSpec{{Name: "main", Image: "x", Main: true, DependsOn: []string{"ghost"}}}},
		{ID: "a", Services: []ServiceSpec{{Name: "main", Image: "x", Main: true,
			Volumes: []VolumeDef{{Name: "data", Mount: "/data:rw,shared"}}}}},
		{ID: "a", Services: []ServiceSpec{{Name: "main", Image: "", Main: true}}},
		{ID: "", Services: []ServiceSpec{{Name: "main", Image: "x", Main: true}}},
	}
	for i, spec := range bad {
		if err := validateSpec(spec); err == nil {
			t.Errorf("bad spec %d accepted", i)
		}
	}
	// Resource floors in dockerSpec.
	mgr := mgr78(func(Message) {})
	ds := mgr.dockerSpec(ServerSpec{ID: "a", MemoryMB: 0, CPULimit: 0},
		ServiceSpec{Name: "main", Image: "x", Main: true})
	if ds.MemoryMB != 512 || ds.CPULimit != 100 {
		t.Fatalf("floors not applied: mem=%d cpu=%d", ds.MemoryMB, ds.CPULimit)
	}
}

func TestGitDeployValidation78(t *testing.T) {
	good := gitDeployRequest{RepoURL: "https://github.com/example/app.git", Image: "oz-git-abc:latest"}
	if err := validateGitDeployRequest(good, "main"); err != nil {
		t.Fatalf("good request rejected: %v", err)
	}
	// Public non-GitHub https without token stays supported.
	gl := gitDeployRequest{RepoURL: "https://gitlab.com/example/app.git", Image: "oz-git-abc:latest"}
	if err := validateGitDeployRequest(gl, "main"); err != nil {
		t.Fatalf("gitlab public repo rejected: %v", err)
	}
	bad := []gitDeployRequest{
		{RepoURL: "http://github.com/example/app.git", Image: "oz-git-abc:latest"},
		{RepoURL: "https://127.0.0.1/example/app.git", Image: "oz-git-abc:latest"},
		{RepoURL: "https://169.254.169.254/app.git", Image: "oz-git-abc:latest"},
		{RepoURL: "https://user:pass@github.com/example/app.git", Image: "oz-git-abc:latest"},
		{RepoURL: "ext::sh -c id", Image: "oz-git-abc:latest"},
		{RepoURL: "https://gitlab.com/example/app.git", GitHubToken: "tok", Image: "oz-git-abc:latest"},
		{RepoURL: "https://github.com/example/app.git", Image: "evil:latest"},
		{RepoURL: "https://github.com/example/app.git", Image: "oz-git-abc:latest; rm -rf /"},
	}
	for i, req := range bad {
		if err := validateGitDeployRequest(req, "main"); err == nil {
			t.Errorf("bad git request %d accepted: %+v", i, req)
		}
	}
	if err := validateGitDeployRequest(good, "--upload-pack=touch /tmp/pwn"); err == nil {
		t.Fatal("option-injection branch accepted")
	}
	if err := validateGitDeployRequest(good, "feature/../main"); err == nil {
		t.Fatal("traversal branch accepted")
	}
}

func TestGitCredentialHelperScoped78(t *testing.T) {
	args, env := gitCloneArgs(gitDeployRequest{
		RepoURL: "https://github.com/example/private.git", GitHubToken: "sekrit-token",
	}, "main", "/tmp/repo")
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "protocol.allow=never") ||
		!strings.Contains(joined, "protocol.https.allow=always") {
		t.Fatalf("transport pinning missing: %s", joined)
	}
	var helper string
	for _, a := range args {
		if strings.HasPrefix(a, "credential.helper=!") {
			helper = strings.TrimPrefix(a, "credential.helper=!")
		}
	}
	if helper == "" {
		t.Fatal("credential helper missing")
	}
	run := func(stdin string) string {
		cmd := exec.Command("sh", "-c", helper+" get")
		cmd.Stdin = strings.NewReader(stdin)
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("helper run: %v", err)
		}
		return string(out)
	}
	if out := run("protocol=https\nhost=github.com\n\n"); !strings.Contains(out, "password=sekrit-token") {
		t.Fatalf("github.com must receive token, got %q", out)
	}
	for _, stdin := range []string{
		"protocol=https\nhost=evil.example.com\n\n",
		"protocol=http\nhost=github.com\n\n",
		"protocol=https\nhost=github.com.evil.example.com\n\n",
	} {
		if out := run(stdin); strings.Contains(out, "sekrit-token") {
			t.Fatalf("token leaked for %q: %q", stdin, out)
		}
	}
}

func TestCloneSizeCap78(t *testing.T) {
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "big.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(cloneSizeCap + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := checkCloneSize(dir); err == nil {
		t.Fatal("oversized clone accepted")
	}
}
