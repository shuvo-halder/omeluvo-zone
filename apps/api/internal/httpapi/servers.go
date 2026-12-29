package httpapi

// Apps API (Phase 2). Code keeps Phase 1 "server" names; routes are exposed
// as both /servers (compat) and /apps (UI). An app is a container stack on
// the customer's VPS, optionally with domains routed by the on-VPS Caddy
// reverse proxy (automatic HTTPS).

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

type gitConfigJSON struct {
	RepoURL      string `json:"repo_url"`
	Branch       string `json:"branch"`
	BuildCommand string `json:"build_command"`
	StartCommand string `json:"start_command"`
	Port         int    `json:"port"`
	// TokenSet reports a saved GitHub token; the token itself is
	// write-only and never returned.
	TokenSet bool `json:"token_set"`
}

type serviceJSON struct {
	Name          string   `json:"name"`
	Image         string   `json:"image"`
	Main          bool     `json:"main"`
	ContainerPort int      `json:"container_port,omitempty"`
	DependsOn     []string `json:"depends_on,omitempty"`
}

type domainJSON struct {
	Hostname  string `json:"hostname"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
}

type serverJSON struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Status       string            `json:"status"`
	NodeID       string            `json:"node_id"`
	NodeName     string            `json:"node_name,omitempty"`
	NodePublicIP string            `json:"node_public_ip,omitempty"`
	TemplateID   string            `json:"template_id"`
	TemplateSlug string            `json:"template_slug"`
	Category     string            `json:"category,omitempty"`
	ContainerID  string            `json:"container_id,omitempty"`
	MemoryMB     int               `json:"memory_mb"`
	CPULimit     int               `json:"cpu_limit"`
	DiskMB       int               `json:"disk_mb"`
	Port         int               `json:"port"`
	PublicPort   bool              `json:"public_port"`
	Protocol     string            `json:"protocol"`
	Domains      []domainJSON      `json:"domains"`
	Env          map[string]string `json:"env"`
	OwnerID      string            `json:"owner_id"`
	// Shared/Role (audit #11): set when the caller is a team member of
	// the owner account; Role is the caller's role (owner|admin|member|viewer).
	Shared bool   `json:"shared"`
	Role   string `json:"role"`
	// Git deploy (audit #13) + degraded reason.
	StatusReason string         `json:"status_reason,omitempty"`
	Git          *gitConfigJSON `json:"git,omitempty"`
	Services     []serviceJSON  `json:"services"`
	CreatedAt    string         `json:"created_at"`
	UpdatedAt    string         `json:"updated_at"`
}

// envMask replaces env values for team members (audit #69): members
// can operate apps and edit env, but only owner/admin see the actual
// values. Submitting the mask back on env update keeps the stored
// value (see handleUpdateEnv).
const envMask = "••••••••"

// toServerJSONFor renders an app for actor, marking shared team access
// and redacting env values for viewers, masking them for members.
// API-key auth (any scope, audit #77) also gets masked env: a leaked
// read key must not become a decrypted-secrets dump via app detail.
func (s *Server) toServerJSONFor(r *http.Request, actor store.User, srv store.Server) serverJSON {
	out := s.toServerJSON(srv)
	if isAPIKeyAuth(r) {
		for k, v := range out.Env {
			if v != "" {
				out.Env[k] = envMask
			}
		}
	}
	if role, ok := s.teamRole(actor, srv.OwnerID); ok {
		out.Role = role
		out.Shared = role != store.TeamRoleOwner
		switch role {
		case store.TeamRoleViewer:
			out.Env = map[string]string{}
		case store.TeamRoleMember:
			for k, v := range out.Env {
				if v != "" {
					out.Env[k] = envMask
				}
			}
		}
	}
	return out
}

func (s *Server) toServerJSON(srv store.Server) serverJSON {
	out := serverJSON{
		ID: srv.ID, Name: srv.Name, Status: srv.Status, NodeID: srv.NodeID,
		TemplateID: srv.TemplateID, TemplateSlug: srv.TemplateSlug,
		ContainerID: srv.ContainerID, MemoryMB: srv.MemoryMB, CPULimit: srv.CPULimit,
		DiskMB: srv.DiskMB, Port: srv.Port, PublicPort: srv.PublicPort, Protocol: srv.Protocol,
		Domains: []domainJSON{}, Env: s.decryptEnvMap(srv.Env), OwnerID: srv.OwnerID, Role: store.TeamRoleOwner,
		StatusReason: srv.StatusReason, Services: []serviceJSON{},
		CreatedAt: srv.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt: srv.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if out.Env == nil {
		out.Env = map[string]string{}
	}
	if node, ok := s.store.NodeByID(srv.NodeID); ok {
		out.NodeName = node.Name
		out.NodePublicIP = node.PublicIP
	}
	if tpl, ok := s.store.TemplateByID(srv.TemplateID); ok {
		out.Category = tpl.Category
	}
	if srv.GitRepoURL != "" {
		out.Git = &gitConfigJSON{RepoURL: srv.GitRepoURL, Branch: srv.GitBranch,
			BuildCommand: srv.GitBuildCommand, StartCommand: srv.GitStartCommand, Port: srv.GitPort,
			TokenSet: srv.GitTokenEnc != ""}
	}
	for _, svc := range srv.Stack.Services {
		out.Services = append(out.Services, serviceJSON{Name: svc.Name, Image: svc.Image,
			Main: svc.Main, ContainerPort: svc.ContainerPort, DependsOn: svc.DependsOn})
	}
	for _, d := range s.store.ListDomainsByServer(srv.ID) {
		out.Domains = append(out.Domains, domainJSON{
			Hostname: d.Hostname, Status: d.Status,
			CreatedAt: d.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	return out
}

// allocatePort picks the preferred port when free on the node, otherwise the
// next free port above it (then wraps to 20000+).
func allocatePort(used map[int]bool, preferred int) (int, bool) {
	if preferred < 1 || preferred > 65535 {
		preferred = 20000
	}
	for p := preferred; p <= 65535; p++ {
		if !used[p] {
			return p, true
		}
	}
	for p := 20000; p < preferred; p++ {
		if !used[p] {
			return p, true
		}
	}
	return 0, false
}

func (s *Server) handleListTemplates(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticate(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": s.store.ListTemplates()})
}

// handlePublicTemplates serves the marketing /templates page without
// auth (issue #68). Only display fields leave the API — stack
// definitions, docker images and template variables stay behind the
// authenticated GET /api/v1/templates.
func (s *Server) handlePublicTemplates(w http.ResponseWriter, r *http.Request) {
	type publicTemplate struct {
		Slug            string `json:"slug"`
		Name            string `json:"name"`
		Description     string `json:"description"`
		Category        string `json:"category"`
		NeedsDomain     bool   `json:"needs_domain"`
		DefaultMemoryMB int    `json:"default_memory_mb"`
		DefaultPort     int    `json:"default_port"`
	}
	out := make([]publicTemplate, 0)
	for _, t := range s.store.ListTemplates() {
		out = append(out, publicTemplate{
			Slug: t.Slug, Name: t.Name, Description: t.Description,
			Category: t.Category, NeedsDomain: t.NeedsDomain,
			DefaultMemoryMB: t.DefaultMemoryMB, DefaultPort: t.DefaultPort,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": out})
}

var (
	serverNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _.-]{0,63}$`)
	envKeyRe     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	hostnameRe   = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,}$`)
	imageRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9._\-/:@]{0,254}$`)
)

