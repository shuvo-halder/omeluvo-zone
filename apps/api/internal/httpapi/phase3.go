package httpapi

// Phase 3 API: file manager, web terminal, backups, monitoring/alerts,
// cron jobs, and the background scheduler. Agent work goes through
// Hub.SendRequest (request/response over the agent WebSocket).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

// agentRequest runs one Phase 3 action on the app's VPS and returns the
// agent result Data, writing an HTTP error on failure.
func (s *Server) agentRequest(w http.ResponseWriter, srv store.Server, action string, payload any, timeout time.Duration) (json.RawMessage, bool) {
	raw, _ := json.Marshal(payload)
	msg, delivered, timedOut := s.hub.SendRequest(srv.NodeID, AgentCommand{
		Action: action, Server: s.specForAction(srv, action), Payload: raw,
	}, timeout)
	if !delivered {
		writeError(w, http.StatusServiceUnavailable, "agent_offline", "The VPS agent is offline.")
		return nil, false
	}
	if timedOut {
		writeError(w, http.StatusGatewayTimeout, "agent_timeout", "The VPS agent did not respond in time.")
		return nil, false
	}
	if msg.OK != nil && !*msg.OK {
		writeError(w, http.StatusBadGateway, "agent_error", msg.Error)
		return nil, false
	}
	return msg.Data, true
}

// --- file manager ----------------------------------------------------------

// File transfer chunking (audit #69): the agent WebSocket read limit
// is 8 MiB, so uploads/downloads up to the 50 MiB file-manager cap
// move in 768 KiB raw chunks (exactly 1 MiB of base64, and a multiple
// of 3 raw bytes so base64 chunks concatenate cleanly). Small uploads
// keep the legacy single-message op so older agents still work;
// chunked transfer needs an updated agent.
const (
	fileChunkRawBytes = 768 << 10
	fileChunkB64Chars = 1 << 20
	maxFileBytes      = 50 << 20
)

// Scheduler caps + claim staleness (audit #79): cron jobs and backup
// schedules are capped per app and per owner at create time. A
// running marker older than the stale threshold means the claiming
// process died (agent timeouts are 10m cron / 30m backup), so the
// schedule may be reclaimed instead of wedging forever.
const (
	maxCronJobsPerApp        = 20
	maxCronJobsPerOwner      = 100
	maxBackupSchedulesPerApp = 20
	maxBackupSchedulesPerOwn = 100
	cronRunStaleAfter        = 15 * time.Minute
	backupRunStaleAfter      = 45 * time.Minute
)

type fileOpRequest struct {
	Op       string `json:"op"`
	Volume   string `json:"volume"`
	Path     string `json:"path"`
	To       string `json:"to,omitempty"`
	Content  string `json:"content,omitempty"`
	DataB64  string `json:"data_b64,omitempty"`
	UploadID string `json:"upload_id,omitempty"`
	Offset   int64  `json:"offset,omitempty"`
	Limit    int64  `json:"limit,omitempty"`
	Final    bool   `json:"final,omitempty"`
}

func (s *Server) handleFileOp(w http.ResponseWriter, r *http.Request) {
	user, srv, role, ok := s.ownedServerRole(w, r, store.TeamRoleViewer)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 80<<20) // 50MB upload as base64
	var req fileOpRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "Request body must be valid JSON.")
		return
	}
	// Chunk fields are panel->agent protocol, never client-supplied.
	req.UploadID, req.Offset, req.Limit, req.Final = "", 0, 0, false
	switch req.Op {
	case "list", "read", "write", "upload", "download", "delete", "rename", "mkdir", "volumes":
	default:
		writeError(w, http.StatusBadRequest, "invalid_op", "Unknown file operation.")
		return
	}
	// Viewers are read-only in the file manager (audit #11).
	if req.Op != "list" && req.Op != "read" && req.Op != "download" && req.Op != "volumes" {
		if !requireRole(w, role, store.TeamRoleMember) {
			return
		}
	}
	var data json.RawMessage
	switch {
	case req.Op == "upload" && len(req.DataB64) > fileChunkB64Chars:
		data, ok = s.chunkedFileUpload(w, srv, req)
	case req.Op == "download":
		data, ok = s.chunkedFileDownload(w, srv, req)
	default:
		data, ok = s.agentRequest(w, srv, "file_op", req, 2*time.Minute)
	}
	if !ok {
		return
	}
	if req.Op != "list" && req.Op != "read" && req.Op != "download" && req.Op != "volumes" {
		s.audit(user.ID, "app.file."+req.Op, srv.ID+" "+req.Path)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if len(data) == 0 {
		data = json.RawMessage(`{"ok":true}`)
	}
	_, _ = w.Write(data)
}

// chunkedFileUpload splits the base64 payload into 1 MiB-char chunks
// the agent appends to a temp file, renamed into place on the final
// chunk. On failure the partial temp file is aborted best-effort.
func (s *Server) chunkedFileUpload(w http.ResponseWriter, srv store.Server, req fileOpRequest) (json.RawMessage, bool) {
	uploadID := auth.NewID()
	var offset int64
	for start := 0; start < len(req.DataB64); start += fileChunkB64Chars {
		end := min(start+fileChunkB64Chars, len(req.DataB64))
		chunk := req.DataB64[start:end]
		final := end == len(req.DataB64)
		data, ok := s.agentRequest(w, srv, "file_op", fileOpRequest{
			Op: "upload_chunk", Volume: req.Volume, Path: req.Path,
			DataB64: chunk, UploadID: uploadID, Offset: offset, Final: final,
		}, 2*time.Minute)
		if !ok {
			raw, _ := json.Marshal(fileOpRequest{Op: "upload_abort", Volume: req.Volume,
				Path: req.Path, UploadID: uploadID})
			s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "file_op", Server: s.specForAction(srv, "file_op"), Payload: raw})
			return nil, false
		}
		// Decoded size of this chunk (padding only on the last).
		decoded := int64(len(chunk) / 4 * 3)
		if strings.HasSuffix(chunk, "==") {
			decoded -= 2
		} else if strings.HasSuffix(chunk, "=") {
			decoded--
		}
		offset += decoded
		if final {
			return data, true
		}
	}
	return json.RawMessage(`{"ok":true,"size":0}`), true
}

