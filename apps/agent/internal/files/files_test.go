package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfinement(t *testing.T) {
	base := t.TempDir()
	rootDir := filepath.Join(base, "vol")
	outside := filepath.Join(base, "outside")
	os.MkdirAll(filepath.Join(rootDir, "site"), 0o755)
	os.MkdirAll(outside, 0o755)
	os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644)
	os.WriteFile(filepath.Join(rootDir, "site", "index.html"), []byte("<h1>hi</h1>"), 0o644)
	// Planted symlink escaping the volume.
	os.Symlink(outside, filepath.Join(rootDir, "escape"))
	os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(rootDir, "link.txt"))
	// Internal symlink is fine.
	os.Symlink(filepath.Join(rootDir, "site"), filepath.Join(rootDir, "inner"))

	r, err := Open(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"../outside/secret.txt", "site/../../outside/secret.txt",
		"escape/secret.txt", "link.txt", "..\\outside\\secret.txt"} {
		if _, err := r.ReadText(p); err == nil {
			t.Errorf("ReadText(%q) escaped confinement", p)
		}
		if err := r.WriteText(p, "x"); err == nil {
			t.Errorf("WriteText(%q) escaped confinement", p)
		}
		if err := r.Delete(p); err == nil {
			t.Errorf("Delete(%q) escaped confinement", p)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(outside, "secret.txt")); string(data) != "secret" {
		t.Fatal("outside file was modified")
	}
	// Normal + internal-symlink paths work.
	if got, err := r.ReadText("site/index.html"); err != nil || !strings.Contains(got, "hi") {
		t.Fatalf("read site: %q %v", got, err)
	}
	if _, err := r.ReadText("inner/index.html"); err != nil {
		t.Fatalf("internal symlink read: %v", err)
	}
	if err := r.WriteText("site/new.txt", "hello"); err != nil {
		t.Fatal(err)
	}
	if err := r.Mkdir("a/b"); err != nil {
		t.Fatal(err)
	}
	if err := r.Rename("site/new.txt", "a/moved.txt"); err != nil {
		t.Fatal(err)
	}
	entries, err := r.List("a")
	if err != nil || len(entries) != 2 {
		t.Fatalf("list a: %+v %v", entries, err)
	}
	if err := r.Delete(""); err == nil {
		t.Fatal("deleting root must fail")
	}
	if err := r.Upload("up.bin", []byte{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	if data, err := r.Download("up.bin"); err != nil || len(data) != 3 {
		t.Fatalf("download: %v %v", data, err)
	}
}
