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
		if p != "link.txt" {
			// Deleting a symlink itself is safe (unlinkat, never
			// followed, #78) and allowed so planted links can be
			// removed; verified below.
			if err := r.Delete(p); err == nil {
				t.Errorf("Delete(%q) escaped confinement", p)
			}
		}
	}
	if data, _ := os.ReadFile(filepath.Join(outside, "secret.txt")); string(data) != "secret" {
		t.Fatal("outside file was modified")
	}
	// Normal paths work. Symlinked components are refused even when
	// they point back inside (#78 fd-relative O_NOFOLLOW walk: the
	// agent cannot prove where a link pointed at open time).
	if got, err := r.ReadText("site/index.html"); err != nil || !strings.Contains(got, "hi") {
		t.Fatalf("read site: %q %v", got, err)
	}
	if _, err := r.ReadText("inner/index.html"); err == nil {
		t.Fatal("internal symlink component must be refused")
	}
	// Deleting the escaping symlink removes the link, not the target.
	if err := r.Delete("link.txt"); err != nil {
		t.Fatalf("delete symlink itself: %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(outside, "secret.txt")); string(data) != "secret" {
		t.Fatal("outside file was modified by symlink delete")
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

// #58: a planted symlink at the old predictable temp path (and at the
// target's sibling names) must not redirect the write outside.
func TestWriteIgnoresPlantedTmpSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim")
	if err := os.WriteFile(victim, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, "app.conf.oz-tmp")); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteText("app.conf", "new content"); err != nil {
		t.Fatal(err)
	}
	if err := root.Upload("up.bin", []byte("bytes")); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(victim)
	if string(got) != "original" {
		t.Fatalf("write escaped via planted symlink: victim = %q", got)
	}
	content, err := root.ReadText("app.conf")
	if err != nil || content != "new content" {
		t.Fatalf("app.conf = %q, %v", content, err)
	}
	// No temp litter left behind.
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".oz-tmp-") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}
