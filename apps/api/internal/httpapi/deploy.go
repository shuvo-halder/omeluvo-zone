package httpapi

// Node.js git deploy (audit #13).
//
// Public repos clone anonymously; private GitHub repos use an optional
// per-app fine-grained PAT (github_token), stored AES-256-GCM encrypted,
// never returned by the API, decrypted only into the agent git_deploy
// payload (WSS) where the agent passes it via a credential helper env
// var — never in the clone URL, argv, or logs. Repo URLs are https-only,
// credential-free, and SSRF-guarded (localhost/private IPs rejected,
// hostname resolved and every answer checked).
//
// Flow: create/redeploy -> deployment record (running) -> agent
// git_deploy (clone+build, log streamed to console + stored capped)
// -> agent create (stack recreate with the built image, readiness
// gated) -> deployment succeeded/failed, app online/degraded/error.

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

type gitConfigRequest struct {
	RepoURL      string `json:"repo_url"`
	Branch       string `json:"branch"`
	BuildCommand string `json:"build_command"`
	StartCommand string `json:"start_command"`
	Port         int    `json:"port"`
	// GitHubToken is a write-only fine-grained PAT for private repos.
	// Empty on update keeps the saved token; ClearGitHubToken removes it.
	GitHubToken      string `json:"github_token,omitempty"`
	ClearGitHubToken bool   `json:"clear_github_token,omitempty"`
}

// lookupIP is stubbed in tests.
var lookupIP = net.LookupIP

var gitBranchRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)

// nonPublicCIDRs are special-purpose ranges net.IP helpers miss (#57):
// CGNAT shared address space, documentation TEST-NETs, benchmarking,
// IETF protocol assignments, 6to4 relay anycast (deprecated), and the
// IPv6 documentation / discard / benchmarking prefixes.
var nonPublicCIDRs = func() []*net.IPNet {
	var out []*net.IPNet
	for _, cidr := range []string{
		"100.64.0.0/10",   // CGNAT shared address space
		"192.0.0.0/24",    // IETF protocol assignments
		"192.0.2.0/24",    // TEST-NET-1 documentation
		"198.51.100.0/24", // TEST-NET-2 documentation
		"203.0.113.0/24",  // TEST-NET-3 documentation
		"198.18.0.0/15",   // benchmarking
		"192.88.99.0/24",  // 6to4 relay anycast (deprecated)
		"240.0.0.0/4",     // reserved (incl. broadcast)
		"2001:db8::/32",   // IPv6 documentation
		"100::/64",        // IPv6 discard-only
		"2001:2::/48",     // IPv6 benchmarking
		"fec0::/10",       // IPv6 site-local (deprecated)
	} {
		if _, n, err := net.ParseCIDR(cidr); err == nil {
			out = append(out, n)
		}
	}
	return out
}()

func isPublicIP(ip net.IP) bool {
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, n := range nonPublicCIDRs {
		if n.Contains(ip) {
			return false
		}
	}
	return true
}

