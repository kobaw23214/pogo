import { getLocale, gt } from "@/i18n";
import type { WebServiceOpenResponse, WebServiceLog, WebServiceRecord, WebServiceSpec, WebsiteQuota } from "./webServices";
import { hostAPIError } from "./hostErrorCopy";
import type {
  DiveGrounding,
  Goal, TurnChanges, TurnChangeDiff,
  BackgroundTaskSessionIdentity,
  CodeReview,
  DiagramRepair,
  DiagramRepairRequest,
  AttachmentMeta,
  AuthoredSkillSummary,
  AuthoredSkillVersion,
  InboxItem,
  MessageInputPart,
  InputLayout,
  ConfigInfo,
  RuntimeEnvironmentInfo,
  ConfigProbeResult,
  ConfigMetadataProbeRequest,
  VisionProbePreview,
  VisionProbeResult,
  ConfigSaveResult,
  FileContent,
  FileIndexResponse,
  SessionFileLinkResolution,
  FileRender,
  WorkspaceHTMLPreview,
  FilesResponse,
  ModelInfo,
  MaxTurnsInfo,
  MemoryCatalog,
  MemoryNote,
  ManagedMemoryCatalog,
  MemoryOverview,
  MemoryConsolidationView,
  MemoryNoteVersion,
  ManagedMemoryNoteInput,
  PanelInfo,
  Prefs,
  PrefsInfo,
  ScheduleJob,
  ScheduleJobCreate,
  ScheduleJobUpdate,
  ScheduleJobsInfo,
  MCPCallLog,
  MCPLogStats,
  ScheduleRunsInfo,
  SessionImportResult,
  ShareEntry, SharedLink,
  SkillUploadResult,
  SpillPruneResult,
  SpillEntries,
  SpillFile,
  Starters,
  ConversationPolicyMode,
  PolicyState,
  AttachmentPolicy, SandboxInfo, AssistantSettingsInfo, WorkflowSettingsInfo,
  MCPConfig,
  MCPInfo,
  MCPProbeResult,
  MCPServerConfig,
  MCPServerStatus,
  SessionInfo,
  SessionHit,
  SkillContent,
  SkillDocumentContent,
  SkillPackageFiles,
  SkillInfo,
  Snapshot,
  ShellJobRecord,
  ShellJobOutput,
  ToolCatalogEntry,
  BuiltinToolEntry,
  McpServerGroup,
  Message,
  ToolResult,
  SessionRunBrief,
  NotifyWebhookInput,
  NotifyWebhookStatus,
  NotifyWebhookView,
  RuleSpec,
} from "./types";
import { delegatedRequest, isDelegatedEmbed } from "./delegated";
import { OFFICE_STARTUP_TIMEOUT_MS, waitForOfficeStartup } from "@/agent/officeStartup";
import type { McpCall, McpCallsPage, McpCallStats } from "@/components/mcpMonitor";
import { requireMonitorAgentId } from "@/components/mcpMonitor";
import type { SkillEvent, SkillEventsPage, SkillEventStats } from "@/components/skillMonitor";
import type { ObservabilityStatus } from "@/components/observeStatus";
import type { StudioModelConfigSync, StudioSkillConfigSync, StudioToolConfigSync, StudioMcpConfigSync, StudioSessionCapabilities } from "@/agent/studioSessionCapabilities";
import type { SentinelSessionList, SentinelSessionDetail } from "./sentinelSessions";
import type { SkillLibraryCatalog } from "@/agent/platformTypes";
import { uploadFile, type UploadOptions } from "./upload";
import type { BrowserPickPreview, BrowserPickCommitRequest } from "@/agent/browserPicker";
import { decodeNativeOverlay, type BrowserBackendState, type NativeBrowserControl, type NativeBrowserInput, type NativeBrowserOverlay, type NativeBrowserPick, type NativeBrowserPickRequest, type NativeBrowserState, type NativeBrowserTarget } from "@/agent/nativeBrowser";

// The /embed/ mount serves this exact same app; its transport is the Yw
// parent bridge instead of pogo's own HTTP API. Re-exported so AgentView can
// branch on it without importing the bridge module directly.
// isDelegatedEmbed is true only for the exact /embed/ pathname, fixed at
// import time like `token` below: a page is either mounted by the parent or
// it is a normal pogo tab.
export { isDelegatedEmbed };

// The token arrives as a query parameter on the URL the server prints at
// startup, or on a link an operator hands out. It is kept in sessionStorage,
// which is what a reload and a duplicated tab read. The address bar keeps it
// only until the server has accepted it (ui-details 43): a key left there
// rides along in every screenshot and every copied link. When it is absent or
// rejected, boot stops at a gate (TokenGate.vue, StudioLogin.vue), whose
// submit is the only other writer — via setToken below.
const TOKEN_KEY = "pogo-token";

let cameFromLink = false;

function readToken(): string {
  // Guarded so importing this module outside a browser (a unit test) is harmless.
  if (typeof location === "undefined") return "";
  // Embedded mode never reads a token from the URL or storage — the parent's
  // postMessage handshake is the only authority there.
  if (isDelegatedEmbed) return "";
  const fromUrl = new URLSearchParams(location.search).get("token");
  if (fromUrl) {
    cameFromLink = true;
    sessionStorage.setItem(TOKEN_KEY, fromUrl);
    return fromUrl;
  }
  return sessionStorage.getItem(TOKEN_KEY) ?? "";
}

export const token = readToken();

/** Whether the key this page started with was read from the link that opened
 *  it. A gate uses it to say which key was refused: the link's, or a stored one. */
export const tokenFromLink = cameFromLink;

export function authHeaders(): HeadersInit {
  if (isDelegatedEmbed) return {};
  return token ? { Authorization: `Bearer ${token}` } : {};
}

function notifyAuthChange(authenticated: boolean) {
  if (typeof window !== "undefined") window.dispatchEvent(new CustomEvent("pogo:auth-changed", {detail: {authenticated}}));
}

/** Takes ?token= out of the address bar, in place: the entry in the tab's
 *  history is rewritten, not added to, so Back never returns to an address
 *  that carries the key. Every other parameter stays. */
function dropTokenFromAddress() {
  if (typeof location === "undefined" || typeof history === "undefined") return;
  const url = new URL(location.href);
  if (!url.searchParams.has("token")) return;
  url.searchParams.delete("token");
  history.replaceState(history.state ?? null, "", `${url.pathname}${url.search}${url.hash}`);
  // App.vue keeps its own copy of the query for its redirects; without this it
  // would write the key back with the next one.
  if (typeof window !== "undefined" && typeof window.dispatchEvent === "function" && typeof Event === "function") window.dispatchEvent(new Event("pogo:studio-navigation"));
}

// Answers that say nothing about the caller: these are served to anyone, so a
// 200 from them is not the server accepting a key.
const PUBLIC_API = /^\/api\/(?:auth\/status|login|logout|share\/)/;

let acceptedOnce = false;
// Whether the tab vouches for itself right now: its note is written and the
// app's root has been told. Unlike acceptedOnce it goes back to false when the
// sign-in is given up, so signing in again without a reload — the account
// form on the landing page does that — is noticed too.
let vouching = false;

/** A gated call succeeded: whoever this page is signed in as, the server has
 *  now said yes. The key in the address bar has done its job and leaves. */
function noteAccepted() {
  if (!vouching) {
    vouching = true;
    try { sessionStorage.setItem(ACCEPTED_KEY, "1"); } catch { /* no storage: the next load simply asks first */ }
    announceSignedIn(true);
  }
  if (acceptedOnce) return;
  acceptedOnce = true;
  dropTokenFromAddress();
}

/**
 * Tells the app's root that this page is, or is no longer, signed in: what
 * only a signed-in page may ask for (the icon library, what waits on the
 * user) starts and stops on it. Its own event, not "pogo:auth-changed": that
 * one means the credential itself changed, and streams start over on it.
 */
function announceSignedIn(signedIn: boolean) {
  if (typeof window === "undefined" || typeof window.dispatchEvent !== "function" || typeof CustomEvent !== "function") return;
  window.dispatchEvent(new CustomEvent("pogo:signed-in", { detail: { signedIn } }));
}

// A note the tab keeps for itself: the server took its sign-in on an earlier
// load. Nothing is believed because of it — the server is asked again — but
// the page may paint its frame while it waits for the answer.
const ACCEPTED_KEY = "pogo:signed-in";

/** Whether this tab's sign-in was accepted on an earlier load of the page. */
export function signedInBefore(): boolean {
  try { return typeof sessionStorage !== "undefined" && sessionStorage.getItem(ACCEPTED_KEY) === "1"; } catch { return false; }
}

/** The sign-in is gone — refused, or signed out: the tab stops vouching for itself. */
export function forgetSignedIn(): void {
  vouching = false;
  try { sessionStorage.removeItem(ACCEPTED_KEY); } catch { /* nothing was kept */ }
  announceSignedIn(false);
}

/** Whether the server has accepted this page's sign-in at least once since it
 *  loaded. A refusal after that is a key that stopped working halfway through
 *  — the gate then asks for it again in place instead of starting over. */
export function wasSignedIn(): boolean {
  return acceptedOnce;
}

let lapseCheck: Promise<void> | null = null;

/**
 * A gated call came back 401 on a page that was signed in. That alone does
 * not say the sign-in is gone: a few endpoints answer 401 for reasons of
 * their own (a feature that needs an account, a wrong current password). So
 * the one call every signed-in caller may make is asked; only if that is
 * refused too does the page hear "pogo:auth-expired", and whoever owns the
 * surface asks for the key again in place (ui-details 43).
 */
export function reportRefusal(): void {
  if (!acceptedOnce || lapseCheck || isDelegatedEmbed) return;
  if (typeof window === "undefined" || typeof window.dispatchEvent !== "function" || typeof Event !== "function") return;
  lapseCheck = fetch("/api/models", { headers: authHeaders(), cache: "no-store" })
    .then((res) => {
      if (res.status !== 401) return;
      // The tab stops vouching for itself first: what the app's root asks for
      // on its own (the icon library, what waits on the user) stops with it.
      forgetSignedIn();
      window.dispatchEvent(new Event("pogo:auth-expired"));
    })
    .catch(() => { /* No answer says nothing about the sign-in. */ })
    .finally(() => { lapseCheck = null; });
}

// A gate's way in: store the key where readToken looks, then the caller
// reloads the page — `token` above is fixed at import time. The address bar is
// never written to; a key still in it (a link's key that was refused) goes.
export function setToken(value: string) {
  // Guarded like readToken so unit tests can import this module.
  if (typeof location === "undefined") return;
  // And a no-op in embedded mode: no credential is ever written there.
  if (isDelegatedEmbed) return;
  sessionStorage.setItem(TOKEN_KEY, value);
  if (!value.trim()) forgetSignedIn();
  dropTokenFromAddress();
  notifyAuthChange(!!value.trim());
}

function authoredSkillPath(agentId: string, id: string, resource: "content" | "files" | "versions" | "export", path?: string, revision?: string) {
  if (!agentId || !id) throw new Error("Skill scope is required");
  const params = new URLSearchParams();
  if (path) params.set("path", path);
  if (revision) params.set("revision", revision);
  const query = params.toString();
  return `/api/apps/${encodeURIComponent(agentId)}/authored-skills/${encodeURIComponent(id)}/${resource}${query ? `?${query}` : ""}`;
}

function roomAuditQuery(filter: { before?: number; actor?: string; kinds?: readonly string[]; format?: string }): string {
  const q = new URLSearchParams();
  if (filter.before) q.set("before", String(filter.before));
  if (filter.actor) q.set("actor", filter.actor);
  if (filter.kinds?.length) q.set("kind", filter.kinds.join(","));
  if (filter.format) q.set("format", filter.format);
  const qs = q.toString();
  return qs ? `?${qs}` : "";
}

// A group conversation keeps its files under the room's own root, not under
// any member's. While one is open, workspace requests name the room so the
// server resolves the room's tree (and answers 404 to anyone outside it).
let roomContext = "";
export function setRoomContext(roomId: string | null | undefined): void {
  roomContext = roomId ?? "";
}
export function roomScoped(path: string): string {
  if (!roomContext || !/^\/api\/(files|workspace)(\/|\?|$)/.test(path)) return path;
  return `${path}${path.includes("?") ? "&" : "?"}room=${encodeURIComponent(roomContext)}`;
}

