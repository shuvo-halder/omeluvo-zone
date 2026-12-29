package backup

// Audit #10: fake-S3 multipart upload (initiate/parts/complete,
// retry, abort-on-failure), single-PUT for small objects, presigned
// GET, and clear credential/endpoint errors.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeS3 struct {
	mu        sync.Mutex
	initiates int
	parts     map[int][]byte
	partCalls map[int]int
	completed string
	aborts    int
	puts      int
	putBody   []byte
	// failPartOnce: part number -> fail this many times with 500.
	failPartOnce map[int]int
	// failPartAlways: part number -> always 403 InvalidAccessKeyId.
	failPartAlways map[int]bool
}

func (f *fakeS3) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		q := r.URL.Query()
		switch {
		case r.Method == http.MethodPost && q.Has("uploads"):
			f.initiates++
			fmt.Fprint(w, `<?xml version="1.0"?><InitiateMultipartUploadResult><Bucket>b</Bucket><Key>k</Key><UploadId>upload-1</UploadId></InitiateMultipartUploadResult>`)
		case r.Method == http.MethodPut && q.Get("partNumber") != "":
			var n int
			fmt.Sscanf(q.Get("partNumber"), "%d", &n)
			f.partCalls[n]++
			body, _ := io.ReadAll(r.Body)
			if f.failPartAlways[n] {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `<Error><Code>InvalidAccessKeyId</Code><Message>bad key</Message></Error>`)
				return
			}
			if f.failPartOnce[n] > 0 {
				f.failPartOnce[n]--
				w.WriteHeader(http.StatusInternalServerError)
				fmt.Fprint(w, `<Error><Code>InternalError</Code><Message>try again</Message></Error>`)
				return
			}
			f.parts[n] = body
			w.Header().Set("ETag", fmt.Sprintf(`"etag-%d"`, n))
		case r.Method == http.MethodPost && q.Get("uploadId") != "":
			body, _ := io.ReadAll(r.Body)
			f.completed = string(body)
			fmt.Fprint(w, `<CompleteMultipartUploadResult><Location>x</Location></CompleteMultipartUploadResult>`)
		case r.Method == http.MethodDelete && q.Get("uploadId") != "":
			f.aborts++
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut:
			f.puts++
			f.putBody, _ = io.ReadAll(r.Body)
		default:
			t := &testing.T{}
			_ = t
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `<Error><Code>BadRequest</Code><Message>%s %s</Message></Error>`, r.Method, r.URL)
		}
	})
}

func newFakeS3(t *testing.T) (*fakeS3, S3Config) {
	t.Helper()
	f := &fakeS3{
		parts: map[int][]byte{}, partCalls: map[int]int{},
		failPartOnce: map[int]int{}, failPartAlways: map[int]bool{},
	}
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	return f, S3Config{
		Endpoint: srv.URL, Bucket: "backups", Region: "us-east-1",
		AccessKey: "ak", SecretKey: "sk",
		PartSizeBytes: 1024, retryBackoff: time.Millisecond,
	}
}

