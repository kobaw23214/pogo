import { authHeaders, reportRefusal } from "./client";
import { studioRequest } from "./platform";
import { hostAPIError } from "./hostErrorCopy";
import type { WebServiceGrant, WebServiceLog, WebServiceOpenResponse, WebServiceRecord } from "./webServices";
import type { EgressView } from "./webEgress";
import { getLocale } from "@/i18n";

// Web services (docs/design/web-services.md 4.4): the account's standing
// services, their versions, packages, settings and logs under /api/web-units,
// and what a conversation's own service answers about its builds and
// resources. Every route acts for the account that is signed in.

/** An error as the server words it: a code to go by, and a text that is the server's own. */
export interface ServiceError {
  code: string;
  message: string;
  phase?: string;
  retryable?: boolean;
  details?: Record<string, unknown>;
}

export interface ServiceHealth {
  generation?: number;
  checked_at: string;
  relative_path?: string;
  upstream_status?: number;
  gateway_status?: number;
  result?: string;
}

// ── builds ──────────────────────────────────────────────────────────────────

export type BuildState = "preparing" | "queued" | "building" | "testing" | "activating" | "succeeded" | "failed" | "timed-out" | "cancelled";
export type BuildStepKind = "source" | "build" | "test" | "start";
export type BuildStepState = "pending" | "running" | "succeeded" | "failed" | "cancelled" | "skipped";

export interface BuildStep {
  kind: BuildStepKind;
  name: string;
  toolchain?: string;
  argv?: string[];
  state: BuildStepState;
  exit_code?: number;
  started_at?: string;
  finished_at?: string;
  log_bytes?: number;
}

export interface TestFailure { step: number; suite?: string; name: string; kind: string; message?: string; detail?: string }
export interface TestSummary { passed: number; failed: number; skipped: number; seconds?: number; failures?: TestFailure[]; failures_omitted?: number; truncated?: boolean }
export interface ArtifactInfo { digest: string; bytes: number; files: number; entry?: string }
export interface ArtifactRef { build_id?: string; digest: string; entry?: string }

export interface BuildRollback {
  state: "restoring" | "restored" | "failed";
  reason?: ServiceError;
  failed_generation?: number;
  generation?: number;
  waited_seconds?: number;
  down_seconds?: number;
  error?: ServiceError;
}

/** One order to build, test or put a result into use, from its receipt to its end. */
export interface BuildRun {
  build_id: string;
  service_id?: string;
  name?: string;
  purpose: string;
  activate?: boolean;
  state: BuildState;
  steps: BuildStep[];
  reused?: boolean;
  artifact?: ArtifactInfo;
  result?: ArtifactRef;
  toolchains?: Record<string, string>;
  tests?: TestSummary;
  generation?: number;
  error?: ServiceError;
  excerpt?: string;
  /** What a build that failed did not get from the dependency proxy. */
  missing?: MissingDependency[];
  rollback?: BuildRollback;
  created_at: string;
  updated_at: string;
  finished_at?: string;
}

/** A version that builds here get whole (webdeps.AvailableVersion). */
export interface AvailableVersion {
  version: string;
  /** In the base library, which nothing clears to make room. */
  base?: boolean;
  /** PyPI: none of its files is for this machine, so pip leaves it out. */
  elsewhere?: boolean;
}

/** A dependency that a build did not get (webservice.MissingDependency). */
export interface MissingDependency {
  kind: string;
  name: string;
  version?: string;
  /** What the build asked the dependency proxy for; none where a tool found no version that fits. */
  path?: string;
  /** "absent", "no-match", or the proxy's code of a repository's failure. */
  reason: string;
  /** Releases first, each the newest first; left out where the proxy cannot tell. */
  available?: AvailableVersion[];
  more_available?: number;
}

/** What a page hears of a build (`web_service_build_changed`). */
export interface BuildChange { sessionId: string; serviceId: string; unitId?: string; build: BuildRun }

export const buildOver = (run: Pick<BuildRun, "state">) => run.state === "succeeded" || run.state === "failed" || run.state === "timed-out" || run.state === "cancelled";

const buildStates: readonly string[] = ["preparing", "queued", "building", "testing", "activating", "succeeded", "failed", "timed-out", "cancelled"];
export function isBuildRun(value: unknown): value is BuildRun {
  if (!value || typeof value !== "object") return false;
  const run = value as BuildRun;
  return typeof run.build_id === "string" && /^[A-Za-z0-9_-]{1,128}$/.test(run.build_id) && buildStates.includes(run.state) && Array.isArray(run.steps) &&
    run.steps.every(step => !!step && typeof step === "object" && typeof step.kind === "string" && typeof step.state === "string");
}

/** The content of a `web_service_build_changed` event, or null when it is not one. */
export function buildChangeOf(sessionId: string, value: unknown): BuildChange | null {
  if (!value || typeof value !== "object") return null;
  const { service_id: serviceId, unit, build } = value as { service_id?: unknown; unit?: unknown; build?: unknown };
  if (typeof serviceId !== "string" || !/^[A-Za-z0-9_-]{1,128}$/.test(serviceId) || !isBuildRun(build)) return null;
  return { sessionId, serviceId, ...(typeof unit === "string" && unit ? { unitId: unit } : {}), build };
}

// ── units ───────────────────────────────────────────────────────────────────

export interface UnitActivation {
  version: number;
  /** What it is called (components/web-services/versionLabel.ts); a server from before labels leaves it out. */
  version_label?: string;
  /** "building" until there is a result to start, "activating" while it is started, "restoring" while an earlier one is started again. */
  state: "building" | "activating" | "restoring";
  at: string;
  /** How far that is, for a version with build steps. */
  build?: BuildRun;
}

