"use client";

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
  consoleSocketUrl,
  deleteServer,
  server as fetchServer,
  serverPower,
  serverStats,
  type PanelServer,
  type PowerAction,
  type ServerStats,
} from "@/lib/api";

interface ConsoleEvent {
  type: string;
  event?: string;
  status?: string;
  line?: string;
  stats?: ServerStats;
}

export default function ServerDetailPage() {
  const params = useParams<{ id: string }>();
  const id = params.id;
  const router = useRouter();
  const [srv, setSrv] = useState<PanelServer | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [lines, setLines] = useState<string[]>([]);
  const [connected, setConnected] = useState(false);
  const [command, setCommand] = useState("");
  const [busy, setBusy] = useState<string | null>(null);
  const [stats, setStats] = useState<ServerStats | null>(null);
  const socketRef = useRef<WebSocket | null>(null);
  const consoleRef = useRef<HTMLDivElement | null>(null);

  const load = useCallback(async () => {
    try {
      const { server } = await fetchServer(id);
      setSrv(server);
      setError(null);
    } catch (err) {
      setError(
        err instanceof ApiError ? err.message : "Could not load this server.",
      );
    }
  }, [id]);

  useEffect(() => {
    void load();
  }, [load]);

  // Live console over WebSocket, with reconnect.
  useEffect(() => {
    let closed = false;
    let retry: ReturnType<typeof setTimeout> | null = null;
    function connect() {
      const ws = new WebSocket(consoleSocketUrl(id));
      socketRef.current = ws;
      ws.onopen = () => setConnected(true);
      ws.onmessage = (event) => {
        try {
          const msg = JSON.parse(String(event.data)) as ConsoleEvent;
          if (msg.event === "console" && msg.line !== undefined) {
            setLines((prev) => [...prev.slice(-499), msg.line as string]);
          } else if (msg.event === "status" && msg.status) {
            setSrv((prev) => (prev ? { ...prev, status: msg.status as string } : prev));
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
    connect();
    return () => {
      closed = true;
      if (retry) clearTimeout(retry);
      socketRef.current?.close();
    };
  }, [id]);

  // Poll stats (also nudges the agent for a fresh snapshot).
  useEffect(() => {
    let cancelled = false;
    async function poll() {
      try {
        const result = await serverStats(id);
        if (!cancelled && result.stats) setStats(result.stats);
      } catch {
        // Stats are best-effort.
      }
    }
    void poll();
    const timer = setInterval(() => void poll(), 5000);
    return () => {
      cancelled = true;
      clearInterval(timer);
    };
  }, [id]);

  useEffect(() => {
    const el = consoleRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [lines]);

  async function power(action: PowerAction) {
    setBusy(action);
    setError(null);
    try {
      const { server } = await serverPower(id, action);
      setSrv(server);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Power action failed.");
    } finally {
      setBusy(null);
    }
  }

  async function onDelete() {
    if (!window.confirm("Delete this server and its world data volume? This cannot be undone.")) {
      return;
    }
    setBusy("delete");
    try {
      await deleteServer(id);
      router.push("/dashboard/servers");
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Delete failed.");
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

  if (!srv) {
    return (
      <>
        <div className="page-head">
          <h1>Server</h1>
        </div>
        {error ? (
          <div className="alert alert-error" role="alert">
            {error}
          </div>
        ) : (
          <p className="muted" role="status">
            Loading server…
          </p>
        )}
      </>
    );
  }

  const running = srv.status === "online" || srv.status === "starting";

  return (
    <>
      <div className="page-head">
        <h1>{srv.name}</h1>
        <p>
          <Link href="/dashboard/servers">Servers</Link> · {srv.template_slug}{" "}
          on {srv.node_name ?? "your node"} · port{" "}
          <span className="mono">
            {srv.port}/{srv.protocol}
          </span>{" "}
          · {srv.memory_mb} MB
        </p>
      </div>

      {error ? (
        <div className="alert alert-error" role="alert">
          {error}
        </div>
      ) : null}

      <section className="card">
        <div className="actions-row" style={{ alignItems: "center" }}>
          <span className={`badge ${srv.status === "online" ? "badge-online" : srv.status === "error" ? "badge-error" : "badge-muted"}`}>
            {srv.status}
          </span>
          <span className="muted small">
            console {connected ? "connected" : "reconnecting…"}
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

      <section className="card" aria-label="Live console">
        <h2>Console</h2>
        <div className="console-box mono" ref={consoleRef} role="log" aria-live="polite">
          {lines.length === 0 ? (
            <span className="muted">Waiting for console output…</span>
          ) : (
            lines.map((line, i) => <div key={i}>{line}</div>)
          )}
        </div>
        <form className="console-input-row" onSubmit={sendCommand}>
          <input
            className="input mono"
            value={command}
            onChange={(e) => setCommand(e.target.value)}
            placeholder="Type a server command, e.g. say hello"
            aria-label="Console command"
            disabled={!connected}
          />
          <button type="submit" className="btn btn-primary" disabled={!connected || !command.trim()}>
            Send
          </button>
        </form>
      </section>
    </>
  );
}
