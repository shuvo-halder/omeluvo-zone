/**
 * Typed client for the Omeluvo Zone Go API.
 *
 * Base URL comes from NEXT_PUBLIC_API_URL (inlined at build time),
 * defaulting to http://localhost:8080 for local development.
 *
 * Auth: the JWT returned by login/register is kept in localStorage
 * under "oz_token" and sent as `Authorization: Bearer <token>`.
 * All localStorage access is guarded so importing this module during
 * server rendering / `next build` prerendering never touches `window`.
 */

export const API_BASE_URL: string = (
  process.env.NEXT_PUBLIC_API_URL ?? "http://localhost:8080"
).replace(/\/+$/, "");

const TOKEN_KEY = "oz_token";

/* ------------------------------------------------------------------ */
/* Types (mirroring the API contract)                                  */
/* ------------------------------------------------------------------ */

export type Role = "customer" | "admin" | (string & {});

export interface User {
  id: string;
  email: string;
  name: string;
  role: Role;
  plan_slug: string;
  suspended?: boolean;
  suspension_reason?: string;
  email_verified?: boolean;
  totp_enabled?: boolean;
  created_at?: string;
}

export interface Plan {
  slug: string;
  name: string;
  node_limit: number;
  server_limit: number;
  subuser_limit: number;
  /** Phase 2 aliases (VPS = node, app = server) when the API sends them. */
  vps_limit?: number;
  app_limit?: number;
  price_usd_cents?: number;
  price_bdt_paisa?: number;
  backup_limit?: number;
  is_active?: boolean;
}

export interface Usage {
  nodes: number;
  servers: number;
  node_limit: number;
  server_limit: number;
  /** Phase 2 aliases (VPS = node, app = server) when the API sends them. */
  vps?: number;
  apps?: number;
  vps_limit?: number;
  app_limit?: number;
  subusers?: number;
  subuser_limit?: number;
}

export interface MeResponse {
  user: User;
  plan: Plan;
  usage: Usage;
}

export interface AuthResponse {
  token: string;
  user: User;
}

export interface PlansResponse {
  plans: Plan[];
}

export type NodeStatus = "online" | "offline" | "pending" | (string & {});

export interface NodeCapacity {
  cpu_cores?: number;
  memory_mb?: number;
  disk_mb?: number;
  [key: string]: unknown;
}

export interface PanelNode {
  id: string;
  name: string;
  status: NodeStatus;
  /** Public IP of the VPS, when the agent/API knows it (Phase 2). */
  public_ip?: string | null;
  hostname: string | null;
  os: string | null;
  arch: string | null;
  agent_version: string | null;
  /** Panel-known latest agent release; update flag compares versions. */
  latest_agent_version?: string;
  agent_update_available?: boolean;
  capacity: NodeCapacity | null;
  last_heartbeat_at: string | null;
  created_at: string;
  /** Owner revoked the agent token; agent cannot connect (audit #8). */
  agent_token_revoked?: boolean;
  /** Team sharing (audit #11): shared VPS + caller's role. */
  owner_id?: string;
  shared?: boolean;
  role?: TeamRole;
  host_tools_enabled?: boolean;
}

export interface RotateAgentTokenResponse {
  node_id: string;
  /** New agent token, shown exactly once. Old token already invalid. */
  agent_token: string;
  disconnected: boolean;
  instructions: string;
}

export interface NodesResponse {
  nodes: PanelNode[];
}

export interface JoinTokenResponse {
  join_token: string;
  node_name: string;
  expires_at: string;
  install_command: string;
}

export type ServerStatus =
  | "installing" | "starting" | "online" | "stopping" | "offline" | "error"
  | (string & {}) | "degraded";

export interface PanelServer {
  id: string;
  name: string;
  status: ServerStatus;
  node_id: string;
  node_name?: string;
  template_id: string;
  template_slug: string;
  container_id?: string;
  memory_mb: number;
  cpu_limit: number;
  disk_mb: number;
  port: number;
  protocol: string;
  created_at: string;
  updated_at: string;
}

export interface ServersResponse {
  servers: PanelServer[];
}

export interface TemplateVariable {
  key: string;
  label: string;
  default_value: string;
  is_secret: boolean;
  /** True when the API generates the value (e.g. a DB password) at create. */
  generated?: boolean;
  rules?: string;
}

export type TemplateCategory = "website" | "app" | "database" | (string & {});

export interface TemplateStackService {
  name?: string;
  image?: string;
  [key: string]: unknown;
}

export interface PanelTemplate {
  id: string;
  slug: string;
  name: string;
  description: string;
  category?: TemplateCategory;
  /** True when the app is reached through a domain (websites / web apps). */
  needs_domain?: boolean;
  default_memory_mb?: number;
  docker_image?: string;
  default_port: number;
  variables: TemplateVariable[];
  stack?: { services: TemplateStackService[] };
}

export interface TemplatesResponse {
  templates: PanelTemplate[];
}

/* ------------------------------------------------------------------ */
/* Phase 2: VPS + apps (a VPS is a node; an app is a deployed server)  */
/* ------------------------------------------------------------------ */

export interface VpsResponse {
  vps: PanelNode[];
  nodes: PanelNode[];
}

export type AppStatus = ServerStatus;

export interface AppDomain {
  hostname: string;
  status: string;
}

export interface PanelApp {
  id: string;
  name: string;
  status: AppStatus;
  node_id: string;
  node_name?: string | null;
  node_public_ip?: string | null;
  template_slug?: string | null;
  category?: TemplateCategory | null;
  memory_mb: number;
  cpu_limit?: number;
  /** Container port the app listens on. */
  port: number;
  /** Host port exposed publicly, when enabled. */
  public_port?: number | null;
  domains: AppDomain[];
  env: Record<string, string>;
  owner_id?: string;
  shared?: boolean;
  role?: TeamRole;
  status_reason?: string;
  git?: GitConfig | null;
  services?: AppService[];
  created_at: string;
  updated_at?: string;
}

export interface AppsResponse {
  apps: PanelApp[];
}

/**
 * One-time credentials returned only by POST /apps. Show once, let the
 * user copy them, then drop them — never persist this anywhere.
 */
export interface CredentialsOnce {
  connection_string?: string;
  admin_user?: string;
  admin_password?: string;
  note?: string;
  [key: string]: unknown;
}

/** DNS record the user must create for an attached domain. */
export interface DnsGuidance {
  record_type: string;
  host: string;
  value: string;
  note?: string;
}

export interface GitConfig {
  repo_url: string;
  branch: string;
  build_command: string;
  start_command: string;
  port: number;
  /** A GitHub token is saved (write-only; never returned). */
  token_set?: boolean;
  /** Write-only: fine-grained PAT for private GitHub repos. */
  github_token?: string;
  clear_github_token?: boolean;
}

export interface AppService {
  name: string;
  image: string;
  main: boolean;
  status?: string;
  health?: string;
  ready?: boolean;
  container_port?: number;
  depends_on?: string[];
  stats?: { cpu_percent?: number; memory_mb?: number; memory_limit_mb?: number } | null;
}

export interface Deployment {
  id: string;
  status: "running" | "succeeded" | "failed";
  commit?: string;
  log?: string;
  error?: string;
  started_at: string;
  finished_at?: string;
}

export interface CreateAppInput {
  name: string;
  node_id: string;
  template_slug?: string;
  custom_image?: string;
  container_port?: number;
  domain?: string;
  /** Expose the app on a public host port (mainly for databases). */
  public_port?: boolean;
  memory_mb?: number;
  env?: Record<string, string>;
  git?: GitConfig;
}

export interface CreateAppResponse {
  app: PanelApp;
  credentials_once?: CredentialsOnce | null;
  dns?: DnsGuidance | null;
}

export interface CreateServerInput {
  name: string;
  node_id: string;
  template_slug: string;
  memory_mb: number;
  cpu_limit?: number;
  env?: Record<string, string>;
}

export interface ServerStats {
  cpu_percent: number;
  memory_mb: number;
  memory_percent: number;
  net_rx_mb: number;
  net_tx_mb: number;
  at?: string;
}