export interface WebUnit {
  id: string;
  name: string;
  agent: string;
  /** None of the Agents its owner reaches shows it: the one it was put on is gone. It runs on. A server that cannot tell leaves it out. */
  detached?: boolean;
  slot_name: string;
  origin: "new" | "import" | "keep" | string;
  profile: string;
  profile_version: string;
  /** The version in use has build steps. */
  builds: boolean;
  service_id: string;
  state: string;
  phase?: string;
  running: boolean;
  /** Something is under way, also for a service that goes on running meanwhile. */
  busy?: boolean;
  generation: number;
  current_version: number;
  latest_version: number;
  /** The version that was in use before this one, for going back to it. */
  previous_version?: number;
  /**
   * What those versions are called (components/web-services/versionLabel.ts), and what the next one stored is
   * called unless it is called otherwise. Every number that names a version comes with its label so: `x_label` beside `x`.
   */
  current_version_label?: string;
  latest_version_label?: string;
  previous_version_label?: string;
  next_version_label?: string;
  /** How many requests wait for the owner: versions an Agent proposed, and what it asked for while nobody could be asked. */
  pending_requests?: number;
  /** How many of what was asked for are of no use any more, and not seen yet. */
  stale_requests?: number;
  /** What is wrong with the service now. */
  last_error?: ServiceError;
  /** Why the last order did not do what it was to. */
  failure?: ServiceError;
  activation?: UnitActivation;
  last_health_check?: ServiceHealth;
  expires_at?: string;
  started_at?: string;
  storage_warning?: ServiceError;
  /** What became of it by itself and is still so: the list's second line (ui-details 50). */
  lately?: UnitLately;
  /** Previews of its working copies that run: how many, and whose the one named is. */
  preview?: UnitPreviewMark;
  created_at: string;
  created_by?: string;
  updated_at: string;
}

/**
 * The newest of a service's notices while it holds (webunit/view_lately.go): it was given up on, or
 * putting its data back was cut short, and has not run since; or it went back to the version before,
 * and nothing was made or put into use since. `looking`: the Agent asked to look into it is at it now.
 */
export interface UnitLately { id: string; kind: "gave-up" | "restore-interrupted" | "rolled-back" | string; version?: number; restored_version?: number; version_label?: string; restored_version_label?: string; reason?: ServiceError; at: string; wake?: UnitNoticeWake; looking?: boolean }
/** Previews of a service's working copies that run. The one named: an Agent's first, then the owner's, then a collaborator's (`account`). */
export interface UnitPreviewMark { count: number; agent?: boolean; account?: string }

export interface UnitProfile { profile: string; version: string; build: boolean }
export interface UnitPlatform {
  /** Standing services can be started here: the runner and the gateway both know how. */
  ready: boolean;
  reason?: string;
  profiles: UnitProfile[];
  limits: { package_bytes?: number; unpacked_bytes?: number; files?: number; edit_bytes?: number };
}
export interface UnitQuota { current: number; limit: number }
export interface SharedUnit {
  id: string; name: string; profile: string; version?: string; current_version: number; latest_version: number; current_version_label?: string; latest_version_label?: string; role: "editor";
}
export interface UnitList { units: WebUnit[]; shared_units?: SharedUnit[]; quota: UnitQuota; platform: UnitPlatform }
export interface UnitEditor { id: string; username: string }
export interface UnitEditors { revision: number; editors: UnitEditor[]; available: UnitEditor[] }
export interface WorkspaceCopy {
  found: true; service_id: string; name: string; project_root: string; panel_path: string;
  based_on: number; latest_version: number; changed_count: number; conflicts?: string[]; conflicts_omitted?: number; can_activate: boolean;
  based_on_label?: string; latest_version_label?: string; next_version_label?: string;
  source_digest?: string; can_preview?: boolean;
  /** The first files changed against the version it was made from; how many more there are. */
  changes?: { path: string; status: FileStatus }[]; changes_omitted?: number;
}
export interface WorkspacePreview {
  preview_id?: string;
  state: "inactive" | "queued" | "building" | "ready" | "failed";
  preview_url?: string;
  ready?: boolean;
  generation?: number;
  expires_at?: string;
  build_id?: string;
  error?: ServiceError;
}
/** A preview of one of a service's copies that runs for the account: the service's page lists it (web/web_workspace_preview_agent.go). */
export interface UnitPreview {
  preview_id: string;
  project_root: string;
  state: WorkspacePreview["state"];
  ready: boolean;
  expires_at?: string;
  error?: ServiceError;
  /** An Agent started it, in this conversation, which is called that where the server knows. */
  agent?: boolean;
  session_id?: string;
  session_title?: string;
}
export interface WorkspaceVersionRequest {
  session_id: string; project_root: string; operation_id: string; based_on: number; note: string;
  activate?: boolean; confirm_failed?: boolean; resolved_against?: number;
  /** What the new version is called; left out, the next one of the day it is stored. */
  label?: string;
}
export interface WorkspaceVersionResult {
  version: number; current_version: number; version_label?: string; current_version_label?: string;
  activation_state?: "starting" | "active" | "needs_confirmation" | "failed" | "superseded";
  already_current?: boolean; failed_checks?: string[]; activation_error?: ServiceError;
}

export type FileStatus = "added" | "modified" | "deleted";
export interface FileSide { size: number; executable: boolean; text: boolean; sha256: string }
export interface FileChange { path: string; status: FileStatus; old?: FileSide; new?: FileSide }

export interface UnitOutcome {
  state: "ready" | "failed" | "rolled-back";
  at: string;
  error?: ServiceError;
  restored?: number;
  waited_seconds?: number;
  down_seconds?: number;
  /** The build that failed, and the last of what it printed. */
  build_id?: string;
  excerpt?: string;
}

