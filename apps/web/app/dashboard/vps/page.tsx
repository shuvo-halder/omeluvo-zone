"use client";

/**
 * My VPS — the customer's own machines (nodes) running the agent.
 * Same join-token / install-command flow as the old Nodes page,
 * re-labelled for Phase 2; shows the public IP when the API has it.
 */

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
  vps as fetchVps,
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

export default function VpsPage() {
  const { usage, refresh } = useAuth();
  const [vpsList, setVpsList] = useState<PanelNode[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);

  const [name, setName] = useState("");
  const [creating, setCreating] = useState(false);
  const [createError, setCreateError] = useState<ApiError | null>(null);
  const [joinResult, setJoinResult] = useState<JoinTokenResponse | null>(null);
  const [copied, setCopied] = useState(false);

  const load = useCallback(async (): Promise<void> => {
    try {
      const result = await fetchVps();
      setVpsList(result.vps ?? result.nodes ?? []);
      setLoadError(null);
    } catch (err) {
      setLoadError(
        err instanceof ApiError
          ? err.message
          : "Could not load your VPS list. Please try again.",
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
      // the list so a pending VPS shows up if the API creates one.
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

  const vpsUsed = usage?.vps ?? usage?.nodes;
  const vpsLimit = usage?.vps_limit ?? usage?.node_limit;

  return (
    <>
      <div className="page-head">
        <h1>My VPS</h1>
        <p>
          Your own servers running the Omeluvo Zone agent — deploy apps onto
          them from the <Link href="/dashboard/apps">app store</Link>.
          {usage
            ? ` Using ${vpsUsed} of ${vpsLimit} VPS slots on your plan.`
            : ""}
        </p>
      </div>

      <section className="card">
        <h2>Add a VPS</h2>
        <p className="muted">
          Name your server, generate a one-time join token, then run the
          install command on that VPS. The agent connects back and the VPS
          appears below.
        </p>

        {createError ? (
          <div className="alert alert-error" role="alert">
            <p>{createError.message}</p>
            {createError.isPlanLimitExceeded ? (
              <p>
                You have reached your plan&apos;s VPS limit.{" "}
                <Link href="/dashboard/billing">Upgrade your plan</Link> to
                connect more VPS.
              </p>
            ) : null}
          </div>
        ) : null}

        <form className="inline-form" onSubmit={handleCreate}>
          <div className="field">
            <label htmlFor="vps-name">VPS name</label>
            <input
              id="vps-name"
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
              Run this on your VPS — the token expires{" "}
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
              After the agent starts, refresh this page — the VPS will show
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
              Refresh VPS list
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
      ) : vpsList === null ? (
        <p className="muted" style={{ marginTop: "1.5rem" }} role="status">
          Loading your VPS…
        </p>
      ) : vpsList.length === 0 ? (
        <section className="card empty-state" style={{ marginTop: "1.25rem" }}>
          <h2>No VPS connected yet</h2>
          <p>
            Generate an install command above and run it on your VPS or
            dedicated server to connect your first machine.
          </p>
        </section>
      ) : (
        <div className="node-list" style={{ marginTop: "1.25rem" }}>
          {vpsList.map((node) => (
            <article className="card" key={node.id}>
              <div className="node-head">
                <span className={statusDotClass(node.status)} aria-hidden="true" />
                <h3>{node.name}</h3>
                <span className="badge">{node.status}</span>
                {node.public_ip ? (
                  <span className="badge badge-muted mono">{node.public_ip}</span>
                ) : null}
              </div>
              <dl className="meta-grid">
                <div>
                  <dt>Public IP</dt>
                  <dd className="mono">{node.public_ip ?? "—"}</dd>
                </div>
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
