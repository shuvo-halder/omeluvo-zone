// Package hosttools implements audit #12 host operations on the VPS:
// non-PTY host command exec, firewall allow-rule management and SSH
// authorized_keys management. The panel gates these behind a per-node
// opt-in plus owner/admin role and audits every call; the agent still
// validates everything itself (defence in depth — a compromised panel
// session must not be able to lock the owner out of SSH).
//
// Commands run as the agent's user (root on the standard install).
// All external commands go through Runner so tests use a fake.
package hosttools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// OutputCap bounds host exec / firewall list output returned to panel.
const OutputCap = 256 << 10

// MaxExecTimeout bounds one host command.
const MaxExecTimeout = 120 * time.Second

// Runner executes one external command. Implementations must honour ctx.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (output string, exitCode int, err error)
	// RunEnv is Run with extra environment variables (KEY=value).
	// Secrets travel this way, never in argv (visible in ps).
	RunEnv(ctx context.Context, env []string, name string, args ...string) (output string, exitCode int, err error)
	LookPath(name string) (string, error)
}

// ExecRunner is the real Runner (os/exec, combined output, capped).
type ExecRunner struct{}

func (ExecRunner) LookPath(name string) (string, error) { return exec.LookPath(name) }

func (ExecRunner) Run(ctx context.Context, name string, args ...string) (string, int, error) {
	return ExecRunner{}.RunEnv(ctx, nil, name, args...)
}

func (ExecRunner) RunEnv(ctx context.Context, env []string, name string, args ...string) (string, int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var buf cappedBuffer
	buf.cap = OutputCap
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	exit := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			exit = ee.ExitCode()
			err = nil // non-zero exit is data, not a runner failure
		}
	}
	out := buf.String()
	if buf.truncated {
		out += "\n[omeluvo] output truncated"
	}
	return out, exit, err
}

// cappedBuffer is an io.Writer with a hard size cap. It must NOT embed
// bytes.Buffer: the promoted ReadFrom would let io.Copy bypass Write
// (and the cap) entirely.
type cappedBuffer struct {
	buf       bytes.Buffer
	cap       int
	truncated bool
}

func (b *cappedBuffer) String() string { return b.buf.String() }

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len() >= b.cap {
		b.truncated = true
		return len(p), nil
	}
	if b.buf.Len()+len(p) > b.cap {
		b.truncated = true
		_, _ = b.buf.Write(p[:b.cap-b.buf.Len()])
		return len(p), nil
	}
	return b.buf.Write(p)
}

// Tools bundles host operations with injectable dependencies for tests.
type Tools struct {
	Runner Runner
	// AuthorizedKeysPath overrides ~/.ssh/authorized_keys (tests, and
	// OZ_SSH_AUTHORIZED_KEYS for non-root agent users).
	AuthorizedKeysPath string
	// SSHConfigPath is read for the sshd Port (lockout protection).
	SSHConfigPath string
	// CaddyPresent overrides Caddy detection (nil = detect via pgrep).
	CaddyPresent *bool
}

func New() *Tools {
	return &Tools{
		Runner:             ExecRunner{},
		AuthorizedKeysPath: os.Getenv("OZ_SSH_AUTHORIZED_KEYS"),
		SSHConfigPath:      "/etc/ssh/sshd_config",
	}
}

func (t *Tools) runner() Runner {
	if t.Runner != nil {
		return t.Runner
	}
	return ExecRunner{}
}

// --- host command exec (non-PTY) -------------------------------------------

type ExecResult struct {
	Output     string `json:"output"`
	ExitCode   int    `json:"exit_code"`
	Truncated  bool   `json:"truncated"`
	DurationMS int64  `json:"duration_ms"`
	PTY        bool   `json:"pty"` // always false: labelled non-PTY exec
}

