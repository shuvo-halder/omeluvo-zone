package httpapi

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

type serverJSON struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Status       string `json:"status"`
	NodeID       string `json:"node_id"`
	NodeName     string `json:"node_name,omitempty"`
	TemplateID   string `json:"template_id"`
	TemplateSlug string `json:"template_slug"`
	ContainerID  string `json:"container_id,omitempty"`
	MemoryMB     int    `json:"memory_mb"`
	CPULimit     int    `json:"cpu_limit"`
	DiskMB       int    `json:"disk_mb"`
	Port         int    `json:"port"`
	Protocol     string `json:"protocol"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

func (s *Server) toServerJSON(srv store.Server) serverJSON {
	out := serverJSON{
		ID: srv.ID, Name: srv.Name, Status: srv.Status, NodeID: srv.NodeID,
		TemplateID: srv.TemplateID, TemplateSlug: srv.TemplateSlug,
		ContainerID: srv.ContainerID, MemoryMB: srv.MemoryMB, CPULimit: srv.CPULimit,
		DiskMB: srv.DiskMB, Port: srv.Port, Protocol: srv.Protocol,
		CreatedAt: srv.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt: srv.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if node, ok := s.store.NodeByID(srv.NodeID); ok {
		out.NodeName = node.Name
	}
	return out
}

// allocatePort picks the template default port when free on the node,
// otherwise the next free port above it (then wraps to 20000+).
func allocatePort(used map[int]bool, preferred int) (int, bool) {
	if preferred < 1 || preferred > 65535 {
		preferred = 25565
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

var serverNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _.-]{0,63}$`)

type createServerRequest struct {
	Name         string            `json:"name"`
	NodeID       string            `json:"node_id"`
	TemplateSlug string            `json:"template_slug"`
	TemplateID   string            `json:"template_id"`
	MemoryMB     int               `json:"memory_mb"`
	CPULimit     int               `json:"cpu_limit"`
	Env          map[string]string `json:"env"`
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
	name := strings.TrimSpace(req.Name)
	if !serverNameRe.MatchString(name) {
		writeError(w, http.StatusBadRequest, "validation_error",
			"Server name must be 1-64 chars: letters, numbers, space, _ . -")
		return
	}
	plan, found := s.store.PlanBySlug(user.PlanSlug)
	if !found {
		plan, _ = s.store.PlanBySlug("free")
	}
	if s.store.CountServersByOwner(user.ID) >= plan.ServerLimit {
		writeError(w, http.StatusForbidden, "plan_limit_exceeded",
			fmt.Sprintf("Your %s plan allows %d server(s). Upgrade to create more.", plan.Name, plan.ServerLimit))
		return
	}
	node, ok := s.store.NodeByID(strings.TrimSpace(req.NodeID))
	if !ok || node.OwnerID != user.ID {
		writeError(w, http.StatusNotFound, "not_found", "Node not found.")
		return
	}
	if node.Status != store.NodeStatusOnline || !s.hub.AgentOnline(node.ID) {
		writeError(w, http.StatusServiceUnavailable, "node_offline",
			"Node agent is not connected. Start the agent on your VPS and try again.")
		return
	}
	var tpl store.Template
	if req.TemplateSlug != "" {
		tpl, ok = s.store.TemplateBySlug(strings.TrimSpace(req.TemplateSlug))
	} else if req.TemplateID != "" {
		tpl, ok = s.store.TemplateByID(strings.TrimSpace(req.TemplateID))
	} else {
		tpl, ok = s.store.TemplateBySlug("minecraft-java")
	}
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "Template not found.")
		return
	}
	memoryMB := req.MemoryMB
	if memoryMB == 0 {
		memoryMB = 2048
	}
	if memoryMB < 512 || memoryMB > 65536 {
		writeError(w, http.StatusBadRequest, "validation_error", "memory_mb must be between 512 and 65536.")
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
	// Resolve env: template defaults, then user overrides for known keys only.
	env := map[string]string{}
	known := map[string]bool{}
	for _, v := range tpl.Variables {
		env[v.Key] = v.DefaultValue
		known[v.Key] = true
	}
	for k, v := range req.Env {
		if known[k] && len(v) <= 512 {
			env[k] = v
		}
	}
	port, ok := allocatePort(s.store.UsedPortsByNode(node.ID), tpl.DefaultPort)
	if !ok {
		writeError(w, http.StatusConflict, "no_allocation", "No free port available on this node.")
		return
	}
	now := time.Now().UTC()
	srv := store.Server{
		ID: auth.NewID(), OwnerID: user.ID, NodeID: node.ID,
		TemplateID: tpl.ID, TemplateSlug: tpl.Slug, Name: name,
		Status: store.ServerStatusInstalling, MemoryMB: memoryMB,
		CPULimit: cpuLimit, DiskMB: 10240, Port: port, Protocol: "tcp",
		Env: env, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.store.CreateServer(srv); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not create server.")
		return
	}
	s.audit(user.ID, "server.create", srv.ID+" "+name+" node="+node.ID+" template="+tpl.Slug)
	if !s.hub.SendCommand(node.ID, AgentCommand{Action: "create", Server: s.specFor(srv)}) {
		_ = s.store.UpdateServerState(srv.ID, store.ServerStatusError, "")
		srv.Status = store.ServerStatusError
		writeError(w, http.StatusServiceUnavailable, "node_offline",
			"Server record created but the agent disconnected before provisioning; delete and retry when the node is online.")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"server": s.toServerJSON(srv)})
}

