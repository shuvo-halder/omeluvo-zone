"use client";

/**
 * Apps — one-click app store (catalog from GET /templates) + create
 * wizard + the customer's existing apps. Deploying runs the app as a
 * container on one of the customer's own VPS.
 */

import Link from "next/link";
import { useRouter } from "next/navigation";
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type FormEvent,
} from "react";
import { useAuth } from "@/lib/auth-context";
import { useT } from "@/lib/i18n";
import { useVisiblePolling } from "@/lib/useVisiblePolling";
import {
  ApiError,
  appPower,
  apps as fetchApps,
  createApp,
  formatDateTime,
  normalizeDomain,
  templates as fetchTemplates,
  vps as fetchVps,
  type CreateAppInput,
  type CreateAppResponse,
  type PanelApp,
  type PanelNode,
  type PanelTemplate,
} from "@/lib/api";
import {
  CredentialsOncePanel,
  DnsGuidancePanel,
  EnvRowsEditor,
  rowsToEnv,
  statusBadgeClass,
  type EnvRow,
} from "@/components/AppPanels";
import { SkeletonRows, StatusBadge, useConfirm, useToast } from "@/components/ui";

const CATEGORIES: { slug: string; label: string; plural: string }[] = [
  { slug: "website", label: "Website", plural: "Websites" },
  { slug: "app", label: "App", plural: "Apps" },
  { slug: "database", label: "Database", plural: "Databases" },
];

function categoryLabel(slug: string | null | undefined): string {
  return CATEGORIES.find((c) => c.slug === slug)?.label ?? slug ?? "App";
}

function formatRam(memoryMb: number | undefined): string {
  if (!memoryMb) return "—";
  return memoryMb >= 1024
    ? `${(memoryMb / 1024).toFixed(memoryMb % 1024 === 0 ? 0 : 1)} GB RAM`
    : `${memoryMb} MB RAM`;
}

type WizardTarget =
  | { kind: "template"; template: PanelTemplate }
  | { kind: "custom" };

