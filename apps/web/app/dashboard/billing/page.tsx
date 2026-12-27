"use client";

import { useT } from "@/lib/i18n";
import { SkeletonCards, StatusBadge, useConfirm } from "@/components/ui";

import { useCallback, useEffect, useState } from "react";
import {
  ApiError, billing, cancelSubscription, checkout, downgradePlan,
  formatBdt, formatDateTime, formatMoney, formatUsd, invoiceDetail,
  mockComplete, type BillingResponse, type Invoice, type Plan,
} from "@/lib/api";

const GATEWAY_LABELS: Record<string, string> = {
  bkash: "bKash (BDT)", nagad: "Nagad (BDT)", stripe: "Card via Stripe (USD)",
  lemonsqueezy: "Card via Lemon Squeezy (USD)", paddle: "Card via Paddle (USD)",
  manual: "Manual / bank transfer (BDT/USD)", mock: "Mock checkout (dev/test only)",
};

/**
 * Plan rank for the upgrade button (issue #68): compare what the plan
 * actually grants (VPS, then apps, then backups, then price), so a
 * lower/equal plan never gets an "Upgrade" button even if an admin
 * renames slugs or reprices. Returns >0 when `a` outranks `b`.
 */
function comparePlanRank(a: Plan, b: Plan): number {
  const keys: Array<(p: Plan) => number> = [
    (p) => p.node_limit,
    (p) => p.server_limit,
    (p) => p.backup_limit ?? 0,
    (p) => p.subuser_limit,
    (p) => p.price_usd_cents ?? 0,
    (p) => p.price_bdt_paisa ?? 0,
  ];
  for (const key of keys) {
    const diff = key(a) - key(b);
    if (diff !== 0) return diff;
  }
  return 0;
}

/**
 * Is the newest billing activity a verified payment? The
 * ?checkout=success URL param alone proves nothing (issue #68) —
 * only a paid invoice/payment in the API response counts.
 */
function latestPaymentVerified(data: BillingResponse): boolean {
  const byNewest = <T extends { created_at: string }>(rows: T[]): T | undefined =>
    [...rows].sort((a, b) => b.created_at.localeCompare(a.created_at))[0];
  // Recency guard: an old paid invoice must not "verify" a fresh
  // ?checkout=success someone typed into the URL by hand.
  const recent = (iso: string | null | undefined): boolean => {
    if (!iso) return false;
    const at = new Date(iso).getTime();
    return Number.isFinite(at) && Date.now() - at < 24 * 60 * 60 * 1000;
  };
  const invoice = byNewest(data.invoices);
  const payment = byNewest(data.payments);
  if (invoice?.status === "paid" && recent(invoice.paid_at ?? invoice.created_at)) return true;
  if (
    payment &&
    (payment.status === "paid" || payment.status === "partially_refunded") &&
    recent(payment.created_at)
  ) return true;
  return false;
}

