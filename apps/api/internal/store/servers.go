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
	Rules        string `json:"rules,omitempty"`
}

// Template is a server type customers can deploy (e.g. Minecraft).
type Template struct {
	ID             string             `json:"id"`
	Slug           string             `json:"slug"`
	Name           string             `json:"name"`
	Description    string             `json:"description"`
	DockerImage    string             `json:"docker_image"`
	StartupCommand string             `json:"startup_command,omitempty"`
	DefaultPort    int                `json:"default_port"`
	Variables      []TemplateVariable `json:"variables"`
}

// Server is one game server / container on a customer's node.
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
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// MinecraftTemplateID is the fixed UUID of the seeded Minecraft template so
// the SQL seed (0002) and the in-memory seed agree.
const MinecraftTemplateID = "00000000-0000-4000-8000-000000000001"

// SeedTemplates returns the Phase 1 template catalogue. The Minecraft image
// is itzg/minecraft-server: EULA=TRUE accepts the Minecraft EULA, TYPE
// selects the server flavour, MEMORY sizes the JVM heap (the agent sets it
// from the server's memory limit), and /data is the persistent volume.
func SeedTemplates() []Template {
	return []Template{{
		ID:          MinecraftTemplateID,
		Slug:        "minecraft-java",
		Name:        "Minecraft (Java)",
		Description: "Minecraft Java Edition server (itzg/minecraft-server). Vanilla/Paper/Spigot via TYPE.",
		DockerImage: "itzg/minecraft-server:latest",
		DefaultPort: 25565,
		Variables: []TemplateVariable{
			{Key: "EULA", Label: "Accept Minecraft EULA", DefaultValue: "TRUE", Rules: "required"},
			{Key: "TYPE", Label: "Server type (VANILLA, PAPER, SPIGOT)", DefaultValue: "PAPER"},
			{Key: "VERSION", Label: "Minecraft version", DefaultValue: "LATEST"},
			{Key: "MOTD", Label: "Message of the day", DefaultValue: "A Minecraft Server on Omeluvo Zone"},
			{Key: "MAX_PLAYERS", Label: "Max players", DefaultValue: "20"},
			{Key: "DIFFICULTY", Label: "Difficulty", DefaultValue: "normal"},
			{Key: "MODE", Label: "Game mode", DefaultValue: "survival"},
		},
	}}
}

// --- MemoryStore: templates & servers -------------------------------------

func (s *MemoryStore) ListTemplates() []Template {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Template, len(s.templates))
	copy(out, s.templates)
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
