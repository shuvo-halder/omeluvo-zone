package hosttools

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeRunner records commands and replies from a script keyed by
// "name arg1 arg2..." prefix.
type fakeRunner struct {
	paths   map[string]bool
	replies map[string]struct {
		out  string
		exit int
	}
	calls []string
}

func (f *fakeRunner) LookPath(name string) (string, error) {
	if f.paths[name] {
		return "/usr/sbin/" + name, nil
	}
	return "", errors.New("not found")
}

func (f *fakeRunner) RunEnv(ctx context.Context, _ []string, name string, args ...string) (string, int, error) {
	return f.Run(ctx, name, args...)
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (string, int, error) {
	call := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, call)
	for prefix, reply := range f.replies {
		if strings.HasPrefix(call, prefix) {
			return reply.out, reply.exit, nil
		}
	}
	return "", 0, nil
}

func TestExecNonPTYTimeoutAndCap(t *testing.T) {
	fr := &fakeRunner{replies: map[string]struct {
		out  string
		exit int
	}{"sh -c echo hi": {"hi\n", 0}}}
	tools := &Tools{Runner: fr}
	res, err := tools.Exec(context.Background(), "echo hi", 5*time.Second)
	if err != nil || res.Output != "hi\n" || res.ExitCode != 0 || res.PTY {
		t.Fatalf("exec: %+v %v", res, err)
	}
	if _, err := tools.Exec(context.Background(), "  ", time.Second); err == nil {
		t.Fatal("empty command accepted")
	}
	// Real runner: timeout is reported, output capped.
	real := &Tools{Runner: ExecRunner{}}
	res, err = real.Exec(context.Background(), "sleep 2", 100*time.Millisecond)
	if err != nil || res.ExitCode != -1 || !strings.Contains(res.Output, "timed out") {
		t.Fatalf("timeout exec: %+v %v", res, err)
	}
	res, err = real.Exec(context.Background(), "head -c 400000 /dev/zero | tr '\\0' x", 10*time.Second)
	if err != nil || !res.Truncated || len(res.Output) > OutputCap+64 {
		t.Fatalf("cap exec: truncated=%v len=%d err=%v", res.Truncated, len(res.Output), err)
	}
}

func ufwTools() (*Tools, *fakeRunner) {
	fr := &fakeRunner{
		paths: map[string]bool{"ufw": true},
		replies: map[string]struct {
			out  string
			exit int
		}{
			"ufw status": {"Status: active\n[ 1] 22/tcp ALLOW IN Anywhere\n[ 2] 8080/tcp ALLOW IN Anywhere\n", 0},
			"pgrep":      {"", 1}, // no caddy
		},
	}
	return &Tools{Runner: fr, SSHConfigPath: "/nonexistent/sshd_config"}, fr
}

func TestFirewallUfwAddRemoveAndLockoutGuards(t *testing.T) {
	tools, fr := ufwTools()
	ctx := context.Background()
	state, err := tools.FirewallList(ctx)
	if err != nil || state.Backend != "ufw" || state.SSHPort != 22 || len(state.Rules) != 3 {
		t.Fatalf("list: %+v %v", state, err)
	}
	if _, err := tools.FirewallAddAllow(ctx, FirewallRule{Port: 9000, Proto: "tcp", Source: "203.0.113.0/24"}); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(fr.calls, "\n")
	if !strings.Contains(joined, "ufw allow from 203.0.113.0/24 to any port 9000 proto tcp") {
		t.Fatalf("ufw add call missing:\n%s", joined)
	}
	// Lockout: removing SSH allow refused before any command runs.
	before := len(fr.calls)
	if _, err := tools.FirewallRemoveAllow(ctx, FirewallRule{Port: 22, Proto: "tcp"}); err == nil ||
		!strings.Contains(err.Error(), "lockout") {
		t.Fatalf("ssh remove not refused: %v", err)
	}
	if len(fr.calls) != before {
		t.Fatal("guarded remove still ran a command")
	}
	// 80/443 removable when Caddy is absent, refused when present.
	if _, err := tools.FirewallRemoveAllow(ctx, FirewallRule{Port: 443, Proto: "tcp"}); err != nil {
		t.Fatalf("443 remove without caddy: %v", err)
	}
	yes := true
	tools.CaddyPresent = &yes
	if _, err := tools.FirewallRemoveAllow(ctx, FirewallRule{Port: 443, Proto: "tcp"}); err == nil {
		t.Fatal("443 remove with caddy not refused")
	}
	// Validation: bad proto/port/source.
	for _, bad := range []FirewallRule{
		{Port: 0, Proto: "tcp"}, {Port: 70000, Proto: "tcp"},
		{Port: 80, Proto: "icmp"}, {Port: 80, Proto: "tcp", Source: "not-an-ip"},
	} {
		if _, err := tools.FirewallAddAllow(ctx, bad); err == nil {
			t.Fatalf("bad rule accepted: %+v", bad)
		}
	}
	// Custom SSH port from sshd_config is protected instead of 22.
	dir := t.TempDir()
	cfg := filepath.Join(dir, "sshd_config")
	_ = os.WriteFile(cfg, []byte("# comment\nPort 2222\n"), 0o644)
	tools.SSHConfigPath = cfg
	if tools.SSHPort() != 2222 {
		t.Fatalf("ssh port = %d", tools.SSHPort())
	}
	if _, err := tools.FirewallRemoveAllow(ctx, FirewallRule{Port: 2222, Proto: "tcp"}); err == nil {
		t.Fatal("custom ssh port remove not refused")
	}
}

