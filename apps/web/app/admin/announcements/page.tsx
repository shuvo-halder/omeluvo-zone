"use client";
import { useCallback, useEffect, useState } from "react";
import {
  ApiError, adminAnnouncements, adminCreateAnnouncement,
  adminDeleteAnnouncement, adminUpdateAnnouncement, formatDateTime,
  type Announcement,
} from "@/lib/api";

export default function AdminAnnouncementsPage() {
  const [list, setList] = useState<Announcement[]>([]);
  const [title, setTitle] = useState("");
  const [body, setBody] = useState("");
  const [kind, setKind] = useState("announcement");
  const [status, setStatus] = useState("investigating");
  const [error, setError] = useState<string | null>(null);
  const load = useCallback(async () => {
    try { setList((await adminAnnouncements()).announcements); }
    catch (e) { setError(e instanceof ApiError ? e.message : "Could not load announcements."); }
  }, []);
  useEffect(() => { void load(); }, [load]);
  return (
    <>
      <div className="page-head"><h1>Announcements</h1><p>Shown in the customer panel.</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      <section className="card"><h2>New announcement</h2>
        <form onSubmit={async (e) => {
          e.preventDefault();
          try {
            await adminCreateAnnouncement({ title, body, active: true, kind, status: kind === "announcement" ? "" : status });
            setTitle(""); setBody(""); await load();
          } catch (err) { setError(err instanceof ApiError ? err.message : "Create failed."); }
        }}>
          <p><input value={title} onChange={(e) => setTitle(e.target.value)} placeholder="Title" required style={{ width: "100%" }} /></p>
          <p><textarea value={body} onChange={(e) => setBody(e.target.value)} placeholder="Body" rows={3} style={{ width: "100%" }} /></p>
          <p style={{ display: "flex", gap: "0.75rem", flexWrap: "wrap" }}>
            <label>Kind{" "}
              <select value={kind} onChange={(e) => setKind(e.target.value)}>
                <option value="announcement">Announcement</option>
                <option value="incident">Incident (status page)</option>
                <option value="maintenance">Maintenance (status page)</option>
              </select>
            </label>
            {kind !== "announcement" ? (
              <label>Status{" "}
                <select value={status} onChange={(e) => setStatus(e.target.value)}>
                  <option value="investigating">Investigating</option>
                  <option value="identified">Identified</option>
                  <option value="monitoring">Monitoring</option>
                  <option value="resolved">Resolved</option>
                </select>
              </label>
            ) : null}
          </p>
          <button type="submit" className="btn btn-primary btn-sm">Publish</button>
        </form>
      </section>
      <section className="card" style={{ marginTop: "1.25rem" }}>
        {list.length === 0 ? <p className="muted">No announcements.</p> : (
          <div className="table-wrap"><table>
            <thead><tr><th>Title</th><th>Body</th><th>Kind</th><th>Active</th><th>Created</th><th>Actions</th></tr></thead>
            <tbody>{list.map((a) => (
              <tr key={a.id}><td>{a.title}</td><td>{a.body}</td>
                <td><span className="badge">{a.kind ?? "announcement"}{a.status ? ` · ${a.status}` : ""}</span></td>
                <td><span className="badge">{a.active ? "yes" : "no"}</span></td>
                <td>{formatDateTime(a.created_at)}</td>
                <td style={{ whiteSpace: "nowrap" }}>
                  {(a.kind === "incident" || a.kind === "maintenance") ? (
                    <select aria-label="Incident status" value={a.status ?? "investigating"} onChange={async (e) => {
                      await adminUpdateAnnouncement(a.id, { title: a.title, body: a.body, status: e.target.value });
                      await load();
                    }}>
                      <option value="investigating">Investigating</option>
                      <option value="identified">Identified</option>
                      <option value="monitoring">Monitoring</option>
                      <option value="resolved">Resolved</option>
                    </select>
                  ) : null}{" "}
                  <button type="button" className="btn btn-ghost btn-sm" onClick={async () => {
                    await adminUpdateAnnouncement(a.id, { title: a.title, body: a.body, active: !a.active });
                    await load();
                  }}>{a.active ? "Deactivate" : "Activate"}</button>{" "}
                  <button type="button" className="btn btn-danger btn-sm" onClick={async () => {
                    await adminDeleteAnnouncement(a.id); await load();
                  }}>Delete</button>
                </td></tr>))}
            </tbody></table></div>)}
      </section>
    </>
  );
}
