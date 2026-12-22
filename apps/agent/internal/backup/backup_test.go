package backup

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestArchiveExtractRoundTripAndEscape(t *testing.T) {
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "wp-content"), 0o755)
	os.WriteFile(filepath.Join(src, "wp-content", "index.php"), []byte("<?php"), 0o644)
	var buf bytes.Buffer
	if err := Archive(&buf, map[string]string{"data": src}, map[string][]byte{"_dumps/db.sql": []byte("dump")}); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	os.WriteFile(filepath.Join(dst, "stale.txt"), []byte("old"), 0o644)
	if err := Extract(bytes.NewReader(buf.Bytes()), map[string]string{"data": dst}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, "stale.txt")); !os.IsNotExist(err) {
		t.Fatal("stale file not wiped")
	}
	data, err := os.ReadFile(filepath.Join(dst, "wp-content", "index.php"))
	if err != nil || string(data) != "<?php" {
		t.Fatalf("restored: %q %v", data, err)
	}
}
