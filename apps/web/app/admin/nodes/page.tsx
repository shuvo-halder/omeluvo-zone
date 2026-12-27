"use client";
import { useCallback, useEffect, useMemo, useState } from "react";
import { useVisiblePolling } from "@/lib/useVisiblePolling";
import {
  ApiError, adminAppPower, adminApps, adminDeleteApp, adminDeleteNode,
  adminHostTerminalSocketUrl, adminUpdateAgent, adminVps,
} from "@/lib/api";
import { HostConsole } from "@/components/HostConsole";
import { EmptyState, SkeletonRows, StatusBadge, useConfirm, useToast } from "@/components/ui";

export default function AdminVpsPage() {
  const toast = useToast();
  const confirm = useConfirm();
  const [vps, setVps] = useState<Array<Record<string, any>> | null>(null);
  const [apps, setApps] = useState<Array<Record<string, any>>>([]);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [q, setQ] = useState("");
  const [filter, setFilter] = useState("all");
  const [consoleNode, setConsoleNode] = useState<Record<string, any> | null>(null);

  const reload = useCallback(async (quiet = false) => {
    try {
      const [v, a] = await Promise.all([adminVps(), adminApps()]);
      setVps(v.vps); setApps(a.apps);
      if (!quiet) setError(null);
    } catch (e) {
      // Quiet (poll) failures keep the last good tables on screen.
      if (!quiet) {
        setError(e instanceof ApiError ? e.message : "Could not load VPS/apps.");
      }
    }
  }, []);
  async function appAction(a: Record<string, any>, action: string) {
    if (action === "delete" && !(await confirm({
      title: "Delete app?", danger: true, confirmLabel: "Delete app",
      message: `${a.name} (${a.owner_email}) will be removed from ${a.vps_name}, including its volumes.`,
    }))) return;
    setBusy(a.id);
    try {
      if (action === "delete") { await adminDeleteApp(a.id); toast(`App ${a.name} deleted.`); }
      else { await adminAppPower(a.id, action); toast(`${action} sent to ${a.name}.`); }
      await reload();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Action failed.", "error");
    } finally { setBusy(null); }
  }
  async function deleteNode(row: Record<string, any>) {
    if (!(await confirm({
      title: "Delete VPS?", danger: true, confirmLabel: "Delete VPS",
      message: `${row.node.name} (${row.owner_email}) will be removed from the panel. Apps on it must be deleted first. The agent on the server will stop connecting.`,
    }))) return;
    setBusy(row.node.id);
    try {
      await adminDeleteNode(row.node.id);
      if (consoleNode?.node.id === row.node.id) setConsoleNode(null);
      toast(`VPS ${row.node.name} deleted.`);
      await reload();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Delete failed.", "error");
    } finally { setBusy(null); }
  }

  async function handleUpdate(row: Record<string, any>): Promise<void> {
    if (!(await confirm({
      title: "Update agent?",
      message: `Update the agent on ${row.node.name} to ${row.node.latest_agent_version || "the latest release"}? The agent restarts; apps keep running.`,
      confirmLabel: "Update agent",
    }))) return;
    setBusy(row.node.id);
    try {
      const r = await adminUpdateAgent(row.node.id);
      toast(`Update to ${r.version} sent to ${row.node.name}.`);
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Could not start the agent update.", "error");
    } finally { setBusy(null); }
  }
  useEffect(() => {
    void reload();
  }, [reload]);

  // Issue #68: agent online/offline + app states stay fresh in the
  // admin view; pauses while the tab is hidden.
  useVisiblePolling(() => reload(true), 20_000);

  const needle = q.trim().toLowerCase();
  const shownVps = useMemo(() => (vps ?? []).filter((row) => {
    if (needle && !`${row.node.name} ${row.owner_email} ${row.node.public_ip ?? ""}`.toLowerCase().includes(needle)) return false;
    if (filter === "offline" && row.agent_online) return false;
    if (filter === "outdated" && !row.node.agent_update_available) return false;
    return true;
  }), [vps, needle, filter]);
  const shownApps = useMemo(() => apps.filter((a) =>
    !needle || `${a.name} ${a.template_slug} ${a.owner_email} ${a.vps_name}`.toLowerCase().includes(needle),
  ), [apps, needle]);

  return (
    <>
      <div className="page-head"><h1>VPS &amp; Apps</h1><p>Every customer VPS and app across the platform.</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      <div className="admin-toolbar">
        <input type="search" value={q} onChange={(e) => setQ(e.target.value)}
          placeholder="Search VPS, app, owner, IP…" aria-label="Search VPS and apps" />
        <select value={filter} onChange={(e) => setFilter(e.target.value)} aria-label="VPS filter">
          <option value="all">All VPS</option>
          <option value="offline">Offline only</option>
          <option value="outdated">Agent update pending</option>
        </select>
        <span className="small muted admin-count">{shownVps.length} VPS · {shownApps.length} apps</span>
      </div>
      <section className="card"><h2>Customer VPS</h2>
        {vps === null ? <SkeletonRows />
          : shownVps.length === 0 ? <EmptyState title="No VPS match" body="No customer VPS for this search/filter yet." />
          : (
          <div className="table-wrap"><table>
            <thead><tr><th>Name</th><th>Owner</th><th>Status</th><th>Agent</th><th>Version</th><th>Apps</th><th>Public IP</th><th></th></tr></thead>
            <tbody>{shownVps.map((row) => (
              <tr key={row.node.id}>
                <td>{row.node.name}</td><td className="mono">{row.owner_email}</td>
                <td><StatusBadge status={row.node.status} /></td>
                <td>{row.agent_online
                  ? <span className="badge badge-online">connected</span>
                  : <span className="badge badge-error">offline</span>}</td>
                <td className="mono">{row.node.agent_version || "—"}
                  {row.node.agent_update_available ? <> → {row.node.latest_agent_version}</> : null}</td>
                <td>{row.app_count}</td><td className="mono">{row.node.public_ip || "—"}</td>
                <td style={{ whiteSpace: "nowrap" }}>
                  <button type="button" className="btn btn-ghost btn-sm" disabled={!row.agent_online}
                    title={row.agent_online ? "Superadmin root console" : "Agent offline"}
                    onClick={() => setConsoleNode(consoleNode?.node.id === row.node.id ? null : row)}>
                    Console
                  </button>{" "}
                  {row.node.agent_update_available ? (
                    <button type="button" className="btn btn-primary btn-sm" disabled={busy === row.node.id || !row.agent_online}
                      title={row.agent_online ? "" : "Agent offline"}
                      onClick={() => void handleUpdate(row)}>
                      {busy === row.node.id ? "Sending…" : "Update agent"}
                    </button>) : null}{" "}
                  <button type="button" className="btn btn-danger btn-sm" disabled={busy === row.node.id}
                    onClick={() => void deleteNode(row)}>Delete</button>
                </td>
              </tr>))}
            </tbody></table></div>)}
      </section>
      {consoleNode ? (
        <section className="card" style={{ marginTop: "1.25rem" }}>
          <h2>Console — {consoleNode.node.name} <span className="small muted">({consoleNode.owner_email})</span></h2>
          <p className="small muted">Superadmin root shell on the customer VPS. Session start/stop is audited.</p>
          <HostConsole key={consoleNode.node.id}
            socketUrl={() => adminHostTerminalSocketUrl(consoleNode.node.id)}
            label={`admin root shell · ${consoleNode.node.name}`} />
        </section>
      ) : null}
      <section className="card" style={{ marginTop: "1.25rem" }}><h2>Apps</h2>
        {vps === null ? <SkeletonRows />
          : shownApps.length === 0 ? <EmptyState title="No apps match" body="Apps customers deploy will appear here." />
          : (
          <div className="table-wrap"><table>
            <thead><tr><th>Name</th><th>Template</th><th>Owner</th><th>VPS</th><th>Status</th><th>Actions</th></tr></thead>
            <tbody>{shownApps.map((a) => (
              <tr key={a.id}><td>{a.name}</td><td>{a.template_slug}</td>
                <td className="mono">{a.owner_email}</td><td>{a.vps_name}</td>
                <td><StatusBadge status={a.status} /></td>
                <td style={{ whiteSpace: "nowrap" }}>
                  {["start", "restart", "stop"].map((act) => (
                    <span key={act}>
                      <button type="button" className="btn btn-ghost btn-sm" disabled={busy === a.id}
                        onClick={() => void appAction(a, act)} style={{ textTransform: "capitalize" }}>{act}</button>{" "}
                    </span>
                  ))}
                  <button type="button" className="btn btn-danger btn-sm" disabled={busy === a.id}
                    onClick={() => void appAction(a, "delete")}>Delete</button>
                </td></tr>))}
            </tbody></table></div>)}
      </section>
    </>
  );
}