// validateGitConfig normalizes + validates git deploy config.
func validateGitConfig(req gitConfigRequest) (gitConfigRequest, string) {
	req.RepoURL = strings.TrimSpace(req.RepoURL)
	req.GitHubToken = strings.TrimSpace(req.GitHubToken)
	req.Branch = strings.TrimSpace(req.Branch)
	if req.Branch == "" {
		req.Branch = "main"
	}
	req.BuildCommand = strings.TrimSpace(req.BuildCommand)
	req.StartCommand = strings.TrimSpace(req.StartCommand)
	if req.Port == 0 {
		req.Port = 3000
	}
	if req.RepoURL == "" {
		return req, "A git repository URL is required for Node.js apps (https repo)."
	}
	u, err := url.Parse(req.RepoURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return req, "Repository URL must be an https URL like https://github.com/owner/repo.git."
	}
	if u.User != nil {
		return req, "Repository URL must not contain credentials; use the GitHub token field for private repositories."
	}
	if req.GitHubToken != "" {
		if !strings.EqualFold(u.Hostname(), "github.com") {
			return req, "A GitHub token can only be used with a github.com repository URL."
		}
		if len(req.GitHubToken) < 20 || len(req.GitHubToken) > 255 ||
			strings.ContainsAny(req.GitHubToken, " \t\r\n\x00") {
			return req, "GitHub token looks invalid (paste the full fine-grained personal access token)."
		}
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return req, "Repository host must be a public host."
	}
	if ip := net.ParseIP(host); ip != nil {
		if !isPublicIP(ip) {
			return req, "Repository host must be a public IP address."
		}
	} else {
		ips, err := lookupIP(host)
		if err != nil || len(ips) == 0 {
			return req, "Repository host does not resolve."
		}
		for _, ip := range ips {
			if !isPublicIP(ip) {
				return req, "Repository host resolves to a non-public address."
			}
		}
	}
	if !gitBranchRe.MatchString(req.Branch) || strings.Contains(req.Branch, "..") ||
		strings.HasSuffix(req.Branch, "/") || strings.HasSuffix(req.Branch, ".lock") {
		return req, "Invalid branch name."
	}
	for _, cmd := range []string{req.BuildCommand, req.StartCommand} {
		if len(cmd) > 500 || strings.ContainsAny(cmd, "\n\r\x00") {
			return req, "Build/start commands must be single-line, max 500 chars."
		}
	}
	if req.Port < 1 || req.Port > 65535 {
		return req, "App port must be 1-65535."
	}
	return req, ""
}

func gitImageTag(serverID string) string {
	return "oz-git-" + shortID(serverID) + ":latest"
}

// gitStack builds the single-service stack for a git-deployed app.
func gitStack(serverID string, git gitConfigRequest) store.StackDefinition {
	return store.StackDefinition{Services: []store.ServiceDef{{
		Name: "node", Image: gitImageTag(serverID), Main: true,
		ContainerPort: git.Port,
		Env:           map[string]string{"PORT": strconv.Itoa(git.Port), "NODE_ENV": "production"},
	}}}
}

func deploymentJSON(d store.Deployment) map[string]any {
	out := map[string]any{
		"id": d.ID, "server_id": d.ServerID, "status": d.Status,
		"commit": d.CommitSHA, "log": d.Log, "error": d.Error,
		"started_at": d.StartedAt.UTC().Format(time.RFC3339),
	}
	if d.FinishedAt != nil {
		out["finished_at"] = d.FinishedAt.UTC().Format(time.RFC3339)
	}
	return out
}

const deploymentLogCap = 64 << 10

// startDeployment records a deployment and runs it in the background.
func (s *Server) startDeployment(actor store.User, srv store.Server) store.Deployment {
	dep := store.Deployment{
		ID: auth.NewID(), ServerID: srv.ID, Status: "running",
		StartedAt: time.Now().UTC(),
	}
	_ = s.store.CreateDeployment(dep)
	_ = s.store.SetServerStatus(srv.ID, store.ServerStatusInstalling, "")
	s.audit(actor.ID, "app.deploy.start", srv.ID+" "+srv.GitRepoURL+"@"+srv.GitBranch)
	go s.runDeployment(dep, srv)
	return dep
}

