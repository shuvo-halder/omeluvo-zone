"use client";

import { useEffect, useState } from "react";
import {
  ApiError,
  adminOverview,
  type AdminOverview,
} from "@/lib/api";

export default function AdminOverviewPage() {
  const [overview, setOverview] = useState<AdminOverview | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    adminOverview()
      .then((result) => {
        if (!cancelled) setOverview(result);
      })
      .catch((err: unknown) => {
        if (!cancelled) {
          setError(
            err instanceof ApiError
              ? err.message
              : "Could not load the admin overview.",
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
        <h1>Admin Overview</h1>
        <p>Platform-wide counts across all customers.</p>
      </div>

      {error ? (
        <div className="alert alert-error" role="alert">
          {error}
        </div>
      ) : overview === null ? (
        <p className="muted" role="status">
          Loading overview…
        </p>
      ) : (
        <div className="grid grid-4">
          <section className="card">
            <p className="kpi-label">Users</p>
            <p className="kpi-value">{overview.users}</p>
            <p className="kpi-sub">Registered accounts</p>
          </section>
          <section className="card">
            <p className="kpi-label">Nodes</p>
            <p className="kpi-value">{overview.nodes_total}</p>
            <p className="kpi-sub">Connected machines, all customers</p>
          </section>
          <section className="card">
            <p className="kpi-label">Nodes online</p>
            <p className="kpi-value">
              {overview.nodes_online}{" "}
              <span className="kpi-limit">/ {overview.nodes_total}</span>
            </p>
            <p className="kpi-sub">
              {overview.nodes_total > 0
                ? `${Math.round((overview.nodes_online / overview.nodes_total) * 100)}% reporting heartbeats`
                : "No nodes yet"}
            </p>
          </section>
          <section className="card">
            <p className="kpi-label">Servers</p>
            <p className="kpi-value">{overview.servers}</p>
            <p className="kpi-sub">Game servers across all nodes</p>
          </section>
        </div>
      )}
    </>
  );
}