export interface UnitVersion {
  number: number;
  /** What it is called, and what the version it was made from is. */
  label?: string;
  base: number;
  base_label?: string;
  /** What the version that runs again is called, where putting this one into use went back (outcome.restored). */
  restored_label?: string;
  source: "new" | "import" | "keep" | "edit" | "agent" | "copy" | string;
  note: string;
  digest: string;
  files: number;
  bytes: number;
  added: number;
  modified: number;
  deleted: number;
  created_at: string;
  created_by: string;
  current: boolean;
  profile: string;
  profile_version: string;
  builds: boolean;
  ready_at?: string;
  outcome?: UnitOutcome;
  error?: ServiceError;
  /** The newest build that read its source: what its steps were and what they printed. */
  build_id?: string;
  result?: ArtifactRef;
  /**
   * What is kept of it: its files (it can be put into use, looked into, compared), only its record, or
   * only what it was called (dropped before records were kept). Absent: its files, as a server from before has it.
   */
  keeps?: "files" | "record" | "name";
  /** Since when only its record is kept. */
  recorded_at?: string;
}
/** What the newest tests of exactly a version's source came to. */
export interface RequestTests {
  state: string;
  passed: number;
  failed: number;
  skipped: number;
  build_id?: string;
  failures?: { suite?: string; name: string; message?: string }[];
  failures_omitted?: number;
}
/** A version an Agent made and asks to have put into use. What it changes is told against the version in use, not against the one it was made from. */
export interface UnitRequest {
  id: string;
  state: "pending" | "accepted" | "declined" | "superseded";
  service_version: number;
  based_on: number;
  current_version: number;
  service_version_label?: string;
  based_on_label?: string;
  current_version_label?: string;
  files: { added: number; modified: number; deleted: number };
  changes: { path: string; status: FileStatus }[];
  message: string;
  agent: string;
  session: string;
  tests?: RequestTests;
  created_at: string;
  created_by: string;
  decided_at?: string;
  decided_by?: string;
  reason?: string;
  build_id?: string;
  /** Nobody was asked: its tests passed, and the service is set to do without. */
  automatic?: boolean;
  /** Nobody could be asked when it was proposed: it waited for its owner (webunit/asked.go). */
  away?: boolean;
  /** What its conversation was called then. */
  place?: string;
  /** With a conversation's list: the service, and its name. */
  service_id?: string;
  name?: string;
}

/**
 * What an Agent asked its owner for while nobody could be asked (webunit/asked.go): it waits for them
 * until they decide, or it is of no use any more ("stale", with why; shown until they saw it). `card` is
 * the card it would have been asked on, under the service's name as it is now.
 */
export interface KeptAsk {
  id: string;
  kind: "create" | "start" | "stop" | "restart" | "rename" | "configure" | "secret" | string;
  service_id?: string;
  agent: string;
  session: string;
  place?: string;
  card: Record<string, unknown>;
  state: "pending" | "accepted" | "declined" | "stale" | "seen";
  reason?: string;
  failure?: string;
  created_at: string;
  decided_at?: string;
  decided_by?: string;
}
/** A build of a standing service, with the version it is about where that is known. */
export interface UnitBuild extends BuildRun { service_version?: number; service_version_label?: string }
/**
 * One version as its own page asks for it (GET /api/web-units/{id}/versions/{n}). `manifest` and `changes` come
 * only with a version that keeps its files: one that keeps only its record, or only its name, is said as what is
 * kept of it, without either (pogo/web/web_units.go).
 */
export interface UnitVersionDetail extends UnitVersion {
  manifest?: UnitManifest;
  changes?: FileChange[];
  run_problem?: ServiceError;
  /** What the version its changes are against is called: the one it was made from, else the one before it. */
  compared_label?: string;
  /**
   * What is kept of the version it is compared with, where it has one: of one that keeps only
   * its record, or its name, no files are known, and every file of this one counts as added.
   */
  compared_keeps?: "files" | "record" | "name";
}

export interface ManifestStep { toolchain: string; workdir?: string; argv: string[]; report?: string }
export interface ManifestEnv { name: string; value?: string; secret?: boolean }
export interface UnitManifest {
  schema: number;
  name?: string;
  profile: string;
  version?: string;
  build?: ManifestStep[];
  test?: ManifestStep[];
  artifact?: { include: string[]; entry?: string };
  start: string[];
  health?: string;
  start_timeout_seconds?: number;
  resources?: { cpus?: number; memory_mib?: number; pids?: number };
  env?: ManifestEnv[];
  network?: { egress?: string[] };
}

export interface UnitFile { path: string; size: number; executable: boolean; text: boolean; sha256: string; modified_at: string }
export interface UnitFileContent extends UnitFile { version: number; version_label?: string; content: string; binary: boolean; too_big: boolean }
export interface UnitDiff { version: number; base: number; version_label?: string; base_label?: string; changes: FileChange[]; path?: string; patch?: string; added?: number; removed?: number; binary?: boolean; too_big?: boolean }

/** A copy of a service's data, kept apart from its versions (the unit line's 2.2). `replaced`: kept by itself before a restore. */
export interface UnitBackup { id: string; kind: "made" | "uploaded" | "replaced" | string; generation: number; files: number; bytes: number; digest: string; created_at: string; skipped?: number; skipped_names?: string[] | null }
/** How putting a backup back went: the host's own record of it. */
export interface DataRestore { service_id?: string; operation_id: string; backup_id: string; previous_id?: string; state: "restoring" | "restored" | "failed" | "cancelled" | string; kept?: boolean; replaced?: boolean; undecided?: boolean; started?: boolean; error?: ServiceError; created_at: string; finished_at?: string }
/**
 * What became of a standing service by itself (the unit line's 2.3 and
 * 11.1): it was given up on, its time ran out, a new version did not start
 * and an earlier one runs again, or putting its data back was cut short by a
 * restart and it stays stopped. Told once; the id stays the same.
 */
export interface UnitNotice { id: string; unit_id: string; name: string; agent?: string; kind: "gave-up" | "expired" | "rolled-back" | "restore-interrupted" | "not-used" | "proposed" | "asked" | string; version?: number; restored_version?: number; version_label?: string; restored_version_label?: string; reason?: ServiceError; at: string; wake?: UnitNoticeWake; /** What an Agent asked for, of an "asked" one. */ ask?: string }
/**
 * What became of asking the Agent on the service to look into it (webunit/wake.go): asking while the
 * conversation is being found, asked in session, or not asked because the day's were used up.
 */