func (s *Server) ownedServer(w http.ResponseWriter, r *http.Request) (store.User, store.Server, bool) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return store.User{}, store.Server{}, false
	}
	srv, ok := s.store.ServerByID(r.PathValue("id"))
	if !ok || srv.OwnerID != user.ID {
		writeError(w, http.StatusNotFound, "not_found", "Server not found.")
		return store.User{}, store.Server{}, false
	}
	return user, srv, true
}

func (s *Server) handleListServersV1(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	servers := s.store.ListServersByOwner(user.ID)
	out := make([]serverJSON, 0, len(servers))
	for _, srv := range servers {
		out = append(out, s.toServerJSON(srv))
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": out})
}

func (s *Server) handleGetServer(w http.ResponseWriter, r *http.Request) {
	_, srv, ok := s.ownedServer(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"server": s.toServerJSON(srv)})
}

type powerRequest struct {
	Action string `json:"action"`
}

func (s *Server) handleServerPower(w http.ResponseWriter, r *http.Request) {
	user, srv, ok := s.ownedServer(w, r)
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
	if !s.hub.SendCommand(srv.NodeID, AgentCommand{Action: action, Server: s.specFor(srv)}) {
		writeError(w, http.StatusServiceUnavailable, "node_offline", "Node agent is not connected.")
		return
	}
	_ = s.store.UpdateServerState(srv.ID, next, "")
	s.audit(user.ID, "server.power."+action, srv.ID+" "+srv.Name)
	srv.Status = next
	writeJSON(w, http.StatusAccepted, map[string]any{"server": s.toServerJSON(srv)})
}

func (s *Server) handleDeleteServer(w http.ResponseWriter, r *http.Request) {
	user, srv, ok := s.ownedServer(w, r)
	if !ok {
		return
	}
	// Best effort: tell the agent to remove the container+volume. The record
	// is deleted regardless so a dead node cannot trap the user's quota.
	sent := s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "remove", Server: s.specFor(srv)})
	if err := s.store.DeleteServer(srv.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not delete server.")
		return
	}
	s.audit(user.ID, "server.delete", fmt.Sprintf("%s %s agent_notified=%v", srv.ID, srv.Name, sent))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "agent_notified": sent})
}

func (s *Server) handleServerStats(w http.ResponseWriter, r *http.Request) {
	_, srv, ok := s.ownedServer(w, r)
	if !ok {
		return
	}
	// Ask the agent for a fresh snapshot; return the last known one now.
	s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "stats", Server: s.specFor(srv)})
	if stats, found := s.hub.LastStats(srv.ID); found {
		writeJSON(w, http.StatusOK, map[string]any{"stats": stats, "status": srv.Status})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"stats": nil, "status": srv.Status})
}