async function request<T>(method: string, path: string, body?: unknown, signal?: AbortSignal, finishResponse: (res: Response) => Promise<T> = finish<T>, headers: Record<string, string> = {}, keepalive = false): Promise<T> {
  // /embed/ reroutes every request() call through the parent bridge; no call
  // below this line — and no legacy /api fetch — happens in that mode.
  const computer = !!headers["X-Pogo-Computer"] || /^\/api\/(computers(?:\/|$)|sessions\/[^/]+\/computer-(selection|presence|control|stop|models)$)/.test(path);
  if (computer && isDelegatedEmbed) throw new Error("Computer requests are not delegated");
  if (isDelegatedEmbed) return delegatedRequest<T>(method, path, body);
  path = roomScoped(path);
  const res = await fetch(path, {
    method,
    // Never forward a pairing code or a short-lived selection ticket on a redirect.
    ...(computer ? { redirect: "error" as const, cache: "no-store" as const } : {}),
    ...(keepalive ? { keepalive: true } : {}),
    signal,
    headers: {
      ...authHeaders(),
      "Accept-Language": getLocale(),
      ...headers,
      ...(body === undefined ? {} : { "Content-Type": "application/json" }),
    },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (res.ok && !PUBLIC_API.test(path)) noteAccepted();
  else if (res.status === 401 && !PUBLIC_API.test(path)) reportRefusal();
  return finishResponse(res);
}

// The background-task module shares the authenticated/delegated transport;
// it cannot use this wrapper for arbitrary API paths or methods.
export function taskCenterRequest<T>(method: "GET" | "POST", path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
  // The account's inbox of results (web/task_inbox.go) is read and marked alongside.
  const read = method === "GET" && (/^\/api\/tasks(?:\?[^#]*)?$/.test(path) || path === "/api/tasks/inbox");
  const control = method === "POST" && (/^\/api\/tasks\/(schedule|sentinel)\/[^/?#]+\/(pause|resume)$/.test(path) || /^\/api\/task-runs\/[^/?#]+\/(cancel|retry)$/.test(path)
    || /^\/api\/tasks\/inbox\/(opened|seen)$/.test(path));
  if (!read && !control) throw new Error("Invalid background-task request path");
  return request<T>(method, path, body, signal);
}

export function projectGitRequest<T>(method: "GET" | "PUT" | "POST", sid: string, action: "" | "diff" | "commit" | "history", query: URLSearchParams, body?: unknown, signal?: AbortSignal): Promise<T> {
  if (!/^[a-zA-Z0-9_-]{1,160}$/.test(sid)) throw new Error("Invalid Git session");
  return request<T>(method, `/api/sessions/${sid}/project-git${action ? "/" + action : ""}?${query}`, body, signal);
}

export function pluginRequest<T>(action?: "install" | "configure" | "remove" | "inspect" | "dependencies" | "export", body?: unknown, signal?: AbortSignal): Promise<T> {
  const path = action ? `/api/plugins/${action}` : "/api/plugins";
  return request<T>(action && action !== "dependencies" ? "POST" : "GET", path, body, signal);
}

export function mcpEventRequest<T>(method: "GET" | "POST" | "PUT" | "DELETE", path: string, body?: unknown): Promise<T> {
  if (!/^\/api\/(?:me\/mcp-events|mcp\/events)\/[a-zA-Z0-9_/-]+(?:\?[^#]*)?$/.test(path)) throw new Error("Invalid MCP Events path");
  return request<T>(method, path, body, undefined, finishOffice<T>);
}

/** Internal workflows share authentication, while staying in the bound Agent API. */
export function agentWorkflowRequest<T>(method: "GET" | "POST" | "PUT", path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
  const read = method === "GET" && /^\/api\/apps\/[A-Za-z0-9_-]{1,160}\/agent-workflows$/.test(path);
  const action = method === "POST" && /^\/api\/apps\/[A-Za-z0-9_-]{1,160}\/agent-workflows\/(?:read|edit|enable|run|confirm)$/.test(path);
  const layout = (method === "GET" || method === "PUT") && /^\/api\/apps\/[A-Za-z0-9_-]{1,160}\/agent-workflows\/[A-Za-z0-9_-]{1,160}\/layout$/.test(path);
  if (!read && !action && !layout) throw new Error("Invalid Agent workflow request path");
  return request<T>(method, path, body, signal, finishOffice<T>);
}

// Office calls keep the workbench's authenticated/delegated transport. The
// editor service never receives the account credential through this helper.
export const OFFICE_REQUEST_TIMEOUT_MS = OFFICE_STARTUP_TIMEOUT_MS + 10_000;
export function officeRequest<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
  const libraryViewer = method === "POST" && /^\/api\/information\/entries\/inf_[a-f0-9]{32}\/office-view$/.test(path);
  if (!path.startsWith("/api/office/") && !path.startsWith("/office/bridge/") && !libraryViewer) throw new Error("Invalid Office request path");
  // GET bootstraps need the browser's scheme even when TLS ends at a proxy
  // and referrers are disabled. The server validates this authenticated hint
  // against Host, Origin and the existing document binding.
  const headers: Record<string, string> = typeof location === "undefined" ? {} : { "X-Pogo-Office-Origin": location.origin };
  if (signal?.aborted) return Promise.reject(signal.reason instanceof Error ? signal.reason : Object.assign(new Error("Office request was cancelled"), { name: "AbortError" }));
  const controller = new AbortController();
  const abort = () => controller.abort(signal?.reason instanceof Error ? signal.reason : Object.assign(new Error("Office request was cancelled"), { name: "AbortError" }));
  signal?.addEventListener("abort", abort, { once: true });
  const timer = setTimeout(() => controller.abort(Object.assign(new Error("Office request timed out after 5 minutes"), { name: "TimeoutError", code: "OFFICE_REQUEST_TIMEOUT", status: 504, timeoutMs: OFFICE_REQUEST_TIMEOUT_MS })), OFFICE_REQUEST_TIMEOUT_MS);
  // This wrapper never retries a request. In particular, a timed-out write has
  // an unknown outcome and must be reconciled using its original operation ID.
  // Keep the deadline active until finishOffice has consumed the full body.
  const task = isDelegatedEmbed ? delegatedRequest<T>(method, path, body, controller.signal) : request<T>(method, path, body, controller.signal, finishOffice<T>, headers);
  return waitForOfficeStartup(task, controller.signal).finally(() => {
    clearTimeout(timer);
    signal?.removeEventListener("abort", abort);
  });
}

// Office's bounded API returns {error:{code,message}}. Keep that envelope's
// identity for recovery decisions without changing other API error contracts.
async function finishOffice<T>(res: Response): Promise<T> {
  if (res.ok) return finish<T>(res);
  const text = await res.text();
  let data: Record<string, unknown> | undefined;
  try {
    const value: unknown = JSON.parse(text);
    if (value && typeof value === "object" && !Array.isArray(value)) data = value as Record<string, unknown>;
  } catch { /* Authentication middleware can return a plain-text error. */ }
  const nested = data?.error && typeof data.error === "object" && !Array.isArray(data.error) ? data.error as Record<string, unknown> : undefined;
  const message = typeof nested?.message === "string" && nested.message ? nested.message
    : typeof data?.error === "string" && data.error ? data.error
    : typeof data?.message === "string" && data.message ? data.message
    : !data && text ? text : `HTTP ${res.status}`;
  const code = typeof nested?.code === "string" ? nested.code : typeof data?.code === "string" ? data.code : undefined;
  throw Object.assign(hostAPIError(message), { status: res.status, code, details: data });
}

// finish is the shared tail of every request: 204 passes through, error bodies
// are parsed best-effort (the auth middleware's 401 is plain text), and a
// failure throws an Error carrying the status for the caller's 401 handling.
async function finish<T>(res: Response): Promise<T> {
  if (res.status === 204) return undefined as T;
  const text = await res.text();
  let data: { error?: string | { message?: string; code?: string }; code?: string; message?: string } | undefined;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = undefined;
    }
  }
  if (!res.ok) {
    const nested = data?.error && typeof data.error === "object" ? data.error : undefined;
    const message = typeof data?.error === "string" ? data.error : nested?.message || data?.message || (text || `HTTP ${res.status}`);
    throw Object.assign(hostAPIError(message), { status: res.status, code: nested?.code || data?.code, details: data });
  }
  return data as T;
}

const browserTargetQuery = (target?: NativeBrowserTarget) => target ? `?${new URLSearchParams(target as unknown as Record<string, string>)}` : "";

export interface ComponentVersion {
  role: string;
  version: string;
  image_id?: string;
}

export interface ComputerDevice {
  id: string;
  name: string;
  state: "ready" | "locked" | "paused" | "offline" | "unavailable";
  busy: boolean;
  capabilities: string[];
  fingerprint: string;
  pending_actions?: number;
  client_version?: string;
  preview_capable?: boolean;
  live_control?: boolean;
  desktop_fusion?: boolean;
  desktop_overview?: boolean; full_desktop?: boolean;
  managed?: boolean;
  control_connected?: boolean;
  active?: { state: string; agent: string; session: string; run: string; last_action?: string };
  history?: Array<{ at: number; state: string; action?: string; status?: string }>;
}

export interface ComputerApps {
  apps: { name: string; active: boolean }[];
  truncated: boolean;
}

export type ComputerModelIssue = "model_schema" | "model_vision" | "model_thinking" | "model_tools" | "model_parameters";
export interface ComputerModel {
  id: string;
  provider: string;
  compatibility?: "unknown" | "ready" | "adapted" | "unsupported";
  reason?: ComputerModelIssue;
}

export interface ComputerModels {
  current: string;
  models: ComputerModel[];
}

export interface ComputerCatalog {
  windows_download?: boolean;
  client_product?: "PogoConnect" | "PogoDive" | "AwesomeDive";
  client_version?: string;
  enabled: boolean;
  endpoint: string;
  server_fingerprint: string;
  devices: ComputerDevice[];
}

export type ComputerPresence = "pending" | "connecting" | "active" | "pausing" | "paused" | "resuming" | "stopping" | "stopped";
export interface AutomaticComputer {
  full_desktop?: boolean;
  vision_model?: string;
  ticket: string;
  device: string;
  name: string;
  fingerprint: string;
  control: boolean;
  visual: boolean;
}
export interface ComputerProgress {
  dive_reply?: { run: string; text: string };
  realtime?: {
    phase: string; active_app?: string; vision_model?: string; samples?: number; desktop_fusion?: boolean; desktop_overview?: boolean; full_desktop?: boolean;
    decisions?: number; decision_ms?: number; fast_steps?: number;
    execution_ms?: number; reporting?: boolean; overlap_ms?: number;
    repeat_reads?: number; coalesced_reads?: number; static_reads?: number; motion_reads?: number; read_limits?: number;
    structured?: boolean; corrections?: number; repairs?: number; last_rejection?: string;
    latest: number; presented: number; observations: number; changes: number; invalidated: number; actions: number;
  };
  state: ComputerPresence;
  device: string;
  revision?: number;
  reason?: string;
  last_action?: "verified" | "not_executed" | "dispatched" | "unknown";
  edits?: number;
}
export type ComputerCommand = { action: "pause" | "resume" } |
  ({ action: "steer"; text: string; amendment?: "append" | "replace" } & DiveGrounding);

export const computerApi = {
  downloadWindows: (signal?: AbortSignal) =>
    request<Blob>("GET", "/api/computers/client/windows-amd64", undefined, signal, async res => {
      if (!res.ok) return finish<Blob>(res);
      if (!/^application\/(?:zip|octet-stream)\b/i.test(res.headers.get("Content-Type") ?? "")) throw new Error("Unexpected installer response");
      return res.blob();
    }),
  list: (signal?: AbortSignal) => request<ComputerCatalog>("GET", "/api/computers", undefined, signal),
  preview: (id: string, options: { agent: string; quality: 1 | 2 | 3; fps: 1 | 3 | 5 | 10 | 15 }, signal: AbortSignal) =>
    request<ReadableStream<Uint8Array>>("POST", `/api/computers/${encodeURIComponent(id)}/preview`, options, signal, async res => {
      if (!res.ok) return finish<ReadableStream<Uint8Array>>(res);
      if (!res.body || res.headers.get("Content-Type")?.split(";")[0].trim().toLowerCase() !== "application/octet-stream") {
        void res.body?.cancel().catch(() => {});
        throw new Error("Unexpected desktop stream");
      }
      return res.body;
    }),
  apps: (id: string, signal?: AbortSignal) =>
    request<ComputerApps>("GET", `/api/computers/${encodeURIComponent(id)}/apps`, undefined, signal),
  approve: (body: { user_code: string; fingerprint: string; alias: string }) =>
    request<{ ok: true }>("POST", "/api/computers/pairings/approve", body),
  reconcile: (id: string, signal?: AbortSignal) =>
    request<{ pending_actions: number }>("POST", `/api/computers/${encodeURIComponent(id)}/reconcile`, {}, signal),
  forget: (id: string) => request<{ ok: true }>("DELETE", `/api/computers/${encodeURIComponent(id)}`),
  models: (sid: string, signal?: AbortSignal) =>
    request<ComputerModels>("GET", `/api/sessions/${encodeURIComponent(sid)}/computer-models`, undefined, signal),
  display: (device: string, body: {
    agent: string; display_id: string; sequence: number; phase: "listening" | "speaking" | "talking" | "muted" | "off";
  }, signal?: AbortSignal) => request<{ ok: true }>("POST", `/api/computers/${encodeURIComponent(device)}/dive-display`,
      body, signal, undefined, {}, body.phase === "off"),
  select: (sid: string, body: DiveGrounding & {
    display_id?: string; snapshot_only?: boolean; single_click?: boolean; reference_run?: string; clarified_click?: boolean;
    device: string; control: boolean; visual: boolean; realtime?: boolean; apps?: string[]; vision_model?: string; continuous?: boolean;
    desktop_fusion?: boolean; desktop_overview?: boolean; full_desktop?: boolean;
  }) =>
    request<{ ticket: string; expires_in: number }>("POST", `/api/sessions/${encodeURIComponent(sid)}/computer-selection`, body),
  presence: (sid: string, ticket: string, signal: AbortSignal) =>
    request<ComputerProgress>("POST", `/api/sessions/${encodeURIComponent(sid)}/computer-presence`, { ticket }, signal),
  control: (sid: string, ticket: string, revision: number, command: ComputerCommand, signal: AbortSignal) =>
    request<ComputerProgress>("POST", `/api/sessions/${encodeURIComponent(sid)}/computer-control`, { ticket, revision, ...command }, signal),
  stop: (sid: string, ticket: string, signal?: AbortSignal) =>
    request<{ state: "stopping" | "stopped" }>("POST", `/api/sessions/${encodeURIComponent(sid)}/computer-stop`, { ticket }, signal, undefined, {}, true),
};

export const api = {
  runtimeEnvironment: (signal?: AbortSignal) =>
    request<RuntimeEnvironmentInfo>("GET", "/api/runtime/environment", undefined, signal),
  refreshRuntimeEnvironment: (signal?: AbortSignal) =>
    request<RuntimeEnvironmentInfo>("POST", "/api/runtime/environment/refresh", {}, signal),
  webServices: (sid: string, signal?: AbortSignal) => request<{ services: WebServiceRecord[]; quota?: WebsiteQuota; default_lease_seconds?: number }>("GET", `/api/sessions/${encodeURIComponent(sid)}/web-services`, undefined, signal),
  startWebService: (sid: string, spec: WebServiceSpec, operation_id: string, signal?: AbortSignal) => request<WebServiceRecord>("POST", `/api/sessions/${encodeURIComponent(sid)}/web-services`, { ...spec, operation_id }, signal),
  webService: (sid: string, id: string, signal?: AbortSignal) => request<WebServiceRecord>("GET", `/api/sessions/${encodeURIComponent(sid)}/web-services/${encodeURIComponent(id)}`, undefined, signal),
  deleteWebService: (sid: string, id: string, signal?: AbortSignal) => request<void>("DELETE", `/api/sessions/${encodeURIComponent(sid)}/web-services/${encodeURIComponent(id)}`, undefined, signal),
  webServiceLogs: (sid: string, id: string, cursor = "", signal?: AbortSignal) => request<WebServiceLog>("GET", `/api/sessions/${encodeURIComponent(sid)}/web-services/${encodeURIComponent(id)}/logs?${new URLSearchParams({ cursor, limit_bytes: "65536" })}`, undefined, signal),
  webServiceAction: (sid: string, id: string, action: "stop" | "restart" | "renew", operation_id: string, signal?: AbortSignal, lease_seconds?: number) => request<WebServiceRecord>("POST", `/api/sessions/${encodeURIComponent(sid)}/web-services/${encodeURIComponent(id)}/${action}`, { operation_id, ...(action === "renew" ? { lease_seconds } : {}) }, signal),
  renameWebService: (sid: string, id: string, display_name: string, operation_id: string, signal?: AbortSignal) => request<WebServiceRecord>("POST", `/api/sessions/${encodeURIComponent(sid)}/web-services/${encodeURIComponent(id)}/rename`, { display_name, operation_id }, signal),
  openWebService: (sid: string, id: string, operation_id: string) => request<WebServiceOpenResponse>("POST", `/api/sessions/${encodeURIComponent(sid)}/web-services/${encodeURIComponent(id)}/previews`, { operation_id }),
  revokeWebService: (sid: string, id: string, grantId: string) => request<unknown>("DELETE", `/api/sessions/${encodeURIComponent(sid)}/web-services/${encodeURIComponent(id)}/previews/${encodeURIComponent(grantId)}`, undefined, undefined, finish<unknown>, {}, true),
  migrateBrowserURLs: (urls: string[]) =>
    request<{ mappings: { url: string; resolved_url?: string; error?: string }[] }>("POST", "/api/browser/migrate-urls", { urls }),
  browserState: (sid: string, signal?: AbortSignal, target?: NativeBrowserTarget) =>
    request<BrowserBackendState>("GET", `/api/sessions/${encodeURIComponent(sid)}/browser${browserTargetQuery(target)}`, undefined, signal),
  browserAuthoringCreate: (operation_id: string) => request<{ session_id: string; expires_in: number }>("POST", "/api/browser/authoring-sessions", { operation_id }),
  browserAuthoringClose: (sid: string) => request<void>("DELETE", `/api/browser/authoring-sessions/${encodeURIComponent(sid)}`),
  browserIcons: (sid: string, signal?: AbortSignal) =>
    request<{ icons: { url: string; favicon: string }[] }>("GET", `/api/sessions/${encodeURIComponent(sid)}/browser/icons`, undefined, signal),
  browserLiveTicket: (sid: string, target: NativeBrowserTarget, signal?: AbortSignal) =>
    request<{ ticket: string; expires_in: number }>("POST", `/api/sessions/${encodeURIComponent(sid)}/browser/live-ticket`, { context_ref: target.context_ref, tab_id: target.tab_id }, signal),
  browserMediaRelayTicket: (sid: string, input: NativeBrowserTarget & { generation: number; media_epoch: string; live_ticket: string }, signal?: AbortSignal) =>
    request<unknown>("POST", `/api/sessions/${encodeURIComponent(sid)}/browser/media-relay-ticket`, { context_ref: input.context_ref, tab_id: input.tab_id, generation: input.generation, media_epoch: input.media_epoch, live_ticket: input.live_ticket }, signal),
  browserTabs: (sid: string, input: { action: "new" | "close"; op_id: string; context_ref: string; tab_id?: string; lease_token?: string; generation?: number; control_epoch?: number }) =>
    request<{ tab_id: string; context_ref: string; state: NativeBrowserState; lease_token?: string }>("POST", `/api/sessions/${encodeURIComponent(sid)}/browser/tabs`, input),
  browserControl: (sid: string, mode: "human" | "agent", options: NativeBrowserTarget & { lease_token?: string; force?: boolean; adopt_if_unowned?: true; generation?: number; control_epoch?: number }) =>
    request<NativeBrowserControl>("POST", `/api/sessions/${encodeURIComponent(sid)}/browser/control`, { mode, context_ref: options.context_ref, tab_id: options.tab_id, lease_token: options.lease_token, force: options.force,
      adopt_if_unowned: options.adopt_if_unowned, generation: options.generation, control_epoch: options.control_epoch }),
  browserInput: (sid: string, input: NativeBrowserInput, lease_token: string, target: NativeBrowserTarget & { generation: number }) =>
    request<NativeBrowserState>("POST", `/api/sessions/${encodeURIComponent(sid)}/browser/input`, { ...input, lease_token, context_ref: target.context_ref, target_tab: target.tab_id, generation: target.generation }),
  browserPickPreview: (sid: string, point: NativeBrowserPickRequest, signal?: AbortSignal) =>
    request<BrowserPickPreview>("POST", `/api/sessions/${encodeURIComponent(sid)}/browser/pick/preview`, { context_ref: point.context_ref, tab_id: point.tab_id, version: point.version, x: point.x, y: point.y }, signal),
  browserPick: (sid: string, point: NativeBrowserPickRequest | BrowserPickCommitRequest, signal?: AbortSignal) =>
    request<NativeBrowserPick>("POST", `/api/sessions/${encodeURIComponent(sid)}/browser/pick`, { context_ref: point.context_ref, tab_id: point.tab_id, version: point.version, x: point.x, y: point.y, ...("preview_token" in point ? { preview_token: point.preview_token } : {}) }, signal),
  /** `version` grants coordinate authority only for a stable page; `pick_version`
   * names the screenshot for element selection, also while the page changes. */
  browserFrame: async (sid: string, signal?: AbortSignal, target?: NativeBrowserTarget): Promise<{ blob: Blob; version: string; pick_version: string; identity: string; context_ref: string; viewed_tab: string; overlay: NativeBrowserOverlay | null }> => {
    const res = await fetch(`/api/sessions/${encodeURIComponent(sid)}/browser/frame${browserTargetQuery(target)}`, {
      headers: authHeaders(), cache: "no-store", signal,
    });
    if (!res.ok) return finish<never>(res);
    if (!res.headers.get("Content-Type")?.startsWith("image/")) throw new Error("Browser frame did not return an image");
    const version = res.headers.get("X-Browser-Version") ?? "";
    return { blob: await res.blob(), version, pick_version: res.headers.get("X-Browser-Pick-Version") ?? "", identity: res.headers.get("X-Browser-Frame-Identity") ?? "", context_ref: res.headers.get("X-Browser-Context-Ref") ?? "", viewed_tab: res.headers.get("X-Browser-Viewed-Tab") ?? "", overlay: decodeNativeOverlay(res.headers.get("X-Browser-Overlay"), version) };
  },
  models: () => request<{ models: ModelInfo[]; default: string }>("GET", "/api/models"),

  memoryNotes: (sessionId: string) => request<MemoryCatalog>("GET", `/api/sessions/${encodeURIComponent(sessionId)}/memory`),
  saveMemoryNote: (sessionId: string, input: Pick<MemoryNote, "path" | "type" | "content">) =>
    request<MemoryNote>("PUT", `/api/sessions/${encodeURIComponent(sessionId)}/memory`, input),
  deleteMemoryNote: (sessionId: string, path: string) =>
    request<{ deleted: boolean }>("DELETE", `/api/sessions/${encodeURIComponent(sessionId)}/memory?path=${encodeURIComponent(path)}`),

  managedMemoryCatalog: () => request<ManagedMemoryCatalog>("GET", "/api/memory/catalog"),
  // The 记忆与偏好 page: the user's memory switch, their preferences and clearing a memory.
  memoryOverview: () => request<MemoryOverview>("GET", "/api/memory/overview"),
  setMemoryPaused: (paused: boolean) => request<{ paused: boolean }>("PUT", "/api/memory/paused", { paused }),
  setMemoryReadGlobal: (readGlobal: boolean) => request<{ read_global: boolean }>("PUT", "/api/memory/global", { read_global: readGlobal }),
  deleteMemoryPreference: (scopeId: string, id: string) =>
    request<void>("DELETE", `/api/memory/preferences?scope_id=${encodeURIComponent(scopeId)}&id=${encodeURIComponent(id)}`),
  clearMemory: (scopeId: string) =>
    request<{ removed: number }>("POST", `/api/memory/clear?scope_id=${encodeURIComponent(scopeId)}`),
  saveManagedMemoryNote: (scopeId: string, input: ManagedMemoryNoteInput) =>
    request<MemoryNote>("PUT", `/api/memory/notes?scope_id=${encodeURIComponent(scopeId)}`, input),
  deleteManagedMemoryNote: (scopeId: string, path: string, expectedModified?: string) =>
    request<{ deleted: boolean }>("DELETE", `/api/memory/notes?scope_id=${encodeURIComponent(scopeId)}&path=${encodeURIComponent(path)}${expectedModified !== undefined ? `&expected_modified=${encodeURIComponent(expectedModified)}` : ""}`),
  // Memory consolidation of an Agent scope: the state and the record of the last run.
  memoryConsolidation: (scopeId: string) =>
    request<MemoryConsolidationView>("GET", `/api/memory/consolidation?scope_id=${encodeURIComponent(scopeId)}`),
  consolidateMemory: (scopeId: string) =>
    request<MemoryConsolidationView>("POST", `/api/memory/consolidate?scope_id=${encodeURIComponent(scopeId)}`),
  memoryHistory: (scopeId: string, path: string) =>
    request<{ versions: MemoryNoteVersion[] }>("GET", `/api/memory/history?scope_id=${encodeURIComponent(scopeId)}&path=${encodeURIComponent(path)}`),
  restoreMemoryVersion: (scopeId: string, body: { path: string; version: string }) =>
    request<MemoryNote>("POST", `/api/memory/history/restore?scope_id=${encodeURIComponent(scopeId)}`, body),

  // The Studio workbench requests the pinned session selection; management
  // deliberately omits sessionId to inspect the whole installed library.
  skills: (sessionId?: string) => request<{ skills: SkillInfo[] }>(
    "GET", `/api/skills${sessionId ? `?session_id=${encodeURIComponent(sessionId)}` : ""}`,
  ),

  // Paths are package-relative; the server resolves them within the selected
  // Skill and checks session access again for every document.
  skillContent: (name: string, sessionId?: string, path?: string) =>
    request<SkillContent>("GET", `/api/skills/content?name=${encodeURIComponent(name)}${sessionId ? `&session_id=${encodeURIComponent(sessionId)}` : ""}${path ? `&path=${encodeURIComponent(path)}` : ""}`),

  // Installs a skill bundle from a zip. The server validates the structure
  // (SKILL.md at the root or one wrapper directory), installs under the user
  // skills directory and reloads, so the bundle is live without a restart.
  // XHR rather than fetch: the body may be gigabytes, and upload.onprogress
  // plus a real abort are the two things a long transfer owes its user.
  uploadSkill: (
    file: File,
    opts?: UploadOptions,
  ): Promise<SkillUploadResult> =>
    uploadFile<SkillUploadResult>("/api/skills/upload", file, { ...opts, headers: authHeaders() }),

  // Answers a confirm_replace upload: "replace" installs the parked bytes and
  // force-deletes the other versions of the same package, "keep-old" discards
  // them and leaves the installed versions untouched.
  resolveSkillUpload: (token: string, action: "replace" | "keep-old") =>
    request<SkillUploadResult>("POST", "/api/skills/upload/resolve", { token, action }),

  skillLibrary: () => request<SkillLibraryCatalog>("GET", "/api/manage/skills"),
  managedSkillContent: (id: string, path?: string) => request<SkillDocumentContent>("GET", `/api/manage/skills/${encodeURIComponent(id)}/content${path ? `?path=${encodeURIComponent(path)}` : ""}`),
  saveManagedSkillContent: (id: string, content: string, expectedRevision: string) => request<SkillDocumentContent>("PUT", `/api/manage/skills/${encodeURIComponent(id)}/content`, { content, expected_revision: expectedRevision }),
  managedSkillFiles: (id: string, path?: string) => request<SkillPackageFiles>("GET", `/api/manage/skills/${encodeURIComponent(id)}/files${path ? `?path=${encodeURIComponent(path)}` : ""}`),
  authoredSkills: (agentId: string) => request<{ skills: AuthoredSkillSummary[] }>("GET", `/api/apps/${encodeURIComponent(agentId)}/authored-skills`),
  authoredSkillContent: (agentId: string, id: string, path?: string, revision?: string) => request<SkillDocumentContent>("GET", authoredSkillPath(agentId, id, "content", path, revision)),
  saveAuthoredSkillContent: (agentId: string, id: string, content: string, expectedRevision: string) => request<SkillDocumentContent>("PUT", authoredSkillPath(agentId, id, "content"), { content, expected_revision: expectedRevision }),
  authoredSkillFiles: (agentId: string, id: string, path?: string, revision?: string) => request<SkillPackageFiles>("GET", authoredSkillPath(agentId, id, "files", path, revision)),
  authoredSkillVersions: (agentId: string, id: string) => request<{ versions: AuthoredSkillVersion[]; current_revision: string }>("GET", authoredSkillPath(agentId, id, "versions")),
  exportAuthoredSkill: (agentId: string, id: string, revision?: string) => request<Blob>("GET", authoredSkillPath(agentId, id, "export", undefined, revision), undefined, undefined, async res => {
    if (!res.ok) return finish<never>(res);
    if (!res.headers.get("Content-Type")?.toLowerCase().startsWith("application/zip")) throw new Error("Skill export did not return a ZIP");
    return res.blob();
  }),
  disableSkill: (id: string) => request<{ disabled: boolean }>("POST", `/api/manage/skills/${encodeURIComponent(id)}/disable`, {}),
  // force skips the reference check: agents/sessions that pinned the skill
  // keep their transcripts and simply lose it (dynamic unload).
  deleteSkill: (id: string, force = false) => request<{ deleted: boolean; cleanup_pending: boolean }>("DELETE", `/api/manage/skills/${encodeURIComponent(id)}${force ? "?force=1" : ""}`),

  // The manifest tool catalog: every declared tool, registered or not. Same
  // once-at-boot rule as skills — the set is fixed for the server's life.
  tools: (sessionId?: string, agentId?: string) => request<{ tools: ToolCatalogEntry[]; mcp: McpServerGroup[]; builtin?: BuiltinToolEntry[]; mcp_methods?: { server: string; name: string; plugin_id?: string; wire_name: string; description: string }[] }>(
    "GET", `/api/tools${sessionId ? `?session_id=${encodeURIComponent(sessionId)}` : agentId ? `?agent_id=${encodeURIComponent(agentId)}` : ""}`,
  ),

  studioSessionCapabilities: (agentId: string, sessionId: string) =>
    request<StudioSessionCapabilities>("GET", `/api/apps/${encodeURIComponent(agentId)}/sessions/${encodeURIComponent(sessionId)}/capabilities`),
  syncStudioModelConfig: (agentId: string, sessionId: string) =>
    request<StudioModelConfigSync>("POST", `/api/apps/${encodeURIComponent(agentId)}/sessions/${encodeURIComponent(sessionId)}/model-config/sync`, {}),
  syncStudioToolConfig: (agentId: string, sessionId: string) =>
    request<StudioToolConfigSync>("POST", `/api/apps/${encodeURIComponent(agentId)}/sessions/${encodeURIComponent(sessionId)}/tools-config/sync`, {}),
  syncStudioSkillConfig: (agentId: string, sessionId: string) =>
    request<StudioSkillConfigSync>("POST", `/api/apps/${encodeURIComponent(agentId)}/sessions/${encodeURIComponent(sessionId)}/skill-config/sync`, {}),
  syncStudioMcpConfig: (agentId: string, sessionId: string) =>
    request<StudioMcpConfigSync>("POST", `/api/apps/${encodeURIComponent(agentId)}/sessions/${encodeURIComponent(sessionId)}/mcp-config/sync`, {}),

  // Read-only registry used to migrate saved browser entrypoints.
  panels: (signal?: AbortSignal) => request<{ panels: PanelInfo[]; auto_register: boolean }>("GET", "/api/panels", undefined, signal),

  // Empty-state cards contributed by the loaded skills (or, once saved, the
  // user-edited override). The server re-reads the files each time, so a
  // reload is enough to pick up an edit.
  starters: () => request<{ starters: Starters }>("GET", "/api/starters"),

  // Saves the user-edited starter set. One PUT of the whole set: the editor
  // seeds itself with the effective cards, so nothing else is lost. Pass the
  // followups from the GET straight back — the editor only knows cards.
  saveStarters: (set: { heading?: string; send?: boolean; cards: unknown[]; followups?: unknown }) =>
    request<{ ok: boolean; cards: number; warnings?: string[] }>("PUT", "/api/starters", set),

  saveStarterAssets: (sid: string, input: { prompt?: string; parts: MessageInputPart[]; input_layout?: InputLayout }) =>
    request<{ prompt: string; parts: MessageInputPart[]; input_layout?: InputLayout; attachments: AttachmentMeta[] }>("POST", `/api/sessions/${encodeURIComponent(sid)}/starter-assets`, input),
  resolveStarterAssets: (sid: string, input: { prompt?: string; parts: MessageInputPart[]; input_layout?: InputLayout }) =>
    request<{ prompt: string; parts: MessageInputPart[]; input_layout?: InputLayout; attachments: AttachmentMeta[] }>("POST", `/api/sessions/${encodeURIComponent(sid)}/starter-assets/resolve`, input),

  // ── Login (password mode) ────────────────────────────────────────────────
  // Which gate the deployment uses: "token" (classic) or "password" (a
  // users.json exists server-side). Public by design — it answers "how do I
  // log in", nothing about who can.
  authStatus: () =>
    request<{
      mode: "token" | "password" | "delegated";
      password: boolean;
      user: string;
      admin: boolean;
      version?: string;
      commit?: string;
      built_at?: string;
      components?: ComponentVersion[];
      computer_use?: boolean;
    }>("GET", "/api/auth/status"),

  // Token-mode validation probe: /api/auth/status is deliberately public
  // (always 200), so a candidate access key is checked against an
  // authenticated route before it is stored. A wrong key must reach the
  // login form as an error, not as a silent reload back to the form.
  verifyAccessKey: async (key: string): Promise<void> => {
    const res = await fetch("/api/models", { headers: { Authorization: `Bearer ${key}` } });
    if (!res.ok) {
      throw Object.assign(new Error(`HTTP ${res.status}`), { status: res.status });
    }
  },

  // The accounts list behind the settings' account panel. Admin-only
  // server-side; hashes and token values never leave the server.
  accounts: () =>
    request<{ accounts: { username: string; created?: string; admin?: boolean; has_token: boolean }[] }>(
      "GET",
      "/api/accounts",
    ),

  // The account panel's delete action. Admin-gated server-side, and the
  // server refuses admin rows; deleting revokes the row's password, fixed
  // token and MCP credentials on the spot.
  deleteAccount: (username: string) =>
    request<{ ok: true }>("DELETE", `/api/accounts/${encodeURIComponent(username)}`),
  // The account panel's "new account" action. Admin-gated server-side; the
  // new row is an ordinary user carrying its own access key (users.json
  // "token"), the key that person types into the sign-in page's access-key
  // tab. The password is optional. Failures carry a code: username_taken,
  // access_key_taken, invalid_username, invalid_access_key, invalid_password.
  createAccount: (payload: { username: string; access_key: string; password?: string }) =>
    request<{ ok: true; username: string }>("POST", "/api/accounts", payload),
  // Account avatars (web/avatars.go): which accounts have one, at which
  // version; an upload replaces the caller's own (raw image bytes); removing
  // it brings the first-character face back.
  avatars: () => request<{ avatars: Record<string, number> }>("GET", "/api/avatars"),
  uploadAvatar: async (image: Blob) => {
    const res = await fetch("/api/me/avatar", {
      method: "PUT",
      headers: { ...authHeaders(), "Accept-Language": getLocale(), "Content-Type": image.type || "application/octet-stream" },
      body: image,
    });
    return finish<{ ok: true; version: number }>(res);
  },
  removeAvatar: () => request<void>("DELETE", "/api/me/avatar"),

  // Password login sets an HttpOnly session cookie; success is all the
  // caller needs (the cookie rides along on every later fetch, same-origin).
  login: async (username: string, password: string) => {
    const result = await request<{ ok: true }>("POST", "/api/login", { username, password });
    notifyAuthChange(true);
    return result;
  },

  logout: () => {
    notifyAuthChange(false);
    return request<{ ok: true }>("POST", "/api/logout");
  },

  // The settings pane's change-password action. "current" accepts the old
  // password or the web token (the recovery path for whoever holds the
  // operator key); the server re-verifies it, rate-limits guesses, and
  // rewrites users.json with a fresh hash.
  changePassword: (payload: { username?: string; current?: string; next: string }) =>
    request<{ ok: true }>("POST", "/api/auth/password", payload),

  sessions: (signal?: AbortSignal) => request<{ sessions: SessionInfo[]; cwd: string }>("GET", "/api/sessions", undefined, signal),
  // The caller's conversations across Agents, most recently active first, a
  // page at a time (web/session_pages.go): the first page also carries every
  // pinned conversation and the caller's group conversations; `next` is the
  // cursor of the page after it, absent on the last. Each row names its Agent.
  sessionPage: (limit: number, cursor?: string, signal?: AbortSignal) =>
    request<{ sessions: SessionInfo[]; cwd: string; next?: string }>(
      "GET",
      `/api/sessions?limit=${limit}${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ""}`,
      undefined,
      signal,
    ),

  // Full-text search across every saved transcript — served by the session
  // index's FTS on the server, falling back to a scan when the index is off.
  // Best matches first, limit-capped.
  sessionSearch: (q: string, limit = 20, signal?: AbortSignal) =>
    request<{ hits: SessionHit[]; q: string }>(
      "GET",
      `/api/sessions/search?q=${encodeURIComponent(q)}&limit=${limit}`,
      undefined,
      signal,
    ),

  // The sidebar working indicators' cheap poll: just the ids with a run in
  // flight, from memory — unlike sessions() above, nothing is read off disk.
  // busy: sessions with a run under way. rooms: the caller's group
  // conversations with unread lines, by session id (absent when none).
  /** A hidden page asking after the runs it saw going (ui-details 42). */
  /** notify: asked by a hidden page that will show the notification itself, so the account's webhook stays quiet meanwhile (web/notify_webhook.go). */
  sessionRuns: (ids: readonly string[], signal?: AbortSignal, notify = false) => request<{ runs: Record<string, SessionRunBrief> }>("GET", `/api/sessions/runs?ids=${ids.map(encodeURIComponent).join(",")}${notify ? "&notify=1" : ""}`, undefined, signal),
  // The account's own notification webhook (parity list #2): written, never read back.
  notifyWebhook: () => request<NotifyWebhookView>("GET", "/api/me/notify-webhook"),
  saveNotifyWebhook: (input: NotifyWebhookInput) => request<NotifyWebhookView>("PUT", "/api/me/notify-webhook", input),
  deleteNotifyWebhook: () => request<NotifyWebhookView>("DELETE", "/api/me/notify-webhook"),
  testNotifyWebhook: () => request<NotifyWebhookStatus>("POST", "/api/me/notify-webhook/test"),
  /** The context a conversation holds, by category (core-context; 409 while a run has not been measured). */
  sessionContext: (sid: string, signal?: AbortSignal) => request<import("@/agent/contextBreakdown").ContextBreakdownWire>("GET", `/api/sessions/${encodeURIComponent(sid)}/context`, undefined, signal),
  /** An authorized detail from the same context snapshot, fetched only when opened. */
  sessionContextDetail: (sid: string, id: string, signal?: AbortSignal) => request<import("@/agent/contextBreakdown").ContextDetail>("GET", `/api/sessions/${encodeURIComponent(sid)}/context/detail?id=${encodeURIComponent(id)}`, undefined, signal),
  sessionsActivity: (signal?: AbortSignal) => request<{ busy: string[]; waiting?: string[]; resuming?: Record<string, number>; resume_kinds?: Record<string, string>; rooms?: Record<string, { unread: number; mentioned?: boolean; requests?: number }> }>("GET", "/api/sessions/activity", undefined, signal),

  // workspace is a directory relative to the server root; "" or omitted picks
  // the root itself.
  createSession: (model?: string, workspace?: string, approvalMode?: ConversationPolicyMode) =>
    request<{ session_id: string; path: string; model: string; provider: string; workspace: string }>(
      "POST",
      "/api/sessions",
      { model, workspace, ...(approvalMode ? { approval_mode: approvalMode } : {}) },
    ),

  session: (sid: string, signal?: AbortSignal) => request<{ session_id: string; snapshot: Snapshot; background_task?: BackgroundTaskSessionIdentity; agent_workflow?: { owner_id: string; agent_id: string; workflow_id: string; run_id: string; source_session_id?: string }; sentinel?: { watch_id: string; parent_session_id?: string; agent_id: string; title?: string } }>("GET", `/api/sessions/${encodeURIComponent(sid)}`, undefined, signal),
  /** Who a session is (task, workflow node, sentinel or plain conversation),
   * without its transcript: for views that take the transcript from the stream. */
  /** The full parts a lite snapshot shortened: results by call id, messages by id. */
  sessionFull: (sid: string, parts: { calls: string[]; messages: string[] }, signal?: AbortSignal) => {
    const params = new URLSearchParams();
    if (parts.calls.length) params.set("calls", parts.calls.join(","));
    if (parts.messages.length) params.set("messages", parts.messages.join(","));
    return request<{ results: Record<string, ToolResult>; messages: Message[] }>("GET", `/api/sessions/${encodeURIComponent(sid)}/full?${params}`, undefined, signal);
  },
  sessionIdentity: (sid: string, signal?: AbortSignal) => request<{ session_id: string; background_task?: BackgroundTaskSessionIdentity; agent_workflow?: { owner_id: string; agent_id: string; workflow_id: string; run_id: string; source_session_id?: string }; sentinel?: { watch_id: string; parent_session_id?: string; agent_id: string; title?: string } }>("GET", `/api/sessions/${encodeURIComponent(sid)}?snapshot=0`, undefined, signal),

  shellTasks: (sid: string, signal?: AbortSignal) =>
    request<{ tasks: ShellJobRecord[] }>("GET", `/api/sessions/${encodeURIComponent(sid)}/shell-tasks`, undefined, signal),
  shellTaskOutput: (sid: string, taskId: string, offset = 0, limit = 65536, signal?: AbortSignal) =>
    request<ShellJobOutput>("GET", `/api/sessions/${encodeURIComponent(sid)}/shell-tasks/${encodeURIComponent(taskId)}/output?${new URLSearchParams({ offset: String(Math.max(0, Math.trunc(offset))), limit: String(Math.min(65536, Math.max(1, Math.trunc(limit)))) })}`, undefined, signal),
  stopShellTask: (sid: string, taskId: string, reason?: string) =>
    request<{ task: ShellJobRecord }>("POST", `/api/sessions/${encodeURIComponent(sid)}/shell-tasks/${encodeURIComponent(taskId)}/stop`, reason ? { reason } : {}),

  sentinelSessions: (sid: string, signal?: AbortSignal) =>
    request<SentinelSessionList>("GET", `/api/sessions/${encodeURIComponent(sid)}/sentinels`, undefined, signal),
  sentinelSession: (watchId: string, signal?: AbortSignal) =>
    request<SentinelSessionDetail>("GET", `/api/tasks/sentinel/${encodeURIComponent(watchId)}/session`, undefined, signal),

  // Shared answers. create snapshots one exchange — the question named by its
  // timeline id (the hub's u<N>, the same id a rewind targets) plus the
  // exchange's whole timeline projection — and returns the public path; view
  // is the one API path that needs no credentials (the server exempts GET
  // /api/share/*), which is what makes the link shareable.
  createShare: (sid: string, messageId: string) =>
    request<{ id: string; url: string; created_at: number }>(
      "POST",
      `/api/sessions/${sid}/share`,
      { message_id: messageId },
    ),
  shareView: (id: string) => request<ShareEntry>("GET", `/api/share/${encodeURIComponent(id)}`),
  // The conversation's shares, and taking one back (core-review): only for
  // whoever may share there. A share taken back answers like one that never
  // existed; revoking one already gone is a 404.
  listShares: (sid: string) =>
    request<{ shares: SharedLink[] }>("GET", `/api/sessions/${encodeURIComponent(sid)}/shares`),
  revokeShare: (sid: string, id: string) =>
    request<{ ok: boolean }>("DELETE", `/api/sessions/${encodeURIComponent(sid)}/shares/${encodeURIComponent(id)}`),

  // A fresh read off disk, not the in-memory hub: the only view that follows a
  // transcript another process is still writing, which is what a delegated
  // run's file is. The dock's subagent sheet polls this.
  transcript: (sid: string, signal?: AbortSignal) =>
    request<{ session_id: string; snapshot: Snapshot }>("GET", `/api/sessions/${encodeURIComponent(sid)}/transcript`, undefined, signal),
  retainedSubagentTranscript: (sid: string, agentId: string, signal?: AbortSignal) =>
    request<{ session_id: string; snapshot: Snapshot; running?: boolean }>("GET", `/api/sessions/${encodeURIComponent(sid)}/subagents/${encodeURIComponent(agentId)}/transcript`, undefined, signal),

  deleteSession: (sid: string) => request<void>("DELETE", `/api/sessions/${sid}`),

  // Pin, rename and the archive are sidebar edits; each field may be sent on its own.
  updateSession: (sid: string, patch: { title?: string; pinned?: boolean; archived?: boolean }) =>
    request<void>("PATCH", `/api/sessions/${sid}`, patch),

  // A new conversation of the same Agent holding this one's history (the
  // sidebar's "复制到新会话"), named as the page asks.
  copySession: (sid: string, title: string) =>
    request<{ id: string }>("POST", `/api/sessions/${encodeURIComponent(sid)}/copy`, { title }),

  // The portable backup pair. Export is a download link (Content-Disposition
  // comes from the server); import takes the export's text and writes each
  // entry as a NEW session — the original file is never touched.
  importSessions: (text: string) =>
    request<SessionImportResult>("POST", "/api/sessions/import", JSON.parse(text)),

  // The Markdown reading copy's way back — the ⋮ menu only hands out
  // Markdown, so this is the import that matches what users actually have.
  // workspace is the folder the import was started from (root-relative,
  // "" = the root): the imported session groups under it, not under the
  // document's own 工作目录 row.
  importSessionMarkdown: (markdown: string, workspace?: string) =>
    request<SessionImportResult>("POST", "/api/sessions/import", { markdown, workspace }),

  // Returns 409 when a run is already in progress; the caller surfaces that as
  // "the agent is busy" rather than retrying. attachments are workspace paths
  // from uploadAttachment ("uploads/report.docx"); a turn may be attachment-
  // only (prompt empty) but not empty. clientId is the sender's optimistic-
  // bubble id, echoed on the user_message event so the placeholder can retire.
  // This is always a request for the Agent: in a group conversation that
  // keeps chat in the room, a member's chat line goes through postRoomMessage,
  // so inside a room this says so explicitly (outside one the field means
  // nothing and is left out).
  send: (sid: string, prompt: string, attachments?: string[], clientId?: string, parts?: MessageInputPart[], inputLayout?: InputLayout, retry?: boolean, computerTicket?: string) => {
    if (computerTicket !== undefined && (!computerTicket || roomContext || retry || isDelegatedEmbed)) throw new Error("Invalid computer submission");
    return request<{ run_id: string; computer?: AutomaticComputer }>("POST", `/api/sessions/${sid}/messages`, {
      prompt,
      // The page's "retry" after a failed run: the words go as any message;
      // the mark makes the turn read as retried (walkthrough 13).
      ...(retry ? { retry: true } : {}),
      ...(roomContext ? { to_agent: true } : {}),
      ...(attachments && attachments.length ? { attachments } : {}),
      ...(clientId ? { client_id: clientId } : {}),
      ...(parts ? { parts, input_layout: inputLayout ?? "top" } : {}),
    }, undefined, undefined, computerTicket ? { "X-Pogo-Computer": computerTicket } : {});
  },

  // Session attachments: files land in the session's own workspace under
  // uploads/, where the read tools, the docs skill and the file tree all
  // operate. attachmentUrl points at the raw bytes through the files endpoint
  // (an <img> cannot set headers, hence the query token). dir is the
  // folder-upload half — the slash-separated subdir under uploads/ the file
  // keeps; omitted for a flat upload, sanitized server-side before use.
  uploadAttachment: async (
    sid: string,
    file: Blob,
    name: string,
    dir?: string,
    onProgress?: (loaded: number) => void,
  ): Promise<AttachmentMeta> => {
    const form = new FormData();
    form.append("file", file, name);
    if (dir) form.append("dir", dir);
    // fetch has no upload-progress channel (request streams measure the wrong
    // side), so a send that counts its bytes rides XHR; the plain call stays
    // fetch.
    if (onProgress) {
      return new Promise<AttachmentMeta>((resolve, reject) => {
        const xhr = new XMLHttpRequest();
        xhr.open("POST", `/api/sessions/${sid}/attachments`);
        for (const [k, v] of Object.entries(authHeaders())) xhr.setRequestHeader(k, v);
        xhr.setRequestHeader("Accept-Language", getLocale());
        xhr.upload.onprogress = (e) => {
          if (e.lengthComputable) onProgress(e.loaded);
        };
        xhr.onload = () => {
          if (xhr.status >= 200 && xhr.status < 300) {
            resolve(JSON.parse(xhr.responseText) as AttachmentMeta);
            return;
          }
          let message = gt("apiErrors.uploadFailed", { status: xhr.status });
          try {
            message = (JSON.parse(xhr.responseText) as { error?: string }).error ?? message;
          } catch {
            /* plain-text errors keep the default */
          }
          reject(hostAPIError(message));
        };
        xhr.onerror = () => reject(new Error(gt("apiErrors.uploadNetwork")));
        xhr.send(form);
      });
    }
    const res = await fetch(`/api/sessions/${sid}/attachments`, {
      method: "POST",
      headers: { ...authHeaders(), "Accept-Language": getLocale() },
      body: form,
    });
    if (!res.ok) {
      let message = gt("apiErrors.uploadFailed", { status: res.status });
      try {
        message = (await res.json()).error ?? message;
      } catch {
        /* plain-text errors keep the default */
      }
      throw hostAPIError(message);
    }
    return res.json();
  },

  // Group conversations (rooms).
  rooms: () => request<{ rooms: import("./types").RoomView[] }>("GET", "/api/rooms").then((r) => r.rooms ?? []),
  room: (roomId: string) => request<{ room: import("./types").RoomView }>("GET", `/api/rooms/${encodeURIComponent(roomId)}`).then((r) => r.room),
  // from starts the room from one of the caller's own conversations with
  // this Agent: the words of its latest `bring` messages and the files picked.
  createRoom: (agentId: string, title: string, members: string[], from?: { from_session: string; bring: number; files: string[] }) =>
    request<{ room: import("./types").RoomView; session_id: string; agent_id: string }>("POST", `/api/apps/${encodeURIComponent(agentId)}/rooms`, { title, members, ...(from ?? {}) }),
  /** A room around the caller's own Agent; every member brings theirs. */
  createMyRoom: (title: string, members: string[], from?: { from_session: string; bring: number; files: string[] }) =>
    request<{ room: import("./types").RoomView; session_id: string; agent_id: string }>("POST", "/api/rooms", { title, members, ...(from ?? {}) }),
  renameRoom: (roomId: string, title: string) =>
    request<{ room: import("./types").RoomView }>("PATCH", `/api/rooms/${encodeURIComponent(roomId)}`, { title }).then((r) => r.room),
  addRoomMember: (roomId: string, username: string, role: "member" | "viewer" = "member") =>
    request<{ room: import("./types").RoomView }>("POST", `/api/rooms/${encodeURIComponent(roomId)}/members`, { username, role }).then((r) => r.room),
  // The owner's alone. role "owner" hands the room over: the caller becomes a
  // member and the named member the owner.
  setRoomMemberRole: (roomId: string, username: string, role: import("./types").RoomRole) =>
    request<{ room: import("./types").RoomView }>("PATCH", `/api/rooms/${encodeURIComponent(roomId)}/members/${encodeURIComponent(username)}`, { role }).then((r) => r.room),
  removeRoomMember: (roomId: string, username: string) =>
    request<{ room?: import("./types").RoomView } | undefined>("DELETE", `/api/rooms/${encodeURIComponent(roomId)}/members/${encodeURIComponent(username)}`),
  // The owner adds an Agent to the room, or takes one out (not the first).
  // A request lending the sender's own MCP credentials to the run it starts;
  // the results it gets with them are held for the sender (room_lend.go).
  sendLending: (sid: string, prompt: string, attachments: string[] = []) =>
    request<{ run_id: string }>("POST", `/api/sessions/${sid}/messages`, { prompt, to_agent: true, lend: true, ...(attachments.length ? { attachments } : {}) }),
  // A held result, for its lender only, and the lender's decision on it.
  lentResult: (sid: string, id: string) =>
    request<{ lent: import("./types").LentWait; text: string; is_error: boolean }>("GET", `/api/sessions/${sid}/lent/${encodeURIComponent(id)}`),
  decideLent: (sid: string, id: string, share: boolean) =>
    request<void>("POST", `/api/sessions/${sid}/lent/${encodeURIComponent(id)}`, { share }),
  addRoomAgent: (roomId: string, agentId: string) =>
    request<{ room: import("./types").RoomView; session_id: string }>("POST", `/api/rooms/${encodeURIComponent(roomId)}/agents`, { agent_id: agentId }),
  removeRoomAgent: (roomId: string, agentId: string) =>
    request<{ room: import("./types").RoomView }>("DELETE", `/api/rooms/${encodeURIComponent(roomId)}/agents/${encodeURIComponent(agentId)}`).then((r) => r.room),
  setRoomParticipation: (roomId: string, participation: import("./types").RoomParticipation) =>
    request<{ room: import("./types").RoomView }>("PATCH", `/api/rooms/${encodeURIComponent(roomId)}`, { participation }).then((r) => r.room),
  // Who may hand the caller's own Agent work in a room: every member, only
  // the caller, or the caller and the members named.
  setMyAgentMention: (roomId: string, mention: import("./types").RoomAgentMention, allow: string[] = []) =>
    request<{ room: import("./types").RoomView }>("PATCH", `/api/rooms/${encodeURIComponent(roomId)}/my-agent`, { mention, allow }).then((r) => r.room),
  // Public rooms. The owner decides whether a room can be found and what its
  // card says; anyone can list the public ones and ask to join.
  setRoomPublic: (roomId: string, patch: { visibility?: import("./types").RoomVisibility; description?: string }) =>
    request<{ room: import("./types").RoomView }>("PATCH", `/api/rooms/${encodeURIComponent(roomId)}`, patch).then((r) => r.room),
  publicRooms: (query = "", after = "") => {
    const q = new URLSearchParams();
    if (query) q.set("q", query);
    if (after) q.set("after", after);
    const qs = q.toString();
    return request<{ rooms: import("./types").RoomCard[]; next?: string }>("GET", `/api/rooms/public${qs ? `?${qs}` : ""}`).then((r) => ({ rooms: r.rooms ?? [], next: r.next ?? "" }));
  },
  requestRoom: (roomId: string, note: string) =>
    request<{ room: import("./types").RoomCard }>("POST", `/api/rooms/${encodeURIComponent(roomId)}/requests`, { note }).then((r) => r.room),
  // The requester's own way out. An owner declining goes through
  // declineRoomRequest, which starts the wait before the next request.
  withdrawRoomRequest: (roomId: string, me: string) =>
    request<void>("DELETE", `/api/rooms/${encodeURIComponent(roomId)}/requests/${encodeURIComponent(me)}`),
  declineRoomRequest: (roomId: string, username: string) =>
    request<{ room: import("./types").RoomView }>("DELETE", `/api/rooms/${encodeURIComponent(roomId)}/requests/${encodeURIComponent(username)}`).then((r) => r.room),
  // Chat lines in the caller's rooms, newest first; agentId narrows it to
  // that Agent's rooms, the way its page lists conversations.
  roomSearch: (q: string, agentId = "") =>
    request<{ hits: import("./types").RoomSearchHit[] }>("GET", `/api/rooms/search?q=${encodeURIComponent(q)}${agentId ? `&agent_id=${encodeURIComponent(agentId)}` : ""}`).then((r) => r.hits ?? []),
  // Usage, the monthly budget and the audit ledger. The usage is everyone's
  // to read; who else spent what, the budget's setting and the ledger are the
  // owner's.
  roomUsage: (roomId: string, month = "") =>
    request<import("./types").RoomUsage>("GET", `/api/rooms/${encodeURIComponent(roomId)}/usage${month ? `?month=${encodeURIComponent(month)}` : ""}`),
  setRoomBudget: (roomId: string, tokens: number) =>
    request<{ room: import("./types").RoomView }>("PATCH", `/api/rooms/${encodeURIComponent(roomId)}`, { budget_tokens: tokens }).then((r) => r.room),
  roomAudit: (roomId: string, filter: { before?: number; actor?: string; kinds?: readonly string[] } = {}) =>
    request<{ entries: import("./types").RoomAuditEntry[]; next?: number }>("GET", `/api/rooms/${encodeURIComponent(roomId)}/audit${roomAuditQuery(filter)}`)
      .then((r) => ({ entries: r.entries ?? [], next: r.next ?? 0 })),
  roomAuditExport: (roomId: string, filter: { actor?: string; kinds?: readonly string[] } = {}) =>
    request<Blob>("GET", `/api/rooms/${encodeURIComponent(roomId)}/audit${roomAuditQuery({ ...filter, format: "csv" })}`, undefined, undefined, async (res) => {
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      return res.blob();
    }),
  approveRoomRequest: (roomId: string, username: string, role: "member" | "viewer") =>
    request<{ room: import("./types").RoomView }>("POST", `/api/rooms/${encodeURIComponent(roomId)}/requests/${encodeURIComponent(username)}/approve`, { role }).then((r) => r.room),
  // A member's chat line: text and @mentions of other members, kept in the
  // room log. It starts no run; the Agent reads it at its next one.
  // attachments are workspace paths the upload endpoint returned; a line may
  // be files alone.
  postRoomMessage: (sid: string, text: string, mentions: string[] = [], attachments: string[] = []) =>
    request<{ room_message: import("./types").RoomLogEntry }>("POST", `/api/sessions/${sid}/messages`, {
      prompt: text,
      to_agent: false,
      ...(mentions.length ? { mentions } : {}),
      ...(attachments.length ? { attachments } : {}),
    }).then((r) => r.room_message),
  // Room-log lines older than `before` (a seq; absent means the newest), oldest first.
  roomLog: (sid: string, before?: number, limit?: number) => {
    const q = new URLSearchParams();
    if (before) q.set("before", String(before));
    if (limit) q.set("limit", String(limit));
    const qs = q.toString();
    return request<{ entries: import("./types").RoomLogEntry[] }>("GET", `/api/sessions/${sid}/room-log${qs ? `?${qs}` : ""}`).then((r) => r.entries ?? []);
  },
  // Take back one's own message within two minutes. seen_by_agent says the
  // Agent was already shown it, so its copy stays in the conversation.
  // files_removed / files_kept say what became of the line's files.
  /** Takes back the caller's own request to the Agent whose conversation sid
   * is: its work and answer go with it (web/room_recall.go). */
  recallRoomRequest: (sid: string, messageId: string) =>
    request<{ recalled: boolean }>("POST", `/api/sessions/${sid}/room-requests/recall`, { message_id: messageId }),
  recallRoomMessage: (sid: string, id: string) =>
    request<{ entry: import("./types").RoomLogEntry; seen_by_agent: boolean; files_removed?: number; files_kept?: number }>("POST", `/api/sessions/${sid}/room-log/${encodeURIComponent(id)}/recall`),
  markRoomRead: (roomId: string, seq: number) =>
    request<{ last_read: number }>("POST", `/api/rooms/${encodeURIComponent(roomId)}/read`, { seq }).then((r) => r.last_read),
  directoryUsers: (query: string) =>
    request<{ users: string[] }>("GET", `/api/directory/users?q=${encodeURIComponent(query)}`).then((r) => r.users ?? []),

  attachmentUrl: (workspaceRel: string) =>
    roomScoped(`/api/files/content?path=${encodeURIComponent(workspaceRel)}&raw=1&token=${encodeURIComponent(token)}`),

  // The session's uploads as the server attributes them (transcript blocks ∪
  // upload ledger), minus anything gone from disk. This is the session-files
  // popover's initial state; attachment_uploaded events keep it current after.
  sessionAttachments: (sid: string) =>
    request<{ attachments: AttachmentMeta[] }>("GET", `/api/sessions/${sid}/attachments`)
      .then((r) => r.attachments ?? []),

  // Cancelling goes through this endpoint rather than aborting the SSE
  // connection: dropping a socket would leave the bash child process running.
  cancel: (sid: string) => control<{ cancelled: boolean }>(sid, { action: "cancel" }),
  /** Ends the wait a model request is in before it is made again ("立即重试"). False when nothing was waiting. */
  retryNow: (sid: string) => control<{ retried: boolean }>(sid, { action: "retry_now" }),

  // Rewind forks the transcript away from a user message: the message and
  // everything after it leave the branch, and the caller then refills the
  // composer with the withdrawn text.
  //
  // mode says what to act on: "chat" forks only, "files" restores the workspace
  // to the checkpoint taken when the message was sent and leaves the conversation
  // alone, "both" does both. paths narrows a file restore to a subset of what the
  // preview listed; omit it for all of them.
  //
  // "turn" takes back the files one turn changed — paths, as its card lists
  // them, and nothing else — and can be put back: "redo" puts back what the
  // latest turn rewind of that message took back (walkthrough 19), while no
  // turn has started since.
  //
  // 409 while a run is in flight, 404 when the timeline id is unknown, 422 when
  // files were asked for but no checkpoint exists for that point, or there is
  // nothing to put back.
  turnChanges: (sid: string, messageId: string, signal?: AbortSignal) =>
    request<TurnChanges>("GET", `/api/sessions/${encodeURIComponent(sid)}/turn-changes?${new URLSearchParams({ message_id: messageId })}`, undefined, signal),
  turnChangeDiff: (sid: string, messageId: string, path: string, signal?: AbortSignal) =>
    request<TurnChangeDiff>("GET", `/api/sessions/${encodeURIComponent(sid)}/turn-changes?${new URLSearchParams({ message_id: messageId, path })}`, undefined, signal),
  turnChangeImage: (sid: string, messageId: string, path: string, image: "before" | "after", signal?: AbortSignal) =>
    request<Blob>("GET", `/api/sessions/${encodeURIComponent(sid)}/turn-changes?${new URLSearchParams({ message_id: messageId, path, image })}`, undefined, signal, async res => {
      if (!res.ok) return finish<never>(res);
      if (!res.headers.get("Content-Type")?.startsWith("image/")) throw new Error("Expected a snapshot image");
      return res.blob();
    }),
  rewind: (sid: string, messageId: string, mode: "chat" | "files" | "both" | "turn" | "turn-file" | "redo", paths?: string[]) =>
    control<{ rewound: boolean }>(sid, {
      action: "rewind",
      message_id: messageId,
      mode,
      ...(paths && paths.length ? { paths } : {}),
    }),

  // Replace model context with a summary while preserving the visible transcript.
  // Costs one model call; 409 means a run is in flight and 422 means compaction
  // would not make the prompt smaller.
  compact: (sid: string, instructions?: string) =>
    control<{
      compacted: boolean;
      before: number;
      before_tokens: number;
      after_tokens: number;
      freed_tokens: number;
      summary: string;
    }>(sid, {
      action: "compact",
      ...(instructions?.trim() ? { instructions: instructions.trim() } : {}),
    }),

  // The same, aimed at one of the person's messages (docs/compact-at.md):
  // "from" summarises that message and what followed and leaves what came
  // before as it is; "upto" summarises what came before and leaves the message
  // and the rest. 409 while a run is in flight; 403 in a group conversation;
  // 422 with a code when there is nothing to do — "already_summarized" (an
  // earlier compaction took the message into its summary),
  // "nothing_to_compact", "not_smaller", "not_a_turn".
  compactAt: (sid: string, messageId: string, scope: "from" | "upto", instructions?: string) =>
    control<{
      compacted: boolean;
      scope: "from" | "upto";
      kept: number;
      /** How many of the model's messages the summary stands for. */
      before: number;
      before_tokens: number;
      after_tokens: number;
      freed_tokens: number;
      summary: string;
    }>(sid, {
      action: "compact",
      message_id: messageId,
      scope,
      ...(instructions?.trim() ? { instructions: instructions.trim() } : {}),
    }),

  // What a rewind-with-files would restore: the modified/deleted/created
  // paths between the checkpoint and now, each with the line counts the
  // restore itself would add and remove (-1/-1 for binary). available is
  // false when the point predates checkpointing, and the dialog then offers
  // conversation-only.
  rewindPreview: (sid: string, messageId: string) =>
    control<{ available: boolean; changes: { path: string; status: string; added: number; removed: number }[] }>(sid, {
      action: "rewind_preview",
      message_id: messageId,
    }),

  // Steering joins the run in flight. It goes through /control rather than
  // /messages because it must never start one: `steered: false` means there was
  // nothing to join and the caller should send an ordinary message instead.
  steer: (sid: string, prompt: string) => control<{ steered: boolean }>(sid, { action: "steer", prompt }),

  inboxSend: (sid: string, id: string, prompt: string, mode: "queued" | "steer", expectedRunId?: string, parts?: MessageInputPart[], inputLayout?: InputLayout) =>
    control<{ accepted: boolean; item: InboxItem }>(sid, { action: "inbox_send", id, prompt, mode, ...(expectedRunId ? { expected_run_id: expectedRunId } : {}), ...(parts ? { parts, input_layout: inputLayout ?? "top" } : {}) }),
  inboxSteer: (sid: string, item: Pick<InboxItem, "id" | "revision">) =>
    control<{ accepted: boolean; item: InboxItem }>(sid, { action: "inbox_steer", ...item }),
  inboxEdit: (sid: string, item: Pick<InboxItem, "id" | "revision">, prompt: string, parts?: MessageInputPart[], inputLayout?: InputLayout) =>
    control<{ accepted: boolean; item: InboxItem }>(sid, { action: "inbox_edit", ...item, prompt, ...(parts ? { parts, input_layout: inputLayout ?? "top" } : {}) }),
  inboxWithdraw: (sid: string, item: Pick<InboxItem, "id" | "revision">) =>
    control<{ accepted: boolean; item: InboxItem }>(sid, { action: "inbox_withdraw", ...item }),

  setModel: (sid: string, model: string) =>
    control<{ model: string; provider: string }>(sid, { action: "set_model", model }),

  setPolicy: (sid: string, mode: ConversationPolicyMode, turns?: number) =>
    control<PolicyState>(sid, { action: "set_policy", mode, turns }),

  allowTool: (sid: string, tool: string) =>
    control<PolicyState>(sid, { action: "set_policy", allow_tool: tool }),

  allowCommand: (sid: string, command: string) =>
    control<PolicyState>(sid, { action: "set_policy", allow_command: command }),

  decideGate: (
    sid: string,
    gateId: string,
    allow: boolean,
    opts: { args?: unknown; reason?: string; remember?: "tool" | "command" | "rule"; rule?: RuleSpec } = {},
  ) => control<{ ok: true }>(sid, { action: "gate_decide", gate_id: gateId, allow, ...opts }),

  // The conversation's goal (core-finish, web/goal.go): set one — its
  // condition starts the first round, as the person's message — and pause,
  // go on, change or clear it. A budget of rounds or tokens is required to
  // set one; an edit keeps what it does not name. Each answers the goal now.
  goalSet: (sid: string, condition: string, budget: GoalBudget) =>
    control<{ goal?: Goal }>(sid, { action: "goal_set", condition, ...goalBudgetFields(budget) }),
  goalEdit: (sid: string, condition: string, budget: GoalBudget) =>
    control<{ goal?: Goal }>(sid, { action: "goal_edit", condition, ...goalBudgetFields(budget) }),
  goalPause: (sid: string) => control<{ goal?: Goal }>(sid, { action: "goal_pause" }),
  goalResume: (sid: string) => control<{ goal?: Goal }>(sid, { action: "goal_resume" }),
  goalClear: (sid: string) => control<{ goal?: Goal }>(sid, { action: "goal_clear" }),

  // "到点继续" called off (core-finish, web/resume_later.go): cancelled is
  // false when there was no plan any more.
  cancelResume: (sid: string) => control<{ cancelled: boolean }>(sid, { action: "cancel_resume" }),

  // The line about a run nobody was watching was shown (core-context,
  // web/recap.go): taken back here and on every other page.
  recapSeen: (sid: string) => control<{ ok: boolean }>(sid, { action: "recap_seen" }),

  answerUserInput: (sid: string, requestId: string, revision: number, answers: Record<string, string[]>) =>
    control<{ accepted: true; duplicate: boolean }>(sid, { action: "user_input_answer", request_id: requestId, revision, answers }),

  skipUserInput: (sid: string, requestId: string, revision: number) =>
    control<{ accepted: true; duplicate: boolean }>(sid, { action: "user_input_cancel", request_id: requestId, revision }),

  // An MCP server's form or link, refused (web/mcp_elicit.go). Putting one
  // aside is skipUserInput, as for a question.
  declineUserInput: (sid: string, requestId: string, revision: number) =>
    control<{ accepted: true; duplicate: boolean }>(sid, { action: "user_input_decline", request_id: requestId, revision }),

  // Freeze stops the server-side countdown while the user edits the arguments;
  // thaw resumes it from where it stopped and publishes the new deadline.
  freezeGate: (sid: string, gateId: string) => control<{ ok: true }>(sid, { action: "gate_freeze", gate_id: gateId }),

  thawGate: (sid: string, gateId: string) => control<{ ok: true }>(sid, { action: "gate_thaw", gate_id: gateId }),

  // The file panel's workspace API (web-ui-design §16). Paths are
  // workspace-relative; the server refuses escapes with the same check the
  // agent's own tools get.
  files: (path: string) => request<FilesResponse>("GET", `/api/files?path=${encodeURIComponent(path)}`),

  // The quick-open path index: whole workspace in one shot, fuzzy filtering
  // happens client-side.
  fileIndex: () => request<FileIndexResponse>("GET", "/api/files/index"),

  resolveSessionFileLink: (sid: string, path: string, lookupByName: boolean, signal?: AbortSignal) => {
    const query = new URLSearchParams({ path });
    if (lookupByName) query.set("basename", "1");
    return request<SessionFileLinkResolution>("GET", `/api/sessions/${encodeURIComponent(sid)}/files/resolve?${query}`, undefined, signal);
  },

  fileContent: (path: string) =>
    request<FileContent>("GET", `/api/files/content?path=${encodeURIComponent(path)}`),

  // docx/xlsx → markdown, for the preview tab's rendering of the kinds a
  // browser cannot display natively. 415 carries a specific message (old
  // binary formats, "not needed" for renderable kinds).
  fileRender: (path: string) =>
    request<FileRender>("GET", `/api/files/render?path=${encodeURIComponent(path)}`),

  createHTMLPreview: (sid: string, path: string) =>
    request<WorkspaceHTMLPreview>("POST", `/api/sessions/${encodeURIComponent(sid)}/html-previews`, { path }),

  revokeHTMLPreview: (sid: string, id: string) =>
    request<{ ok: boolean }>("DELETE", `/api/sessions/${encodeURIComponent(sid)}/html-previews/${encodeURIComponent(id)}`),

  // The user's own edit from the panel, not the agent's: optimistic mtime
  // concurrency, 409 when the file moved on disk since it was read.
  saveFile: (path: string, text: string, baseMtimeMs: number, force = false) =>
    request<{ path: string; size: number; mtime_ms: number }>("PUT", "/api/files/content", {
      path,
      text,
      base_mtime_ms: baseMtimeMs,
      force,
    }),

  // One level at a time; 409 when it exists, 404 when the parent does not.
  mkdir: (path: string) => request<{ path: string }>("POST", "/api/files/mkdir", { path }),

  renameFile: (path: string, name: string, mtimeMs: number, size: number) =>
    request<import("@/components/workspaceFileActions").WorkspaceFileMutation>("POST", "/api/files/rename", { path, name, mtime_ms: mtimeMs, size }),

  deleteFile: (path: string, recursive: boolean, mtimeMs: number, size: number) =>
    request<import("@/components/workspaceFileActions").WorkspaceFileMutation>("DELETE", "/api/files", { path, recursive, mtime_ms: mtimeMs, size }),

  // A review of this conversation's changes, asked for by hand
  // (web/code_review.go). A refusal carries a code: no_changes, busy, none.
  codeReview: (sid: string) => request<{ code_review: CodeReview | null }>("GET", `/api/sessions/${encodeURIComponent(sid)}/code-review`),
  startCodeReview: (sid: string) => request<{ code_review: CodeReview }>("POST", `/api/sessions/${encodeURIComponent(sid)}/code-review`),
  cancelCodeReview: (sid: string) => request<{ code_review: CodeReview }>("DELETE", `/api/sessions/${encodeURIComponent(sid)}/code-review`),
  setCodeReviewFinding: (sid: string, fid: string, state: "dismissed" | "sent" | "open") =>
    request<{ code_review: CodeReview }>("POST", `/api/sessions/${encodeURIComponent(sid)}/code-review/findings/${encodeURIComponent(fid)}`, { state }),

  // A drawn block of an answer that does not draw, written again by a model
  // on the server (web/diagram_repair.go). Both results answer 200; a
  // refusal carries a code: bad_request, too_large, not_in_conversation,
  // budget, busy. signal gives the request up (blocks/blockRepair.ts waits a
  // little longer than the server's own time for a repair).
  repairDiagram: (sid: string, body: DiagramRepairRequest, signal?: AbortSignal) =>
    request<DiagramRepair>("POST", `/api/sessions/${encodeURIComponent(sid)}/diagram-repair`, body, signal),

  // ── Model endpoint settings ──────────────────────────────────────────────
  // The dialog edits providers.json. The file never holds a key — only which
  // variable each key lives in; the optional env values go to the server's
  // process memory and take effect on the next resolve.
  //
  // Saved secrets are write-only: what the file holds of one (a header named
  // for a credential, the password of an address) comes back as a stand-in,
  // and a save that sends the stand-in keeps the saved value. restore_from
  // names, for a provider the form renamed, the name it is saved under.
  getConfig: () => request<ConfigInfo>("GET", "/api/config"),

  // Whether the environment the server was started with gives this variable a
  // value: what a restart reads a provider's key from. Never the value.
  configKeyEnv: (name: string) =>
    request<{ name: string; from_environment: boolean }>("GET", `/api/config/key-env?name=${encodeURIComponent(name)}`),

  saveConfig: (body: {
    file?: unknown;
    raw?: string;
    env?: Record<string, string>;
    restore_from?: { providers: Record<string, string> };
  }) => request<ConfigSaveResult>("PUT", "/api/config", body),

  // Runs the curl preview for real, from the server (which sits on the
  // networks the gateways live on). The response carries what came back.
  probeConfig: (body: {
    name: string;
    /** The name the provider is saved under, when the form has renamed it. */
    saved_as?: string;
    base_url: string;
    key_env: string;
    key: string;
    model: string;
    headers: Record<string, string>;
    extra_body: Record<string, unknown>;
    stream: boolean;
  }) => request<ConfigProbeResult>("POST", "/api/config/probe", body),

  // Fixed service metadata endpoints only; never invokes generation or saves
  // settings. A cancelled dialog also cancels the server-side query.
  probeConfigMetadata: (body: ConfigMetadataProbeRequest, signal?: AbortSignal) =>
    request<ConfigProbeResult>("POST", "/api/config/probe-metadata", body, signal),

  // The vision variant: same server-side send, but the body is three
  // multiple-choice questions about embedded test images, graded on return.
  visionProbe: (body: {
    name: string;
    saved_as?: string;
    base_url: string;
    key_env: string;
    key: string;
    model: string;
    headers: Record<string, string>;
    extra_body: Record<string, unknown>;
  }) => request<VisionProbeResult>("POST", "/api/config/vision-probe", body),

  // The same probe's material for the curl preview: the asks and the inline
  // image data URLs, so the dialog can show the request it is about to send.
  visionProbeQuestions: () =>
    request<VisionProbePreview>("GET", "/api/config/vision-probe/questions"),

  // ── Storage settings ─────────────────────────────────────────────────────
  // The dialog's storage section: spill retention in prefs.json, the spill
  // directory's current cost, and a manual prune. Independent of the
  // providers.json editor above — separate API, separate save.
  getPrefs: () => request<PrefsInfo>("GET", "/api/prefs"),

  spillEntries: (path = "", offset = 0, signal?: AbortSignal) => {
    const params = new URLSearchParams({ path, offset: String(offset), limit: "100" });
    return request<SpillEntries>("GET", `/api/prefs/spill/entries?${params}`, undefined, signal);
  },

  spillFile: (path: string, offset = 0, signal?: AbortSignal) => {
    const params = new URLSearchParams({ path, offset: String(offset), limit: "32768" });
    return request<SpillFile>("GET", `/api/prefs/spill/file?${params}`, undefined, signal);
  },

  savePrefs: (prefs: Prefs) => request<PrefsInfo>("PUT", "/api/prefs", prefs),
  // A storage page may have been open before another tab changed memory or
  // other preferences. Carry a fresh server snapshot, never the page's cache.
  saveSpillRetentionDays: async (days: number): Promise<PrefsInfo> => {
    const latest = await request<PrefsInfo>("GET", "/api/prefs");
    return request<PrefsInfo>("PUT", "/api/prefs", { ...latest.prefs, spill_retention_days: days });
  },

  // The live turn cap: 0 explicitly disables it. Server-side this both
  // persists to prefs.json and pushes the new cap into already-open
  // conversations, so the answer applies without a reload.
  setMaxTurns: (n: number) => request<MaxTurnsInfo>("PUT", "/api/max-turns", { max_turns: n }),

  // The memory-distillation switch: persists to prefs.json and applies to the
  // next run of even an already-open conversation — sessions read the live
  // value at a run's end.
  setMemoryAuto: (on: boolean) => request<{ memory_auto: boolean }>("PUT", "/api/memory-auto", { memory_auto: on }),
  setMemoryConsolidate: (on: boolean) => request<{ memory_consolidate: boolean }>("PUT", "/api/memory-consolidate", { memory_consolidate: on }),

  // The sandbox's runtime switch: current containment state, and the override
  // ("" clears it, so the env baseline decides again). A deliberate escape
  // hatch — every change is persisted and logged server-side.
  getSandbox: () => request<SandboxInfo>("GET", "/api/sandbox"),

  saveSandbox: (mode: string) => request<SandboxInfo>("PUT", "/api/sandbox", { mode }),

  getAssistantSettings: () => request<AssistantSettingsInfo>("GET", "/api/assistant-settings"),
  saveAssistantSettings: (maxRunning: number) =>
    request<AssistantSettingsInfo>("PUT", "/api/assistant-settings", { max_running: maxRunning }),

  // How long one execution of an Agent workflow may run. A save applies to
  // executions that start after it, without a restart; 0 puts the default
  // back. A 409 means it applies in this process but prefs.json would not
  // load, so it was not written there.
  getWorkflowSettings: () => request<WorkflowSettingsInfo>("GET", "/api/workflow-settings"),
  saveWorkflowSettings: (minutes: number) =>
    request<WorkflowSettingsInfo>("PUT", "/api/workflow-settings", { time_limit_minutes: minutes }),

  getAttachmentPolicy: () => request<AttachmentPolicy>("GET", "/api/attachments/policy"),
  saveAttachmentPolicy: (exts: string[], maxMB: number) =>
    request<AttachmentPolicy>("PUT", "/api/attachments/policy", { exts, max_mb: maxMB }),

  // ── MCP client settings ──────────────────────────────────────────────────
  // The dialog's MCP sheet edits mcp.json — the external MCP servers this
  // agent connects to. PUT replaces the file wholesale; the server reconciles
  // the connection pool at once, but connections are asynchronous, so a fresh
  // read of the status endpoint is how the lights catch up after a save.
  getMCP: () => request<MCPInfo>("GET", "/api/mcp"),

  saveMCP: (config: MCPConfig) => request<MCPInfo>("PUT", "/api/mcp", config),

  mcpServerTools: (name: string, signal?: AbortSignal) =>
    request<McpServerGroup>("GET", `/api/mcp/tools?name=${encodeURIComponent(name)}`, undefined, signal),

  mcpStatus: () => request<{ status: MCPServerStatus[] }>("GET", "/api/mcp/status"),

  // Trial-connects one entry without saving it — the editor's "test
  // connection" button. A connect failure is 200 with ok:false and the
  // reason: a probe is a diagnostic, not an accident.
  // savedAs names the saved entry being edited: the form holds its secrets
  // as stand-ins, and the server puts the saved values back for the test.
  probeMCP: (server: MCPServerConfig, savedAs = "") =>
    request<MCPProbeResult>("POST", `/api/mcp/probe${savedAs ? `?name=${encodeURIComponent(savedAs)}` : ""}`, server),

  // Redial one configured server now instead of at the end of the pool's
  // backoff. Answers at once with the status list, the server "connecting".
  reconnectMCP: (name: string) => request<{ status: MCPServerStatus[] }>("POST", "/api/mcp/reconnect", { name }),

  // One prune pass under the saved retention. 400 when retention is 0
  // (disabled), 409 when the prefs file cannot be read — the server never
  // guesses a retention to delete with.
  pruneSpill: () => request<SpillPruneResult>("POST", "/api/prefs/prune-spill"),

  // ── Scheduled jobs ───────────────────────────────────────────────────────
  // The clock panel manages the same jobs.json the CLI's -schedule does.
  // 503 from any of these means the platform has no scheduler backend (the
  // panel shows the reason as a banner); POGO_SCHEDULE_BACKEND=noop is the
  // development answer.
  scheduleJobs: (filters?: { scope?: "agent" | "legacy" | "all"; agent_id?: string }) => {
    const params = new URLSearchParams();
    if (filters?.scope) params.set("scope", filters.scope);
    if (filters?.agent_id) params.set("agent_id", filters.agent_id);
    return request<ScheduleJobsInfo>("GET", `/api/schedule/jobs${params.size ? `?${params}` : ""}`);
  },
  schedulePreview: (body: Pick<ScheduleJobCreate, "kind" | "cron" | "every_sec" | "at" | "timezone">) => request<{ next_runs: string[]; timezone: string; current_time: string }>("POST", "/api/schedule/preview", body),
  scheduleJob: (id: string) => request<{ job: ScheduleJob }>("GET", `/api/schedule/jobs/${encodeURIComponent(id)}`),
  // A new task (scheduleapi.go's create): the assistant page's scheduled report
  // makes one that goes on in the assistant's own conversation.
  scheduleCreateJob: (body: ScheduleJobCreate) => request<{ job: ScheduleJob; backend?: string }>("POST", "/api/schedule/jobs", body),
  scheduleUpdateJob: (id: string, body: ScheduleJobUpdate) => request<{ job: ScheduleJob }>("PATCH", `/api/schedule/jobs/${encodeURIComponent(id)}`, body),

  // MCP call log (web/mcplog.go). Entries come newest-first from the ring;
  // stats aggregate the persistent history. Clear scope "screen" empties the
  // ring, "all" also truncates the history table.
  mcpLogs: (params: { limit?: number; verdict?: string; transport?: string; q?: string }) => {
    const p = new URLSearchParams();
    if (params.limit) p.set("limit", String(params.limit));
    if (params.verdict) p.set("verdict", params.verdict);
    if (params.transport) p.set("transport", params.transport);
    if (params.q) p.set("q", params.q);
    const qs = p.toString();
    return request<{ logs: MCPCallLog[] }>("GET", `/api/mcplog${qs ? `?${qs}` : ""}`);
  },

  mcpLogStats: () => request<MCPLogStats>("GET", "/api/mcplog/stats"),

  mcpCalls: (query: string) =>
    request<McpCallsPage>("GET", `/api/mcp/calls${query ? `?${query}` : ""}`),

  mcpCallStats: (query: string) =>
    request<McpCallStats>("GET", `/api/mcp/calls/stats${query ? `?${query}` : ""}`),

  mcpCall: (id: string) =>
    request<{ call: McpCall }>("GET", `/api/mcp/calls/${encodeURIComponent(id)}`),

  mcpAgentCalls: (agentId: string, query: string) =>
    request<McpCallsPage>("GET", `/api/apps/${encodeURIComponent(requireMonitorAgentId(agentId))}/mcp/calls${query ? `?${query}` : ""}`),

  mcpAgentCallStats: (agentId: string, query: string) =>
    request<McpCallStats>("GET", `/api/apps/${encodeURIComponent(requireMonitorAgentId(agentId))}/mcp/calls/stats${query ? `?${query}` : ""}`),

  mcpAgentCall: (agentId: string, id: string) =>
    request<{ call: McpCall }>("GET", `/api/apps/${encodeURIComponent(requireMonitorAgentId(agentId))}/mcp/calls/${encodeURIComponent(id)}`),

  skillEvents: (query: string) =>
    request<SkillEventsPage>("GET", `/api/skills/events${query ? `?${query}` : ""}`),

  skillEventStats: (query: string) =>
    request<SkillEventStats>("GET", `/api/skills/events/stats${query ? `?${query}` : ""}`),

  skillEvent: (id: string) =>
    request<{ event: SkillEvent }>("GET", `/api/skills/events/${encodeURIComponent(id)}`),

  // Collection status (admin): local recording + OTLP metadata exporter
  // counters. Never carries endpoints, headers or credentials.
  observabilityStatus: () => request<ObservabilityStatus>("GET", "/api/observability/status"),

  mcpLogClear: (scope: "screen" | "all") =>
    request<{ scope: string; history_removed: number }>("DELETE", `/api/mcplog?scope=${scope}`),

  scheduleSetEnabled: (id: string, enabled: boolean) =>
    request<{ job: ScheduleJob }>("POST", `/api/schedule/jobs/${encodeURIComponent(id)}/${enabled ? "enable" : "disable"}`),

  // Runs/logs survive the delete; warning names an orphaned OS trigger.
  scheduleDeleteJob: (id: string) =>
    request<{ removed: string; warning?: string }>("DELETE", `/api/schedule/jobs/${encodeURIComponent(id)}`),

  // 202: the run outlives the request. 409 when already in flight or disabled.
  scheduleRunNow: (id: string) =>
    request<{ id: string; started: boolean }>("POST", `/api/schedule/jobs/${encodeURIComponent(id)}/run-now`),

  scheduleRuns: (id: string) =>
    request<ScheduleRunsInfo>("GET", `/api/schedule/jobs/${encodeURIComponent(id)}/runs`),
};

// Download URLs for the token-gated attachment endpoints. An <a download> cannot
// set headers, so the token rides in the query the same way fileRawURL does for
// img tags; the server accepts it there for exactly this kind of client.
export function skillSampleURL(): string {
  return `/api/skills/sample?token=${encodeURIComponent(token)}`;
}

export function sessionSampleURL(): string {
  return `/api/sessions/sample?token=${encodeURIComponent(token)}`;
}

export function sessionExportURL(sid: string): string {
  return `/api/sessions/${encodeURIComponent(sid)}/export?token=${encodeURIComponent(token)}`;
}

// The Markdown reading copy of the same session: the whole live branch as a
// document rather than the backup JSON above.
export function sessionExportMarkdownURL(sid: string): string {
  return `/api/sessions/${encodeURIComponent(sid)}/export.md?token=${encodeURIComponent(token)}`;
}

// fileRawURL builds the <img> src for a workspace image. The token rides in
// the query because an img tag cannot set headers — the server accepts it
// there for exactly this kind of client, and the raw endpoint only serves
// sniffed images (and sandboxed PDFs) inline for the same origin-safety
// reason.
/** An account's avatar image. The version is in the URL, so a new picture is a
 *  new URL and an old one may stay cached; the token rides along as for any
 *  <img> (see fileRawURL). */
export function avatarURL(name: string, version: number): string {
  return `/api/avatars/${encodeURIComponent(name)}?v=${version}&token=${encodeURIComponent(token)}`;
}

export function fileRawURL(path: string): string {
  return roomScoped(`/api/files/content?path=${encodeURIComponent(path)}&raw=1&token=${encodeURIComponent(token)}`);
}

// fileDownloadURL is the preview tab's download button: download=1 makes the
// server attach the response (Content-Disposition: attachment), which is what
// lets it hand out any binary — docx, xlsx, anything — without ever offering
// the origin to a rendered document.
export function fileDownloadURL(path: string): string {
  return `${fileRawURL(path)}&download=1`;
}

/** A goal's budget as the control action reads it: only what is set. */
export interface GoalBudget { rounds?: number; tokens?: number }
function goalBudgetFields(budget: GoalBudget): Record<string, number> {
  return {
    ...(budget.rounds && budget.rounds > 0 ? { goal_rounds: Math.floor(budget.rounds) } : {}),
    ...(budget.tokens && budget.tokens > 0 ? { goal_tokens: Math.floor(budget.tokens) } : {}),
  };
}

function control<T>(sid: string, body: Record<string, unknown>): Promise<T> {
  return request<T>("POST", `/api/sessions/${sid}/control`, body);
}

export function streamURL(sid: string, from?: number, epoch?: string, view?: "lite"): string {
  const params = new URLSearchParams();
  if (from !== undefined) params.set("from", String(from));
  if (epoch) params.set("epoch", epoch);
  // lite: the snapshot arrives with older exchanges' long parts shortened
  // (web/snapshot_lite.go); agent/fullContent.ts brings them back on demand.
  if (view) params.set("view", view);
  const q = params.toString();
  return `/api/sessions/${sid}/stream${q ? `?${q}` : ""}`;
}