// Exec runs one shell command on the host with a timeout and output cap.
// This is deliberately NOT a PTY/interactive terminal: no stdin, no
// job control; the UI labels it "host command (non-PTY)".
func (t *Tools) Exec(ctx context.Context, command string, timeout time.Duration) (ExecResult, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return ExecResult{}, errors.New("command is required")
	}
	if len(command) > 4096 {
		return ExecResult{}, errors.New("command too long (max 4096 chars)")
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if timeout > MaxExecTimeout {
		timeout = MaxExecTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	out, exit, err := t.runner().Run(ctx, "sh", "-c", command)
	res := ExecResult{
		Output: out, ExitCode: exit, PTY: false,
		Truncated:  strings.Contains(out, "[omeluvo] output truncated"),
		DurationMS: time.Since(start).Milliseconds(),
	}
	if ctx.Err() == context.DeadlineExceeded {
		res.Output += fmt.Sprintf("\n[omeluvo] command timed out after %s", timeout)
		res.ExitCode = -1
		return res, nil
	}
	return res, err
}

// --- firewall ---------------------------------------------------------------

// FirewallRule is one allow rule the panel may add/remove. Deny/drop
// rules are never accepted (lockout protection).
type FirewallRule struct {
	Port   int    `json:"port"`
	Proto  string `json:"proto"`            // tcp | udp
	Source string `json:"source,omitempty"` // IP or CIDR; "" = any
}

type FirewallState struct {
	Backend  string   `json:"backend"` // firewalld | ufw | nftables | iptables | none
	SSHPort  int      `json:"ssh_port"`
	Rules    []string `json:"rules"`
	Raw      string   `json:"raw,omitempty"`
	ReadOnly bool     `json:"read_only,omitempty"` // backend detected but not manageable
	Note     string   `json:"note,omitempty"`
}

// SSHPort detects the sshd port from sshd_config (default 22).
func (t *Tools) SSHPort() int { return t.SSHPorts()[0] }

// SSHPorts returns every sshd listen port (#70): the main config, any
// files it Includes, and sshd_config.d/*.conf next to it — distros and
// cloud images increasingly drop the real Port into a .d snippet, and
// lockout protection must cover all of them (Port is cumulative in
// sshd). Order is config order (Include expanded in place, then .d
// files sorted); [22] when nothing is configured.
func (t *Tools) SSHPorts() []int {
	path := t.SSHConfigPath
	if path == "" {
		path = "/etc/ssh/sshd_config"
	}
	seen := map[int]bool{}
	var ports []int
	add := func(p int) {
		if p >= 1 && p <= 65535 && !seen[p] {
			seen[p] = true
			ports = append(ports, p)
		}
	}
	var parseFile func(file string, depth int)
	parseFile = func(file string, depth int) {
		if depth > 4 {
			return // include cycle guard
		}
		body, err := os.ReadFile(file)
		if err != nil {
			return
		}
		for _, line := range strings.Split(string(body), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			// Keyword may be separated by spaces, tabs, or an
			// optional '=' ("Port 2222", "Port\t2222", "Port=2222",
			// "Port = 2222") — sshd accepts all of them, so lockout
			// protection must parse all of them (audit #80).
			keyword, rest := line, ""
			if i := strings.IndexAny(line, " \t="); i >= 0 {
				keyword, rest = line[:i], strings.TrimLeft(line[i:], " \t")
				rest = strings.TrimSpace(strings.TrimPrefix(rest, "="))
			}
			switch {
			case strings.EqualFold(keyword, "Match"):
				return // Port is global-only; nothing after Match counts
			case strings.EqualFold(keyword, "Port"):
				if f := strings.Fields(rest); len(f) > 0 {
					if p, err := strconv.Atoi(f[0]); err == nil {
						add(p)
					}
				}
			case strings.EqualFold(keyword, "Include"):
				for _, pattern := range strings.Fields(rest) {
					if !filepath.IsAbs(pattern) {
						pattern = filepath.Join(filepath.Dir(file), pattern)
					}
					matches, _ := filepath.Glob(pattern)
					for _, m := range matches { // Glob returns sorted
						parseFile(m, depth+1)
					}
				}
			}
		}
	}
	parseFile(path, 0)
	// Always scan the sibling sshd_config.d too, even when the main
	// config has no Include line for it.
	if matches, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "sshd_config.d", "*.conf")); matches != nil {
		for _, m := range matches {
			parseFile(m, 1)
		}
	}
	if len(ports) == 0 {
		return []int{22}
	}
	return ports
}