/**
 * What became of asking the Agent on a service about a notice (webunit/wake.go): asking (the conversation
 * is being found), asked (in session, the run waits for it), looking (the run goes), done (it left requests);
 * or why it was not asked: capped (the day's limit was used up), off (switched off), no-agent, skipped (by at,
 * nothing needed it any more), failed (why: agent-gone, busy, restarted). by_owner: its owner asked, from the page.
 */
export interface UnitNoticeWake {
  state: "asking" | "asked" | "looking" | "done" | "capped" | "off" | "no-agent" | "skipped" | "failed" | string;
  session?: string;
  by_owner?: boolean;
  requests?: number;
  limit?: number;
  why?: "agent-gone" | "busy" | "restarted" | string;
  at?: string;
}

/** A service's backups, newest first, how many it may keep, and its last restore. */
export interface BackupList { backups: UnitBackup[] | null; limit: number; restore?: DataRestore }

export interface ImportProblem { code: string; file?: string; message: string; limit?: number }
export interface ImportSkipped { path: string; reason: string; files: number }
export interface ImportCheck {
  token: string;
  expires_at: string;
  mode: "new" | "update";
  name: string;
  health: string;
  manifest: UnitManifest;
  guessed: boolean;
  profile: string;
  profile_version: string;
  files: number;
  bytes: number;
  package_bytes: number;
  root: string;
  skipped: ImportSkipped[];
  warnings: ImportProblem[];
  secrets: string[];
  runnable: boolean;
  run_problem?: ServiceError;
  unit?: { id: string; name: string; current_version: number; latest_version: number; current_version_label?: string; latest_version_label?: string; next_version_label?: string };
  base?: number;
  latest?: number;
  base_label?: string;
  latest_label?: string;
  /** What the version stored is called unless it is called otherwise: the first of a new service. */
  next_version_label?: string;
  unchanged?: boolean;
  changes?: FileChange[];
  behind?: string[];
  conflicts?: string[];
}
export interface ImportConfirm { mode: "new" | "update"; name?: string; start: boolean; health?: string; label?: string }
export interface ImportResult extends WebUnit { version: number; version_label?: string; created: boolean; unchanged: boolean; start_error?: ServiceError }
export interface KeepResult extends WebUnit { warnings: ImportProblem[]; skipped: ImportSkipped[] }

export interface Resources { cpus?: number; memory_mib?: number; pids?: number; start_timeout_seconds?: number }
export interface UnitVariable { name: string; value: string; own: boolean; manifest?: string }
export interface UnitSecret { name: string; set: boolean; declared: boolean; lost?: boolean; updated_at?: string; updated_by?: string }
export interface UnitConfig {
  name: string;
  version: number;
  version_label?: string;
  health: string;
  env: UnitVariable[];
  secrets: UnitSecret[];
  platform_env: string[];
  resources: {
    own: Resources; requested: Resources; defaults: Resources; effective: Resources; running: Resources; limits: Resources;
    ignored: { field: string; requested: number; limit: number; message: string }[];
  };
  egress_requested: string[];
  /** What it may reach outside, and what it asks for (api/webEgress.ts). A server from before leaves it out, and the page says nothing of it. */
  egress?: EgressView;
  notes: ImportProblem[];
  restart_required: boolean;
  /** A version an Agent proposes is put into use without asking, when its tests all passed. A server that cannot leaves it out. */
  swap_when_tested?: boolean;
  /** The service's Agent restarts it without asking: its owner allowed that beforehand. */
  agent_restart?: boolean;
  /** The Agent on it is asked to look into what went wrong with it, at most wakes_per_day times a day. A server from before leaves both out. */
  wake_agent?: boolean;
  wakes_per_day?: number;
  /** How often it was asked in the last 24 hours, and, where that used up the day's, when it may be asked again. */
  wakes_used?: number;
  next_wake_at?: string;
}
export interface UnitConfigPatch { name?: string; env?: Record<string, string | null>; resources?: Record<string, number | null>; restart?: boolean; swap_when_tested?: boolean; agent_restart?: boolean; wake_agent?: boolean; wakes_per_day?: number }
export interface UnitConfigUpdate extends UnitConfig { restarted: boolean; restart_error?: ServiceError }
export interface UnitSecretUpdate extends UnitSecret { restart_required: boolean }

export interface UnitUsage {
  service_id: string;
  generation?: number;
  checked_at?: string;
  running?: boolean;
  restarts?: number;
  gave_up?: boolean;
  exit_reason?: string;
  usage?: { cpu_percent: number; memory_bytes: number; memory_limit_bytes: number; pids: number; pids_limit: number; checked_at: string };
  storage?: { runtime_bytes: number; data_bytes: number; owner_data_bytes: number; checked_at: string };
  state: string;
  resources: Resources;
  /** Its versions, whole or a record, how many of them are whole, and the size of their files. */
  source: { versions: number; with_files?: number; bytes: number };
}

/** One runner reading of a running service, kept for its usage curves (webservice.UsagePoint). */
export interface UsagePoint {
  /** When it was read, in Unix milliseconds. */
  at: number;
  generation: number;
  cpu_percent: number;
  memory_bytes: number;
  memory_limit_bytes?: number;
  pids: number;
  pids_limit?: number;
}
/** The readings after the one asked from, oldest first (webservice.UsageHistory). */
export interface UsageHistory {
  service_id: string;
  measured: boolean;
  running: boolean;
  interval_seconds: number;
  keep_seconds: number;
  points: UsagePoint[];
  more?: boolean;
}

