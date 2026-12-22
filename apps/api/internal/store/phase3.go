package store

import (
	"sort"
	"time"
)

// Phase 3 types: backups, metrics, alerts, cron.

type Backup struct {
	ID          string
	ServerID    string
	OwnerID     string
	NodeID      string
	Name        string
	Storage     string // local | s3
	Path        string
	SizeBytes   int64
	Status      string // pending|running|completed|failed|restoring
	Error       string
	CreatedAt   time.Time
	CompletedAt *time.Time
}

type BackupSchedule struct {
	ID        string
	ServerID  string
	OwnerID   string
	Cron      string
	Storage   string
	Retention int
	Active    bool
	LastRunAt *time.Time
	NextRunAt *time.Time
	CreatedAt time.Time
}

type StorageSettings struct {
	OwnerID        string
	S3Endpoint     string
	S3Bucket       string
	S3Region       string
	S3AccessKey    string
	S3SecretKeyEnc string
}

type Metric struct {
	NodeID        string    `json:"node_id"`
	ServerID      string    `json:"server_id,omitempty"`
	OwnerID       string    `json:"-"`
	CPUPercent    float64   `json:"cpu_percent"`
	MemoryPercent float64   `json:"memory_percent"`
	MemoryMB      float64   `json:"memory_mb"`
	DiskPercent   float64   `json:"disk_percent"`
	At            time.Time `json:"at"`
}

type AlertSettings struct {
	OwnerID             string
	TelegramBotTokenEnc string
	TelegramChatID      string
	Email               string
	Enabled             bool
}

type Alert struct {
	ID           string
	OwnerID      string
	NodeID       string
	ServerID     string
	Kind         string
	Message      string
	Status       string
	DeliveredVia string
	CreatedAt    time.Time
}

type CronJob struct {
	ID         string
	ServerID   string
	OwnerID    string
	Name       string
	Cron       string
	Action     string // command | restart
	Command    string
	Active     bool
	LastRunAt  *time.Time
	NextRunAt  *time.Time
	LastStatus string
	LastOutput string
	CreatedAt  time.Time
}

type CronRun struct {
	ID         string
	JobID      string
	Status     string
	Output     string
	StartedAt  time.Time
	FinishedAt *time.Time
}

// --- MemoryStore Phase 3 ---------------------------------------------------

func (s *MemoryStore) phase3Init() {
	if s.backupsByID == nil {
		s.backupsByID = map[string]Backup{}
		s.backupSchedByID = map[string]BackupSchedule{}
		s.storageByOwner = map[string]StorageSettings{}
		s.alertSetByOwner = map[string]AlertSettings{}
		s.cronByID = map[string]CronJob{}
	}
}

func (s *MemoryStore) CreateBackup(b Backup) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase3Init()
	s.backupsByID[b.ID] = b
	return nil
}
func (s *MemoryStore) BackupByID(id string) (Backup, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.backupsByID[id]
	return b, ok
}
func (s *MemoryStore) ListBackupsByServer(serverID string) []Backup {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Backup{}
	for _, b := range s.backupsByID {
		if b.ServerID == serverID {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}
func (s *MemoryStore) UpdateBackup(b Backup) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase3Init()
	if _, ok := s.backupsByID[b.ID]; !ok {
		return ErrNotFound
	}
	s.backupsByID[b.ID] = b
	return nil
}
func (s *MemoryStore) DeleteBackup(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.backupsByID[id]; !ok {
		return ErrNotFound
	}
	delete(s.backupsByID, id)
	return nil
}

func (s *MemoryStore) CreateBackupSchedule(v BackupSchedule) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase3Init()
	s.backupSchedByID[v.ID] = v
	return nil
}
func (s *MemoryStore) ListBackupSchedulesByServer(serverID string) []BackupSchedule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []BackupSchedule{}
	for _, v := range s.backupSchedByID {
		if v.ServerID == serverID {
			out = append(out, v)
		}
	}
	return out
}
func (s *MemoryStore) ListDueBackupSchedules(now time.Time) []BackupSchedule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []BackupSchedule{}
	for _, v := range s.backupSchedByID {
		if v.Active && v.NextRunAt != nil && !v.NextRunAt.After(now) {
			out = append(out, v)
		}
	}
	return out
}
func (s *MemoryStore) UpdateBackupSchedule(v BackupSchedule) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase3Init()
	if _, ok := s.backupSchedByID[v.ID]; !ok {
		return ErrNotFound
	}
	s.backupSchedByID[v.ID] = v
	return nil
}
func (s *MemoryStore) DeleteBackupSchedule(id, ownerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.backupSchedByID[id]
	if !ok || v.OwnerID != ownerID {
		return ErrNotFound
	}
	delete(s.backupSchedByID, id)
	return nil
}

