package httpapi

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/omeluvo-zone/api/internal/config"
	"github.com/omeluvo-zone/api/internal/store"
)

func TestAllocatePort(t *testing.T) {
	if p, ok := allocatePort(map[int]bool{}, 20000); !ok || p != 20000 {
		t.Fatalf("free default: %d %v", p, ok)
	}
	if p, ok := allocatePort(map[int]bool{5432: true, 5433: true}, 5432); !ok || p != 5434 {
		t.Fatalf("next free: %d %v", p, ok)
	}
	if p, ok := allocatePort(map[int]bool{65535: true}, 65535); !ok || p != 20000 {
		t.Fatalf("wrap: %d %v", p, ok)
	}
}

func TestValidHostname(t *testing.T) {
	for _, good := range []string{"app.example.com", "EXAMPLE.com.", "a.b.co"} {
		if _, ok := validHostname(good); !ok {
			t.Fatalf("%s should be valid", good)
		}
	}
	// Issue #68: pasted URLs normalize (scheme/path/port/trailing dot).
	for raw, want := range map[string]string{
		"https://Blog.Example.com.:8443/post?x=1#top": "blog.example.com",
		"http://x.com":  "x.com",
		"x.com/path":    "x.com",
		"EXAMPLE.com.":  "example.com",
		" x.com:8080 ":  "x.com",
		"x.com?next=/y": "x.com",
	} {
		got, ok := validHostname(raw)
		if !ok || got != want {
			t.Fatalf("validHostname(%q) = %q, %v; want %q, true", raw, got, ok, want)
		}
	}
	for _, bad := range []string{"", "localhost", "-bad.example.com", "bad_domain.com", "x.com:notaport", "https://"} {
		if _, ok := validHostname(bad); ok {
			t.Fatalf("%s should be invalid", bad)
		}
	}
}

// Issue #68: the marketing templates page reads a public, sanitized
// catalog — no auth, and no stack/variables/docker image leakage.
func TestPublicTemplates(t *testing.T) {
	h := testServer(t)
	code, body := doJSON(t, h, "GET", "/api/v1/public/templates", "", nil)
	if code != http.StatusOK {
		t.Fatalf("public templates: got %d (%v)", code, body)
	}
	templates, _ := body["templates"].([]any)
	if len(templates) == 0 {
		t.Fatalf("public templates: empty (%v)", body)
	}
	for _, raw := range templates {
		tpl, _ := raw.(map[string]any)
		if tpl["slug"] == "" || tpl["name"] == "" {
			t.Fatalf("public template missing slug/name: %v", tpl)
		}
		for _, leaked := range []string{"stack", "variables", "docker_image", "startup_command"} {
			if _, present := tpl[leaked]; present {
				t.Fatalf("public template leaks %s: %v", leaked, tpl)
			}
		}
	}
	// The full catalog still requires auth.
	code, _ = doJSON(t, h, "GET", "/api/v1/templates", "", nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("authed templates without token: got %d, want 401", code)
	}
}

