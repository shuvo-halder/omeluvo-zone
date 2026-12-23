package httpapi

// Audit #10: local backup download streams chunk-by-chunk from the
// agent (no 50MB cap, no whole-file buffering); S3 backups return a
// presigned URL.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

func TestBackupDownloadStreamingAndPresigned(t *testing.T) {
	cfg := config.Config{
		WebOrigin: "http://localhost:3000", SessionTTL: time.Hour,
		JoinTokenTTL: 30 * time.Minute, PanelPublicURL: "http://localhost:8080",
		SecretEncryptionKey: "test-key",
	}
	st := store.NewMemoryStore()
	srv := New(cfg, st, log.New(io.Discard, "", 0))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	h := srv.Handler()

	_, body := doJSON(t, h, "POST", "/api/v1/auth/register", "", map[string]any{
		"email": "dl@example.com", "password": "password123", "name": "DL"})
	token, _ := body["token"].(string)
	user, _ := st.UserByEmail("dl@example.com")
	_, body = doJSON(t, h, "POST", "/api/v1/nodes/join-token", token, map[string]any{"name": "vps1"})
	code, body := doJSON(t, h, "POST", "/api/v1/agent/register", "", map[string]any{
		"join_token": body["join_token"], "hostname": "vps1", "os": "linux", "arch": "amd64",
		"agent_version": "test", "capacity": map[string]any{"cpu_cores": 2, "memory_mb": 4096, "disk_mb": 40960}})
	if code != http.StatusCreated {
		t.Fatalf("agent register %d %v", code, body)
	}
	agentToken, _ := body["agent_token"].(string)
	nodeID, _ := body["node_id"].(string)

	// Seed app + completed local backup directly.
	now := time.Now().UTC()
	appID := auth.NewID()
	if err := st.CreateServer(store.Server{
		ID: appID, OwnerID: user.ID, NodeID: nodeID, Name: "Blog",
		Status: "online", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	backupID := auth.NewID()
	payload := bytes.Repeat([]byte("backup-data-"), 200000) // 2.4MB in 512KiB chunks
	if err := st.CreateBackup(store.Backup{
		ID: backupID, ServerID: appID, OwnerID: user.ID, NodeID: nodeID,
		Name: "Manual", Storage: "local", Path: "/backups/" + backupID + ".tar.gz",
		SizeBytes: int64(len(payload)), Status: "completed",
		CreatedAt: now, CompletedAt: &now,
	}); err != nil {
		t.Fatal(err)
	}

	// Fake agent: answers backup_download with start + chunks + result.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/agent/ws"
	agentWS, _, err := websocket.DefaultDialer.Dial(wsURL,
		http.Header{"Authorization": {"Bearer " + agentToken}})
	if err != nil {
		t.Fatal(err)
	}
	defer agentWS.Close()
	go func() {
		for {
			var cmd AgentCommand
			if err := agentWS.ReadJSON(&cmd); err != nil {
				return
			}
			if cmd.Action != "backup_download" {
				continue
			}
			start, _ := json.Marshal(map[string]any{
				"filename": backupID + ".tar.gz", "size_bytes": len(payload)})
			_ = agentWS.WriteJSON(AgentMessage{Type: "event", Event: "backup_download_start",
				ServerID: cmd.Server.ID, CommandID: cmd.CommandID, Data: start})
			var seq int64
			for off := 0; off < len(payload); off += 512 << 10 {
				end := off + (512 << 10)
				if end > len(payload) {
					end = len(payload)
				}
				seq++
				_ = agentWS.WriteJSON(AgentMessage{Type: "event", Event: "backup_chunk",
					ServerID: cmd.Server.ID, CommandID: cmd.CommandID, Seq: seq,
					DataB64: base64.StdEncoding.EncodeToString(payload[off:end])})
			}
			okTrue := true
			res, _ := json.Marshal(map[string]any{
				"filename": backupID + ".tar.gz", "size": len(payload), "streamed": true})
			_ = agentWS.WriteJSON(AgentMessage{Type: "event", Event: "command_result",
				ServerID: cmd.Server.ID, CommandID: cmd.CommandID, OK: &okTrue, Data: res})
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	for !srv.hub.AgentOnline(nodeID) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	req, _ := http.NewRequest("GET",
		ts.URL+"/api/v1/apps/"+appID+"/backups/"+backupID+"/download", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("download status %d: %s", resp.StatusCode, got)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("downloaded %d bytes, want %d identical", len(got), len(payload))
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/gzip" {
		t.Fatalf("content-type %q", ct)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, backupID+".tar.gz") {
		t.Fatalf("content-disposition %q", cd)
	}
	if resp.ContentLength != int64(len(payload)) {
		t.Fatalf("content-length %d", resp.ContentLength)
	}

	// S3 backup: presigned URL JSON, no agent involved.
	enc, err := srv.encryptSecret("s3-secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertStorageSettings(store.StorageSettings{
		OwnerID: user.ID, S3Endpoint: "https://s3.example.com", S3Bucket: "backups",
		S3Region: "eu-west-1", S3AccessKey: "AKID", S3SecretKeyEnc: enc,
	}); err != nil {
		t.Fatal(err)
	}
	s3BackupID := auth.NewID()
	if err := st.CreateBackup(store.Backup{
		ID: s3BackupID, ServerID: appID, OwnerID: user.ID, NodeID: nodeID,
		Name: "S3", Storage: "s3", Path: "omeluvo/" + appID + "/" + s3BackupID + ".tar.gz",
		SizeBytes: 123456789, Status: "completed", CreatedAt: now, CompletedAt: &now,
	}); err != nil {
		t.Fatal(err)
	}
	code, body = doJSON(t, h, "GET", "/api/v1/apps/"+appID+"/backups/"+s3BackupID+"/download", token, nil)
	if code != http.StatusOK {
		t.Fatalf("s3 download %d %v", code, body)
	}
	downloadURL, _ := body["download_url"].(string)
	for _, want := range []string{
		"https://s3.example.com/backups/omeluvo/" + appID + "/" + s3BackupID + ".tar.gz?",
		"X-Amz-Expires=900", "X-Amz-Signature=",
	} {
		if !strings.Contains(downloadURL, want) {
			t.Fatalf("presigned URL missing %q: %s", want, downloadURL)
		}
	}
	if body["size_bytes"] != float64(123456789) {
		t.Fatalf("size_bytes %v", body["size_bytes"])
	}
}