export default function BillingPage() {
  const { t } = useT();
  const confirm = useConfirm();
  const [data, setData] = useState<BillingResponse | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [gateway, setGateway] = useState("manual");
  // Manual/mock charge in either currency (#66); fixed-currency
  // gateways ignore this.
  const [currency, setCurrency] = useState("BDT");
  const [busy, setBusy] = useState<string | null>(null);
  const [receipt, setReceipt] = useState<string | null>(null);

  const load = useCallback(async (): Promise<BillingResponse | null> => {
    try {
      const result = await billing();
      setData(result);
      const configured = result.gateways.filter((g) => g.configured);
      if (configured.length > 0) {
        setGateway((prev) => configured.some((g) => g.name === prev) ? prev : configured[0].name);
      }
      return result;
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Could not load billing.");
      return null;
    }
  }, []);

  useEffect(() => {
    const params = new URLSearchParams(window.location.search);
    const checkoutResult = params.get("checkout");
    if (checkoutResult === "failed") {
      setError("Payment was not completed. You can try again below.");
      void load();
      return;
    }
    if (checkoutResult !== "success") {
      void load();
      return;
    }
    // Issue #68: never trust the URL param. Verify against the API —
    // the gateway webhook may lag the redirect by a few seconds, so
    // re-check billing a few times before calling it unverified.
    let cancelled = false;
    void (async () => {
      for (let attempt = 0; attempt < 4 && !cancelled; attempt++) {
        const result = await load();
        if (cancelled) return;
        if (result && latestPaymentVerified(result)) {
          setNotice("Payment verified — your plan is updated below.");
          return;
        }
        if (attempt < 3) {
          setNotice("Checkout returned — verifying your payment with the gateway…");
          await new Promise((resolve) => setTimeout(resolve, 2000));
        }
      }
      if (!cancelled) {
        setNotice(
          "Checkout returned, but no verified payment is on your account yet. " +
          "If you just paid, give it a minute and refresh — your plan only changes once the gateway confirms.",
        );
      }
    })();
    return () => { cancelled = true; };
  }, [load]);

  async function upgrade(
    planSlug: string,
    gw: string = gateway,
    busyKey: string = planSlug,
    opts: { currency?: string; invoiceId?: string } = {},
  ) {
    setBusy(busyKey); setError(null); setNotice(null);
    try {
      const flexible = gw === "manual" || gw === "mock";
      const result = await checkout(planSlug, gw, {
        currency: flexible ? (opts.currency ?? currency) : undefined,
        invoiceId: opts.invoiceId,
      });
      const creditNote = result.proration_credit_minor
        ? ` Proration credit applied: ${formatMoney(result.proration_credit_minor, result.invoice.currency)} from your current plan.`
        : "";
      if (result.payment.status === "paid") {
        // Fully covered by proration credit — nothing to pay.
        setNotice((result.instructions ?? "Plan upgraded.") + creditNote);
        await load();
      } else if (gw === "mock") {
        await mockComplete(result.payment.id);
        setNotice("Mock payment completed (dev/test only — no real money moved). Plan upgraded." + creditNote);
        await load();
      } else if (result.redirect_url) {
        window.location.href = result.redirect_url;
        return;
      } else if (result.instructions) {
        setNotice(result.instructions + creditNote);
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
    await upgrade(inv.plan_slug, gw.name, `pay-${inv.id}`, {
      // Manual/mock must charge the invoice's own currency (#66).
      currency: gw.currency === "" ? inv.currency : undefined,
      invoiceId: inv.id,
    });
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

  // #67: cancel/downgrade change the paid plan, so both require an
  // explicit danger confirmation — a single stray click must not do it.
  async function confirmCancel() {
    if (!data) return;
    const periodEnd = data.subscription?.current_period_end
      ? ` You keep ${data.plan.name} until ${formatDateTime(data.subscription.current_period_end)}.`
      : "";
    const ok = await confirm({
      title: `Cancel ${data.plan.name}?`,
      message: `Your subscription will cancel at the end of the current period and will not renew.${periodEnd}`,
      confirmLabel: "Cancel subscription",
      danger: true,
    });
    if (!ok) return;
    await act(() => cancelSubscription(false), "Cancellation scheduled at period end.");
  }

  async function confirmDowngrade() {
    if (!data) return;
    const periodEnd = data.subscription?.current_period_end
      ? ` on ${formatDateTime(data.subscription.current_period_end)}`
      : " at the end of the current period";
    const ok = await confirm({
      title: `Downgrade to Free?`,
      message: `Your plan will switch from ${data.plan.name} to Free${periodEnd}, with Free VPS/app limits from then on.`,
      confirmLabel: "Downgrade to Free",
      danger: true,
    });
    if (!ok) return;
    await act(() => downgradePlan("free"), "Downgrade to Free scheduled.");
  }

  async function showReceipt(inv: Invoice) {
    try {
      const d = await invoiceDetail(inv.id);
      setReceipt([
        `Receipt — ${d.invoice.number}`,
        `Billed to: ${d.receipt.billed_name} <${d.receipt.billed_to}>`,
        `Seller: ${d.receipt.seller}`,
        `Plan: ${d.invoice.plan_slug}`,
        d.invoice.description ? `Description: ${d.invoice.description}` : "",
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
      if (d.invoice.description) rows.push(["Description", d.invoice.description]);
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
                  onClick={() => void confirmCancel()}>
                  Cancel at period end
                </button>
                <button type="button" className="btn btn-ghost btn-sm" disabled={busy !== null}
                  onClick={() => void confirmDowngrade()}>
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
            {gateway === "manual" || gateway === "mock" ? (
              <label style={{ marginLeft: "1rem" }}>
                Currency{" "}
                <select value={currency} onChange={(e) => setCurrency(e.target.value)}>
                  <option value="BDT">BDT</option>
                  <option value="USD">USD</option>
                </select>
              </label>
            ) : null}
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
                        {plan.slug === data.plan.slug && plan.slug !== "free" ? (
                          <button type="button" className="btn btn-primary btn-sm" disabled={busy !== null}
                            onClick={() => void renewCurrent()}>
                            {busy === "renew" ? "Working…" : `Renew ${plan.name}`}
                          </button>
                        ) : comparePlanRank(plan, data.plan) > 0 ? (
                          <button type="button" className="btn btn-primary btn-sm" disabled={busy !== null}
                            onClick={() => void upgrade(plan.slug)}>
                            {busy === plan.slug ? "Working…" : `Upgrade to ${plan.name}`}
                          </button>
                        ) : (
                          <span className="muted small">
                            {plan.slug === data.plan.slug ? "current" : "lower than current"}
                          </span>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <p className="small muted">
              bKash/Nagad charge in BDT; Stripe, Lemon Squeezy and Paddle charge in USD; manual
              payment works in BDT or USD. Upgrading mid-cycle credits the unused value of your
              current plan. Only configured gateways are listed; manual payment always works.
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
