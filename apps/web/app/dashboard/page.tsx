"use client";

import Link from "next/link";
import { useAuth } from "@/lib/auth-context";

function usagePercent(used: number, limit: number): number {
  if (limit <= 0) return used > 0 ? 100 : 0;
  return Math.min(100, Math.round((used / limit) * 100));
}

export default function DashboardPage() {
  const { user, plan, usage } = useAuth();

  // The layout guard guarantees these once authenticated; this is only
  // a type-narrowing fallback for the brief loading state.
  if (!user || !plan || !usage) return null;

  // Phase 2 wording: VPS (was nodes) and apps (was servers). Prefer the
  // new usage aliases when the API sends them, fall back to the old keys.
  const vpsUsed = usage.vps ?? usage.nodes;
  const vpsLimit = usage.vps_limit ?? usage.node_limit;
  const appsUsed = usage.apps ?? usage.servers;
  const appsLimit = usage.app_limit ?? usage.server_limit;
  const vpsFull = vpsUsed >= vpsLimit;
  const appsFull = appsUsed >= appsLimit;

  return (
    <>
      <div className="page-head">
        <h1>Dashboard</h1>
        <p>
          Welcome back{user.name ? `, ${user.name}` : ""}. You are on the{" "}
          <strong>{plan.name}</strong> plan.
        </p>
      </div>

      <div className="grid grid-2">
        <section className="card">
          <p className="kpi-label">My VPS</p>
          <p className="kpi-value">
            {vpsUsed}{" "}
            <span className="kpi-limit">/ {vpsLimit} used</span>
          </p>
          <div
            className="meter"
            role="progressbar"
            aria-valuenow={vpsUsed}
            aria-valuemin={0}
            aria-valuemax={vpsLimit}
            aria-label="VPS usage"
          >
            <div
              className={`meter-fill${vpsFull ? " meter-fill-full" : ""}`}
              style={{ width: `${usagePercent(vpsUsed, vpsLimit)}%` }}
            />
          </div>
          <p className="kpi-sub">
            {vpsFull
              ? "VPS limit reached — upgrade your plan to connect more servers."
              : "Your own servers running the Omeluvo Zone agent."}
          </p>
        </section>

        <section className="card">
          <p className="kpi-label">Apps</p>
          <p className="kpi-value">
            {appsUsed}{" "}
            <span className="kpi-limit">/ {appsLimit} used</span>
          </p>
          <div
            className="meter"
            role="progressbar"
            aria-valuenow={appsUsed}
            aria-valuemin={0}
            aria-valuemax={appsLimit}
            aria-label="App usage"
          >
            <div
              className={`meter-fill${appsFull ? " meter-fill-full" : ""}`}
              style={{
                width: `${usagePercent(appsUsed, appsLimit)}%`,
              }}
            />
          </div>
          <p className="kpi-sub">
            {appsFull
              ? "App limit reached — upgrade your plan to deploy more apps."
              : "Websites, apps and databases deployed on your VPS."}
          </p>
        </section>
      </div>

      {vpsUsed === 0 ? (
        <section className="card empty-state" style={{ marginTop: "1.25rem" }}>
          <h2>No VPS yet</h2>
          <p>
            Omeluvo Zone runs on your own server. Connect your first VPS to
            get an install command, run it on your machine, then deploy apps
            onto it in one click.
          </p>
          <Link href="/dashboard/vps" className="btn btn-primary">
            Connect your first VPS
          </Link>
        </section>
      ) : (
        <section className="card" style={{ marginTop: "1.25rem" }}>
          <h2>Quick actions</h2>
          <p className="muted">
            You have {vpsUsed} VPS and {appsUsed} app
            {appsUsed === 1 ? "" : "s"} on the {plan.name} plan.
          </p>
          <div className="actions-row">
            <Link href="/dashboard/apps" className="btn btn-primary">
              Deploy an app
            </Link>
            <Link href="/dashboard/vps" className="btn btn-ghost">
              Manage my VPS
            </Link>
            <Link href="/dashboard/billing" className="btn btn-ghost">
              Plans &amp; billing
            </Link>
          </div>
        </section>
      )}
    </>
  );
}