export interface SiteLimits { max_cpus?: number; max_memory_mib?: number; max_pids_limit?: number; max_start_timeout_seconds?: number }
export interface SiteResources { cpus?: number; memory_mib?: number; pids_limit?: number; start_timeout_seconds?: number }
export interface SiteConfig {
  service_id: string;
  config: SiteResources; defaults: SiteResources; effective: SiteResources; running: SiteResources;
  limits: SiteLimits;
  restart_required: boolean;
}
export interface SiteConfigUpdate extends SiteConfig { restarted: boolean; operation_id?: string; error?: ServiceError }

// ── errors ──────────────────────────────────────────────────────────────────

export interface ServiceFailure extends Error { status?: number; code?: string; details?: unknown }

// ── requests ────────────────────────────────────────────────────────────────

const unitPath = (id: string, rest = "") => `/api/web-units/${encodeURIComponent(id)}${rest}`;
const sitePath = (sid: string, id: string, rest = "") => `/api/sessions/${encodeURIComponent(sid)}/web-services/${encodeURIComponent(id)}${rest}`;
const query = (values: Record<string, string | number | undefined>) => {
  const params = new URLSearchParams();
  for (const [name, value] of Object.entries(values)) if (value !== undefined && value !== "") params.set(name, String(value));
  const text = params.toString();
  return text ? `?${text}` : "";
};
export const LOG_PAGE_BYTES = 65536;
/** A log read from its end, where the platform reads it so: `lines` at a time, the last of the run or (`before`, a page's `before_cursor`) those before. */
export interface LogTailAsk { lines: number; before?: string }
export const webUnitsApi = {
  workspaceOpen: (id: string, sessionId: string, operationId: string, projectRoot?: string) =>
    studioRequest<WorkspaceCopy>("POST", unitPath(id, "/workspace/open"), { session_id: sessionId, operation_id: operationId, ...(projectRoot ? { project_root: projectRoot } : {}) }),
  workspaceCopy: (sid: string, panelPath: string, signal?: AbortSignal) =>
    studioRequest<WorkspaceCopy | { found: false }>("GET", `/api/sessions/${encodeURIComponent(sid)}/web-service-copy${query({ panel_path: panelPath })}`, undefined, signal),
  workspaceBuild: (id: string, sessionId: string, projectRoot: string, operationId: string, purpose: "build" | "test") =>
    studioRequest<{ build_id: string; state: string; build: BuildRun }>("POST", unitPath(id, "/workspace/builds"), { session_id: sessionId, project_root: projectRoot, operation_id: operationId, purpose }),
  workspacePreview: (id: string, sid: string, root: string, signal?: AbortSignal) =>
    studioRequest<WorkspacePreview>("GET", unitPath(id, "/workspace/preview") + query({ session_id: sid, project_root: root }), undefined, signal),
  startWorkspacePreview: (id: string, sid: string, root: string, op: string) =>
    studioRequest<WorkspacePreview>("POST", unitPath(id, "/workspace/preview"), { session_id: sid, project_root: root, operation_id: op }),
  stopWorkspacePreview: (id: string, sid: string, root: string, op: string) =>
    studioRequest<WorkspacePreview>("DELETE", unitPath(id, "/workspace/preview"), { session_id: sid, project_root: root, operation_id: op }),
  /** The previews of the service's copies that run for the account, an Agent's among them. */
  previews: (id: string, signal?: AbortSignal) =>
    studioRequest<{ previews: UnitPreview[] | null }>("GET", unitPath(id, "/previews"), undefined, signal),
  stopPreview: (id: string, previewId: string) =>
    studioRequest<void>("DELETE", unitPath(id, "/previews/" + encodeURIComponent(previewId))),
  workspaceVersion: (id: string, body: WorkspaceVersionRequest) =>
    studioRequest<WorkspaceVersionResult>("POST", unitPath(id, "/workspace/versions"), body),
  editors: (id: string, signal?: AbortSignal) =>
    studioRequest<UnitEditors>("GET", unitPath(id, "/editors"), undefined, signal),
  setEditors: (id: string, revision: number, editors: string[]) =>
    studioRequest<UnitEditors>("PUT", unitPath(id, "/editors"), { revision, editors }),
  /** All of the account's, whichever Agent they are on: those whose Agent is gone are on none. */
  list: (signal?: AbortSignal) => studioRequest<UnitList>("GET", "/api/web-units", undefined, signal),
  /** An Agent's services' notices, newest first. Asked by a page that notifies by itself: notify=1 keeps the account's webhook quiet meanwhile. */
  notices: (agent: string, signal?: AbortSignal) => studioRequest<{ notices: UnitNotice[] | null }>("GET", `/api/web-units/notices${query({ agent, notify: 1 })}`, undefined, signal),
  get: (id: string, signal?: AbortSignal) => studioRequest<WebUnit>("GET", unitPath(id), undefined, signal),
  /** What happened to a service lately, newest first ("最近的事"): its notices of the last week that were not put away. */
  recent: (id: string, signal?: AbortSignal) => studioRequest<{ notices: UnitNotice[] | null }>("GET", unitPath(id, "/notices"), undefined, signal),
  /** Has the Agent on it look into a notice ("让 Agent 排查"): not counted against the day's. */
  wakeAgent: (id: string, notice: string) => studioRequest<{ wake: UnitNoticeWake }>("POST", unitPath(id, `/notices/${encodeURIComponent(notice)}/wake`), {}),
  /** Puts a notice away from the service's page ("知道了"). */
  dismissNotice: (id: string, notice: string) => studioRequest<void>("POST", unitPath(id, `/notices/${encodeURIComponent(notice)}/dismiss`), {}),
  /** `label`: what its first version is called; left out, the first of the day it is made (v26.11.30-rc.1). */
  create: (body: { name: string; profile: string; version: string; agent: string; label?: string }) => studioRequest<WebUnit>("POST", "/api/web-units", body),
  move: (id: string, agent: string) => studioRequest<WebUnit>("PATCH", unitPath(id), { agent }),
  remove: (id: string) => studioRequest<{ id: string; state: string } | undefined>("DELETE", unitPath(id)),
  action: (id: string, action: "start" | "stop" | "restart") => studioRequest<WebUnit>("POST", unitPath(id, `/${action}`), {}),
  open: (id: string, signal?: AbortSignal) => studioRequest<WebServiceOpenResponse>("POST", unitPath(id, "/open"), {}, signal),
  config: (id: string, signal?: AbortSignal) => studioRequest<UnitConfig>("GET", unitPath(id, "/config"), undefined, signal),
  setConfig: (id: string, patch: UnitConfigPatch) => studioRequest<UnitConfigUpdate>("PATCH", unitPath(id, "/config"), patch),
  setSecret: (id: string, name: string, value: string) => studioRequest<UnitSecretUpdate>("PUT", unitPath(id, `/secrets/${encodeURIComponent(name)}`), { value }),
  removeSecret: (id: string, name: string) => studioRequest<UnitSecretUpdate>("DELETE", unitPath(id, `/secrets/${encodeURIComponent(name)}`)),
  /** Every version it was given, newest first: `with_files` of the `total` keep their files. */
  versions: (id: string, signal?: AbortSignal) => studioRequest<{ versions: UnitVersion[]; with_files?: number; total?: number; current_version: number; latest_version: number; current_version_label?: string; latest_version_label?: string; next_version_label?: string }>("GET", unitPath(id, "/versions"), undefined, signal),
  version: (id: string, number: number, signal?: AbortSignal) => studioRequest<UnitVersionDetail>("GET", unitPath(id, `/versions/${number}`), undefined, signal),
  files: (id: string, number: number, signal?: AbortSignal) => studioRequest<{ version: number; version_label?: string; digest: string; files: UnitFile[] }>("GET", unitPath(id, `/versions/${number}/files`), undefined, signal),
  file: (id: string, number: number, path: string, signal?: AbortSignal) => studioRequest<UnitFileContent>("GET", unitPath(id, `/versions/${number}/files${query({ path })}`), undefined, signal),
  diff: (id: string, number: number, base: number | undefined, path: string, signal?: AbortSignal) => studioRequest<UnitDiff>("GET", unitPath(id, `/versions/${number}/diff${query({ base, path })}`), undefined, signal),
  /** Which files two versions do not agree on. */
  changes: (id: string, number: number, base: number, signal?: AbortSignal) => studioRequest<UnitDiff>("GET", unitPath(id, `/versions/${number}/diff${query({ base })}`), undefined, signal),
  /** The versions an Agent proposed for it (the unit line's requests), newest first; `state: "pending"` for only those that wait. Asked from the panel and from the conversation's card. */
  requests: (id: string, signal?: AbortSignal, state?: "pending") => studioRequest<{ requests: UnitRequest[] | null; asks?: KeptAsk[] | null; limit?: number }>("GET", unitPath(id, `/requests${query({ state })}`), undefined, signal),
  /** What an Agent asked for in a conversation while nobody could be asked, of every state, with the versions it proposed then; newest first. */
  sessionAsks: (session: string, signal?: AbortSignal) => studioRequest<{ asks: KeptAsk[] | null; requests: UnitRequest[] | null }>("GET", `/api/web-units/asks${query({ session })}`, undefined, signal),
  /** The new services that wait to be made, of one Agent. */
  createAsks: (agent: string, signal?: AbortSignal) => studioRequest<{ asks: KeptAsk[] | null }>("GET", `/api/web-units/asks${query({ creates: 1, agent })}`, undefined, signal),
  /** Decides what was kept: accept (a new service's name as changed; a secret's value, which goes into the service's secrets only), decline (a reason the Agent reads) or seen, for one that is of no use any more. */
  decideAsk: (ask: string, how: "accept" | "decline" | "seen", body: { reason?: string; name?: string; value?: string } = {}) => studioRequest<{ ask: KeptAsk }>("POST", `/api/web-units/asks/${encodeURIComponent(ask)}/${how}`, body),
  /** Puts a proposed version into use or not; refused with REQUEST_DECIDED when it was decided on meanwhile. A reason for not is the Agent's to read. */
  decide: (id: string, request: string, accept: boolean, reason = "") => studioRequest<WebUnit & { request?: UnitRequest }>("POST", unitPath(id, `/requests/${encodeURIComponent(request)}/${accept ? "accept" : "decline"}`), !accept && reason.trim() ? { reason: reason.trim() } : {}),
  /** `label`: what the new version is called; left out, the next one of the day it is stored. */
  edit: (id: string, body: { base: number; note: string; files: { path: string; content: string }[]; deleted: string[]; label?: string }) => studioRequest<UnitVersion & { run_problem?: ServiceError }>("POST", unitPath(id, "/versions"), body),
  /** What version `number` holds, stored again as the newest version to go on from; nothing is put into use. `base`: the newest one the person saw. */
  copy: (id: string, number: number, base: number, note: string, label?: string) => studioRequest<UnitVersion & { run_problem?: ServiceError }>("POST", unitPath(id, `/versions/${number}/copy`), { base, note, ...(label ? { label } : {}) }),
  /** Its data's backups (the unit line's 2.2): at most `limit`, newest first, and how the last restore went. */
  backups: (id: string, signal?: AbortSignal) => studioRequest<BackupList>("GET", unitPath(id, "/data/backups"), undefined, signal),
  /** Backs its data up. An answer of "running" is waited on by asking again with the same operation. */
  backUp: (id: string, operationId: string) => studioRequest<{ state: "done" | "running" | string; operation_id: string; backup?: UnitBackup }>("POST", unitPath(id, "/data/backup"), { operation_id: operationId }),
  /** Puts a backup back: it stops, the data it has now is kept as a backup, and the version that ran starts again. */
  restoreData: (id: string, backup: string, operationId: string) => studioRequest<WebUnit & { restore?: DataRestore }>("POST", unitPath(id, "/data/restore"), { backup_id: backup, operation_id: operationId }),
  deleteBackup: (id: string, backup: string) => studioRequest<void>("DELETE", unitPath(id, `/data/backups/${encodeURIComponent(backup)}`)),
  backupPath: (id: string, backup: string) => unitPath(id, `/data/backups/${encodeURIComponent(backup)}`),
  activate: (id: string, number: number) => studioRequest<WebUnit>("POST", unitPath(id, `/versions/${number}/activate`), {}),
  logs: (id: string, start: string, cursor: string, signal?: AbortSignal, tail?: LogTailAsk) => studioRequest<WebServiceLog>("GET", unitPath(id, `/logs${query({ start, cursor, tail: tail?.lines, before: tail?.before, limit_bytes: LOG_PAGE_BYTES })}`), undefined, signal),
  usage: (id: string, signal?: AbortSignal) => studioRequest<UnitUsage>("GET", unitPath(id, "/usage"), undefined, signal),
  usageHistory: (id: string, since: number, signal?: AbortSignal) => studioRequest<UsageHistory>("GET", unitPath(id, "/usage/history") + query({ since: since || undefined }), undefined, signal),
  builds: (id: string, signal?: AbortSignal) => studioRequest<{ builds: UnitBuild[] }>("GET", unitPath(id, "/builds"), undefined, signal),
  build: (id: string, buildId: string, signal?: AbortSignal) => studioRequest<UnitBuild>("GET", unitPath(id, `/builds/${encodeURIComponent(buildId)}`), undefined, signal),
  buildLogs: (id: string, buildId: string, step: number, cursor: string, signal?: AbortSignal) => studioRequest<WebServiceLog>("GET", unitPath(id, `/builds/${encodeURIComponent(buildId)}/logs${query({ step, cursor, limit_bytes: LOG_PAGE_BYTES })}`), undefined, signal),
  cancelBuild: (id: string, buildId: string) => studioRequest<BuildRun>("POST", unitPath(id, `/builds/${encodeURIComponent(buildId)}/cancel`), {}),
  confirmImport: (token: string, body: ImportConfirm) => studioRequest<ImportResult>("POST", `/api/web-units/import/${encodeURIComponent(token)}/confirm`, body),
  discardImport: (token: string) => studioRequest<void>("DELETE", `/api/web-units/import/${encodeURIComponent(token)}`),
  keep: (sid: string, serviceId: string, name?: string, label?: string) => studioRequest<KeepResult>("POST", sitePath(sid, serviceId, "/keep"), { ...(name ? { name } : {}), ...(label ? { label } : {}) }),
  exportPath: (id: string, number: number, kind: ExportKind = "source") => unitPath(id, `/export${query({ kind, version: number })}`),
};

