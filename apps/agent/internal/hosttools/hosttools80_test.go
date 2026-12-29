package hosttools

// Audit #80 regressions: exact nft rule matching, tab-separated
// sshd Port, atomic symlink-safe authorized_keys writes.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNFTRuleExactMatching(t *testing.T) {
	ruleset := "table inet filter {\n" +
		" chain input {\n" +
		"  tcp dport 8080 accept # handle 3\n" +
		"  tcp dport 80-90 accept # handle 4\n" +
		"  udp dport 80 accept # handle 5\n" +
		"  ip saddr 1.2.3.40 tcp dport 80 accept # handle 6\n" +
		"  tcp dport { 443, 8443 } accept # handle 7\n" +
		" }\n" +
		" chain forward {\n" +
		"  tcp dport 80 accept # handle 8\n" +
		" }\n" +
		"}\n" +
		"table ip nat {\n chain input {\n  tcp dport 80 accept # handle 9\n }\n}\n"
	// Port 80 must not match 8080, the 80-90 range, udp, a
	// source-restricted rule, or rules outside inet/filter/input.
	if _, found := nftRuleHandle(ruleset, FirewallRule{Port: 80, Proto: "tcp"}); found {
		t.Fatal("tcp/80 falsely matched (8080/range/udp/source/chain)")
	}
	if h, found := nftRuleHandle(ruleset, FirewallRule{Port: 8080, Proto: "tcp"}); !found || h != "3" {
		t.Fatalf("tcp/8080: handle %q found %v", h, found)
	}
	if h, found := nftRuleHandle(ruleset, FirewallRule{Port: 80, Proto: "udp"}); !found || h != "5" {
		t.Fatalf("udp/80: handle %q found %v", h, found)
	}
	// Source exactness: 1.2.3.4 != 1.2.3.40.
	if _, found := nftRuleHandle(ruleset, FirewallRule{Port: 80, Proto: "tcp", Source: "1.2.3.4"}); found {
		t.Fatal("source 1.2.3.4 falsely matched 1.2.3.40")
	}
	if h, found := nftRuleHandle(ruleset, FirewallRule{Port: 80, Proto: "tcp", Source: "1.2.3.40"}); !found || h != "6" {
		t.Fatalf("source rule: handle %q found %v", h, found)
	}
	// Set membership is exact too.
	if h, found := nftRuleHandle(ruleset, FirewallRule{Port: 8443, Proto: "tcp"}); !found || h != "7" {
		t.Fatalf("set member 8443: handle %q found %v", h, found)
	}
	if _, found := nftRuleHandle(ruleset, FirewallRule{Port: 4430, Proto: "tcp"}); found {
		t.Fatal("4430 falsely matched set {443, 8443}")
	}
	// Present-check without handles (add path) uses the same matcher.
	if nftRulePresent(ruleset, FirewallRule{Port: 80, Proto: "tcp"}) {
		t.Fatal("nftRulePresent tcp/80 true, want false")
	}
	if !nftRulePresent(ruleset, FirewallRule{Port: 443, Proto: "tcp"}) {
		t.Fatal("nftRulePresent tcp/443 false, want true")
	}
}

func TestSSHPortsTabSeparated(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "sshd_config")
	body := "Port\t2222\nPort = 2200\nPort=2022\n  Port   20022\n#Port 1111\nMatch User bob\nPort\t9999\n"
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	tools := &Tools{SSHConfigPath: cfg}
	ports := tools.SSHPorts()
	want := []int{2222, 2200, 2022, 20022}
	if len(ports) != len(want) {
		t.Fatalf("ports = %v, want %v", ports, want)
	}
	for i := range want {
		if ports[i] != want[i] {
			t.Fatalf("ports = %v, want %v", ports, want)
		}
	}
}

func TestAuthorizedKeysAtomicAndSymlinkRefusal(t *testing.T) {
	dir := t.TempDir()
	sshDir := filepath.Join(dir, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sshDir, "authorized_keys")
	tools := &Tools{AuthorizedKeysPath: path}
	key, err := tools.SSHKeyAdd(testPubKey("atomic"))
	if err != nil {
		t.Fatal(err)
	}
	// No temp files left behind, mode 0600.
	entries, _ := os.ReadDir(sshDir)
	if len(entries) != 1 || entries[0].Name() != "authorized_keys" {
		t.Fatalf("leftover files: %v", entries)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
	// Replace with a symlink to a victim file: add/remove must
	// refuse and leave the target untouched.
	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, path); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := tools.SSHKeyAdd(testPubKey("evil")); err == nil {
		t.Fatal("add through symlink accepted")
	}
	body, _ := os.ReadFile(victim)
	if string(body) != "original\n" {
		t.Fatalf("symlink target modified: %q", body)
	}
	if info, _ := os.Lstat(path); info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink was replaced")
	}
	_ = key
	if !strings.Contains(string(body), "original") {
		t.Fatal("victim changed")
	}
}
