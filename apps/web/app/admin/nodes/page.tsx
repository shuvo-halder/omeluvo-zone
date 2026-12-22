"use client";
import { useEffect, useState } from "react";
import { ApiError, adminApps, adminVps } from "@/lib/api";

export default function AdminVpsPage() {
  const [vps, setVps] = useState<Array<Record<string, any>>>([]);
  const [apps, setApps] = useState<Array<Record<string, any>>>([]);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    Promise.all([adminVps(), adminApps()])
      .then(([v, a]) => { setVps(v.vps); setApps(a.apps); })
      .catch((e) => setError(e instanceof ApiError ? e.message : "Could not load VPS/apps."));
  }, []);
  return (
    <>
      <div className="page-head"><h1>VPS &amp; Apps</h1><p>Every customer VPS and app across the platform.</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      <section className="card"><h2>Customer VPS</h2>
        {vps.length === 0 ? <p className="muted">No VPS connected yet.</p> : (
          <div className="table-wrap"><table>
            <thead><tr><th>Name</th><th>Owner</th><th>Status</th><th>Agent</th><th>Apps</th><th>Public IP</th></tr></thead>
            <tbody>{vps.map((row) => (
              <tr key={row.node.id}>
                <td>{row.node.name}</td><td className="mono">{row.owner_email}</td>
                <td><span className="badge">{row.node.status}</span></td>
                <td>{row.agent_online ? "connected" : "offline"}</td>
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
