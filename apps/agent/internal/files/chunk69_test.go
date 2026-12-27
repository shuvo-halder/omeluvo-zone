package files

// Audit #69: chunked upload/download under the 8 MiB WS read limit.

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestChunkedUploadDownload(t *testing.T) {
	dir := t.TempDir()
	root, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	content := make([]byte, MaxChunkBytes*2+12345)
	for i := range content {
		content[i] = byte(i % 253)
	}
	var offset int64
	for offset < int64(len(content)) {
		end := min(offset+MaxChunkBytes, int64(len(content)))
		total, err := root.UploadChunk("sub/big.bin", "upload-1", offset,
			content[offset:end], end == int64(len(content)))
		if err != nil {
			t.Fatalf("chunk at %d: %v", offset, err)
		}
		if total != end {
			t.Fatalf("total %d want %d", total, end)
		}
		offset = end
	}
	got, err := os.ReadFile(filepath.Join(dir, "sub", "big.bin"))
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("uploaded file mismatch: %d bytes %v", len(got), err)
	}
	// No temp file left behind.
	entries, _ := os.ReadDir(filepath.Join(dir, "sub"))
	if len(entries) != 1 {
		t.Fatalf("leftover files: %v", entries)
	}

	// Chunked download reassembles.
	var down bytes.Buffer
	offset = 0
	for {
		chunk, total, eof, err := root.DownloadChunk("sub/big.bin", offset, MaxChunkBytes)
		if err != nil {
			t.Fatal(err)
		}
		if total != int64(len(content)) {
			t.Fatalf("total %d", total)
		}
		down.Write(chunk)
		offset += int64(len(chunk))
		if eof {
			break
		}
	}
	if !bytes.Equal(down.Bytes(), content) {
		t.Fatal("download mismatch")
	}
}

func TestUploadChunkRejectsBadOffsetAndAbort(t *testing.T) {
	dir := t.TempDir()
	root, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := root.UploadChunk("a.bin", "u2", 0, []byte("hello"), false); err != nil {
		t.Fatal(err)
	}
	// Wrong offset: rejected and partial temp cleaned up.
	if _, err := root.UploadChunk("a.bin", "u2", 99, []byte("x"), true); err == nil {
		t.Fatal("bad offset accepted")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("partial upload left behind: %v", entries)
	}
	// Abort removes the temp file; target never appears.
	if _, err := root.UploadChunk("b.bin", "u3", 0, []byte("hello"), false); err != nil {
		t.Fatal(err)
	}
	if err := root.AbortUpload("b.bin", "u3"); err != nil {
		t.Fatal(err)
	}
	entries, _ = os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("abort left files: %v", entries)
	}
	// Oversized single chunk rejected.
	if _, err := root.UploadChunk("c.bin", "u4", 0, make([]byte, MaxChunkBytes+1), true); err == nil {
		t.Fatal("oversized chunk accepted")
	}
	// Traversal rejected.
	if _, err := root.UploadChunk("../escape.bin", "u5", 0, []byte("x"), true); err == nil {
		t.Fatal("traversal upload accepted")
	}
}