func TestMultipartUploadPartsAndComplete(t *testing.T) {
	f, cfg := newFakeS3(t)
	data := bytes.Repeat([]byte("abcd"), 1000) // 4000 bytes = 4 parts @1024
	if err := cfg.Upload(context.Background(), "omeluvo/app/b1.tar.gz",
		bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	if f.initiates != 1 || f.puts != 0 || f.aborts != 0 {
		t.Fatalf("initiates=%d puts=%d aborts=%d", f.initiates, f.puts, f.aborts)
	}
	var joined []byte
	for i := 1; i <= 4; i++ {
		joined = append(joined, f.parts[i]...)
	}
	if !bytes.Equal(joined, data) {
		t.Fatalf("parts reassemble to %d bytes, want %d identical", len(joined), len(data))
	}
	for _, want := range []string{"<PartNumber>1</PartNumber>", "etag-4", "<PartNumber>4</PartNumber>"} {
		if !strings.Contains(f.completed, want) {
			t.Fatalf("complete body missing %q: %s", want, f.completed)
		}
	}
}

func TestMultipartPartRetryThenSuccess(t *testing.T) {
	f, cfg := newFakeS3(t)
	f.failPartOnce[2] = 2 // two 500s, third attempt succeeds
	data := bytes.Repeat([]byte("x"), 2500)
	if err := cfg.Upload(context.Background(), "k", bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	if f.partCalls[2] != 3 {
		t.Fatalf("part 2 calls=%d, want 3 (2 failures + success)", f.partCalls[2])
	}
	if f.aborts != 0 || f.completed == "" {
		t.Fatalf("aborts=%d completed=%q", f.aborts, f.completed)
	}
}

func TestMultipartAbortOnFailureAndClearError(t *testing.T) {
	f, cfg := newFakeS3(t)
	f.failPartAlways[2] = true
	data := bytes.Repeat([]byte("x"), 2500)
	err := cfg.Upload(context.Background(), "k", bytes.NewReader(data), int64(len(data)))
	if err == nil || !strings.Contains(err.Error(), "InvalidAccessKeyId") {
		t.Fatalf("error should name gateway code: %v", err)
	}
	if f.aborts != 1 {
		t.Fatalf("aborts=%d, want 1 (no orphaned parts)", f.aborts)
	}
	if f.completed != "" {
		t.Fatal("complete must not be called after failure")
	}
	// 403 is not retried.
	if f.partCalls[2] != 1 {
		t.Fatalf("403 part calls=%d, want 1", f.partCalls[2])
	}
}

func TestSmallUploadSinglePutAndUnknownSize(t *testing.T) {
	f, cfg := newFakeS3(t)
	small := []byte("tiny backup")
	if err := cfg.Upload(context.Background(), "k", bytes.NewReader(small), int64(len(small))); err != nil {
		t.Fatal(err)
	}
	if f.puts != 1 || f.initiates != 0 || !bytes.Equal(f.putBody, small) {
		t.Fatalf("small: puts=%d initiates=%d body=%q", f.puts, f.initiates, f.putBody)
	}
	// Unknown size, large: multipart via buffered first part.
	big := bytes.Repeat([]byte("y"), 3000)
	if err := cfg.Upload(context.Background(), "k2", bytes.NewReader(big), -1); err != nil {
		t.Fatal(err)
	}
	if f.initiates != 1 || len(f.parts) != 3 {
		t.Fatalf("unknown-size big: initiates=%d parts=%d", f.initiates, len(f.parts))
	}
	// Unknown size, small: single PUT.
	if err := cfg.Upload(context.Background(), "k3", bytes.NewReader(small), -1); err != nil {
		t.Fatal(err)
	}
	if f.puts != 2 {
		t.Fatalf("unknown-size small puts=%d, want 2", f.puts)
	}
}

func TestS3ConfigValidationAndPresignedURL(t *testing.T) {
	if err := (S3Config{}).Upload(context.Background(), "k", strings.NewReader("x"), 1); err == nil ||
		!strings.Contains(err.Error(), "bucket is not configured") {
		t.Fatalf("missing bucket error: %v", err)
	}
	bad := S3Config{Endpoint: "not a url", Bucket: "backups", AccessKey: "a", SecretKey: "s"}
	if err := bad.Upload(context.Background(), "k", strings.NewReader("x"), 1); err == nil ||
		!strings.Contains(err.Error(), "not a valid http(s) URL") {
		t.Fatalf("bad endpoint error: %v", err)
	}
	cfg := S3Config{
		Endpoint: "https://s3.example.com", Bucket: "backups",
		Region: "eu-west-1", AccessKey: "AKID", SecretKey: "secret",
	}
	u, err := cfg.presignedGetURLAt("omeluvo/app/b 1.tar.gz", 15*time.Minute,
		time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"https://s3.example.com/backups/omeluvo/app/b%201.tar.gz?",
		"X-Amz-Algorithm=AWS4-HMAC-SHA256",
		"X-Amz-Credential=AKID%2F20261223%2Feu-west-1%2Fs3%2Faws4_request",
		"X-Amz-Date=20261223T100000Z", "X-Amz-Expires=900",
		"X-Amz-SignedHeaders=host", "X-Amz-Signature=",
	} {
		if !strings.Contains(u, want) {
			t.Fatalf("presigned URL missing %q:\n%s", want, u)
		}
	}
	// Deterministic for fixed time/inputs.
	u2, _ := cfg.presignedGetURLAt("omeluvo/app/b 1.tar.gz", 15*time.Minute,
		time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC))
	if u != u2 {
		t.Fatal("presigned URL not deterministic")
	}
}