// validHostname normalizes and validates a domain name for the proxy.
// Normalization (issue #68, mirrored by normalizeDomain in the web
// client) strips scheme, path/query/fragment, port and trailing
// dot(s) and lowercases, so a pasted URL like
// "HTTPS://Blog.Example.com.:8443/post" becomes "blog.example.com".
func validHostname(raw string) (string, bool) {
	host := strings.ToLower(strings.TrimSpace(raw))
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	if i := strings.LastIndex(host, ":"); i >= 0 {
		if port := host[i+1:]; port != "" && strings.Trim(port, "0123456789") == "" {
			host = host[:i]
		}
	}
	host = strings.TrimRight(host, ".")
	if len(host) > 253 || !hostnameRe.MatchString(host) {
		return "", false
	}
	return host, true
}

// validateEnv checks user env vars; generated-secret keys are rejected.
func validateEnv(env map[string]string, generated map[string]bool) (map[string]string, string) {
	if len(env) > 50 {
		return nil, "Too many env vars (max 50)."
	}
	out := map[string]string{}
	for k, v := range env {
		if !envKeyRe.MatchString(k) {
			return nil, fmt.Sprintf("Invalid env var name %q.", k)
		}
		if generated[k] {
			return nil, fmt.Sprintf("Env var %s is generated by the panel and cannot be set.", k)
		}
		if len(v) > 1024 {
			return nil, fmt.Sprintf("Env var %s is too long (max 1024 chars).", k)
		}
		out[k] = v
	}
	return out, ""
}

