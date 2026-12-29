package channel

// Git deploy + stack readiness + per-service status (audit #13).
//
// Git deploy (public repos only in v1): clone --depth 1 --branch, build
// with the repo's Dockerfile if present, else a generated
// node:20-alpine Dockerfile (npm ci/install, optional build command,
// start command). Build output lines stream to the app console and are
// returned (capped) for the panel's deployment record.
//
// Readiness: dependencies are polled (Docker health if the image has a
// healthcheck, else TCP dial to the container IP:port) before
// dependents start, and the main service before the app is reported
// online. Timeout => status "degraded" with a reason, containers left
// running (they may recover; power restart re-checks).

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/omeluvo-zone/agent/internal/hosttools"
)

// degradedError marks a stack that is running but not ready.
type degradedError struct{ reason string }

func (e *degradedError) Error() string { return e.reason }

func isDegraded(err error) bool {
	var de *degradedError
	return errors.As(err, &de)
}

func (m *Manager) readiness() (timeout, poll time.Duration) {
	timeout = m.readinessTimeout
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	poll = m.readinessPoll
	if poll <= 0 {
		poll = 2 * time.Second
	}
	return timeout, poll
}

// inferServicePort returns the service's container port, inferring
// well-known database ports for stack snapshots that predate explicit
// container_port on dependency services.
func inferServicePort(svc ServiceSpec) int {
	if svc.ContainerPort > 0 {
		return svc.ContainerPort
	}
	image := strings.ToLower(svc.Image)
	switch {
	case strings.Contains(image, "mysql"), strings.Contains(image, "mariadb"):
		return 3306
	case strings.Contains(image, "postgres"):
		return 5432
	case strings.Contains(image, "redis"):
		return 6379
	case strings.Contains(image, "mongo"):
		return 27017
	}
	return 0
}

// serviceReady reports whether one service is ready right now.
func (m *Manager) serviceReady(ctx context.Context, spec ServerSpec, svc ServiceSpec) (bool, string) {
	info, err := m.ownedInspect(ctx, spec, serviceContainer(spec.ID, svc.Name))
	status, health, ip := info.Status, info.Health, info.IP
	if err != nil {
		return false, fmt.Sprintf("service %s not found", svc.Name)
	}
	if status != "running" {
		return false, fmt.Sprintf("service %s is %s", svc.Name, status)
	}
	if health == "healthy" {
		return true, ""
	}
	if health == "unhealthy" {
		return false, fmt.Sprintf("service %s healthcheck is unhealthy", svc.Name)
	}
	port := inferServicePort(svc)
	if port == 0 {
		return true, "" // running, nothing to probe
	}
	host := ip
	if host == "" && svc.Main && spec.Port > 0 {
		host = "127.0.0.1"
		port = spec.Port
	}
	if host == "" {
		return false, fmt.Sprintf("service %s has no container IP yet", svc.Name)
	}
	dial := m.dialTCP
	if dial == nil {
		dial = func(ctx context.Context, addr string) error {
			var d net.Dialer
			conn, err := d.DialContext(ctx, "tcp", addr)
			if err != nil {
				return err
			}
			return conn.Close()
		}
	}
	dctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := dial(dctx, net.JoinHostPort(host, strconv.Itoa(port))); err != nil {
		return false, fmt.Sprintf("service %s not accepting connections on port %d yet", svc.Name, port)
	}
	return true, ""
}

// waitServiceReady polls until ready or timeout; returns a degraded
// reason on timeout ("" when ready).
func (m *Manager) waitServiceReady(ctx context.Context, spec ServerSpec, svc ServiceSpec) string {
	timeout, poll := m.readiness()
	deadline := time.Now().Add(timeout)
	reason := ""
	for {
		ready, why := m.serviceReady(ctx, spec, svc)
		if ready {
			return ""
		}
		reason = why
		if time.Now().After(deadline) {
			return fmt.Sprintf("%s (readiness timeout after %s)", reason, timeout)
		}
		select {
		case <-ctx.Done():
			return reason + " (cancelled)"
		case <-time.After(poll):
		}
	}
}

// --- per-service status -----------------------------------------------------

