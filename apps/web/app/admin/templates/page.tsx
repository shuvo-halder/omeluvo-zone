"use client";
import { useCallback, useEffect, useState } from "react";
import { ApiError, adminTemplates, adminToggleTemplate } from "@/lib/api";
import { EmptyState, SkeletonRows, useConfirm, useToast } from "@/components/ui";

export default function AdminTemplatesPage() {
  const toast = useToast();
  const confirm = useConfirm();
  const [list, setList] = useState<Array<Record<string, any>> | null>(null);
  const [q, setQ] = useState("");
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
      <div className="admin-toolbar">
        <input type="search" value={q} onChange={(e) => setQ(e.target.value)}
          placeholder="Search apps…" aria-label="Search catalog" />
        <span className="small muted admin-count">{(list ?? []).filter((t) => t.active).length} enabled</span>
      </div>
      {list === null ? <section className="card"><SkeletonRows /></section>
        : list.filter((t) => !q.trim() || `${t.name} ${t.slug} ${t.category}`.toLowerCase().includes(q.trim().toLowerCase())).length === 0
          ? <EmptyState title="No apps match" body="Try a different search." />
          : (
      <section className="card"><div className="table-wrap"><table>
        <thead><tr><th>App</th><th>Category</th><th>Image</th><th>Port</th><th>Domain</th><th>Status</th><th></th></tr></thead>
        <tbody>{list.filter((t) => !q.trim() || `${t.name} ${t.slug} ${t.category}`.toLowerCase().includes(q.trim().toLowerCase())).map((t) => (
          <tr key={t.slug}>
            <td><strong>{t.name}</strong><div className="small muted mono">{t.slug}</div></td>
            <td>{t.category}</td><td className="mono small">{t.docker_image}</td>
            <td>{t.default_port || "—"}</td><td>{t.needs_domain ? "yes" : "no"}</td>
            <td><span className={t.active ? "badge badge-online" : "badge badge-muted"}>{t.active ? "enabled" : "disabled"}</span></td>
            <td><button type="button" className={t.active ? "btn btn-danger btn-sm" : "btn btn-primary btn-sm"} onClick={async () => {
              if (t.active && !(await confirm({ title: "Disable app?", danger: true, confirmLabel: "Disable",
                message: `${t.name} will disappear from the customer app store. Existing apps keep running.` }))) return;
              try { await adminToggleTemplate(t.slug); await load(); toast(`${t.name} ${t.active ? "disabled" : "enabled"}.`); }
              catch (e) { toast(e instanceof ApiError ? e.message : "Toggle failed.", "error"); }
            }}>{t.active ? "Disable" : "Enable"}</button></td>
          </tr>))}
        </tbody></table></div></section>)}
    </>
  );
}