// chunkedFileDownload reassembles 768 KiB chunks into the legacy
// single data_b64 response shape. A pre-chunking agent ignores
// offset/limit and returns the whole file with no eof field; that is
// accepted as complete (files over ~6 MiB from such an agent exceed
// the WS read limit and drop the connection — update the agent).
func (s *Server) chunkedFileDownload(w http.ResponseWriter, srv store.Server, req fileOpRequest) (json.RawMessage, bool) {
	var b64 strings.Builder
	var offset, total int64
	filename := ""
	for {
		data, ok := s.agentRequest(w, srv, "file_op", fileOpRequest{
			Op: "download", Volume: req.Volume, Path: req.Path,
			Offset: offset, Limit: fileChunkRawBytes,
		}, 2*time.Minute)
		if !ok {
			return nil, false
		}
		var res struct {
			DataB64  string `json:"data_b64"`
			Filename string `json:"filename"`
			Size     int64  `json:"size"`
			Offset   int64  `json:"offset"`
			EOF      *bool  `json:"eof"`
		}
		if err := json.Unmarshal(data, &res); err != nil {
			s.internalError(w, http.StatusBadGateway, "agent_error", "The VPS agent returned an invalid response.", err)
			return nil, false
		}
		if res.EOF == nil {
			return data, true // legacy agent, whole file in one message
		}
		filename, total = res.Filename, res.Size
		if total > maxFileBytes {
			writeError(w, http.StatusBadGateway, "agent_error", "File exceeds the download limit.")
			return nil, false
		}
		b64.WriteString(res.DataB64)
		decoded := int64(len(res.DataB64) / 4 * 3)
		if strings.HasSuffix(res.DataB64, "==") {
			decoded -= 2
		} else if strings.HasSuffix(res.DataB64, "=") {
			decoded--
		}
		offset += decoded
		if *res.EOF {
			break
		}
		if decoded == 0 || offset > total {
			writeError(w, http.StatusBadGateway, "agent_error", "The VPS agent returned an invalid download chunk.")
			return nil, false
		}
	}
	out, _ := json.Marshal(map[string]any{
		"data_b64": b64.String(), "filename": filename, "size": total,
	})
	return out, true
}

// --- web terminal ----------------------------------------------------------

// handleTerminalWS: browser WS <-> agent terminal session (container exec
// with TTY). Container shell only; host shell is deferred (docs/PHASE3.md).
func (s *Server) handleTerminalWS(w http.ResponseWriter, r *http.Request) {
	// Auth: single-use ?ticket= (purpose "terminal") + Origin allowlist;
	// session tokens in the URL are rejected (audit #5, see wsticket.go).
	user, ok := s.authenticateBrowserWS(w, r, wsPurposeTerminal, r.PathValue("id"))
	if !ok {
		return
	}
	srv, ok := s.store.ServerByID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "App not found.")
		return
	}
	// Terminal needs member+ (audit #11); ticket issuance enforces the
	// same, this re-checks in case the role changed after issuance.
	role, related := s.teamRole(user, srv.OwnerID)
	if !related {
		writeError(w, http.StatusNotFound, "not_found", "App not found.")
		return
	}
	if !requireRole(w, role, store.TeamRoleMember) {
		return
	}
	if !s.hub.AgentOnline(srv.NodeID) {
		writeError(w, http.StatusServiceUnavailable, "agent_offline", "The VPS agent is offline.")
		return
	}
	upgrader := s.browserWSUpgrader()
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	sessionID := auth.NewID()
	sub := &consoleSub{ws: ws, nodeID: srv.NodeID}
	s.hub.mu.Lock()
	s.hub.termSubs[sessionID] = sub
	s.hub.mu.Unlock()
	defer func() {
		s.hub.mu.Lock()
		delete(s.hub.termSubs, sessionID)
		s.hub.mu.Unlock()
		raw, _ := json.Marshal(map[string]any{"session_id": sessionID})
		s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "terminal_close", Server: s.specForAction(srv, "terminal_close"), Payload: raw})
		sub.close()
		_ = ws.Close()
		s.audit(user.ID, "app.terminal.stop", srv.ID)
	}()

	raw, _ := json.Marshal(map[string]any{"session_id": sessionID, "cols": 120, "rows": 32})
	msg, delivered, timedOut := s.hub.SendRequest(srv.NodeID, AgentCommand{
		Action: "terminal_start", Server: s.specForAction(srv, "terminal_start"), Payload: raw,
	}, 30*time.Second)
	if !delivered || timedOut || (msg.OK != nil && !*msg.OK) {
		sub.send(AgentMessage{Type: "event", Event: "terminal_closed", ServerID: srv.ID, SessionID: sessionID,
			Error: "could not start terminal: " + msg.Error})
		return
	}
	s.audit(user.ID, "app.terminal.start", srv.ID)
	sub.send(AgentMessage{Type: "event", Event: "terminal_ready", ServerID: srv.ID, SessionID: sessionID})

	ws.SetReadLimit(1 << 20)
	_ = ws.SetReadDeadline(time.Now().Add(30 * time.Minute)) // session timeout
	for {
		_, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		var parsed struct {
			Type string `json:"type"`
			Data string `json:"data"` // base64 keystrokes
			Cols int    `json:"cols"`
			Rows int    `json:"rows"`
		}
		if json.Unmarshal(data, &parsed) != nil {
			continue
		}
		switch parsed.Type {
		case "input":
			payload, _ := json.Marshal(map[string]any{"session_id": sessionID, "data": parsed.Data})
			s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "terminal_input", Server: s.specForAction(srv, "terminal_input"), Payload: payload})
		case "resize":
			payload, _ := json.Marshal(map[string]any{"session_id": sessionID, "cols": parsed.Cols, "rows": parsed.Rows})
			s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "terminal_resize", Server: s.specForAction(srv, "terminal_resize"), Payload: payload})
		case "close":
			return
		}
	}
}

var _ = websocket.TextMessage

// --- backups ---------------------------------------------------------------