func (s *Server) runDeployment(dep store.Deployment, srv store.Server) {
	finish := func(status, commit, log, errMsg string) {
		now := time.Now().UTC()
		dep.Status, dep.CommitSHA, dep.Error, dep.FinishedAt = status, commit, errMsg, &now
		if len(log) > deploymentLogCap {
			log = log[:deploymentLogCap] + "\n[omeluvo] build log truncated"
		}
		dep.Log = log
		_ = s.store.UpdateDeployment(dep)
	}
	payloadMap := map[string]any{
		"repo_url": srv.GitRepoURL, "branch": srv.GitBranch,
		"build_command": srv.GitBuildCommand, "start_command": srv.GitStartCommand,
		"port": srv.GitPort, "image": gitImageTag(srv.ID), "deployment_id": dep.ID,
	}
	if srv.GitTokenEnc != "" {
		token, err := s.decryptSecret(srv.GitTokenEnc)
		if err != nil || token == "" {
			finish("failed", "", "", "saved GitHub token could not be decrypted; re-save it in app settings")
			_ = s.store.SetServerStatus(srv.ID, store.ServerStatusError, "GitHub token decrypt failed")
			return
		}
		payloadMap["github_token"] = token
	}
	payload, _ := json.Marshal(payloadMap)
	msg, delivered, timedOut := s.hub.SendRequest(srv.NodeID, AgentCommand{
		Action: "git_deploy", Server: s.specForAction(srv, "git_deploy"), Payload: payload,
	}, 20*time.Minute)
	if !delivered || timedOut {
		reason := "agent offline during deploy"
		if timedOut {
			reason = "deploy timed out"
		}
		finish("failed", "", "", reason)
		_ = s.store.SetServerStatus(srv.ID, store.ServerStatusError, reason)
		return
	}
	var res struct {
		Log    string `json:"log"`
		Commit string `json:"commit"`
		Error  string `json:"error"`
		Failed bool   `json:"failed"`
	}
	_ = json.Unmarshal(msg.Data, &res)
	if res.Failed || (msg.OK != nil && !*msg.OK) {
		errMsg := res.Error
		if errMsg == "" {
			errMsg = msg.Error
		}
		finish("failed", res.Commit, res.Log, errMsg)
		_ = s.store.SetServerStatus(srv.ID, store.ServerStatusError, errMsg)
		return
	}
	// Build succeeded: (re)create the stack with the new image. The
	// agent's create result sets online/degraded via the hub.
	fresh, ok := s.store.ServerByID(srv.ID)
	if !ok {
		finish("failed", res.Commit, res.Log, "app was deleted during deploy")
		return
	}
	_ = s.store.SetServerStatus(srv.ID, store.ServerStatusStarting, "")
	if !s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "create", Server: s.specFor(fresh)}) {
		finish("failed", res.Commit, res.Log, "agent disconnected before app start")
		_ = s.store.SetServerStatus(srv.ID, store.ServerStatusError, "agent disconnected before app start")
		return
	}
	if domains := s.store.ListDomainsByServer(srv.ID); len(domains) > 0 {
		s.syncProxy(srv.NodeID, srv.ID)
	}
	finish("succeeded", res.Commit, res.Log, "")
}

// handleRedeploy: POST /api/v1/apps/{id}/redeploy (member+)
func (s *Server) handleRedeploy(w http.ResponseWriter, r *http.Request) {
	user, srv, _, ok := s.ownedServerRole(w, r, store.TeamRoleMember)
	if !ok {
		return
	}
	if srv.GitRepoURL == "" {
		writeError(w, http.StatusBadRequest, "not_git_app", "This app has no git repository configured.")
		return
	}
	if !s.hub.AgentOnline(srv.NodeID) {
		writeError(w, http.StatusServiceUnavailable, "agent_offline", "The VPS agent is offline.")
		return
	}
	dep := s.startDeployment(user, srv)
	writeJSON(w, http.StatusAccepted, map[string]any{"deployment": deploymentJSON(dep)})
}

// handleListDeployments: GET /api/v1/apps/{id}/deployments (viewer+)
func (s *Server) handleListDeployments(w http.ResponseWriter, r *http.Request) {
	_, srv, ok := s.ownedServer(w, r)
	if !ok {
		return
	}
	out := []map[string]any{}
	for _, d := range s.store.ListDeployments(srv.ID, 20) {
		out = append(out, deploymentJSON(d))
	}
	writeJSON(w, http.StatusOK, map[string]any{"deployments": out})
}

