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
import { useT } from "@/lib/i18n";
import { useVisiblePolling } from "@/lib/useVisiblePolling";
import HostToolsPanel from "@/components/HostToolsPanel";
import { useConfirm } from "@/components/ui";
import {
  ApiError,
  createJoinToken,
  formatDateTime,
  revokeAgentToken,
  rotateAgentToken,
  updateAgent,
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
  const { t } = useT();
  const confirm = useConfirm();
  const { usage, refresh } = useAuth();
  const [vpsList, setVpsList] = useState<PanelNode[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);

  const [name, setName] = useState("");
  const [creating, setCreating] = useState(false);
  const [createError, setCreateError] = useState<ApiError | null>(null);
  const [joinResult, setJoinResult] = useState<JoinTokenResponse | null>(null);
  const [copied, setCopied] = useState(false);
  // Agent-token rotate/revoke (audit #8).
  const [tokenBusy, setTokenBusy] = useState<string | null>(null);
  const [tokenError, setTokenError] = useState<string | null>(null);
  const [rotated, setRotated] = useState<{
    nodeId: string;
    token: string;
    instructions: string;
  } | null>(null);
  // Agent auto-update.
  const [updateBusy, setUpdateBusy] = useState<string | null>(null);
  const [updateMsg, setUpdateMsg] = useState<string | null>(null);

  const load = useCallback(async (quiet = false): Promise<void> => {
    try {
      const result = await fetchVps();
      setVpsList(result.vps ?? result.nodes ?? []);
      setLoadError(null);
    } catch (err) {
      // Quiet (poll) failures keep the last good list on screen.
      if (!quiet) {
        setLoadError(
          err instanceof ApiError
            ? err.message
            : "Could not load your VPS list. Please try again.",
        );
      }
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  // Issue #68: keep agent online/offline state fresh without a manual
  // refresh; pauses while the tab is hidden.
  useVisiblePolling(() => load(true), 20_000);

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

  async function handleRotateToken(node: PanelNode): Promise<void> {
    if (
      !(await confirm({ message: `Rotate the agent token for ${node.name}? The current token stops working immediately and the agent is disconnected until you put the new token on the VPS.`, danger: true }))
    ) {
      return;
    }
    setTokenBusy(node.id);
    setTokenError(null);
    setRotated(null);
    try {
      const result = await rotateAgentToken(node.id);
      setRotated({
        nodeId: node.id,
        token: result.agent_token,
        instructions: result.instructions,
      });
      await load();
    } catch (err) {
      setTokenError(
        err instanceof ApiError ? err.message : "Could not rotate the token.",
      );
    } finally {
      setTokenBusy(null);
    }
  }

  async function handleRevokeToken(node: PanelNode): Promise<void> {
    if (
      !(await confirm({ message: `Revoke the agent token for ${node.name}? The agent is disconnected and cannot reconnect until you rotate the token or re-join the VPS. Apps keep running.`, danger: true }))
    ) {
      return;
    }
    setTokenBusy(node.id);
    setTokenError(null);
    setRotated(null);
    try {
      await revokeAgentToken(node.id);
      await load();
    } catch (err) {
      setTokenError(
        err instanceof ApiError ? err.message : "Could not revoke the token.",
      );
    } finally {
      setTokenBusy(null);
    }
  }

  async function handleUpdateAgent(node: PanelNode): Promise<void> {
    const target = node.latest_agent_version
      ? ` to ${node.latest_agent_version}`
      : "";
    if (
      !(await confirm({ message: `Update the agent on ${node.name}${target}? The agent downloads the new binary, verifies its checksum, restarts and reconnects. Your apps keep running.`, danger: true }))
    ) {
      return;
    }
    setUpdateBusy(node.id);
    setUpdateMsg(null);
    setTokenError(null);
    try {
      const result = await updateAgent(node.id);
      setUpdateMsg(
        `Update to ${result.version} sent to ${node.name}. The agent will restart and reconnect — refresh in a minute to see the new version.`,
      );
    } catch (err) {
      setTokenError(
        err instanceof ApiError ? err.message : "Could not start the agent update.",
      );
    } finally {
      setUpdateBusy(null);
    }
  }

  const vpsUsed = usage?.vps ?? usage?.nodes;
  const vpsLimit = usage?.vps_limit ?? usage?.node_limit;

  return (
    <>
      <div className="page-head">
        <h1>{t("vps.title")}</h1>
        <p>
          Your own servers running the Omeluvo Zone agent — deploy apps onto
          them from the <Link href="/dashboard/apps">app store</Link>.
          {usage
            ? ` Using ${vpsUsed} of ${vpsLimit} VPS slots on your plan.`
            : ""}
        </p>
      </div>

      <section className="card">
        <h2>{t("vps.add")}</h2>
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
            {creating ? t("common.loading") : t("vps.generateToken")}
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
                <span className="mono">{t("vps.installCommand")}</span>
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  onClick={handleCopy}
                >
                  {copied ? `${t("vps.copied")} ✓` : t("vps.copy")}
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
          <h2>{t("vps.none")}</h2>
          <p>
            Generate an install command above and run it on your VPS or
            dedicated server to connect your first machine.
          </p>
        </section>
      ) : (
        <>
        {tokenError ? (
          <div className="alert alert-error" role="alert" style={{ marginTop: "1.25rem" }}>
            {tokenError}
          </div>
        ) : null}
        {updateMsg ? (
          <div className="alert alert-success" role="status" style={{ marginTop: "1.25rem" }}>
            {updateMsg}
          </div>
        ) : null}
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
                {node.agent_token_revoked ? (
                  <span className="badge">agent token revoked</span>
                ) : null}
                {node.shared ? (
                  <span className="badge">shared · {node.role}</span>
                ) : null}
                {node.agent_update_available ? (
                  <span className="badge">
                    agent update {node.latest_agent_version} available
                  </span>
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
              <div style={{ marginTop: "1rem", display: "flex", gap: "0.5rem", flexWrap: "wrap" }}>
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  disabled={tokenBusy === node.id}
                  onClick={() => void handleRotateToken(node)}
                >
                  Rotate agent token
                </button>
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  disabled={tokenBusy === node.id || node.agent_token_revoked}
                  onClick={() => void handleRevokeToken(node)}
                >
                  Revoke agent token
                </button>
                {!node.role || node.role === "owner" || node.role === "admin" ? (
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    disabled={updateBusy === node.id || node.status !== "online"}
                    onClick={() => void handleUpdateAgent(node)}
                  >
                    {updateBusy === node.id
                      ? "Sending update…"
                      : node.agent_update_available
                        ? `Update agent to ${node.latest_agent_version}`
                        : "Update agent"}
                  </button>
                ) : null}
              </div>
              <HostToolsPanel node={node} />
              {rotated?.nodeId === node.id ? (
                <div style={{ marginTop: "1rem" }}>
                  <div className="alert alert-success" role="status">
                    New agent token for <strong>{node.name}</strong> — shown
                    once. {rotated.instructions}
                  </div>
                  <div className="code-block">
                    <pre>{rotated.token}</pre>
                  </div>
                </div>
              ) : null}
            </article>
          ))}
        </div>
        </>
      )}
    </>
  );
}
