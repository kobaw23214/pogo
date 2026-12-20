import { buildOver, type BuildRun, type ServiceError, type SharedUnit, type UnitActivation, type UnitManifest, type UnitVersion, type UnitVersionDetail, type WebUnit } from "@/api/webUnits";
import type { WebServiceRecord } from "@/api/webServices";
import { nextLabel, versionName } from "./versionLabel";

/**
 * What the Web services panel makes of a service (ui-details 50, 51, 56): how
 * it is, in one dot and one word, and what there is to do about it. Plain
 * functions over what the server answered, so the rules can be read and tested
 * apart from the panel.
 */

/** A service of the list: a standing one (`unit`), or one that goes with its conversation (`site`). */
export interface ServiceItem {
  key: string;
  kind: "unit" | "site";
  /** What the server calls it: the unit's id, or the service's. */
  id: string;
  serviceId: string;
  name: string;
  profile: string;
  profileVersion: string;
  state: string;
  phase: string;
  generation: number;
  /** The version in use and the newest one; 0 where there are none (a site has none). */
  version: number;
  latest: number;
  /** What those are called, and what the next version stored is called unless it is called otherwise (versionLabel.ts); "" where there are none. */
  versionLabel: string;
  latestLabel: string;
  nextLabel: string;
  error?: ServiceError;
  activation?: UnitActivation;
  /** The build under way, or the last one the page heard of. */
  build?: BuildRun;
  startedAt?: string;
  /** When its time is over. A standing service has no such time. */
  expiresAt?: string;
  /** A new version waits for the person to say whether to put it into use. */
  awaiting: boolean;
  /** The Agent it was put on is gone. */
  detached?: boolean;
  shared?: boolean;
  unit?: WebUnit;
  site?: WebServiceRecord;
}

export type StatusKey = "running" | "building" | "confirm" | "unresponsive" | "starting" | "stopping" | "stopped" | "failed" | "notBuilt" | "neverStarted" | "deleting" | "restoring";
/** The dot only says whether it runs: filled green, amber, red; hollow; or with a ring while it starts. */
export type DotTone = "running" | "attention" | "failed" | "stopped" | "starting";
export type WordTone = "green" | "amber" | "red" | "accent" | "gray";
export interface ServiceStatus { key: StatusKey; dot: DotTone; tone: WordTone }

const ENDED = ["stopped", "expired", "failed", "interrupted"];
export const serviceEnded = (state: string) => ENDED.includes(state);

/** Errors of a build: with one of them nothing of the new version ever ran. */
export const BUILD_ERRORS: readonly string[] = ["BUILD_FAILED", "BUILD_TIMEOUT", "BUILD_LIMIT_EXCEEDED", "BUILD_UNAVAILABLE", "TESTS_FAILED", "ARTIFACT_INVALID", "RUNNER_CAPACITY", "SOURCE_CHANGED", "DEPENDENCY_UNSUPPORTED"];

/** A version of the service waits for its owner: for the list, the rail's mark and the overview's card alike. */
export function unitAwaits(unit: WebUnit): boolean {
  return (unit.pending_requests ?? 0) > 0;
}

export function unitItem(unit: WebUnit, pushed?: BuildRun): ServiceItem {
  const build = newerBuild(unit.activation?.build, pushed);
  // Between one start and the next it stands still for a moment, which is part of starting it. The
  // build that puts a version into use can be past building it while the record still says "building".
  const swapping = unit.activation?.state === "activating" || unit.activation?.state === "restoring"
    || !!unit.activation && !!build && build.activate !== false && !buildOver(build) && build.state === "activating";
  const between = swapping && ["stopping", "stopped", "failed", "interrupted"].includes(unit.state);
  return {
    key: `unit:${unit.id}`, kind: "unit", id: unit.id, serviceId: unit.service_id, name: unit.name,
    profile: unit.profile, profileVersion: unit.profile_version, state: between ? "starting" : unit.state, phase: unit.phase ?? "", generation: unit.generation,
    version: unit.current_version, latest: unit.latest_version, error: unit.last_error, activation: unit.activation,
    versionLabel: versionName(unit.current_version_label, unit.current_version), latestLabel: versionName(unit.latest_version_label, unit.latest_version),
    nextLabel: unit.next_version_label || nextLabel(versionName(unit.latest_version_label, unit.latest_version)),
    build, startedAt: unit.started_at, expiresAt: unit.expires_at, awaiting: unitAwaits(unit), ...(unit.detached ? { detached: true } : {}), unit,
  };
}