func TestFirewallIptablesAndNftables(t *testing.T) {
	ctx := context.Background()
	// iptables: -C check first (exit 1 = absent), then -A.
	fr := &fakeRunner{
		paths: map[string]bool{"iptables": true},
		replies: map[string]struct {
			out  string
			exit int
		}{
			"iptables -C": {"", 1},
			"iptables -S": {"-P INPUT ACCEPT\n-A INPUT -p tcp --dport 22 -j ACCEPT\n", 0},
			"pgrep":       {"", 1},
		},
	}
	tools := &Tools{Runner: fr, SSHConfigPath: "/nonexistent"}
	if _, err := tools.FirewallAddAllow(ctx, FirewallRule{Port: 9000}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(fr.calls, "\n"), "iptables -A INPUT -p tcp --dport 9000 -j ACCEPT") {
		t.Fatalf("iptables add missing: %v", fr.calls)
	}
	// nftables without inet filter table: refuse to invent a ruleset.
	fr2 := &fakeRunner{
		paths: map[string]bool{"nft": true},
		replies: map[string]struct {
			out  string
			exit int
		}{"nft list ruleset": {"table ip nat {\n}\n", 0}, "pgrep": {"", 1}},
	}
	tools2 := &Tools{Runner: fr2, SSHConfigPath: "/nonexistent"}
	if _, err := tools2.FirewallAddAllow(ctx, FirewallRule{Port: 9000}); err == nil ||
		!strings.Contains(err.Error(), "inet filter") {
		t.Fatalf("nft no-table not refused: %v", err)
	}
	// nftables remove by handle.
	fr3 := &fakeRunner{
		paths: map[string]bool{"nft": true},
		replies: map[string]struct {
			out  string
			exit int
		}{
			"nft -a list ruleset": {"table inet filter {\n chain input {\n  tcp dport 9000 accept # handle 7\n }\n}\n", 0},
			"nft list ruleset":    {"table inet filter {\n}\n", 0},
			"pgrep":               {"", 1},
		},
	}
	tools3 := &Tools{Runner: fr3, SSHConfigPath: "/nonexistent"}
	if _, err := tools3.FirewallRemoveAllow(ctx, FirewallRule{Port: 9000}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(fr3.calls, "\n"), "nft delete rule inet filter input handle 7") {
		t.Fatalf("nft delete missing: %v", fr3.calls)
	}
	// No backend at all.
	tools4 := &Tools{Runner: &fakeRunner{paths: map[string]bool{}}, SSHConfigPath: "/nonexistent"}
	state, err := tools4.FirewallList(ctx)
	if err != nil || state.Backend != "none" || !state.ReadOnly {
		t.Fatalf("none backend: %+v %v", state, err)
	}
}

func testPubKey(comment string) string {
	body := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef0123"))
	return "ssh-ed25519 " + body + " " + comment
}

func TestSSHKeysListAddRemove(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".ssh", "authorized_keys")
	tools := &Tools{AuthorizedKeysPath: path}

	keys, err := tools.SSHKeysList()
	if err != nil || len(keys) != 0 {
		t.Fatalf("empty list: %v %v", keys, err)
	}
	key, err := tools.SSHKeyAdd(testPubKey("laptop"))
	if err != nil || !strings.HasPrefix(key.Fingerprint, "SHA256:") || key.Comment != "laptop" {
		t.Fatalf("add: %+v %v", key, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("authorized_keys mode: %v %v", info, err)
	}
	if _, err := tools.SSHKeyAdd(testPubKey("again")); err == nil {
		t.Fatal("duplicate key accepted")
	}
	// Private keys and options-prefixed lines are rejected.
	for _, bad := range []string{
		"-----BEGIN OPENSSH PRIVATE KEY----- abc",
		"command=\"id\" " + testPubKey("x"),
		"ssh-ed25519 not-base64!!",
		"ssh-dss " + base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123")),
	} {
		if _, err := tools.SSHKeyAdd(bad); err == nil {
			t.Fatalf("bad key accepted: %q", bad)
		}
	}
	// Hand-added comment lines survive removal of our key.
	body, _ := os.ReadFile(path)
	_ = os.WriteFile(path, append([]byte("# hand comment\n"), body...), 0o600)
	if err := tools.SSHKeyRemove(key.Fingerprint); err != nil {
		t.Fatal(err)
	}
	keys, _ = tools.SSHKeysList()
	if len(keys) != 0 {
		t.Fatalf("after remove: %v", keys)
	}
	body, _ = os.ReadFile(path)
	if !strings.Contains(string(body), "# hand comment") {
		t.Fatalf("comment line lost: %q", body)
	}
	if err := tools.SSHKeyRemove(key.Fingerprint); err == nil {
		t.Fatal("removing missing key succeeded")
	}
}

