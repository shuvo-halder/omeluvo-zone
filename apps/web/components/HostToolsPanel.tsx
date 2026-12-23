"use client";

/**
 * Host tools (audit #12) for one VPS: owner opt-in toggle, host command
 * exec (non-PTY, labelled), firewall allow rules, SSH public keys.
 * The API enforces owner/admin + opt-in + audit; this panel is a thin
 * client and surfaces API errors as-is.
 */

import { useCallback, useEffect, useRef, useState } from "react";
import {
  ApiError,
  hostExec,
  hostFirewall,
  hostFirewallAdd,
  hostFirewallRemove,
  hostSSHKeyAdd,
  hostSSHKeyRemove,
  hostSSHKeys,
  hostStatus,
  hostTerminalSocketUrl,
  setHostToolsEnabled,
  type FirewallState,
  type HostSSHKey,
  type PanelNode,
} from "@/lib/api";

function errText(err: unknown): string {
  return err instanceof ApiError ? err.message : "Something went wrong. Please try again.";
}

export default function HostToolsPanel({ node }: { node: PanelNode }) {
  const [open, setOpen] = useState(false);
  const [enabled, setEnabled] = useState<boolean>(Boolean(node.host_tools_enabled));
  const [role, setRole] = useState<string>(node.role ?? "owner");
  const [command, setCommand] = useState("");
  const [output, setOutput] = useState<string | null>(null);
  const [firewall, setFirewall] = useState<FirewallState | null>(null);
  const [fwPort, setFwPort] = useState("");
  const [fwProto, setFwProto] = useState("tcp");
  const [fwSource, setFwSource] = useState("");
  const [keys, setKeys] = useState<HostSSHKey[] | null>(null);
  const [newKey, setNewKey] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const canOperate = role === "owner" || role === "admin";

  const refresh = useCallback(async () => {
    try {
      const status = await hostStatus(node.id);
      setEnabled(status.host_tools_enabled);
      setRole(status.your_role);
    } catch (err) {
      setError(errText(err));
    }
  }, [node.id]);

  useEffect(() => {
    if (open) void refresh();
  }, [open, refresh]);

  async function run(fn: () => Promise<void>) {
    setError(null);
    setBusy(true);
    try {
      await fn();
    } catch (err) {
      setError(errText(err));
    } finally {
      setBusy(false);
    }
  }

  const fwRule = () => ({ port: Number(fwPort), proto: fwProto, source: fwSource.trim() });

  return (
    <div style={{ marginTop: "1rem" }}>
      <button type="button" className="btn btn-ghost btn-sm" onClick={() => setOpen(!open)}>
        {open ? "Hide host tools" : "Host tools"}
        {enabled ? " (enabled)" : ""}
      </button>
      {open ? (
        <div style={{ marginTop: "0.75rem" }}>
          <p className="muted">
            VPS console (full PTY shell), host command exec, firewall allow
            rules and SSH keys on this VPS. Owner/admin only; every action
            is audited. Commands run as the agent user on the host.
          </p>
          {error ? <div className="alert alert-error" role="alert">{error}</div> : null}

          {role === "owner" ? (
            <label>
              <input
                type="checkbox"
                checked={enabled}
                disabled={busy}
                onChange={(e) =>
                  void run(async () => {
                    const res = await setHostToolsEnabled(node.id, e.target.checked);
                    setEnabled(res.host_tools_enabled);
                  })
                }
              />{" "}
              Enable host tools on this VPS
            </label>
          ) : (
            <p className="muted">
              Host tools are {enabled ? "enabled" : "disabled"} by the owner.
              {canOperate ? "" : " Your role cannot use them."}
            </p>
          )}

          {enabled && canOperate ? (
            <>
              <h4>VPS Console</h4>
              <p className="muted">
                Full root shell on this VPS (interactive PTY — top, vim and
                job control work). Sessions time out after 30 minutes and
                are audit-logged.
              </p>
              <HostConsole nodeId={node.id} />

              <h4>Host command (non-PTY)</h4>
              <div className="form-row">
                <input
                  className="mono"
                  value={command}
                  onChange={(e) => setCommand(e.target.value)}
                  placeholder="e.g. uptime && df -h /"
                  style={{ flex: 1 }}
                />
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={busy || !command.trim()}
                  onClick={() =>
                    void run(async () => {
                      const res = await hostExec(node.id, command.trim());
                      setOutput(`$ ${command.trim()}\n${res.output}\n[exit ${res.exit_code}]`);
                    })
                  }
                >
                  Run
                </button>
              </div>
              {output ? (
                <div className="code-block"><pre>{output}</pre></div>
              ) : null}

              <h4>Firewall (allow rules only)</h4>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                disabled={busy}
                onClick={() => void run(async () => setFirewall(await hostFirewall(node.id)))}
              >
                List rules
              </button>
              {firewall ? (
                <p className="muted">
                  Backend: {firewall.backend} · SSH port {firewall.ssh_port}
                  {firewall.note ? ` · ${firewall.note}` : ""}
                </p>
              ) : null}
              {firewall && firewall.rules.length > 0 ? (
                <div className="code-block"><pre>{firewall.rules.join("\n")}</pre></div>
              ) : null}
              <div className="form-row">
                <input value={fwPort} onChange={(e) => setFwPort(e.target.value)} placeholder="Port" inputMode="numeric" />
                <select value={fwProto} onChange={(e) => setFwProto(e.target.value)}>
                  <option value="tcp">tcp</option>
                  <option value="udp">udp</option>
                </select>
                <input value={fwSource} onChange={(e) => setFwSource(e.target.value)} placeholder="Source IP/CIDR (blank = any)" />
                <button
                  type="button" className="btn btn-sm" disabled={busy || !fwPort}
                  onClick={() => void run(async () => setFirewall(await hostFirewallAdd(node.id, fwRule())))}
                >
                  Allow
                </button>
                <button
                  type="button" className="btn btn-ghost btn-sm" disabled={busy || !fwPort}
                  onClick={() => void run(async () => setFirewall(await hostFirewallRemove(node.id, fwRule())))}
                >
                  Remove allow
                </button>
              </div>
              <p className="muted">
                Deny/drop rules are refused, and the SSH allow (and 80/443
                while Caddy runs) cannot be removed — lockout protection.
              </p>

              <h4>SSH public keys</h4>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                disabled={busy}
                onClick={() => void run(async () => setKeys((await hostSSHKeys(node.id)).keys))}
              >
                List keys
              </button>
              {keys ? (
                keys.length === 0 ? (
                  <p className="muted">No keys in authorized_keys.</p>
                ) : (
                  <ul className="plain-list">
                    {keys.map((k) => (
                      <li key={k.fingerprint}>
                        <span className="mono">{k.type} {k.fingerprint}</span>
                        {k.comment ? ` — ${k.comment}` : ""}{" "}
                        <button
                          type="button" className="btn btn-ghost btn-sm" disabled={busy}
                          onClick={() =>
                            void run(async () => {
                              await hostSSHKeyRemove(node.id, k.fingerprint);
                              setKeys((await hostSSHKeys(node.id)).keys);
                            })
                          }
                        >
                          Remove
                        </button>
                      </li>
                    ))}
                  </ul>
                )
              ) : null}
              <div className="form-row">
                <input
                  className="mono"
                  value={newKey}
                  onChange={(e) => setNewKey(e.target.value)}
                  placeholder="ssh-ed25519 AAAA… comment (public key only)"
                  style={{ flex: 1 }}
                />
                <button
                  type="button" className="btn btn-sm" disabled={busy || !newKey.trim()}
                  onClick={() =>
                    void run(async () => {
                      await hostSSHKeyAdd(node.id, newKey.trim());
                      setNewKey("");
                      setKeys((await hostSSHKeys(node.id)).keys);
                    })
                  }
                >
                  Add key
                </button>
              </div>
            </>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}

/** Interactive host shell (xterm.js over the host-terminal WebSocket). */
function HostConsole({ nodeId }: { nodeId: string }) {
  const hostRef = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(false);
  const [status, setStatus] = useState("closed");

  useEffect(() => {
    if (!open || !hostRef.current) return;
    let disposed = false;
    let ws: WebSocket | null = null;
    let term: { dispose: () => void } | null = null;
    void (async () => {
      const [{ Terminal }, { FitAddon }] = await Promise.all([
        import("@xterm/xterm"),
        import("@xterm/addon-fit"),
      ]);
      if (disposed || !hostRef.current) return;
      const t = new Terminal({
        cursorBlink: true,
        fontSize: 13,
        fontFamily: "'JetBrains Mono', monospace",
        theme: { background: "#07152E" },
      });
      const fit = new FitAddon();
      t.loadAddon(fit);
      t.open(hostRef.current);
      fit.fit();
      term = t;
      const onWindowResize = () => fit.fit();
      window.addEventListener("resize", onWindowResize);
      let url: string;
      try {
        url = await hostTerminalSocketUrl(nodeId);
      } catch (err) {
        if (!disposed) {
          setStatus("closed");
          t.writeln(`\r\n[omeluvo] ${err instanceof ApiError ? err.message : "could not open console"}`);
        }
        window.removeEventListener("resize", onWindowResize);
        return;
      }
      if (disposed) {
        window.removeEventListener("resize", onWindowResize);
        return;
      }
      ws = new WebSocket(url);
      setStatus("connecting…");
      ws.onopen = () => {
        ws?.send(JSON.stringify({ type: "resize", cols: t.cols, rows: t.rows }));
      };
      ws.onmessage = (event) => {
        try {
          const msg = JSON.parse(event.data as string) as {
            event?: string; data_b64?: string; error?: string;
          };
          if (msg.event === "terminal_ready") setStatus("connected");
          if (msg.event === "terminal_data" && msg.data_b64) {
            t.write(Uint8Array.from(atob(msg.data_b64), (c) => c.charCodeAt(0)));
          }
          if (msg.event === "terminal_closed") {
            setStatus("closed");
            if (msg.error) t.writeln(`\r\n[omeluvo] ${msg.error}`);
          }
        } catch { /* ignore */ }
      };
      ws.onclose = () => {
        setStatus("closed");
        window.removeEventListener("resize", onWindowResize);
      };
      t.onData((data) => {
        if (ws?.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: "input", data: btoa(String.fromCharCode(...new TextEncoder().encode(data))) }));
        }
      });
      t.onResize(({ cols, rows }) => {
        if (ws?.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: "resize", cols, rows }));
        }
      });
      t.focus();
    })();
    return () => {
      disposed = true;
      if (ws?.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: "close" }));
      }
      ws?.close();
      term?.dispose();
      setStatus("closed");
    };
  }, [open, nodeId]);

  return (
    <div>
      <div className="form-row" style={{ alignItems: "center" }}>
        <button
          type="button"
          className="btn btn-sm"
          onClick={() => setOpen(!open)}
        >
          {open ? "Disconnect console" : "Connect console"}
        </button>
        <span className="muted small">root shell · {status}</span>
      </div>
      {open ? (
        <div
          ref={hostRef}
          style={{ height: 420, marginTop: "0.75rem", background: "#07152E", padding: 8 }}
        />
      ) : null}
    </div>
  );
}
