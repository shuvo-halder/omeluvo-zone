package channel

// Phase 3 agent actions: file manager, backups, exec/cron, web terminal.
// Request/response actions reply with a command_result carrying Data JSON.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/omeluvo-zone/agent/internal/backup"
	"github.com/omeluvo-zone/agent/internal/files"
)

func (m *Manager) resultData(cmd Command, data any, err error) {
	msg := Message{Type: "event", Event: "command_result", ServerID: cmd.Server.ID,
		CommandID: cmd.CommandID, OK: boolPtr(err == nil)}
	if err != nil {
		msg.Error = err.Error()
		m.logger.Error("command failed", "action", cmd.Action, "server", cmd.Server.ID, "error", err)
	} else if data != nil {
		raw, _ := json.Marshal(data)
		msg.Data = raw
	}
	m.emit(msg)
}

// volumeRoot resolves one app volume to a confined files.Root.
func (m *Manager) volumeRoot(ctx context.Context, spec ServerSpec, volume string) (*files.Root, error) {
	if volume == "" {
		// Default: first volume of the main service.
		main := mainService(spec)
		if len(main.Volumes) == 0 {
			return nil, fmt.Errorf("app has no volumes")
		}
		volume = main.Volumes[0].Name
	}
	found := false
	for _, svc := range services(spec) {
		for _, v := range svc.Volumes {
			if v.Name == volume {
				found = true
			}
		}
	}
	if !found {
		return nil, fmt.Errorf("unknown volume %q", volume)
	}
	mount, err := m.docker.VolumeMountpoint(ctx, serviceVolume(spec.ID, volume))
	if err != nil {
		return nil, err
	}
	return files.Open(mount)
}

type fileOpPayload struct {
	Op       string `json:"op"`
	Volume   string `json:"volume"`
	Path     string `json:"path"`
	To       string `json:"to"`
	Content  string `json:"content"`
	DataB64  string `json:"data_b64"`
	UploadID string `json:"upload_id"`
	Offset   int64  `json:"offset"`
	Limit    int64  `json:"limit"`
	Final    bool   `json:"final"`
}

func (m *Manager) handleFileOp(ctx context.Context, cmd Command) {
	var p fileOpPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		m.resultData(cmd, nil, err)
		return
	}
	root, err := m.volumeRoot(ctx, cmd.Server, p.Volume)
	if err != nil {
		m.resultData(cmd, nil, err)
		return
	}
	switch p.Op {
	case "list":
		entries, err := root.List(p.Path)
		m.resultData(cmd, map[string]any{"entries": entries, "path": p.Path}, err)
	case "read":
		content, err := root.ReadText(p.Path)
		m.resultData(cmd, map[string]any{"content": content, "path": p.Path}, err)
	case "write":
		err := root.WriteText(p.Path, p.Content)
		m.resultData(cmd, map[string]any{"ok": true}, err)
	case "upload":
		data, err := base64.StdEncoding.DecodeString(p.DataB64)
		if err == nil {
			err = root.Upload(p.Path, data)
		}
		m.resultData(cmd, map[string]any{"ok": true, "size": len(data)}, err)
	case "upload_chunk":
		// Chunked upload (audit #69): 768 KiB chunks appended to a
		// temp file, renamed into place on the final chunk.
		data, err := base64.StdEncoding.DecodeString(p.DataB64)
		var total int64
		if err == nil {
			total, err = root.UploadChunk(p.Path, p.UploadID, p.Offset, data, p.Final)
		}
		m.resultData(cmd, map[string]any{"ok": true, "size": total}, err)
	case "upload_abort":
		m.resultData(cmd, map[string]any{"ok": true}, root.AbortUpload(p.Path, p.UploadID))
	case "download":
		// Chunked download (audit #69): the panel loops offset/limit
		// until eof. A request without limit is a legacy panel asking
		// for the whole file (capped by files.MaxUploadBytes).
		if p.Limit <= 0 && p.Offset == 0 {
			data, err := root.Download(p.Path)
			if err != nil {
				m.resultData(cmd, nil, err)
				return
			}
			m.resultData(cmd, map[string]any{
				"data_b64": base64.StdEncoding.EncodeToString(data),
				"filename": filepath.Base(p.Path), "size": len(data),
			}, nil)
			return
		}
		data, total, eof, err := root.DownloadChunk(p.Path, p.Offset, p.Limit)
		if err != nil {
			m.resultData(cmd, nil, err)
			return
		}
		m.resultData(cmd, map[string]any{
			"data_b64": base64.StdEncoding.EncodeToString(data),
			"filename": filepath.Base(p.Path), "size": total,
			"offset": p.Offset, "eof": eof,
		}, nil)
	case "delete":
		m.resultData(cmd, map[string]any{"ok": true}, root.Delete(p.Path))
	case "rename":
		m.resultData(cmd, map[string]any{"ok": true}, root.Rename(p.Path, p.To))
	case "mkdir":
		m.resultData(cmd, map[string]any{"ok": true}, root.Mkdir(p.Path))
	case "volumes":
		vols := []map[string]string{}
		seen := map[string]bool{}
		for _, svc := range services(cmd.Server) {
			for _, v := range svc.Volumes {
				if !seen[v.Name] {
					seen[v.Name] = true
					vols = append(vols, map[string]string{"name": v.Name, "mount": v.Mount, "service": svc.Name})
				}
			}
		}
		m.resultData(cmd, map[string]any{"volumes": vols}, nil)
	default:
		m.resultData(cmd, nil, fmt.Errorf("unknown file op %q", p.Op))
	}
}

