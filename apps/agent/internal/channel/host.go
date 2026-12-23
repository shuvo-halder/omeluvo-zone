package channel

// Host tools (audit #12): panel -> agent actions for host command exec
// (non-PTY), firewall allow rules and SSH authorized_keys. The panel
// enforces per-node opt-in + owner/admin + audit; hosttools re-validates
// (lockout guards etc.) on the host.

import (
	"context"
	"encoding/json"
	"time"

	"github.com/omeluvo-zone/agent/internal/hosttools"
)

func (m *Manager) host() *hosttools.Tools {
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