// #60: firewalld wins on EL even when nft exists; permanent+runtime.
func TestFirewallFirewalldBackend(t *testing.T) {
	fr := &fakeRunner{
		paths: map[string]bool{"firewall-cmd": true, "nft": true, "ufw": true},
		replies: map[string]struct {
			out  string
			exit int
		}{
			"firewall-cmd --state":    {"running\n", 0},
			"firewall-cmd --list-all": {"public (active)\n  ports: 22/tcp\n", 0},
			"pgrep":                   {"", 1},
		},
	}
	tools := &Tools{Runner: fr, SSHConfigPath: "/nonexistent"}
	ctx := context.Background()
	state, err := tools.FirewallList(ctx)
	if err != nil || state.Backend != "firewalld" {
		t.Fatalf("list: %+v %v", state, err)
	}
	if _, err := tools.FirewallAddAllow(ctx, FirewallRule{Port: 443, Proto: "tcp"}); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.FirewallAddAllow(ctx, FirewallRule{Port: 9000, Proto: "tcp", Source: "203.0.113.0/24"}); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(fr.calls, "\n")
	for _, want := range []string{
		"firewall-cmd --permanent --add-port=443/tcp",
		"firewall-cmd --add-port=443/tcp",
		"--add-rich-rule=rule family=ipv4 source address=203.0.113.0/24 port port=9000 protocol=tcp accept",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing call %q in:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "nft add") {
		t.Fatal("raw nft used despite firewalld running")
	}
	// Inactive ufw is skipped for nftables.
	fr2 := &fakeRunner{
		paths: map[string]bool{"ufw": true, "nft": true},
		replies: map[string]struct {
			out  string
			exit int
		}{"ufw status": {"Status: inactive\n", 0}},
	}
	tools2 := &Tools{Runner: fr2, SSHConfigPath: "/nonexistent"}
	if got := tools2.backend(ctx); got != "nftables" {
		t.Fatalf("inactive ufw backend = %s, want nftables", got)
	}
}

// #70: sshd port detection reads sshd_config.d/*.conf and Include
// files, covers every listen port for lockout protection, and key add
// restorecons authorized_keys on SELinux hosts.
func TestSSHPortsFromConfigDAndRestorecon(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sshd_config.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Cloud-image shape: main config only Includes the .d dir; the
	// real port lives in a snippet. A second snippet adds another
	// port; a Match block must not contribute one.
	_ = os.WriteFile(filepath.Join(dir, "sshd_config"),
		[]byte("Include sshd_config.d/*.conf\nPasswordAuthentication no\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "sshd_config.d", "50-cloud.conf"),
		[]byte("# cloud\nPort 2222\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "sshd_config.d", "60-extra.conf"),
		[]byte("Port=2200\nMatch User bob\nPort 9999\n"), 0o644)

	fr := &fakeRunner{paths: map[string]bool{"restorecon": true}}
	tools := &Tools{Runner: fr, SSHConfigPath: filepath.Join(dir, "sshd_config"),
		AuthorizedKeysPath: filepath.Join(dir, ".ssh", "authorized_keys")}
	ports := tools.SSHPorts()
	if len(ports) != 2 || ports[0] != 2222 || ports[1] != 2200 {
		t.Fatalf("ssh ports = %v, want [2222 2200]", ports)
	}
	if tools.SSHPort() != 2222 {
		t.Fatalf("ssh port = %d", tools.SSHPort())
	}
	// Both ports are lockout-protected.
	for _, port := range []int{2222, 2200} {
		if _, err := tools.FirewallRemoveAllow(context.Background(),
			FirewallRule{Port: port, Proto: "tcp"}); err == nil {
			t.Fatalf("removing SSH port %d not refused", port)
		}
	}
	// No Include line at all: sibling sshd_config.d still scanned.
	_ = os.WriteFile(filepath.Join(dir, "sshd_config"), []byte("Port 22\n"), 0o644)
	if ports := tools.SSHPorts(); len(ports) != 3 {
		t.Fatalf("ports without include = %v, want 22 + both snippets", ports)
	}
	// authorized_keys add triggers restorecon when available.
	if _, err := tools.SSHKeyAdd(testPubKey("selinux")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(fr.calls, "\n"), "restorecon -v") ||
		!strings.Contains(strings.Join(fr.calls, "\n"), "authorized_keys") {
		t.Fatalf("restorecon not called: %v", fr.calls)
	}
}
