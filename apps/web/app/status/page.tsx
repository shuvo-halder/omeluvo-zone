"use client";
import { useCallback, useEffect, useState } from "react";
import { PublicPage } from "@/components/PublicPage";
import { publicStatus, type PublicStatus } from "@/lib/api";
import { useVisiblePolling } from "@/lib/useVisiblePolling";

const LABEL: Record<string, string> = {
  operational: "All systems operational",
  degraded: "Partial degradation",
  down: "Major outage",
};
const COMP_LABEL: Record<string, string> = {
  operational: "Operational",
  degraded: "Degraded",
  down: "Down",
  unknown: "No data",
};

function pct(v: number | null): string {
  return v === null ? "—" : `${v.toFixed(2)}%`;
}

export default function StatusPage() {
  const [data, setData] = useState<PublicStatus | null>(null);
  const [error, setError] = useState<string | null>(null);
  const load = useCallback(async () => {
    try {
      setData(await publicStatus());
      setError(null);
    } catch {
      setError("Could not reach the status service. The panel API may be down.");
    }
  }, []);
  useEffect(() => { void load(); }, [load]);
  useVisiblePolling(load, 60_000);

  const overall = data?.status ?? (error ? "down" : "operational");
  return (
    <PublicPage
      kicker="Status"
      title="Zone status"
      intro="Live health of the Omeluvo Zone panel, database and agent channel. Refreshes every minute."
    >
      <div className={`status-banner status-${overall}`} role="status">
        <span className="status-dot" aria-hidden="true" />
        <strong>{error && !data ? "Status unavailable" : LABEL[overall] ?? overall}</strong>
        {data ? (
          <span className="status-checked">
            checked {new Date(data.checked_at).toLocaleTimeString()}
          </span>
        ) : null}
      </div>
      {error ? <p className="status-error">{error}</p> : null}

      {data ? (
        <>
          <div className="status-components">
            {(
              [
                ["Panel API", data.components.panel_api],
                ["Database", data.components.database],
                ["Agent channel", data.components.agent_channel],
              ] as [string, string][]
            ).map(([name, state]) => (
              <div key={name} className="status-comp">
                <span>{name}</span>
                <span className={`status-pill status-${state}`}>
                  {COMP_LABEL[state] ?? state}
                </span>
              </div>
            ))}
          </div>

          <div className="status-uptime">
            <div>
              <strong>{pct(data.uptime_24h_pct)}</strong>
              <span>uptime · 24 hours</span>
            </div>
            <div>
              <strong>{pct(data.uptime_30d_pct)}</strong>
              <span>uptime · 30 days</span>
            </div>
          </div>

          <h2 className="status-h2">Last 90 days</h2>
          <div className="status-bars" aria-label="90 day uptime history">
            {data.history.map((d) => (
              <span
                key={d.date}
                className={`status-bar status-${d.worst_status}`}
                title={`${d.date} — ${COMP_LABEL[d.worst_status] ?? d.worst_status}${
                  d.uptime_pct === null ? "" : ` · ${d.uptime_pct.toFixed(2)}% uptime`
                }`}
              />
            ))}
          </div>
          <div className="status-bars-scale">
            <span>90 days ago</span>
            <span>today</span>
          </div>

          <h2 className="status-h2">Incidents &amp; maintenance</h2>
          {data.incidents.length === 0 ? (
            <p className="status-none">No incidents reported. All quiet in the zone.</p>
          ) : (
            <div className="status-incidents">
              {data.incidents.map((i) => (
                <article key={i.id} className="status-incident">
                  <header>
                    <strong>{i.title}</strong>
                    <span className={`status-pill status-${i.status === "resolved" ? "operational" : "degraded"}`}>
                      {i.kind} · {i.status}
                    </span>
                  </header>
                  {i.body ? <p>{i.body}</p> : null}
                  <small>
                    {new Date(i.created_at).toLocaleString()}
                    {i.updated_at !== i.created_at
                      ? ` · updated ${new Date(i.updated_at).toLocaleString()}`
                      : ""}
                  </small>
                </article>
              ))}
            </div>
          )}
        </>
      ) : !error ? (
        <p className="status-none">Loading status…</p>
      ) : null}
    </PublicPage>
  );
}
