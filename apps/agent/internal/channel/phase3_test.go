package channel

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestFileOpsBackupRestoreExecAgainstFakeDaemon(t *testing.T) {
	fake, client := newFakeDaemon(t)
	fake.volumeRoot = t.TempDir()
	var mu sync.Mutex
	var events []Message
	mgr := NewManager(client, slog.New(slog.NewTextHandler(io.Discard, nil)),
		func(msg Message) { mu.Lock(); events = append(events, msg); mu.Unlock() })
	mgr.backupDirPath = t.TempDir()
	ctx := context.Background()
	spec := wordpressSpec()
	mgr.Handle(ctx, Command{Action: "create", Server: spec})

	run := func(action string, payload any) Message {
		raw, _ := json.Marshal(payload)
		mu.Lock()
		events = nil
		mu.Unlock()
		mgr.Handle(ctx, Command{Action: action, Server: spec, CommandID: "c1", Payload: raw})
		mu.Lock()
		defer mu.Unlock()
		for _, e := range events {
			if e.Event == "command_result" {
				if e.OK == nil || !*e.OK {
					t.Fatalf("%s failed: %+v", action, e)
				}
				return e
			}
		}
		t.Fatalf("%s: no result in %+v", action, events)
		return Message{}
	}

	run("file_op", map[string]any{"op": "write", "volume": "wp-content", "path": "themes/x/style.css", "content": "body{}"})
	res := run("file_op", map[string]any{"op": "list", "volume": "wp-content", "path": "themes/x"})
	if !strings.Contains(string(res.Data), "style.css") {
		t.Fatalf("list: %s", res.Data)
	}
	res = run("file_op", map[string]any{"op": "read", "volume": "wp-content", "path": "themes/x/style.css"})
	if !strings.Contains(string(res.Data), "body{}") {
		t.Fatalf("read: %s", res.Data)
	}
	// Traversal must fail.
	raw, _ := json.Marshal(map[string]any{"op": "read", "volume": "wp-content", "path": "../secret"})
	mu.Lock()
	events = nil
	mu.Unlock()
	mgr.Handle(ctx, Command{Action: "file_op", Server: spec, Payload: raw})
	mu.Lock()
	failed := len(events) > 0 && events[0].OK != nil && !*events[0].OK
	mu.Unlock()
	if !failed {
		t.Fatal("traversal read must fail")
	}

	// Backup -> delete file -> restore -> file back.
	res = run("backup_create", map[string]any{"backup_id": "bk1", "storage": "local"})
	var bk struct {
		Path      string `json:"path"`
		SizeBytes int64  `json:"size_bytes"`
	}
	if err := json.Unmarshal(res.Data, &bk); err != nil || bk.SizeBytes == 0 {
		t.Fatalf("backup result: %s %v", res.Data, err)
	}
	if _, err := os.Stat(bk.Path); err != nil {
		t.Fatal(err)
	}
	run("file_op", map[string]any{"op": "delete", "volume": "wp-content", "path": "themes"})
	run("backup_restore", map[string]any{"storage": "local", "path": bk.Path})
	restored := filepath.Join(fake.volumeRoot, "oz-1111111122224333-wp-content", "themes", "x", "style.css")
	if data, err := os.ReadFile(restored); err != nil || string(data) != "body{}" {
		t.Fatalf("restored file: %q %v", data, err)
	}

	res = run("exec_command", map[string]any{"command": "echo hi"})
	if !strings.Contains(string(res.Data), "hello-exec") {
		t.Fatalf("exec output: %s", res.Data)
	}
}