func generateSecret() string {
	token, err := auth.GenerateToken()
	if err != nil {
		return auth.NewID()
	}
	// URL/connection-string friendly, 32 chars.
	token = strings.NewReplacer("-", "", "_", "").Replace(token)
	if len(token) > 32 {
		token = token[:32]
	}
	return token
}

type createServerRequest struct {
	Name          string            `json:"name"`
	NodeID        string            `json:"node_id"`
	TemplateSlug  string            `json:"template_slug"`
	TemplateID    string            `json:"template_id"`
	CustomImage   string            `json:"custom_image"`
	ContainerPort int               `json:"container_port"`
	Domain        string            `json:"domain"`
	PublicPort    bool              `json:"public_port"`
	MemoryMB      int               `json:"memory_mb"`
	CPULimit      int               `json:"cpu_limit"`
	Env           map[string]string `json:"env"`
	// Git deploy config (audit #13; required for node-app).
	Git *gitConfigRequest `json:"git"`
}

func (s *Server) handleCreateServer(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req createServerRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !s.requireNotSuspended(w, user) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if !serverNameRe.MatchString(name) {
		writeError(w, http.StatusBadRequest, "validation_error",
			"App name must be 1-64 chars: letters, numbers, space, _ . -")
		return
	}
	node, ok := s.store.NodeByID(strings.TrimSpace(req.NodeID))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "VPS not found.")
		return
	}
	// Creating an app on a shared VPS needs admin on the owner's
	// account (audit #11); the app counts against the OWNER's plan.
	role, related := s.teamRole(user, node.OwnerID)
	if !related {
		writeError(w, http.StatusNotFound, "not_found", "VPS not found.")
		return
	}
	if !requireRole(w, role, store.TeamRoleAdmin) {
		return
	}
	owner, found := s.store.UserByID(node.OwnerID)
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "VPS not found.")
		return
	}
	if owner.Suspended() && owner.ID != user.ID {
		writeError(w, http.StatusForbidden, "account_suspended", "The owner's account is suspended.")
		return
	}
	plan := s.planFor(owner)
	if s.store.CountServersByOwner(owner.ID) >= plan.ServerLimit {
		writeError(w, http.StatusForbidden, "plan_limit_exceeded",
			fmt.Sprintf("The %s plan allows %d app(s). Upgrade to create more.", plan.Name, plan.ServerLimit))
		return
	}
	if node.Status != store.NodeStatusOnline || !s.hub.AgentOnline(node.ID) {
		writeError(w, http.StatusServiceUnavailable, "node_offline",
			"VPS agent is not connected. Start the agent on your VPS and try again.")
		return
	}

	// Resolve template: catalog slug/id, or a custom Docker image.
	var tpl store.Template
	customImage := strings.TrimSpace(req.CustomImage)
	if customImage != "" {
		if !imageRe.MatchString(customImage) {
			writeError(w, http.StatusBadRequest, "validation_error", "Invalid Docker image name.")
			return
		}
		tpl, ok = s.store.TemplateBySlug("custom-image")
		if !ok {
			writeError(w, http.StatusInternalServerError, "internal_error", "Custom template missing.")
			return
		}
	} else if req.TemplateSlug != "" {
		tpl, ok = s.store.TemplateBySlug(strings.TrimSpace(req.TemplateSlug))
	} else if req.TemplateID != "" {
		tpl, ok = s.store.TemplateByID(strings.TrimSpace(req.TemplateID))
	} else {
		writeError(w, http.StatusBadRequest, "validation_error",
			"Pick an app from the catalog (template_slug) or provide custom_image.")
		return
	}
	if !ok || (!tpl.Active && customImage == "") {
		writeError(w, http.StatusNotFound, "not_found", "App template not found.")
		return
	}

	// Stack snapshot + container port.
	stack := tpl.Stack
	containerPort := tpl.DefaultPort
	if customImage != "" {
		containerPort = req.ContainerPort
		if containerPort == 0 {
			containerPort = 8080
		}
		if containerPort < 1 || containerPort > 65535 {
			writeError(w, http.StatusBadRequest, "validation_error", "container_port must be 1-65535.")
			return
		}
		stack = store.StackDefinition{Services: []store.ServiceDef{{
			Name: "app", Image: customImage, Main: true, ContainerPort: containerPort,
			Volumes: []store.VolumeDef{{Name: "app-data", Mount: "/data"}},
		}}}
	}

	// Node.js git deploy (audit #13): repo config required, stack is
	// the git-built image. Public repos only in v1.
	var gitCfg *gitConfigRequest
	if tpl.Slug == "node-app" && customImage == "" {
		if req.Git == nil {
			writeError(w, http.StatusBadRequest, "validation_error",
				"Node.js apps deploy from git: provide git.repo_url (https repo), branch, build/start commands and port. Private GitHub repos also need git.github_token.")
			return
		}
		validated, errMsg := validateGitConfig(*req.Git)
		if errMsg != "" {
			writeError(w, http.StatusBadRequest, "validation_error", errMsg)
			return
		}
		gitCfg = &validated
		containerPort = gitCfg.Port
	}

	memoryMB := req.MemoryMB
	if memoryMB == 0 {
		memoryMB = tpl.DefaultMemoryMB
	}
	if memoryMB < 128 || memoryMB > 65536 {
		writeError(w, http.StatusBadRequest, "validation_error", "memory_mb must be between 128 and 65536.")
		return
	}
	cpuLimit := req.CPULimit
	if cpuLimit == 0 {
		cpuLimit = 100
	}
	if cpuLimit < 10 || cpuLimit > 1600 {
		writeError(w, http.StatusBadRequest, "validation_error", "cpu_limit must be between 10 and 1600 (percent of one core).")
		return
	}

	// Env: template defaults + user overrides; generated secrets separate.
	generated := map[string]bool{}
	secrets := map[string]string{}
	env := map[string]string{}
	for _, v := range tpl.Variables {
		if v.Generated {
			generated[v.Key] = true
			secrets[v.Key] = generateSecret()
		} else {
			env[v.Key] = v.DefaultValue
		}
	}
	userEnv, errMsg := validateEnv(req.Env, generated)
	if errMsg != "" {
		writeError(w, http.StatusBadRequest, "validation_error", errMsg)
		return
	}
	for k, v := range userEnv {
		env[k] = v
	}

	// Host port: databases private unless public_port; web/custom apps get a
	// host port as proxy-less fallback (domain traffic goes via Caddy).
	isDatabase := tpl.Category == store.CategoryDatabase
	port := 0
	publicPort := req.PublicPort
	if !isDatabase || publicPort {
		// Databases also get a 20000+ host port: the native port (3306…)
		// often collides with a host-installed database.
		preferred := 20000
		allocated, ok := allocatePort(s.store.UsedPortsByNode(node.ID), preferred)
		if !ok {
			writeError(w, http.StatusConflict, "no_allocation", "No free port available on this VPS.")
			return
		}
		port = allocated
		publicPort = true
	}

	// Optional domain, validated before anything is created.
	domain := ""
	if strings.TrimSpace(req.Domain) != "" {
		var valid bool
		domain, valid = validHostname(req.Domain)
		if !valid {
			writeError(w, http.StatusBadRequest, "validation_error",
				"Domain must be a valid hostname like app.example.com.")
			return
		}
		if isDatabase {
			writeError(w, http.StatusBadRequest, "validation_error",
				"Databases cannot have a domain; use the public port instead.")
			return
		}
	}

	encSecrets, err := s.encryptSecretsMap(secrets)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not store app secrets.")
		return
	}
	now := time.Now().UTC()
	serverID := auth.NewID()
	if gitCfg != nil {
		stack = gitStack(serverID, *gitCfg)
		env["PORT"] = fmt.Sprintf("%d", gitCfg.Port)
	}
	// Env values are encrypted at rest (audit #69); `env` stays plain
	// for the shown-once credentials below.
	encEnv, err := s.encryptEnvMap(env)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not store app env vars.")
		return
	}
	srv := store.Server{
		ID: serverID, OwnerID: owner.ID, NodeID: node.ID,
		TemplateID: tpl.ID, TemplateSlug: tpl.Slug, Name: name,
		Status: store.ServerStatusInstalling, MemoryMB: memoryMB,
		CPULimit: cpuLimit, DiskMB: 10240, Port: port, PublicPort: publicPort,
		Protocol: "tcp", Env: encEnv, Stack: stack, Secrets: encSecrets,
		CreatedAt: now, UpdatedAt: now,
	}
	if gitCfg != nil {
		srv.GitRepoURL, srv.GitBranch = gitCfg.RepoURL, gitCfg.Branch
		srv.GitBuildCommand, srv.GitStartCommand, srv.GitPort = gitCfg.BuildCommand, gitCfg.StartCommand, gitCfg.Port
		if gitCfg.GitHubToken != "" {
			enc, err := s.encryptSecret(gitCfg.GitHubToken)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "Could not store GitHub token.")
				return
			}
			srv.GitTokenEnc = enc
		}
	}
	// Atomic count+create in the store: the early limit check above is
	// for a fast, clear error; this one cannot be raced by concurrent
	// creates (audit issue #3).
	if err := s.store.CreateServerWithinLimit(srv, plan.ServerLimit); err != nil {
		if errors.Is(err, store.ErrPlanLimitExceeded) {
			writeError(w, http.StatusForbidden, "plan_limit_exceeded",
				fmt.Sprintf("Your %s plan allows %d app(s). Upgrade to create more.", plan.Name, plan.ServerLimit))
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create app.")
		return
	}
	if domain != "" {
		err := s.store.CreateDomain(store.Domain{
			ID: auth.NewID(), ServerID: srv.ID, NodeID: node.ID,
			Hostname: domain, Status: store.DomainStatusPending, CreatedAt: now,
		})
		if err != nil {
			_ = s.store.DeleteServer(srv.ID)
			if errors.Is(err, store.ErrDomainTaken) {
				writeError(w, http.StatusConflict, "domain_taken",
					"That domain is already used by another app on this VPS.")
				return
			}
			writeError(w, http.StatusInternalServerError, "internal_error", "Could not attach domain.")
			return
		}
	}
	s.audit(user.ID, "server.create", srv.ID+" "+name+" node="+node.ID+" template="+tpl.Slug)
	s.emitWebhook(owner.ID, "app.created", map[string]any{"app_id": srv.ID, "name": srv.Name, "node_id": node.ID, "template": tpl.Slug})
	if gitCfg != nil {
		dep := s.startDeployment(user, srv)
		resp := map[string]any{"server": s.toServerJSONFor(r, user, srv), "app": s.toServerJSONFor(r, user, srv),
			"deployment": deploymentJSON(dep)}
		if domain != "" {
			resp["dns"] = dnsGuidance(domain, node)
		}
		writeJSON(w, http.StatusCreated, resp)
		return
	}
	if !s.hub.SendCommand(node.ID, AgentCommand{Action: "create", Server: s.specFor(srv)}) {
		_ = s.store.UpdateServerState(srv.ID, store.ServerStatusError, "")
		writeError(w, http.StatusServiceUnavailable, "node_offline",
			"App record created but the agent disconnected before provisioning; delete and retry when the VPS is online.")
		return
	}
	if domain != "" {
		s.syncProxy(node.ID, srv.ID)
		s.audit(user.ID, "domain.attach", srv.ID+" "+domain)
	}

	resp := map[string]any{"server": s.toServerJSONFor(r, user, srv), "app": s.toServerJSONFor(r, user, srv)}
	plainSrv := srv
	plainSrv.Secrets = secrets // shown once, never stored in plaintext
	plainSrv.Env = env
	if creds := credentialsOnce(tpl, plainSrv, node); len(creds) > 0 {
		resp["credentials_once"] = creds
	}
	if domain != "" {
		resp["dns"] = dnsGuidance(domain, node)
	}
	writeJSON(w, http.StatusCreated, resp)
}