func backupJSON(b store.Backup) map[string]any {
	out := map[string]any{
		"id": b.ID, "server_id": b.ServerID, "name": b.Name, "storage": b.Storage,
		"path": b.Path, "size_bytes": b.SizeBytes, "status": b.Status, "error": b.Error,
		"created_at": b.CreatedAt.Format(time.RFC3339),
	}
	if b.CompletedAt != nil {
		out["completed_at"] = b.CompletedAt.Format(time.RFC3339)
	}
	return out
}

// errStorageNotConfigured is user-actionable (safe to show); other
// s3Payload errors (decrypt failures) stay server-side (audit #69).
var errStorageNotConfigured = fmt.Errorf("S3 storage is not configured (Settings -> Storage)")

func (s *Server) s3Payload(ownerID string) (map[string]any, error) {
	settings, ok := s.store.StorageSettingsByOwner(ownerID)
	if !ok || settings.S3Bucket == "" {
		return nil, errStorageNotConfigured
	}
	secret, err := s.decryptSecret(settings.S3SecretKeyEnc)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"endpoint": settings.S3Endpoint, "bucket": settings.S3Bucket,
		"region": settings.S3Region, "access_key": settings.S3AccessKey, "secret_key": secret,
	}, nil
}

// runBackup executes one backup on the agent and updates the record.
// Retention: keep newest `retention` completed backups for the app.
func (s *Server) runBackup(b store.Backup, retention int) {
	srv, ok := s.store.ServerByID(b.ServerID)
	if !ok {
		b.Status, b.Error = "failed", "app no longer exists"
		_ = s.store.UpdateBackup(b)
		s.emitBackupWebhook(b)
		return
	}
	payload := map[string]any{"backup_id": b.ID, "storage": b.Storage}
	if b.Storage == "s3" {
		s3, err := s.s3Payload(b.OwnerID)
		if err != nil {
			// Only the user-actionable message reaches the record
			// (audit #69); decrypt details stay in the server log.
			b.Status, b.Error = "failed", "storage settings could not be read"
			if errors.Is(err, errStorageNotConfigured) {
				b.Error = err.Error()
			} else {
				s.logger.Printf("backup %s storage settings: %v", b.ID, err)
			}
			_ = s.store.UpdateBackup(b)
			s.emitBackupWebhook(b)
			return
		}
		payload["s3"] = s3
	}
	b.Status = "running"
	_ = s.store.UpdateBackup(b)
	raw, _ := json.Marshal(payload)
	msg, delivered, timedOut := s.hub.SendRequest(srv.NodeID, AgentCommand{
		Action: "backup_create", Server: s.specForAction(srv, "backup_create"), Payload: raw,
	}, 30*time.Minute)
	now := time.Now().UTC()
	switch {
	case !delivered:
		b.Status, b.Error = "failed", "agent offline"
	case timedOut:
		b.Status, b.Error = "failed", "agent timed out"
	case msg.OK != nil && !*msg.OK:
		b.Status, b.Error = "failed", msg.Error
	default:
		var res struct {
			Path      string `json:"path"`
			SizeBytes int64  `json:"size_bytes"`
		}
		_ = json.Unmarshal(msg.Data, &res)
		b.Status, b.Path, b.SizeBytes, b.CompletedAt = "completed", res.Path, res.SizeBytes, &now
	}
	_ = s.store.UpdateBackup(b)
	s.emitBackupWebhook(b)
	if b.Status == "completed" && retention > 0 {
		s.pruneBackups(srv, retention)
	}
}

func (s *Server) pruneBackups(srv store.Server, retention int) {
	completed := []store.Backup{}
	for _, b := range s.store.ListBackupsByServer(srv.ID) { // newest first
		if b.Status == "completed" {
			completed = append(completed, b)
		}
	}
	for _, old := range completed[min(retention, len(completed)):] {
		payload := map[string]any{"storage": old.Storage, "path": old.Path}
		if old.Storage == "s3" {
			if s3, err := s.s3Payload(old.OwnerID); err == nil {
				payload["s3"] = s3
			}
		}
		raw, _ := json.Marshal(payload)
		s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "backup_delete", Server: s.specForAction(srv, "backup_delete"), Payload: raw})
		_ = s.store.DeleteBackup(old.ID)
	}
}

func (s *Server) planBackupLimit(user store.User) int {
	plan, ok := s.store.PlanBySlug(user.PlanSlug)
	if !ok || plan.BackupLimit <= 0 {
		return 3
	}
	return plan.BackupLimit
}

func (s *Server) handleListBackups(w http.ResponseWriter, r *http.Request) {
	_, srv, ok := s.ownedServer(w, r)
	if !ok {
		return
	}
	out := []map[string]any{}
	for _, b := range s.store.ListBackupsByServer(srv.ID) {
		out = append(out, backupJSON(b))
	}
	schedules := []map[string]any{}
	for _, v := range s.store.ListBackupSchedulesByServer(srv.ID) {
		schedules = append(schedules, backupScheduleJSON(v))
	}
	writeJSON(w, http.StatusOK, map[string]any{"backups": out, "schedules": schedules})
}

func backupScheduleJSON(v store.BackupSchedule) map[string]any {
	out := map[string]any{
		"id": v.ID, "server_id": v.ServerID, "cron": v.Cron, "storage": v.Storage,
		"retention": v.Retention, "active": v.Active,
	}
	if v.NextRunAt != nil {
		out["next_run_at"] = v.NextRunAt.Format(time.RFC3339)
	}
	if v.LastRunAt != nil {
		out["last_run_at"] = v.LastRunAt.Format(time.RFC3339)
	}
	return out
}

