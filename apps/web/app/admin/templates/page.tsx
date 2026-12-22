"use client";
import { useCallback, useEffect, useState } from "react";
import { ApiError, adminTemplates, adminToggleTemplate } from "@/lib/api";

export default function AdminTemplatesPage() {
  const [list, setList] = useState<Array<Record<string, any>>>([]);
  const [error, setError] = useState<string | null>(null);
  const load = useCallback(async () => {
    try { setList((await adminTemplates()).templates); }
    catch (e) { setError(e instanceof ApiError ? e.message : "Could not load catalog."); }
  }, []);
  useEffect(() => { void load(); }, [load]);
  return (
    <>
      <div className="page-head"><h1>Catalog</h1><p>Enable/disable one-click apps for customers.</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      <section className="card"><div className="table-wrap"><table>
        <thead><tr><th>App</th><th>Category</th><th>Image</th><th>Port</th><th>Domain</th><th>Status</th><th></th></tr></thead>
        <tbody>{list.map((t) => (
          <tr key={t.slug}>
            <td><strong>{t.name}</strong><div className="small muted mono">{t.slug}</div></td>
            <td>{t.category}</td><td className="mono small">{t.docker_image}</td>
            <td>{t.default_port || "—"}</td><td>{t.needs_domain ? "yes" : "no"}</td>
            <td><span className="badge">{t.active ? "enabled" : "disabled"}</span></td>
            <td><button type="button" className="btn btn-ghost btn-sm" onClick={async () => {
              try { await adminToggleTemplate(t.slug); await load(); }
              catch (e) { setError(e instanceof ApiError ? e.message : "Toggle failed."); }
            }}>{t.active ? "Disable" : "Enable"}</button></td>
          </tr>))}
        </tbody></table></div></section>
    </>
  );
}
