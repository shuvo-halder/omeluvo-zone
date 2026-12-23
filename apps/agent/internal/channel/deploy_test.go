package channel

// Git deploy + readiness + per-service status (audit #13) against the
// fake Docker daemon and a fake git runner.

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGitRunner simulates `git clone` by creating the destination with
// a minimal Node app (no Dockerfile, to exercise generation).
type fakeGitRunner struct {
	calls   []string
	envs    [][]string
	noGit   bool
	cloneOK bool
}

func (f *fakeGitRunner) LookPath(name string) (string, error) {
	if f.noGit {
		return "", errors.New("not found")
	}
	return "/usr/bin/" + name, nil
}

func (f *fakeGitRunner) RunEnv(ctx context.Context, env []string, name string, args ...string) (string, int, error) {
	f.envs = append(f.envs, env)
	return f.Run(ctx, name, args...)
}

func (f *fakeGitRunner) Run(_ context.Context, name string, args ...string) (string, int, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	joined := strings.Join(args, " ")
	switch {
	case strings.Contains(joined, "clone"):
		if !f.cloneOK {
			return "fatal: repository not found", 128, nil
		}
		dest := args[len(args)-1]
		_ = os.MkdirAll(dest, 0o755)
		_ = os.WriteFile(filepath.Join(dest, "package.json"),
			[]byte(`{"name":"x","scripts":{"start":"node index.js"}}`), 0o644)
		_ = os.WriteFile(filepath.Join(dest, "index.js"),
			[]byte("require('http').createServer((q,s)=>s.end('hi')).listen(process.env.PORT||3000)"), 0o644)
		_ = os.MkdirAll(filepath.Join(dest, "node_modules", "junk"), 0o755)
		_ = os.WriteFile(filepath.Join(dest, "node_modules", "junk", "big.js"), []byte("x"), 0o644)
		return "Cloning into '" + dest + "'...", 0, nil
	case strings.Contains(joined, "rev-parse"):
		return "abc123def456\n", 0, nil
	}
	return "", 0, nil
}

func deployManager(t *testing.T) (*fakeDaemon, *Manager, *[]Message, *sync.Mutex) {
	t.Helper()
	fake, client := newFakeDaemon(t)
	var mu sync.Mutex
	var events []Message
	mgr := NewManager(client, slog.New(slog.NewTextHandler(io.Discard, nil)),
		func(msg Message) { mu.Lock(); events = append(events, msg); mu.Unlock() })
	return fake, mgr, &events, &mu
}

func lastResult(t *testing.T, events *[]Message, mu *sync.Mutex) Message {
	t.Helper()
	mu.Lock()
	defer mu.Unlock()
	for i := len(*events) - 1; i >= 0; i-- {
		if (*events)[i].Event == "command_result" {
			return (*events)[i]
		}
	}
	t.Fatalf("no command_result in %+v", *events)
	return Message{}
}

func TestGitDeployGeneratedDockerfileAndBuild(t *testing.T) {
	fake, mgr, events, mu := deployManager(t)
	git := &fakeGitRunner{cloneOK: true}
	mgr.deployRunner = git
	spec := ServerSpec{ID: "22222222-3333-4444-8555-666666666666", Name: "nodeapp"}
	payload, _ := json.Marshal(map[string]any{
		"repo_url": "https://github.com/example/app.git", "branch": "main",
		"build_command": "npm run build", "start_command": "node index.js",
		"port": 3000, "image": "oz-git-test:latest", "deployment_id": "d1",
	})
	mgr.Handle(context.Background(), Command{Action: "git_deploy", Server: spec, CommandID: "c1", Payload: payload})
	res := lastResult(t, events, mu)
	if res.OK == nil || !*res.OK {
		t.Fatalf("deploy result: %+v", res)
	}
	var data struct {
		Log    string `json:"log"`
		Commit string `json:"commit"`
		Failed bool   `json:"failed"`
	}
	_ = json.Unmarshal(res.Data, &data)
	if data.Failed || data.Commit != "abc123def456" || !strings.Contains(data.Log, "generating node:20-alpine") {
		t.Fatalf("deploy data: %+v", data)
	}
	fake.mu.Lock()
	builds, tarBytes := fake.builds, fake.buildTar
	fake.mu.Unlock()
	if len(builds) != 1 || builds[0] != "oz-git-test:latest" {
		t.Fatalf("builds: %v", builds)
	}
	// Tar context: generated Dockerfile with build/start, no node_modules.
	files := map[string]string{}
	tr := tar.NewReader(bytes.NewReader(tarBytes))
	for {
		hdr, err := tr.Next()
		if err != nil {
			break
		}
		body, _ := io.ReadAll(tr)
		files[hdr.Name] = string(body)
	}
	df := files["Dockerfile"]
	for _, want := range []string{"FROM node:20-alpine", "npm ci --omit=dev", "RUN npm run build", `CMD ["sh", "-c", "node index.js"]`, "EXPOSE 3000"} {
		if !strings.Contains(df, want) {
			t.Fatalf("Dockerfile missing %q:\n%s", want, df)
		}
	}
	if _, ok := files["node_modules/junk/big.js"]; ok {
		t.Fatal("node_modules leaked into build context")
	}
	if !strings.Contains(strings.Join(git.calls, "\n"), "clone --depth 1 --branch main") {
		t.Fatalf("clone call: %v", git.calls)
	}
}