func (s *Server) handleCreateBackup(w http.ResponseWriter, r *http.Request) {
	user, srv, _, ok := s.ownedServerRole(w, r, store.TeamRoleMember)
	if !ok {
		return
	}
	var req struct {
		Storage string `json:"storage"`
		Name    string `json:"name"`
	}
	_ = decodeJSON(w, r, &req)
	if req.Storage == "" {
		req.Storage = "local"
	}
	if req.Storage != "local" && req.Storage != "s3" {
		writeError(w, http.StatusBadRequest, "invalid_storage", "Storage must be local or s3.")
		return
	}
	if !s.hub.AgentOnline(srv.NodeID) {
		writeError(w, http.StatusServiceUnavailable, "agent_offline", "The VPS agent is offline.")
		return
	}
	b := store.Backup{
		ID: auth.NewID(), ServerID: srv.ID, OwnerID: srv.OwnerID, NodeID: srv.NodeID,
		Name: req.Name, Storage: req.Storage, Status: "pending", CreatedAt: time.Now().UTC(),
	}
	if b.Name == "" {
		b.Name = "Manual " + b.CreatedAt.Format("2006-01-02 15:04")
	}
	if err := s.store.CreateBackup(b); err != nil {
		s.internalError(w, http.StatusInternalServerError, "internal_error", "Could not save. Please try again.", err)
		return
	}
	s.audit(user.ID, "app.backup.create", srv.ID+" "+b.ID)
	owner, _ := s.store.UserByID(srv.OwnerID)
	retention := s.planBackupLimit(owner)
	if r.URL.Query().Get("wait") == "1" {
		s.runBackup(b, retention)
		b, _ = s.store.BackupByID(b.ID)
		writeJSON(w, http.StatusCreated, map[string]any{"backup": backupJSON(b)})
		return
	}
	go s.runBackup(b, retention)
	writeJSON(w, http.StatusAccepted, map[string]any{"backup": backupJSON(b)})
}

func (s *Server) ownedBackup(w http.ResponseWriter, r *http.Request) (store.User, store.Server, store.Backup, bool) {
	user, srv, ok := s.ownedServer(w, r)
	if !ok {
		return user, srv, store.Backup{}, false
	}
	b, ok := s.store.BackupByID(r.PathValue("backupId"))
	if !ok || b.ServerID != srv.ID {
		writeError(w, http.StatusNotFound, "not_found", "Backup not found.")
		return user, srv, store.Backup{}, false
	}
	return user, srv, b, true
}

func (s *Server) handleRestoreBackup(w http.ResponseWriter, r *http.Request) {
	user, srv, b, ok := s.ownedBackup(w, r)
	if !ok {
		return
	}
	if role, _ := s.teamRole(user, srv.OwnerID); !requireRole(w, role, store.TeamRoleMember) {
		return
	}
	if b.Status != "completed" {
		writeError(w, http.StatusConflict, "not_completed", "Only a completed backup can be restored.")
		return
	}
	payload := map[string]any{"storage": b.Storage, "path": b.Path}
	if b.Storage == "s3" {
		s3, err := s.s3Payload(srv.OwnerID)
		if err != nil {
			if errors.Is(err, errStorageNotConfigured) {
				writeError(w, http.StatusBadRequest, "storage_not_configured", err.Error())
			} else {
				s.internalError(w, http.StatusInternalServerError, "internal_error", "Could not read storage settings.", err)
			}
			return
		}
		payload["s3"] = s3
	}
	s.audit(user.ID, "app.backup.restore", srv.ID+" "+b.ID)
	if _, ok := s.agentRequest(w, srv, "backup_restore", payload, 30*time.Minute); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDeleteBackup(w http.ResponseWriter, r *http.Request) {
	user, srv, b, ok := s.ownedBackup(w, r)
	if !ok {
		return
	}
	if role, _ := s.teamRole(user, srv.OwnerID); !requireRole(w, role, store.TeamRoleAdmin) {
		return
	}
	payload := map[string]any{"storage": b.Storage, "path": b.Path}
	if b.Storage == "s3" {
		if s3, err := s.s3Payload(srv.OwnerID); err == nil {
			payload["s3"] = s3
		}
	}
	raw, _ := json.Marshal(payload)
	s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "backup_delete", Server: s.specForAction(srv, "backup_delete"), Payload: raw})
	_ = s.store.DeleteBackup(b.ID)
	s.audit(user.ID, "app.backup.delete", srv.ID+" "+b.ID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCreateBackupSchedule(w http.ResponseWriter, r *http.Request) {
	user, srv, _, ok := s.ownedServerRole(w, r, store.TeamRoleMember)
	if !ok {
		return
	}
	var req struct {
		Cron      string `json:"cron"`
		Storage   string `json:"storage"`
		Retention int    `json:"retention"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	next, err := nextCron(req.Cron, time.Now().UTC())
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_cron", err.Error())
		return
	}
	if req.Storage == "" {
		req.Storage = "local"
	}
	owner, _ := s.store.UserByID(srv.OwnerID)
	limit := s.planBackupLimit(owner)
	if req.Retention <= 0 || req.Retention > limit {
		req.Retention = limit
	}
	v := store.BackupSchedule{
		ID: auth.NewID(), ServerID: srv.ID, OwnerID: srv.OwnerID, Cron: req.Cron,
		Storage: req.Storage, Retention: req.Retention, Active: true,
		NextRunAt: &next, CreatedAt: time.Now().UTC(),
	}
	if err := s.store.CreateBackupScheduleWithinLimits(v, maxBackupSchedulesPerApp, maxBackupSchedulesPerOwn); err != nil {
		if errors.Is(err, store.ErrPlanLimitExceeded) {
			writeError(w, http.StatusForbidden, "plan_limit_exceeded",
				"Backup schedule limit reached (20 per app, 100 per account). Delete one first.")
			return
		}
		s.internalError(w, http.StatusInternalServerError, "internal_error", "Could not save. Please try again.", err)
		return
	}
	s.audit(user.ID, "app.backup.schedule", srv.ID+" "+req.Cron)
	writeJSON(w, http.StatusCreated, map[string]any{"schedule": backupScheduleJSON(v)})
}

func (s *Server) handleDeleteBackupSchedule(w http.ResponseWriter, r *http.Request) {
	_, srv, _, ok := s.ownedServerRole(w, r, store.TeamRoleMember)
	if !ok {
		return
	}
	if err := s.store.DeleteBackupSchedule(r.PathValue("scheduleId"), srv.OwnerID); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Schedule not found.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- storage + alert settings ----------------------------------------------

func (s *Server) handleGetStorageSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	v, _ := s.store.StorageSettingsByOwner(user.ID)
	writeJSON(w, http.StatusOK, map[string]any{"storage": map[string]any{
		"s3_endpoint": v.S3Endpoint, "s3_bucket": v.S3Bucket, "s3_region": v.S3Region,
		"s3_access_key": v.S3AccessKey, "s3_secret_set": v.S3SecretKeyEnc != "",
	}})
}

func (s *Server) handlePutStorageSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req struct {
		Endpoint  string `json:"s3_endpoint"`
		Bucket    string `json:"s3_bucket"`
		Region    string `json:"s3_region"`
		AccessKey string `json:"s3_access_key"`
		SecretKey string `json:"s3_secret_key"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	existing, _ := s.store.StorageSettingsByOwner(user.ID)
	enc := existing.S3SecretKeyEnc
	if req.SecretKey == "" && enc != "" &&
		!strings.EqualFold(strings.TrimRight(strings.TrimSpace(req.Endpoint), "/"),
			strings.TrimRight(strings.TrimSpace(existing.S3Endpoint), "/")) {
		// Audit #80: the stored secret belongs to the old endpoint;
		// keeping it would sign requests (and leak the credential
		// pair) to the new endpoint. Require re-entry.
		enc = ""
	}
	if req.SecretKey != "" {
		var err error
		if enc, err = s.encryptSecret(req.SecretKey); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Could not store the secret key.")
			return
		}
	}
	if err := validateS3Settings(req.Endpoint, req.Bucket); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_s3_settings", err.Error())
		return
	}
	if req.Region == "" {
		req.Region = "us-east-1"
	}
	v := store.StorageSettings{
		OwnerID: user.ID, S3Endpoint: strings.TrimSpace(req.Endpoint),
		S3Bucket: strings.TrimSpace(req.Bucket), S3Region: req.Region,
		S3AccessKey: strings.TrimSpace(req.AccessKey), S3SecretKeyEnc: enc,
	}
	if err := s.store.UpsertStorageSettings(v); err != nil {
		s.internalError(w, http.StatusInternalServerError, "internal_error", "Could not save. Please try again.", err)
		return
	}
	s.audit(user.ID, "settings.storage", v.S3Bucket)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleGetAlertSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	v, found := s.store.AlertSettingsByOwner(user.ID)
	enabled := !found || v.Enabled
	writeJSON(w, http.StatusOK, map[string]any{"alerts": map[string]any{
		"telegram_chat_id": v.TelegramChatID, "telegram_token_set": v.TelegramBotTokenEnc != "",
		"email": v.Email, "enabled": enabled,
		"smtp_configured": s.smtpConfigured(),
	}})
}