/** What a conversation's own service answers beside what api/client.ts already asks. */
export const webSitesApi = {
  builds: (sid: string, id: string, signal?: AbortSignal) => studioRequest<{ builds: BuildRun[] }>("GET", sitePath(sid, id, "/builds"), undefined, signal),
  buildLogs: (sid: string, id: string, buildId: string, step: number, cursor: string, signal?: AbortSignal) => studioRequest<WebServiceLog>("GET", sitePath(sid, id, `/builds/${encodeURIComponent(buildId)}/logs${query({ step, cursor, limit_bytes: LOG_PAGE_BYTES })}`), undefined, signal),
  cancelBuild: (sid: string, id: string, buildId: string) => studioRequest<BuildRun>("POST", sitePath(sid, id, `/builds/${encodeURIComponent(buildId)}/cancel`), {}),
  /** The current run of the generation the page shows, or (previous) the run before the current one. */
  logs: (sid: string, id: string, generation: number, cursor: string, signal?: AbortSignal, previous = false, tail?: LogTailAsk) => studioRequest<WebServiceLog>("GET", sitePath(sid, id, `/logs${query({ cursor, generation: previous ? undefined : generation || undefined, previous: previous ? "true" : undefined, tail: tail?.lines, before: tail?.before, limit_bytes: LOG_PAGE_BYTES })}`), undefined, signal),
  config: (sid: string, id: string, signal?: AbortSignal) => studioRequest<SiteConfig>("GET", sitePath(sid, id, "/config"), undefined, signal),
  setConfig: (sid: string, id: string, config: SiteResources) => studioRequest<SiteConfigUpdate>("PUT", sitePath(sid, id, "/config"), config),
  usage: (sid: string, id: string, since: number, signal?: AbortSignal) => studioRequest<UsageHistory>("GET", sitePath(sid, id, "/usage") + query({ since: since || undefined }), undefined, signal),
};

