package docker

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// #70 pull policy always + MemorySwap + cgroup v2 stats.

type pullFake struct {
	mu       sync.Mutex
	present  bool
	pullErr  bool
	pulls    int
	inspects int
}

func (f *pullFake) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/images/create", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.pulls++
		fail := f.pullErr
		f.mu.Unlock()
		if fail {
			io.WriteString(w, "{\"error\":\"registry unreachable\"}\n")
			return
		}
		io.WriteString(w, "{\"status\":\"Done\"}\n")
	})
	mux.HandleFunc("/images/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.inspects++
		present := f.present
		f.mu.Unlock()
		if !present {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"message":"no such image"}`)
			return
		}
		io.WriteString(w, `{"Id":"sha256:abc"}`)
	})
	return mux
}

func pullClient(t *testing.T, f *pullFake) *Client {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "docker.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: f.handler()}
	go server.Serve(ln)
	t.Cleanup(func() { server.Close(); os.Remove(sock) })
	return New(sock)
}

func TestPullImageAlways(t *testing.T) {
	ctx := context.Background()
	// Present locally: PullImage still pulls (mutable tag refresh),
	// EnsureImage does not.
	f := &pullFake{present: true}
	c := pullClient(t, f)
	if err := c.EnsureImage(ctx, "wordpress:latest"); err != nil {
		t.Fatal(err)
	}
	if f.pulls != 0 {
		t.Fatalf("EnsureImage pulled a present image (%d pulls)", f.pulls)
	}
	if err := c.PullImage(ctx, "wordpress:latest"); err != nil {
		t.Fatal(err)
	}
	if f.pulls != 1 {
		t.Fatalf("PullImage must always pull, got %d pulls", f.pulls)
	}
	// Locally built git image: never pulled from a registry.
	if err := c.PullImage(ctx, "oz-git-abc123:latest"); err != nil {
		t.Fatal(err)
	}
	if f.pulls != 1 {
		t.Fatalf("oz-git image must not be pulled, got %d pulls", f.pulls)
	}
	// Registry down + local copy present: fall back to local.
	f2 := &pullFake{present: true, pullErr: true}
	if err := pullClient(t, f2).PullImage(ctx, "wordpress:latest"); err != nil {
		t.Fatalf("pull failure with local copy must fall back: %v", err)
	}
	// Registry down + no local copy: error surfaces.
	f3 := &pullFake{present: false, pullErr: true}
	if err := pullClient(t, f3).PullImage(ctx, "wordpress:latest"); err == nil {
		t.Fatal("pull failure without local copy must error")
	}
}

func TestCreatePayloadMemorySwapEqualsMemory(t *testing.T) {
	payload := CreatePayload(Spec{ServerID: "s1", Image: "nginx", MemoryMB: 512})
	host := payload["HostConfig"].(map[string]any)
	if host["Memory"] != int64(512*1024*1024) || host["MemorySwap"] != host["Memory"] {
		t.Fatalf("Memory=%v MemorySwap=%v, want equal 512MiB", host["Memory"], host["MemorySwap"])
	}
}

func TestParseStatsCgroupV2(t *testing.T) {
	// cgroup v2: inactive_file instead of cache, no system_cpu_usage,
	// no online_cpus. 0.5s CPU over 1s wall = 50% of one core.
	body := []byte(`{"read":"2026-12-27T10:00:01Z","preread":"2026-12-27T10:00:00Z",
		"cpu_stats":{"cpu_usage":{"total_usage":1500000000},"system_cpu_usage":0},
		"precpu_stats":{"cpu_usage":{"total_usage":1000000000},"system_cpu_usage":0},
		"memory_stats":{"usage":1048576000,"limit":2147483648,"stats":{"inactive_file":104857600}},
		"networks":{"eth0":{"rx_bytes":1048576,"tx_bytes":2097152}}}`)
	st, err := parseStats(body)
	if err != nil {
		t.Fatal(err)
	}
	if st.CPUPercent < 49 || st.CPUPercent > 51 {
		t.Fatalf("v2 cpu percent: %+v", st)
	}
	if st.MemoryMB < 899 || st.MemoryMB > 901 {
		t.Fatalf("v2 memory (inactive_file subtracted): %+v", st)
	}
}

func TestParseStatsCgroupV1Unchanged(t *testing.T) {
	body := []byte(`{"cpu_stats":{"cpu_usage":{"total_usage":200000000},"system_cpu_usage":1000000000,"online_cpus":2},
		"precpu_stats":{"cpu_usage":{"total_usage":100000000},"system_cpu_usage":500000000},
		"memory_stats":{"usage":1048576000,"limit":2147483648,"stats":{"cache":104857600}},
		"networks":{}}`)
	st, err := parseStats(body)
	if err != nil {
		t.Fatal(err)
	}
	if st.CPUPercent < 39 || st.CPUPercent > 41 || st.MemoryMB < 899 || st.MemoryMB > 901 {
		t.Fatalf("v1 stats regressed: %+v", st)
	}
}