func (t *Tools) caddyPresent(ctx context.Context) bool {
	if t.CaddyPresent != nil {
		return *t.CaddyPresent
	}
	_, exit, err := t.runner().Run(ctx, "pgrep", "-x", "caddy")
	return err == nil && exit == 0
}

// ValidateRule checks an allow rule (shared shape with the API).
func ValidateRule(r FirewallRule) (FirewallRule, error) {
	r.Proto = strings.ToLower(strings.TrimSpace(r.Proto))
	if r.Proto == "" {
		r.Proto = "tcp"
	}
	if r.Proto != "tcp" && r.Proto != "udp" {
		return r, errors.New("proto must be tcp or udp")
	}
	if r.Port < 1 || r.Port > 65535 {
		return r, errors.New("port must be 1-65535")
	}
	r.Source = strings.TrimSpace(r.Source)
	if r.Source != "" {
		if ip := net.ParseIP(r.Source); ip == nil {
			if _, _, err := net.ParseCIDR(r.Source); err != nil {
				return r, errors.New("source must be an IP address or CIDR")
			}
		}
	}
	return r, nil
}

// backend detects the *active* firewall (#60): firewalld first on the
// RHEL family (raw nft/iptables rules there bypass firewalld and are
// wiped on reload), then active ufw on Ubuntu/Debian, then nftables,
// then iptables. An installed-but-inactive ufw/firewalld is skipped.
func (t *Tools) backend(ctx context.Context) string {
	if _, err := t.runner().LookPath("firewall-cmd"); err == nil {
		if _, exit, err := t.runner().Run(ctx, "firewall-cmd", "--state"); err == nil && exit == 0 {
			return "firewalld"
		}
	}
	if _, err := t.runner().LookPath("ufw"); err == nil {
		out, exit, err := t.runner().Run(ctx, "ufw", "status")
		if err == nil && exit == 0 && strings.Contains(out, "Status: active") {
			return "ufw"
		}
	}
	for _, cand := range []struct{ bin, name string }{
		{"nft", "nftables"}, {"iptables", "iptables"},
	} {
		if _, err := t.runner().LookPath(cand.bin); err == nil {
			return cand.name
		}
	}
	return "none"
}

// firewalldArgs builds permanent+runtime add/remove argument sets.
// With a source, a rich rule; without, a plain port. Both permanent
// and runtime are applied so rules survive reload/reboot (#60).
func firewalldArgs(op string, r FirewallRule) [][]string {
	var spec string
	kind := "--add-port="
	if op == "remove" {
		kind = "--remove-port="
	}
	if r.Source != "" {
		family := "ipv4"
		if strings.Contains(r.Source, ":") {
			family = "ipv6"
		}
		spec = fmt.Sprintf("rule family=%s source address=%s port port=%d protocol=%s accept",
			family, r.Source, r.Port, r.Proto)
		kind = "--add-rich-rule="
		if op == "remove" {
			kind = "--remove-rich-rule="
		}
	} else {
		spec = fmt.Sprintf("%d/%s", r.Port, r.Proto)
	}
	return [][]string{
		{"--permanent", kind + spec},
		{kind + spec},
	}
}

// FirewallList returns current rules from the detected backend.
func (t *Tools) FirewallList(ctx context.Context) (FirewallState, error) {
	backend := t.backend(ctx)
	state := FirewallState{Backend: backend, SSHPort: t.SSHPort(), Rules: []string{}}
	if backend == "none" {
		state.ReadOnly = true
		state.Note = "No active firewalld/ufw, nftables or iptables found on this host."
		return state, nil
	}
	var out string
	var exit int
	var err error
	switch backend {
	case "firewalld":
		out, exit, err = t.runner().Run(ctx, "firewall-cmd", "--list-all")
	case "ufw":
		out, exit, err = t.runner().Run(ctx, "ufw", "status", "numbered")
	case "nftables":
		out, exit, err = t.runner().Run(ctx, "nft", "list", "ruleset")
	case "iptables":
		out, exit, err = t.runner().Run(ctx, "iptables", "-S", "INPUT")
	}
	if err != nil {
		return state, err
	}
	if exit != 0 {
		state.ReadOnly = true
		state.Note = fmt.Sprintf("%s list failed (exit %d): %s", backend, exit, strings.TrimSpace(out))
		return state, nil
	}
	state.Raw = out
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			state.Rules = append(state.Rules, line)
		}
	}
	return state, nil
}

