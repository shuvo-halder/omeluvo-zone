package channel

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/omeluvo-zone/agent/internal/docker"
)

// fakeDaemon records Engine API calls and tracks created containers.
type fakeDaemon struct {
	mu         sync.Mutex
	calls      []string
	creates    map[string]map[string]any // container name -> payload
	containers map[string]bool           // name -> running
	networks   map[string]bool
	volumeRoot string // host dir returned as volume mountpoints (Phase 3)
	health     string // health status reported by inspect (audit #13)
	builds     []string
	buildTar   []byte
}

func newFakeDaemon(t *testing.T) (*fakeDaemon, *docker.Client) {
	t.Helper()
	f := &fakeDaemon{
		health:  "healthy",
		creates: map[string]map[string]any{}, containers: map[string]bool{},
		networks: map[string]bool{},
	}
	mux := http.NewServeMux()
	record := func(r *http.Request) {
		f.mu.Lock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
	}
	mux.HandleFunc("/_ping", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "OK") })
	mux.HandleFunc("/images/", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		if r.Method == http.MethodGet {
			io.WriteString(w, `{"Id":"img"}`) // already present
			return
		}
		io.WriteString(w, "{}\n")
	})
	mux.HandleFunc("/networks/create", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		var body struct{ Name string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.networks[body.Name] = true
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"Id":"net1"}`)
	})
	mux.HandleFunc("/networks/", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		name := strings.TrimPrefix(r.URL.Path, "/networks/")
		f.mu.Lock()
		exists := f.networks[name]
		if r.Method == http.MethodDelete {
			delete(f.networks, name)
		}
		f.mu.Unlock()
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !exists {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		io.WriteString(w, `{"Id":"net1"}`)
	})
	mux.HandleFunc("/containers/create", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		name := r.URL.Query().Get("name")
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		f.mu.Lock()
		f.creates[name] = payload
		f.containers[name] = false
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"Id":"id-`+name+`"}`)
	})
	mux.HandleFunc("/containers/", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/containers/"), "/")
		name := parts[0]
		if strings.HasPrefix(name, "id-") {
			name = strings.TrimPrefix(name, "id-")
		}
		action := ""
		if len(parts) > 1 {
			action = parts[1]
		}
		f.mu.Lock()
		running, exists := f.containers[name]
		switch action {
		case "start", "restart":
			f.containers[name] = true
		case "stop", "kill":
			f.containers[name] = false
		case "":
			if r.Method == http.MethodDelete {
				delete(f.containers, name)
			}
		}
		f.mu.Unlock()
		switch action {
		case "json":
			if !exists {
				w.WriteHeader(http.StatusNotFound)
				io.WriteString(w, `{"message":"no such container"}`)
				return
			}
			status := "exited"
			if running {
				status = "running"
			}
			f.mu.Lock()
			health := f.health
			f.mu.Unlock()
			io.WriteString(w, `{"Id":"id-`+name+`","Name":"/`+name+`","Config":{"Image":"fake:latest","Labels":{}},"State":{"Status":"`+status+`","Running":`+
				map[bool]string{true: "true", false: "false"}[running]+
				`,"Health":{"Status":"`+health+`"}},"NetworkSettings":{"Networks":{"oz-net":{"IPAddress":"172.20.0.2"}}}}`)
		case "logs":
			// Immediate EOF: log stream ends, status re-emitted.
		case "stats":
			io.WriteString(w, `{"cpu_stats":{"cpu_usage":{"total_usage":2},"system_cpu_usage":10,"online_cpus":1},
				"precpu_stats":{"cpu_usage":{"total_usage":1},"system_cpu_usage":5},
				"memory_stats":{"usage":104857600,"limit":1073741824,"stats":{}}}`)
		case "exec":
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"Id":"exec1"}`)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	mux.HandleFunc("/volumes/", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		if r.Method == http.MethodGet && f.volumeRoot != "" {
			name := strings.TrimPrefix(r.URL.Path, "/volumes/")
			dir := filepath.Join(f.volumeRoot, name)
			_ = os.MkdirAll(dir, 0o755)
			io.WriteString(w, `{"Name":"`+name+`","Mountpoint":"`+dir+`"}`)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/build", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.builds = append(f.builds, r.URL.Query().Get("t"))
		f.buildTar = body
		f.mu.Unlock()
		io.WriteString(w, "{\"stream\":\"Step 1/5 : FROM node:20-alpine\\n\"}\n{\"stream\":\"Successfully built abc123\\n\"}\n")
	})
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		io.WriteString(w, `[]`)
	})
	mux.HandleFunc("/exec/", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		if strings.HasSuffix(r.URL.Path, "/json") {
			io.WriteString(w, `{"Running":false,"ExitCode":0}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/start") {
			hj, ok := w.(http.Hijacker)
			if !ok {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			conn, buf, err := hj.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			buf.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			payload := []byte("hello-exec\n")
			header := []byte{1, 0, 0, 0, 0, 0, 0, byte(len(payload))}
			buf.Write(header)
			buf.Write(payload)
			buf.Flush()
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	sock := filepath.Join(t.TempDir(), "docker.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: mux}
	go server.Serve(ln)
	t.Cleanup(func() { server.Close(); os.Remove(sock) })
	return f, docker.New(sock)
}

func wordpressSpec() ServerSpec {
	return ServerSpec{
		ID: "11111111-2222-4333-8444-555555555555", Name: "Blog",
		MemoryMB: 1024, CPULimit: 100, Port: 20000, ContainerPort: 80, Protocol: "tcp",
		Services: []ServiceSpec{
			{Name: "db", Image: "mysql:8",
				Env:     map[string]string{"MYSQL_PASSWORD": "secret1"},
				Volumes: []VolumeDef{{Name: "db-data", Mount: "/var/lib/mysql"}}},
			{Name: "wordpress", Image: "wordpress:latest", Main: true, ContainerPort: 80,
				DependsOn: []string{"db"},
				Env:       map[string]string{"WORDPRESS_DB_HOST": "db:3306"},
				Volumes:   []VolumeDef{{Name: "wp-content", Mount: "/var/www/html/wp-content"}}},
		},
	}
}

func TestStackLifecycleAgainstFakeDaemon(t *testing.T) {
	fake, client := newFakeDaemon(t)
	var mu sync.Mutex
	var events []Message
	mgr := NewManager(client, slog.New(slog.NewTextHandler(io.Discard, nil)),
		func(msg Message) { mu.Lock(); events = append(events, msg); mu.Unlock() })
	ctx := context.Background()
	spec := wordpressSpec()

	mgr.Handle(ctx, Command{Action: "create", Server: spec})
	fake.mu.Lock()
	creates := fake.creates
	networks := fake.networks
	fake.mu.Unlock()
	if len(creates) != 2 {
		t.Fatalf("created %d containers want 2: %v", len(creates), creates)
	}
	if !networks["oz-proxy"] || !networks["oz-1111111122224333-net"] {
		t.Fatalf("networks missing: %v", networks)
	}
	dbPayload := creates["oz-1111111122224333-db"]
	wpPayload := creates["oz-1111111122224333-wordpress"]
	if dbPayload == nil || wpPayload == nil {
		t.Fatalf("container names wrong: %v", creates)
	}
	// DB: no host port; main: host 20000 -> container 80, proxy alias.
	dbHost := dbPayload["HostConfig"].(map[string]any)
	if len(dbHost["PortBindings"].(map[string]any)) != 0 {
		t.Fatalf("db must not publish ports: %v", dbHost["PortBindings"])
	}
	wpHost := wpPayload["HostConfig"].(map[string]any)
	if !strings.Contains(jsonString(wpHost["PortBindings"]), "20000") {
		t.Fatalf("wp port bindings: %v", wpHost["PortBindings"])
	}
	if !strings.Contains(jsonString(wpPayload["NetworkingConfig"]), "oz-1111111122224333-main") {
		t.Fatalf("wp proxy alias missing: %v", wpPayload["NetworkingConfig"])
	}
	if !strings.Contains(jsonString(dbPayload["HostConfig"]), "db-data:/var/lib/mysql") {
		t.Fatalf("db volume missing: %v", dbPayload["HostConfig"])
	}
	mu.Lock()
	last := events[len(events)-1]
	mu.Unlock()
	if last.Event != "command_result" || last.Status != "online" || last.OK == nil || !*last.OK {
		t.Fatalf("create result: %+v", last)
	}

	// Stop -> offline, start -> online.
	mgr.Handle(ctx, Command{Action: "stop", Server: spec})
	mgr.Handle(ctx, Command{Action: "start", Server: spec})
	mu.Lock()
	statuses := []string{}
	for _, e := range events {
		if e.Event == "command_result" {
			statuses = append(statuses, e.Status)
		}
	}
	mu.Unlock()
	if strings.Join(statuses, ",") != "online,offline,online" {
		t.Fatalf("statuses: %v", statuses)
	}

	// Remove: containers + volumes + app network deleted.
	mgr.Handle(ctx, Command{Action: "remove", Server: spec})
	fake.mu.Lock()
	calls := strings.Join(fake.calls, "\n")
	remaining := len(fake.containers)
	fake.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("containers remain: %d", remaining)
	}
	for _, want := range []string{"DELETE /volumes/oz-1111111122224333-db-data",
		"DELETE /volumes/oz-1111111122224333-wp-content",
		"DELETE /networks/oz-1111111122224333-net"} {
		if !strings.Contains(calls, want) {
			t.Fatalf("missing %s in:\n%s", want, calls)
		}
	}
}

func jsonString(v any) string {
	data, _ := json.Marshal(v)
	return string(data)
}

func TestProxySyncCaddyConfigAndConflict(t *testing.T) {
	fake, client := newFakeDaemon(t)

	var loaded []byte
	admin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/load" {
			loaded, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer admin.Close()

	var mu sync.Mutex
	var events []Message
	mgr := NewManager(client, slog.New(slog.NewTextHandler(io.Discard, nil)),
		func(msg Message) { mu.Lock(); events = append(events, msg); mu.Unlock() })
	mgr.proxyAdminURL = admin.URL
	mgr.portFree = func(int) bool { return true }

	routes := []ProxyRoute{{Domain: "flows.example.com",
		Upstream: "oz-1111111122224333-main:5678", ServerID: "11111111-2222-4333-8444-555555555555"}}
	mgr.Handle(context.Background(), Command{Action: "proxy_sync", Routes: routes,
		Server: ServerSpec{ID: routes[0].ServerID}})

	if !strings.Contains(string(loaded), "flows.example.com") ||
		!strings.Contains(string(loaded), "oz-1111111122224333-main:5678") {
		t.Fatalf("caddy config missing route: %s", loaded)
	}
	fake.mu.Lock()
	proxyPayload := fake.creates["oz-proxy"]
	fake.mu.Unlock()
	if proxyPayload == nil {
		t.Fatal("caddy proxy container not created")
	}
	bindings := jsonString(proxyPayload["HostConfig"].(map[string]any)["PortBindings"])
	for _, want := range []string{`"HostPort":"80"`, `"HostPort":"443"`} {
		if !strings.Contains(bindings, want) {
			t.Fatalf("proxy bindings missing %s: %s", want, bindings)
		}
	}
	if strings.Contains(bindings, "2019") {
		t.Fatalf("caddy admin port must not be published (#62 unix socket): %s", bindings)
	}
	mu.Lock()
	foundActive := false
	for _, e := range events {
		if e.Event == "proxy_result" && e.ProxyStatus == "active" {
			foundActive = true
		}
	}
	mu.Unlock()
	if !foundActive {
		t.Fatalf("proxy_result active not emitted: %+v", events)
	}

	// Conflict: fresh manager/daemon, port 80 busy -> clear error, no proxy.
	fake2, client2 := newFakeDaemon(t)
	events = nil
	mgr2 := NewManager(client2, slog.New(slog.NewTextHandler(io.Discard, nil)),
		func(msg Message) { mu.Lock(); events = append(events, msg); mu.Unlock() })
	mgr2.proxyAdminURL = admin.URL
	mgr2.portFree = func(port int) bool { return port != 80 }
	mgr2.Handle(context.Background(), Command{Action: "proxy_sync", Routes: routes,
		Server: ServerSpec{ID: routes[0].ServerID}})
	fake2.mu.Lock()
	proxyCreated := fake2.creates["oz-proxy"] != nil
	fake2.mu.Unlock()
	if proxyCreated {
		t.Fatal("proxy must not be created when 80 is busy")
	}
	mu.Lock()
	defer mu.Unlock()
	foundErr := false
	for _, e := range events {
		if e.Event == "proxy_result" && e.ProxyStatus == "error" &&
			strings.Contains(e.Error, "port 80 is already in use") {
			foundErr = true
		}
	}
	if !foundErr {
		t.Fatalf("conflict error not reported: %+v", events)
	}
}

func TestBuildCaddyConfig(t *testing.T) {
	cfg := BuildCaddyConfig([]ProxyRoute{{Domain: "a.example.com", Upstream: "oz-x-main:80"}})
	data := jsonString(cfg)
	for _, want := range []string{"a.example.com", "oz-x-main:80", ":443", "reverse_proxy", "unix//config/caddy-admin.sock"} {
		if !strings.Contains(data, want) {
			t.Fatalf("config missing %s: %s", want, data)
		}
	}
	if strings.Contains(data, "0.0.0.0:2019") {
		t.Fatalf("caddy admin must not listen on TCP (#62): %s", data)
	}
}

// #49: backoff resets after a stable session, grows after short ones.
func TestNextBackoff(t *testing.T) {
	if got := nextBackoff(60*time.Second, 5*time.Minute); got != time.Second {
		t.Fatalf("stable session must reset backoff, got %v", got)
	}
	if got := nextBackoff(time.Second, time.Second); got != 2*time.Second {
		t.Fatalf("short session must grow backoff, got %v", got)
	}
	if got := nextBackoff(60*time.Second, time.Second); got != 60*time.Second {
		t.Fatalf("backoff must cap at 60s, got %v", got)
	}
}

// #49: a half-open connection (panel accepts, then silence — no pong,
// no messages) must be torn down and redialed, not block forever.
func TestRunRedialsHalfOpenConnection(t *testing.T) {
	oldRead, oldPing := wsReadTimeout, wsPingInterval
	wsReadTimeout, wsPingInterval = 600*time.Millisecond, 200*time.Millisecond
	defer func() { wsReadTimeout, wsPingInterval = oldRead, oldPing }()

	var dials atomic.Int32
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		dials.Add(1)
		defer ws.Close()
		time.Sleep(10 * time.Second) // silence: never read, never pong
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		_ = Run(ctx, Config{PanelURL: srv.URL, AgentToken: "tok", DockerSocket: "/nonexistent.sock"},
			slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	// Wait for Run to fully exit before restoring the timer vars
	// (deferred restore raced the heartbeat goroutine, #78).
	defer func() {
		cancel()
		<-runDone
	}()
	deadline := time.Now().Add(7 * time.Second)
	for time.Now().Before(deadline) {
		if dials.Load() >= 2 {
			return // redialed after read deadline
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("agent did not redial half-open connection; dials=%d", dials.Load())
}