/** Shared discovery only includes source/version metadata, never runtime configuration. */
export function sharedUnitItem(unit: SharedUnit): ServiceItem {
  return { kind: "unit", key: `unit:${unit.id}`, id: unit.id, serviceId: "", name: unit.name, shared: true,
    profile: unit.profile, profileVersion: unit.version ?? "", version: unit.current_version, latest: unit.latest_version,
    versionLabel: versionName(unit.current_version_label, unit.current_version), latestLabel: versionName(unit.latest_version_label, unit.latest_version),
    nextLabel: nextLabel(versionName(unit.latest_version_label, unit.latest_version)),
    state: "", phase: "", generation: 0, awaiting: false };
}

/** `order`: what this page asked of it and has not heard the end of. */
export function siteItem(record: WebServiceRecord, build?: BuildRun, order?: string): ServiceItem {
  const between = (order === "restart" || order === "start" || !!build && !buildOver(build) && build.state === "activating") && (record.state === "stopping" || record.state === "stopped");
  const spec = record.spec && typeof record.spec === "object" ? record.spec as { version?: unknown } : undefined;
  return {
    key: `site:${record.service_id}`, kind: "site", id: record.service_id, serviceId: record.service_id, name: record.name,
    profile: record.profile, profileVersion: typeof spec?.version === "string" ? spec.version : "", state: between ? "starting" : record.state, phase: record.phase ?? "", generation: record.generation,
    version: 0, latest: 0, versionLabel: "", latestLabel: "", nextLabel: "", error: record.last_error, build, expiresAt: record.lease_expires_at, awaiting: false, site: record,
  };
}

/** The same build heard of twice: the later word of it. Two builds: the later one. */
export function newerBuild(a: BuildRun | undefined, b: BuildRun | undefined): BuildRun | undefined {
  if (!a || !b) return a ?? b;
  if (a.build_id === b.build_id) return Date.parse(b.updated_at) >= Date.parse(a.updated_at) ? b : a;
  return Date.parse(b.created_at) >= Date.parse(a.created_at) ? b : a;
}

/** One of its steps printed something, or is about to. */
export const buildPrints = (run: BuildRun): boolean => run.steps.some(step => (step.kind === "build" || step.kind === "test") && step.state !== "pending" && step.state !== "skipped");
/** Something is built or tested in it. Without that it only puts a version where it can be started, and starts it. */
export const buildsSomething = (run: BuildRun): boolean => run.steps.some(step => step.kind === "build" || step.kind === "test");

/** A build of it is under way, whatever the generation that runs does meanwhile. */
export function serviceBuilding(item: ServiceItem): boolean {
  if (item.build && !buildOver(item.build)) return item.build.state !== "activating" && buildsSomething(item.build);
  return item.activation?.state === "building" || item.state === "preparing" && item.phase === "build";
}

/** A version is being put into use: the old one is stopped, or the new one is not answering yet. */
export function serviceSwapping(item: ServiceItem): boolean {
  return item.activation?.state === "activating" || item.activation?.state === "restoring" || !!item.build && !buildOver(item.build) && (item.build.state === "activating" || !buildsSomething(item.build));
}