// guardRemove enforces lockout protection on rule removal: never remove
// the SSH allow, and never remove 80/443 while Caddy is serving.
func (t *Tools) guardRemove(ctx context.Context, r FirewallRule) error {
	if r.Proto == "tcp" {
		for _, sshPort := range t.SSHPorts() {
			if r.Port == sshPort {
				return fmt.Errorf("refusing to remove the SSH allow rule (port %d): lockout protection", r.Port)
			}
		}
	}
	if r.Proto == "tcp" && (r.Port == 80 || r.Port == 443) && t.caddyPresent(ctx) {
		return fmt.Errorf("refusing to remove port %d while Caddy is running: lockout protection for panel domains", r.Port)
	}
	return nil
}

// FirewallAddAllow adds one allow rule (idempotent where the backend
// supports checking first).
func (t *Tools) FirewallAddAllow(ctx context.Context, r FirewallRule) (FirewallState, error) {
	r, err := ValidateRule(r)
	if err != nil {
		return FirewallState{}, err
	}
	backend := t.backend(ctx)
	if backend == "none" {
		return FirewallState{}, errors.New("no firewall backend (firewalld/ufw/nftables/iptables) found on this host")
	}
	var out string
	var exit int
	switch backend {
	case "firewalld":
		for _, args := range firewalldArgs("add", r) {
			out, exit, err = t.runner().Run(ctx, "firewall-cmd", args...)
			// ALREADY_ENABLED (exit 11) is idempotent success.
			if exit == 11 {
				exit = 0
			}
			if err != nil || exit != 0 {
				break
			}
		}
	case "ufw":
		args := []string{"allow"}
		if r.Source != "" {
			args = append(args, "from", r.Source, "to", "any")
		}
		args = append(args, "port", strconv.Itoa(r.Port), "proto", r.Proto, "comment", "omeluvo-zone")
		out, exit, err = t.runner().Run(ctx, "ufw", args...)
	case "iptables":
		check := iptablesArgs("-C", r)
		if _, checkExit, _ := t.runner().Run(ctx, "iptables", check...); checkExit == 0 {
			return t.FirewallList(ctx) // already present
		}
		out, exit, err = t.runner().Run(ctx, "iptables", iptablesArgs("-A", r)...)
	case "nftables":
		// Only manage the conventional inet/filter/input chain; if it
		// does not exist we refuse rather than inventing a ruleset
		// (a wrong default policy could lock the host out).
		ruleset, _, rerr := t.runner().Run(ctx, "nft", "list", "ruleset")
		if rerr != nil || !strings.Contains(ruleset, "table inet filter") {
			return FirewallState{}, errors.New("nftables: no 'table inet filter' found; create it on the host or install ufw (refusing to invent a ruleset)")
		}
		if nftRulePresent(ruleset, r) {
			return t.FirewallList(ctx)
		}
		args := []string{"add", "rule", "inet", "filter", "input"}
		if r.Source != "" {
			if strings.Contains(r.Source, ":") {
				args = append(args, "ip6", "saddr", r.Source)
			} else {
				args = append(args, "ip", "saddr", r.Source)
			}
		}
		args = append(args, r.Proto, "dport", strconv.Itoa(r.Port), "accept", "comment", "\"omeluvo-zone\"")
		out, exit, err = t.runner().Run(ctx, "nft", args...)
	}
	if err != nil {
		return FirewallState{}, err
	}
	if exit != 0 {
		return FirewallState{}, fmt.Errorf("%s add allow failed (exit %d): %s", backend, exit, strings.TrimSpace(out))
	}
	return t.FirewallList(ctx)
}

