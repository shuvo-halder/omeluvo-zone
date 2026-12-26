"use client";
import { useCallback, useEffect, useMemo, useState } from "react";
import {
  ApiError, adminCloseTicket, adminReplyTicket, adminTickets,
  formatDateTime, ticketDetail, type Ticket,
} from "@/lib/api";
import { EmptyState, SkeletonRows, StatusBadge, useConfirm, useToast } from "@/components/ui";

export default function AdminTicketsPage() {
  const toast = useToast();
  const confirm = useConfirm();
  const [list, setList] = useState<Ticket[] | null>(null);
  const [selected, setSelected] = useState<Ticket | null>(null);
  const [reply, setReply] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [q, setQ] = useState("");
  const [filter, setFilter] = useState("open");
  const load = useCallback(async () => {
    try { setList((await adminTickets()).tickets); }
    catch (e) { setError(e instanceof ApiError ? e.message : "Could not load tickets."); }
  }, []);
  useEffect(() => { void load(); }, [load]);
  const shown = useMemo(() => (list ?? []).filter((t) => {
    const needle = q.trim().toLowerCase();
    if (needle && !`${t.subject} ${t.owner_email ?? ""}`.toLowerCase().includes(needle)) return false;
    if (filter === "open" && t.status === "closed") return false;
    if (filter === "closed" && t.status !== "closed") return false;
    return true;
  }), [list, q, filter]);
  return (
    <>
      <div className="page-head"><h1>Support Tickets</h1><p>Reply and close customer tickets.</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      <div className="admin-toolbar">
        <input type="search" value={q} onChange={(e) => setQ(e.target.value)}
          placeholder="Search subject or customer…" aria-label="Search tickets" />
        <select value={filter} onChange={(e) => setFilter(e.target.value)} aria-label="Ticket filter">
          <option value="open">Open</option><option value="closed">Closed</option><option value="all">All</option>
        </select>
        <span className="small muted admin-count">{shown.length} tickets</span>
      </div>
      {list === null ? <section className="card"><SkeletonRows /></section>
        : shown.length === 0 ? <EmptyState title="No tickets" body="Customer support tickets will appear here." />
        : (
      <section className="card">
          <div className="table-wrap"><table>
            <thead><tr><th>Subject</th><th>Customer</th><th>Status</th><th>Updated</th><th></th></tr></thead>
            <tbody>{shown.map((t) => (
              <tr key={t.id}><td>{t.subject}</td><td className="mono">{t.owner_email}</td>
                <td><StatusBadge status={t.status} /></td><td>{formatDateTime(t.updated_at)}</td>
                <td><button type="button" className="btn btn-ghost btn-sm" onClick={async () => {
                  try { setSelected((await ticketDetail(t.id)).ticket); }
                  catch (e) { toast(e instanceof ApiError ? e.message : "Could not open ticket.", "error"); }
                }}>Open</button></td></tr>))}
            </tbody></table></div>
      </section>)}
      {selected ? (
        <section className="card" style={{ marginTop: "1.25rem" }}>
          <h2>{selected.subject} <StatusBadge status={selected.status} /></h2>
          <p className="small muted mono">{selected.owner_email}</p>
          {(selected.replies ?? []).map((rep) => (
            <div key={rep.id} className="card" style={{ marginBottom: "0.5rem" }}>
              <p className="small muted">{rep.is_admin ? "Support (you)" : rep.author} · {formatDateTime(rep.created_at)}</p>
              <p style={{ whiteSpace: "pre-wrap" }}>{rep.body}</p>
            </div>
          ))}
          {selected.status !== "closed" ? (
            <form onSubmit={async (e) => {
              e.preventDefault();
              if (busy) return; setBusy(true);
              try {
                setSelected((await adminReplyTicket(selected.id, reply)).ticket);
                setReply(""); await load(); toast("Reply sent.");
              } catch (err) { toast(err instanceof ApiError ? err.message : "Reply failed.", "error"); }
              finally { setBusy(false); }
            }}>
              <p><textarea value={reply} onChange={(e) => setReply(e.target.value)} required rows={3}
                style={{ width: "100%" }} placeholder="Write a reply…" aria-label="Reply" /></p>
              <button type="submit" disabled={busy} className="btn btn-primary btn-sm">Send reply</button>{" "}
              <button type="button" className="btn btn-danger btn-sm" onClick={async () => {
                if (!(await confirm({ title: "Close ticket?", danger: true, confirmLabel: "Close ticket",
                  message: `"${selected.subject}" will be marked closed.` }))) return;
                try {
                  setSelected((await adminCloseTicket(selected.id)).ticket); await load();
                  toast("Ticket closed.");
                } catch (err) { toast(err instanceof ApiError ? err.message : "Close failed.", "error"); }
              }}>Close ticket</button>
            </form>
          ) : null}
        </section>
      ) : null}
    </>
  );
}
