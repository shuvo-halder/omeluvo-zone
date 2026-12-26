"use client";

import { useT } from "@/lib/i18n";
import { SkeletonRows, StatusBadge, useToast } from "@/components/ui";

import { useCallback, useEffect, useState } from "react";
import {
  ApiError, closeTicket, createTicket, formatDateTime, replyTicket,
  ticketDetail, tickets, type Ticket,
} from "@/lib/api";

export default function SupportPage() {
  const { t } = useT();
  const [list, setList] = useState<Ticket[]>([]);
  const [selected, setSelected] = useState<Ticket | null>(null);
  const [subject, setSubject] = useState("");
  const [body, setBody] = useState("");
  const [reply, setReply] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [statusFilter, setStatusFilter] = useState<"all" | "open" | "closed">("all");
  const toast = useToast();

  const load = useCallback(async () => {
    try { setList((await tickets()).tickets); }
    catch (err) { setError(err instanceof ApiError ? err.message : "Could not load tickets."); }
    finally { setLoading(false); }
  }, []);
  useEffect(() => { void load(); }, [load]);

  async function open(id: string) {
    try { setSelected((await ticketDetail(id)).ticket); }
    catch (err) { setError(err instanceof ApiError ? err.message : "Could not open ticket."); }
  }

  return (
    <>
      <div className="page-head"><h1>{t("support.title")}</h1><p>{t("support.subtitle")}</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      <section className="card">
        <h2>{t("support.newTicket")}</h2>
        <form onSubmit={async (e) => {
          e.preventDefault();
          if (busy) return; setBusy(true);
          try {
            const created = await createTicket(subject, body);
            setSubject(""); setBody(""); setSelected(created.ticket); toast("Ticket opened."); await load();
          } catch (err) { setError(err instanceof ApiError ? err.message : "Could not create ticket."); }
          finally { setBusy(false); }
        }}>
          <p><input value={subject} onChange={(e) => setSubject(e.target.value)} placeholder={t("support.subject")} required className="input" /></p>
          <p><textarea value={body} onChange={(e) => setBody(e.target.value)} placeholder={t("support.describe")} required rows={4} className="input" /></p>
          <button type="submit" disabled={busy} className="btn btn-primary btn-sm">{t("support.openTicket")}</button>
        </form>
      </section>
      <section className="card" style={{ marginTop: "1.25rem" }}>
        <h2>{t("support.yourTickets")}</h2>
        <div className="filter-row" role="group" aria-label="Ticket status filter">
          {(["all", "open", "closed"] as const).map((f) => (
            <button key={f} type="button" className="btn btn-ghost btn-sm"
              aria-pressed={statusFilter === f} onClick={() => setStatusFilter(f)}>
              {f === "all" ? t("support.filterAll") : f === "open" ? t("support.filterOpen") : t("support.filterClosed")}
            </button>
          ))}
        </div>
        {loading ? <SkeletonRows count={3} /> : list.length === 0 ? <p className="muted">{t("support.noTickets")}</p> : (
          <div className="table-wrap"><table>
            <thead><tr><th>{t("support.subject")}</th><th>{t("support.status")}</th><th>{t("support.updated")}</th><th></th></tr></thead>
            <tbody>
              {list.filter((ticket) => statusFilter === "all" || (statusFilter === "closed" ? ticket.status === "closed" : ticket.status !== "closed")).map((ticket) => (
                <tr key={ticket.id}>
                  <td>{ticket.subject}</td>
                  <td><StatusBadge status={ticket.status} /></td>
                  <td>{formatDateTime(ticket.updated_at)}</td>
                  <td><button type="button" className="btn btn-ghost btn-sm" onClick={() => void open(ticket.id)}>{t("support.open")}</button></td>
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
              if (busy) return; setBusy(true);
              try {
                setSelected((await replyTicket(selected.id, reply)).ticket);
                setReply(""); await load();
              } catch (err) { setError(err instanceof ApiError ? err.message : "Reply failed."); }
              finally { setBusy(false); }
            }}>
              <p><textarea value={reply} onChange={(e) => setReply(e.target.value)} required rows={3} className="input" placeholder={t("support.reply")} /></p>
              <button type="submit" disabled={busy} className="btn btn-primary btn-sm">{t("support.sendReply")}</button>{" "}
              <button type="button" className="btn btn-ghost btn-sm" onClick={async () => {
                setSelected((await closeTicket(selected.id)).ticket); await load();
              }}>{t("support.closeTicket")}</button>
            </form>
          ) : null}
        </section>
      ) : null}
    </>
  );
}