// FirewallRemoveAllow removes one allow rule, subject to lockout guards.
func (t *Tools) FirewallRemoveAllow(ctx context.Context, r FirewallRule) (FirewallState, error) {
	r, err := ValidateRule(r)
	if err != nil {
		return FirewallState{}, err
	}
	if err := t.guardRemove(ctx, r); err != nil {
		return FirewallState{}, err
	}
	backend := t.backend(ctx)
	if backend == "none" {
		return FirewallState{}, errors.New("no firewall backend (firewalld/ufw/nftables/iptables) found on this host")
	}
	var out string
	var exit int
	switch backend {
	case "firewalld":
		for _, args := range firewalldArgs("remove", r) {
			out, exit, err = t.runner().Run(ctx, "firewall-cmd", args...)
			if err != nil || exit != 0 {
				break
			}
		}
	case "ufw":
		args := []string{"delete", "allow"}
		if r.Source != "" {
			args = append(args, "from", r.Source, "to", "any")
		}
		args = append(args, "port", strconv.Itoa(r.Port), "proto", r.Proto)
		out, exit, err = t.runner().Run(ctx, "ufw", args...)
	case "iptables":
		out, exit, err = t.runner().Run(ctx, "iptables", iptablesArgs("-D", r)...)
	case "nftables":
		ruleset, _, rerr := t.runner().Run(ctx, "nft", "-a", "list", "ruleset")
		if rerr != nil {
			return FirewallState{}, rerr
		}
		handle, found := nftRuleHandle(ruleset, r)
		if !found {
			return FirewallState{}, fmt.Errorf("nftables: no matching allow rule for %s/%d", r.Proto, r.Port)
		}
		out, exit, err = t.runner().Run(ctx, "nft", "delete", "rule", "inet", "filter", "input", "handle", handle)
	}
	if err != nil {
		return FirewallState{}, err
	}
	if exit != 0 {
		return FirewallState{}, fmt.Errorf("%s remove allow failed (exit %d): %s", backend, exit, strings.TrimSpace(out))
	}
	return t.FirewallList(ctx)
}

func iptablesArgs(op string, r FirewallRule) []string {
	args := []string{op, "INPUT", "-p", r.Proto, "--dport", strconv.Itoa(r.Port)}
	if r.Source != "" {
		args = append(args, "-s", r.Source)
	}
	return append(args, "-j", "ACCEPT")
}

func nftRulePresent(ruleset string, r FirewallRule) bool {
	_, found := nftRuleHandle(ruleset, r)
	return found
}

var nftHandleRe = regexp.MustCompile(`# handle (\d+)`)

// nftRuleHandle finds the handle of an exact accept rule for
// proto/port(/source) in `nft -a list ruleset` output. Matching is
// token-exact (audit #80): "tcp dport 80" must not match
// "tcp dport 8080", a source of 1.2.3.4 must not match 1.2.3.40,
// and port ranges do not count as the exact rule. When the ruleset
// carries table/chain context, only inet/filter/input rules count
// (that is the only chain this package manages).
func nftRuleHandle(ruleset string, r FirewallRule) (string, bool) {
	hasContext := strings.Contains(ruleset, "chain ")
	table, chain := "", ""
	for _, line := range strings.Split(ruleset, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "table "):
			fields := strings.Fields(trimmed)
			if len(fields) >= 3 {
				table = fields[1] + " " + fields[2]
			}
			chain = ""
			continue
		case strings.HasPrefix(trimmed, "chain "):
			fields := strings.Fields(trimmed)
			if len(fields) >= 2 {
				chain = fields[1]
			}
			continue
		case trimmed == "}":
			if chain != "" {
				chain = ""
			} else {
				table = ""
			}
			continue
		}
		if hasContext && (table != "inet filter" || chain != "input") {
			continue
		}
		if nftLineMatches(trimmed, r) {
			if m := nftHandleRe.FindStringSubmatch(trimmed); m != nil {
				return m[1], true
			}
			return "", true // present but no handle parsed
		}
	}
	return "", false
}

