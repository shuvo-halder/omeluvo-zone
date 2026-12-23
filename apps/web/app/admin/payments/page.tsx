"use client";
import { useCallback, useEffect, useMemo, useState } from "react";
import {
  ApiError, adminInvoices, adminMarkPaid, adminPayments, adminRefundRecord,
  adminVoidInvoice, adminWebhooks, formatDateTime, formatMoney,
  type Invoice, type Payment,
} from "@/lib/api";
import { EmptyState, SkeletonRows, StatusBadge, useConfirm, useToast } from "@/components/ui";

export default function AdminPaymentsPage() {
  const toast = useToast();
  const confirm = useConfirm();
  const [invoices, setInvoices] = useState<Invoice[] | null>(null);
  const [payments, setPayments] = useState<Payment[]>([]);
  const [webhooks, setWebhooks] = useState<Array<Record<string, any>>>([]);
  const [error, setError] = useState<string | null>(null);
  const [q, setQ] = useState("");
  const [statusFilter, setStatusFilter] = useState("all");
  const [refDraft, setRefDraft] = useState<Record<string, string>>({});
  const [noteDraft, setNoteDraft] = useState<Record<string, string>>({});
  const load = useCallback(async () => {
    try {
      setInvoices((await adminInvoices()).invoices);
      setPayments((await adminPayments()).payments);
      setWebhooks((await adminWebhooks()).webhooks);
    } catch (e) { setError(e instanceof ApiError ? e.message : "Could not load payments."); }
  }, []);
  useEffect(() => { void load(); }, [load]);
  async function act(fn: () => Promise<unknown>, ok: string) {
    try { await fn(); await load(); toast(ok); }
    catch (e) { toast(e instanceof ApiError ? e.message : "Action failed.", "error"); }
  }
  const needle = q.trim().toLowerCase();
  const shownInvoices = useMemo(() => (invoices ?? []).filter((inv) => {
    if (needle && !`${inv.number} ${inv.owner_email} ${inv.plan_slug}`.toLowerCase().includes(needle)) return false;
    if (statusFilter === "open" && inv.status !== "open" && inv.status !== "overdue") return false;
    if (statusFilter === "paid" && inv.status !== "paid") return false;
    return true;
  }), [invoices, needle, statusFilter]);
  const shownPayments = useMemo(() => payments.filter((p) => {
    if (needle && !`${p.invoice_number} ${p.owner_email} ${p.gateway}`.toLowerCase().includes(needle)) return false;
    if (statusFilter === "failed" && p.status !== "failed") return false;
    if (statusFilter === "paid" && p.status !== "paid" && p.status !== "partially_refunded") return false;
    return true;
  }), [payments, needle, statusFilter]);

  return (
    <>
      <div className="page-head"><h1>Payments</h1>
        <p>Invoices and payments. Mark-paid confirms a manual payment. Refund calls the gateway refund API where supported (Stripe/bKash/Lemon Squeezy/Paddle); other gateways are recorded as manual-only and you must move the money outside the panel.</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      <div className="admin-toolbar">
        <input type="search" value={q} onChange={(e) => setQ(e.target.value)}
          placeholder="Search invoice, customer, gateway…" aria-label="Search payments" />
        <select value={statusFilter} onChange={(e) => setStatusFilter(e.target.value)} aria-label="Status filter">
          <option value="all">All statuses</option>
          <option value="open">Open / overdue invoices</option>
          <option value="paid">Paid</option>
          <option value="failed">Failed payments</option>
        </select>
        <span className="small muted admin-count">{shownInvoices.length} invoices · {shownPayments.length} payments</span>
      </div>
      <section className="card"><h2>Invoices</h2>
        {invoices === null ? <SkeletonRows />
          : shownInvoices.length === 0 ? <EmptyState title="No invoices match" body="Invoices appear when a customer starts a paid plan." />
          : (
          <div className="table-wrap"><table>
            <thead><tr><th>Number</th><th>Customer</th><th>Plan</th><th>Amount</th><th>Status</th><th>Due</th><th>Actions</th></tr></thead>
            <tbody>{shownInvoices.map((inv) => (
              <tr key={inv.id}>
                <td className="mono">{inv.number}</td><td className="mono">{inv.owner_email}</td>
                <td>{inv.plan_slug}</td><td>{formatMoney(inv.amount_minor, inv.currency)}</td>
                <td><StatusBadge status={inv.status} /></td><td>{formatDateTime(inv.due_at)}</td>
                <td>
                  {inv.status === "open" || inv.status === "overdue" ? (
                    <span style={{ display: "flex", gap: ".4rem", flexWrap: "wrap" }}>
                      <input value={refDraft[inv.id] ?? ""} placeholder="Payment reference"
                        aria-label={`Payment reference for ${inv.number}`} style={{ width: 150 }}
                        onChange={(e) => setRefDraft((d) => ({ ...d, [inv.id]: e.target.value }))} />
                      <button type="button" className="btn btn-primary btn-sm" onClick={async () => {
                        if (!(await confirm({ title: "Mark invoice paid?",
                          message: `${inv.number} — ${formatMoney(inv.amount_minor, inv.currency)} from ${inv.owner_email}. This activates the plan.`,
                          confirmLabel: "Mark paid" }))) return;
                        await act(() => adminMarkPaid(inv.id, refDraft[inv.id] ?? ""), `Invoice ${inv.number} marked paid.`);
                      }}>Mark paid</button>
                      <button type="button" className="btn btn-danger btn-sm" onClick={async () => {
                        if (!(await confirm({ title: "Void invoice?", danger: true, confirmLabel: "Void",
                          message: `${inv.number} will be cancelled and cannot be paid.` }))) return;
                        await act(() => adminVoidInvoice(inv.id), `Invoice ${inv.number} voided.`);
                      }}>Void</button>
                    </span>
                  ) : null}
                </td>
              </tr>))}
            </tbody></table></div>)}
      </section>
      <section className="card" style={{ marginTop: "1.25rem" }}><h2>Payments</h2>
        {invoices === null ? <SkeletonRows />
          : shownPayments.length === 0 ? <EmptyState title="No payments match" body="Gateway and manual payments will appear here." />
          : (
          <div className="table-wrap"><table>
            <thead><tr><th>Invoice</th><th>Customer</th><th>Gateway</th><th>Amount</th><th>Status</th><th>Date</th><th></th></tr></thead>
            <tbody>{shownPayments.map((p) => (
              <tr key={p.id}>
                <td className="mono">{p.invoice_number}</td><td className="mono">{p.owner_email}</td>
                <td>{p.gateway}</td><td>{formatMoney(p.amount_minor, p.currency)}</td>
                <td><StatusBadge status={p.status} />
                  {p.refund_status ? <> <span className="badge badge-muted">{p.refund_status}</span></> : null}
                  {(p as any).dispute_status ? <> <span className="badge badge-error">{(p as any).dispute_status}</span></> : null}</td>
                <td>{formatDateTime(p.created_at)}</td>
                <td>{p.status === "paid" || p.status === "partially_refunded" ? (
                  <span style={{ display: "flex", gap: ".4rem", flexWrap: "wrap" }}>
                    <input value={noteDraft[p.id] ?? ""} placeholder="Refund note" style={{ width: 130 }}
                      aria-label="Refund note"
                      onChange={(e) => setNoteDraft((d) => ({ ...d, [p.id]: e.target.value }))} />
                    <button type="button" className="btn btn-danger btn-sm" onClick={async () => {
                      if (!(await confirm({ title: "Refund payment?", danger: true, confirmLabel: "Refund",
                        message: `${formatMoney(p.amount_minor, p.currency)} via ${p.gateway} to ${p.owner_email}. Gateway refund where supported, otherwise a manual record.` }))) return;
                      try {
                        const res = await adminRefundRecord(p.id, noteDraft[p.id] ?? "");
                        await load();
                        if (res.warning) toast(res.warning, "info");
                        else toast("Refund recorded.");
                      } catch (e) { toast(e instanceof ApiError ? e.message : "Refund failed.", "error"); }
                    }}>Refund</button>
                  </span>) : null}</td>
              </tr>))}
            </tbody></table></div>)}
      </section>
      <section className="card" style={{ marginTop: "1.25rem" }}><h2>Gateway webhook events</h2>
        <p className="small muted">Latest inbound gateway events the panel processed (replay-protected).</p>
        {webhooks.length === 0 ? <EmptyState title="No webhook events yet" body="Stripe/bKash/Nagad/Paddle/Lemon Squeezy events will be logged here." /> : (
          <div className="table-wrap"><table>
            <thead><tr><th>When</th><th>Gateway</th><th>Event</th><th>Event ID</th></tr></thead>
            <tbody>{webhooks.slice(0, 50).map((e) => (
              <tr key={e.id}><td>{formatDateTime(e.created_at)}</td><td>{e.gateway}</td>
                <td className="mono">{e.event_type}</td><td className="mono small">{e.event_id}</td></tr>
            ))}</tbody></table></div>)}
      </section>
    </>
  );
}