func (s *Server) handlePutAlertSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req struct {
		TelegramBotToken string `json:"telegram_bot_token"`
		TelegramChatID   string `json:"telegram_chat_id"`
		Email            string `json:"email"`
		Enabled          *bool  `json:"enabled"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	existing, _ := s.store.AlertSettingsByOwner(user.ID)
	enc := existing.TelegramBotTokenEnc
	if req.TelegramBotToken != "" {
		var err error
		if enc, err = s.encryptSecret(req.TelegramBotToken); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Could not store the bot token.")
			return
		}
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	v := store.AlertSettings{
		OwnerID: user.ID, TelegramBotTokenEnc: enc,
		TelegramChatID: strings.TrimSpace(req.TelegramChatID),
		Email:          strings.TrimSpace(req.Email), Enabled: enabled,
	}
	if err := s.store.UpsertAlertSettings(v); err != nil {
		s.internalError(w, http.StatusInternalServerError, "internal_error", "Could not save. Please try again.", err)
		return
	}
	s.audit(user.ID, "settings.alerts", "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListAlerts(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	out := []map[string]any{}
	for _, a := range s.store.ListAlertsByOwner(user.ID, 50) {
		out = append(out, map[string]any{
			"id": a.ID, "kind": a.Kind, "message": a.Message, "status": a.Status,
			"delivered_via": a.DeliveredVia, "server_id": a.ServerID, "node_id": a.NodeID,
			"created_at": a.CreatedAt.Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"alerts": out})
}

func (s *Server) handleTestAlert(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	alert := s.fireAlert(user.ID, "", "", "test", "Omeluvo Zone test alert — your alert channel works.", true)
	writeJSON(w, http.StatusOK, map[string]any{"alert": map[string]any{
		"status": alert.Status, "delivered_via": alert.DeliveredVia,
	}})
}

// fireAlert delivers via Telegram/email with 1h dedup per kind+target
// (force bypasses dedup for the test button). No channel configured ->
// status "queued" (visible in panel, honestly not delivered).
func (s *Server) fireAlert(ownerID, nodeID, serverID, kind, message string, force bool) store.Alert {
	now := time.Now().UTC()
	if !force {
		if last, found := s.store.LastAlertAt(ownerID, kind, serverID, nodeID); found && now.Sub(last) < time.Hour {
			return store.Alert{Status: "deduped"}
		}
	}
	settings, found := s.store.AlertSettingsByOwner(ownerID)
	alert := store.Alert{
		ID: auth.NewID(), OwnerID: ownerID, NodeID: nodeID, ServerID: serverID,
		Kind: kind, Message: message, Status: "queued", CreatedAt: now,
	}
	if found && !settings.Enabled && !force {
		return alert
	}
	via := []string{}
	if settings.TelegramBotTokenEnc != "" && settings.TelegramChatID != "" {
		if token, err := s.decryptSecret(settings.TelegramBotTokenEnc); err == nil {
			if err := s.sendTelegram(token, settings.TelegramChatID, message); err == nil {
				via = append(via, "telegram")
			} else {
				s.logger.Printf("telegram alert failed: %v", err)
			}
		}
	}
	if settings.Email != "" && s.smtpConfigured() {
		if err := s.sendEmail(settings.Email, "Omeluvo Zone alert: "+kind, message); err == nil {
			via = append(via, "email")
		} else {
			s.logger.Printf("email alert failed: %v", err)
		}
	}
	if len(via) > 0 {
		alert.Status = "sent"
		alert.DeliveredVia = strings.Join(via, ",")
	}
	s.store.AddAlert(alert)
	return alert
}

// redactTelegramToken strips the bot token (and any bot<token> URL
// segment) from error text before it reaches logs (#78).
func redactTelegramToken(text, token string) string {
	if token != "" {
		text = strings.ReplaceAll(text, token, "***")
	}
	// Belt and braces: redact /bot<segment>/ even if the exact token
	// string was transformed somewhere in the error chain.
	for from := 0; ; {
		i := strings.Index(text[from:], "/bot")
		if i < 0 {
			return text
		}
		i += from
		rest := text[i+4:]
		j := strings.IndexByte(rest, '/')
		if j < 0 {
			return text
		}
		text = text[:i] + "/bot***/" + rest[j+1:]
		from = i + len("/bot***/")
	}
}

func (s *Server) sendTelegram(token, chatID, message string) error {
	body, _ := json.Marshal(map[string]any{"chat_id": chatID, "text": message})
	url := s.cfg.TelegramAPIBase + "/bot" + token + "/sendMessage"
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("telegram request: %s", redactTelegramToken(err.Error(), token))
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("telegram request: %s", redactTelegramToken(err.Error(), token))
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("telegram %s: %s", resp.Status,
			redactTelegramToken(strings.TrimSpace(string(b)), token))
	}
	return nil
}

// --- monitoring ------------------------------------------------------------

// ingestMetrics stores heartbeat samples and evaluates threshold alerts.
func (s *Server) ingestMetrics(node store.Node, msg AgentMessage, now time.Time) {
	if msg.Metrics != nil {
		s.store.AddMetric(store.Metric{
			NodeID: node.ID, OwnerID: node.OwnerID,
			CPUPercent: msg.Metrics.CPUPercent, MemoryPercent: msg.Metrics.MemoryPercent,
			MemoryMB: msg.Metrics.MemoryUsedMB, DiskPercent: msg.Metrics.DiskPercent, At: now,
		})
		if msg.Metrics.DiskPercent > 85 {
			s.goRecover("alert", func() {
				s.fireAlert(node.OwnerID, node.ID, "", "disk_high",
					fmt.Sprintf("VPS %s disk is %.0f%% full.", node.Name, msg.Metrics.DiskPercent), false)
			})
		}
		// Sustained CPU/RAM: last 3 samples all above 90%.
		recent := s.store.ListMetrics(node.ID, "", now.Add(-10*time.Minute), 3)
		if len(recent) == 3 {
			cpuHot, memHot := true, true
			for _, m := range recent {
				if m.CPUPercent <= 90 {
					cpuHot = false
				}
				if m.MemoryPercent <= 90 {
					memHot = false
				}
			}
			if cpuHot {
				s.goRecover("alert", func() {
					s.fireAlert(node.OwnerID, node.ID, "", "cpu_high",
						fmt.Sprintf("VPS %s CPU above 90%% for several minutes.", node.Name), false)
				})
			}
			if memHot {
				s.goRecover("alert", func() {
					s.fireAlert(node.OwnerID, node.ID, "", "memory_high",
						fmt.Sprintf("VPS %s memory above 90%% for several minutes.", node.Name), false)
				})
			}
		}
	}
	for _, am := range msg.AppMetrics {
		srv, ok := s.store.ServerByID(am.ServerID)
		if !ok || srv.NodeID != node.ID {
			continue
		}
		am.Stats.At = now.Format(time.RFC3339)
		s.hub.mu.Lock()
		s.hub.stats[am.ServerID] = am.Stats
		s.hub.mu.Unlock()
		s.store.AddMetric(store.Metric{
			NodeID: node.ID, ServerID: am.ServerID, OwnerID: node.OwnerID,
			CPUPercent: am.Stats.CPUPercent, MemoryPercent: am.Stats.MemoryPct,
			MemoryMB: am.Stats.MemoryMB, At: now,
		})
	}
}

func (s *Server) metricsResponse(w http.ResponseWriter, r *http.Request, nodeID, serverID string) {
	hours, _ := strconv.Atoi(r.URL.Query().Get("hours"))
	if hours <= 0 || hours > 24*30 {
		hours = 24
	}
	since := time.Now().UTC().Add(-time.Duration(hours) * time.Hour)
	points := s.store.ListMetrics(nodeID, serverID, since, 1000)
	writeJSON(w, http.StatusOK, map[string]any{"points": points})
}

func (s *Server) handleAppMetrics(w http.ResponseWriter, r *http.Request) {
	_, srv, ok := s.ownedServer(w, r)
	if !ok {
		return
	}
	s.metricsResponse(w, r, srv.NodeID, srv.ID)
}

func (s *Server) handleVPSMetrics(w http.ResponseWriter, r *http.Request) {
	_, node, _, ok := s.accessibleNode(w, r, store.TeamRoleViewer)
	if !ok {
		return
	}
	s.metricsResponse(w, r, node.ID, "")
}

// --- cron jobs -------------------------------------------------------------

func cronJobJSON(v store.CronJob) map[string]any {
	out := map[string]any{
		"id": v.ID, "server_id": v.ServerID, "name": v.Name, "cron": v.Cron,
		"action": v.Action, "command": v.Command, "active": v.Active,
		"last_status": v.LastStatus, "last_output": v.LastOutput,
	}
	if v.NextRunAt != nil {
		out["next_run_at"] = v.NextRunAt.Format(time.RFC3339)
	}
	if v.LastRunAt != nil {
		out["last_run_at"] = v.LastRunAt.Format(time.RFC3339)
	}
	return out
}

func (s *Server) handleListCronJobs(w http.ResponseWriter, r *http.Request) {
	_, srv, ok := s.ownedServer(w, r)
	if !ok {
		return
	}
	out := []map[string]any{}
	for _, v := range s.store.ListCronJobsByServer(srv.ID) {
		item := cronJobJSON(v)
		runs := []map[string]any{}
		for _, run := range s.store.ListCronRuns(v.ID, 5) {
			runs = append(runs, map[string]any{
				"id": run.ID, "status": run.Status, "output": run.Output,
				"started_at": run.StartedAt.Format(time.RFC3339),
			})
		}
		item["runs"] = runs
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"cron_jobs": out})
}

func (s *Server) handleCreateCronJob(w http.ResponseWriter, r *http.Request) {
	user, srv, _, ok := s.ownedServerRole(w, r, store.TeamRoleMember)
	if !ok {
		return
	}
	var req struct {
		Name    string `json:"name"`
		Cron    string `json:"cron"`
		Action  string `json:"action"`
		Command string `json:"command"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	next, err := nextCron(req.Cron, time.Now().UTC())
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_cron", err.Error())
		return
	}
	if req.Action == "" {
		req.Action = "command"
	}
	if req.Action != "command" && req.Action != "restart" {
		writeError(w, http.StatusBadRequest, "invalid_action", "Action must be command or restart.")
		return
	}
	if req.Action == "command" && strings.TrimSpace(req.Command) == "" {
		writeError(w, http.StatusBadRequest, "invalid_command", "Command is required.")
		return
	}
	v := store.CronJob{
		ID: auth.NewID(), ServerID: srv.ID, OwnerID: srv.OwnerID, Name: req.Name,
		Cron: req.Cron, Action: req.Action, Command: req.Command, Active: true,
		NextRunAt: &next, CreatedAt: time.Now().UTC(),
	}
	if err := s.store.CreateCronJobWithinLimits(v, maxCronJobsPerApp, maxCronJobsPerOwner); err != nil {
		if errors.Is(err, store.ErrPlanLimitExceeded) {
			writeError(w, http.StatusForbidden, "plan_limit_exceeded",
				"Cron job limit reached (20 per app, 100 per account). Delete one first.")
			return
		}
		s.internalError(w, http.StatusInternalServerError, "internal_error", "Could not save. Please try again.", err)
		return
	}
	s.audit(user.ID, "app.cron.create", srv.ID+" "+req.Cron)
	writeJSON(w, http.StatusCreated, map[string]any{"cron_job": cronJobJSON(v)})
}

