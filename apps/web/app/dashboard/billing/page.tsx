"use client";

import { useEffect, useState } from "react";
import { useAuth } from "@/lib/auth-context";
import {
  ApiError,
  formatBdt,
  formatUsd,
  plans as fetchPlans,
  type Plan,
} from "@/lib/api";

export default function BillingPage() {
  const { plan: currentPlan, usage } = useAuth();
  const [planList, setPlanList] = useState<Plan[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    fetchPlans()
      .then((result) => {
        if (!cancelled) setPlanList(result.plans);
      })
      .catch((err: unknown) => {
        if (!cancelled) {
          setError(
            err instanceof ApiError
              ? err.message
              : "Could not load plans. Please try again.",
          );
        }
      });
    return () => {
      cancelled = true;
    };
  }, []);

  return (
    <>
      <div className="page-head">
        <h1>Billing</h1>
        <p>Your current plan and what each tier unlocks.</p>
      </div>

      {currentPlan ? (
        <section className="card">
          <p className="kpi-label">Current plan</p>
          <p className="kpi-value">{currentPlan.name}</p>
          <p className="kpi-sub">
            {currentPlan.vps_limit ?? currentPlan.node_limit} VPS ·{" "}
            {currentPlan.app_limit ?? currentPlan.server_limit} app
            {(currentPlan.app_limit ?? currentPlan.server_limit) === 1 ? "" : "s"} ·{" "}
            {currentPlan.subuser_limit} subuser
            {currentPlan.subuser_limit === 1 ? "" : "s"}
            {usage
              ? ` — currently using ${usage.vps ?? usage.nodes}/${usage.vps_limit ?? usage.node_limit} VPS and ${usage.apps ?? usage.servers}/${usage.app_limit ?? usage.server_limit} apps.`
              : "."}
          </p>
        </section>
      ) : null}

      <div className="alert alert-info" style={{ marginTop: "1.25rem" }}>
        Payments arrive in Phase 3 — bKash / Nagad for Bangladesh (BDT) and
        Stripe for international cards (USD). Until then every account stays
        on its current plan and upgrades are disabled.
      </div>

      {error ? (
        <div className="alert alert-error" role="alert">
          {error}
        </div>
      ) : planList === null ? (
        <p className="muted" role="status">
          Loading plans…
        </p>
      ) : (
        <section className="card">
          <h2>Plans</h2>
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th scope="col">Plan</th>
                  <th scope="col">Price (USD)</th>
                  <th scope="col">Price (BDT)</th>
                  <th scope="col">VPS</th>
                  <th scope="col">Apps</th>
                  <th scope="col">Subusers</th>
                  <th scope="col">
                    <span className="mono">Action</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {planList.map((plan) => {
                  const isCurrent = currentPlan?.slug === plan.slug;
                  return (
                    <tr key={plan.slug} className={isCurrent ? "row-current" : undefined}>
                      <td>
                        <strong>{plan.name}</strong>{" "}
                        {isCurrent ? (
                          <span className="badge">current</span>
                        ) : null}
                        <div className="small muted mono">{plan.slug}</div>
                      </td>
                      <td>
                        {formatUsd(plan.price_usd_cents)}
                        {plan.price_usd_cents ? (
                          <span className="muted"> /mo</span>
                        ) : null}
                      </td>
                      <td>
                        {formatBdt(plan.price_bdt_paisa)}
                        {plan.price_bdt_paisa ? (
                          <span className="muted"> /mo</span>
                        ) : null}
                      </td>
                      <td>{plan.vps_limit ?? plan.node_limit}</td>
                      <td>{plan.app_limit ?? plan.server_limit}</td>
                      <td>{plan.subuser_limit}</td>
                      <td>
                        <button
                          type="button"
                          className="btn btn-ghost btn-sm"
                          disabled
                          title="Payments arrive in Phase 3"
                        >
                          {isCurrent ? "Current plan" : "Upgrade — Phase 3"}
                        </button>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </section>
      )}
    </>
  );
}
