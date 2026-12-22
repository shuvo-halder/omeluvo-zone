package docker

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDocker serves the Engine API subset on a unix socket and records calls.
type fakeDocker struct {
	mu       sync.Mutex
	calls    []string
	create   map[string]any
	stdinGot string
}

func (f *fakeDocker) handler() http.Handler {
	mux := http.NewServeMux()
	record := func(r *http.Request) {
		f.mu.Lock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
	}
	mux.HandleFunc("/_ping", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		io.WriteString(w, "OK")
	})
	mux.HandleFunc("/images/", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"message":"no such image"}`)
			return
		}
		io.WriteString(w, "{\"status\":\"Pulling\"}\n{\"status\":\"Done\"}\n")
	})
	mux.HandleFunc("/containers/create", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		_ = json.Unmarshal(body, &f.create)
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"Id":"fakecontainer123"}`)
	})
	mux.HandleFunc("/containers/", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		switch {
		case strings.HasSuffix(r.URL.Path, "/json"):
			if strings.Contains(r.URL.Path, "oz-") {
				w.WriteHeader(http.StatusNotFound)
				io.WriteString(w, `{"message":"no such container"}`)
				return
			}
			io.WriteString(w, `{"Id":"fakecontainer123","State":{"Status":"running","Running":true}}`)
		case strings.HasSuffix(r.URL.Path, "/logs"):
			// Two multiplexed frames: stdout + stderr.
			for _, frame := range []struct {
				stream byte
				text   string
			}{{1, "[Server] Done (1.2s)!\n"}, {2, "[Server] warn line\npartial"}} {
				header := make([]byte, 8)
				header[0] = frame.stream
				binary.BigEndian.PutUint32(header[4:8], uint32(len(frame.text)))
				w.Write(header)
				io.WriteString(w, frame.text)
			}
		case strings.HasSuffix(r.URL.Path, "/stats"):
			io.WriteString(w, `{"cpu_stats":{"cpu_usage":{"total_usage":200000000},"system_cpu_usage":1000000000,"online_cpus":2},
				"precpu_stats":{"cpu_usage":{"total_usage":100000000},"system_cpu_usage":500000000},
				"memory_stats":{"usage":1048576000,"limit":2147483648,"stats":{"cache":104857600}},
				"networks":{"eth0":{"rx_bytes":1048576,"tx_bytes":2097152}}}`)
		case strings.HasSuffix(r.URL.Path, "/attach"):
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
			fmt.Fprintf(buf, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			buf.Flush()
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			data, _ := io.ReadAll(buf)
			f.mu.Lock()
			f.stdinGot = string(data)
			f.mu.Unlock()
		default: // start/stop/restart/kill/remove
			w.WriteHeader(http.StatusNoContent)
		}
	})
	mux.HandleFunc("/volumes/", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func TestDockerClientAgainstFakeDaemon(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "docker.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeDocker{}
	server := &http.Server{Handler: fake.handler()}
	go server.Serve(ln)
	defer server.Close()
	defer os.Remove(sock)

	client := New(sock)
	ctx := context.Background()
	if err := client.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if err := client.EnsureImage(ctx, "wordpress:latest"); err != nil {
		t.Fatalf("EnsureImage: %v", err)
	}
	spec := Spec{ServerID: "11111111-2222-4333-8444-555555555555", Name: "Blog",
		ContainerName: "oz-1111111122224333-wordpress",
		Image:         "wordpress:latest", Env: map[string]string{"WORDPRESS_DB_HOST": "db:3306"},
		MemoryMB: 1024, CPULimit: 150, Port: 20000, ContainerPort: 80, Protocol: "tcp",
		Volumes: []VolumeBind{{Volume: "oz-1111111122224333-wp-content", Mount: "/var/www/html/wp-content"}},
		Network: "oz-1111111122224333-net", Alias: "wordpress",
		ProxyNetwork: "oz-proxy", ProxyAlias: "oz-1111111122224333-main"}
	id, err := client.Create(ctx, spec)
	if err != nil || id != "fakecontainer123" {
		t.Fatalf("Create: id=%s err=%v", id, err)
	}
	// Verify create payload: limits, caps, port, volume, MEMORY env.
	fake.mu.Lock()
	payload := fake.create
	fake.mu.Unlock()
	host := payload["HostConfig"].(map[string]any)
	if host["Memory"].(float64) != 1024*1024*1024 {
		t.Fatalf("memory limit: %v", host["Memory"])
	}
	if host["NanoCpus"].(float64) != 150*10_000_000 {
		t.Fatalf("nano cpus: %v", host["NanoCpus"])
	}
	if fmt.Sprint(host["CapDrop"]) != "[ALL]" {
		t.Fatalf("capdrop: %v", host["CapDrop"])
	}
	binds := fmt.Sprint(host["Binds"])
	if !strings.Contains(binds, "wp-content:/var/www/html/wp-content") {
		t.Fatalf("binds: %s", binds)
	}
	env := fmt.Sprint(payload["Env"])
	if !strings.Contains(env, "WORDPRESS_DB_HOST=db:3306") {
		t.Fatalf("env: %s", env)
	}
	portBindings := fmt.Sprint(host["PortBindings"])
	if !strings.Contains(portBindings, "20000") || !strings.Contains(portBindings, "80/tcp") {
		t.Fatalf("port bindings: %s", portBindings)
	}

	networking := fmt.Sprint(payload["NetworkingConfig"])
	if !strings.Contains(networking, "oz-proxy") || !strings.Contains(networking, "oz-1111111122224333-main") {
		t.Fatalf("networking: %s", networking)
	}
	// Private container (database): no host port binding.
	priv := CreatePayload(Spec{ServerID: spec.ServerID, Image: "postgres:16", ContainerPort: 5432})
	privHost := priv["HostConfig"].(map[string]any)
	if fmt.Sprint(privHost["PortBindings"]) != "map[]" {
		t.Fatalf("private port bindings: %v", privHost["PortBindings"])
	}

	if err := client.Start(ctx, id); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, status, err := client.Inspect(ctx, id); err != nil || status != "running" {
		t.Fatalf("Inspect: %s %v", status, err)
	}
	var lines []string
	if err := client.StreamLogs(ctx, id, 100, func(l string) { lines = append(lines, l) }); err != nil {
		t.Fatalf("StreamLogs: %v", err)
	}
	if len(lines) != 3 || !strings.Contains(lines[0], "Done") || lines[2] != "partial" {
		t.Fatalf("log lines: %q", lines)
	}
	if err := client.SendStdin(ctx, id, "say hello"); err != nil {
		t.Fatalf("SendStdin: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	fake.mu.Lock()
	stdin := fake.stdinGot
	fake.mu.Unlock()
	if stdin != "say hello\n" {
		t.Fatalf("stdin got %q", stdin)
	}
	stats, err := client.Stats(ctx, id)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.CPUPercent < 39 || stats.CPUPercent > 41 || stats.MemoryMB < 899 || stats.MemoryMB > 901 {
		t.Fatalf("stats: %+v", stats)
	}
	for _, op := range []func() error{
		func() error { return client.Stop(ctx, id, 30) },
		func() error { return client.Restart(ctx, id, 30) },
		func() error { return client.Kill(ctx, id) },
		func() error { return client.Remove(ctx, id, true) },
		func() error { return client.RemoveVolumeByServer(ctx, spec.ServerID) },
	} {
		if err := op(); err != nil {
			t.Fatalf("lifecycle op: %v", err)
		}
	}
	fake.mu.Lock()
	calls := strings.Join(fake.calls, "\n")
	fake.mu.Unlock()
	for _, want := range []string{"/images/create", "/containers/create", "/start", "/stop", "/restart", "/kill", "/volumes/"} {
		if !strings.Contains(calls, want) {
			t.Fatalf("missing docker call %s in:\n%s", want, calls)
		}
	}
}