// appVolumes maps volume name -> host dir for every volume in the stack.
func (m *Manager) appVolumes(ctx context.Context, spec ServerSpec) (map[string]string, error) {
	out := map[string]string{}
	for _, svc := range services(spec) {
		for _, v := range svc.Volumes {
			if _, done := out[v.Name]; done {
				continue
			}
			mount, err := m.docker.VolumeMountpoint(ctx, serviceVolume(spec.ID, v.Name))
			if err != nil {
				return nil, fmt.Errorf("volume %s: %w", v.Name, err)
			}
			out[v.Name] = mount
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("app has no volumes to back up")
	}
	return out, nil
}

// dbDump runs mysqldump/pg_dump inside a database service when present.
func (m *Manager) dbDump(ctx context.Context, spec ServerSpec) map[string][]byte {
	extra := map[string][]byte{}
	for _, svc := range services(spec) {
		img := strings.ToLower(svc.Image)
		var dumpCmd []string
		var name string
		switch {
		case strings.Contains(img, "mysql") || strings.Contains(img, "mariadb"):
			name = "_dumps/" + svc.Name + ".sql"
			dumpCmd = []string{"sh", "-c",
				`mysqldump -uroot -p"$MYSQL_ROOT_PASSWORD" --all-databases 2>/dev/null || mariadb-dump -uroot -p"$MYSQL_ROOT_PASSWORD" --all-databases`}
		case strings.Contains(img, "postgres"):
			name = "_dumps/" + svc.Name + ".sql"
			dumpCmd = []string{"sh", "-c",
				`PGPASSWORD="$POSTGRES_PASSWORD" pg_dumpall -U "${POSTGRES_USER:-postgres}"`}
		default:
			continue
		}
		info, err := m.ownedInspect(ctx, spec, serviceContainer(spec.ID, svc.Name))
		if err != nil || info.Status != "running" {
			continue
		}
		id := info.ID
		dumpCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		out, code, err := m.docker.ExecCapture(dumpCtx, id, dumpCmd, 256<<20)
		cancel()
		if err == nil && code == 0 && out != "" {
			extra[name] = []byte(out)
		} else {
			m.logger.Warn("db dump failed", "service", svc.Name, "code", code, "error", err)
		}
	}
	return extra
}

type backupPayload struct {
	BackupID string           `json:"backup_id"`
	Storage  string           `json:"storage"`
	Path     string           `json:"path"`
	S3       *backup.S3Config `json:"s3,omitempty"`
}

func (m *Manager) backupDir() string {
	if m.backupDirPath != "" {
		return m.backupDirPath
	}
	if v := os.Getenv("OZ_BACKUP_DIR"); v != "" {
		return v
	}
	return "/var/lib/omeluvo-zone/backups"
}

func (m *Manager) handleBackupCreate(ctx context.Context, cmd Command) {
	var p backupPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		m.resultData(cmd, nil, err)
		return
	}
	volumes, err := m.appVolumes(ctx, cmd.Server)
	if err != nil {
		m.resultData(cmd, nil, err)
		return
	}
	extra := m.dbDump(ctx, cmd.Server)
	key := fmt.Sprintf("omeluvo/%s/%s.tar.gz", cmd.Server.ID, p.BackupID)
	if p.Storage == "s3" {
		if p.S3 == nil || p.S3.Bucket == "" {
			m.resultData(cmd, nil, fmt.Errorf("s3 storage not configured"))
			return
		}
		tmp, err := os.CreateTemp("", "oz-backup-*.tar.gz")
		if err != nil {
			m.resultData(cmd, nil, err)
			return
		}
		defer os.Remove(tmp.Name())
		if err := backup.Archive(tmp, volumes, extra); err != nil {
			tmp.Close()
			m.resultData(cmd, nil, err)
			return
		}
		info, _ := tmp.Stat()
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			tmp.Close()
			m.resultData(cmd, nil, err)
			return
		}
		// Large backups go multipart (audit #10); small ones single PUT.
		if p.S3.PartSizeBytes == 0 {
			if v := os.Getenv("OZ_S3_PART_SIZE_MB"); v != "" {
				if mb, perr := strconv.ParseInt(v, 10, 64); perr == nil && mb > 0 {
					p.S3.PartSizeBytes = mb << 20
				}
			}
		}
		err = p.S3.Upload(ctx, key, tmp, info.Size())
		tmp.Close()
		if err != nil {
			m.resultData(cmd, nil, err)
			return
		}
		m.resultData(cmd, map[string]any{"path": key, "size_bytes": info.Size()}, nil)
		return
	}
	dir := filepath.Join(m.backupDir(), cmd.Server.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		m.resultData(cmd, nil, err)
		return
	}
	path := filepath.Join(dir, p.BackupID+".tar.gz")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		m.resultData(cmd, nil, err)
		return
	}
	if err := backup.Archive(f, volumes, extra); err != nil {
		f.Close()
		os.Remove(path)
		m.resultData(cmd, nil, err)
		return
	}
	info, _ := f.Stat()
	f.Close()
	m.resultData(cmd, map[string]any{"path": path, "size_bytes": info.Size()}, nil)
}

