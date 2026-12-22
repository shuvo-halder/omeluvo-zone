package httpapi

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

func TestCronParser(t *testing.T) {
	base := time.Date(2026, 12, 22, 10, 7, 30, 0, time.UTC) // Tuesday
	cases := map[string]string{
		"*/15 * * * *":   "2026-12-22T10:15:00Z",
		"0 3 * * *":      "2026-12-23T03:00:00Z",
		"30 2 * * 1":     "2026-12-28T02:30:00Z", // next Monday
		"0 0 1 * *":      "2027-01-01T00:00:00Z",
		"0 9-17/2 * * *": "2026-12-22T11:00:00Z",
	}
	for expr, want := range cases {
		next, err := nextCron(expr, base)
		if err != nil || next.Format(time.RFC3339) != want {
			t.Errorf("nextCron(%q)=%s %v want %s", expr, next.Format(time.RFC3339), err, want)
		}
	}
	for _, bad := range []string{"", "* * * *", "61 * * * *", "*/0 * * * *", "x * * * *", "0 25 * * *"} {
		if err := validCron(bad); err == nil {
			t.Errorf("validCron(%q) should fail", bad)
		}
	}
}

func TestPhase3WithFakeAgent(t *testing.T) {
	var telegramHits atomic.Int32
	telegram := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		telegramHits.Add(1)
		io.WriteString(w, `{"ok":true}`)
	}))
	defer telegram.Close()

	cfg := config.Config{WebOrigin: "http://localhost:3000", SessionTTL: time.Hour,
		JoinTokenTTL: 30 * time.Minute, PanelPublicURL: "http://localhost:8080",
		SecretEncryptionKey: "test-key", TelegramAPIBase: telegram.URL}
	st := store.NewMemoryStore()
	srv := New(cfg, st, log.New(io.Discard, "", 0))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	h := srv.Handler()

	_, body := doJSON(t, h, "POST", "/api/v1/auth/register", "", map[string]any{
		"email": "p3@example.com", "password": "password123", "name": "P3"})
	token, _ := body["token"].(string)
	_, body = doJSON(t, h, "POST", "/api/v1/nodes/join-token", token, map[string]any{"name": "vps1"})
	joinToken, _ := body["join_token"].(string)
	code, body := doJSON(t, h, "POST", "/api/v1/agent/register", "", map[string]any{
		"join_token": joinToken, "hostname": "vps1", "os": "linux", "arch": "amd64",
		"agent_version": "test", "capacity": map[string]any{"cpu_cores": 4, "memory_mb": 8192, "disk_mb": 51200}})
	agentToken, _ := body["agent_token"].(string)
	nodeID, _ := body["node_id"].(string)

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
			okTrue := true
			msg := AgentMessage{Type: "event", Event: "command_result",
				ServerID: cmd.Server.ID, CommandID: cmd.CommandID, OK: &okTrue}
			switch cmd.Action {
			case "create", "start", "restart":
				msg.Status = "online"
			case "file_op":
				var p struct {
					Op   string `json:"op"`
					Path string `json:"path"`
				}
				_ = json.Unmarshal(cmd.Payload, &p)
				if p.Op == "list" {
					msg.Data = json.RawMessage(`{"entries":[{"name":"index.html","path":"index.html","is_dir":false,"size":10}]}`)
				} else {
					msg.Data = json.RawMessage(`{"ok":true}`)
				}
			case "backup_create":
				msg.Data = json.RawMessage(`{"path":"/backups/x.tar.gz","size_bytes":1234}`)
			case "exec_command":
				msg.Data = json.RawMessage(`{"output":"cron-ran","exit_code":0}`)
			default:
				msg.Data = json.RawMessage(`{"ok":true}`)
			}
			_ = agentWS.WriteJSON(msg)
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	for !srv.hub.AgentOnline(nodeID) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	code, body = doJSON(t, h, "POST", "/api/v1/apps", token, map[string]any{
		"name": "Blog", "node_id": nodeID, "template_slug": "wordpress"})
	if code != http.StatusCreated {
		t.Fatalf("create app %d %v", code, body)
	}
	appID := body["app"].(map[string]any)["id"].(string)
	time.Sleep(100 * time.Millisecond) // let status land

	// File list through agent request/response.
	code, body = doJSON(t, h, "POST", "/api/v1/apps/"+appID+"/files", token, map[string]any{
		"op": "list", "volume": "wp-content", "path": ""})
	if code != 200 || len(body["entries"].([]any)) != 1 {
		t.Fatalf("file list %d %v", code, body)
	}

	// Backup manual (wait) completes with size; list shows it.
	code, body = doJSON(t, h, "POST", "/api/v1/apps/"+appID+"/backups?wait=1", token, map[string]any{"storage": "local"})
	if code != http.StatusCreated || body["backup"].(map[string]any)["status"] != "completed" {
		t.Fatalf("backup %d %v", code, body)
	}
	backupID := body["backup"].(map[string]any)["id"].(string)
	code, body = doJSON(t, h, "GET", "/api/v1/apps/"+appID+"/backups", token, nil)
	if code != 200 || len(body["backups"].([]any)) != 1 {
		t.Fatalf("list backups %d %v", code, body)
	}
	// Restore + delete.
	code, _ = doJSON(t, h, "POST", "/api/v1/apps/"+appID+"/backups/"+backupID+"/restore", token, nil)
	if code != 200 {
		t.Fatalf("restore %d", code)
	}

	// Backup schedule + cron validation.
	code, body = doJSON(t, h, "POST", "/api/v1/apps/"+appID+"/backup-schedules", token, map[string]any{
		"cron": "0 3 * * *", "storage": "local"})
	if code != http.StatusCreated {
		t.Fatalf("backup schedule %d %v", code, body)
	}
	code, _ = doJSON(t, h, "POST", "/api/v1/apps/"+appID+"/cron", token, map[string]any{
		"cron": "not cron", "action": "command", "command": "echo hi"})
	if code != http.StatusBadRequest {
		t.Fatalf("bad cron should 400, got %d", code)
	}
	code, body = doJSON(t, h, "POST", "/api/v1/apps/"+appID+"/cron", token, map[string]any{
		"name": "cleanup", "cron": "* * * * *", "action": "command", "command": "echo hi"})
	if code != http.StatusCreated {
		t.Fatalf("cron create %d %v", code, body)
	}

	// Scheduler tick in the future fires the cron job (due) and records run.
	srv.schedulerTick(time.Now().UTC().Add(2 * time.Minute))
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, body = doJSON(t, h, "GET", "/api/v1/apps/"+appID+"/cron", token, nil)
		jobs := body["cron_jobs"].([]any)
		if len(jobs) == 1 {
			if runs, ok := jobs[0].(map[string]any)["runs"].([]any); ok && len(runs) > 0 &&
				runs[0].(map[string]any)["status"] == "completed" {
				goto cronDone
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("cron run never completed: %v", body)
cronDone:

	// Metrics ingest via heartbeat + disk alert dedup.
	_ = agentWS.WriteJSON(AgentMessage{Type: "heartbeat", AgentVersion: "test",
		Metrics:    &HostMetrics{CPUPercent: 10, MemoryPercent: 40, DiskPercent: 92},
		AppMetrics: []AppMetric{{ServerID: appID, Stats: ServerStats{CPUPercent: 5, MemoryMB: 100}}}})
	time.Sleep(200 * time.Millisecond)
	code, body = doJSON(t, h, "GET", "/api/v1/vps/"+nodeID+"/metrics", token, nil)
	if code != 200 || len(body["points"].([]any)) == 0 {
		t.Fatalf("vps metrics %d %v", code, body)
	}
	code, body = doJSON(t, h, "GET", "/api/v1/apps/"+appID+"/metrics", token, nil)
	if code != 200 || len(body["points"].([]any)) == 0 {
		t.Fatalf("app metrics %d %v", code, body)
	}
	// Second disk heartbeat within the hour must dedupe (one alert).
	_ = agentWS.WriteJSON(AgentMessage{Type: "heartbeat",
		Metrics: &HostMetrics{DiskPercent: 95}})
	time.Sleep(200 * time.Millisecond)
	_, body = doJSON(t, h, "GET", "/api/v1/alerts", token, nil)
	diskAlerts := 0
	for _, a := range body["alerts"].([]any) {
		if a.(map[string]any)["kind"] == "disk_high" {
			diskAlerts++
		}
	}
	if diskAlerts != 1 {
		t.Fatalf("disk alerts=%d want 1 (dedup)", diskAlerts)
	}

	// Alert settings + test alert via fake Telegram.
	code, _ = doJSON(t, h, "PUT", "/api/v1/settings/alerts", token, map[string]any{
		"telegram_bot_token": "bot-token", "telegram_chat_id": "12345"})
	if code != 200 {
		t.Fatalf("alert settings %d", code)
	}
	// Token must be stored encrypted, not plaintext.
	user, _ := st.UserByEmail("p3@example.com")
	settings, _ := st.AlertSettingsByOwner(user.ID)
	if !strings.HasPrefix(settings.TelegramBotTokenEnc, "enc:v1:") {
		t.Fatalf("telegram token not encrypted at rest: %q", settings.TelegramBotTokenEnc)
	}
	code, body = doJSON(t, h, "POST", "/api/v1/alerts/test", token, nil)
	if code != 200 || body["alert"].(map[string]any)["status"] != "sent" || telegramHits.Load() != 1 {
		t.Fatalf("test alert %d %v hits=%d", code, body, telegramHits.Load())
	}
}