// credentialsOnce returns secrets shown exactly once at create: database
// connection strings and admin passwords the owner must save.
func credentialsOnce(tpl store.Template, srv store.Server, node store.Node) map[string]string {
	host := node.PublicIP
	if host == "" {
		host = node.Hostname
	}
	if host == "" {
		host = "your-vps-ip"
	}
	port := srv.Port
	if port == 0 {
		port = tpl.DefaultPort
	}
	esc := url.PathEscape
	switch tpl.Slug {
	case "mysql":
		return map[string]string{
			"connection_string": fmt.Sprintf("mysql://%s:%s@%s:%d/%s",
				esc(srv.Env["MYSQL_USER"]), esc(srv.Secrets["db_password"]), host, port, srv.Env["MYSQL_DATABASE"]),
			"note": "Save this now — it is shown only once. Port is private unless public port is enabled.",
		}
	case "postgresql":
		return map[string]string{
			"connection_string": fmt.Sprintf("postgres://%s:%s@%s:%d/%s",
				esc(srv.Env["POSTGRES_USER"]), esc(srv.Secrets["db_password"]), host, port, srv.Env["POSTGRES_DB"]),
			"note": "Save this now — it is shown only once. Port is private unless public port is enabled.",
		}
	case "redis":
		return map[string]string{
			"connection_string": fmt.Sprintf("redis://:%s@%s:%d", esc(srv.Secrets["redis_password"]), host, port),
			"note":              "Save this now — it is shown only once. Port is private unless public port is enabled.",
		}
	case "nextcloud":
		return map[string]string{
			"admin_user":     srv.Env["NEXTCLOUD_ADMIN_USER"],
			"admin_password": srv.Secrets["admin_password"],
			"note":           "Save the admin password now — it is shown only once.",
		}
	}
	return nil
}