func (m *Manager) openBackup(ctx context.Context, p backupPayload) (io.ReadCloser, error) {
	if p.Storage == "s3" {
		if p.S3 == nil {
			return nil, fmt.Errorf("s3 storage not configured")
		}
		return p.S3.Get(ctx, p.Path)
	}
	// Local paths must stay under the backup dir.
	clean := filepath.Clean(p.Path)
	if !strings.HasPrefix(clean, filepath.Clean(m.backupDir())+string(os.PathSeparator)) {
		return nil, fmt.Errorf("backup path outside backup directory")
	}
	return os.Open(clean)
}

func (m *Manager) handleBackupRestore(ctx context.Context, cmd Command) {
	var p backupPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		m.resultData(cmd, nil, err)
		return
	}
	volumes, err := m.appVolumes(ctx, cmd.Server)
	if err != nil {
		m.resultData(cmd, nil, err)
		return
	}
	rc, err := m.openBackup(ctx, p)
	if err != nil {
		m.resultData(cmd, nil, err)
		return
	}
	defer rc.Close()
	// Stop the stack so files are not changing under the restore.
	_ = m.powerStack(ctx, cmd.Server, "stop")
	if err := backup.Extract(rc, volumes); err != nil {
		_ = m.powerStack(ctx, cmd.Server, "start")
		m.resultData(cmd, nil, err)
		return
	}
	err = m.powerStack(ctx, cmd.Server, "start")
	if err != nil {
		// Containers may need recreation after a wipe.
		if _, cerr := m.createStack(ctx, cmd.Server); cerr != nil {
			m.resultData(cmd, nil, cerr)
			return
		}
	}
	status, mainID := m.stackStatus(ctx, cmd.Server)
	m.emit(Message{Type: "event", Event: "status", ServerID: cmd.Server.ID, Status: status, ContainerID: mainID})
	m.resultData(cmd, map[string]any{"ok": true, "status": status}, nil)
}

