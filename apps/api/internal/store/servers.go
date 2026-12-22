package store

import (
	"sort"
	"time"
)

// Server statuses (mirrors the CHECK constraint in db/migrations).
const (
	ServerStatusInstalling = "installing"
	ServerStatusStarting   = "starting"
	ServerStatusOnline     = "online"
	ServerStatusStopping   = "stopping"
	ServerStatusOffline    = "offline"
	ServerStatusError      = "error"
)

// TemplateVariable is one configurable env var of a template.
type TemplateVariable struct {
	Key          string `json:"key"`
	Label        string `json:"label"`
	DefaultValue string `json:"default_value"`
	IsSecret     bool   `json:"is_secret"`
	// Generated secrets are created server-side per app, never user input.
	Generated bool   `json:"generated,omitempty"`
	Rules     string `json:"rules,omitempty"`
}

// Template is a one-click app catalog entry (Phase 2): a stack definition
// plus user variables. DockerImage/DefaultPort mirror the main service.
type Template struct {
	ID              string             `json:"id"`
	Slug            string             `json:"slug"`
	Name            string             `json:"name"`
	Description     string             `json:"description"`
	Category        string             `json:"category"`
	Active          bool               `json:"active"`
	NeedsDomain     bool               `json:"needs_domain"`
	DefaultMemoryMB int                `json:"default_memory_mb"`
	DockerImage     string             `json:"docker_image"`
	StartupCommand  string             `json:"startup_command,omitempty"`
	DefaultPort     int                `json:"default_port"`
	Variables       []TemplateVariable `json:"variables"`
	Stack           StackDefinition    `json:"stack"`
}

// Server is one app (container stack) on a customer's VPS. Code keeps the
// Phase 1 name; the UI calls it an app.
type Server struct {
	ID           string
	OwnerID      string
	NodeID       string
	TemplateID   string
	TemplateSlug string
	Name         string
	Status       string
	ContainerID  string
	MemoryMB     int
	CPULimit     int // percent of one core (100 = 1 core)
	DiskMB       int
	Port         int
	Protocol     string
	Env          map[string]string
	// Stack is the resolved-at-create stack snapshot (placeholders intact).
	Stack StackDefinition
	// Secrets holds generated per-app secrets. Never returned by list/get
	// APIs; shown once at create (database connection string).
	Secrets map[string]string
	// PublicPort exposes the main service on Port (host). Databases default
	// to private (Port 0); web apps get a host port as proxy-less fallback.
	PublicPort bool
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// MinecraftTemplateID is the fixed UUID of the seeded Minecraft template so
// the SQL seed (0002) and the in-memory seed agree.
const MinecraftTemplateID = "00000000-0000-4000-8000-000000000001"

// --- MemoryStore: templates & servers -------------------------------------

// ListTemplates returns active catalog entries only (Minecraft/custom hidden).
func (s *MemoryStore) ListTemplates() []Template {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Template, 0, len(s.templates))
	for _, t := range s.templates {
		if t.Active {
			out = append(out, t)
		}
	}
	return out
}

func (s *MemoryStore) TemplateBySlug(slug string) (Template, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, t := range s.templates {
		if t.Slug == slug {
			return t, true
		}
	}
	return Template{}, false
}

func (s *MemoryStore) TemplateByID(id string) (Template, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, t := range s.templates {
		if t.ID == id {
			return t, true
		}
	}
	return Template{}, false
}

func (s *MemoryStore) NodeByID(id string) (Node, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n, ok := s.nodesByID[id]
	return n, ok
}

func (s *MemoryStore) SetNodeStatus(nodeID, status string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.nodesByID[nodeID]
	if !ok {
		return ErrNotFound
	}
	n.Status = status
	s.nodesByID[nodeID] = n
	return nil
}

func (s *MemoryStore) CreateServer(srv Server) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if srv.Env == nil {
		srv.Env = map[string]string{}
	}
	s.serversByID[srv.ID] = srv
	return nil
}

func (s *MemoryStore) ServerByID(id string) (Server, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	srv, ok := s.serversByID[id]
	return srv, ok
}