// handleUpdateGitConfig: PUT /api/v1/apps/{id}/git (member+)
func (s *Server) handleUpdateGitConfig(w http.ResponseWriter, r *http.Request) {
	user, srv, _, ok := s.ownedServerRole(w, r, store.TeamRoleMember)
	if !ok {
		return
	}
	var req gitConfigRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	git, errMsg := validateGitConfig(req)
	if errMsg != "" {
		writeError(w, http.StatusBadRequest, "validation_error", errMsg)
		return
	}
	srv.GitRepoURL, srv.GitBranch = git.RepoURL, git.Branch
	srv.GitBuildCommand, srv.GitStartCommand, srv.GitPort = git.BuildCommand, git.StartCommand, git.Port
	if git.ClearGitHubToken {
		srv.GitTokenEnc = ""
	} else if git.GitHubToken != "" {
		enc, err := s.encryptSecret(git.GitHubToken)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Could not store GitHub token.")
			return
		}
		srv.GitTokenEnc = enc
	} else if srv.GitTokenEnc != "" {
		// Keeping a saved token: it may only stay with a github.com repo.
		if u, err := url.Parse(git.RepoURL); err != nil || !strings.EqualFold(u.Hostname(), "github.com") {
			writeError(w, http.StatusBadRequest, "validation_error",
				"A saved GitHub token can only be used with a github.com repository URL; remove the token first.")
			return
		}
	}
	srv.Stack = gitStack(srv.ID, git)
	// Env is encrypted at rest (audit #69): decrypt, update, re-encrypt.
	env := s.decryptEnvMap(srv.Env)
	if env == nil {
		env = map[string]string{}
	}
	env["PORT"] = strconv.Itoa(git.Port)
	encEnv, err := s.encryptEnvMap(env)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not save git config.")
		return
	}
	srv.Env = encEnv
	if err := s.store.UpdateServerGit(srv); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not save git config.")
		return
	}
	s.audit(user.ID, "app.git.update", srv.ID+" "+git.RepoURL+"@"+git.Branch+
		fmt.Sprintf(" token_set=%v", srv.GitTokenEnc != ""))
	app := s.toServerJSONFor(r, user, srv)
	writeJSON(w, http.StatusOK, map[string]any{"app": app, "server": app,
		"note": "Saved. Redeploy to build and run the new config."})
}

// handleAppServices: GET /api/v1/apps/{id}/services (viewer+)
// Live per-service status/stats from the agent; static shape with
// status "unknown" when the agent is offline.
func (s *Server) handleAppServices(w http.ResponseWriter, r *http.Request) {
	_, srv, ok := s.ownedServer(w, r)
	if !ok {
		return
	}
	if s.hub.AgentOnline(srv.NodeID) {
		raw, _ := json.Marshal(map[string]any{})
		msg, delivered, timedOut := s.hub.SendRequest(srv.NodeID, AgentCommand{
			Action: "service_status", Server: s.specForAction(srv, "service_status"), Payload: raw,
		}, 30*time.Second)
		if delivered && !timedOut && (msg.OK == nil || *msg.OK) && len(msg.Data) > 0 {
			var out map[string]any
			_ = json.Unmarshal(msg.Data, &out)
			out["agent_online"] = true
			out["app_status"] = srv.Status
			out["status_reason"] = srv.StatusReason
			writeJSON(w, http.StatusOK, out)
			return
		}
	}
	services := []map[string]any{}
	for _, svc := range srv.Stack.Services {
		services = append(services, map[string]any{
			"name": svc.Name, "image": svc.Image, "main": svc.Main,
			"status": "unknown", "ready": false,
			"container_port": svc.ContainerPort, "depends_on": svc.DependsOn,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"services": services, "agent_online": false,
		"app_status": srv.Status, "status_reason": srv.StatusReason,
		"note": fmt.Sprintf("Agent offline; showing configured services for %s.", srv.Name),
	})
}