func (m *Manager) handleBackupDelete(ctx context.Context, cmd Command) {
	var p backupPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		m.resultData(cmd, nil, err)
		return
	}
	if p.Storage == "s3" {
		if p.S3 == nil {
			m.resultData(cmd, nil, fmt.Errorf("s3 storage not configured"))
			return
		}
		m.resultData(cmd, map[string]any{"ok": true}, p.S3.Delete(ctx, p.Path))
		return
	}
	clean := filepath.Clean(p.Path)
	if !strings.HasPrefix(clean, filepath.Clean(m.backupDir())+string(os.PathSeparator)) {
		m.resultData(cmd, nil, fmt.Errorf("backup path outside backup directory"))
		return
	}
	err := os.Remove(clean)
	if os.IsNotExist(err) {
		err = nil
	}
	m.resultData(cmd, map[string]any{"ok": true}, err)
}

// handleBackupDownload streams the backup to the panel in chunks
// (audit #10): backup_download_start, then backup_chunk events with
// base64 data + sequence, then the command_result. There is no size
// cap — the whole file is never buffered in agent or panel memory.
// (S3 backups normally bypass this via a presigned URL from the
// panel; this path serves local backups and S3 fallback.)
func (m *Manager) handleBackupDownload(ctx context.Context, cmd Command) {
	var p backupPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		m.resultData(cmd, nil, err)
		return
	}
	rc, err := m.openBackup(ctx, p)
	if err != nil {
		m.resultData(cmd, nil, err)
		return
	}
	defer rc.Close()
	var size int64 = -1
	if f, ok := rc.(*os.File); ok {
		if info, err := f.Stat(); err == nil {
			size = info.Size()
		}
	}
	filename := filepath.Base(p.Path)
	startData, _ := json.Marshal(map[string]any{"filename": filename, "size_bytes": size})
	m.emit(Message{Type: "event", Event: "backup_download_start",
		ServerID: cmd.Server.ID, CommandID: cmd.CommandID, Data: startData})
	buf := make([]byte, 512<<10)
	var seq, total int64
	for {
		n, rerr := rc.Read(buf)
		if n > 0 {
			seq++
			total += int64(n)
			m.emit(Message{Type: "event", Event: "backup_chunk",
				ServerID: cmd.Server.ID, CommandID: cmd.CommandID, Seq: seq,
				DataB64: base64.StdEncoding.EncodeToString(buf[:n])})
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			m.resultData(cmd, nil, fmt.Errorf("read backup: %w", rerr))
			return
		}
		if ctx.Err() != nil {
			m.resultData(cmd, nil, ctx.Err())
			return
		}
	}
	m.resultData(cmd, map[string]any{
		"filename": filename, "size": total, "streamed": true, "chunks": seq,
	}, nil)
}

type execPayload struct {
	Command string `json:"command"`
}

func (m *Manager) handleExecCommand(ctx context.Context, cmd Command) {
	var p execPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || strings.TrimSpace(p.Command) == "" {
		m.resultData(cmd, nil, fmt.Errorf("command required"))
		return
	}
	id, err := m.mainContainerID(ctx, cmd.Server)
	if err != nil {
		m.resultData(cmd, nil, err)
		return
	}
	execCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	out, code, err := m.docker.ExecCapture(execCtx, id, []string{"sh", "-c", p.Command}, 256<<10)
	if err != nil {
		m.resultData(cmd, nil, err)
		return
	}
	m.resultData(cmd, map[string]any{"output": out, "exit_code": code}, nil)
}

// --- web terminal ----------------------------------------------------------

type terminalPayload struct {
	SessionID string `json:"session_id"`
	Data      string `json:"data"`
	Cols      int    `json:"cols"`
	Rows      int    `json:"rows"`
}

type termSession struct {
	execID string
	conn   net.Conn
	cancel context.CancelFunc
}

// Container terminal bounds (#78), matching the host console:
// at most 4 concurrent shells, each capped at 30 minutes and bound
// to the panel connection that started it.
const (
	termMaxSessions = 4
	termTimeout     = 30 * time.Minute
)

