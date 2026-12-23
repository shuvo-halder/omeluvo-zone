"use client";
import { useEffect, useState } from "react";
import { ApiError, adminApps, adminUpdateAgent, adminVps } from "@/lib/api";

export default function AdminVpsPage() {
  const [vps, setVps] = useState<Array<Record<string, any>>>([]);
  const [apps, setApps] = useState<Array<Record<string, any>>>([]);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  async function handleUpdate(row: Record<string, any>): Promise<void> {
    if (!window.confirm(`Update the agent on ${row.node.name} to ${row.node.latest_agent_version || "the latest release"}?`)) return;
    setBusy(row.node.id); setError(null); setNotice(null);
    try {
      const r = await adminUpdateAgent(row.node.id);
      setNotice(`Update to ${r.version} sent to ${row.node.name}.`);
    } catch (e) {
      setError(e instanceof ApiError ? e.message : "Could not start the agent update.");
    } finally { setBusy(null); }
  }
  useEffect(() => {
    Promise.all([adminVps(), adminApps()])
      .then(([v, a]) => { setVps(v.vps); setApps(a.apps); })
      .catch((e) => setError(e instanceof ApiError ? e.message : "Could not load VPS/apps."));
  }, []);
  return (
    <>
      <div className="page-head"><h1>VPS &amp; Apps</h1><p>Every customer VPS and app across the platform.</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      {notice ? <div className="alert alert-success" role="status">{notice}</div> : null}
      <section className="card"><h2>Customer VPS</h2>
        {vps.length === 0 ? <p className="muted">No VPS connected yet.</p> : (
          <div className="table-wrap"><table>
            <thead><tr><th>Name</th><th>Owner</th><th>Status</th><th>Agent</th><th>Version</th><th>Apps</th><th>Public IP</th><th></th></tr></thead>
            <tbody>{vps.map((row) => (
              <tr key={row.node.id}>
                <td>{row.node.name}</td><td className="mono">{row.owner_email}</td>
                <td><span className="badge">{row.node.status}</span></td>
                <td>{row.agent_online ? "connected" : "offline"}</td>
                <td className="mono">{row.node.agent_version || "—"}{row.node.agent_update_available ? ` → ${row.node.latest_agent_version}` : ""}</td>
                <td>{row.app_count}</td><td className="mono">{row.node.public_ip || "—"}</td>
              </tr>))}
            </tbody></table></div>)}
      </section>
      <section className="card" style={{ marginTop: "1.25rem" }}><h2>Apps</h2>
        {apps.length === 0 ? <p className="muted">No apps yet.</p> : (
          <div className="table-wrap"><table>
            <thead><tr><th>Name</th><th>Template</th><th>Owner</th><th>VPS</th><th>Status</th></tr></thead>
            <tbody>{apps.map((a) => (
              <tr key={a.id}><td>{a.name}</td><td>{a.template_slug}</td>
                <td className="mono">{a.owner_email}</td><td>{a.vps_name}</td>
                <td><span className="badge">{a.status}</span></td></tr>))}
            </tbody></table></div>)}
      </section>
    </>
  );
}