type serviceStatus struct {
	Name          string   `json:"name"`
	Image         string   `json:"image"`
	Main          bool     `json:"main"`
	ContainerID   string   `json:"container_id,omitempty"`
	Status        string   `json:"status"` // running|exited|missing|...
	Health        string   `json:"health,omitempty"`
	Ready         bool     `json:"ready"`
	ContainerPort int      `json:"container_port,omitempty"`
	DependsOn     []string `json:"depends_on,omitempty"`
	Stats         *Stats   `json:"stats,omitempty"`
}

func (m *Manager) handleServiceStatus(ctx context.Context, cmd Command) {
	spec := cmd.Server
	out := []serviceStatus{}
	for _, svc := range services(spec) {
		item := serviceStatus{
			Name: svc.Name, Image: svc.Image, Main: svc.Main,
			ContainerPort: inferServicePort(svc), DependsOn: svc.DependsOn,
			Status: "missing",
		}
		if info, err := m.ownedInspect(ctx, spec, serviceContainer(spec.ID, svc.Name)); err == nil {
			item.ContainerID = info.ID
			item.Status = info.Status
			item.Health = info.Health
			if st, err := m.docker.Stats(ctx, info.ID); err == nil {
				item.Stats = &Stats{CPUPercent: st.CPUPercent, MemoryMB: st.MemoryMB,
					MemoryPct: st.MemoryPct, NetRxMB: st.NetRxMB, NetTxMB: st.NetTxMB}
			}
		}
		item.Ready, _ = m.serviceReady(ctx, spec, svc)
		out = append(out, item)
	}
	m.resultData(cmd, map[string]any{"services": out}, nil)
}

// --- git deploy -------------------------------------------------------------

type gitDeployRequest struct {
	RepoURL string `json:"repo_url"`
	// GitHubToken (private repos): passed to git via a credential
	// helper reading OZ_GIT_TOKEN from the environment — never in
	// the clone URL, argv, or logs.
	GitHubToken  string `json:"github_token,omitempty"`
	Branch       string `json:"branch"`
	BuildCommand string `json:"build_command"`
	StartCommand string `json:"start_command"`
	Port         int    `json:"port"`
	Image        string `json:"image"`
	DeploymentID string `json:"deployment_id"`
}

const deployLogCap = 64 << 10

type deployLog struct {
	lines []string
	size  int
	emit  func(string)
}

func (l *deployLog) add(line string) {
	if l.emit != nil {
		l.emit(line)
	}
	if l.size > deployLogCap {
		return
	}
	l.lines = append(l.lines, line)
	l.size += len(line) + 1
}

func (l *deployLog) String() string {
	out := strings.Join(l.lines, "\n")
	if l.size > deployLogCap {
		out += "\n[omeluvo] build log truncated"
	}
	return out
}

func (m *Manager) gitRunner() hosttools.Runner {
	if m.deployRunner != nil {
		return m.deployRunner
	}
	return hosttools.ExecRunner{}
}

// generatedDockerfile builds the fallback Dockerfile for repos without
// one. build/start commands are the app owner's own commands.
func generatedDockerfile(req gitDeployRequest, hasPackageJSON bool) string {
	port := req.Port
	if port <= 0 {
		port = 3000
	}
	var b strings.Builder
	b.WriteString("FROM node:20-alpine\nWORKDIR /app\n")
	if hasPackageJSON {
		b.WriteString("COPY package*.json ./\n")
		b.WriteString("RUN npm ci --omit=dev || npm install --omit=dev\n")
	}
	b.WriteString("COPY . .\n")
	if strings.TrimSpace(req.BuildCommand) != "" {
		b.WriteString("RUN " + strings.TrimSpace(req.BuildCommand) + "\n")
	}
	fmt.Fprintf(&b, "ENV NODE_ENV=production PORT=%d\nEXPOSE %d\n", port, port)
	start := strings.TrimSpace(req.StartCommand)
	if start == "" {
		start = "npm start"
	}
	quoted, _ := json.Marshal(start)
	fmt.Fprintf(&b, "CMD [\"sh\", \"-c\", %s]\n", quoted)
	return b.String()
}