func (s *MemoryStore) StorageSettingsByOwner(ownerID string) (StorageSettings, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.storageByOwner[ownerID]
	return v, ok
}
func (s *MemoryStore) UpsertStorageSettings(v StorageSettings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase3Init()
	s.storageByOwner[v.OwnerID] = v
	return nil
}

func (s *MemoryStore) AddMetric(m Metric) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.metrics = append(s.metrics, m)
}
func (s *MemoryStore) ListMetrics(nodeID, serverID string, since time.Time, limit int) []Metric {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Metric{}
	for _, m := range s.metrics {
		if m.NodeID != nodeID || m.ServerID != serverID || m.At.Before(since) {
			continue
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}
func (s *MemoryStore) PruneMetrics(before time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.metrics[:0]
	for _, m := range s.metrics {
		if !m.At.Before(before) {
			kept = append(kept, m)
		}
	}
	s.metrics = kept
}
func (s *MemoryStore) ListAllNodes() []Node {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Node, 0, len(s.nodesByID))
	for _, n := range s.nodesByID {
		out = append(out, n)
	}
	return out
}

func (s *MemoryStore) AlertSettingsByOwner(ownerID string) (AlertSettings, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.alertSetByOwner[ownerID]
	return v, ok
}
func (s *MemoryStore) UpsertAlertSettings(v AlertSettings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase3Init()
	s.alertSetByOwner[v.OwnerID] = v
	return nil
}
func (s *MemoryStore) AddAlert(a Alert) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.alerts = append(s.alerts, a)
}
func (s *MemoryStore) ListAlertsByOwner(ownerID string, limit int) []Alert {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Alert{}
	for _, a := range s.alerts {
		if a.OwnerID == ownerID {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}
func (s *MemoryStore) LastAlertAt(ownerID, kind, serverID, nodeID string) (time.Time, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var last time.Time
	found := false
	for _, a := range s.alerts {
		if a.OwnerID == ownerID && a.Kind == kind && a.ServerID == serverID && a.NodeID == nodeID {
			if !found || a.CreatedAt.After(last) {
				last, found = a.CreatedAt, true
			}
		}
	}
	return last, found
}

func (s *MemoryStore) CreateCronJob(v CronJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase3Init()
	s.cronByID[v.ID] = v
	return nil
}
func (s *MemoryStore) ListCronJobsByServer(serverID string) []CronJob {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []CronJob{}
	for _, v := range s.cronByID {
		if v.ServerID == serverID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}
func (s *MemoryStore) ListDueCronJobs(now time.Time) []CronJob {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []CronJob{}
	for _, v := range s.cronByID {
		if v.Active && v.NextRunAt != nil && !v.NextRunAt.After(now) {
			out = append(out, v)
		}
	}
	return out
}
func (s *MemoryStore) UpdateCronJob(v CronJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase3Init()
	if _, ok := s.cronByID[v.ID]; !ok {
		return ErrNotFound
	}
	s.cronByID[v.ID] = v
	return nil
}
func (s *MemoryStore) DeleteCronJob(id, ownerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.cronByID[id]
	if !ok || v.OwnerID != ownerID {
		return ErrNotFound
	}
	delete(s.cronByID, id)
	return nil
}
func (s *MemoryStore) AddCronRun(r CronRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cronRuns = append(s.cronRuns, r)
}
func (s *MemoryStore) UpdateCronRun(r CronRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.cronRuns {
		if s.cronRuns[i].ID == r.ID {
			s.cronRuns[i] = r
		}
	}
}
func (s *MemoryStore) ListCronRuns(jobID string, limit int) []CronRun {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []CronRun{}
	for _, r := range s.cronRuns {
		if r.JobID == jobID {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}