func (s *Server) handleDeleteCronJob(w http.ResponseWriter, r *http.Request) {
	_, srv, _, ok := s.ownedServerRole(w, r, store.TeamRoleMember)
	if !ok {
		return
	}
	if err := s.store.DeleteCronJob(r.PathValue("jobId"), srv.OwnerID); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Cron job not found.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// runCronJob executes one claimed cron job and records history.
// The claim (scheduler) already advanced next_run_at and set
// last_run_at/running_since; finish records only last_status/
// last_output and clears the running marker, so it cannot clobber
// a newer claim or edit (audit #79).
func (s *Server) runCronJob(job store.CronJob, claimedAt time.Time) {
	now := claimedAt
	run := store.CronRun{ID: auth.NewID(), JobID: job.ID, Status: "running", StartedAt: now}
	s.store.AddCronRun(run)
	finish := func(status, output string) {
		output = store.TruncateCronOutput(output)
		fin := time.Now().UTC()
		run.Status, run.Output, run.FinishedAt = status, output, &fin
		s.store.UpdateCronRun(run)
		_ = s.store.FinishCronJob(job.ID, claimedAt, status, output)
	}
	srv, ok := s.store.ServerByID(job.ServerID)
	if !ok {
		finish("failed", "app no longer exists")
		return
	}
	if job.Action == "restart" {
		if s.hub.SendCommand(srv.NodeID, AgentCommand{Action: "restart", Server: s.specFor(srv)}) {
			finish("completed", "restart sent")
		} else {
			finish("failed", "agent offline")
		}
		return
	}
	raw, _ := json.Marshal(map[string]any{"command": job.Command})
	msg, delivered, timedOut := s.hub.SendRequest(srv.NodeID, AgentCommand{
		Action: "exec_command", Server: s.specForAction(srv, "exec_command"), Payload: raw,
	}, 10*time.Minute)
	switch {
	case !delivered:
		finish("failed", "agent offline")
	case timedOut:
		finish("failed", "agent timed out")
	case msg.OK != nil && !*msg.OK:
		finish("failed", msg.Error)
	default:
		var res struct {
			Output   string `json:"output"`
			ExitCode int    `json:"exit_code"`
		}
		_ = json.Unmarshal(msg.Data, &res)
		status := "completed"
		if res.ExitCode != 0 {
			status = "failed"
		}
		finish(status, fmt.Sprintf("exit %d\n%s", res.ExitCode, res.Output))
	}
}

// --- scheduler -------------------------------------------------------------

// StartBackground runs due backup schedules + cron jobs, prunes metrics
// (7-day retention) and checks for offline VPSs. Call once from main.
func (s *Server) StartBackground(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.schedulerTick(time.Now().UTC())
			}
		}
	}()
}