// tarBuildContext tars dir (skipping .git and node_modules), capped.
func tarBuildContext(dir string) (io.Reader, error) {
	pr, pw := io.Pipe()
	go func() {
		tw := tar.NewWriter(pw)
		var total int64
		err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil || rel == "." {
				return err
			}
			parts := strings.Split(rel, string(filepath.Separator))
			for _, part := range parts {
				if part == ".git" || part == "node_modules" {
					if info.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
			}
			if info.IsDir() {
				return nil
			}
			if !info.Mode().IsRegular() {
				return nil // skip symlinks/devices
			}
			total += info.Size()
			if total > 200<<20 {
				return errors.New("build context too large (max 200MB excluding .git/node_modules)")
			}
			hdr, err := tar.FileInfoHeader(info, "")
			if err != nil {
				return err
			}
			hdr.Name = filepath.ToSlash(rel)
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(tw, f)
			_ = f.Close()
			return copyErr
		})
		if err == nil {
			err = tw.Close()
		} else {
			_ = tw.Close()
		}
		_ = pw.CloseWithError(err)
	}()
	return pr, nil
}

func (m *Manager) handleGitDeploy(ctx context.Context, cmd Command) {
	var req gitDeployRequest
	_ = json.Unmarshal(cmd.Payload, &req)
	log := &deployLog{emit: func(line string) {
		m.emit(Message{Type: "event", Event: "console", ServerID: cmd.Server.ID, Line: "[deploy] " + line})
	}}
	commit, err := m.gitDeploy(ctx, req, log)
	data := map[string]any{"log": log.String(), "commit": commit, "image": req.Image}
	if err != nil {
		log.add("deploy failed: " + err.Error())
		data["log"] = log.String()
		// Return log+error together: resultData with err drops Data, so
		// encode failure in Data and let the panel record it.
		m.resultData(cmd, map[string]any{
			"log": data["log"], "commit": commit, "image": req.Image,
			"error": err.Error(), "failed": true,
		}, nil)
		return
	}
	m.resultData(cmd, data, nil)
}

var (
	gitBranchRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)
	gitImageRe  = regexp.MustCompile(`^oz-git-[a-z0-9][a-z0-9-]*(:[A-Za-z0-9._-]+)?$`)
)

// validateGitDeployRequest re-validates panel-supplied deploy params
// agent-side (#78): the panel checks these too, but the agent must
// not trust the channel for host-command-adjacent inputs. Repo must
// be https on a public host (no loopback/private/metadata, no
// embedded credentials); a GitHub token is only ever used with
// github.com. (Public non-GitHub https repos stay supported, as the
// panel allows them; the credential helper below is what is scoped
// to github.com.)
func validateGitDeployRequest(req gitDeployRequest, branch string) error {
	u, err := url.Parse(strings.TrimSpace(req.RepoURL))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("repository URL must be an https URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("repository URL must not contain credentials, query or fragment")
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return errors.New("repository host must be a public host")
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
			ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
			return errors.New("repository host must be a public IP address")
		}
	} else {
		// Best-effort rebinding check: if the host resolves and any
		// address is non-public, refuse. Lookup failure is left to
		// git to surface (offline DNS must not mask the real error).
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		addrs, lerr := net.DefaultResolver.LookupIPAddr(ctx, host)
		cancel()
		if lerr == nil {
			for _, a := range addrs {
				if a.IP.IsLoopback() || a.IP.IsPrivate() || a.IP.IsLinkLocalUnicast() ||
					a.IP.IsUnspecified() || a.IP.IsMulticast() {
					return errors.New("repository host resolves to a non-public address")
				}
			}
		}
	}
	if req.GitHubToken != "" && host != "github.com" {
		return errors.New("a GitHub token can only be used with a github.com repository URL")
	}
	if !gitBranchRe.MatchString(branch) || strings.Contains(branch, "..") ||
		strings.HasSuffix(branch, "/") || strings.HasSuffix(branch, ".lock") {
		return errors.New("invalid branch name")
	}
	if !gitImageRe.MatchString(req.Image) {
		return errors.New("invalid deploy image tag")
	}
	if req.Port < 0 || req.Port > 65535 {
		return errors.New("invalid app port")
	}
	return nil
}

// gitCloneArgs builds the clone argv + env. With a token, git gets a
// credential helper that echoes x-access-token / $OZ_GIT_TOKEN ONLY
// when git asks for https://github.com (#78): the helper reads the
// protocol/host git passes on stdin, so a redirect/submodule/other
// host can never harvest the token. The token value itself is only
// in the child environment. Transports are pinned to https so
// ext::/file:// style URLs can never execute or read local paths.
func gitCloneArgs(req gitDeployRequest, branch, cloneDir string) (args, env []string) {
	env = []string{"GIT_TERMINAL_PROMPT=0"}
	args = append(args, "-c", "protocol.allow=never", "-c", "protocol.https.allow=always")
	if req.GitHubToken != "" {
		args = append(args, "-c",
			`credential.helper=!f() { p=""; h=""; while IFS='=' read -r k v; do case "$k" in protocol) p="$v";; host) h="$v";; esac; done; if [ "$p" = "https" ] && [ "$h" = "github.com" ]; then echo username=x-access-token; echo "password=$OZ_GIT_TOKEN"; fi; }; f`)
		env = append(env, "OZ_GIT_TOKEN="+req.GitHubToken)
	}
	args = append(args, "clone", "--depth", "1", "--branch", branch, "--", req.RepoURL, cloneDir)
	return args, env
}