func dnsGuidance(domain string, node store.Node) map[string]any {
	ip := node.PublicIP
	if ip == "" {
		ip = "<your VPS public IP>"
	}
	return map[string]any{
		"record_type": "A",
		"host":        domain,
		"value":       ip,
		"note":        "Point an A record for " + domain + " to " + ip + ", then HTTPS is issued automatically by Caddy once DNS resolves.",
	}
}

// ownedServer resolves an app the caller owns or shares via team
// membership (viewer+; audit #11). Mutating handlers additionally call
// requireRole with their minimum. Non-members get 404.
func (s *Server) ownedServer(w http.ResponseWriter, r *http.Request) (store.User, store.Server, bool) {
	user, srv, _, ok := s.accessibleServer(w, r, store.TeamRoleViewer)
	return user, srv, ok
}

// ownedServerRole is ownedServer plus the caller's team role.
func (s *Server) ownedServerRole(w http.ResponseWriter, r *http.Request, minRole string) (store.User, store.Server, string, bool) {
	return s.accessibleServer(w, r, minRole)
}

func (s *Server) handleListServersV1(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	servers := s.store.ListServersByOwner(user.ID)
	// Shared apps from accounts the caller is a team member of (#11).
	for _, m := range s.store.TeamMemberships(user.ID) {
		servers = append(servers, s.store.ListServersByOwner(m.OwnerID)...)
	}
	out := make([]serverJSON, 0, len(servers))
	for _, srv := range servers {
		out = append(out, s.toServerJSONFor(r, user, srv))
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": out, "apps": out})
}

func (s *Server) handleGetServer(w http.ResponseWriter, r *http.Request) {
	user, srv, ok := s.ownedServer(w, r)
	if !ok {
		return
	}
	app := s.toServerJSONFor(r, user, srv)
	writeJSON(w, http.StatusOK, map[string]any{"server": app, "app": app})
}

type powerRequest struct {
	Action string `json:"action"`
}

func (s *Server) handleServerPower(w http.ResponseWriter, r *http.Request) {
	user, srv, _, ok := s.ownedServerRole(w, r, store.TeamRoleMember)
	if !ok {
		return
	}
	var req powerRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	transitional := map[string]string{
		"start": store.ServerStatusStarting, "restart": store.ServerStatusStarting,
		"stop": store.ServerStatusStopping, "kill": store.ServerStatusStopping,
	}
	next, valid := transitional[action]
	if !valid {
		writeError(w, http.StatusBadRequest, "validation_error", "action must be start, stop, restart or kill.")
		return
	}
	if !s.hub.SendCommand(srv.NodeID, AgentCommand{Action: action, Server: s.specForAction(srv, action)}) {
		writeError(w, http.StatusServiceUnavailable, "node_offline", "VPS agent is not connected.")
		return
	}
	_ = s.store.UpdateServerState(srv.ID, next, "")
	s.audit(user.ID, "server.power."+action, srv.ID+" "+srv.Name)
	srv.Status = next
	app := s.toServerJSONFor(r, user, srv)
	writeJSON(w, http.StatusAccepted, map[string]any{"server": app, "app": app})
}

func (s *Server) handleDeleteServer(w http.ResponseWriter, r *http.Request) {
	user, srv, _, ok := s.ownedServerRole(w, r, store.TeamRoleAdmin)
	if !ok {
		return
	}
	// Best effort: tell the agent to remove containers+volumes+network. The
	// record is deleted regardless so a dead VPS cannot trap the quota.
	sent := s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "remove", Server: s.specForAction(srv, "remove")})
	for _, d := range s.store.ListDomainsByServer(srv.ID) {
		_ = s.store.DeleteDomain(srv.ID, d.Hostname)
	}
	if err := s.store.DeleteServer(srv.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not delete app.")
		return
	}
	if sent {
		s.syncProxy(srv.NodeID, "")
	}
	s.audit(user.ID, "server.delete", fmt.Sprintf("%s %s agent_notified=%v", srv.ID, srv.Name, sent))
	s.emitWebhook(srv.OwnerID, "app.deleted", map[string]any{"app_id": srv.ID, "name": srv.Name, "node_id": srv.NodeID})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "agent_notified": sent})
}