// nftLineMatches reports whether one ruleset line is exactly an
// accept rule for r: "<proto> dport <port|{set}>" as whole tokens,
// an "accept" verdict token, and (when r.Source is set) an exact
// "saddr <source|{set}>" token. A rule with a source never matches
// a source-less query and vice versa, so add/remove stay symmetric.
func nftLineMatches(line string, r FirewallRule) bool {
	fields := strings.Fields(line)
	accept := false
	portOK := false
	sourceSeen := false
	sourceOK := r.Source == ""
	for i, f := range fields {
		switch {
		case f == "accept":
			accept = true
		case f == r.Proto && i+2 < len(fields) && fields[i+1] == "dport":
			portOK = nftValueMatches(fields[i+2:], strconv.Itoa(r.Port))
		case f == "saddr" && i+1 < len(fields):
			sourceSeen = true
			if r.Source != "" {
				sourceOK = nftValueMatches(fields[i+1:], r.Source)
			}
		}
	}
	if r.Source == "" && sourceSeen {
		return false
	}
	return accept && portOK && sourceOK
}

// nftValueMatches checks the value after dport/saddr: a single
// token ("80", "1.2.3.4", "10.0.0.0/8") or a set ("{ 80, 443 }",
// "{80,443}"). Ranges ("80-90") never match an exact value.
func nftValueMatches(tokens []string, want string) bool {
	if len(tokens) == 0 {
		return false
	}
	first := tokens[0]
	if first == "{" {
		for _, tok := range tokens[1:] {
			if tok == "}" {
				return false
			}
			if strings.TrimSuffix(tok, ",") == want {
				return true
			}
		}
		return false
	}
	if strings.HasPrefix(first, "{") {
		set := strings.Trim(first, "{}")
		for _, member := range strings.Split(set, ",") {
			if member == want {
				return true
			}
		}
		return false
	}
	return first == want
}

// --- SSH authorized_keys ----------------------------------------------------

type SSHKey struct {
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"` // SHA256:... (ssh-keygen format)
	Comment     string `json:"comment,omitempty"`
}

var sshKeyTypes = map[string]bool{
	"ssh-ed25519": true, "ssh-rsa": true,
	"ecdsa-sha2-nistp256": true, "ecdsa-sha2-nistp384": true, "ecdsa-sha2-nistp521": true,
	"sk-ssh-ed25519@openssh.com": true, "sk-ecdsa-sha2-nistp256@openssh.com": true,
}

// ParsePublicKey validates one authorized_keys line (public key only;
// options prefixes and private keys are rejected) and fingerprints it.
func ParsePublicKey(line string) (SSHKey, string, error) {
	line = strings.TrimSpace(line)
	if line == "" || strings.Contains(line, "\n") {
		return SSHKey{}, "", errors.New("paste exactly one public key line")
	}
	if strings.Contains(line, "PRIVATE KEY") {
		return SSHKey{}, "", errors.New("that is a private key — never paste private keys; paste the .pub line")
	}
	fields := strings.Fields(line)
	if len(fields) < 2 || !sshKeyTypes[fields[0]] {
		return SSHKey{}, "", errors.New("public key must start with a key type (ssh-ed25519, ssh-rsa, ecdsa-...) followed by the base64 key; options prefixes are not accepted")
	}
	decoded, err := base64.StdEncoding.DecodeString(fields[1])
	if err != nil || len(decoded) < 16 {
		return SSHKey{}, "", errors.New("public key body is not valid base64 key material")
	}
	sum := sha256.Sum256(decoded)
	fp := "SHA256:" + strings.TrimRight(base64.StdEncoding.EncodeToString(sum[:]), "=")
	comment := ""
	if len(fields) > 2 {
		comment = strings.Join(fields[2:], " ")
	}
	normalized := fields[0] + " " + fields[1]
	if comment != "" {
		normalized += " " + comment
	}
	return SSHKey{Type: fields[0], Fingerprint: fp, Comment: comment}, normalized, nil
}

func (t *Tools) authorizedKeysPath() (string, error) {
	if t.AuthorizedKeysPath != "" {
		return t.AuthorizedKeysPath, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".ssh", "authorized_keys"), nil
}