func TestGitDeployFailuresAreClear(t *testing.T) {
	_, mgr, events, mu := deployManager(t)
	spec := ServerSpec{ID: "22222222-3333-4444-8555-666666666666"}
	payload, _ := json.Marshal(map[string]any{
		"repo_url": "https://github.com/example/missing.git", "image": "oz-git-x:latest",
	})
	// Clone failure: failed flag + log + clear error, still command_result.
	mgr.deployRunner = &fakeGitRunner{cloneOK: false}
	mgr.Handle(context.Background(), Command{Action: "git_deploy", Server: spec, CommandID: "c1", Payload: payload})
	res := lastResult(t, events, mu)
	var data struct {
		Failed bool   `json:"failed"`
		Error  string `json:"error"`
		Log    string `json:"log"`
	}
	_ = json.Unmarshal(res.Data, &data)
	if !data.Failed || !strings.Contains(data.Error, "public repository") || data.Log == "" {
		t.Fatalf("clone failure data: %+v", data)
	}
	// git missing on host: clear install hint.
	mgr.deployRunner = &fakeGitRunner{noGit: true}
	mgr.Handle(context.Background(), Command{Action: "git_deploy", Server: spec, CommandID: "c2", Payload: payload})
	res = lastResult(t, events, mu)
	_ = json.Unmarshal(res.Data, &data)
	if !data.Failed || !strings.Contains(data.Error, "git is not installed") {
		t.Fatalf("no-git data: %+v", data)
	}
}

func TestReadinessDegradedAndServiceStatus(t *testing.T) {
	fake, mgr, events, mu := deployManager(t)
	mgr.readinessTimeout = 300 * time.Millisecond
	mgr.readinessPoll = 50 * time.Millisecond
	spec := wordpressSpec()

	// Healthy: online (fake daemon reports health=healthy).
	mgr.Handle(context.Background(), Command{Action: "create", Server: spec, CommandID: "c1"})
	if res := lastResult(t, events, mu); res.Status != "online" {
		t.Fatalf("healthy create status: %+v", res)
	}
	// Per-service status/stats.
	mgr.Handle(context.Background(), Command{Action: "service_status", Server: spec, CommandID: "c2"})
	res := lastResult(t, events, mu)
	var data struct {
		Services []serviceStatus `json:"services"`
	}
	_ = json.Unmarshal(res.Data, &data)
	if len(data.Services) != 2 {
		t.Fatalf("services: %+v", data)
	}
	for _, svc := range data.Services {
		if svc.Status != "running" || !svc.Ready || svc.Stats == nil {
			t.Fatalf("service status: %+v", svc)
		}
		if svc.Name == "db" && svc.ContainerPort != 3306 {
			t.Fatalf("db inferred port: %+v", svc)
		}
	}

	// Unhealthy/starting forever: degraded with reason, not online.
	fake.mu.Lock()
	fake.health = "starting"
	fake.mu.Unlock()
	// No healthcheck path would dial; health=starting keeps polling.
	mgr.dialTCP = func(ctx context.Context, addr string) error { return errors.New("refused") }
	mgr.Handle(context.Background(), Command{Action: "create", Server: spec, CommandID: "c3"})
	res = lastResult(t, events, mu)
	if res.Status != "degraded" || !strings.Contains(res.Error, "readiness timeout") {
		t.Fatalf("degraded create: %+v", res)
	}
}

func TestGitCloneArgsTokenOnlyInEnv(t *testing.T) {
	token := "github_pat_secretvalue0123456789"
	args, env := gitCloneArgs(gitDeployRequest{
		RepoURL: "https://github.com/example/private.git", GitHubToken: token,
	}, "main", "/tmp/repo")
	joined := strings.Join(args, " ")
	if strings.Contains(joined, token) {
		t.Fatalf("token leaked into clone argv: %s", joined)
	}
	if !strings.Contains(joined, "credential.helper") || !strings.Contains(joined, "$OZ_GIT_TOKEN") {
		t.Fatalf("credential helper missing: %s", joined)
	}
	found := false
	for _, e := range env {
		if e == "OZ_GIT_TOKEN="+token {
			found = true
		}
	}
	if !found {
		t.Fatalf("token env missing: %v", env)
	}
	if got := redactGitToken("fatal: https://x-access-token:"+token+"@github.com", token); strings.Contains(got, token) {
		t.Fatalf("redact failed: %s", got)
	}
	// Public clone: no helper, no token env.
	args, env = gitCloneArgs(gitDeployRequest{RepoURL: "https://github.com/example/app.git"}, "main", "/tmp/repo")
	if strings.Contains(strings.Join(args, " "), "credential.helper") {
		t.Fatal("public clone got a credential helper")
	}
	for _, e := range env {
		if strings.HasPrefix(e, "OZ_GIT_TOKEN=") {
			t.Fatal("public clone got token env")
		}
	}
}