func (m *Manager) handleTerminalStart(ctx context.Context, cmd Command) {
	var p terminalPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || p.SessionID == "" {
		m.resultData(cmd, nil, fmt.Errorf("session_id required"))
		return
	}
	// Serialize creation so the cap check + insert are atomic (#78).
	m.termStartMu.Lock()
	defer m.termStartMu.Unlock()
	m.mu.Lock()
	full := len(m.terminals) >= termMaxSessions
	_, dup := m.terminals[p.SessionID]
	m.mu.Unlock()
	if full && !dup {
		m.resultData(cmd, nil, fmt.Errorf("too many terminal sessions open (max %d)", termMaxSessions))
		return
	}
	id, err := m.mainContainerID(ctx, cmd.Server)
	if err != nil {
		m.resultData(cmd, nil, err)
		return
	}
	execID, err := m.docker.ExecCreate(ctx, id,
		[]string{"sh", "-c", "exec bash 2>/dev/null || exec sh"}, true)
	if err != nil {
		m.resultData(cmd, nil, err)
		return
	}
	conn, br, err := m.docker.ExecStart(ctx, execID, true)
	if err != nil {
		m.resultData(cmd, nil, err)
		return
	}
	// Session dies on panel disconnect (ctx) or after termTimeout.
	sessCtx, cancel := context.WithTimeout(ctx, termTimeout)
	sess := &termSession{execID: execID, conn: conn, cancel: cancel}
	m.mu.Lock()
	if m.terminals == nil {
		m.terminals = map[string]*termSession{}
	}
	old := m.terminals[p.SessionID]
	m.terminals[p.SessionID] = sess
	m.mu.Unlock()
	if old != nil { // duplicate session ID replaces, never leaks
		old.cancel()
		old.conn.Close()
	}
	go func() {
		<-sessCtx.Done()
		conn.Close()
	}()
	if p.Cols > 0 && p.Rows > 0 {
		_ = m.docker.ExecResize(ctx, execID, p.Cols, p.Rows)
	}
	go func() {
		buf := make([]byte, 8192)
		for {
			n, err := br.Read(buf)
			if n > 0 {
				m.emit(Message{Type: "event", Event: "terminal_data", ServerID: cmd.Server.ID,
					SessionID: p.SessionID, DataB64: base64.StdEncoding.EncodeToString(buf[:n])})
			}
			if err != nil {
				break
			}
			if sessCtx.Err() != nil {
				break
			}
		}
		m.emit(Message{Type: "event", Event: "terminal_closed", ServerID: cmd.Server.ID, SessionID: p.SessionID})
		m.mu.Lock()
		if m.terminals[p.SessionID] == sess {
			delete(m.terminals, p.SessionID)
		}
		m.mu.Unlock()
		cancel()
		conn.Close()
	}()
	m.resultData(cmd, map[string]any{"ok": true, "session_id": p.SessionID}, nil)
}

func (m *Manager) handleTerminalInput(cmd Command) {
	var p terminalPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return
	}
	m.mu.Lock()
	sess := m.terminals[p.SessionID]
	m.mu.Unlock()
	if sess == nil {
		return
	}
	data, err := base64.StdEncoding.DecodeString(p.Data)
	if err != nil {
		data = []byte(p.Data)
	}
	_ = sess.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, _ = sess.conn.Write(data)
}

func (m *Manager) handleTerminalResize(ctx context.Context, cmd Command) {
	var p terminalPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return
	}
	m.mu.Lock()
	sess := m.terminals[p.SessionID]
	m.mu.Unlock()
	if sess != nil && p.Cols > 0 && p.Rows > 0 {
		_ = m.docker.ExecResize(ctx, sess.execID, p.Cols, p.Rows)
	}
}

func (m *Manager) handleTerminalClose(cmd Command) {
	var p terminalPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return
	}
	m.mu.Lock()
	sess := m.terminals[p.SessionID]
	delete(m.terminals, p.SessionID)
	m.mu.Unlock()
	if sess != nil {
		sess.cancel()
		sess.conn.Close()
	}
}

// AppMetrics samples stats for the main container of each managed app.
func (m *Manager) AppMetrics(ctx context.Context) []AppMetric {
	containers, err := m.docker.ListManaged(ctx)
	if err != nil {
		return nil
	}
	byServer := map[string]string{} // serverID -> containerID (main preferred)
	for _, c := range containers {
		if c.State != "running" {
			continue
		}
		if _, exists := byServer[c.ServerID]; !exists || c.Service == "main" {
			byServer[c.ServerID] = c.ID
		}
	}
	out := []AppMetric{}
	for serverID, id := range byServer {
		if len(out) >= 50 {
			break
		}
		st, err := m.docker.Stats(ctx, id)
		if err != nil {
			continue
		}
		out = append(out, AppMetric{ServerID: serverID, Stats: Stats{
			CPUPercent: st.CPUPercent, MemoryMB: st.MemoryMB, MemoryPct: st.MemoryPct,
			NetRxMB: st.NetRxMB, NetTxMB: st.NetTxMB,
		}})
	}
	return out
}