export interface AdminOverview {
  users: number;
  nodes_total: number;
  nodes_online: number;
  servers: number;
  apps?: number;
  vps_total?: number;
  vps_online?: number;
  plans?: Plan[];
  mrr_minor?: Record<string, number>;
  active_subscriptions?: number;
  open_invoices?: number;
  open_invoice_amount_minor?: Record<string, number>;
  suspended_users?: number;
  open_tickets?: number;
  gateways?: GatewayStatus[];
  revenue_30d_minor?: Record<string, number>;
  revenue_daily_30d?: Array<{ date: string; BDT: number; USD: number }>;
  plan_distribution?: Record<string, number>;
  failed_payments_30d?: number;
  nodes_offline?: number;
  agents_outdated?: number;
}

export interface AdminUser {
  id: string;
  email: string;
  name: string;
  role: Role;
  plan_slug: string;
  suspended?: boolean;
  suspension_reason?: string;
  email_verified?: boolean;
  vps_count?: number;
  app_count?: number;
  subscription?: Subscription;
  created_at?: string;
}

export interface AdminUsersResponse {
  users: AdminUser[];
}

/* ------------------------------------------------------------------ */
/* Errors                                                              */
/* ------------------------------------------------------------------ */

/** Error thrown for any non-2xx API response (and network failures). */
export class ApiError extends Error {
  readonly code: string;
  readonly status: number;

  constructor(code: string, message: string, status: number) {
    super(message);
    this.name = "ApiError";
    this.code = code;
    this.status = status;
  }

  get isUnauthorized(): boolean {
    return this.status === 401;
  }

  get isForbidden(): boolean {
    return this.status === 403;
  }

  get isPlanLimitExceeded(): boolean {
    return this.code === "plan_limit_exceeded";
  }
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

/** Parse the API's `{"error":{"code","message"}}` envelope defensively. */
function toApiError(status: number, body: unknown): ApiError {
  if (isRecord(body) && typeof body.error === "string" && body.error) {
    // Flat {"error": "..."} shape (e.g. admin test-email relay errors).
    return new ApiError("request_failed", body.error, status);
  }
  if (isRecord(body) && isRecord(body.error)) {
    const code =
      typeof body.error.code === "string" ? body.error.code : "unknown_error";
    const message =
      typeof body.error.message === "string"
        ? body.error.message
        : `Request failed (${status})`;
    return new ApiError(code, message, status);
  }
  return new ApiError(
    "unknown_error",
    `Request failed (${status}). Please try again.`,
    status,
  );
}

/* ------------------------------------------------------------------ */
/* Token storage                                                       */
/* ------------------------------------------------------------------ */

export function getToken(): string | null {
  if (typeof window === "undefined") return null;
  try {
    return window.localStorage.getItem(TOKEN_KEY);
  } catch {
    return null;
  }
}

export function setToken(token: string): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(TOKEN_KEY, token);
  } catch {
    // Storage unavailable (private mode etc.) — login simply won't persist.
  }
}

export function clearToken(): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.removeItem(TOKEN_KEY);
  } catch {
    // Ignore: nothing else we can do.
  }
}

/* ------------------------------------------------------------------ */
/* Core fetch helper                                                   */
/* ------------------------------------------------------------------ */

/** #67: no API request may hang forever; 30s unless a call overrides it. */
export const DEFAULT_API_TIMEOUT_MS = 30_000;

/** Backup/restore/redeploy can legitimately run for minutes. */
const LONG_OPERATION_TIMEOUT_MS = 10 * 60_000;

interface ApiFetchOptions {
  method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
  /** JSON-serialisable request body. */
  body?: unknown;
  /**
   * Abort the request after this many ms (headers + body). Defaults to
   * DEFAULT_API_TIMEOUT_MS; pass 0/Infinity only for a call that must
   * not be timed out.
   */
  timeoutMs?: number;
  /** Caller cancellation, combined with the timeout signal. */
  signal?: AbortSignal;
  /** Attach the stored Bearer token. Defaults to true. */
  auth?: boolean;
}

interface TimeoutSignal {
  signal: AbortSignal;
  /** True when our timer (not the caller) aborted the request. */
  timedOut: () => boolean;
  /** Clear the timer + caller listener. Always call in a finally. */
  cleanup: () => void;
}

/**
 * An AbortSignal that fires after `timeoutMs` (unless disabled) or when
 * the caller's signal fires, whichever comes first (#67).
 */
function createTimeoutSignal(
  timeoutMs: number,
  callerSignal?: AbortSignal,
): TimeoutSignal {
  const controller = new AbortController();
  let timedOut = false;
  let timer: ReturnType<typeof setTimeout> | undefined;

  const onCallerAbort = () => controller.abort(callerSignal?.reason);
  if (callerSignal) {
    if (callerSignal.aborted) controller.abort(callerSignal.reason);
    else callerSignal.addEventListener("abort", onCallerAbort, { once: true });
  }
  if (Number.isFinite(timeoutMs) && timeoutMs > 0) {
    timer = setTimeout(() => {
      timedOut = true;
      controller.abort();
    }, timeoutMs);
  }

  return {
    signal: controller.signal,
    timedOut: () => timedOut,
    cleanup: () => {
      if (timer !== undefined) clearTimeout(timer);
      callerSignal?.removeEventListener("abort", onCallerAbort);
    },
  };
}

/** Map a fetch/body-read rejection to a typed ApiError (status 0). */
function toNetworkError(err: unknown, timeout: TimeoutSignal): ApiError {
  if (timeout.timedOut()) {
    return new ApiError(
      "request_timeout",
      "The request timed out. Check your connection and try again.",
      0,
    );
  }
  if (err instanceof DOMException && err.name === "AbortError") {
    return new ApiError("request_aborted", "The request was cancelled.", 0);
  }
  return new ApiError(
    "network_error",
    "Could not reach the Omeluvo Zone API. Check your connection and try again.",
    0,
  );
}

export async function apiFetch<T>(
  path: string,
  options: ApiFetchOptions = {},
): Promise<T> {
  const {
    method = "GET",
    body,
    auth = true,
    timeoutMs = DEFAULT_API_TIMEOUT_MS,
    signal,
  } = options;

  const headers: Record<string, string> = { Accept: "application/json" };
  if (body !== undefined) headers["Content-Type"] = "application/json";
  if (auth) {
    const token = getToken();
    if (token) headers["Authorization"] = `Bearer ${token}`;
  }

  // #67: the timer covers headers AND body read, and is always cleared.
  const timeout = createTimeoutSignal(timeoutMs, signal);
  let response: Response;
  let text: string;
  try {
    response = await fetch(`${API_BASE_URL}${path}`, {
      method,
      headers,
      body: body !== undefined ? JSON.stringify(body) : undefined,
      signal: timeout.signal,
    });
    text = await response.text();
  } catch (err) {
    throw toNetworkError(err, timeout);
  } finally {
    timeout.cleanup();
  }

  let parsed: unknown = null;
  if (text) {
    try {
      parsed = JSON.parse(text) as unknown;
    } catch {
      parsed = null;
    }
  }

  if (!response.ok) {
    const error = toApiError(response.status, parsed);
    // A dead session token is dropped so guards redirect — but a wrong
    // 2FA code (invalid_totp) or password must not log the user out.
    if (response.status === 401 && auth && error.code === "unauthorized") {
      clearToken();
    }
    throw error;
  }

  return parsed as T;
}

/* ------------------------------------------------------------------ */
/* Endpoint helpers                                                    */
/* ------------------------------------------------------------------ */

export async function login(
  email: string,
  password: string,
  secondFactor?: { totpCode?: string; recoveryCode?: string },
): Promise<AuthResponse> {
  const result = await apiFetch<AuthResponse>("/api/v1/auth/login", {
    method: "POST",
    body: {
      email,
      password,
      totp_code: secondFactor?.totpCode || undefined,
      recovery_code: secondFactor?.recoveryCode || undefined,
    },
    auth: false,
  });
  setToken(result.token);
  return result;
}

export async function register(
  name: string,
  email: string,
  password: string,
): Promise<AuthResponse> {
  const result = await apiFetch<AuthResponse>("/api/v1/auth/register", {
    method: "POST",
    body: { email, password, name },
    auth: false,
  });
  setToken(result.token);
  return result;
}

/** Client-side logout: the API is stateless, so just drop the token. */
export function logout(): void {
  clearToken();
}

export function me(timeoutMs?: number): Promise<MeResponse> {
  return apiFetch<MeResponse>("/api/v1/me", { timeoutMs });
}

export function updateProfile(name: string): Promise<{ user: User }> {
  return apiFetch("/api/v1/me", { method: "PUT", body: { name } });
}