func (s *Server) handleServerStats(w http.ResponseWriter, r *http.Request) {
	_, srv, ok := s.ownedServer(w, r)
	if !ok {
		return
	}
	s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "stats", Server: s.specForAction(srv, "stats")})
	if stats, found := s.hub.LastStats(srv.ID); found {
		writeJSON(w, http.StatusOK, map[string]any{"stats": stats, "status": srv.Status})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"stats": nil, "status": srv.Status})
}

// --- domains ---------------------------------------------------------------

type domainRequest struct {
	Hostname string `json:"hostname"`
	Domain   string `json:"domain"`
}

func (s *Server) handleAttachDomain(w http.ResponseWriter, r *http.Request) {
	user, srv, _, ok := s.ownedServerRole(w, r, store.TeamRoleMember)
	if !ok {
		return
	}
	var req domainRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	raw := req.Hostname
	if raw == "" {
		raw = req.Domain
	}
	hostname, valid := validHostname(raw)
	if !valid {
		writeError(w, http.StatusBadRequest, "validation_error",
			"Domain must be a valid hostname like app.example.com.")
		return
	}
	if tpl, found := s.store.TemplateByID(srv.TemplateID); found && tpl.Category == store.CategoryDatabase {
		writeError(w, http.StatusBadRequest, "validation_error",
			"Databases cannot have a domain; use the public port instead.")
		return
	}
	if !s.hub.AgentOnline(srv.NodeID) {
		writeError(w, http.StatusServiceUnavailable, "node_offline", "VPS agent is not connected.")
		return
	}
	now := time.Now().UTC()
	err := s.store.CreateDomain(store.Domain{
		ID: auth.NewID(), ServerID: srv.ID, NodeID: srv.NodeID,
		Hostname: hostname, Status: store.DomainStatusPending, CreatedAt: now,
	})
	if errors.Is(err, store.ErrDomainTaken) {
		writeError(w, http.StatusConflict, "domain_taken",
			"That domain is already used by another app on this VPS.")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not attach domain.")
		return
	}
	s.audit(user.ID, "domain.attach", srv.ID+" "+hostname)
	// Recreate so domain-dependent env (N8N_HOST, WEBHOOK_URL, Ghost url,
	// Nextcloud trusted domains) picks up the new domain, then sync proxy.
	s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "create", Server: s.specFor(srv)})
	s.syncProxy(srv.NodeID, srv.ID)
	node, _ := s.store.NodeByID(srv.NodeID)
	app := s.toServerJSONFor(r, user, srv)
	writeJSON(w, http.StatusCreated, map[string]any{
		"server": app, "app": app, "dns": dnsGuidance(hostname, node),
	})
}

