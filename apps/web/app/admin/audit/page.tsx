"use client";
import { useEffect, useState } from "react";
import { ApiError, adminAudit, formatDateTime } from "@/lib/api";

export default function AdminAuditPage() {
  const [list, setList] = useState<Array<Record<string, any>>>([]);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    adminAudit().then((r) => setList(r.audit))
      .catch((e) => setError(e instanceof ApiError ? e.message : "Could not load audit log."));
  }, []);
  return (
    <>
      <div className="page-head"><h1>Audit Log</h1><p>Admin and account activity, newest first.</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      <section className="card">
        {list.length === 0 ? <p className="muted">No audit entries.</p> : (
          <div className="table-wrap"><table>
            <thead><tr><th>When</th><th>Actor</th><th>Action</th><th>Detail</th></tr></thead>
            <tbody>{list.map((e) => (
              <tr key={e.id}><td>{formatDateTime(e.created_at)}</td>
                <td className="mono">{e.actor || "system"}</td>
                <td className="mono">{e.action}</td><td>{e.detail}</td></tr>))}
            </tbody></table></div>)}
      </section>
    </>
  );
}