export interface ActivityEntry {
  id: string;
  action: string;
  detail: string;
  created_at: string;
}

export function activity(): Promise<{ activity: ActivityEntry[] }> {
  return apiFetch("/api/v1/activity");
}

export function plans(): Promise<PlansResponse> {
  return apiFetch<PlansResponse>("/api/v1/plans");
}

/**
 * Public (no-auth) catalog for the marketing pages (issue #68).
 * GET /plans is already public; templates have a sanitized public
 * variant so stack definitions / variables stay behind auth.
 * Callers keep a static fallback and only swap in API data on success.
 */
export function publicPlans(): Promise<PlansResponse> {
  return apiFetch<PlansResponse>("/api/v1/plans", { auth: false });
}

export interface PublicTemplate {
  slug: string;
  name: string;
  description: string;
  category: string;
  needs_domain: boolean;
  default_memory_mb: number;
  default_port: number;
}

export function publicTemplates(): Promise<{ templates: PublicTemplate[] }> {
  return apiFetch<{ templates: PublicTemplate[] }>(
    "/api/v1/public/templates",
    { auth: false },
  );
}

/**
 * Normalize a user-typed domain (issue #68): strip scheme, path,
 * query/fragment, port and trailing dot(s), and lowercase — so
 * "HTTPS://Blog.Example.com.:8443/post" becomes "blog.example.com".
 * The API applies the same normalization in validHostname; this is
 * the client half so the field shows/sends the clean value.
 */
