"use client";

import Link from "next/link";
import {
  useCallback,
  useEffect,
  useState,
  type FormEvent,
} from "react";
import { useAuth } from "@/lib/auth-context";
import {
  ApiError,
  createJoinToken,
  formatDateTime,
  nodes as fetchNodes,
  type JoinTokenResponse,
  type PanelNode,
} from "@/lib/api";

function statusDotClass(status: string): string {
  if (status === "online") return "status-dot status-dot-online";
  if (status === "offline") return "status-dot status-dot-offline";
  return "status-dot status-dot-pending";
}

function capacitySummary(node: PanelNode): string {
  const capacity = node.capacity;
  if (!capacity) return "—";
  const parts: string[] = [];
  if (typeof capacity.cpu_cores === "number") {
    parts.push(`${capacity.cpu_cores} vCPU`);
  }
  if (typeof capacity.memory_mb === "number") {
    parts.push(`${(capacity.memory_mb / 1024).toFixed(1)} GB RAM`);
  }
  if (typeof capacity.disk_mb === "number") {
    parts.push(`${(capacity.disk_mb / 1024).toFixed(1)} GB disk`);
  }
  return parts.length > 0 ? parts.join(" · ") : "—";
}

export default function NodesPage() {
  const { usage, refresh } = useAuth();
  const [nodeList, setNodeList] = useState<PanelNode[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);

  const [name, setName] = useState("");
  const [creating, setCreating] = useState(false);
  const [createError, setCreateError] = useState<ApiError | null>(null);
  const [joinResult, setJoinResult] = useState<JoinTokenResponse | null>(null);
  const [copied, setCopied] = useState(false);

  const load = useCallback(async (): Promise<void> => {
    try {
      const result = await fetchNodes();
      setNodeList(result.nodes);
      setLoadError(null);
    } catch (err) {
      setLoadError(
        err instanceof ApiError
          ? err.message
          : "Could not load your nodes. Please try again.",
      );
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  async function handleCreate(
    event: FormEvent<HTMLFormElement>,
  ): Promise<void> {
    event.preventDefault();
    setCreating(true);
    setCreateError(null);
    setJoinResult(null);
    setCopied(false);
    try {
      const result = await createJoinToken(name.trim());
      setJoinResult(result);
      setName("");
      // Usage may change once the agent connects; refresh counts and
      // the list so a pending node shows up if the API creates one.
      await Promise.all([load(), refresh()]);
    } catch (err) {
      setCreateError(
        err instanceof ApiError
          ? err
          : new ApiError("unknown_error", "Could not create a join token.", 0),
      );
    } finally {
      setCreating(false);
    }
  }

  async function handleCopy(): Promise<void> {
    if (!joinResult) return;
    try {
      await navigator.clipboard.writeText(joinResult.install_command);
      setCopied(true);
    } catch {
      // Clipboard can be unavailable (permissions / insecure context);
      // the command is visible and selectable as a fallback.
      setCopied(false);
    }
  }

  return (
    <>
      <div className="page-head">
        <h1>My Nodes</h1>
        <p>
          Your own machines running the Omeluvo Zone agent.
          {usage
            ? ` Using ${usage.nodes} of ${usage.node_limit} node slots on your plan.`
            : ""}
        </p>
      </div>

      <section className="card">
        <h2>Add a node</h2>
        <p className="muted">
          Name your machine, generate a one-time join token, then run the
          install command on that server. The agent connects back and the
          node appears below.
        </p>

        {createError ? (
          <div className="alert alert-error" role="alert">
            <p>{createError.message}</p>
            {createError.isPlanLimitExceeded ? (
              <p>
                You have reached your plan&apos;s node limit.{" "}
                <Link href="/dashboard/billing">Upgrade your plan</Link> to
                connect more nodes.
              </p>
            ) : null}
          </div>
        ) : null}

        <form className="inline-form" onSubmit={handleCreate}>
          <div className="field">
            <label htmlFor="node-name">Node name</label>
            <input
              id="node-name"
              className="input"
              type="text"
              required
              maxLength={64}
              value={name}
              onChange={(event) => setName(event.target.value)}
              placeholder="e.g. dhaka-vps-1"
            />
          </div>
          <button type="submit" className="btn btn-primary" disabled={creating}>
            {creating ? "Generating…" : "Generate install command"}
          </button>
        </form>

        {joinResult ? (
          <div style={{ marginTop: "1.4rem" }}>
            <div className="alert alert-success" role="status">
              Join token created for <strong>{joinResult.node_name}</strong>.
              Run this on your server — the token expires{" "}
              {formatDateTime(joinResult.expires_at)} and can only be used
              once, so keep it private.
            </div>
            <div className="code-block">
              <div className="code-block-head">
                <span className="mono">Install command</span>
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  onClick={handleCopy}
                >
                  {copied ? "Copied ✓" : "Copy"}
                </button>
              </div>
              <pre>{joinResult.install_command}</pre>
            </div>
            <p className="small muted" style={{ marginTop: "0.8rem" }}>
              After the agent starts, refresh this page — the node will show
              as online once its first heartbeat arrives.
            </p>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={() => {
                void load();
                void refresh();
              }}
            >
              Refresh node list
            </button>
          </div>
        ) : null}
      </section>

      {loadError ? (
        <div className="alert alert-error" role="alert" style={{ marginTop: "1.25rem" }}>
          {loadError}{" "}
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => void load()}>
            Retry
          </button>
        </div>
      ) : nodeList === null ? (
        <p className="muted" style={{ marginTop: "1.5rem" }} role="status">
          Loading nodes…
        </p>
      ) : nodeList.length === 0 ? (
        <section className="card empty-state" style={{ marginTop: "1.25rem" }}>
          <h2>No nodes connected yet</h2>
          <p>
            Generate an install command above and run it on your VPS or
            dedicated server to connect your first node.
          </p>
        </section>
      ) : (
        <div className="node-list" style={{ marginTop: "1.25rem" }}>
          {nodeList.map((node) => (
            <article className="card" key={node.id}>
              <div className="node-head">
                <span className={statusDotClass(node.status)} aria-hidden="true" />
                <h3>{node.name}</h3>
                <span className="badge">{node.status}</span>
              </div>
              <dl className="meta-grid">
                <div>
                  <dt>Hostname</dt>
                  <dd className="mono">{node.hostname ?? "—"}</dd>
                </div>
                <div>
                  <dt>OS / Arch</dt>
                  <dd>
                    {[node.os, node.arch].filter(Boolean).join(" / ") || "—"}
                  </dd>
                </div>
                <div>
                  <dt>Agent version</dt>
                  <dd className="mono">{node.agent_version ?? "—"}</dd>
                </div>
                <div>
                  <dt>Capacity</dt>
                  <dd>{capacitySummary(node)}</dd>
                </div>
                <div>
                  <dt>Last heartbeat</dt>
                  <dd>{formatDateTime(node.last_heartbeat_at)}</dd>
                </div>
                <div>
                  <dt>Added</dt>
                  <dd>{formatDateTime(node.created_at)}</dd>
                </div>
              </dl>
            </article>
          ))}
        </div>
      )}
    </>
  );
}
