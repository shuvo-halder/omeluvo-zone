"use client";

/**
 * Git deploy + per-service status (audit #13) for the app detail page:
 * repo config, redeploy, deployment history with build logs, and live
 * per-service status/stats. Services render for every app; the git
 * section only for git-deployed apps.
 */

import { useCallback, useEffect, useState } from "react";
import {
  ApiError,
  fetchAppServices,
  fetchDeployments,
  redeployApp,
  type AppService,
  type Deployment,
  type PanelApp,
} from "@/lib/api";

export default function GitDeployPanel({ app }: { app: PanelApp }) {
  const [services, setServices] = useState<AppService[] | null>(null);
  const [agentOnline, setAgentOnline] = useState<boolean | null>(null);
  const [deployments, setDeployments] = useState<Deployment[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [openLog, setOpenLog] = useState<string | null>(null);

  const load = useCallback(async () => {
    try {
      const svc = await fetchAppServices(app.id);
      setServices(svc.services);
      setAgentOnline(svc.agent_online);
    } catch {
      setServices(app.services ?? []);
      setAgentOnline(false);
    }
    if (app.git) {
      try {
        const deps = await fetchDeployments(app.id);
        setDeployments(deps.deployments);
      } catch {
        /* history is best-effort */
      }
    }
  }, [app.id, app.git, app.services]);

  useEffect(() => {
    void load();
    const timer = setInterval(() => void load(), 10000);
    return () => clearInterval(timer);
  }, [load]);

  async function onRedeploy(): Promise<void> {
    setBusy(true);
    setError(null);
    try {
      await redeployApp(app.id);
      await load();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Redeploy failed.");
    } finally {
      setBusy(false);
    }
  }

  const canOperate = !app.role || app.role !== "viewer";

  return (
    <section className="card">
      <h3>Services</h3>
      {app.status === "degraded" && app.status_reason ? (
        <p className="field-hint" role="status">
          Degraded: {app.status_reason}
        </p>
      ) : null}
      {services === null ? (
        <p className="muted small">Loading services…</p>
      ) : services.length === 0 ? (
        <p className="muted small">No services configured.</p>
      ) : (
        <table className="table">
          <thead>
            <tr>
              <th>Service</th>
              <th>Image</th>
              <th>Status</th>
              <th>Ready</th>
              <th>CPU</th>
              <th>Memory</th>
            </tr>
          </thead>
          <tbody>
            {services.map((svc) => (
              <tr key={svc.name}>
                <td className="mono">
                  {svc.name}
                  {svc.main ? " (main)" : ""}
                </td>
                <td className="mono small">{svc.image}</td>
                <td>{svc.status ?? "unknown"}{svc.health ? ` · ${svc.health}` : ""}</td>
                <td>{svc.ready ? "yes" : "no"}</td>
                <td>{svc.stats?.cpu_percent !== undefined ? `${svc.stats.cpu_percent.toFixed(1)}%` : "—"}</td>
                <td>{svc.stats?.memory_mb !== undefined ? `${Math.round(svc.stats.memory_mb)} MB` : "—"}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {agentOnline === false ? (
        <p className="field-hint">Agent offline — showing configured services.</p>
      ) : null}

      {app.git ? (
        <>
          <h3>Git deploy</h3>
          <p className="small mono">
            {app.git.repo_url} @ {app.git.branch}
            {app.git.build_command ? ` · build: ${app.git.build_command}` : ""}
            {app.git.start_command ? ` · start: ${app.git.start_command}` : ""}
            {` · port ${app.git.port}`}
          </p>
          <p className="field-hint">
            Public repositories only. Redeploy clones the latest commit,
            rebuilds the image, and recreates the app.
          </p>
          {error ? <p className="form-error" role="alert">{error}</p> : null}
          {canOperate ? (
            <div className="actions-row">
              <button type="button" className="btn btn-primary" disabled={busy} onClick={() => void onRedeploy()}>
                {busy ? "Starting…" : "Redeploy"}
              </button>
            </div>
          ) : null}
          {deployments.length > 0 ? (
            <table className="table">
              <thead>
                <tr>
                  <th>Started</th>
                  <th>Status</th>
                  <th>Commit</th>
                  <th>Build log</th>
                </tr>
              </thead>
              <tbody>
                {deployments.map((dep) => (
                  <tr key={dep.id}>
                    <td className="small">{new Date(dep.started_at).toLocaleString()}</td>
                    <td>{dep.status}{dep.error ? <span className="small muted"> — {dep.error}</span> : null}</td>
                    <td className="mono small">{dep.commit ? dep.commit.slice(0, 10) : "—"}</td>
                    <td>
                      {dep.log ? (
                        <button type="button" className="btn btn-ghost btn-small"
                          onClick={() => setOpenLog(openLog === dep.id ? null : dep.id)}>
                          {openLog === dep.id ? "Hide" : "View"}
                        </button>
                      ) : "—"}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          ) : (
            <p className="muted small">No deployments yet.</p>
          )}
          {openLog ? (
            <pre className="console-output">
              {deployments.find((d) => d.id === openLog)?.log ?? ""}
            </pre>
          ) : null}
        </>
      ) : null}
    </section>
  );
}
