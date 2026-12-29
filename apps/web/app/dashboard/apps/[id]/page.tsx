"use client";

import { useT } from "@/lib/i18n";
import { useVisiblePolling } from "@/lib/useVisiblePolling";
import { useConfirm } from "@/components/ui";

/**
 * App detail — status/power, live logs console (WebSocket, same pattern
 * as the old server page), stats, domains + DNS guidance, env editor,
 * public-port toggle, and connection info.
 */

import Link from "next/link";
import { useParams, useRouter } from "next/navigation";
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type FormEvent,
} from "react";
import {
  ApiError,
  addAppDomain,
  app as fetchApp,
  appConsoleSocketUrl,
  appPower,
  appStats,
  deleteApp,
  formatDateTime,
  normalizeDomain,
  removeAppDomain,
  setAppPublicPort,
  updateAppEnv,
  type DnsGuidance,
  type PanelApp,
  type PowerAction,
  type ServerStats,
} from "@/lib/api";
import {
  DnsGuidancePanel,
  EnvRowsEditor,
  envToRows,
  rowsToEnv,
  statusBadgeClass,
  type EnvRow,
} from "@/components/AppPanels";
import {
  BackupsPanel,
  CronPanel,
  FilesPanel,
  MetricsPanel,
  TerminalPanel,
} from "@/components/Phase3Panels";
import GitDeployPanel from "@/components/GitDeployPanel";

interface ConsoleEvent {
  type: string;
  event?: string;
  status?: string;
  line?: string;
  stats?: ServerStats;
}