export function baseStatus(item: ServiceItem): ServiceStatus {
  // Its data is being put back from a backup: it stands still for that, and starts again after.
  if (item.phase === "restoring" && !serviceEnded(item.state) && item.state !== "deleting") return { key: "restoring", dot: "starting", tone: "accent" };
  switch (item.state) {
    case "ready": return { key: "running", dot: "running", tone: "green" };
    case "degraded":
    case "reconciling": return { key: "unresponsive", dot: "attention", tone: "amber" };
    case "preparing":
    case "starting": return { key: "starting", dot: "starting", tone: "accent" };
    case "stopping": return { key: "stopping", dot: "stopped", tone: "gray" };
    case "deleting": return { key: "deleting", dot: "stopped", tone: "gray" };
    case "failed":
    case "interrupted":
    case "stopped":
    case "expired":
      if (item.error && BUILD_ERRORS.includes(item.error.code)) return { key: "notBuilt", dot: "stopped", tone: "red" };
      if (item.state === "failed" || item.state === "interrupted" || item.kind === "unit" && item.error && item.state === "stopped" && item.generation === 0) return { key: "failed", dot: "failed", tone: "red" };
      if (item.kind === "unit" && item.generation === 0) return { key: "neverStarted", dot: "stopped", tone: "gray" };
      return { key: "stopped", dot: "stopped", tone: "gray" };
    default: return { key: "stopped", dot: "stopped", tone: "gray" };
  }
}

/**
 * The end of the row: the one thing a person should know first — a version
 * waiting for them, a build under way, then how it runs. The dot keeps saying
 * how it runs.
 */
export function serviceStatus(item: ServiceItem): ServiceStatus {
  if (item.phase === "deleting") return { key: "deleting", dot: "stopped", tone: "gray" };
  const base = baseStatus(item);
  if (base.key === "deleting") return base;
  if (item.awaiting) return { key: "confirm", dot: base.dot, tone: "accent" };
  if (serviceBuilding(item)) return { key: "building", dot: base.key === "starting" ? "stopped" : base.dot, tone: "accent" };
  return base;
}

/** It answers requests, or is meant to: the actions that need a running service. */
export const serviceRuns = (item: ServiceItem) => !serviceEnded(item.state) && item.state !== "deleting" && item.phase !== "deleting";
/** Its page can be opened now. */
export function serviceOpens(item: ServiceItem, now: number): boolean {
  return (item.state === "ready" || item.state === "degraded") && item.phase !== "deleting" && (!item.expiresAt || Date.parse(item.expiresAt) > now);
}

/** Those that run first, then the ones at rest; by name in each. */
export function sortServices(items: readonly ServiceItem[], locale?: string): ServiceItem[] {
  const rest = (item: ServiceItem) => { const { key } = serviceStatus(item); return key === "stopped" || key === "neverStarted" || key === "deleting" ? 1 : 0; };
  return [...items].sort((a, b) => rest(a) - rest(b) || a.name.localeCompare(b.name, locale) || (a.key < b.key ? -1 : 1));
}

export const runningCount = (items: readonly ServiceItem[]) => items.filter(item => { const { dot } = serviceStatus(item); return dot === "running" || dot === "attention"; }).length;

// ── the rail ────────────────────────────────────────────────────────────────

export interface RailMarks {
  running: number;
  /** Building or starting: the breathing dot. */
  busy: number;
  /** Waiting for the person: the count, before the dot. */
  confirm: number;
  /** Failed: the red dot, when neither of the two is there. */
  failed: number;
}

export function railMarks(items: readonly ServiceItem[]): RailMarks {
  const marks: RailMarks = { running: 0, busy: 0, confirm: 0, failed: 0 };
  for (const item of items) {
    const { key, dot } = serviceStatus(item);
    if (dot === "running" || dot === "attention") marks.running++;
    if (item.awaiting) marks.confirm++;
    if (key === "building" || key === "starting" || key === "restoring" || serviceSwapping(item)) marks.busy++;
    if (key === "failed" || key === "notBuilt") marks.failed++;
  }
  return marks;
}