// --- scheduler subsystem isolation (audit #79) -----------------------------
//
// Each subsystem runs in its own goroutine with skip-if-running and
// panic recovery, so a hung SMTP/gateway call or a panic in one
// subsystem cannot delay or kill the others (previously everything
// ran sequentially on one goroutine: a panic crashed the process
// and a hang stalled every later subsystem). Timeouts are logged;
// the goroutine itself cannot be killed, but skip-if-running keeps
// a wedged subsystem from piling up overlapping runs.

type schedulerState struct {
	mu            sync.Mutex
	running       map[string]bool
	lastRetention time.Time
}

// schedulerStates is keyed by *Server (one in production; tests
// build many). Entries are tiny and never removed.
var schedulerStates sync.Map // *Server -> *schedulerState

func (s *Server) schedState() *schedulerState {
	st, _ := schedulerStates.LoadOrStore(s, &schedulerState{running: map[string]bool{}})
	return st.(*schedulerState)
}

func (s *Server) runSubsystem(name string, timeout time.Duration, fn func()) {
	st := s.schedState()
	st.mu.Lock()
	if st.running[name] {
		st.mu.Unlock()
		s.logger.Printf("scheduler: %s still running, skipping tick", name)
		return
	}
	st.running[name] = true
	st.mu.Unlock()
	go func() {
		defer func() {
			st.mu.Lock()
			delete(st.running, name)
			st.mu.Unlock()
		}()
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer func() {
				if r := recover(); r != nil {
					s.logger.Printf("scheduler: %s panicked: %v", name, r)
				}
			}()
			fn()
		}()
		select {
		case <-done:
		case <-time.After(timeout):
			s.logger.Printf("scheduler: %s exceeded %s (still running; further ticks skipped)", name, timeout)
			<-done
		}
	}()
}

