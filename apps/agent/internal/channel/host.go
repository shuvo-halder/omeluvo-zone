package channel

// Host tools (audit #12): panel -> agent actions for host command exec
// (non-PTY), firewall allow rules and SSH authorized_keys. The panel
// enforces per-node opt-in + owner/admin + audit; hosttools re-validates
// (lockout guards etc.) on the host.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"github.com/omeluvo-zone/agent/internal/hostterm"
	"github.com/omeluvo-zone/agent/internal/hosttools"
)

func (m *Manager) host() *hosttools.Tools {
	m.hostMu.Lock()
	defer m.hostMu.Unlock()
	if m.hostTools == nil {
		m.hostTools = hosttools.New()
	}
	return m.hostTools
}

func (m *Manager) handleHostExec(ctx context.Context, cmd Command) {
	var req struct {
		Command        string `json:"command"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	_ = json.Unmarshal(cmd.Payload, &req)
	res, err := m.host().Exec(ctx, req.Command, time.Duration(req.TimeoutSeconds)*time.Second)
	m.resultData(cmd, res, err)
}

func (m *Manager) handleHostFirewall(ctx context.Context, cmd Command) {
	var rule hosttools.FirewallRule
	_ = json.Unmarshal(cmd.Payload, &rule)
	var state hosttools.FirewallState
	var err error
	switch cmd.Action {
	case "host_firewall_list":
		state, err = m.host().FirewallList(ctx)
	case "host_firewall_add":
		state, err = m.host().FirewallAddAllow(ctx, rule)
	case "host_firewall_remove":
		state, err = m.host().FirewallRemoveAllow(ctx, rule)
	}
	m.resultData(cmd, state, err)
}

func (m *Manager) handleHostSSHKeys(cmd Command) {
	var req struct {
		PublicKey   string `json:"public_key"`
		Fingerprint string `json:"fingerprint"`
	}
	_ = json.Unmarshal(cmd.Payload, &req)
	switch cmd.Action {
	case "host_ssh_keys_list":
		keys, err := m.host().SSHKeysList()
		m.resultData(cmd, map[string]any{"keys": keys}, err)
	case "host_ssh_key_add":
		key, err := m.host().SSHKeyAdd(req.PublicKey)
		m.resultData(cmd, map[string]any{"key": key}, err)
	case "host_ssh_key_remove":
		err := m.host().SSHKeyRemove(req.Fingerprint)
		m.resultData(cmd, map[string]any{"ok": err == nil}, err)
	}
}

// --- host PTY console (full VPS shell) -------------------------------------
//
// Same wire shape as the container terminal: terminalPayload in,
// terminal_data / terminal_closed events out (ServerID empty; the panel
// routes by session ID). Sessions cap at 30 minutes like the container
// terminal; the panel additionally gates on host-tools opt-in.

const (
	hostTermMaxSessions = 4
	hostTermTimeout     = 30 * time.Minute
)

type hostTermSession struct {
	sess *hostterm.Session
}

func (m *Manager) handleHostTerminalStart(ctx context.Context, cmd Command) {
	var p terminalPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || p.SessionID == "" {
		m.resultData(cmd, nil, fmt.Errorf("session_id required"))
		return
	}
	// Serialize creation so the cap check + insert are atomic: the
	// old check-then-insert let concurrent starts exceed the cap.
	m.termStartMu.Lock()
	defer m.termStartMu.Unlock()
	m.mu.Lock()
	if m.hostTerminals == nil {
		m.hostTerminals = map[string]*hostTermSession{}
	}
	full := len(m.hostTerminals) >= hostTermMaxSessions
	_, dup := m.hostTerminals[p.SessionID]
	m.mu.Unlock()
	if full && !dup {
		m.resultData(cmd, nil, fmt.Errorf("too many console sessions open (max %d)", hostTermMaxSessions))
		return
	}
	cols, rows := p.Cols, p.Rows
	if cols <= 0 {
		cols = 120
	}
	if rows <= 0 {
		rows = 32
	}
	sess, err := hostterm.Start(cols, rows)
	if err != nil {
		m.resultData(cmd, nil, err)
		return
	}
	hs := &hostTermSession{sess: sess}
	m.mu.Lock()
	old := m.hostTerminals[p.SessionID]
	m.hostTerminals[p.SessionID] = hs
	m.mu.Unlock()
	if old != nil { // duplicate session ID replaces, never leaks
		old.sess.Close()
	}
	// Shell dies with the panel connection (#78), not only on the
	// 30-minute timer / explicit close.
	go func() {
		<-ctx.Done()
		sess.Close()
	}()
	m.logger.Info("host console session started", "session", p.SessionID)
	go func() {
		timer := time.AfterFunc(hostTermTimeout, func() { sess.Close() })
		defer timer.Stop()
		buf := make([]byte, 8192)
		for {
			n, rerr := sess.Master.Read(buf)
			if n > 0 {
				m.emit(Message{Type: "event", Event: "terminal_data",
					SessionID: p.SessionID, DataB64: base64.StdEncoding.EncodeToString(buf[:n])})
			}
			if rerr != nil {
				break
			}
		}
		m.mu.Lock()
		if m.hostTerminals[p.SessionID] == hs {
			delete(m.hostTerminals, p.SessionID)
		}
		m.mu.Unlock()
		sess.Close()
		m.emit(Message{Type: "event", Event: "terminal_closed", SessionID: p.SessionID})
		m.logger.Info("host console session closed", "session", p.SessionID)
	}()
	m.resultData(cmd, map[string]any{"ok": true, "session_id": p.SessionID, "pty": true}, nil)
}

func (m *Manager) hostTermLookup(sessionID string) *hostTermSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hostTerminals[sessionID]
}

func (m *Manager) handleHostTerminalInput(cmd Command) {
	var p terminalPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return
	}
	hs := m.hostTermLookup(p.SessionID)
	if hs == nil {
		return
	}
	data, err := base64.StdEncoding.DecodeString(p.Data)
	if err != nil {
		data = []byte(p.Data)
	}
	_ = hs.sess.Master.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, _ = hs.sess.Master.Write(data)
}

func (m *Manager) handleHostTerminalResize(cmd Command) {
	var p terminalPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return
	}
	if hs := m.hostTermLookup(p.SessionID); hs != nil {
		_ = hostterm.Resize(hs.sess.Master, p.Cols, p.Rows)
	}
}

func (m *Manager) handleHostTerminalClose(cmd Command) {
	var p terminalPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return
	}
	m.mu.Lock()
	hs := m.hostTerminals[p.SessionID]
	delete(m.hostTerminals, p.SessionID)
	m.mu.Unlock()
	if hs != nil {
		hs.sess.Close()
	}
}