export function railMark(marks: RailMarks): "confirm" | "busy" | "failed" | "" {
  return marks.confirm ? "confirm" : marks.busy ? "busy" : marks.failed ? "failed" : "";
}

// ── words ───────────────────────────────────────────────────────────────────

const LANGUAGES: Record<string, string> = { "java-web": "Java", "go-web": "Go", "python-web": "Python", "node-web": "Node.js" };

/** "Java 17", never the name the platform has for the kind. */
export function languageName(profile: string, version = ""): string {
  const name = LANGUAGES[profile] ?? profile.replace(/-web$/, "");
  return version ? `${name} ${version}` : name;
}

/** A command line as it is read: spaces and quotes inside an argument are quoted. */
export function commandLine(argv: readonly string[] | undefined): string {
  return (argv ?? []).map(part => /^[A-Za-z0-9_@%+=:,./{}<>~^-]+$/.test(part) ? part : `'${part.replace(/'/g, "'\\''")}'`).join(" ");
}

/** How a service is started, with the file it starts in the place the manifest leaves for it. */
export function startLine(manifest: Pick<UnitManifest, "start" | "artifact">): string {
  const entry = manifest.artifact?.entry;
  return commandLine(entry ? (manifest.start ?? []).map(part => part.replaceAll("{{ARTIFACT}}", entry)) : manifest.start);
}

/** "sha256 9f2c…a81d" */
export function shortDigest(digest: string): string {
  const hex = digest.replace(/^sha256:/, "");
  return hex.length > 12 ? `${hex.slice(0, 4)}…${hex.slice(-4)}` : hex;
}

/** The middle of a path gives way: "web/…/store/DataDir.java". */
export function shortPath(path: string, keep = 34): string {
  const parts = path.split("/");
  if (path.length <= keep || parts.length < 4) return path;
  const tail = parts.slice(-2).join("/");
  return `${parts[0]}/…/${tail}`;
}

/** Whole minutes, hours or days until `stamp`, or null when it has passed. */
export function timeLeft(stamp: string, now: number): { unit: "minutes" | "hours" | "days"; n: number } | null {
  const left = Date.parse(stamp) - now;
  if (!Number.isFinite(left) || left <= 0) return null;
  const minutes = Math.ceil(left / 60000);
  if (minutes < 60) return { unit: "minutes", n: minutes };
  const hours = Math.floor(minutes / 60);
  return hours < 48 ? { unit: "hours", n: hours } : { unit: "days", n: Math.floor(hours / 24) };
}

/** How long it has been up, in the one unit that matters. */
export function upFor(stamp: string | undefined, now: number): { unit: "minutes" | "hours" | "days"; n: number } | null {
  const at = stamp ? Date.parse(stamp) : NaN;
  if (!Number.isFinite(at) || at > now) return null;
  const minutes = Math.floor((now - at) / 60000);
  if (minutes < 60) return { unit: "minutes", n: Math.max(1, minutes) };
  const hours = Math.floor(minutes / 60);
  return hours < 48 ? { unit: "hours", n: hours } : { unit: "days", n: Math.floor(hours / 24) };
}

// ── versions ────────────────────────────────────────────────────────────────

/**
 * What a version of a service is called, as far as its view names it (the one in use, the newest, the one
 * before, the one being put into use, the one its last notice is of); any other is called after its number.
 */
export function itemVersionName(item: Pick<ServiceItem, "unit">, n: number | undefined): string {
  const unit = item.unit;
  if (!n) return "";
  const known: [number | undefined, string | undefined][] = unit ? [
    [unit.current_version, unit.current_version_label], [unit.latest_version, unit.latest_version_label], [unit.previous_version, unit.previous_version_label],
    [unit.activation?.version, unit.activation?.version_label], [unit.lately?.version, unit.lately?.version_label], [unit.lately?.restored_version, unit.lately?.restored_version_label],
  ] : [];
  for (const [number, label] of known) if (number === n && label) return label;
  return versionName(undefined, n);
}