func (s *Server) handleDetachDomain(w http.ResponseWriter, r *http.Request) {
	user, srv, _, ok := s.ownedServerRole(w, r, store.TeamRoleMember)
	if !ok {
		return
	}
	hostname, valid := validHostname(r.PathValue("hostname"))
	if !valid {
		writeError(w, http.StatusBadRequest, "validation_error", "Invalid hostname.")
		return
	}
	if err := s.store.DeleteDomain(srv.ID, hostname); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Domain not attached to this app.")
		return
	}
	s.audit(user.ID, "domain.detach", srv.ID+" "+hostname)
	if s.hub.AgentOnline(srv.NodeID) {
		s.syncProxy(srv.NodeID, srv.ID)
	}
	app := s.toServerJSONFor(r, user, srv)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "server": app, "app": app})
}

// --- env vars & public port ------------------------------------------------

type envRequest struct {
	Env map[string]string `json:"env"`
}

func (s *Server) handleUpdateEnv(w http.ResponseWriter, r *http.Request) {
	user, srv, role, ok := s.ownedServerRole(w, r, store.TeamRoleMember)
	if !ok {
		return
	}
	var req envRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	generated := map[string]bool{}
	if tpl, found := s.store.TemplateByID(srv.TemplateID); found {
		for _, key := range tpl.GeneratedSecretKeys() {
			generated[key] = true
		}
	}
	env, errMsg := validateEnv(req.Env, generated)
	if errMsg != "" {
		writeError(w, http.StatusBadRequest, "validation_error", errMsg)
		return
	}
	// Members see masked values (audit #69); a mask submitted back
	// means "keep the stored value", never store the mask itself.
	if role == store.TeamRoleMember {
		existing := s.decryptEnvMap(srv.Env)
		for k, v := range env {
			if v == envMask {
				old, exists := existing[k]
				if !exists {
					writeError(w, http.StatusBadRequest, "validation_error",
						"Env var "+k+" has a masked value but no stored value to keep.")
					return
				}
				env[k] = old
			}
		}
	}
	// Keep template defaults for keys the client omitted.
	if tpl, found := s.store.TemplateByID(srv.TemplateID); found {
		for _, v := range tpl.Variables {
			if !v.Generated {
				if _, exists := env[v.Key]; !exists {
					env[v.Key] = v.DefaultValue
				}
			}
		}
	}
	encEnv, err := s.encryptEnvMap(env)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not update env vars.")
		return
	}
	if err := s.store.UpdateServerEnv(srv.ID, encEnv); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not update env vars.")
		return
	}
	srv.Env = encEnv
	s.audit(user.ID, "server.env.update", srv.ID+" "+srv.Name)
	applied := false
	if s.hub.AgentOnline(srv.NodeID) {
		// Recreate containers (volumes kept) so new env takes effect.
		applied = s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "create", Server: s.specFor(srv)})
		if applied {
			_ = s.store.UpdateServerState(srv.ID, store.ServerStatusStarting, "")
			srv.Status = store.ServerStatusStarting
		}
	}
	app := s.toServerJSONFor(r, user, srv)
	writeJSON(w, http.StatusOK, map[string]any{
		"server": app, "app": app, "applied": applied,
		"note": "Env vars apply on recreate; if the VPS is offline they apply on next start.",
	})
}

