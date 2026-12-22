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

  const nodesFull = usage.nodes >= usage.node_limit;
  const serversFull = usage.servers >= usage.server_limit;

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
          <p className="kpi-label">Nodes</p>
          <p className="kpi-value">
            {usage.nodes}{" "}
            <span className="kpi-limit">/ {usage.node_limit} used</span>
          </p>
          <div
            className="meter"
            role="progressbar"
            aria-valuenow={usage.nodes}
            aria-valuemin={0}
            aria-valuemax={usage.node_limit}
            aria-label="Node usage"
          >
            <div
              className={`meter-fill${nodesFull ? " meter-fill-full" : ""}`}
              style={{ width: `${usagePercent(usage.nodes, usage.node_limit)}%` }}
            />
          </div>
          <p className="kpi-sub">
            {nodesFull
              ? "Node limit reached — upgrade your plan to connect more machines."
              : "Connected machines running the Omeluvo Zone agent."}
          </p>
        </section>

        <section className="card">
          <p className="kpi-label">Game servers</p>
          <p className="kpi-value">
            {usage.servers}{" "}
            <span className="kpi-limit">/ {usage.server_limit} used</span>
          </p>
          <div
            className="meter"
            role="progressbar"
            aria-valuenow={usage.servers}
            aria-valuemin={0}
            aria-valuemax={usage.server_limit}
            aria-label="Server usage"
          >
            <div
              className={`meter-fill${serversFull ? " meter-fill-full" : ""}`}
              style={{
                width: `${usagePercent(usage.servers, usage.server_limit)}%`,
              }}
            />
          </div>
          <p className="kpi-sub">
            Server creation arrives in Phase 1 — connect a node now so you are
            ready.
          </p>
        </section>
      </div>

      {usage.nodes === 0 ? (
        <section className="card empty-state" style={{ marginTop: "1.25rem" }}>
          <h2>No nodes yet</h2>
          <p>
            Omeluvo Zone runs on your own server. Add your first node to get
            an install command, run it on your VPS or dedicated machine, and
            it will appear here.
          </p>
          <Link href="/dashboard/nodes" className="btn btn-primary">
            Add your first node
          </Link>
        </section>
      ) : (
        <section className="card" style={{ marginTop: "1.25rem" }}>
          <h2>Quick actions</h2>
          <p className="muted">
            You have {usage.nodes} node{usage.nodes === 1 ? "" : "s"} and{" "}
            {usage.servers} server{usage.servers === 1 ? "" : "s"} on the{" "}
            {plan.name} plan.
          </p>
          <div className="actions-row">
            <Link href="/dashboard/nodes" className="btn btn-primary">
              Manage nodes
            </Link>
            <Link href="/dashboard/servers" className="btn btn-ghost">
              View servers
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
