"use client";

import { useT } from "@/lib/i18n";
import { SkeletonCards, StatusBadge, useConfirm } from "@/components/ui";

import { useCallback, useEffect, useState } from "react";
import {
  ApiError, billing, cancelSubscription, checkout, downgradePlan,
  formatBdt, formatDateTime, formatMoney, formatUsd, invoiceDetail,
  mockComplete, type BillingResponse, type Invoice,
} from "@/lib/api";

const GATEWAY_LABELS: Record<string, string> = {
  bkash: "bKash (BDT)", nagad: "Nagad (BDT)", stripe: "Card via Stripe (USD)",
  lemonsqueezy: "Card via Lemon Squeezy (USD)", paddle: "Card via Paddle (USD)",
  manual: "Manual / bank transfer", mock: "Mock checkout (dev/test only)",
};

export default function BillingPage() {
  const { t } = useT();
  const confirm = useConfirm();
  const [data, setData] = useState<BillingResponse | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [gateway, setGateway] = useState("manual");
  const [busy, setBusy] = useState<string | null>(null);
  const [receipt, setReceipt] = useState<string | null>(null);

  const load = useCallback(async () => {
    try {
      const result = await billing();
      setData(result);
      const configured = result.gateways.filter((g) => g.configured);
      if (configured.length > 0) {
        setGateway((prev) => configured.some((g) => g.name === prev) ? prev : configured[0].name);
      }
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Could not load billing.");
    }
  }, []);

  useEffect(() => {
    void load();
    const params = new URLSearchParams(window.location.search);
    if (params.get("checkout") === "success") setNotice("Payment received — your plan updates automatically once verified.");
    else if (params.get("checkout") === "failed") setError("Payment was not completed. You can try again below.");
  }, [load]);

  async function upgrade(planSlug: string, gw: string = gateway, busyKey: string = planSlug) {
    setBusy(busyKey); setError(null); setNotice(null);
    try {
      const result = await checkout(planSlug, gw);
      if (gw === "mock") {
        await mockComplete(result.payment.id);
        setNotice("Mock payment completed (dev/test only — no real money moved). Plan upgraded.");
        await load();
      } else if (result.redirect_url) {
        window.location.href = result.redirect_url;
        return;
      } else if (result.instructions) {
        setNotice(result.instructions);
        await load();
      }
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Checkout failed.");
    } finally { setBusy(null); }
  }

  // #52: renewal invoices must be payable. Checkout reuses the open
  // invoice for the same plan+currency+amount, so paying an invoice is
  // a checkout for its plan via a gateway that charges its currency.
  async function payInvoice(inv: Invoice) {
    if (!data) return;
    const configured = data.gateways.filter((g) => g.configured);
    const selected = configured.find((g) => g.name === gateway);
    const gw = selected && (selected.currency === "" || selected.currency === inv.currency)
      ? selected
      : configured.find((g) => g.currency === inv.currency) ?? configured.find((g) => g.currency === "");
    if (!gw) {
      setError(`No configured payment gateway charges in ${inv.currency}. Contact support.`);
      return;
    }
    const ok = await confirm({
      title: `Pay invoice ${inv.number}?`,
      message: `${formatMoney(inv.amount_minor, inv.currency)} for the ${inv.plan_slug} plan via ${GATEWAY_LABELS[gw.name] ?? gw.name}.`,
      confirmLabel: "Pay now",
    });
    if (!ok) return;
    await upgrade(inv.plan_slug, gw.name, `pay-${inv.id}`);
  }

  async function renewCurrent() {
    if (!data || data.plan.slug === "free") return;
    const ok = await confirm({
      title: `Renew ${data.plan.name}?`,
      message: `Pay for another month of ${data.plan.name} via ${GATEWAY_LABELS[gateway] ?? gateway}. The new period extends from your current period end.`,
      confirmLabel: "Renew now",
    });
    if (!ok) return;
    await upgrade(data.plan.slug, gateway, "renew");
  }

  async function act(action: () => Promise<unknown>, message: string) {
    setBusy("act"); setError(null);
    try { await action(); setNotice(message); await load(); }
    catch (err) { setError(err instanceof ApiError ? err.message : "Action failed."); }
    finally { setBusy(null); }
  }

  async function showReceipt(inv: Invoice) {
    try {
      const d = await invoiceDetail(inv.id);
      setReceipt([
        `Receipt — ${d.invoice.number}`,
        `Billed to: ${d.receipt.billed_name} <${d.receipt.billed_to}>`,
        `Seller: ${d.receipt.seller}`,
        `Plan: ${d.invoice.plan_slug}`,
        d.invoice.tax_minor
          ? `Subtotal: ${formatMoney(d.invoice.subtotal_minor ?? d.invoice.amount_minor - d.invoice.tax_minor, d.invoice.currency)}`
          : "",
        d.invoice.tax_minor
          ? `VAT (${d.invoice.tax_rate_percent ?? 0}%): ${formatMoney(d.invoice.tax_minor, d.invoice.currency)}`
          : "",
        `Total: ${formatMoney(d.invoice.amount_minor, d.invoice.currency)}`,
        `Status: ${d.invoice.status}`,
        d.invoice.paid_at ? `Paid: ${formatDateTime(d.invoice.paid_at)}` : "",
        "Prices are draft/unapproved until launch pricing is confirmed.",
      ].filter(Boolean).join("\n"));
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Could not load receipt.");
    }
  }

  async function printInvoice(inv: Invoice) {
    try {
      const d = await invoiceDetail(inv.id);
      const esc = (v: string) => v.replace(/&/g, "&amp;").replace(/</g, "&lt;");
      const rows: Array<[string, string]> = [
        ["Invoice", d.invoice.number],
        ["Billed to", `${d.receipt.billed_name} <${d.receipt.billed_to}>`],
        ["Seller", d.receipt.seller],
        ["Plan", d.invoice.plan_slug],
      ];
      if (d.invoice.tax_minor) {
        rows.push(["Subtotal", formatMoney(d.invoice.subtotal_minor ?? d.invoice.amount_minor - d.invoice.tax_minor, d.invoice.currency)]);
        rows.push([`VAT (${d.invoice.tax_rate_percent ?? 0}%)`, formatMoney(d.invoice.tax_minor, d.invoice.currency)]);
      }
      rows.push(["Total", formatMoney(d.invoice.amount_minor, d.invoice.currency)]);
      rows.push(["Status", d.invoice.status]);
      if (d.invoice.paid_at) rows.push(["Paid", formatDateTime(d.invoice.paid_at)]);
      const win = window.open("", "_blank", "width=720,height=900");
      if (!win) { setError("Popup blocked — allow popups to print the invoice."); return; }
      win.document.write(`<!doctype html><html><head><title>Invoice ${esc(d.invoice.number)} — Omeluvo Zone</title>
<style>body{font-family:Inter,system-ui,sans-serif;color:#0b1b33;margin:48px}h1{font-size:22px}table{width:100%;border-collapse:collapse;margin-top:24px}td{padding:10px 8px;border-bottom:1px solid #dbe4f2}td:first-child{color:#5a6f8f;width:180px}.foot{margin-top:28px;color:#5a6f8f;font-size:13px}</style></head>
<body><h1>Omeluvo Zone — Invoice ${esc(d.invoice.number)}</h1><table>${rows.map(([k, v]) => `<tr><td>${esc(k)}</td><td>${esc(v)}</td></tr>`).join("")}</table>
<p class="foot">zone.omeluvo.online · Prices are draft/unapproved until launch pricing is confirmed.</p></body></html>`);
      win.document.close();
      win.focus();
      win.print();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Could not load invoice.");
    }
  }

  if (!data && !error) return <SkeletonCards count={2} />;
  const sub = data?.subscription;
  const inGrace = sub?.status === "grace" || sub?.status === "past_due";

  return (
    <>
      <div className="page-head">
        <h1>{t("billing.title")}</h1>
        <p>Plan, subscription, invoices and payments. Prices shown are draft/unapproved.</p>
      </div>
      {error ? <div className="alert alert-error" role="alert">{error}</div> : null}
      {notice ? <div className="alert alert-success" role="status" style={{ whiteSpace: "pre-wrap" }}>{notice}</div> : null}
      {data?.suspended ? (
        <div className="alert alert-error" role="alert">
          Your account is suspended. Existing apps keep running, but creating new VPS/apps is
          disabled. Contact support via the Support page.
        </div>
      ) : null}
      {inGrace ? (
        <div className="alert alert-error" role="alert">
          Renewal payment is overdue. You are in the 7-day grace period
          {sub?.grace_ends_at ? ` until ${formatDateTime(sub.grace_ends_at)}` : ""} — pay the open
          invoice below to keep your plan. After grace you move to Free limits; your data and apps
          are not deleted.
        </div>
      ) : null}
      {data ? (
        <>
          <section className="card">
            <p className="kpi-label">{t("billing.currentPlan")}</p>
            <p className="kpi-value">{data.plan.name}</p>
            <p className="kpi-sub">
              {data.usage.nodes}/{data.plan.node_limit} VPS · {data.usage.servers}/{data.plan.server_limit} apps
              {sub?.current_period_end ? ` · period ends ${formatDateTime(sub.current_period_end)}` : ""}
              {sub?.cancel_at_period_end ? " · cancels at period end" : ""}
              {sub?.pending_plan_slug ? ` · switches to ${sub.pending_plan_slug} at period end` : ""}
              {` · subscription ${sub?.status ?? "active"}`}
            </p>
            {data.plan.slug !== "free" ? (
              <div style={{ display: "flex", gap: "0.5rem", flexWrap: "wrap" }}>
                <button type="button" className="btn btn-primary btn-sm" disabled={busy !== null}
                  onClick={() => void renewCurrent()}>
                  {busy === "renew" ? "Working…" : `Renew ${data.plan.name}`}
                </button>
                <button type="button" className="btn btn-ghost btn-sm" disabled={busy !== null}
                  onClick={() => void act(() => cancelSubscription(false), "Cancellation scheduled at period end.")}>
                  Cancel at period end
                </button>
                <button type="button" className="btn btn-ghost btn-sm" disabled={busy !== null}
                  onClick={() => void act(() => downgradePlan("free"), "Downgrade to Free scheduled.")}>
                  Downgrade to Free
                </button>
              </div>
            ) : null}
          </section>

          <section className="card" style={{ marginTop: "1.25rem" }}>
            <h2>{t("billing.upgrade")}</h2>
            <label>
              Payment method{" "}
              <select value={gateway} onChange={(e) => setGateway(e.target.value)}>
                {data.gateways.filter((g) => g.configured).map((g) => (
                  <option key={g.name} value={g.name}>
                    {GATEWAY_LABELS[g.name] ?? g.name}
                  </option>
                ))}
              </select>
            </label>
            <div className="table-wrap" style={{ marginTop: "1rem" }}>
              <table>
                <thead><tr><th>Plan</th><th>USD</th><th>BDT</th><th>VPS</th><th>Apps</th><th>Backups</th><th>Action</th></tr></thead>
                <tbody>
                  {data.plans.map((plan) => (
                    <tr key={plan.slug}>
                      <td><strong>{plan.name}</strong>{plan.slug === data.plan.slug ? <> <span className="badge">current</span></> : null}</td>
                      <td>{formatUsd(plan.price_usd_cents)}{plan.price_usd_cents ? "/mo" : ""}</td>
                      <td>{formatBdt(plan.price_bdt_paisa)}{plan.price_bdt_paisa ? "/mo" : ""}</td>
                      <td>{plan.node_limit}</td><td>{plan.server_limit}</td><td>{plan.backup_limit ?? "—"}</td>
                      <td>
                        {plan.slug === "free" ? <span className="muted">—</span> : plan.slug === data.plan.slug ? (
                          <button type="button" className="btn btn-primary btn-sm" disabled={busy !== null}
                            onClick={() => void renewCurrent()}>
                            {busy === "renew" ? "Working…" : `Renew ${plan.name}`}
                          </button>
                        ) : (
                          <button type="button" className="btn btn-primary btn-sm" disabled={busy !== null}
                            onClick={() => void upgrade(plan.slug)}>
                            {busy === plan.slug ? "Working…" : `Upgrade to ${plan.name}`}
                          </button>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <p className="small muted">
              bKash/Nagad charge in BDT; Stripe, Lemon Squeezy and Paddle charge in USD. Only
              configured gateways are listed; manual payment always works.
            </p>
          </section>

          <section className="card" style={{ marginTop: "1.25rem" }}>
            <h2>{t("billing.invoices")}</h2>
            {data.invoices.length === 0 ? <p className="muted">{t("billing.noInvoices")}</p> : (
              <div className="table-wrap"><table>
                <thead><tr><th>Number</th><th>Plan</th><th>Amount</th><th>Status</th><th>Due</th><th>Paid</th><th></th></tr></thead>
                <tbody>
                  {data.invoices.map((inv) => (
                    <tr key={inv.id}>
                      <td className="mono">{inv.number}</td><td>{inv.plan_slug}</td>
                      <td>{formatMoney(inv.amount_minor, inv.currency)}</td>
                      <td><StatusBadge status={inv.status} /></td>
                      <td>{formatDateTime(inv.due_at)}</td><td>{formatDateTime(inv.paid_at)}</td>
                      <td><div className="actions-row" style={{ flexWrap: "nowrap" }}>
                        {inv.status === "open" || inv.status === "overdue" ? (
                          <button type="button" className="btn btn-primary btn-sm" disabled={busy !== null}
                            onClick={() => void payInvoice(inv)}>
                            {busy === `pay-${inv.id}` ? "Working…" : "Pay"}
                          </button>
                        ) : null}
                        <button type="button" className="btn btn-ghost btn-sm" onClick={() => void showReceipt(inv)}>Receipt</button>
                        <button type="button" className="btn btn-ghost btn-sm" onClick={() => void printInvoice(inv)}>{t("billing.printInvoice")}</button>
                      </div></td>
                    </tr>
                  ))}
                </tbody>
              </table></div>
            )}
            {receipt ? <pre className="card" style={{ whiteSpace: "pre-wrap" }}>{receipt}</pre> : null}
          </section>

          <section className="card" style={{ marginTop: "1.25rem" }}>
            <h2>{t("billing.payments")}</h2>
            {data.payments.length === 0 ? <p className="muted">{t("billing.noPayments")}</p> : (
              <div className="table-wrap"><table>
                <thead><tr><th>Gateway</th><th>Amount</th><th>Status</th><th>Reference</th><th>Date</th></tr></thead>
                <tbody>
                  {data.payments.map((p) => (
                    <tr key={p.id}>
                      <td>{p.gateway}</td>
                      <td>{formatMoney(p.amount_minor, p.currency)}</td>
                      <td><StatusBadge status={p.status} /></td>
                      <td className="mono small">{p.gateway_txn_id}</td>
                      <td>{formatDateTime(p.created_at)}</td>
                    </tr>
                  ))}
                </tbody>
              </table></div>
            )}
          </section>
        </>
      ) : null}
    </>
  );
}
