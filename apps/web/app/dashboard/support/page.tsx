"use client";

import { useCallback, useEffect, useState } from "react";
import {
  ApiError, closeTicket, createTicket, formatDateTime, replyTicket,
  ticketDetail, tickets, type Ticket,
} from "@/lib/api";

export default function SupportPage() {
  const [list, setList] = useState<Ticket[]>([]);
  const [selected, setSelected] = useState<Ticket | null>(null);
  const [subject, setSubject] = useState("");
  const [body, setBody] = useState("");
  const [reply, setReply] = useState("");
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async () => {
    try { setList((await tickets()).tickets); }
    catch (err) { setError(err instanceof ApiError ? err.message : "Could not load tickets."); }
  }, []);
  useEffect(() => { void load(); }, [load]);

  async function open(id: string) {
    try { setSelected((await ticketDetail(id)).ticket); }
    catch (err) { setError(err instanceof ApiError ? err.message : "Could not open ticket."); }
  }

  return (
    <>
      <div className="page-head"><h1>Support</h1><p>Open a ticket — Bangla or English, both fine.</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      <section className="card">
        <h2>New ticket</h2>
        <form onSubmit={async (e) => {
          e.preventDefault();
          try {
            const created = await createTicket(subject, body);
            setSubject(""); setBody(""); setSelected(created.ticket); await load();
          } catch (err) { setError(err instanceof ApiError ? err.message : "Could not create ticket."); }
        }}>
          <p><input value={subject} onChange={(e) => setSubject(e.target.value)} placeholder="Subject" required style={{ width: "100%" }} /></p>
          <p><textarea value={body} onChange={(e) => setBody(e.target.value)} placeholder="Describe the problem…" required rows={4} style={{ width: "100%" }} /></p>
          <button type="submit" className="btn btn-primary btn-sm">Open ticket</button>
        </form>
      </section>
      <section className="card" style={{ marginTop: "1.25rem" }}>
        <h2>Your tickets</h2>
        {list.length === 0 ? <p className="muted">No tickets yet.</p> : (
          <div className="table-wrap"><table>
            <thead><tr><th>Subject</th><th>Status</th><th>Updated</th><th></th></tr></thead>
            <tbody>
              {list.map((t) => (
                <tr key={t.id}>
                  <td>{t.subject}</td>
                  <td><span className="badge">{t.status}</span></td>
                  <td>{formatDateTime(t.updated_at)}</td>
                  <td><button type="button" className="btn btn-ghost btn-sm" onClick={() => void open(t.id)}>Open</button></td>
                </tr>
              ))}
            </tbody>
          </table></div>
        )}
      </section>
      {selected ? (
        <section className="card" style={{ marginTop: "1.25rem" }}>
          <h2>{selected.subject} <span className="badge">{selected.status}</span></h2>
          {(selected.replies ?? []).map((rep) => (
            <div key={rep.id} className="card" style={{ marginBottom: "0.5rem" }}>
              <p className="small muted">{rep.is_admin ? "Support" : rep.author} · {formatDateTime(rep.created_at)}</p>
              <p style={{ whiteSpace: "pre-wrap" }}>{rep.body}</p>
            </div>
          ))}
          {selected.status !== "closed" ? (
            <form onSubmit={async (e) => {
              e.preventDefault();
              try {
                setSelected((await replyTicket(selected.id, reply)).ticket);
                setReply(""); await load();
              } catch (err) { setError(err instanceof ApiError ? err.message : "Reply failed."); }
            }}>
              <p><textarea value={reply} onChange={(e) => setReply(e.target.value)} required rows={3} style={{ width: "100%" }} placeholder="Reply…" /></p>
              <button type="submit" className="btn btn-primary btn-sm">Send reply</button>{" "}
              <button type="button" className="btn btn-ghost btn-sm" onClick={async () => {
                setSelected((await closeTicket(selected.id)).ticket); await load();
              }}>Close ticket</button>
            </form>
          ) : null}
        </section>
      ) : null}
    </>
  );
}
