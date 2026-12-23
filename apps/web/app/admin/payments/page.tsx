"use client";
import { useCallback, useEffect, useState } from "react";
import {
  ApiError, adminInvoices, adminMarkPaid, adminPayments, adminRefundRecord,
  adminVoidInvoice, formatDateTime, formatMoney, type Invoice, type Payment,
} from "@/lib/api";

export default function AdminPaymentsPage() {
  const [invoices, setInvoices] = useState<Invoice[]>([]);
  const [payments, setPayments] = useState<Payment[]>([]);
  const [error, setError] = useState<string | null>(null);
  const load = useCallback(async () => {
    try {
      setInvoices((await adminInvoices()).invoices);
      setPayments((await adminPayments()).payments);
    } catch (e) { setError(e instanceof ApiError ? e.message : "Could not load payments."); }
  }, []);
  useEffect(() => { void load(); }, [load]);
  async function act(fn: () => Promise<unknown>) {
    try { await fn(); await load(); }
    catch (e) { setError(e instanceof ApiError ? e.message : "Action failed."); }
  }
  return (
    <>
      <div className="page-head"><h1>Payments</h1>
        <p>Invoices and payments. Mark-paid confirms a manual payment. Refund calls the gateway refund API where supported (Stripe/bKash/Lemon Squeezy/Paddle); other gateways are recorded as manual-only and you must move the money outside the panel.</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      <section className="card"><h2>Invoices</h2>
        {invoices.length === 0 ? <p className="muted">No invoices yet.</p> : (
          <div className="table-wrap"><table>
            <thead><tr><th>Number</th><th>Customer</th><th>Plan</th><th>Amount</th><th>Status</th><th>Due</th><th>Actions</th></tr></thead>
            <tbody>{invoices.map((inv) => (
              <tr key={inv.id}>
                <td className="mono">{inv.number}</td><td className="mono">{inv.owner_email}</td>
                <td>{inv.plan_slug}</td><td>{formatMoney(inv.amount_minor, inv.currency)}</td>
                <td><span className="badge">{inv.status}</span></td><td>{formatDateTime(inv.due_at)}</td>
                <td style={{ whiteSpace: "nowrap" }}>
                  {inv.status === "open" || inv.status === "overdue" ? (
                    <>
                      <button type="button" className="btn btn-primary btn-sm" onClick={() => {
                        const ref = window.prompt("Payment reference:", "") ?? "";
                        void act(() => adminMarkPaid(inv.id, ref));
                      }}>Mark paid</button>{" "}
                      <button type="button" className="btn btn-ghost btn-sm"
                        onClick={() => void act(() => adminVoidInvoice(inv.id))}>Void</button>
                    </>
                  ) : null}
                </td>
              </tr>))}
            </tbody></table></div>)}
      </section>
      <section className="card" style={{ marginTop: "1.25rem" }}><h2>Payments</h2>
        {payments.length === 0 ? <p className="muted">No payments yet.</p> : (
          <div className="table-wrap"><table>
            <thead><tr><th>Invoice</th><th>Customer</th><th>Gateway</th><th>Amount</th><th>Status</th><th>Date</th><th></th></tr></thead>
            <tbody>{payments.map((p) => (
              <tr key={p.id}>
                <td className="mono">{p.invoice_number}</td><td className="mono">{p.owner_email}</td>
                <td>{p.gateway}</td><td>{formatMoney(p.amount_minor, p.currency)}</td>
                <td><span className="badge">{p.status}</span></td><td>{formatDateTime(p.created_at)}</td>
                <td>{p.refund_status ? <span className="badge badge-muted">{p.refund_status}</span> : null}{" "}
                {p.status === "paid" || p.status === "partially_refunded" ? (
                  <button type="button" className="btn btn-ghost btn-sm" onClick={() => {
                    const note = window.prompt(`Refund note (gateway refund via ${p.gateway} where supported, otherwise manual record):`, "") ?? "";
                    void act(async () => {
                      const res = await adminRefundRecord(p.id, note);
                      if (res.warning) window.alert(res.warning);
                    });
                  }}>Refund</button>) : null}</td>
              </tr>))}
            </tbody></table></div>)}
      </section>
    </>
  );
}
