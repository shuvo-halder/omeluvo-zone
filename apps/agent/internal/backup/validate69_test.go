package backup

// Audit #69: restore validates the archive before wiping the volume.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func makeArchive(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractValidatesBeforeWiping(t *testing.T) {
	cases := map[string][]byte{
		"not gzip":      []byte("definitely not a backup"),
		"traversal":     makeArchive(t, map[string]string{"data/../escape.txt": "x"}),
		"absolute":      makeArchive(t, map[string]string{"/etc/cron.d/x": "x"}),
		"truncated tar": makeArchive(t, map[string]string{"data/a.txt": "hello"})[:40],
	}
	for name, archive := range cases {
		t.Run(name, func(t *testing.T) {
			dst := t.TempDir()
			keep := filepath.Join(dst, "keep.txt")
			if err := os.WriteFile(keep, []byte("precious"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := Extract(bytes.NewReader(archive), map[string]string{"data": dst}); err == nil {
				t.Fatal("invalid archive accepted")
			}
			data, err := os.ReadFile(keep)
			if err != nil || string(data) != "precious" {
				t.Fatalf("volume wiped by invalid archive: %q %v", data, err)
			}
		})
	}
}

func TestExtractSizeCapBeforeWiping(t *testing.T) {
	old := maxRestoreUncompressedBytes
	maxRestoreUncompressedBytes = 1024
	defer func() { maxRestoreUncompressedBytes = old }()

	big := make([]byte, 4096)
	archive := makeArchive(t, map[string]string{"data/big.bin": string(big)})
	dst := t.TempDir()
	keep := filepath.Join(dst, "keep.txt")
	if err := os.WriteFile(keep, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Extract(bytes.NewReader(archive), map[string]string{"data": dst}); err == nil {
		t.Fatal("oversized archive accepted")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("volume wiped by oversized archive: %v", err)
	}
	// Under the cap still restores (and wipes stale files).
	small := makeArchive(t, map[string]string{"data/a.txt": "hi"})
	if err := Extract(bytes.NewReader(small), map[string]string{"data": dst}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keep); !os.IsNotExist(err) {
		t.Fatal("stale file not wiped on valid restore")
	}
	if data, _ := os.ReadFile(filepath.Join(dst, "a.txt")); string(data) != "hi" {
		t.Fatalf("restored %q", data)
	}
}
