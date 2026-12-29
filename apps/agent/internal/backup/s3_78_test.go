package backup

// Audit #78: S3 endpoint SSRF guards.

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestS3EndpointGuards78(t *testing.T) {
	base := S3Config{Bucket: "backups", AccessKey: "a", SecretKey: "s"}
	bad := []string{
		"http://s3.example.com",            // cleartext off-loopback
		"http://192.168.1.5:9000",          // LAN cleartext
		"https://169.254.169.254",          // cloud metadata
		"http://169.254.169.254/latest",    // metadata cleartext
		"https://[fd00:ec2::254]",          // IMDS v6
		"https://100.100.100.200",          // Alibaba metadata
		"https://user:pass@s3.example.com", // embedded credentials
		"https://s3.example.com?x=1",       // query
	}
	for _, ep := range bad {
		cfg := base
		cfg.Endpoint = ep
		if err := cfg.validate(); err == nil {
			t.Errorf("endpoint %q accepted", ep)
		}
	}
	good := []string{
		"", "https://s3.amazonaws.com", "https://minio.example.com:9000",
		"http://127.0.0.1:9000", "http://localhost:9000", "https://10.0.0.5:9000",
	}
	for _, ep := range good {
		cfg := base
		cfg.Endpoint = ep
		if err := cfg.validate(); err != nil {
			t.Errorf("endpoint %q rejected: %v", ep, err)
		}
	}
	for _, bucket := range []string{"ab", "Bad_Bucket", "-backups", "backups-", "a..b", "1.2.3.4", "back/ups"} {
		cfg := base
		cfg.Bucket = bucket
		if err := cfg.validate(); err == nil {
			t.Errorf("bucket %q accepted", bucket)
		}
	}
	for _, key := range []string{"", "/etc/passwd", "a/../b", "a/./b", `a\b`, "a\x00b"} {
		if err := validateObjectKey(key); err == nil {
			t.Errorf("key %q accepted", key)
		}
	}
	if err := validateObjectKey("omeluvo/app-1/backup-1.tar.gz"); err != nil {
		t.Errorf("legit key rejected: %v", err)
	}
}

func TestS3GuardedDialBlocksMetadata78(t *testing.T) {
	for _, ip := range []string{"169.254.169.254", "fe80::1", "0.0.0.0", "100.100.100.200"} {
		if !blockedS3IP(net.ParseIP(ip)) {
			t.Errorf("%s not blocked", ip)
		}
	}
	for _, ip := range []string{"127.0.0.1", "10.0.0.5", "192.168.1.5", "8.8.8.8"} {
		if blockedS3IP(net.ParseIP(ip)) {
			t.Errorf("%s wrongly blocked", ip)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := guardedDialContext(ctx, "tcp", "169.254.169.254:80"); err == nil ||
		!strings.Contains(err.Error(), "blocked") {
		t.Fatalf("metadata dial not blocked: %v", err)
	}
}

func TestS3CrossHostRedirectRefused78(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer other.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/stolen", http.StatusTemporaryRedirect)
	}))
	defer redir.Close()
	cfg := S3Config{Endpoint: redir.URL, Bucket: "backups", AccessKey: "a", SecretKey: "s"}
	err := cfg.Put(context.Background(), "omeluvo/a/b.tar.gz", strings.NewReader("x"), 1)
	if err == nil || !strings.Contains(err.Error(), "cross-host") {
		t.Fatalf("cross-host redirect not refused: %v", err)
	}
}