// Phase 2 routing test with a fake agent on the real WS channel: WordPress
// stack, n8n + domain -> proxy_sync, PostgreSQL private + connection string,
// custom image, env update, domain attach/detach, plan limit.
func TestAppLifecycleWithFakeAgent(t *testing.T) {
	cfg := config.Config{WebOrigin: "http://localhost:3000", SessionTTL: time.Hour,
		JoinTokenTTL: 30 * time.Minute, PanelPublicURL: "http://localhost:8080"}
	st := store.NewMemoryStore()
	srv := New(cfg, st, log.New(io.Discard, "", 0))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	h := srv.Handler()

	_, body := doJSON(t, h, "POST", "/api/v1/auth/register", "", map[string]any{
		"email": "owner@example.com", "password": "password123", "name": "Owner"})
	token, _ := body["token"].(string)
	_, body = doJSON(t, h, "POST", "/api/v1/nodes/join-token", token, map[string]any{"name": "vps1"})
	joinToken, _ := body["join_token"].(string)
	code, body := doJSON(t, h, "POST", "/api/v1/agent/register", "", map[string]any{
		"join_token": joinToken, "hostname": "vps1", "os": "linux", "arch": "amd64",
		"agent_version": "test", "capacity": map[string]any{"cpu_cores": 4, "memory_mb": 8192, "disk_mb": 51200}})
	if code != http.StatusCreated {
		t.Fatalf("agent register %d %v", code, body)
	}
	agentToken, _ := body["agent_token"].(string)
	nodeID, _ := body["node_id"].(string)

	// Create before agent WS connects -> 503 node_offline.
	code, _ = doJSON(t, h, "POST", "/api/v1/apps", token, map[string]any{
		"name": "Blog", "node_id": nodeID, "template_slug": "wordpress"})
	if code != http.StatusServiceUnavailable {
		t.Fatalf("create with offline agent: %d", code)
	}

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/agent/ws"
	header := http.Header{"Authorization": {"Bearer " + agentToken}}
	agentWS, _, err := websocket.DefaultDialer.Dial(wsURL, header)
	if err != nil {
		t.Fatalf("agent ws dial: %v", err)
	}
	defer agentWS.Close()
	commands := make(chan AgentCommand, 64)
	go func() {
		for {
			var cmd AgentCommand
			if err := agentWS.ReadJSON(&cmd); err != nil {
				return
			}
			commands <- cmd
			okTrue := true
			if cmd.Action == "proxy_sync" {
				for _, route := range cmd.Routes {
					_ = agentWS.WriteJSON(AgentMessage{Type: "event", Event: "proxy_result",
						ServerID: route.ServerID, Domain: route.Domain,
						ProxyStatus: "active", CommandID: cmd.CommandID, OK: &okTrue})
				}
				continue
			}
			status := map[string]string{
				"create": "online", "start": "online", "restart": "online",
				"stop": "offline", "kill": "offline", "remove": "offline",
			}[cmd.Action]
			_ = agentWS.WriteJSON(AgentMessage{Type: "event", Event: "command_result",
				ServerID: cmd.Server.ID, Status: status, ContainerID: "fake-main-1",
				CommandID: cmd.CommandID, OK: &okTrue})
			if cmd.Action == "console_input" {
				_ = agentWS.WriteJSON(AgentMessage{Type: "event", Event: "console",
					ServerID: cmd.Server.ID, Line: "echo: " + cmd.Input})
			}
			if cmd.Action == "stats" {
				_ = agentWS.WriteJSON(AgentMessage{Type: "event", Event: "stats",
					ServerID: cmd.Server.ID, Stats: &ServerStats{CPUPercent: 12.5, MemoryMB: 900}})
			}
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	for !srv.hub.AgentOnline(nodeID) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !srv.hub.AgentOnline(nodeID) {
		t.Fatal("agent never came online in hub")
	}
	waitCmd := func(action string) AgentCommand {
		t.Helper()
		timeout := time.After(3 * time.Second)
		for {
			select {
			case cmd := <-commands:
				if cmd.Action == action {
					return cmd
				}
			case <-timeout:
				t.Fatalf("no %s command received", action)
			}
		}
	}

	// Catalog: 10 apps, no Minecraft.
	code, body = doJSON(t, h, "GET", "/api/v1/templates", token, nil)
	if code != 200 || len(body["templates"].([]any)) != 10 {
		t.Fatalf("templates %d %v", code, body)
	}
	// Minecraft create is rejected now.
	code, _ = doJSON(t, h, "POST", "/api/v1/apps", token, map[string]any{
		"name": "MC", "node_id": nodeID, "template_slug": "minecraft-java"})
	if code != http.StatusNotFound {
		t.Fatalf("minecraft create should 404, got %d", code)
	}

	// WordPress stack create.
	code, body = doJSON(t, h, "POST", "/api/v1/apps", token, map[string]any{
		"name": "Blog", "node_id": nodeID, "template_slug": "wordpress"})
	if code != http.StatusCreated {
		t.Fatalf("wordpress create %d %v", code, body)
	}
	app := body["app"].(map[string]any)
	blogID := app["id"].(string)
	if app["port"].(float64) != 20000 || app["category"] != "website" {
		t.Fatalf("unexpected wordpress app: %v", app)
	}
	cmd := waitCmd("create")
	if len(cmd.Server.Services) != 2 {
		t.Fatalf("wordpress services=%d want 2: %+v", len(cmd.Server.Services), cmd.Server)
	}
	var dbSvc, wpSvc ServiceSpec
	for _, svc := range cmd.Server.Services {
		if svc.Name == "db" {
			dbSvc = svc
		}
		if svc.Main {
			wpSvc = svc
		}
	}
	if dbSvc.Image != "mysql:8" || wpSvc.Image != "wordpress:latest" || wpSvc.ContainerPort != 80 {
		t.Fatalf("bad stack: db=%+v wp=%+v", dbSvc, wpSvc)
	}
	if dbSvc.Env["MYSQL_PASSWORD"] == "" || strings.Contains(dbSvc.Env["MYSQL_PASSWORD"], "${") ||
		dbSvc.Env["MYSQL_PASSWORD"] != wpSvc.Env["WORDPRESS_DB_PASSWORD"] {
		t.Fatalf("generated secret not resolved consistently: %v / %v",
			dbSvc.Env["MYSQL_PASSWORD"], wpSvc.Env["WORDPRESS_DB_PASSWORD"])
	}
	// Secret must not leak in get/list responses.
	_, body = doJSON(t, h, "GET", "/api/v1/apps/"+blogID, token, nil)
	if strings.Contains(strings.ToLower(body["app"].(map[string]any)["name"].(string)), "password") {
		t.Fatal("unexpected")
	}
	if _, leaked := body["credentials_once"]; leaked {
		t.Fatal("credentials_once leaked on GET")
	}

	// n8n with domain -> create env has domain, proxy_sync route present.
	code, body = doJSON(t, h, "POST", "/api/v1/apps", token, map[string]any{
		"name": "Flows", "node_id": nodeID, "template_slug": "n8n", "domain": "flows.example.com"})
	if code != http.StatusCreated {
		t.Fatalf("n8n create %d %v", code, body)
	}
	flowsID := body["app"].(map[string]any)["id"].(string)
	if body["dns"] == nil {
		t.Fatal("dns guidance missing")
	}
	cmd = waitCmd("create")
	main := cmd.Server.Services[0]
	if main.Env["N8N_HOST"] != "flows.example.com" || main.Env["WEBHOOK_URL"] != "https://flows.example.com/" {
		t.Fatalf("n8n domain env not resolved: %v", main.Env)
	}
	proxyCmd := waitCmd("proxy_sync")
	found := false
	for _, route := range proxyCmd.Routes {
		if route.Domain == "flows.example.com" && strings.HasSuffix(route.Upstream, "-main:5678") {
			found = true
		}
	}
	if !found {
		t.Fatalf("proxy route missing: %+v", proxyCmd.Routes)
	}
	// Domain status becomes active via proxy_result.
	deadline = time.Now().Add(3 * time.Second)
	for {
		_, body = doJSON(t, h, "GET", "/api/v1/apps/"+flowsID, token, nil)
		domains := body["app"].(map[string]any)["domains"].([]any)
		if len(domains) == 1 && domains[0].(map[string]any)["status"] == "active" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("domain not active: %v", domains)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Duplicate domain on same VPS -> 409.
	code, _ = doJSON(t, h, "POST", "/api/v1/apps/"+blogID+"/domains", token,
		map[string]any{"hostname": "flows.example.com"})
	if code != http.StatusConflict {
		t.Fatalf("duplicate domain: %d", code)
	}
	// Attach + detach a domain on the blog.
	code, _ = doJSON(t, h, "POST", "/api/v1/apps/"+blogID+"/domains", token,
		map[string]any{"hostname": "blog.example.com"})
	if code != http.StatusCreated {
		t.Fatalf("attach domain: %d", code)
	}
	_ = waitCmd("create")     // recreate with domain env
	_ = waitCmd("proxy_sync") // routes updated
	code, _ = doJSON(t, h, "DELETE", "/api/v1/apps/"+blogID+"/domains/blog.example.com", token, nil)
	if code != 200 {
		t.Fatalf("detach domain: %d", code)
	}
	_ = waitCmd("proxy_sync")

	// PostgreSQL: private by default, connection string shown once.
	code, body = doJSON(t, h, "POST", "/api/v1/apps", token, map[string]any{
		"name": "DB", "node_id": nodeID, "template_slug": "postgresql"})
	if code != http.StatusCreated {
		t.Fatalf("postgres create %d %v", code, body)
	}
	dbApp := body["app"].(map[string]any)
	dbID := dbApp["id"].(string)
	if dbApp["port"].(float64) != 0 || dbApp["public_port"] != false {
		t.Fatalf("database must be private by default: %v", dbApp)
	}
	creds, _ := body["credentials_once"].(map[string]any)
	connStr, _ := creds["connection_string"].(string)
	if !strings.HasPrefix(connStr, "postgres://app:") || !strings.Contains(connStr, ":5432/app") {
		t.Fatalf("bad connection string: %q", connStr)
	}
	_ = waitCmd("create")
	// Enable public port -> allocated from the 20000+ range, never the
	// native 5432 (audit #69), recreate sent.
	code, body = doJSON(t, h, "POST", "/api/v1/apps/"+dbID+"/public-port", token,
		map[string]any{"enabled": true})
	if code != 200 || body["app"].(map[string]any)["port"].(float64) < 20000 {
		t.Fatalf("public port enable: %d %v", code, body)
	}
	_ = waitCmd("create")

	// Free plan limit: blog + flows + db = 3, next create 403.
	code, body = doJSON(t, h, "POST", "/api/v1/apps", token, map[string]any{
		"name": "Extra", "node_id": nodeID, "template_slug": "redis"})
	if code != http.StatusForbidden {
		t.Fatalf("4th app on free plan: %d %v", code, body)
	}
	if errObj, _ := body["error"].(map[string]any); errObj["code"] != "plan_limit_exceeded" {
		t.Fatalf("limit error code: %v", body)
	}

	// Env update recreates with new values; generated keys rejected.
	code, _ = doJSON(t, h, "PUT", "/api/v1/apps/"+flowsID+"/env", token,
		map[string]any{"env": map[string]any{"GENERIC_TIMEZONE": "UTC", "encryption_key": "hack"}})
	if code != http.StatusBadRequest {
		t.Fatalf("generated env key must be rejected: %d", code)
	}
	code, body = doJSON(t, h, "PUT", "/api/v1/apps/"+flowsID+"/env", token,
		map[string]any{"env": map[string]any{"GENERIC_TIMEZONE": "UTC"}})
	if code != 200 || body["applied"] != true {
		t.Fatalf("env update: %d %v", code, body)
	}
	cmd = waitCmd("create")
	if cmd.Server.Services[0].Env["GENERIC_TIMEZONE"] != "UTC" {
		t.Fatalf("env not applied in recreate spec: %v", cmd.Server.Services[0].Env)
	}

	// Console + power + stats still work on the main service. The
	// browser socket takes a single-use ticket, never the session token.
	code, body = doJSON(t, h, "POST", "/api/v1/ws-ticket", token,
		map[string]any{"purpose": "console", "server_id": blogID})
	if code != http.StatusCreated {
		t.Fatalf("ws-ticket: %d %v", code, body)
	}
	wsTicket, _ := body["ticket"].(string)
	consoleWS, _, err := websocket.DefaultDialer.Dial(
		"ws"+strings.TrimPrefix(ts.URL, "http")+"/api/v1/apps/"+blogID+"/console?ticket="+wsTicket,
		http.Header{"Origin": {"http://localhost:3000"}})
	if err != nil {
		t.Fatalf("console dial: %v", err)
	}
	defer consoleWS.Close()
	_ = consoleWS.WriteJSON(map[string]string{"type": "input", "input": "hello"})
	_ = consoleWS.SetReadDeadline(time.Now().Add(3 * time.Second))
	sawEcho := false
	for !sawEcho {
		var msg AgentMessage
		if err := consoleWS.ReadJSON(&msg); err != nil {
			t.Fatalf("console read: %v", err)
		}
		if msg.Event == "console" && strings.Contains(msg.Line, "hello") {
			sawEcho = true
		}
	}
	code, _ = doJSON(t, h, "POST", "/api/v1/apps/"+blogID+"/power", token,
		map[string]any{"action": "stop"})
	if code != http.StatusAccepted {
		t.Fatalf("power stop %d", code)
	}
	_ = waitCmd("stop")

	// Ownership + delete.
	_, body = doJSON(t, h, "POST", "/api/v1/auth/register", "", map[string]any{
		"email": "other@example.com", "password": "password123", "name": "Other"})
	otherToken, _ := body["token"].(string)
	code, _ = doJSON(t, h, "GET", "/api/v1/apps/"+blogID, otherToken, nil)
	if code != http.StatusNotFound {
		t.Fatalf("foreign app visible: %d", code)
	}
	code, body = doJSON(t, h, "DELETE", "/api/v1/apps/"+blogID, token, nil)
	if code != 200 || body["agent_notified"] != true {
		t.Fatalf("delete %d %v", code, body)
	}
	_ = waitCmd("remove")

	// Custom image app (slot freed by delete).
	code, body = doJSON(t, h, "POST", "/api/v1/apps", token, map[string]any{
		"name": "Custom", "node_id": nodeID, "custom_image": "traefik/whoami:latest",
		"container_port": 80, "env": map[string]any{"WHOAMI_NAME": "zone"}})
	if code != http.StatusCreated {
		t.Fatalf("custom create %d %v", code, body)
	}
	cmd = waitCmd("create")
	if len(cmd.Server.Services) != 1 || cmd.Server.Services[0].Image != "traefik/whoami:latest" ||
		cmd.Server.Services[0].Env["WHOAMI_NAME"] != "zone" {
		t.Fatalf("bad custom spec: %+v", cmd.Server.Services)
	}

	actions := map[string]bool{}
	for _, e := range st.AuditEntries() {
		actions[e.Action] = true
	}
	for _, want := range []string{"server.create", "server.power.stop", "server.delete",
		"domain.attach", "domain.detach", "server.env.update", "server.public_port"} {
		if !actions[want] {
			t.Fatalf("audit missing %s (have %v)", want, actions)
		}
	}
}
