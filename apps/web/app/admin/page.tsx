"use client";
import { useEffect, useState } from "react";
import Link from "next/link";
import { ApiError, adminOverview, formatMoney, type AdminOverview } from "@/lib/api";
import { SkeletonCards } from "@/components/ui";

export default function AdminOverviewPage() {
  const [o, setO] = useState<AdminOverview | null>(null);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    adminOverview().then(setO).catch((e) =>
      setError(e instanceof ApiError ? e.message : "Could not load overview."));
  }, []);
  const daily = o?.revenue_daily_30d ?? [];
  const maxDay = Math.max(1, ...daily.map((d) => Math.max(d.BDT, d.USD * 120)));
  const plans = Object.entries(o?.plan_distribution ?? {}).sort((a, b) => b[1] - a[1]);
  return (
    <>
      <div className="page-head"><h1>Admin Overview</h1><p>Platform KPIs, revenue and billing health.</p></div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      {!o && !error ? <SkeletonCards count={4} /> : null}
      {o ? (
        <>
          <div className="grid grid-4">
            <section className="card"><p className="kpi-label">Users</p><p className="kpi-value">{o.users}</p>
              <p className="kpi-sub">{o.suspended_users ?? 0} suspended</p></section>
            <section className="card"><p className="kpi-label">VPS online</p>
              <p className="kpi-value">{o.vps_online ?? o.nodes_online} <span className="kpi-limit">/ {o.vps_total ?? o.nodes_total}</span></p>
              <p className="kpi-sub">{o.nodes_offline ?? 0} offline · {o.agents_outdated ?? 0} agent updates pending</p></section>
            <section className="card"><p className="kpi-label">Apps</p><p className="kpi-value">{o.apps ?? o.servers}</p>
              <p className="kpi-sub">Across all VPS</p></section>
            <section className="card"><p className="kpi-label">Open tickets</p><p className="kpi-value">{o.open_tickets ?? 0}</p>
              <p className="kpi-sub"><Link href="/admin/tickets">Support queue →</Link></p></section>
            <section className="card"><p className="kpi-label">MRR (BDT)</p>
              <p className="kpi-value">{formatMoney(o.mrr_minor?.BDT ?? 0, "BDT")}</p>
              <p className="kpi-sub">{o.active_subscriptions ?? 0} active paid subscriptions</p></section>
            <section className="card"><p className="kpi-label">MRR (USD)</p>
              <p className="kpi-value">{formatMoney(o.mrr_minor?.USD ?? 0, "USD")}</p>
              <p className="kpi-sub">Draft prices</p></section>
            <section className="card"><p className="kpi-label">Revenue 30d</p>
              <p className="kpi-value">{formatMoney(o.revenue_30d_minor?.BDT ?? 0, "BDT")}</p>
              <p className="kpi-sub">+ {formatMoney(o.revenue_30d_minor?.USD ?? 0, "USD")} · {o.failed_payments_30d ?? 0} failed</p></section>
            <section className="card"><p className="kpi-label">Open invoices</p><p className="kpi-value">{o.open_invoices ?? 0}</p>
              <p className="kpi-sub">{formatMoney(o.open_invoice_amount_minor?.BDT ?? 0, "BDT")} + {formatMoney(o.open_invoice_amount_minor?.USD ?? 0, "USD")} outstanding</p></section>
          </div>
          <div className="grid grid-2" style={{ marginTop: "1.25rem" }}>
            <section className="card">
              <h2>Revenue — last 30 days</h2>
              <p className="small muted">Daily paid totals. Blue = BDT, green = USD (scaled).</p>
              <div className="rev-bars" role="img" aria-label="Daily revenue bars, last 30 days">
                {daily.map((d) => (
                  <div key={d.date} style={{ flex: 1, display: "flex", alignItems: "flex-end", gap: 1, height: "100%" }}>
                    <div className="rev-bar" style={{ height: `${Math.max(2, (d.BDT / maxDay) * 100)}%` }} title={`${d.date}: ${formatMoney(d.BDT, "BDT")}`} />
                    <div className="rev-bar rev-bar-usd" style={{ height: `${Math.max(2, ((d.USD * 120) / maxDay) * 100)}%` }} title={`${d.date}: ${formatMoney(d.USD, "USD")}`} />
                  </div>
                ))}
              </div>
              <p className="small muted">{daily[0]?.date} → {daily[daily.length - 1]?.date}</p>
            </section>
            <section className="card">
              <h2>Plan distribution</h2>
              {plans.length === 0 ? <p className="muted">No users yet.</p> : (
                <div className="table-wrap"><table>
                  <thead><tr><th>Plan</th><th>Users</th><th>Share</th></tr></thead>
                  <tbody>{plans.map(([slug, count]) => (
                    <tr key={slug}><td className="mono">{slug}</td><td>{count}</td>
                      <td>{o.users ? Math.round((count / o.users) * 100) : 0}%</td></tr>
                  ))}</tbody>
                </table></div>
              )}
              <h2 style={{ marginTop: "1rem" }}>Needs attention</h2>
              <ul className="small">
                <li>{o.nodes_offline ?? 0} VPS offline — <Link href="/admin/nodes">check VPS</Link></li>
                <li>{o.agents_outdated ?? 0} agents outdated — <Link href="/admin/nodes">update</Link></li>
                <li>{o.failed_payments_30d ?? 0} failed payments (30d) — <Link href="/admin/payments">review</Link></li>
                <li>{o.open_tickets ?? 0} open tickets — <Link href="/admin/tickets">reply</Link></li>
              </ul>
            </section>
          </div>
          <section className="card" style={{ marginTop: "1.25rem" }}>
            <h2>Payment gateways</h2>
            <div className="table-wrap"><table>
              <thead><tr><th>Gateway</th><th>Currency</th><th>Status</th></tr></thead>
              <tbody>
                {(o.gateways ?? []).map((g) => (
                  <tr key={g.name}><td>{g.name}</td><td>{g.currency || "BDT/USD"}</td>
                    <td><span className={g.configured ? "badge badge-online" : "badge badge-muted"}>{g.configured ? "configured" : "not configured"}</span></td></tr>
                ))}
              </tbody>
            </table></div>
          </section>
        </>
      ) : null}
    </>
  );
}