export default function AppDetailPage() {
  const { t } = useT();
  const confirm = useConfirm();
  const params = useParams<{ id: string }>();
  const id = params.id;
  const router = useRouter();
  const [appItem, setAppItem] = useState<PanelApp | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [lines, setLines] = useState<string[]>([]);
  const [connected, setConnected] = useState(false);
  const [command, setCommand] = useState("");
  const [busy, setBusy] = useState<string | null>(null);
  const [stats, setStats] = useState<ServerStats | null>(null);
  const [newDomain, setNewDomain] = useState("");
  const [dns, setDns] = useState<DnsGuidance | null>(null);
  const [envRows, setEnvRows] = useState<EnvRow[]>([]);
  const [envDirty, setEnvDirty] = useState(false);
  const socketRef = useRef<WebSocket | null>(null);
  const consoleRef = useRef<HTMLDivElement | null>(null);
  // Issue #68: only autoscroll when the reader is already at (near)
  // the bottom, so scrolling up to read history is not yanked away.
  const consoleAtBottomRef = useRef(true);

  const load = useCallback(async () => {
    try {
      const { app } = await fetchApp(id);
      setAppItem(app);
      setEnvRows((prev) => (envDirty ? prev : envToRows(app.env ?? {})));
      setError(null);
    } catch (err) {
      setError(
        err instanceof ApiError ? err.message : "Could not load this app.",
      );
    }
    // envDirty intentionally read fresh on each load call.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id, envDirty]);

  useEffect(() => {
    void load();
    // Only the initial load; later refreshes are explicit.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id]);

  // Live logs console over WebSocket, with reconnect.
  useEffect(() => {
    let closed = false;
    let retry: ReturnType<typeof setTimeout> | null = null;
    async function connect() {
      let url: string;
      try {
        // Fresh single-use ticket for every (re)connect.
        url = await appConsoleSocketUrl(id);
      } catch {
        if (!closed) retry = setTimeout(connect, 3000);
        return;
      }
      if (closed) return;
      const ws = new WebSocket(url);
      socketRef.current = ws;
      ws.onopen = () => setConnected(true);
      ws.onmessage = (event) => {
        try {
          const msg = JSON.parse(String(event.data)) as ConsoleEvent;
          if (msg.event === "console" && msg.line !== undefined) {
            setLines((prev) => [...prev.slice(-499), msg.line as string]);
          } else if (msg.event === "status" && msg.status) {
            setAppItem((prev) =>
              prev ? { ...prev, status: msg.status as string } : prev,
            );
          } else if (msg.event === "stats" && msg.stats) {
            setStats(msg.stats);
          }
        } catch {
          // Ignore malformed frames.
        }
      };
      ws.onclose = () => {
        setConnected(false);
        if (!closed) retry = setTimeout(connect, 3000);
      };
      ws.onerror = () => ws.close();
    }
    void connect();
    return () => {
      closed = true;
      if (retry) clearTimeout(retry);
      socketRef.current?.close();
    };
  }, [id]);

  // Poll stats (also nudges the agent for a fresh snapshot);
  // visibility-aware so hidden tabs stop hitting the agent (#81).
  const pollStats = useCallback(async () => {
    try {
      const result = await appStats(id);
      if (result.stats) setStats(result.stats);
    } catch {
      // Stats are best-effort.
    }
  }, [id]);
  useEffect(() => { void pollStats(); }, [pollStats]);
  useVisiblePolling(pollStats, 5000);

  useEffect(() => {
    const el = consoleRef.current;
    if (el && consoleAtBottomRef.current) el.scrollTop = el.scrollHeight;
  }, [lines]);

  function fail(err: unknown, fallback: string): void {
    setError(err instanceof ApiError ? err.message : fallback);
  }

  async function power(action: PowerAction) {
    setBusy(action);
    setError(null);
    setNotice(null);
    try {
      const { app } = await appPower(id, action);
      setAppItem(app);
    } catch (err) {
      fail(err, "Power action failed.");
    } finally {
      setBusy(null);
    }
  }

  async function onDelete() {
    if (
      !(await confirm({
        message: "Delete this app and its data volume? This cannot be undone.",
        confirmLabel: "Delete app",
        danger: true,
      }))
    ) {
      return;
    }
    setBusy("delete");
    try {
      await deleteApp(id);
      router.push("/dashboard/apps");
    } catch (err) {
      fail(err, "Delete failed.");
      setBusy(null);
    }
  }

  function sendCommand(event: FormEvent) {
    event.preventDefault();
    const input = command.trim();
    if (!input || socketRef.current?.readyState !== WebSocket.OPEN) return;
    socketRef.current.send(JSON.stringify({ type: "input", input }));
    setLines((prev) => [...prev.slice(-499), `> ${input}`]);
    setCommand("");
  }

  async function onAttachDomain(event: FormEvent) {
    event.preventDefault();
    const hostname = normalizeDomain(newDomain);
    if (!hostname) return;
    setBusy("domain-add");
    setError(null);
    setNotice(null);
    try {
      const result = await addAppDomain(id, hostname);
      setAppItem(result.app);
      setDns(result.dns);
      setNewDomain("");
    } catch (err) {
      fail(err, "Could not attach that domain.");
    } finally {
      setBusy(null);
    }
  }

  async function onDetachDomain(hostname: string) {
    if (!(await confirm({ message: `Detach ${hostname} from this app?`, confirmLabel: "Detach", danger: true }))) return;
    setBusy(`domain-remove-${hostname}`);
    setError(null);
    try {
      const { app } = await removeAppDomain(id, hostname);
      setAppItem(app);
      setNotice(`${hostname} detached.`);
    } catch (err) {
      fail(err, "Could not detach that domain.");
    } finally {
      setBusy(null);
    }
  }

  async function onSaveEnv(event: FormEvent) {
    event.preventDefault();
    setBusy("env");
    setError(null);
    setNotice(null);
    try {
      const result = await updateAppEnv(id, rowsToEnv(envRows));
      setAppItem(result.app);
      setEnvRows(envToRows(result.app.env ?? {}));
      setEnvDirty(false);
      setNotice(
        result.applied
          ? "Environment saved — the app is being recreated with the new values."
          : "Environment saved. It applies when the app is next recreated/restarted.",
      );
    } catch (err) {
      fail(err, "Could not save environment variables.");
    } finally {
      setBusy(null);
    }
  }

  async function onTogglePublicPort(enabled: boolean) {
    setBusy("public-port");
    setError(null);
    setNotice(null);
    try {
      const result = await setAppPublicPort(id, enabled);
      setAppItem(result.app);
      setNotice(
        enabled
          ? result.applied
            ? "Public port enabled — the app is being recreated to apply it."
            : "Public port will be enabled when the app is next recreated."
          : result.applied
            ? "Public port disabled — the app is being recreated to apply it."
            : "Public port will be disabled when the app is next recreated.",
      );
    } catch (err) {
      fail(err, "Could not change the public port setting.");
    } finally {
      setBusy(null);
    }
  }

  if (!appItem) {
    return (
      <>
        <div className="page-head">
          <h1>App</h1>
        </div>
        {error ? (
          <div className="alert alert-error" role="alert">
            {error}
          </div>
        ) : (
          <p className="muted" role="status">
            Loading app…
          </p>
        )}
      </>
    );
  }

  const running =
    appItem.status === "online" ||
    appItem.status === "running" ||
    appItem.status === "starting";
  const domains = appItem.domains ?? [];
  const publicHost =
    appItem.public_port && appItem.node_public_ip
      ? `${appItem.node_public_ip}:${appItem.public_port}`
      : null;

  return (
    <>
      <div className="page-head">
        <h1>{appItem.name}</h1>
        <p>
          <Link href="/dashboard/apps">Apps</Link>
          {appItem.template_slug ? (
            <>
              {" "}· <span className="mono">{appItem.template_slug}</span>
            </>
          ) : null}
          {appItem.category ? <> · {appItem.category}</> : null} · on{" "}
          {appItem.node_name ?? "your VPS"}
          {appItem.node_public_ip ? (
            <>
              {" "}(<span className="mono">{appItem.node_public_ip}</span>)
            </>
          ) : null}{" "}
          · container port <span className="mono">{appItem.port}</span> ·{" "}
          {appItem.memory_mb} MB · created {formatDateTime(appItem.created_at)}
        </p>
      </div>

      {error ? (
        <div className="alert alert-error" role="alert">
          {error}
        </div>
      ) : null}
      {notice ? (
        <div className="alert alert-success" role="status">
          {notice}
        </div>
      ) : null}

      <section className="card">
        <div className="actions-row" style={{ alignItems: "center" }}>
          <span className={statusBadgeClass(appItem.status)}>
            {appItem.status}
          </span>
          <span className="muted small">
            logs {connected ? "connected" : "reconnecting…"}
          </span>
          <span style={{ flex: 1 }} />
          <button type="button" className="btn btn-primary btn-sm" disabled={busy !== null || running} onClick={() => void power("start")}>
            Start
          </button>
          <button type="button" className="btn btn-ghost btn-sm" disabled={busy !== null || !running} onClick={() => void power("restart")}>
            Restart
          </button>
          <button type="button" className="btn btn-ghost btn-sm" disabled={busy !== null || !running} onClick={() => void power("stop")}>
            Stop
          </button>
          <button type="button" className="btn btn-ghost btn-sm" disabled={busy !== null || !running} onClick={() => void power("kill")}>
            Kill
          </button>
          <button type="button" className="btn btn-danger btn-sm" disabled={busy !== null} onClick={() => void onDelete()}>
            Delete
          </button>
        </div>
        {stats ? (
          <p className="small muted" style={{ marginTop: "0.75rem" }}>
            CPU {stats.cpu_percent.toFixed(1)}% · Memory{" "}
            {stats.memory_mb.toFixed(0)} MB ({stats.memory_percent.toFixed(1)}
            %) · Net ↓{stats.net_rx_mb.toFixed(1)} MB ↑{stats.net_tx_mb.toFixed(1)} MB
          </p>
        ) : (
          <p className="small muted" style={{ marginTop: "0.75rem" }}>
            Stats appear once the container is running.
          </p>
        )}
      </section>

      <GitDeployPanel app={appItem} />

      <section className="card" aria-label="Connection info">
        <h2>{t("apps.connect")}</h2>
        {domains.length > 0 ? (
          <ul className="plain-list">
            {domains.map((domain) => (
              <li key={domain.hostname}>
                <a
                  href={`https://${domain.hostname}`}
                  target="_blank"
                  rel="noreferrer"
                  className="mono"
                >
                  https://{domain.hostname}
                </a>{" "}
                <span className="badge badge-muted">{domain.status}</span>
              </li>
            ))}
          </ul>
        ) : null}
        {publicHost ? (
          <p>
            Public address: <span className="mono">{publicHost}</span>
            {appItem.category === "database" ? (
              <span className="muted small">
                {" "}— use the credentials shown once when the app was created.
              </span>
            ) : null}
          </p>
        ) : null}
        {domains.length === 0 && !publicHost ? (
          <p className="muted">
            This app is only reachable from your other apps on the same VPS
            (container port <span className="mono">{appItem.port}</span>).
            Attach a domain below for HTTPS access, or enable the public
            port to reach it by IP.
          </p>
        ) : null}
        <label className="toggle-row" style={{ marginTop: "0.5rem" }}>
          <input
            type="checkbox"
            checked={Boolean(appItem.public_port)}
            disabled={busy !== null}
            onChange={(event) => void onTogglePublicPort(event.target.checked)}
          />
          <span>
            <strong>Public port</strong>
            <span className="field-hint">
              {appItem.public_port
                ? `Exposed on ${publicHost ?? `port ${appItem.public_port}`}. Changing this recreates the container.`
                : "Expose this app on your VPS public IP. Changing this recreates the container."}
            </span>
          </span>
        </label>
      </section>

      <section className="card" aria-label="Live logs">
        <h2>{t("apps.logs")}</h2>
        <div
          className="console-box mono"
          ref={consoleRef}
          role="log"
          aria-live="polite"
          onScroll={(e) => {
            const el = e.currentTarget;
            consoleAtBottomRef.current =
              el.scrollHeight - el.scrollTop - el.clientHeight < 40;
          }}
        >
          {lines.length === 0 ? (
            <span className="muted">Waiting for log output…</span>
          ) : (
            lines.map((line, i) => <div key={i}>{line}</div>)
          )}
        </div>
        <form className="console-input-row" onSubmit={sendCommand}>
          <input
            className="input mono"
            value={command}
            onChange={(e) => setCommand(e.target.value)}
            placeholder={
              connected
                ? "Send a command to the container"
                : "Disconnected — reconnecting, input is disabled"
            }
            aria-label="Console command"
            aria-describedby="console-connection-state"
            disabled={!connected}
          />
          <button type="submit" className="btn btn-primary" disabled={!connected || !command.trim()}>
            Send
          </button>
        </form>
        <p id="console-connection-state" className="small muted" role="status">
          {connected
            ? "Console connected."
            : "Console disconnected — reconnecting automatically. Commands are not queued; input unlocks when the connection is back."}
        </p>
      </section>

      <section className="card" aria-label="Domains">
        <h2>{t("apps.domains")}</h2>
        {domains.length === 0 ? (
          <p className="muted">No domain attached yet.</p>
        ) : (
          <div className="table-wrap" style={{ marginBottom: "1rem" }}>
            <table>
              <thead>
                <tr>
                  <th scope="col">Hostname</th>
                  <th scope="col">Status</th>
                  <th scope="col" aria-label="Actions" />
                </tr>
              </thead>
              <tbody>
                {domains.map((domain) => (
                  <tr key={domain.hostname}>
                    <td className="mono">
                      <a
                        href={`https://${domain.hostname}`}
                        target="_blank"
                        rel="noreferrer"
                      >
                        {domain.hostname}
                      </a>
                    </td>
                    <td>
                      <span className="badge badge-muted">{domain.status}</span>
                    </td>
                    <td>
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        disabled={busy !== null}
                        onClick={() => void onDetachDomain(domain.hostname)}
                      >
                        Detach
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <form className="inline-form" onSubmit={onAttachDomain}>
          <div className="field">
            <label htmlFor="attach-domain">Attach a domain</label>
            <input
              id="attach-domain"
              className="input mono"
              value={newDomain}
              onChange={(event) => setNewDomain(event.target.value)}
              onBlur={(event) => setNewDomain(normalizeDomain(event.target.value))}
              placeholder="e.g. blog.example.com"
              required
            />
          </div>
          <button
            type="submit"
            className="btn btn-primary"
            disabled={busy !== null || !newDomain.trim()}
          >
            {busy === "domain-add" ? "Attaching…" : "Attach domain"}
          </button>
        </form>
        {dns ? (
          <div style={{ marginTop: "1.25rem" }}>
            <DnsGuidancePanel dns={dns} onDismiss={() => setDns(null)} />
          </div>
        ) : null}
      </section>

      <section className="card" aria-label="Environment variables">
        <h2>{t("apps.env")}</h2>
        <p className="muted small">
          Saving recreates the container with the new values (brief
          downtime; data volume is kept).
        </p>
        <form className="form" onSubmit={onSaveEnv}>
          <EnvRowsEditor
            rows={envRows}
            onChange={(rows) => {
              setEnvRows(rows);
              setEnvDirty(true);
            }}
            idPrefix="app-env"
          />
          <div className="actions-row">
            <button
              type="submit"
              className="btn btn-primary"
              disabled={busy !== null || !envDirty}
            >
              {busy === "env" ? "Saving…" : "Save & recreate"}
            </button>
            {envDirty ? <span className="muted small">Unsaved changes</span> : null}
          </div>
        </form>
      </section>

      <MetricsPanel appId={id} />
      <FilesPanel appId={id} />
      <TerminalPanel appId={id} />
      <BackupsPanel appId={id} />
      <CronPanel appId={id} />
    </>
  );
}
