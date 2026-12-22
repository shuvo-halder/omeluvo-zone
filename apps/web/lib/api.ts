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
  capacity: NodeCapacity | null;
  last_heartbeat_at: string | null;
  created_at: string;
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
  | (string & {});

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
}

export interface AdminUser {
  id: string;
  email: string;
  name: string;
  role: Role;
  plan_slug: string;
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

interface ApiFetchOptions {
  method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
  /** JSON-serialisable request body. */
  body?: unknown;
  /** Attach the stored Bearer token. Defaults to true. */
  auth?: boolean;
}

export async function apiFetch<T>(
  path: string,
  options: ApiFetchOptions = {},
): Promise<T> {
  const { method = "GET", body, auth = true } = options;

  const headers: Record<string, string> = { Accept: "application/json" };
  if (body !== undefined) headers["Content-Type"] = "application/json";
  if (auth) {
    const token = getToken();
    if (token) headers["Authorization"] = `Bearer ${token}`;
  }

  let response: Response;
  try {
    response = await fetch(`${API_BASE_URL}${path}`, {
      method,
      headers,
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
  } catch {
    throw new ApiError(
      "network_error",
      "Could not reach the Omeluvo Zone API. Check your connection and try again.",
      0,
    );
  }

  const text = await response.text();
  let parsed: unknown = null;
  if (text) {
    try {
      parsed = JSON.parse(text) as unknown;
    } catch {
      parsed = null;
    }
  }

  if (!response.ok) {
    // A 401 means the stored token is dead — drop it so guards redirect.
    if (response.status === 401) clearToken();
    throw toApiError(response.status, parsed);
  }

  return parsed as T;
}

/* ------------------------------------------------------------------ */
/* Endpoint helpers                                                    */
/* ------------------------------------------------------------------ */

export async function login(
  email: string,
  password: string,
): Promise<AuthResponse> {
  const result = await apiFetch<AuthResponse>("/api/v1/auth/login", {
    method: "POST",
    body: { email, password },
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

export function me(): Promise<MeResponse> {
  return apiFetch<MeResponse>("/api/v1/me");
}

export function plans(): Promise<PlansResponse> {
  return apiFetch<PlansResponse>("/api/v1/plans");
}

export function nodes(): Promise<NodesResponse> {
  return apiFetch<NodesResponse>("/api/v1/nodes");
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

/** WebSocket URL for the live console (token via query: browsers cannot set WS headers). */
export function consoleSocketUrl(id: string): string {
  const base = API_BASE_URL.replace(/^http/, "ws");
  const token = getToken();
  return `${base}/api/v1/servers/${id}/console${token ? `?token=${encodeURIComponent(token)}` : ""}`;
}

/* Phase 2 endpoints ------------------------------------------------- */

export function vps(): Promise<VpsResponse> {
  return apiFetch<VpsResponse>("/api/v1/vps");
}

export function apps(): Promise<AppsResponse> {
  return apiFetch<AppsResponse>("/api/v1/apps");
}

export function createApp(input: CreateAppInput): Promise<CreateAppResponse> {
  return apiFetch<CreateAppResponse>("/api/v1/apps", {
    method: "POST",
    body: input,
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

/** WebSocket URL for an app's live logs console (same pattern as servers). */
export function appConsoleSocketUrl(id: string): string {
  const base = API_BASE_URL.replace(/^http/, "ws");
  const token = getToken();
  return `${base}/api/v1/apps/${id}/console${token ? `?token=${encodeURIComponent(token)}` : ""}`;
}

export function addAppDomain(
  id: string,
  hostname: string,
): Promise<{ app: PanelApp; dns: DnsGuidance }> {
  return apiFetch(`/api/v1/apps/${id}/domains`, {
    method: "POST",
    body: { hostname },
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