export function normalizeDomain(raw: string): string {
  let host = raw.trim().toLowerCase();
  host = host.replace(/^[a-z][a-z0-9+.-]*:\/\//, "");
  host = host.split(/[/?#]/)[0] ?? "";
  host = host.replace(/:\d+$/, "");
  host = host.replace(/\.+$/, "");
  return host;
}

export function nodes(): Promise<NodesResponse> {
  return apiFetch<NodesResponse>("/api/v1/nodes");
}

/** Rotate a VPS agent token: old token dies immediately, live agent
 *  connection is dropped, new token is returned once. */
export function rotateAgentToken(
  nodeId: string,
): Promise<RotateAgentTokenResponse> {
  return apiFetch<RotateAgentTokenResponse>(
    `/api/v1/nodes/${nodeId}/agent-token/rotate`,
    { method: "POST", body: {} },
  );
}

/** Revoke a VPS agent token: agent is disconnected and blocked until
 *  the token is rotated or the VPS re-joins. */
export function revokeAgentToken(
  nodeId: string,
): Promise<{ ok: boolean; revoked: boolean; instructions: string }> {
  return apiFetch(`/api/v1/nodes/${nodeId}/agent-token/revoke`, {
    method: "POST",
    body: {},
  });
}

export interface AgentUpdateResponse {
  ok: boolean;
  node_id: string;
  version: string;
  download_url: string;
  current_agent_version: string;
  message: string;
}

/** Ask the VPS agent to self-update to the panel's latest release
 *  (owner/team-admin). The agent verifies the checksum, swaps the
 *  binary and restarts; apps keep running. */
export function updateAgent(nodeId: string): Promise<AgentUpdateResponse> {
  return apiFetch<AgentUpdateResponse>(`/api/v1/vps/${nodeId}/agent-update`, {
    method: "POST",
    body: {},
  });
}

/** Platform-admin variant: update any customer's agent. */
export function adminUpdateAgent(nodeId: string): Promise<AgentUpdateResponse> {
  return apiFetch<AgentUpdateResponse>(
    `/api/v1/admin/nodes/${nodeId}/agent-update`,
    { method: "POST", body: {} },
  );
}

export function createJoinToken(name: string): Promise<JoinTokenResponse> {
  return apiFetch<JoinTokenResponse>("/api/v1/nodes/join-token", {
    method: "POST",
    body: { name },
  });
}

export function servers(): Promise<ServersResponse> {
  return apiFetch<ServersResponse>("/api/v1/servers");
}

export function templates(): Promise<TemplatesResponse> {
  return apiFetch<TemplatesResponse>("/api/v1/templates");
}

export function createServer(
  input: CreateServerInput,
): Promise<{ server: PanelServer }> {
  return apiFetch<{ server: PanelServer }>("/api/v1/servers", {
    method: "POST",
    body: input,
  });
}

export function server(id: string): Promise<{ server: PanelServer }> {
  return apiFetch<{ server: PanelServer }>(`/api/v1/servers/${id}`);
}

export type PowerAction = "start" | "stop" | "restart" | "kill";

export function serverPower(
  id: string,
  action: PowerAction,
): Promise<{ server: PanelServer }> {
  return apiFetch<{ server: PanelServer }>(`/api/v1/servers/${id}/power`, {
    method: "POST",
    body: { action },
  });
}

export function deleteServer(
  id: string,
): Promise<{ ok: boolean; agent_notified: boolean }> {
  return apiFetch(`/api/v1/servers/${id}`, { method: "DELETE" });
}

export function serverStats(
  id: string,
): Promise<{ stats: ServerStats | null; status: string }> {
  return apiFetch(`/api/v1/servers/${id}/stats`);
}

/**
 * Fetch a short-lived (60s), single-use WebSocket ticket. Browsers
 * cannot set WS headers, and the session token must never travel in a
 * socket URL (it would leak into logs/history) — only this ticket,
 * bound to one purpose + server, goes in the query string. Fetch a
 * fresh ticket for every (re)connect; tickets cannot be reused.
 */
export async function fetchWsTicket(
  purpose: "console" | "terminal" | "host-terminal",
  serverId: string,
): Promise<string> {
  const { ticket } = await apiFetch<{ ticket: string }>("/api/v1/ws-ticket", {
    method: "POST",
    body: { purpose, server_id: serverId },
  });
  return ticket;
}

/** WebSocket URL for the live console (single-use ticket, see fetchWsTicket). */
export async function consoleSocketUrl(id: string): Promise<string> {
  const base = API_BASE_URL.replace(/^http/, "ws");
  const ticket = await fetchWsTicket("console", id);
  return `${base}/api/v1/servers/${id}/console?ticket=${encodeURIComponent(ticket)}`;
}

/* Phase 2 endpoints ------------------------------------------------- */

export function vps(): Promise<VpsResponse> {
  return apiFetch<VpsResponse>("/api/v1/vps");
}

export function apps(): Promise<AppsResponse> {
  return apiFetch<AppsResponse>("/api/v1/apps");
}

export function createApp(input: CreateAppInput): Promise<CreateAppResponse> {
  const body = input.domain
    ? { ...input, domain: normalizeDomain(input.domain) }
    : input;
  return apiFetch<CreateAppResponse>("/api/v1/apps", {
    method: "POST",
    body,
  });
}

export function app(id: string): Promise<{ app: PanelApp }> {
  return apiFetch<{ app: PanelApp }>(`/api/v1/apps/${id}`);
}

export function deleteApp(
  id: string,
): Promise<{ ok: boolean; agent_notified: boolean }> {
  return apiFetch(`/api/v1/apps/${id}`, { method: "DELETE" });
}

export function appPower(
  id: string,
  action: PowerAction,
): Promise<{ app: PanelApp }> {
  return apiFetch<{ app: PanelApp }>(`/api/v1/apps/${id}/power`, {
    method: "POST",
    body: { action },
  });
}

export function appStats(
  id: string,
): Promise<{ stats: ServerStats | null; status: string }> {
  return apiFetch(`/api/v1/apps/${id}/stats`);
}

/** WebSocket URL for an app's live logs console (single-use ticket). */
export async function appConsoleSocketUrl(id: string): Promise<string> {
  const base = API_BASE_URL.replace(/^http/, "ws");
  const ticket = await fetchWsTicket("console", id);
  return `${base}/api/v1/apps/${id}/console?ticket=${encodeURIComponent(ticket)}`;
}

export function addAppDomain(
  id: string,
  hostname: string,
): Promise<{ app: PanelApp; dns: DnsGuidance }> {
  return apiFetch(`/api/v1/apps/${id}/domains`, {
    method: "POST",
    body: { hostname: normalizeDomain(hostname) },
  });
}

export function removeAppDomain(
  id: string,
  hostname: string,
): Promise<{ app: PanelApp }> {
  return apiFetch(
    `/api/v1/apps/${id}/domains/${encodeURIComponent(hostname)}`,
    { method: "DELETE" },
  );
}

/** Replace the app's env. `applied` is false when it needs a recreate. */
export function updateAppEnv(
  id: string,
  env: Record<string, string>,
): Promise<{ app: PanelApp; applied: boolean }> {
  return apiFetch(`/api/v1/apps/${id}/env`, {
    method: "PUT",
    body: { env },
  });
}

export function setAppPublicPort(
  id: string,
  enabled: boolean,
): Promise<{ app: PanelApp; applied: boolean }> {
  return apiFetch(`/api/v1/apps/${id}/public-port`, {
    method: "POST",
    body: { enabled },
  });
}

export function adminOverview(): Promise<AdminOverview> {
  return apiFetch<AdminOverview>("/api/v1/admin/overview");
}

export function adminUsers(): Promise<AdminUsersResponse> {
  return apiFetch<AdminUsersResponse>("/api/v1/admin/users");
}


/* ------------------------------------------------------------------ */
/* Phase 4: billing, admin, tickets, announcements                     */
/* ------------------------------------------------------------------ */

export interface GatewayStatus {
  name: string;
  currency: string;
  configured: boolean;
}

export interface Subscription {
  id: string;
  plan_slug: string;
  status: string;
  gateway: string;
  currency: string;
  current_period_start?: string | null;
  current_period_end?: string | null;
  grace_ends_at?: string | null;
  cancel_at_period_end: boolean;
  pending_plan_slug?: string;
}

export interface Invoice {
  id: string;
  number: string;
  user_id: string;
  plan_slug: string;
  description: string;
  /** Invoice total (subtotal + VAT). */
  amount_minor: number;
  subtotal_minor?: number;
  tax_minor?: number;
  tax_rate_percent?: number;
  currency: string;
  status: string;
  gateway: string;
  due_at?: string | null;
  paid_at?: string | null;
  created_at: string;
  owner_email?: string;
}

export interface Payment {
  id: string;
  invoice_id: string;
  invoice_number?: string;
  owner_email?: string;
  gateway: string;
  currency: string;
  amount_minor: number;
  status: string;
  gateway_txn_id: string;
  reference: string;
  refund_status?: string;
  refund_gateway_ref?: string;
  refund_amount_minor?: number;
  refunded_at?: string | null;
  created_at: string;
}

export interface RefundResponse {
  payment: Payment;
  refund: {
    mode: "gateway" | "manual";
    status: string;
    gateway_ref: string;
    amount_minor: number;
    currency: string;
    manual_reason?: string;
  };
  warning?: string;
  already_refunded?: boolean;
}

export interface BillingResponse {
  plan: Plan;
  plans: Plan[];
  subscription: Subscription;
  usage: Usage;
  gateways: GatewayStatus[];
  invoices: Invoice[];
  payments: Payment[];
  suspended: boolean;
  prices_are_draft: boolean;
}

export interface CheckoutResponse {
  invoice: Invoice;
  payment: Payment;
  redirect_url?: string;
  instructions?: string;
  gateway: string;
  /** Unused-current-plan credit applied to a mid-cycle upgrade. */
  proration_credit_minor?: number;
  idempotent_replay?: boolean;
}

export interface Announcement {
  id: string;
  title: string;
  body: string;
  kind?: string;
  status?: string;
  active: boolean;
  starts_at?: string | null;
  ends_at?: string | null;
  created_at: string;
}

export interface TicketReply {
  id: string;
  body: string;
  is_admin: boolean;
  author: string;
  created_at: string;
}

export interface Ticket {
  id: string;
  user_id: string;
  owner_email?: string;
  subject: string;
  status: string;
  created_at: string;
  updated_at: string;
  replies?: TicketReply[];
}

export function billing(): Promise<BillingResponse> {
  return apiFetch<BillingResponse>("/api/v1/billing");
}

export interface CheckoutOptions {
  /** Manual/mock only: "USD" | "BDT" (server default BDT). */
  currency?: string;
  /** Set when paying a specific open invoice, so the idempotency
   * intent is scoped to that invoice. */
  invoiceId?: string;
}

// Checkout idempotency keys are stable per intent (#66): one key per
// plan+gateway+currency+invoice combination, kept in sessionStorage
// so a double-click, a retry after a network error, or returning from
// the gateway replays the same server-side attempt instead of
// creating duplicate payments. The key is reset after a successful
// checkout (and after a definitive server rejection, where the
// attempt is known dead), so the next deliberate purchase is a fresh
// attempt. A network error keeps the key: the server may have
// created the attempt, and the retry must replay it, not duplicate.
const CHECKOUT_KEY_PREFIX = "oz_checkout_idem:";

function checkoutIntentKey(planSlug: string, gateway: string, opts: CheckoutOptions): string {
  return [planSlug, gateway, opts.currency ?? "", opts.invoiceId ?? ""].join("|");
}

function storedCheckoutKey(intent: string): string {
  const storageKey = CHECKOUT_KEY_PREFIX + intent;
  try {
    const existing = window.sessionStorage.getItem(storageKey);
    if (existing) return existing;
    const fresh = `web-${intent.replace(/[^a-zA-Z0-9]+/g, "-")}-${
      typeof crypto !== "undefined" && "randomUUID" in crypto
        ? crypto.randomUUID()
        : `${Date.now()}-${Math.random().toString(36).slice(2)}`
    }`;
    window.sessionStorage.setItem(storageKey, fresh);
    return fresh;
  } catch {
    // sessionStorage unavailable (SSR/private mode): fall back to a
    // per-call key; the server still dedupes within the attempt.
    return `web-${intent.replace(/[^a-zA-Z0-9]+/g, "-")}-${Date.now()}`;
  }
}

function resetCheckoutKey(intent: string): void {
  try {
    window.sessionStorage.removeItem(CHECKOUT_KEY_PREFIX + intent);
  } catch {
    // Nothing stored; nothing to reset.
  }
}

export async function checkout(
  planSlug: string,
  gateway: string,
  opts: CheckoutOptions = {},
): Promise<CheckoutResponse> {
  const intent = checkoutIntentKey(planSlug, gateway, opts);
  try {
    const result = await apiFetch<CheckoutResponse>("/api/v1/billing/checkout", {
      method: "POST",
      body: {
        plan_slug: planSlug,
        gateway,
        ...(opts.currency ? { currency: opts.currency } : {}),
        idempotency_key: storedCheckoutKey(intent),
      },
    });
    resetCheckoutKey(intent);
    return result;
  } catch (err) {
    // Definitive rejections (validation, gateway error, failed prior
    // attempt) end this intent; ambiguous failures (network, 5xx
    // other than gateway_error) keep the key for a safe replay.
    if (err instanceof ApiError && (err.status < 500 || err.code === "gateway_error")) {
      resetCheckoutKey(intent);
    }
    throw err;
  }
}

export function mockComplete(paymentId: string): Promise<{ ok: boolean; invoice: Invoice }> {
  return apiFetch("/api/v1/billing/mock/complete", {
    method: "POST",
    body: { payment_id: paymentId },
  });
}

export function cancelSubscription(immediate: boolean): Promise<{ subscription: Subscription }> {
  return apiFetch("/api/v1/billing/cancel", { method: "POST", body: { immediate } });
}

export function downgradePlan(planSlug: string): Promise<{ subscription: Subscription }> {
  return apiFetch("/api/v1/billing/downgrade", {
    method: "POST",
    body: { plan_slug: planSlug },
  });
}

export function invoiceDetail(id: string): Promise<{
  invoice: Invoice;
  payments: Payment[];
  receipt: { billed_to: string; billed_name: string; seller: string };
}> {
  return apiFetch(`/api/v1/billing/invoices/${id}`);
}

export function announcements(): Promise<{ announcements: Announcement[]; banner: string }> {
  return apiFetch("/api/v1/announcements");
}

export function tickets(): Promise<{ tickets: Ticket[] }> {
  return apiFetch("/api/v1/tickets");
}

export function createTicket(subject: string, body: string): Promise<{ ticket: Ticket }> {
  return apiFetch("/api/v1/tickets", { method: "POST", body: { subject, body } });
}

export function ticketDetail(id: string): Promise<{ ticket: Ticket }> {
  return apiFetch(`/api/v1/tickets/${id}`);
}

export function replyTicket(id: string, body: string): Promise<{ ticket: Ticket }> {
  return apiFetch(`/api/v1/tickets/${id}/replies`, { method: "POST", body: { body } });
}

export function closeTicket(id: string): Promise<{ ticket: Ticket }> {
  return apiFetch(`/api/v1/tickets/${id}/close`, { method: "POST", body: {} });
}

/* Admin */

export function adminUserDetail(id: string): Promise<{
  user: AdminUser;
  vps: PanelNode[];
  apps: Array<Record<string, any>>;
  invoices: Invoice[];
  tickets: Ticket[];
  activity: Array<{ id: string; action: string; detail: string; created_at: string }>;
}> {
  return apiFetch(`/api/v1/admin/users/${id}`);
}

export function adminSetUserPlan(id: string, planSlug: string): Promise<{ user: AdminUser }> {
  return apiFetch(`/api/v1/admin/users/${id}/plan`, {
    method: "POST",
    body: { plan_slug: planSlug },
  });
}

export function adminSuspendUser(id: string, reason: string): Promise<{ user: AdminUser }> {
  return apiFetch(`/api/v1/admin/users/${id}/suspend`, {
    method: "POST",
    body: { reason },
  });
}

export function adminUnsuspendUser(id: string): Promise<{ user: AdminUser }> {
  return apiFetch(`/api/v1/admin/users/${id}/unsuspend`, { method: "POST", body: {} });
}

export function adminUserResetLink(id: string): Promise<{ reset_link: string; expires_at: string }> {
  return apiFetch(`/api/v1/admin/users/${id}/reset-link`, { method: "POST", body: {} });
}

export function adminVerifyUserEmail(id: string): Promise<{ user: AdminUser }> {
  return apiFetch(`/api/v1/admin/users/${id}/verify-email`, { method: "POST", body: {} });
}

export function adminSetUserRole(id: string, role: string): Promise<{ user: AdminUser }> {
  return apiFetch(`/api/v1/admin/users/${id}/role`, { method: "POST", body: { role } });
}

export function adminRevokeUserSessions(id: string): Promise<{ ok: boolean }> {
  return apiFetch(`/api/v1/admin/users/${id}/revoke-sessions`, { method: "POST", body: {} });
}

export function adminDeleteUser(id: string): Promise<{ ok: boolean }> {
  return apiFetch(`/api/v1/admin/users/${id}`, { method: "DELETE" });
}

export function adminAppPower(id: string, action: string): Promise<{ ok: boolean; status: string }> {
  return apiFetch(`/api/v1/admin/apps/${id}/power`, { method: "POST", body: { action } });
}

export function adminDeleteApp(id: string): Promise<{ ok: boolean; agent_notified: boolean }> {
  return apiFetch(`/api/v1/admin/apps/${id}`, { method: "DELETE" });
}

export function adminDeleteNode(id: string): Promise<{ ok: boolean }> {
  return apiFetch(`/api/v1/admin/nodes/${id}`, { method: "DELETE" });
}

/** Superadmin console socket URL for any customer node. */
export async function adminHostTerminalSocketUrl(nodeId: string): Promise<string> {
  const base = API_BASE_URL.replace(/^http/, "ws");
  const r = await apiFetch<{ ticket: string }>(
    `/api/v1/admin/nodes/${encodeURIComponent(nodeId)}/terminal-ticket`,
    { method: "POST", body: {} },
  );
  return `${base}/api/v1/admin/nodes/${encodeURIComponent(nodeId)}/host/terminal?ticket=${encodeURIComponent(r.ticket)}`;
}

export interface AdminGateway {
  name: string;
  currency: string;
  configured: boolean;
  source: "db" | "env" | "none";
  fields: Record<string, string | boolean>;
}

export interface AdminGatewaysView {
  gateways: AdminGateway[];
  has_panel: boolean;
  webhook_urls: Record<string, string>;
}

export function adminGateways(): Promise<AdminGatewaysView> {
  return apiFetch("/api/v1/admin/gateways");
}

export function adminUpdateGateways(fields: Record<string, string>): Promise<AdminGatewaysView> {
  return apiFetch("/api/v1/admin/gateways", { method: "PUT", body: { fields } });
}

export function adminClearGateways(): Promise<AdminGatewaysView> {
  return apiFetch("/api/v1/admin/gateways", { method: "DELETE" });
}

export function adminWebhooks(): Promise<{ webhooks: Array<Record<string, any>> }> {
  return apiFetch("/api/v1/admin/webhooks");
}

export function adminVps(): Promise<{ vps: Array<Record<string, any>> }> {
  return apiFetch("/api/v1/admin/vps");
}

export function adminApps(): Promise<{ apps: Array<Record<string, any>> }> {
  return apiFetch("/api/v1/admin/apps");
}

export function adminPlans(): Promise<{ plans: Plan[]; prices_are_draft: boolean }> {
  return apiFetch("/api/v1/admin/plans");
}

export function adminCreatePlan(plan: Record<string, unknown>): Promise<{ plan: Plan }> {
  return apiFetch("/api/v1/admin/plans", { method: "POST", body: plan });
}

export function adminUpdatePlan(slug: string, plan: Record<string, unknown>): Promise<{ plan: Plan }> {
  return apiFetch(`/api/v1/admin/plans/${slug}`, { method: "PUT", body: plan });
}

export function adminTemplates(): Promise<{ templates: Array<Record<string, any>> }> {
  return apiFetch("/api/v1/admin/templates");
}

export function adminToggleTemplate(slug: string): Promise<{ slug: string; active: boolean }> {
  return apiFetch(`/api/v1/admin/templates/${slug}/toggle`, { method: "POST", body: {} });
}

export function adminInvoices(): Promise<{ invoices: Invoice[] }> {
  return apiFetch("/api/v1/admin/invoices");
}

export function adminMarkPaid(id: string, reference: string): Promise<{ invoice: Invoice }> {
  return apiFetch(`/api/v1/admin/invoices/${id}/mark-paid`, {
    method: "POST",
    body: { reference },
  });
}

export function adminVoidInvoice(id: string): Promise<{ invoice: Invoice }> {
  return apiFetch(`/api/v1/admin/invoices/${id}/void`, { method: "POST", body: {} });
}

export function adminPayments(): Promise<{ payments: Payment[] }> {
  return apiFetch("/api/v1/admin/payments");
}

/** Refund a payment: gateway API where supported (Stripe/bKash),
 *  otherwise a labelled manual record (warning in the response). */
export function adminRefundRecord(id: string, note: string): Promise<RefundResponse> {
  return apiFetch(`/api/v1/admin/payments/${id}/refund`, {
    method: "POST",
    body: { note },
  });
}

export function adminAnnouncements(): Promise<{ announcements: Announcement[] }> {
  return apiFetch("/api/v1/admin/announcements");
}

export function adminCreateAnnouncement(body: Record<string, unknown>): Promise<{ announcement: Announcement }> {
  return apiFetch("/api/v1/admin/announcements", { method: "POST", body });
}

export function adminUpdateAnnouncement(id: string, body: Record<string, unknown>): Promise<{ announcement: Announcement }> {
  return apiFetch(`/api/v1/admin/announcements/${id}`, { method: "PUT", body });
}

export function adminDeleteAnnouncement(id: string): Promise<{ ok: boolean }> {
  return apiFetch(`/api/v1/admin/announcements/${id}`, { method: "DELETE" });
}

export function adminTickets(): Promise<{ tickets: Ticket[] }> {
  return apiFetch("/api/v1/admin/tickets");
}

export function adminReplyTicket(id: string, body: string): Promise<{ ticket: Ticket }> {
  return apiFetch(`/api/v1/admin/tickets/${id}/replies`, { method: "POST", body: { body } });
}

export function adminCloseTicket(id: string): Promise<{ ticket: Ticket }> {
  return apiFetch(`/api/v1/admin/tickets/${id}/close`, { method: "POST", body: {} });
}

export function adminAudit(): Promise<{ audit: Array<Record<string, any>> }> {
  return apiFetch("/api/v1/admin/audit");
}

export function adminSettings(): Promise<Record<string, any>> {
  return apiFetch("/api/v1/admin/settings");
}

export function adminUpdateSettings(body: Record<string, unknown>): Promise<Record<string, any>> {
  return apiFetch("/api/v1/admin/settings", { method: "PUT", body });
}

export interface AdminSMTPSettings {
  host: string;
  port: number;
  user: string;
  from: string;
  password_set: boolean;
  source: "db" | "env" | "none";
  configured: boolean;
}

export function adminSMTP(): Promise<AdminSMTPSettings> {
  return apiFetch("/api/v1/admin/smtp");
}

export function adminUpdateSMTP(body: {
  host: string;
  port: number;
  user: string;
  from: string;
  password?: string;
}): Promise<AdminSMTPSettings> {
  return apiFetch("/api/v1/admin/smtp", { method: "PUT", body });
}

export function adminClearSMTP(): Promise<AdminSMTPSettings> {
  return apiFetch("/api/v1/admin/smtp", { method: "DELETE" });
}

export function adminTestEmail(to: string): Promise<{ ok: boolean; smtp_configured: boolean; to?: string; error?: string }> {
  return apiFetch("/api/v1/admin/test-email", { method: "POST", body: { to } });
}

export function formatMoney(minor: number, currency: string): string {
  const major = (minor / 100).toFixed(2);
  return currency === "USD" ? `$${major}` : `৳${major}`;
}

/* ------------------------------------------------------------------ */
/* Small formatting helpers shared by pages                            */
/* ------------------------------------------------------------------ */

export function formatDateTime(value: string | null | undefined): string {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return date.toLocaleString(undefined, {
    year: "numeric",
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

export function formatUsd(cents: number | undefined): string {
  if (cents === undefined) return "—";
  if (cents === 0) return "Free";
  return `$${(cents / 100).toFixed(2)}`;
}

export function formatBdt(paisa: number | undefined): string {
  if (paisa === undefined) return "—";
  if (paisa === 0) return "Free";
  const taka = paisa / 100;
  return `৳${Number.isInteger(taka) ? taka.toLocaleString("en-IN") : taka.toFixed(2)}`;
}

/* ------------------------------------------------------------------ */
/* Phase 3: files, terminal, backups, monitoring, alerts, cron         */
/* ------------------------------------------------------------------ */

export interface FileEntry {
  name: string;
  path: string;
  is_dir: boolean;
  size: number;
  mode: string;
  mod_time: string;
}

export interface AppVolume {
  name: string;
  mount: string;
  service: string;
}

export function fileOp<T = Record<string, unknown>>(
  appId: string,
  body: {
    op: string;
    volume?: string;
    path?: string;
    to?: string;
    content?: string;
    data_b64?: string;
  },
): Promise<T> {
  return apiFetch<T>(`/api/v1/apps/${appId}/files`, { method: "POST", body });
}

export async function terminalSocketUrl(appId: string): Promise<string> {
  const base = API_BASE_URL.replace(/^http/, "ws");
  const ticket = await fetchWsTicket("terminal", appId);
  return `${base}/api/v1/apps/${appId}/terminal?ticket=${encodeURIComponent(ticket)}`;
}

export interface Backup {
  id: string;
  server_id: string;
  name: string;
  storage: string;
  path: string;
  size_bytes: number;
  status: string;
  error: string;
  created_at: string;
  completed_at?: string;
}

export interface BackupSchedule {
  id: string;
  cron: string;
  storage: string;
  retention: number;
  active: boolean;
  next_run_at?: string;
  last_run_at?: string;
}

export function listBackups(
  appId: string,
): Promise<{ backups: Backup[]; schedules: BackupSchedule[] }> {
  return apiFetch(`/api/v1/apps/${appId}/backups`);
}

export function createBackup(
  appId: string,
  storage: string,
): Promise<{ backup: Backup }> {
  return apiFetch(`/api/v1/apps/${appId}/backups`, {
    method: "POST",
    body: { storage },
    timeoutMs: LONG_OPERATION_TIMEOUT_MS,
  });
}

export function restoreBackup(appId: string, backupId: string): Promise<{ ok: boolean }> {
  return apiFetch(`/api/v1/apps/${appId}/backups/${backupId}/restore`, {
    method: "POST",
    timeoutMs: LONG_OPERATION_TIMEOUT_MS,
  });
}

export function deleteBackup(appId: string, backupId: string): Promise<{ ok: boolean }> {
  return apiFetch(`/api/v1/apps/${appId}/backups/${backupId}`, { method: "DELETE" });
}

/**
 * Backup download (audit #10). S3 backups return a presigned
 * download_url (browser fetches straight from the bucket, no size
 * cap). Local backups stream as a binary attachment from the same
 * endpoint — use downloadBackupUrl() and navigate/fetch it with the
 * session cookie instead of this JSON helper.
 */
export function downloadBackup(
  appId: string,
  backupId: string,
): Promise<{
  download_url: string;
  filename: string;
  size_bytes: number;
  expires_at: string;
}> {
  return apiFetch(`/api/v1/apps/${appId}/backups/${backupId}/download`);
}

/**
 * Start a backup download in the browser: S3 backups hand back a
 * presigned URL to navigate to; local backups stream as a binary
 * attachment fetched with the session token and saved via blob URL.
 * No size cap either way (audit #10).
 */
export async function startBackupDownload(
  appId: string,
  backupId: string,
): Promise<void> {
  const token = getToken();
  // #67: bound the wait for response headers, but clear the timer once
  // they arrive so a large backup transfer is not cut off mid-download.
  const timeout = createTimeoutSignal(DEFAULT_API_TIMEOUT_MS);
  let response: Response;
  try {
    response = await fetch(
      `${API_BASE_URL}/api/v1/apps/${appId}/backups/${backupId}/download`,
      {
        headers: token ? { Authorization: `Bearer ${token}` } : {},
        signal: timeout.signal,
      },
    );
  } catch (err) {
    throw toNetworkError(err, timeout);
  } finally {
    timeout.cleanup();
  }
  const contentType = response.headers.get("Content-Type") ?? "";
  if (contentType.includes("application/json")) {
    const body = (await response.json()) as {
      download_url?: string;
      error?: { message?: string };
    };
    if (!response.ok || !body.download_url) {
      throw new ApiError(
        "download_failed",
        body.error?.message ?? "Backup download failed.",
        response.status,
      );
    }
    window.location.assign(body.download_url);
    return;
  }
  if (!response.ok) {
    throw new ApiError("download_failed", "Backup download failed.", response.status);
  }
  const disposition = response.headers.get("Content-Disposition") ?? "";
  const match = /filename="([^"]+)"/.exec(disposition);
  const blob = await response.blob();
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = match?.[1] ?? `${backupId}.tar.gz`;
  a.click();
  URL.revokeObjectURL(url);
}

export function downloadBackupUrl(appId: string, backupId: string): string {
  return `${API_BASE_URL}/api/v1/apps/${appId}/backups/${backupId}/download?redirect=1`;
}

export function createBackupSchedule(
  appId: string,
  cron: string,
  storage: string,
): Promise<{ schedule: BackupSchedule }> {
  return apiFetch(`/api/v1/apps/${appId}/backup-schedules`, {
    method: "POST",
    body: { cron, storage },
  });
}

export function deleteBackupSchedule(appId: string, scheduleId: string): Promise<{ ok: boolean }> {
  return apiFetch(`/api/v1/apps/${appId}/backup-schedules/${scheduleId}`, { method: "DELETE" });
}

export interface MetricPoint {
  node_id: string;
  server_id?: string;
  cpu_percent: number;
  memory_percent: number;
  memory_mb: number;
  disk_percent: number;
  at: string;
}

export function appMetrics(appId: string, hours = 24): Promise<{ points: MetricPoint[] }> {
  return apiFetch(`/api/v1/apps/${appId}/metrics?hours=${hours}`);
}

export function vpsMetrics(nodeId: string, hours = 24): Promise<{ points: MetricPoint[] }> {
  return apiFetch(`/api/v1/vps/${nodeId}/metrics?hours=${hours}`);
}

export interface CronRun {
  id: string;
  status: string;
  output: string;
  started_at: string;
}

export interface CronJob {
  id: string;
  name: string;
  cron: string;
  action: string;
  command: string;
  active: boolean;
  next_run_at?: string;
  last_run_at?: string;
  last_status: string;
  last_output: string;
  runs?: CronRun[];
}

export function listCronJobs(appId: string): Promise<{ cron_jobs: CronJob[] }> {
  return apiFetch(`/api/v1/apps/${appId}/cron`);
}

export function createCronJob(
  appId: string,
  body: { name: string; cron: string; action: string; command: string },
): Promise<{ cron_job: CronJob }> {
  return apiFetch(`/api/v1/apps/${appId}/cron`, { method: "POST", body });
}

export function deleteCronJob(appId: string, jobId: string): Promise<{ ok: boolean }> {
  return apiFetch(`/api/v1/apps/${appId}/cron/${jobId}`, { method: "DELETE" });
}

export interface StorageSettings {
  s3_endpoint: string;
  s3_bucket: string;
  s3_region: string;
  s3_access_key: string;
  s3_secret_set: boolean;
}

export function getStorageSettings(): Promise<{ storage: StorageSettings }> {
  return apiFetch("/api/v1/settings/storage");
}

export function putStorageSettings(body: Record<string, string>): Promise<{ ok: boolean }> {
  return apiFetch("/api/v1/settings/storage", { method: "PUT", body });
}

export interface AlertSettings {
  telegram_chat_id: string;
  telegram_token_set: boolean;
  email: string;
  enabled: boolean;
  smtp_configured: boolean;
}

export function getAlertSettings(): Promise<{ alerts: AlertSettings }> {
  return apiFetch("/api/v1/settings/alerts");
}

export function putAlertSettings(body: Record<string, unknown>): Promise<{ ok: boolean }> {
  return apiFetch("/api/v1/settings/alerts", { method: "PUT", body });
}

export interface AlertItem {
  id: string;
  kind: string;
  message: string;
  status: string;
  delivered_via: string;
  created_at: string;
}

export function listAlerts(): Promise<{ alerts: AlertItem[] }> {
  return apiFetch("/api/v1/alerts");
}

export function testAlert(): Promise<{ alert: { status: string; delivered_via: string } }> {
  return apiFetch("/api/v1/alerts/test", { method: "POST" });
}

/* ------------------------------------------------------------------ */
/* Phase 5: email verification, 2FA, sessions                          */
/* ------------------------------------------------------------------ */

export interface TwoFactorStatus {
  enabled: boolean;
  pending: boolean;
  recovery_codes_left: number;
  email_verified: boolean;
}

export interface PanelSession {
  id: string;
  ip: string;
  user_agent: string;
  created_at: string;
  expires_at: string;
  revoked: boolean;
  expired: boolean;
  current: boolean;
}

export function verifyEmail(token: string): Promise<{ ok: boolean }> {
  return apiFetch("/api/v1/auth/verify-email", {
    method: "POST",
    body: { token },
    auth: false,
  });
}

export function resendVerification(): Promise<{ ok: boolean; email_verified: boolean }> {
  return apiFetch("/api/v1/auth/resend-verification", { method: "POST", body: {} });
}

export function twoFactorStatus(): Promise<TwoFactorStatus> {
  return apiFetch("/api/v1/auth/2fa");
}

/** Step-up re-authentication (audit #77): current password, plus a
 * TOTP/recovery code when 2FA is enabled. Backend replies
 * 403 step_up_required / email_not_verified. */
export interface StepUpInput {
  password: string;
  code: string;
}

function stepUpBody(stepUp?: StepUpInput): {
  current_password: string;
  totp_code: string;
  recovery_code: string;
} {
  const code = stepUp?.code.trim() ?? "";
  const isTotp = /^\d{6}$/.test(code);
  return {
    current_password: stepUp?.password ?? "",
    totp_code: isTotp ? code : "",
    recovery_code: code && !isTotp ? code : "",
  };
}

export function twoFactorEnroll(
  stepUp: StepUpInput,
): Promise<{ secret: string; otpauth_url: string }> {
  return apiFetch("/api/v1/auth/2fa/enroll", {
    method: "POST",
    body: stepUpBody(stepUp),
  });
}

export function twoFactorVerify(code: string): Promise<{ enabled: boolean; recovery_codes: string[] }> {
  return apiFetch("/api/v1/auth/2fa/verify", { method: "POST", body: { code } });
}

export function twoFactorDisable(stepUp: StepUpInput): Promise<{ enabled: boolean }> {
  return apiFetch("/api/v1/auth/2fa/disable", {
    method: "POST",
    body: stepUpBody(stepUp),
  });
}

export function listSessions(): Promise<{ sessions: PanelSession[] }> {
  return apiFetch("/api/v1/auth/sessions");
}

export function revokeSession(id: string): Promise<{ ok: boolean }> {
  return apiFetch(`/api/v1/auth/sessions/${encodeURIComponent(id)}`, {
    method: "DELETE",
  });
}

/* Password reset + change-password (audit #7) ----------------------- */

/** Always resolves with the same generic message (no enumeration). */
export function forgotPassword(
  email: string,
): Promise<{ ok: boolean; message: string }> {
  return apiFetch("/api/v1/auth/forgot-password", {
    method: "POST",
    body: { email },
    auth: false,
  });
}

export function resetPassword(
  token: string,
  password: string,
): Promise<{ ok: boolean; message: string }> {
  return apiFetch("/api/v1/auth/reset-password", {
    method: "POST",
    body: { token, password },
    auth: false,
  });
}

export function changePassword(input: {
  currentPassword: string;
  newPassword: string;
  totpCode?: string;
  recoveryCode?: string;
}): Promise<{ ok: boolean; other_sessions_revoked: boolean }> {
  return apiFetch("/api/v1/auth/change-password", {
    method: "POST",
    body: {
      current_password: input.currentPassword,
      new_password: input.newPassword,
      totp_code: input.totpCode ?? "",
      recovery_code: input.recoveryCode ?? "",
    },
  });
}

/* Team members / subusers (audit #11) -------------------------------- */

export type TeamRole = "owner" | "admin" | "member" | "viewer";

export interface TeamMember {
  id: string;
  owner_id: string;
  user_id: string;
  email: string;
  name: string;
  role: TeamRole;
  owner_email?: string;
  owner_name?: string;
  created_at: string;
}

export interface TeamInvite {
  id: string;
  owner_id: string;
  email: string;
  role: TeamRole;
  expires_at: string;
  created_at: string;
}

export interface TeamResponse {
  owner_id: string;
  owner_email: string;
  your_role: TeamRole;
  members: TeamMember[];
  invites: TeamInvite[];
  subuser_limit: number;
  subuser_count: number;
}

export function team(ownerId?: string): Promise<TeamResponse> {
  const q = ownerId ? `?owner_id=${encodeURIComponent(ownerId)}` : "";
  return apiFetch(`/api/v1/team${q}`);
}

export function teamMemberships(): Promise<{ memberships: TeamMember[] }> {
  return apiFetch("/api/v1/team/memberships");
}

export function inviteTeamMember(
  email: string,
  role: Exclude<TeamRole, "owner">,
  ownerId?: string,
  stepUp?: StepUpInput, // required by backend when role is "admin"
): Promise<{ invite: TeamInvite }> {
  return apiFetch("/api/v1/team/invites", {
    method: "POST",
    body: { email, role, owner_id: ownerId ?? "", ...stepUpBody(stepUp) },
  });
}

export function acceptTeamInvite(token: string): Promise<{ member: TeamMember }> {
  return apiFetch("/api/v1/team/invites/accept", {
    method: "POST",
    body: { token },
  });
}

export function revokeTeamInvite(id: string, ownerId?: string): Promise<{ ok: boolean }> {
  const q = ownerId ? `?owner_id=${encodeURIComponent(ownerId)}` : "";
  return apiFetch(`/api/v1/team/invites/${encodeURIComponent(id)}${q}`, { method: "DELETE" });
}

export function updateTeamMemberRole(
  id: string,
  role: Exclude<TeamRole, "owner">,
  ownerId?: string,
): Promise<{ member: TeamMember }> {
  return apiFetch(`/api/v1/team/members/${encodeURIComponent(id)}`, {
    method: "PUT",
    body: { role, owner_id: ownerId ?? "" },
  });
}

export function removeTeamMember(id: string, ownerId?: string): Promise<{ ok: boolean }> {
  const q = ownerId ? `?owner_id=${encodeURIComponent(ownerId)}` : "";
  return apiFetch(`/api/v1/team/members/${encodeURIComponent(id)}${q}`, { method: "DELETE" });
}

/* Host tools (audit #12): per-VPS opt-in, owner/admin only ----------- */

export interface HostStatus {
  node_id: string;
  host_tools_enabled: boolean;
  your_role: TeamRole;
  agent_online: boolean;
  exec_mode: string;
}

export interface HostExecResult {
  output: string;
  exit_code: number;
  truncated?: boolean;
  duration_ms?: number;
  pty: boolean;
  mode: string;
}

export interface FirewallState {
  backend: string;
  ssh_port: number;
  rules: string[];
  raw?: string;
  read_only?: boolean;
  note?: string;
}

export interface HostSSHKey {
  type: string;
  fingerprint: string;
  comment?: string;
}

export function hostStatus(nodeId: string): Promise<HostStatus> {
  return apiFetch(`/api/v1/vps/${encodeURIComponent(nodeId)}/host`);
}

export function setHostToolsEnabled(
  nodeId: string,
  enabled: boolean,
): Promise<{ node_id: string; host_tools_enabled: boolean }> {
  return apiFetch(`/api/v1/vps/${encodeURIComponent(nodeId)}/host`, {
    method: "PUT",
    body: { enabled },
  });
}

/** WebSocket URL for the VPS console (host PTY shell, single-use ticket). */
export async function hostTerminalSocketUrl(nodeId: string): Promise<string> {
  const base = API_BASE_URL.replace(/^http/, "ws");
  const ticket = await fetchWsTicket("host-terminal", nodeId);
  return `${base}/api/v1/vps/${encodeURIComponent(nodeId)}/host/terminal?ticket=${encodeURIComponent(ticket)}`;
}

export function hostExec(
  nodeId: string,
  command: string,
  timeoutSeconds = 30,
): Promise<HostExecResult> {
  return apiFetch(`/api/v1/vps/${encodeURIComponent(nodeId)}/host/exec`, {
    method: "POST",
    body: { command, timeout_seconds: timeoutSeconds },
    // Client timeout must outlast the server-side command timeout.
    timeoutMs: (timeoutSeconds + 15) * 1000,
  });
}

export function hostFirewall(nodeId: string): Promise<FirewallState> {
  return apiFetch(`/api/v1/vps/${encodeURIComponent(nodeId)}/host/firewall`);
}

export function hostFirewallAdd(
  nodeId: string,
  rule: { port: number; proto: string; source: string },
): Promise<FirewallState> {
  return apiFetch(`/api/v1/vps/${encodeURIComponent(nodeId)}/host/firewall/rules`, {
    method: "POST",
    body: rule,
  });
}

export function hostFirewallRemove(
  nodeId: string,
  rule: { port: number; proto: string; source: string },
): Promise<FirewallState> {
  return apiFetch(`/api/v1/vps/${encodeURIComponent(nodeId)}/host/firewall/rules`, {
    method: "DELETE",
    body: rule,
  });
}

export function hostSSHKeys(nodeId: string): Promise<{ keys: HostSSHKey[] }> {
  return apiFetch(`/api/v1/vps/${encodeURIComponent(nodeId)}/host/ssh-keys`);
}

export function hostSSHKeyAdd(
  nodeId: string,
  publicKey: string,
): Promise<{ key: HostSSHKey }> {
  return apiFetch(`/api/v1/vps/${encodeURIComponent(nodeId)}/host/ssh-keys`, {
    method: "POST",
    body: { public_key: publicKey },
  });
}

export function hostSSHKeyRemove(
  nodeId: string,
  fingerprint: string,
): Promise<{ ok: boolean }> {
  return apiFetch(`/api/v1/vps/${encodeURIComponent(nodeId)}/host/ssh-keys`, {
    method: "DELETE",
    body: { fingerprint },
  });
}


/** Git deploy (audit #13): redeploy, deployment history, services. */
export function redeployApp(id: string): Promise<{ deployment: Deployment }> {
  return apiFetch(`/api/v1/apps/${id}/redeploy`, {
    method: "POST",
    timeoutMs: LONG_OPERATION_TIMEOUT_MS,
  });
}

export function fetchDeployments(id: string): Promise<{ deployments: Deployment[] }> {
  return apiFetch(`/api/v1/apps/${id}/deployments`);
}

export function updateGitConfig(id: string, git: GitConfig): Promise<{ app: PanelApp; note?: string }> {
  return apiFetch(`/api/v1/apps/${id}/git`, { method: "PUT", body: git });
}

export function fetchAppServices(id: string): Promise<{
  services: AppService[];
  agent_online: boolean;
  app_status?: string;
  status_reason?: string;
}> {
  return apiFetch(`/api/v1/apps/${id}/services`);
}

/* ------------------------------------------------------------------ */
/* Developer API keys + webhooks                                       */
/* ------------------------------------------------------------------ */

export interface ApiKeyInfo {
  id: string;
  name: string;
  prefix: string;
  scopes: "read" | "write";
  created_at: string;
  last_used_at?: string;
  expires_at?: string;
  revoked: boolean;
  key?: string; // only on create
}

export function listApiKeys(): Promise<{ api_keys: ApiKeyInfo[] }> {
  return apiFetch("/api/v1/api-keys");
}

export function createApiKey(
  input: {
    name: string;
    scopes: "read" | "write";
    expires_in?: string;
  },
  stepUp: StepUpInput,
): Promise<{ api_key: ApiKeyInfo }> {
  return apiFetch("/api/v1/api-keys", {
    method: "POST",
    body: { ...input, ...stepUpBody(stepUp) },
  });
}

export function revokeApiKey(id: string): Promise<{ ok: boolean }> {
  return apiFetch(`/api/v1/api-keys/${encodeURIComponent(id)}`, { method: "DELETE" });
}

export interface WebhookInfo {
  id: string;
  url: string;
  events: string[];
  enabled: boolean;
  created_at: string;
  secret?: string; // only on create / rotate
}

export interface WebhookDeliveryInfo {
  id: string;
  webhook_id: string;
  event: string;
  status: string;
  response_code: number;
  attempts: number;
  error: string;
  created_at: string;
  next_retry_at?: string;
}

export function listWebhooks(): Promise<{ webhooks: WebhookInfo[]; events: string[] }> {
  return apiFetch("/api/v1/webhooks");
}

export function createWebhook(input: {
  url: string;
  events: string[];
}): Promise<{ webhook: WebhookInfo }> {
  return apiFetch("/api/v1/webhooks", { method: "POST", body: input });
}

export function updateWebhook(
  id: string,
  input: { url?: string; events?: string[]; enabled?: boolean },
): Promise<{ webhook: WebhookInfo }> {
  return apiFetch(`/api/v1/webhooks/${encodeURIComponent(id)}`, { method: "PUT", body: input });
}

export function deleteWebhook(id: string): Promise<{ ok: boolean }> {
  return apiFetch(`/api/v1/webhooks/${encodeURIComponent(id)}`, { method: "DELETE" });
}

export function testWebhook(id: string): Promise<{ delivery: WebhookDeliveryInfo }> {
  return apiFetch(`/api/v1/webhooks/${encodeURIComponent(id)}/test`, { method: "POST" });
}

export function rotateWebhookSecret(id: string): Promise<{ webhook: WebhookInfo }> {
  return apiFetch(`/api/v1/webhooks/${encodeURIComponent(id)}/rotate-secret`, { method: "POST" });
}

export function listWebhookDeliveries(
  id: string,
): Promise<{ deliveries: WebhookDeliveryInfo[] }> {
  return apiFetch(`/api/v1/webhooks/${encodeURIComponent(id)}/deliveries`);
}

/* Public status page (no auth). */
export interface StatusDay {
  date: string;
  uptime_pct: number | null;
  worst_status: string;
}
export interface StatusIncident {
  id: string;
  title: string;
  body: string;
  kind: string;
  status: string;
  starts_at?: string | null;
  ends_at?: string | null;
  created_at: string;
  updated_at: string;
}
export interface PublicStatus {
  status: string;
  checked_at: string;
  components: { panel_api: string; database: string; agent_channel: string };
  uptime_24h_pct: number | null;
  uptime_30d_pct: number | null;
  history: StatusDay[];
  incidents: StatusIncident[];
}
export async function publicStatus(): Promise<PublicStatus> {
  const timeout = createTimeoutSignal(DEFAULT_API_TIMEOUT_MS);
  try {
    const res = await fetch(`${API_BASE_URL}/api/v1/status`, {
      cache: "no-store",
      signal: timeout.signal,
    });
    if (!res.ok) throw new Error(`status ${res.status}`);
    return (await res.json()) as PublicStatus;
  } finally {
    timeout.cleanup();
  }
}
