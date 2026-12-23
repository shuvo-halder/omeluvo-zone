package channel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/omeluvo-zone/agent/internal/docker"
)

type updateFixture struct {
	mgr       *Manager
	exe       string
	mu        sync.Mutex
	statuses  []string
	restarted bool
}

func newUpdateFixture(t *testing.T) *updateFixture {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "zone-agent")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	f := &updateFixture{exe: exe}
	f.mgr = NewManager(docker.New(""), slog.New(slog.NewTextHandler(io.Discard, nil)),
		func(msg Message) {
			if msg.Event == "agent_update_status" {
				f.mu.Lock()
				f.statuses = append(f.statuses, msg.Status)
				f.mu.Unlock()
			}
		})
	f.mgr.updateExePath = func() (string, error) { return exe, nil }
	f.mgr.updateRestart = func() { f.restarted = true }
	return f
}

func (f *updateFixture) update(t *testing.T, url, sha string) {
	t.Helper()
	payload, _ := json.Marshal(map[string]string{
		"version": "v9.9.9", "download_url": url, "sha256": sha,
	})
	f.mgr.Handle(context.Background(), Command{
		Type: "command", CommandID: "cmd-1", Action: "agent_update", Payload: payload,
	})
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestAgentUpdateGoodChecksumReplacesBinary(t *testing.T) {
	newBin := []byte("new-binary-v9")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(newBin)
	}))
	defer srv.Close()

	f := newUpdateFixture(t)
	f.update(t, srv.URL+"/zone-agent-linux-amd64", sha256Hex(newBin))

	got, err := os.ReadFile(f.exe)
	if err != nil || string(got) != string(newBin) {
		t.Fatalf("exe = %q, err %v; want new binary", got, err)
	}
	bak, err := os.ReadFile(f.exe + ".bak")
	if err != nil || string(bak) != "old-binary" {
		t.Fatalf(".bak = %q, err %v; want old binary", bak, err)
	}
	if info, _ := os.Stat(f.exe); info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("new binary not executable: %v", info.Mode())
	}
	if !f.restarted {
		t.Fatal("restart hook not called")
	}
	if strings.Join(f.statuses, ",") != "downloading,verifying,restarting" {
		t.Fatalf("statuses = %v", f.statuses)
	}
}

func TestAgentUpdateBadChecksumLeavesBinaryUntouched(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("tampered"))
	}))
	defer srv.Close()

	f := newUpdateFixture(t)
	f.update(t, srv.URL+"/zone-agent", sha256Hex([]byte("expected")))

	got, _ := os.ReadFile(f.exe)
	if string(got) != "old-binary" {
		t.Fatalf("exe = %q; want untouched old binary", got)
	}
	if _, err := os.Stat(f.exe + ".bak"); !os.IsNotExist(err) {
		t.Fatal(".bak should not exist after refused update")
	}
	if f.restarted {
		t.Fatal("restart hook called on refused update")
	}
	if len(f.statuses) == 0 || f.statuses[len(f.statuses)-1] != "error" {
		t.Fatalf("statuses = %v; want final error", f.statuses)
	}
}

func TestAgentUpdateRefusesMissingChecksumAndPlainHTTP(t *testing.T) {
	f := newUpdateFixture(t)
	f.update(t, "https://example.com/zone-agent", "")
	if f.restarted || len(f.statuses) != 1 || f.statuses[0] != "error" {
		t.Fatalf("missing checksum: statuses=%v restarted=%v", f.statuses, f.restarted)
	}

	f2 := newUpdateFixture(t)
	f2.update(t, "http://example.com/zone-agent", sha256Hex([]byte("x")))
	if f2.restarted || len(f2.statuses) != 1 || f2.statuses[0] != "error" {
		t.Fatalf("plain http: statuses=%v restarted=%v", f2.statuses, f2.restarted)
	}
	got, _ := os.ReadFile(f2.exe)
	if string(got) != "old-binary" {
		t.Fatalf("exe = %q; want untouched", got)
	}
}

func TestAgentUpdateHTTP404FailsGracefully(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	f := newUpdateFixture(t)
	f.update(t, srv.URL+"/releases/download/v9.9.9/zone-agent-linux-amd64", sha256Hex([]byte("x")))
	if f.restarted || len(f.statuses) == 0 || f.statuses[len(f.statuses)-1] != "error" {
		t.Fatalf("404: statuses=%v restarted=%v", f.statuses, f.restarted)
	}
}