/** A service unit as the record the website pane reads, which knows nothing of units. */
export function unitRecord(unit: WebUnit): WebServiceRecord {
  return {
    service_id: unit.service_id, generation: unit.generation, revision: 0,
    state: (unit.state === "deleting" ? "stopping" : unit.state) as WebServiceRecord["state"],
    ...(unit.state === "deleting" ? { phase: "deleting" } : unit.phase ? { phase: unit.phase } : {}),
    name: unit.name, profile: unit.profile, project_root: ".",
    // A standing service does not end; the pane only asks whether it is over.
    lease_expires_at: unit.expires_at ?? "2999-01-01T00:00:00Z",
    ...(unit.last_error ? { last_error: unit.last_error } : {}),
    ...(unit.storage_warning ? { storage_warning: unit.storage_warning } : {}),
  };
}

export const isGrant = (value: unknown): value is WebServiceGrant => !!value && typeof value === "object" && typeof (value as WebServiceGrant).preview_url === "string" && typeof (value as WebServiceGrant).grant_id === "string";

function failure(status: number, text: string, fallback: string): ServiceFailure {
  let body: { error?: unknown; code?: unknown } | undefined;
  try { body = JSON.parse(text) as { error?: unknown; code?: unknown }; } catch { /* a plain-text error */ }
  const message = typeof body?.error === "string" ? body.error : text.trim() || fallback;
  return Object.assign(hostAPIError(message), { status, ...(typeof body?.code === "string" ? { code: body.code } : {}), details: body });
}

