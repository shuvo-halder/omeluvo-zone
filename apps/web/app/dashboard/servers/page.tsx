"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import {
  useCallback,
  useEffect,
  useState,
  type FormEvent,
} from "react";
import { useAuth } from "@/lib/auth-context";
import {
  ApiError,
  createServer,
  formatDateTime,
  nodes as fetchNodes,
  servers as fetchServers,
  templates as fetchTemplates,
  type PanelNode,
  type PanelServer,
  type PanelTemplate,
} from "@/lib/api";

function statusBadge(status: string): string {
  if (status === "online") return "badge badge-online";
  if (status === "error") return "badge badge-error";
  if (status === "offline") return "badge badge-muted";
  return "badge badge-pending";
}

export default function ServersPage() {
  const router = useRouter();
  const { usage, refresh } = useAuth();
  const [serverList, setServerList] = useState<PanelServer[] | null>(null);
  const [nodeList, setNodeList] = useState<PanelNode[]>([]);
  const [templateList, setTemplateList] = useState<PanelTemplate[]>([]);
  const [error, setError] = useState<string | null>(null);

  const [showWizard, setShowWizard] = useState(false);
  const [name, setName] = useState("");
  const [nodeId, setNodeId] = useState("");
  const [templateSlug, setTemplateSlug] = useState("minecraft-java");
  const [memoryMb, setMemoryMb] = useState(2048);
  const [creating, setCreating] = useState(false);
  const [createError, setCreateError] = useState<string | null>(null);

  const load = useCallback(async () => {
    try {
      const [srv, nod, tpl] = await Promise.all([
        fetchServers(),
        fetchNodes(),
        fetchTemplates(),
      ]);
      setServerList(srv.servers);
      setNodeList(nod.nodes);
      setTemplateList(tpl.templates);
      setError(null);
      const online = nod.nodes.find((n) => n.status === "online");
      setNodeId((prev) => prev || online?.id || nod.nodes[0]?.id || "");
      if (tpl.templates[0]) {
        setTemplateSlug((prev) => prev || tpl.templates[0].slug);
      }
    } catch (err) {
      setError(
        err instanceof ApiError
          ? err.message
          : "Could not load your servers. Please try again.",
      );
    }
  }, []);

  useEffect(() => {
    void load();
    const timer = setInterval(() => void load(), 10000);
    return () => clearInterval(timer);
  }, [load]);

  const onlineNodes = nodeList.filter((n) => n.status === "online");
  const atLimit =
    usage !== null && usage.servers >= usage.server_limit;

  async function onCreate(event: FormEvent) {
    event.preventDefault();
    setCreating(true);
    setCreateError(null);
    try {
      const { server } = await createServer({
        name: name.trim(),
        node_id: nodeId,
        template_slug: templateSlug,
        memory_mb: memoryMb,
      });
      await refresh();
      router.push(`/dashboard/servers/${server.id}`);
    } catch (err) {
      setCreateError(
        err instanceof ApiError
          ? err.message
          : "Could not create the server. Please try again.",
      );
      setCreating(false);
    }
  }

  return (
    <>
      <div className="page-head">
        <h1>Servers</h1>
        <p>
          Game servers running on your connected nodes
          {usage
            ? ` — ${usage.servers} of ${usage.server_limit} on your plan.`
            : "."}
        </p>
      </div>

      {error ? (
        <div className="alert alert-error" role="alert">
          {error}
        </div>
      ) : null}

      <div className="actions-row" style={{ marginBottom: "1rem" }}>
        <button
          type="button"
          className="btn btn-primary"
          disabled={atLimit || onlineNodes.length === 0}
          onClick={() => setShowWizard((v) => !v)}
        >
          {showWizard ? "Cancel" : "Create server"}
        </button>
        {atLimit ? (
          <span className="badge badge-muted">
            Plan server limit reached — upgrade for more
          </span>
        ) : onlineNodes.length === 0 ? (
          <span className="muted small">
            No online node — <Link href="/dashboard/nodes">connect a VPS</Link>{" "}
            first.
          </span>
        ) : null}
      </div>

      {showWizard ? (
        <section className="card" aria-label="Create server">
          <h2>Create a server</h2>
          {createError ? (
            <div className="alert alert-error" role="alert">
              {createError}
            </div>
          ) : null}
          <form className="form" onSubmit={onCreate}>
            <div className="field">
              <label htmlFor="srv-name">Server name</label>
              <input
                id="srv-name"
                className="input"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="Survival SMP"
                required
                maxLength={64}
              />
            </div>
            <div className="field">
              <label htmlFor="srv-node">Node (your VPS)</label>
              <select
                id="srv-node"
                className="input"
                value={nodeId}
                onChange={(e) => setNodeId(e.target.value)}
                required
              >
                {nodeList.map((n) => (
                  <option key={n.id} value={n.id} disabled={n.status !== "online"}>
                    {n.name} ({n.status})
                  </option>
                ))}
              </select>
            </div>
            <div className="field">
              <label htmlFor="srv-template">Template</label>
              <select
                id="srv-template"
                className="input"
                value={templateSlug}
                onChange={(e) => setTemplateSlug(e.target.value)}
                required
              >
                {templateList.map((t) => (
                  <option key={t.slug} value={t.slug}>
                    {t.name} — port {t.default_port} (auto-assigned if taken)
                  </option>
                ))}
              </select>
              <p className="field-hint">
                {templateList.find((t) => t.slug === templateSlug)?.description}
              </p>
            </div>
            <div className="field">
              <label htmlFor="srv-memory">Memory (MB)</label>
              <input
                id="srv-memory"
                className="input"
                type="number"
                min={512}
                max={65536}
                step={512}
                value={memoryMb}
                onChange={(e) => setMemoryMb(Number(e.target.value))}
                required
              />
              <p className="field-hint">
                Container memory limit on your node. 2048 MB suits a small
                Minecraft server.
              </p>
            </div>
            <button
              type="submit"
              className="btn btn-primary"
              disabled={creating || !name.trim() || !nodeId}
            >
              {creating ? "Creating…" : "Create server"}
            </button>
          </form>
        </section>
      ) : null}

      {serverList === null ? (
        <p className="muted" role="status">
          Loading servers…
        </p>
      ) : serverList.length === 0 ? (
        <section className="card empty-state">
          <h2>No servers yet</h2>
          <p>
            Deploy your first Minecraft server onto your own VPS — it stays
            your hardware, Omeluvo Zone just runs the panel.
          </p>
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
                  <th scope="col">Address port</th>
                  <th scope="col">Memory</th>
                  <th scope="col">Created</th>
                </tr>
              </thead>
              <tbody>
                {serverList.map((server) => (
                  <tr key={server.id}>
                    <td>
                      <Link href={`/dashboard/servers/${server.id}`}>
                        {server.name}
                      </Link>
                    </td>
                    <td>
                      <span className={statusBadge(server.status)}>
                        {server.status}
                      </span>
                    </td>
                    <td>{server.node_name ?? "—"}</td>
                    <td className="mono">
                      {server.port}/{server.protocol}
                    </td>
                    <td>{server.memory_mb} MB</td>
                    <td>{formatDateTime(server.created_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}
    </>
  );
}