// goRecover runs fn in a goroutine that cannot crash the process.
func (s *Server) goRecover(name string, fn func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				s.logger.Printf("%s panicked: %v", name, r)
			}
		}()
		fn()
	}()
}

func (s *Server) schedulerTick(now time.Time) {
	s.runSubsystem("backup-schedules", 2*time.Minute, func() { s.backupScheduleTick(now) })
	s.runSubsystem("cron-jobs", 2*time.Minute, func() { s.cronTick(now) })
	s.runSubsystem("billing", 5*time.Minute, func() { s.billingTick(now) })
	s.runSubsystem("status", time.Minute, func() { s.statusTick(now) })
	s.runSubsystem("webhook-retries", time.Minute, func() { s.webhookRetryTick(now) })
	s.runSubsystem("retention", 5*time.Minute, func() { s.retentionTick(now) })
	s.runSubsystem("node-offline", 2*time.Minute, func() { s.nodeOfflineTick(now) })
}

// backupScheduleTick claims each due schedule atomically before
// running it: overlapping ticks / multiple instances cannot
// double-fire, and a schedule already running is skipped until it
// finishes (or its marker goes stale). A cron that no longer
// computes disables the schedule with an audit entry instead of
// refiring every tick (audit #79).
func (s *Server) backupScheduleTick(now time.Time) {
	for _, sched := range s.store.ListDueBackupSchedules(now) {
		if sched.NextRunAt == nil {
			continue
		}
		expected := *sched.NextRunAt
		srv, ok := s.store.ServerByID(sched.ServerID)
		if !ok {
			if s.store.DisableBackupSchedule(sched.ID, expected) {
				s.audit(sched.OwnerID, "backup.schedule.disabled", sched.ID+" app no longer exists")
			}
			continue
		}
		next, err := nextCron(sched.Cron, now)
		if err != nil {
			if s.store.DisableBackupSchedule(sched.ID, expected) {
				s.logger.Printf("backup schedule %s disabled: %v", sched.ID, err)
				s.audit(sched.OwnerID, "backup.schedule.disabled", sched.ID+" "+sched.Cron+" "+err.Error())
			}
			continue
		}
		if !s.store.ClaimBackupSchedule(sched.ID, expected, next, now, now.Add(-backupRunStaleAfter)) {
			continue // another tick claimed it, or it is still running
		}
		b := store.Backup{
			ID: auth.NewID(), ServerID: srv.ID, OwnerID: sched.OwnerID, NodeID: srv.NodeID,
			Name: "Scheduled " + now.Format("2006-01-02 15:04"), Storage: sched.Storage,
			Status: "pending", CreatedAt: now,
		}
		if err := s.store.CreateBackup(b); err != nil {
			s.logger.Printf("scheduled backup %s create failed: %v", sched.ID, err)
			_ = s.store.FinishBackupSchedule(sched.ID, now)
			continue
		}
		schedID, retention := sched.ID, sched.Retention
		s.goRecover("scheduled-backup", func() {
			defer func() { _ = s.store.FinishBackupSchedule(schedID, now) }()
			s.runBackup(b, retention)
		})
	}
}

// cronTick: same claim/disable discipline as backupScheduleTick.
func (s *Server) cronTick(now time.Time) {
	for _, job := range s.store.ListDueCronJobs(now) {
		if job.NextRunAt == nil {
			continue
		}
		expected := *job.NextRunAt
		next, err := nextCron(job.Cron, now)
		if err != nil {
			if s.store.DisableCronJob(job.ID, expected) {
				s.logger.Printf("cron job %s disabled: %v", job.ID, err)
				s.audit(job.OwnerID, "cron.disabled", job.ID+" "+job.Cron+" "+err.Error())
			}
			continue
		}
		if !s.store.ClaimCronJob(job.ID, expected, next, now, now.Add(-cronRunStaleAfter)) {
			continue // another tick claimed it, or it is still running
		}
		claimed := job
		s.goRecover("cron-job", func() {
			defer func() {
				if r := recover(); r != nil {
					_ = s.store.FinishCronJob(claimed.ID, now, "failed", fmt.Sprintf("panic: %v", r))
					panic(r) // goRecover logs it
				}
			}()
			s.runCronJob(claimed, now)
		})
	}
}

// Retention windows (audit #79). Prunes run at most hourly and are
// batch-bounded in Postgres; metrics keep their existing 7 days.
const (
	auditRetention    = 180 * 24 * time.Hour
	alertRetention    = 90 * 24 * time.Hour
	deliveryRetention = 90 * 24 * time.Hour
	cronRunRetention  = 90 * 24 * time.Hour
)

func (s *Server) retentionTick(now time.Time) {
	st := s.schedState()
	st.mu.Lock()
	if !st.lastRetention.IsZero() && now.Sub(st.lastRetention) < time.Hour {
		st.mu.Unlock()
		return
	}
	st.lastRetention = now
	st.mu.Unlock()
	s.store.PruneMetrics(now.Add(-7 * 24 * time.Hour))
	s.store.PruneAuditEntries(now.Add(-auditRetention))
	s.store.PruneAlerts(now.Add(-alertRetention))
	s.store.PruneWebhookDeliveries(now.Add(-deliveryRetention))
	s.store.PruneCronRuns(now.Add(-cronRunRetention))
}

func (s *Server) nodeOfflineTick(now time.Time) {
	for _, node := range s.store.ListAllNodes() {
		if node.Status == store.NodeStatusOnline && node.LastHeartbeatAt != nil &&
			now.Sub(*node.LastHeartbeatAt) > 3*time.Minute && !s.hub.AgentOnline(node.ID) {
			_ = s.store.SetNodeStatus(node.ID, store.NodeStatusOffline)
			s.emitWebhook(node.OwnerID, "node.offline", map[string]any{"node_id": node.ID, "name": node.Name})
			nodeID, ownerID, name := node.ID, node.OwnerID, node.Name
			s.goRecover("alert", func() {
				s.fireAlert(ownerID, nodeID, "", "vps_offline",
					fmt.Sprintf("VPS %s went offline (no heartbeat for 3+ minutes).", name), false)
			})
		}
	}
}