func (s *MemoryStore) ListServersByOwner(ownerID string) []Server {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Server, 0)
	for _, srv := range s.serversByID {
		if srv.OwnerID == ownerID {
			out = append(out, srv)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) ListServersByNode(nodeID string) []Server {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Server, 0)
	for _, srv := range s.serversByID {
		if srv.NodeID == nodeID {
			out = append(out, srv)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) CountServersByOwner(ownerID string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, srv := range s.serversByID {
		if srv.OwnerID == ownerID {
			n++
		}
	}
	return n
}

// UsedPortsByNode returns host ports already allocated on a node.
func (s *MemoryStore) UsedPortsByNode(nodeID string) map[int]bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	used := make(map[int]bool)
	for _, srv := range s.serversByID {
		if srv.NodeID == nodeID && srv.Port > 0 {
			used[srv.Port] = true
		}
	}
	return used
}

// UpdateServerState records status/container changes reported by the agent.
// Empty containerID leaves the stored value untouched.
func (s *MemoryStore) UpdateServerState(serverID, status, containerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	srv, ok := s.serversByID[serverID]
	if !ok {
		return ErrNotFound
	}
	if status != "" {
		srv.Status = status
	}
	if containerID != "" {
		srv.ContainerID = containerID
	}
	srv.UpdatedAt = time.Now().UTC()
	s.serversByID[serverID] = srv
	return nil
}

func (s *MemoryStore) DeleteServer(serverID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.serversByID[serverID]; !ok {
		return ErrNotFound
	}
	delete(s.serversByID, serverID)
	return nil
}

// Domain statuses for reverse-proxy (Caddy) assignment.
const (
	DomainStatusPending = "pending"
	DomainStatusActive  = "active"
	DomainStatusError   = "error"
)

// Domain is a hostname routed by the VPS reverse proxy to one app.
type Domain struct {
	ID        string
	ServerID  string
	NodeID    string
	Hostname  string
	Status    string
	CreatedAt time.Time
}

// --- MemoryStore: domains & app updates ------------------------------------

func (s *MemoryStore) CreateDomain(d Domain) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.domainsByID {
		if existing.NodeID == d.NodeID && existing.Hostname == d.Hostname {
			return ErrDomainTaken
		}
	}
	s.domainsByID[d.ID] = d
	return nil
}

func (s *MemoryStore) ListDomainsByServer(serverID string) []Domain {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Domain, 0)
	for _, d := range s.domainsByID {
		if d.ServerID == serverID {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) ListDomainsByNode(nodeID string) []Domain {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Domain, 0)
	for _, d := range s.domainsByID {
		if d.NodeID == nodeID {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *MemoryStore) DeleteDomain(serverID, hostname string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, d := range s.domainsByID {
		if d.ServerID == serverID && d.Hostname == hostname {
			delete(s.domainsByID, id)
			return nil
		}
	}
	return ErrNotFound
}

func (s *MemoryStore) SetDomainStatus(nodeID, hostname, status string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, d := range s.domainsByID {
		if d.NodeID == nodeID && d.Hostname == hostname {
			d.Status = status
			s.domainsByID[id] = d
			return nil
		}
	}
	return ErrNotFound
}

// UpdateServerEnv replaces user env vars (applied on recreate/restart).
func (s *MemoryStore) UpdateServerEnv(serverID string, env map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	srv, ok := s.serversByID[serverID]
	if !ok {
		return ErrNotFound
	}
	srv.Env = env
	srv.UpdatedAt = time.Now().UTC()
	s.serversByID[serverID] = srv
	return nil
}

// UpdateServerPort sets the host port exposure (0 = private).
func (s *MemoryStore) UpdateServerPort(serverID string, port int, public bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	srv, ok := s.serversByID[serverID]
	if !ok {
		return ErrNotFound
	}
	srv.Port = port
	srv.PublicPort = public
	srv.UpdatedAt = time.Now().UTC()
	s.serversByID[serverID] = srv
	return nil
}