type publicPortRequest struct {
	Enabled bool `json:"enabled"`
}

func (s *Server) handlePublicPort(w http.ResponseWriter, r *http.Request) {
	user, srv, _, ok := s.ownedServerRole(w, r, store.TeamRoleMember)
	if !ok {
		return
	}
	var req publicPortRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	port := 0
	if req.Enabled {
		// Always the 20000+ range (audit #69): publishing a database
		// on its native port (3306/5432/6379) collides with a
		// host-installed database and advertises the service to
		// internet-wide scanners probing the well-known port.
		preferred := 20000
		used := s.store.UsedPortsByNode(srv.NodeID)
		delete(used, srv.Port)
		allocated, ok := allocatePort(used, preferred)
		if !ok {
			writeError(w, http.StatusConflict, "no_allocation", "No free port available on this VPS.")
			return
		}
		port = allocated
	}
	if err := s.store.UpdateServerPort(srv.ID, port, req.Enabled); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not update public port.")
		return
	}
	srv.Port = port
	srv.PublicPort = req.Enabled
	s.audit(user.ID, "server.public_port", fmt.Sprintf("%s enabled=%v port=%d", srv.ID, req.Enabled, port))
	applied := false
	if s.hub.AgentOnline(srv.NodeID) {
		applied = s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "create", Server: s.specFor(srv)})
	}
	app := s.toServerJSONFor(r, user, srv)
	writeJSON(w, http.StatusOK, map[string]any{"server": app, "app": app, "applied": applied})
}