/** What a page that knows these versions of a service, and the service, calls a version by its number. */
export function versionNamer(item: Pick<ServiceItem, "unit">, known: readonly (Pick<UnitVersion, "number" | "label"> | null | undefined)[] = []): (n: number) => string {
  return n => {
    const version = known.find(version => version?.number === n);
    return version?.label || itemVersionName(item, n);
  };
}

/** Its files are kept: it can be put into use, looked into, compared, stored again, taken along. */
export const keepsFiles = (version: Pick<UnitVersion, "keeps">): boolean => !version.keeps || version.keeps === "files";

/** What there is to do with a version: nothing with the one in use, "activate" the newer ones, "back" to the older ones that can be. */
export function versionAction(version: UnitVersion, current: number): "activate" | "back" | "" {
  if (version.number === current || !keepsFiles(version)) return "";
  if (version.number > current) return "activate";
  // An older one that never ran leads nowhere (ui-details 52).
  return version.outcome?.state === "failed" && !version.ready_at && !version.result ? "" : "back";
}

/** The version one is compared with: the one it was made from, else the one before it (a package made elsewhere). 0 for the first. */
export const comparedWith = (version: Pick<UnitVersion, "base" | "number">): number => version.base || version.number - 1;
/** There is nothing to compare it with, or not any more: then every file of it is an added one. */
export const standsAlone = (version: Pick<UnitVersionDetail, "base" | "number" | "files" | "changes">): boolean => comparedWith(version) < 1 || version.files > 0 && version.changes?.length === version.files && version.changes.every(change => change.status === "added");

/** Whether a version is the one in use: not while it is still to run for the first time, nor when that failed. */
export function versionInUse(version: UnitVersion, item: Pick<ServiceItem, "activation">): boolean {
  return version.current && (!!version.ready_at || item.activation?.version !== version.number && !versionTrouble(version));
}

/** How a version went, for its third line: only what went wrong is said. */
export function versionTrouble(version: UnitVersion): "notBuilt" | "failed" | "rolledBack" | "" {
  const outcome = version.outcome;
  if (!outcome || outcome.state === "ready") return "";
  if (outcome.state === "rolled-back") return "rolledBack";
  // What never got as far as being started was not waited for.
  const neverStarted = version.builds && !!outcome.build_id && !outcome.waited_seconds && !outcome.down_seconds;
  return neverStarted || outcome.error && BUILD_ERRORS.includes(outcome.error.code) ? "notBuilt" : "failed";
}

/** A version that did not make it, as the build that says so: what the page has of it when it did not hear of the build itself. */
export function outcomeRun(version: UnitVersion): BuildRun | undefined {
  const outcome = version.outcome;
  if (!outcome || outcome.state === "ready") return undefined;
  const started = outcome.state === "rolled-back" || versionTrouble(version) === "failed";
  return {
    build_id: outcome.build_id || `version-${version.number}`, purpose: "deploy", state: "failed", generation: 0, error: outcome.error, excerpt: started ? undefined : outcome.excerpt,
    // What was not built never reached its start; what was started did not answer.
    steps: started ? [{ kind: "start", name: "start", state: "failed" }] : [],
    ...(outcome.state === "rolled-back" ? { rollback: { state: "restored" as const, reason: outcome.error, waited_seconds: outcome.waited_seconds, down_seconds: outcome.down_seconds } } : {}),
    created_at: version.created_at, updated_at: outcome.at, finished_at: outcome.at,
  };
}

/** Seconds a build step took, or has taken. */
export function stepSeconds(step: { started_at?: string; finished_at?: string }, now: number): number | null {
  const start = step.started_at ? Date.parse(step.started_at) : NaN;
  if (!Number.isFinite(start) || start <= 0) return null;
  const end = step.finished_at ? Date.parse(step.finished_at) : NaN;
  return Math.max(0, ((Number.isFinite(end) && end > 0 ? end : now) - start) / 1000);
}