export default function AppsPage() {
  const { t } = useT();
  const router = useRouter();
  const { usage, refresh } = useAuth();
  const [appList, setAppList] = useState<PanelApp[] | null>(null);
  const [vpsList, setVpsList] = useState<PanelNode[]>([]);
  const [templateList, setTemplateList] = useState<PanelTemplate[]>([]);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [filter, setFilter] = useState<string>("all");
  const [appSearch, setAppSearch] = useState("");
  const [powerBusy, setPowerBusy] = useState<string | null>(null);
  const toast = useToast();
  const confirm = useConfirm();

  async function quickPower(appItem: PanelApp, action: "start" | "stop" | "restart") {
    if (action === "stop") {
      const ok = await confirm({
        message: `Stop ${appItem.name}? Visitors will not be able to reach it until you start it again.`,
        confirmLabel: "Stop app",
        danger: true,
      });
      if (!ok) return;
    }
    setPowerBusy(appItem.id);
    try {
      await appPower(appItem.id, action);
      toast(`${appItem.name}: ${action} requested.`);
      await load();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Power action failed.", "error");
    } finally {
      setPowerBusy(null);
    }
  }

  const [wizard, setWizard] = useState<WizardTarget | null>(null);
  const [name, setName] = useState("");
  const [nodeId, setNodeId] = useState("");
  const [domain, setDomain] = useState("");
  const [publicPort, setPublicPort] = useState(false);
  const [memoryMb, setMemoryMb] = useState(512);
  const [envValues, setEnvValues] = useState<Record<string, string>>({});
  const [customImage, setCustomImage] = useState("");
  const [containerPort, setContainerPort] = useState(80);
  const [customRows, setCustomRows] = useState<EnvRow[]>([]);
  // Git deploy config (Node.js apps, audit #13).
  const [gitRepo, setGitRepo] = useState("");
  const [gitBranch, setGitBranch] = useState("main");
  const [gitBuild, setGitBuild] = useState("");
  const [gitStart, setGitStart] = useState("npm start");
  const [gitPort, setGitPort] = useState(3000);
  const [gitToken, setGitToken] = useState("");
  const [creating, setCreating] = useState(false);
  const [createError, setCreateError] = useState<ApiError | null>(null);
  const [created, setCreated] = useState<CreateAppResponse | null>(null);
  const [credsDismissed, setCredsDismissed] = useState(false);
  const [dnsDismissed, setDnsDismissed] = useState(false);
  const wizardRef = useRef<HTMLElement | null>(null);

  const load = useCallback(async () => {
    try {
      const [appResult, vpsResult, tplResult] = await Promise.all([
        fetchApps(),
        fetchVps(),
        fetchTemplates(),
      ]);
      setAppList(appResult.apps);
      const vpsNodes = vpsResult.vps ?? vpsResult.nodes ?? [];
      setVpsList(vpsNodes);
      setTemplateList(tplResult.templates);
      setLoadError(null);
      const online = vpsNodes.find((n) => n.status === "online");
      setNodeId((prev) => prev || online?.id || "");
    } catch (err) {
      setLoadError(
        err instanceof ApiError
          ? err.message
          : "Could not load your apps. Please try again.",
      );
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  // Issue #68: polling refetches ONLY the apps list (status changes),
  // not VPS/templates — those load once and on explicit actions.
  // Pauses while the tab is hidden.
  const pollApps = useCallback(async () => {
    try {
      const result = await fetchApps();
      setAppList(result.apps);
    } catch {
      // Keep the last good list; next tick retries.
    }
  }, []);
  useVisiblePolling(pollApps, 10_000);

  const onlineVps = vpsList.filter((n) => n.status === "online");
  const appsUsed = usage?.apps ?? usage?.servers;
  const appsLimit = usage?.app_limit ?? usage?.server_limit;
  const atLimit =
    usage !== null && appsUsed !== undefined && appsLimit !== undefined &&
    appsUsed >= appsLimit;

  function openWizard(target: WizardTarget): void {
    setWizard(target);
    setCreateError(null);
    setName("");
    setDomain("");
    setPublicPort(false);
    if (target.kind === "template") {
      setMemoryMb(target.template.default_memory_mb ?? 512);
      const defaults: Record<string, string> = {};
      for (const variable of target.template.variables ?? []) {
        if (!variable.generated) defaults[variable.key] = variable.default_value ?? "";
      }
      setEnvValues(defaults);
    } else {
      setMemoryMb(512);
      setCustomImage("");
      setContainerPort(80);
      setCustomRows([]);
    }
    // Let the wizard render, then bring it into view.
    requestAnimationFrame(() => {
      wizardRef.current?.scrollIntoView({ behavior: "smooth", block: "start" });
    });
  }

  async function onCreate(event: FormEvent): Promise<void> {
    event.preventDefault();
    if (!wizard) return;
    setCreating(true);
    setCreateError(null);
    setCreated(null);

    const input: CreateAppInput = {
      name: name.trim(),
      node_id: nodeId,
      memory_mb: memoryMb,
    };
    if (wizard.kind === "template") {
      input.template_slug = wizard.template.slug;
      if (wizard.template.needs_domain && domain.trim()) {
        input.domain = normalizeDomain(domain);
      }
      if (wizard.template.category === "database" && publicPort) {
        input.public_port = true;
      }
      if (wizard.template.slug === "node-app") {
        input.git = {
          repo_url: gitRepo.trim(),
          branch: gitBranch.trim() || "main",
          build_command: gitBuild.trim(),
          start_command: gitStart.trim(),
          port: gitPort,
          ...(gitToken.trim() ? { github_token: gitToken.trim() } : {}),
        };
      }
      const env: Record<string, string> = {};
      for (const [key, value] of Object.entries(envValues)) {
        if (value !== "") env[key] = value;
      }
      if (Object.keys(env).length > 0) input.env = env;
    } else {
      input.custom_image = customImage.trim();
      input.container_port = containerPort;
      if (domain.trim()) input.domain = normalizeDomain(domain);
      if (publicPort) input.public_port = true;
      const env = rowsToEnv(customRows);
      if (Object.keys(env).length > 0) input.env = env;
    }

    try {
      const result = await createApp(input);
      setWizard(null);
      await Promise.all([load(), refresh()]);
      if (result.credentials_once || result.dns) {
        // Credentials/DNS guidance must be seen before leaving the page.
        // Kept in memory only — never persisted.
        setCreated(result);
        setCredsDismissed(false);
        setDnsDismissed(false);
        window.scrollTo({ top: 0, behavior: "smooth" });
      } else {
        router.push(`/dashboard/apps/${result.app.id}`);
      }
    } catch (err) {
      setCreateError(
        err instanceof ApiError
          ? err
          : new ApiError("unknown_error", "Could not create the app. Please try again.", 0),
      );
    } finally {
      setCreating(false);
    }
  }

  const visibleTemplates =
    filter === "all"
      ? templateList
      : templateList.filter((t) => (t.category ?? "app") === filter);
  const groups =
    filter === "all"
      ? [
          ...CATEGORIES.map((c) => ({
            ...c,
            templates: templateList.filter((t) => t.category === c.slug),
          })).filter((g) => g.templates.length > 0),
          {
            slug: "other",
            label: "More",
            plural: "More",
            templates: templateList.filter(
              (t) => !CATEGORIES.some((c) => c.slug === t.category),
            ),
          },
        ].filter((g) => g.templates.length > 0)
      : [
          {
            slug: filter,
            label: categoryLabel(filter),
            plural: CATEGORIES.find((c) => c.slug === filter)?.plural ?? "Apps",
            templates: visibleTemplates,
          },
        ];

  const wizardTemplate = wizard?.kind === "template" ? wizard.template : null;
  const editableVars = (wizardTemplate?.variables ?? []).filter((v) => !v.generated);
  const generatedVars = (wizardTemplate?.variables ?? []).filter((v) => v.generated);

  return (
    <>
      <div className="page-head">
        <h1>{t("apps.title")}</h1>
        <p>
          One-click websites, apps and databases on your own VPS
          {usage ? ` — ${appsUsed} of ${appsLimit} apps on your plan.` : "."}
        </p>
      </div>

      {loadError ? (
        <div className="alert alert-error" role="alert">
          {loadError}{" "}
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => void load()}>
            Retry
          </button>
        </div>
      ) : null}

      {created?.credentials_once && !credsDismissed ? (
        <CredentialsOncePanel
          credentials={created.credentials_once}
          appId={created.app.id}
          appName={created.app.name}
          onDismiss={() => setCredsDismissed(true)}
        />
      ) : null}
      {created?.dns && !dnsDismissed ? (
        <section className="card" aria-label="DNS setup for your new app">
          <h2>{t("apps.pointDomain", { name: created.app.name })}</h2>
          <DnsGuidancePanel dns={created.dns} onDismiss={() => setDnsDismissed(true)} />
          <div className="actions-row" style={{ marginTop: "1rem" }}>
            <Link href={`/dashboard/apps/${created.app.id}`} className="btn btn-primary btn-sm">
              Open app
            </Link>
          </div>
        </section>
      ) : null}

      {atLimit ? (
        <div className="alert alert-info" role="status">
          You are using all {appsLimit} app slots on your plan.{" "}
          <Link href="/dashboard/billing">Upgrade your plan</Link> to deploy
          more apps.
        </div>
      ) : null}
      {onlineVps.length === 0 && appList !== null ? (
        <div className="alert alert-info" role="status">
          No online VPS — <Link href="/dashboard/vps">connect a VPS</Link>{" "}
          first, then deploy apps onto it.
        </div>
      ) : null}

      <section aria-label="App store">
        <div className="store-head">
          <h2>{t("apps.store")}</h2>
          <div className="filter-pills" role="group" aria-label="Filter by category">
            <button
              type="button"
              className={`filter-pill${filter === "all" ? " filter-pill-active" : ""}`}
              onClick={() => setFilter("all")}
            >
              All
            </button>
            {CATEGORIES.map((c) => (
              <button
                key={c.slug}
                type="button"
                className={`filter-pill${filter === c.slug ? " filter-pill-active" : ""}`}
                onClick={() => setFilter(c.slug)}
              >
                {c.plural}
              </button>
            ))}
          </div>
        </div>

        {wizard ? (
          <section className="card wizard" aria-label="Create app" ref={wizardRef}>
            <div className="code-block-head">
              <h2 style={{ margin: 0 }}>
                Deploy {wizardTemplate ? wizardTemplate.name : "custom image"}
              </h2>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => setWizard(null)}
              >
                Cancel
              </button>
            </div>
            {wizardTemplate ? (
              <p className="muted">{wizardTemplate.description}</p>
            ) : (
              <p className="muted">
                Run any public Docker image on your VPS.
              </p>
            )}

            {createError ? (
              <div className="alert alert-error" role="alert">
                <p>{createError.message}</p>
                {createError.isPlanLimitExceeded ? (
                  <p>
                    You have reached your plan&apos;s app limit.{" "}
                    <Link href="/dashboard/billing">Upgrade your plan</Link>{" "}
                    to deploy more apps.
                  </p>
                ) : null}
              </div>
            ) : null}

            <form className="form" onSubmit={onCreate}>
              <div className="form-grid">
                <div className="field">
                  <label htmlFor="app-name">App name</label>
                  <input
                    id="app-name"
                    className="input"
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder={wizardTemplate ? `My ${wizardTemplate.name}` : "My app"}
                    required
                    maxLength={64}
                  />
                </div>
                <div className="field">
                  <label htmlFor="app-vps">VPS</label>
                  <select
                    id="app-vps"
                    className="input"
                    value={nodeId}
                    onChange={(e) => setNodeId(e.target.value)}
                    required
                  >
                    <option value="" disabled>
                      {onlineVps.length === 0 ? "No online VPS" : "Choose a VPS"}
                    </option>
                    {vpsList.map((n) => (
                      <option key={n.id} value={n.id} disabled={n.status !== "online"}>
                        {n.name} ({n.status}){n.public_ip ? ` — ${n.public_ip}` : ""}
                      </option>
                    ))}
                  </select>
                </div>
                <div className="field">
                  <label htmlFor="app-memory">Memory (MB)</label>
                  <input
                    id="app-memory"
                    className="input"
                    type="number"
                    min={128}
                    max={65536}
                    step={128}
                    value={memoryMb}
                    onChange={(e) => setMemoryMb(Number(e.target.value))}
                    required
                  />
                  <p className="field-hint">Container memory limit on your VPS.</p>
                </div>

                {wizard?.kind === "custom" ? (
                  <>
                    <div className="field">
                      <label htmlFor="app-image">Docker image</label>
                      <input
                        id="app-image"
                        className="input mono"
                        value={customImage}
                        onChange={(e) => setCustomImage(e.target.value)}
                        placeholder="e.g. nginx:alpine"
                        required
                      />
                    </div>
                    <div className="field">
                      <label htmlFor="app-container-port">Container port</label>
                      <input
                        id="app-container-port"
                        className="input"
                        type="number"
                        min={1}
                        max={65535}
                        value={containerPort}
                        onChange={(e) => setContainerPort(Number(e.target.value))}
                        required
                      />
                      <p className="field-hint">Port your image listens on inside the container.</p>
                    </div>
                  </>
                ) : null}

                {wizardTemplate?.needs_domain || wizard?.kind === "custom" ? (
                  <div className="field">
                    <label htmlFor="app-domain">Domain (optional)</label>
                    <input
                      id="app-domain"
                      className="input mono"
                      value={domain}
                      onChange={(e) => setDomain(e.target.value)}
                      onBlur={(e) => setDomain(normalizeDomain(e.target.value))}
                      placeholder="e.g. blog.example.com"
                    />
                    <p className="field-hint">
                      We will show the DNS record to add. You can also attach
                      a domain later from the app page.
                    </p>
                  </div>
                ) : null}
              </div>

              {wizardTemplate?.slug === "node-app" ? (
                <fieldset className="env-fieldset">
                  <legend>Git deploy</legend>
                  <p className="field-hint">
                    Your git repository is cloned on your VPS and built
                    with Docker (a Dockerfile in the repo is used if
                    present, otherwise one is generated for Node 20).
                    Private GitHub repositories need a token below.
                  </p>
                  <div className="form-grid">
                    <div className="field">
                      <label htmlFor="git-repo">Repository URL (https)</label>
                      <input id="git-repo" className="input mono" value={gitRepo}
                        onChange={(e) => setGitRepo(e.target.value)}
                        placeholder="https://github.com/you/your-app.git" required />
                    </div>
                    <div className="field">
                      <label htmlFor="git-branch">Branch</label>
                      <input id="git-branch" className="input mono" value={gitBranch}
                        onChange={(e) => setGitBranch(e.target.value)} />
                    </div>
                    <div className="field">
                      <label htmlFor="git-build">Build command (optional)</label>
                      <input id="git-build" className="input mono" value={gitBuild}
                        onChange={(e) => setGitBuild(e.target.value)}
                        placeholder="npm run build" />
                    </div>
                    <div className="field">
                      <label htmlFor="git-start">Start command</label>
                      <input id="git-start" className="input mono" value={gitStart}
                        onChange={(e) => setGitStart(e.target.value)} />
                    </div>
                    <div className="field">
                      <label htmlFor="git-port">App port</label>
                      <input id="git-port" className="input mono" type="number" min={1} max={65535}
                        value={gitPort} onChange={(e) => setGitPort(Number(e.target.value))} />
                      <p className="field-hint">Your app must listen on $PORT.</p>
                    </div>
                    <div className="field">
                      <label htmlFor="git-token">GitHub token (private repo only)</label>
                      <input id="git-token" className="input mono" type="password"
                        autoComplete="off" value={gitToken}
                        onChange={(e) => setGitToken(e.target.value)}
                        placeholder="github_pat_…" />
                      <p className="field-hint">
                        Fine-grained personal access token with Contents:
                        read on this repository. Stored encrypted, never
                        shown again. Leave empty for public repos.
                      </p>
                    </div>
                  </div>
                </fieldset>
              ) : null}

              {wizardTemplate?.category === "database" || wizard?.kind === "custom" ? (
                <label className="toggle-row">
                  <input
                    type="checkbox"
                    checked={publicPort}
                    onChange={(e) => setPublicPort(e.target.checked)}
                  />
                  <span>
                    <strong>Public port</strong>
                    <span className="field-hint">
                      Expose on your VPS public IP so you can connect from
                      outside. Leave off to keep it reachable only from your
                      other apps on the same VPS.
                    </span>
                  </span>
                </label>
              ) : null}

              {editableVars.length > 0 ? (
                <fieldset className="env-fieldset">
                  <legend>Settings</legend>
                  <div className="form-grid">
                    {editableVars.map((variable) => (
                      <div className="field" key={variable.key}>
                        <label htmlFor={`env-${variable.key}`}>
                          {variable.label || variable.key}
                        </label>
                        <input
                          id={`env-${variable.key}`}
                          className="input mono"
                          type={variable.is_secret ? "password" : "text"}
                          value={envValues[variable.key] ?? ""}
                          onChange={(e) =>
                            setEnvValues((prev) => ({
                              ...prev,
                              [variable.key]: e.target.value,
                            }))
                          }
                          placeholder={variable.default_value || undefined}
                        />
                        <p className="field-hint mono">{variable.key}</p>
                      </div>
                    ))}
                  </div>
                </fieldset>
              ) : null}

              {generatedVars.length > 0 ? (
                <p className="field-hint">
                  {generatedVars.map((v) => v.label || v.key).join(", ")}{" "}
                  will be generated for you and shown once after creation —
                  save them then.
                </p>
              ) : null}

              {wizard?.kind === "custom" ? (
                <fieldset className="env-fieldset">
                  <legend>Environment variables</legend>
                  <EnvRowsEditor rows={customRows} onChange={setCustomRows} idPrefix="custom-env" />
                </fieldset>
              ) : null}

              <div className="actions-row">
                <button
                  type="submit"
                  className="btn btn-primary"
                  disabled={
                    creating ||
                    !name.trim() ||
                    !nodeId ||
                    (wizard?.kind === "custom" && !customImage.trim()) ||
                    (wizardTemplate?.slug === "node-app" && !gitRepo.trim())
                  }
                >
                  {creating ? "Deploying…" : "Deploy app"}
                </button>
                {onlineVps.length === 0 ? (
                  <span className="muted small">
                    Connect an online VPS first —{" "}
                    <Link href="/dashboard/vps">My VPS</Link>
                  </span>
                ) : null}
              </div>
            </form>
          </section>
        ) : null}

        {appList === null && templateList.length === 0 ? (
          <p className="muted" role="status">Loading app store…</p>
        ) : groups.every((g) => g.templates.length === 0) ? (
          <section className="card empty-state">
            <h3>No apps in this category yet</h3>
            <p>Try another category, or deploy a custom Docker image below.</p>
          </section>
        ) : (
          groups.map((group) => (
            <div key={group.slug} className="catalog-group">
              {filter === "all" ? <h3 className="catalog-heading">{group.plural}</h3> : null}
              <div className="catalog-grid">
                {group.templates.map((template) => (
                  <article
                    className="card catalog-card"
                    key={template.slug}
                    onClick={() => openWizard({ kind: "template", template })}
                  >
                    <div className="node-head">
                      <h3>{template.name}</h3>
                      <span className="badge">{categoryLabel(template.category)}</span>
                    </div>
                    <p className="muted small catalog-desc">{template.description}</p>
                    <p className="small muted">
                      {formatRam(template.default_memory_mb)}
                      {template.needs_domain ? " · needs a domain" : ""}
                      {template.default_port ? ` · port ${template.default_port}` : ""}
                    </p>
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      onClick={(event) => {
                        event.stopPropagation();
                        openWizard({ kind: "template", template });
                      }}
                    >
                      Deploy
                    </button>
                  </article>
                ))}
              </div>
            </div>
          ))
        )}

        <div className="catalog-grid" style={{ marginTop: "1.25rem" }}>
          <article
            className="card catalog-card"
            onClick={() => openWizard({ kind: "custom" })}
          >
            <div className="node-head">
              <h3>Custom Docker image</h3>
              <span className="badge badge-muted">advanced</span>
            </div>
            <p className="muted small catalog-desc">
              Run any public Docker image with your own port and environment
              variables.
            </p>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={(event) => {
                event.stopPropagation();
                openWizard({ kind: "custom" });
              }}
            >
              Deploy custom image
            </button>
          </article>
        </div>
      </section>

      <section aria-label="Your apps" style={{ marginTop: "2rem" }}>
        <h2>{t("apps.yours")}</h2>
        {appList !== null && appList.length > 0 ? (
          <p>
            <input
              className="input"
              type="search"
              value={appSearch}
              onChange={(e) => setAppSearch(e.target.value)}
              placeholder={t("apps.searchApps")}
              aria-label={t("apps.searchApps")}
              style={{ maxWidth: 360 }}
            />
          </p>
        ) : null}
        {appList === null ? (
          <SkeletonRows count={4} />
        ) : appList.length === 0 ? (
          <section className="card empty-state">
            <h3>No apps yet</h3>
            <p>
              Pick something from the app store above and deploy it onto your
              VPS in one click.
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
                    <th scope="col">Domain</th>
                    <th scope="col">VPS</th>
                    <th scope="col">Port</th>
                    <th scope="col">Memory</th>
                    <th scope="col">Created</th>
                    <th scope="col">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {appList
                    .filter((a) =>
                      `${a.name} ${a.template_slug ?? ""} ${a.status} ${a.node_name ?? ""}`
                        .toLowerCase()
                        .includes(appSearch.trim().toLowerCase()),
                    )
                    .map((appItem) => {
                    const firstDomain = appItem.domains?.[0];
                    return (
                      <tr key={appItem.id}>
                        <td>
                          <Link href={`/dashboard/apps/${appItem.id}`}>
                            {appItem.name}
                          </Link>
                          {appItem.template_slug ? (
                            <div className="small muted mono">{appItem.template_slug}</div>
                          ) : null}
                        </td>
                        <td>
                          <span className={statusBadgeClass(appItem.status)}>
                            {appItem.status}
                          </span>
                        </td>
                        <td className="mono">
                          {firstDomain ? (
                            <a
                              href={`https://${firstDomain.hostname}`}
                              target="_blank"
                              rel="noreferrer"
                            >
                              {firstDomain.hostname}
                            </a>
                          ) : (
                            "—"
                          )}
                        </td>
                        <td>{appItem.node_name ?? "—"}</td>
                        <td className="mono">
                          {appItem.public_port
                            ? `${appItem.node_public_ip ?? ""}:${appItem.public_port}`
                            : appItem.port}
                        </td>
                        <td>{formatRam(appItem.memory_mb)}</td>
                        <td>{formatDateTime(appItem.created_at)}</td>
                        <td>
                          <div className="actions-row" style={{ flexWrap: "nowrap" }}>
                            {appItem.status === "online" || appItem.status === "running" ? (
                              <>
                                <button type="button" className="btn btn-ghost btn-sm" disabled={powerBusy === appItem.id}
                                  onClick={() => void quickPower(appItem, "restart")}>Restart</button>
                                <button type="button" className="btn btn-ghost btn-sm" disabled={powerBusy === appItem.id}
                                  onClick={() => void quickPower(appItem, "stop")}>Stop</button>
                              </>
                            ) : (
                              <button type="button" className="btn btn-ghost btn-sm" disabled={powerBusy === appItem.id}
                                onClick={() => void quickPower(appItem, "start")}>Start</button>
                            )}
                            {firstDomain ? (
                              <a className="btn btn-ghost btn-sm" href={`https://${firstDomain.hostname}`} target="_blank" rel="noreferrer">Open ↗</a>
                            ) : null}
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
            {appSearch.trim() &&
            !appList.some((a) => a.name.toLowerCase().includes(appSearch.trim().toLowerCase())) ? (
              <p className="muted" style={{ marginTop: "0.8rem" }}>{t("apps.noMatch")}</p>
            ) : null}
          </section>
        )}
      </section>
    </>
  );
}
