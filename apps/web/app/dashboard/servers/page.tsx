"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import {
  ApiError,
  formatDateTime,
  servers as fetchServers,
  type PanelServer,
} from "@/lib/api";

export default function ServersPage() {
  const [serverList, setServerList] = useState<PanelServer[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    fetchServers()
      .then((result) => {
        if (!cancelled) setServerList(result.servers);
      })
      .catch((err: unknown) => {
        if (!cancelled) {
          setError(
            err instanceof ApiError
              ? err.message
              : "Could not load your servers. Please try again.",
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
        <h1>Servers</h1>
        <p>Game servers running on your connected nodes.</p>
      </div>

      {error ? (
        <div className="alert alert-error" role="alert">
          {error}
        </div>
      ) : serverList === null ? (
        <p className="muted" role="status">
          Loading servers…
        </p>
      ) : serverList.length === 0 ? (
        <section className="card empty-state">
          <h2>No servers yet — connect a node first</h2>
          <p>
            Game servers run on your own machine. Connect a node, and when
            server creation arrives in Phase 1 you will be able to deploy
            your first server onto it from here.
          </p>
          <div className="actions-row" style={{ justifyContent: "center" }}>
            <Link href="/dashboard/nodes" className="btn btn-primary">
              Add a node
            </Link>
            <span className="badge badge-muted">Server creation · Phase 1</span>
          </div>
        </section>
      ) : (
        <section className="card">
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col">Status</th>
                  <th scope="col">Node</th>
                  <th scope="col">Created</th>
                </tr>
              </thead>
              <tbody>
                {serverList.map((server) => (
                  <tr key={server.id}>
                    <td>{server.name ?? server.id}</td>
                    <td>
                      <span className="badge">{server.status ?? "unknown"}</span>
                    </td>
                    <td className="mono">
                      {server.node_name ?? server.node_id ?? "—"}
                    </td>
                    <td>{formatDateTime(server.created_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <p className="small muted" style={{ marginTop: "1rem" }}>
            Creating new servers arrives in Phase 1.
          </p>
        </section>
      )}
    </>
  );
}
