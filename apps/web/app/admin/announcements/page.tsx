"use client";
import { useCallback, useEffect, useState } from "react";
import {
  ApiError, adminAnnouncements, adminCreateAnnouncement,
  adminDeleteAnnouncement, adminUpdateAnnouncement, formatDateTime,
  type Announcement,
} from "@/lib/api";
import { EmptyState, SkeletonRows, useConfirm, useToast } from "@/components/ui";

export default function AdminAnnouncementsPage() {
  const toast = useToast();
  const confirm = useConfirm();
  const [list, setList] = useState<Announcement[] | null>(null);
  const [title, setTitle] = useState("");
  const [body, setBody] = useState("");
  const [kind, setKind] = useState("announcement");
  const [status, setStatus] = useState("investigating");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [editing, setEditing] = useState<Announcement | null>(null);
  const [editTitle, setEditTitle] = useState("");
  const [editBody, setEditBody] = useState("");
  const [editKind, setEditKind] = useState("announcement");
  const [editStatus, setEditStatus] = useState("investigating");
  const [editActive, setEditActive] = useState(true);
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
          if (busy) return; setBusy(true);
          try {
            await adminCreateAnnouncement({ title, body, active: true, kind, status: kind === "announcement" ? "" : status });
            setTitle(""); setBody(""); await load(); toast("Announcement published.");
          } catch (err) { setError(err instanceof ApiError ? err.message : "Create failed."); }
          finally { setBusy(false); }
        }}>
          <p><input value={title} onChange={(e) => setTitle(e.target.value)} placeholder="Title" required style={{ width: "100%" }} /></p>
          <p><textarea value={body} onChange={(e) => setBody(e.target.value)} placeholder="Body" required rows={3} style={{ width: "100%" }} /></p>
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
          <button type="submit" disabled={busy} className="btn btn-primary btn-sm">Publish</button>
        </form>
        {title || body ? (
          <div style={{ marginTop: "1rem" }}>
            <p className="small muted">Preview (customer panel / status page)</p>
            <div className="alert alert-info" role="note">
              <strong>{title || "Title"}</strong>{body ? <> — {body}</> : null}
              {kind !== "announcement" ? <> <span className="badge badge-pending">{kind} · {status}</span></> : null}
            </div>
          </div>
        ) : null}
      </section>
      {editing ? (
        <section className="card" style={{ marginTop: "1.25rem" }}>
          <h2>Edit announcement</h2>
          <form onSubmit={async (e) => {
            e.preventDefault();
            if (busy) return; setBusy(true);
            try {
              await adminUpdateAnnouncement(editing.id, {
                title: editTitle, body: editBody, kind: editKind,
                status: editKind === "announcement" ? "" : editStatus, active: editActive,
              });
              setEditing(null); await load(); toast("Announcement updated.");
            } catch (err) { setError(err instanceof ApiError ? err.message : "Update failed."); }
            finally { setBusy(false); }
          }}>
            <p><input value={editTitle} onChange={(e) => setEditTitle(e.target.value)} placeholder="Title" required style={{ width: "100%" }} /></p>
            <p><textarea value={editBody} onChange={(e) => setEditBody(e.target.value)} placeholder="Body" required rows={3} style={{ width: "100%" }} /></p>
            <p style={{ display: "flex", gap: "0.75rem", flexWrap: "wrap", alignItems: "center" }}>
              <label>Kind{" "}
                <select value={editKind} onChange={(e) => setEditKind(e.target.value)}>
                  <option value="announcement">Announcement</option>
                  <option value="incident">Incident (status page)</option>
                  <option value="maintenance">Maintenance (status page)</option>
                </select>
              </label>
              {editKind !== "announcement" ? (
                <label>Status{" "}
                  <select value={editStatus} onChange={(e) => setEditStatus(e.target.value)}>
                    <option value="investigating">Investigating</option>
                    <option value="identified">Identified</option>
                    <option value="monitoring">Monitoring</option>
                    <option value="resolved">Resolved</option>
                  </select>
                </label>
              ) : null}
              <label>
                <input type="checkbox" checked={editActive} onChange={(e) => setEditActive(e.target.checked)} /> Active
              </label>
            </p>
            <button type="submit" disabled={busy} className="btn btn-primary btn-sm">Save changes</button>{" "}
            <button type="button" className="btn btn-ghost btn-sm" onClick={() => setEditing(null)}>Cancel</button>
          </form>
        </section>
      ) : null}
      <section className="card" style={{ marginTop: "1.25rem" }}>
        {list === null ? <SkeletonRows />
          : list.length === 0 ? <EmptyState title="No announcements" body="Publish one above; incidents also appear on the public status page." />
          : (
          <div className="table-wrap"><table>
            <thead><tr><th>Title</th><th>Body</th><th>Kind</th><th>Active</th><th>Created</th><th>Actions</th></tr></thead>
            <tbody>{list.map((a) => (
              <tr key={a.id}><td>{a.title}</td><td>{a.body}</td>
                <td><span className="badge">{a.kind ?? "announcement"}{a.status ? ` · ${a.status}` : ""}</span></td>
                <td><span className={a.active ? "badge badge-online" : "badge badge-muted"}>{a.active ? "yes" : "no"}</span></td>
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
                  <button type="button" className="btn btn-ghost btn-sm" onClick={() => {
                    setEditing(a); setEditTitle(a.title); setEditBody(a.body);
                    setEditKind(a.kind ?? "announcement"); setEditStatus(a.status ?? "investigating");
                    setEditActive(a.active);
                  }}>Edit</button>{" "}
                  <button type="button" className="btn btn-ghost btn-sm" onClick={async () => {
                    await adminUpdateAnnouncement(a.id, { title: a.title, body: a.body, active: !a.active });
                    await load();
                  }}>{a.active ? "Deactivate" : "Activate"}</button>{" "}
                  <button type="button" className="btn btn-danger btn-sm" onClick={async () => {
                    if (!(await confirm({ title: "Delete announcement?", danger: true, confirmLabel: "Delete",
                      message: `"${a.title}" will be removed permanently.` }))) return;
                    try { await adminDeleteAnnouncement(a.id); await load(); toast("Announcement deleted."); }
                    catch (e) { toast(e instanceof ApiError ? e.message : "Delete failed.", "error"); }
                  }}>Delete</button>
                </td></tr>))}
            </tbody></table></div>)}
      </section>
    </>
  );
}