/** The server writes a list with nothing in it as null. */
function listed(check: ImportCheck): ImportCheck {
  const filled = { ...check, skipped: check.skipped ?? [], warnings: check.warnings ?? [], secrets: check.secrets ?? [] };
  for (const name of ["changes", "behind", "conflicts"] as const) if (name in check && !check[name]) filled[name] = [];
  return filled;
}

type Sending = { signal?: AbortSignal; onProgress?: (loaded: number, total: number) => void };
/**
 * Sends a file as a request's whole body, reporting how much of it has gone.
 * XMLHttpRequest, because fetch cannot report how much of a body has gone.
 * `take`: what a successful answer holds, or undefined when it is not that.
 */
function sendFile<T>(path: string, file: File, type: string, options: Sending, take: (data: unknown) => T | undefined): Promise<T> {
  if (options.signal?.aborted) return Promise.reject(new DOMException("aborted", "AbortError"));
  return new Promise<T>((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    const abort = () => xhr.abort();
    const done = (settle: () => void) => { options.signal?.removeEventListener("abort", abort); settle(); };
    xhr.open("POST", path);
    const headers = new Headers(authHeaders());
    headers.set("Accept-Language", getLocale());
    headers.set("Content-Type", type);
    headers.forEach((value, key) => xhr.setRequestHeader(key, value));
    xhr.upload.onprogress = (event) => { if (event.lengthComputable) options.onProgress?.(event.loaded, event.total); };
    xhr.onload = () => {
      if (xhr.status === 401) reportRefusal();
      let data: unknown;
      try { data = JSON.parse(xhr.responseText); } catch { data = undefined; }
      const taken = xhr.status >= 200 && xhr.status < 300 && data ? take(data) : undefined;
      if (taken !== undefined) done(() => resolve(taken));
      else done(() => reject(failure(xhr.status, xhr.responseText, `HTTP ${xhr.status}`)));
    };
    xhr.onerror = () => done(() => reject(Object.assign(new Error("network"), { code: "NETWORK" })));
    xhr.onabort = () => done(() => reject(new DOMException("aborted", "AbortError")));
    options.signal?.addEventListener("abort", abort, { once: true });
    xhr.send(file);
  });
}

/** Sends a package to be looked at, reporting how much of it has gone. Nothing of the account's is changed by it. */
export function checkPackage(file: File, options: Sending & { agent: string; unit?: string }): Promise<ImportCheck> {
  return sendFile(`/api/web-units/import${query({ agent: options.agent, unit: options.unit })}`, file, "application/zip", options,
    data => typeof (data as ImportCheck).token === "string" ? listed(data as ImportCheck) : undefined);
}

/** Keeps a tar of a service's data among its backups (a tar, not a tar.gz; the unit line's 2.2). */
export function uploadBackup(id: string, file: File, options: Sending & { operationId: string }): Promise<UnitBackup> {
  return sendFile(unitPath(id, `/data/backups${query({ operation_id: options.operationId })}`), file, "application/x-tar", options, data => {
    const backup = (data as { backup?: UnitBackup }).backup;
    return backup && typeof backup.id === "string" ? backup : undefined;
  });
}

/**
 * What a version is taken out as: its source, to come back in, or a delivery
 * for somewhere without the platform (what was built of it, its source, a
 * Dockerfile and how to run it; the unit line's 2.1).
 */
export type ExportKind = "source" | "delivery";

/** Fetches a file and hands it to the browser as a download. Answers with the file's name. */
async function download(path: string, fallback: string, signal?: AbortSignal): Promise<string> {
  const response = await fetch(path, { credentials: "same-origin", cache: "no-store", headers: { ...authHeaders(), "Accept-Language": getLocale() }, signal });
  if (response.status === 401) reportRefusal();
  if (!response.ok) throw failure(response.status, await response.text(), `HTTP ${response.status}`);
  const name = downloadName(response.headers.get("Content-Disposition") ?? "") || fallback;
  saveBlob(await response.blob(), name);
  return name;
}
/** A version's package. */
export const downloadPackage = (id: string, number: number, signal?: AbortSignal, kind: ExportKind = "source") => download(webUnitsApi.exportPath(id, number, kind), `service-v${number}-${kind}.zip`, signal);
/** One of a service's backups, a tar. */
export const downloadBackup = (id: string, backup: string, signal?: AbortSignal) => download(webUnitsApi.backupPath(id, backup), `${backup}.tar`, signal);
/** What one build did not get, as a list of misses for "补齐…" on a Pogo that reaches the repositories: a unit's build, or a conversation's service's. */
const missingName = (buildId: string) => `pogo-web-deps-missing-${buildId.replace(/^bld_/, "").slice(0, 12)}.tsv`;
export const downloadMissingList = (id: string, buildId: string, signal?: AbortSignal) => download(unitPath(id, `/builds/${encodeURIComponent(buildId)}/missing`), missingName(buildId), signal);
export const downloadSiteMissingList = (sid: string, id: string, buildId: string, signal?: AbortSignal) => download(sitePath(sid, id, `/builds/${encodeURIComponent(buildId)}/missing`), missingName(buildId), signal);

/** The file name of a Content-Disposition header. */
export function downloadName(header: string): string {
  const encoded = /filename\*=UTF-8''([^;]+)/i.exec(header)?.[1];
  if (encoded) { try { return decodeURIComponent(encoded.trim()); } catch { /* the plain one, then */ } }
  return /filename="([^"]+)"/i.exec(header)?.[1] ?? "";
}

export function saveBlob(blob: Blob, name: string): void {
  const href = URL.createObjectURL(blob), link = document.createElement("a");
  link.href = href; link.download = name;
  document.body.appendChild(link); link.click(); link.remove();
  setTimeout(() => URL.revokeObjectURL(href), 1000);
}