func (t *Tools) readAuthorizedKeys() ([]string, string, error) {
	path, err := t.authorizedKeysPath()
	if err != nil {
		return nil, "", err
	}
	body, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, path, nil
	}
	if err != nil {
		return nil, path, err
	}
	return strings.Split(string(body), "\n"), path, nil
}

// SSHKeysList lists valid public keys with fingerprints. Unparseable
// lines (comments, options-prefixed keys added by hand) are skipped,
// never modified.
func (t *Tools) SSHKeysList() ([]SSHKey, error) {
	lines, _, err := t.readAuthorizedKeys()
	if err != nil {
		return nil, err
	}
	out := []SSHKey{}
	for _, line := range lines {
		if key, _, err := ParsePublicKey(line); err == nil {
			out = append(out, key)
		}
	}
	return out, nil
}

// restoreconAuthorizedKeys relabels authorized_keys for SELinux (#70):
// a file created by the agent can carry the wrong context on enforcing
// RHEL-family hosts and sshd then silently ignores it. Best effort:
// no restorecon (non-SELinux) or a failure never fails the key op.
func (t *Tools) restoreconAuthorizedKeys(path string) {
	if _, err := t.runner().LookPath("restorecon"); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _, _ = t.runner().Run(ctx, "restorecon", "-v", filepath.Dir(path), path)
}

// SSHKeyAdd appends one public key (duplicate fingerprint refused).
func (t *Tools) SSHKeyAdd(line string) (SSHKey, error) {
	key, normalized, err := ParsePublicKey(line)
	if err != nil {
		return SSHKey{}, err
	}
	existing, err := t.SSHKeysList()
	if err != nil {
		return SSHKey{}, err
	}
	for _, e := range existing {
		if e.Fingerprint == key.Fingerprint {
			return SSHKey{}, errors.New("that key is already in authorized_keys")
		}
	}
	lines, path, err := t.readAuthorizedKeys()
	if err != nil {
		return SSHKey{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return SSHKey{}, err
	}
	content := strings.Join(lines, "\n")
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	content += normalized + "\n"
	if err := writeAuthorizedKeysAtomic(path, []byte(content)); err != nil {
		return SSHKey{}, err
	}
	t.restoreconAuthorizedKeys(path)
	return key, nil
}

// SSHKeyRemove removes the key with the given fingerprint, preserving
// every other line byte-for-byte.
func (t *Tools) SSHKeyRemove(fingerprint string) error {
	fingerprint = strings.TrimSpace(fingerprint)
	if fingerprint == "" {
		return errors.New("fingerprint is required")
	}
	lines, path, err := t.readAuthorizedKeys()
	if err != nil {
		return err
	}
	kept := make([]string, 0, len(lines))
	removed := false
	for _, line := range lines {
		if key, _, err := ParsePublicKey(line); err == nil && key.Fingerprint == fingerprint {
			removed = true
			continue
		}
		kept = append(kept, line)
	}
	if !removed {
		return errors.New("no key with that fingerprint in authorized_keys")
	}
	if err := writeAuthorizedKeysAtomic(path, []byte(strings.Join(kept, "\n"))); err != nil {
		return err
	}
	t.restoreconAuthorizedKeys(path)
	return nil
}

// writeAuthorizedKeysAtomic replaces authorized_keys via a temp
// file in the same directory + rename (audit #80): a crash mid-write
// cannot truncate the file and lock the owner out, the mode is
// 0600 from creation (never a chmod window), and a symlinked
// authorized_keys is refused instead of followed — following it
// could write keys into an unexpected target. Existing ownership
// is preserved across the rename (sshd StrictModes).
func writeAuthorizedKeysAtomic(path string, content []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var owner os.FileInfo
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("authorized_keys is a symlink; refusing to follow it")
		}
		owner = info
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".authorized_keys-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) //nolint:errcheck // no-op after rename
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if owner != nil {
		preserveOwner(tmp, owner) // best effort; see hosttools_owner_*.go
	}
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	// fsync the directory so the rename itself is durable.
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