// cloneSizeCap bounds a cloned repo on disk (#78); the build
// context itself is separately capped at 200MB in tarBuildContext.
const cloneSizeCap = 1 << 30 // 1 GiB

func checkCloneSize(dir string) error {
	var total int64
	err := filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.Mode().IsRegular() {
			total += info.Size()
			if total > cloneSizeCap {
				return fmt.Errorf("repository too large to deploy (max %d bytes cloned)", cloneSizeCap)
			}
		}
		return nil
	})
	return err
}

func redactGitToken(s, token string) string {
	if token == "" {
		return s
	}
	return strings.ReplaceAll(s, token, "***")
}

func (m *Manager) gitDeploy(ctx context.Context, req gitDeployRequest, log *deployLog) (string, error) {
	runner := m.gitRunner()
	if _, err := runner.LookPath("git"); err != nil {
		return "", errors.New("git is not installed on this VPS; install git (apt install git) and redeploy")
	}
	if req.Image == "" {
		return "", errors.New("deploy image tag missing")
	}
	branch := req.Branch
	if branch == "" {
		branch = "main"
	}
	if err := validateGitDeployRequest(req, branch); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "oz-git-deploy-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	cloneDir := filepath.Join(dir, "repo")

	cloneCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	log.add(fmt.Sprintf("cloning %s (branch %s)", req.RepoURL, branch))
	cloneArgs, cloneEnv := gitCloneArgs(req, branch, cloneDir)
	out, exit, err := runner.RunEnv(cloneCtx, cloneEnv, "git", cloneArgs...)
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line != "" {
			log.add(redactGitToken(line, req.GitHubToken))
		}
	}
	if err != nil {
		return "", fmt.Errorf("git clone: %s", redactGitToken(err.Error(), req.GitHubToken))
	}
	if exit != 0 {
		hint := "check the repository URL and branch"
		if req.GitHubToken != "" {
			hint = "check the GitHub token (fine-grained PAT with Contents: read on this repo) and branch"
		} else {
			hint = "public repository required, or save a GitHub token for a private repo; also check branch"
		}
		return "", fmt.Errorf("git clone failed (exit %d) — %s %q", exit, hint, branch)
	}
	if err := checkCloneSize(cloneDir); err != nil {
		return "", err
	}
	commitOut, _, _ := runner.Run(ctx, "git", "-C", cloneDir, "rev-parse", "HEAD")
	commit := strings.TrimSpace(commitOut)
	if commit != "" {
		log.add("commit " + commit)
	}

	if _, err := os.Stat(filepath.Join(cloneDir, "Dockerfile")); errors.Is(err, os.ErrNotExist) {
		_, pkgErr := os.Stat(filepath.Join(cloneDir, "package.json"))
		hasPkg := pkgErr == nil
		if !hasPkg && strings.TrimSpace(req.StartCommand) == "" {
			return commit, errors.New("repo has no Dockerfile and no package.json; add one or set a start command")
		}
		log.add("no Dockerfile in repo; generating node:20-alpine Dockerfile")
		dockerfile := generatedDockerfile(req, hasPkg)
		if err := os.WriteFile(filepath.Join(cloneDir, "Dockerfile"), []byte(dockerfile), 0o644); err != nil {
			return commit, err
		}
	} else {
		log.add("using Dockerfile from repo")
	}

	contextTar, err := tarBuildContext(cloneDir)
	if err != nil {
		return commit, err
	}
	buildCtx, cancelBuild := context.WithTimeout(ctx, 15*time.Minute)
	defer cancelBuild()
	log.add("docker build " + req.Image)
	if err := m.docker.BuildImage(buildCtx, req.Image, contextTar, log.add); err != nil {
		return commit, err
	}
	log.add("build succeeded: " + req.Image)
	return commit, nil
}
