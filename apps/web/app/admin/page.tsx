"use client";
import { useEffect, useState } from "react";
import { ApiError, adminOverview, formatMoney, type AdminOverview } from "@/lib/api";

export default function AdminOverviewPage() {
  const [o, setO] = useState<AdminOverview | null>(null);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    adminOverview().then(setO).catch((e) =>
      setError(e instanceof ApiError ? e.message : "Could not load overview."));
  }, []);
  return (
    <>
      <div className="page-head"><h1>Admin Overview</h1><p>Platform KPIs, revenue and billing health.</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      {!o && !error ? <p className="muted">Loading…</p> : null}
      {o ? (
        <>
          <div className="grid grid-4">
            <section className="card"><p className="kpi-label">Users</p><p className="kpi-value">{o.users}</p>
              <p className="kpi-sub">{o.suspended_users ?? 0} suspended</p></section>
            <section className="card"><p className="kpi-label">VPS online</p>
              <p className="kpi-value">{o.vps_online ?? o.nodes_online} <span className="kpi-limit">/ {o.vps_total ?? o.nodes_total}</span></p>
              <p className="kpi-sub">Customer machines</p></section>
            <section className="card"><p className="kpi-label">Apps</p><p className="kpi-value">{o.apps ?? o.servers}</p>
              <p className="kpi-sub">Across all VPS</p></section>
            <section className="card"><p className="kpi-label">Open tickets</p><p className="kpi-value">{o.open_tickets ?? 0}</p>
              <p className="kpi-sub">Support queue</p></section>
            <section className="card"><p className="kpi-label">MRR (BDT)</p>
              <p className="kpi-value">{formatMoney(o.mrr_minor?.BDT ?? 0, "BDT")}</p>
              <p className="kpi-sub">{o.active_subscriptions ?? 0} active paid subscriptions</p></section>
            <section className="card"><p className="kpi-label">MRR (USD)</p>
              <p className="kpi-value">{formatMoney(o.mrr_minor?.USD ?? 0, "USD")}</p>
              <p className="kpi-sub">Draft prices</p></section>
            <section className="card"><p className="kpi-label">Open invoices</p><p className="kpi-value">{o.open_invoices ?? 0}</p>
              <p className="kpi-sub">{formatMoney(o.open_invoice_amount_minor?.BDT ?? 0, "BDT")} + {formatMoney(o.open_invoice_amount_minor?.USD ?? 0, "USD")} outstanding</p></section>
          </div>
          <section className="card" style={{ marginTop: "1.25rem" }}>
            <h2>Payment gateways</h2>
            <div className="table-wrap"><table>
              <thead><tr><th>Gateway</th><th>Currency</th><th>Status</th></tr></thead>
              <tbody>
                {(o.gateways ?? []).map((g) => (
                  <tr key={g.name}><td>{g.name}</td><td>{g.currency || "BDT/USD"}</td>
                    <td><span className="badge">{g.configured ? "configured" : "not configured"}</span></td></tr>
                ))}
              </tbody>
            </table></div>
          </section>
        </>
      ) : null}
    </>
  );
}
