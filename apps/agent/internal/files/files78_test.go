package files

// Audit #78: fd-relative confinement, FIFO must not block, bounded reads.

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestFiles78FIFODoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	root, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan error, 3)
	go func() { _, err := root.ReadText("pipe"); done <- err }()
	go func() { _, err := root.Download("pipe"); done <- err }()
	go func() { _, _, _, err := root.DownloadChunk("pipe", 0, 10); done <- err }()
	for i := 0; i < 3; i++ {
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("FIFO read must be refused")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("FIFO read blocked the agent")
		}
	}
	// Writing over a FIFO is refused too (no blocking open).
	if err := root.WriteText("pipe", "x"); err == nil {
		t.Fatal("write over FIFO must be refused")
	}
}

func TestFiles78SymlinkParentAndTreeDelete(t *testing.T) {
	base := t.TempDir()
	rootDir := filepath.Join(base, "vol")
	outside := filepath.Join(base, "outside")
	os.MkdirAll(filepath.Join(rootDir, "tree", "sub"), 0o755)
	os.MkdirAll(outside, 0o755)
	os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644)
	os.WriteFile(filepath.Join(rootDir, "tree", "sub", "f.txt"), []byte("x"), 0o644)
	// Symlinks inside the tree pointing outside, and a symlinked parent.
	os.Symlink(outside, filepath.Join(rootDir, "tree", "escape"))
	os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(rootDir, "tree", "link.txt"))
	os.Symlink(outside, filepath.Join(rootDir, "parent-link"))

	root, err := Open(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	// Writes/reads/uploads through a symlinked parent are refused.
	if err := root.WriteText("parent-link/new.txt", "x"); err == nil {
		t.Fatal("write through symlink parent escaped")
	}
	if err := root.Upload("parent-link/up.bin", []byte{1}); err == nil {
		t.Fatal("upload through symlink parent escaped")
	}
	if _, err := root.UploadChunk("parent-link/big.bin", "u", 0, []byte{1}, true); err == nil {
		t.Fatal("chunk upload through symlink parent escaped")
	}
	if _, err := root.List("parent-link"); err == nil {
		t.Fatal("list through symlink parent escaped")
	}
	if err := root.Rename("tree/sub/f.txt", "parent-link/moved.txt"); err == nil {
		t.Fatal("rename through symlink parent escaped")
	}
	// Rename onto an existing symlink is refused.
	os.WriteFile(filepath.Join(rootDir, "a.txt"), []byte("a"), 0o644)
	if err := root.Rename("a.txt", "tree/link.txt"); err == nil {
		t.Fatal("rename onto symlink must fail")
	}
	// Deleting the tree removes links themselves, never their targets.
	if err := root.Delete("tree"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(rootDir, "tree")); !os.IsNotExist(err) {
		t.Fatal("tree not deleted")
	}
	if data, _ := os.ReadFile(filepath.Join(outside, "secret.txt")); string(data) != "secret" {
		t.Fatal("outside file harmed by tree delete")
	}
	if _, err := os.Stat(filepath.Join(outside, "new.txt")); !os.IsNotExist(err) {
		t.Fatal("file created outside via symlink parent")
	}
}

func TestFiles78BoundedRead(t *testing.T) {
	dir := t.TempDir()
	root, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	big := make([]byte, MaxTextBytes+1)
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := root.ReadText("big.txt"); err == nil {
		t.Fatal("oversized editor read must fail")
	}
	// Nested create + rename + mkdir still work fd-relative.
	if err := root.WriteText("a/b/c.txt", "hello"); err != nil {
		t.Fatal(err)
	}
	if err := root.Mkdir("a/b"); err != nil {
		t.Fatalf("mkdir existing: %v", err)
	}
	if err := root.Rename("a/b/c.txt", "a/d/e.txt"); err != nil {
		t.Fatal(err)
	}
	if got, err := root.ReadText("a/d/e.txt"); err != nil || got != "hello" {
		t.Fatalf("read renamed: %q %v", got, err)
	}
	entries, err := root.List("")
	if err != nil || len(entries) == 0 {
		t.Fatalf("list root: %v %v", entries, err)
	}
}
