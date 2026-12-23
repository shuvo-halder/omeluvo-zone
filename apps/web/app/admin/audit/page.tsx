"use client";
import { useEffect, useMemo, useState } from "react";
import { ApiError, adminAudit, formatDateTime } from "@/lib/api";
import { EmptyState, SkeletonRows } from "@/components/ui";

const PAGE = 50;

export default function AdminAuditPage() {
  const [list, setList] = useState<Array<Record<string, any>> | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [q, setQ] = useState("");
  const [shown, setShown] = useState(PAGE);
  useEffect(() => {
    adminAudit().then((r) => setList(r.audit))
      .catch((e) => setError(e instanceof ApiError ? e.message : "Could not load audit log."));
  }, []);
  const filtered = useMemo(() => (list ?? []).filter((e) => {
    const needle = q.trim().toLowerCase();
    return !needle || `${e.actor} ${e.action} ${e.detail}`.toLowerCase().includes(needle);
  }), [list, q]);
  return (
    <>
      <div className="page-head"><h1>Audit Log</h1><p>Admin and account activity, newest first (latest 200).</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      <div className="admin-toolbar">
        <input type="search" value={q} onChange={(e) => { setQ(e.target.value); setShown(PAGE); }}
          placeholder="Search actor, action or detail…" aria-label="Search audit log" />
        <span className="small muted admin-count">{filtered.length} entries</span>
      </div>
      {list === null ? <section className="card"><SkeletonRows /></section>
        : filtered.length === 0 ? <EmptyState title="No audit entries match" body="Try a different search." />
        : (
      <section className="card">
          <div className="table-wrap"><table>
            <thead><tr><th>When</th><th>Actor</th><th>Action</th><th>Detail</th></tr></thead>
            <tbody>{filtered.slice(0, shown).map((e) => (
              <tr key={e.id}><td style={{ whiteSpace: "nowrap" }}>{formatDateTime(e.created_at)}</td>
                <td className="mono">{e.actor || "system"}</td>
                <td className="mono">{e.action}</td><td>{e.detail}</td></tr>))}
            </tbody></table></div>
          {filtered.length > shown ? (
            <p><button type="button" className="btn btn-ghost btn-sm"
              onClick={() => setShown((n) => n + PAGE)}>Show more ({filtered.length - shown} left)</button></p>
          ) : null}
      </section>)}
    </>
  );
}
