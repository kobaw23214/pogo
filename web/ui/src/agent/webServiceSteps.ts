import { shallowReactive } from "vue";
import type { Composer } from "vue-i18n";
import { gt, i18n } from "@/i18n";
import type { PendingGate } from "@/api/types";
import type { TimelineCall, TimelineItem } from "./timeline";
import type { ToolGlyphKind } from "./toolPresentation";
import { askRowVerb, askStepOutcome, manageRowVerb } from "./webServiceAsks";
import { versionOf } from "@/components/web-services/versionLabel";

// What the web_service tool's calls say in the conversation (ui-details 54):
// each is a row of the work like any other step, named by what was done and
// to which service — "构建 扩线原料 · 编译没过" — never by the tool and its
// action. Plain functions over the call and what the server answered, so the
// rows, the line above folded work and the cards say the same; what is drawn
// under a row is in components/web-service-steps/, fetched when there is one.

/** The card that asks whether a proposed version is put into use (web/web_services.go WebServiceSwapRequest). */
export const WEB_SERVICE_SWAP = "web-service-swap";


type Fields = Record<string, unknown>;
const object = (value: unknown): Fields => value && typeof value === "object" && !Array.isArray(value) ? value as Fields : {};
const text = (value: unknown): string => typeof value === "string" ? value.trim() : "";
const count = (value: unknown): number => typeof value === "number" && Number.isFinite(value) && value >= 0 ? value : 0;
const version = (value: unknown): number => typeof value === "number" && Number.isSafeInteger(value) && value > 0 ? value : 0;
/**
 * What a version is called, as a call's reply or a card says it (components/web-services/versionLabel.ts): the
 * card's own label where it has one; a reply's version is its label, or the number a call from before labels gave.
 */
const labelOf = (value: unknown, label?: unknown): string => typeof label === "string" && label ? label : versionOf(value);

// ── what the server answered ─────────────────────────────────────────────────

export interface BriefStep { step: number; kind: string; name: string; state: string; seconds?: number; exit_code?: number }
export interface BriefFailure { suite?: string; name: string; message?: string; detail?: string; step?: number }
export interface BriefTests { passed: number; failed: number; skipped: number; seconds?: number; failures: BriefFailure[]; failures_omitted: number }
export interface BriefError { code: string; message: string; details?: Fields }
export interface BriefRollback { state: string; reason?: { code: string; message: string }; waited_seconds?: number; down_seconds?: number }
/** A dependency a build did not get (webservice BuildBriefMissing): `available` absent where the proxy cannot say. */
export interface BriefMissing { kind: string; name: string; version?: string; reason: string; available?: string[] }
/** A build as the tool tells it (webservice BuildBrief). */
export interface BuildBrief {
  build_id: string;
  purpose: string;
  activate: boolean;
  state: string;
  reused: boolean;
  seconds?: number;
  steps: BriefStep[];
  error?: BriefError;
  excerpt: string;
  tests?: BriefTests;
  rollback?: BriefRollback;
  /** Only told when a swap stopped what was running: how long nothing answered. */
  down_seconds?: number;
  /** What it did not get from the dependency proxy, the first few, and how many more (ui-details 60, F2). */
  missing?: BriefMissing[];
  missing_more?: number;
}

function missingOf(value: unknown): BriefMissing[] | undefined {
  if (!Array.isArray(value)) return undefined;
  const out = value.map(object).filter(item => text(item.name) && text(item.kind)).map(item => ({
    kind: text(item.kind), name: text(item.name), reason: text(item.reason), ...(text(item.version) ? { version: text(item.version) } : {}),
    ...(Array.isArray(item.available) ? { available: item.available.filter((v): v is string => typeof v === "string" && !!v) } : {}),
  }));
  return out.length ? out : undefined;
}

const OVER = ["succeeded", "failed", "timed-out", "cancelled"];
export const briefOver = (brief: Pick<BuildBrief, "state">) => OVER.includes(brief.state);

function errorOf(value: unknown): BriefError | undefined {
  const error = object(value), code = text(error.code);
  return code ? { code, message: text(error.message), ...(error.details && typeof error.details === "object" ? { details: object(error.details) } : {}) } : undefined;
}
function testsOf(value: unknown): BriefTests | undefined {
  if (!value || typeof value !== "object") return undefined;
  const tests = object(value);
  const failures = (Array.isArray(tests.failures) ? tests.failures : []).map(object).filter(failure => text(failure.name)).map(failure => ({
    name: text(failure.name), ...(text(failure.suite) ? { suite: text(failure.suite) } : {}),
    ...(text(failure.message) ? { message: text(failure.message) } : {}), ...(text(failure.detail) ? { detail: text(failure.detail) } : {}),
    ...(typeof failure.step === "number" ? { step: failure.step } : {}),
  }));
  return { passed: count(tests.passed), failed: count(tests.failed), skipped: count(tests.skipped), ...(count(tests.seconds) ? { seconds: count(tests.seconds) } : {}), failures, failures_omitted: count(tests.failures_omitted) };
}

/** The build a reply carries, or undefined when it carries none it can be read as. */
export function briefOf(value: unknown): BuildBrief | undefined {
  const brief = object(value);
  const state = text(brief.state), id = text(brief.build_id);
  if (!state || !id) return undefined;
  const back = object(brief.rollback);
  return {
    build_id: id, purpose: text(brief.purpose), activate: brief.activate === true, state, reused: brief.reused === true,
    ...(typeof brief.seconds === "number" && Number.isFinite(brief.seconds) ? { seconds: brief.seconds } : {}),
    steps: (Array.isArray(brief.steps) ? brief.steps : []).map(object).map((step, index) => ({
      step: typeof step.step === "number" ? step.step : index, kind: text(step.kind), name: text(step.name), state: text(step.state),
      ...(count(step.seconds) ? { seconds: count(step.seconds) } : {}), ...(typeof step.exit_code === "number" ? { exit_code: step.exit_code } : {}),
    })),
    ...(errorOf(brief.error) ? { error: errorOf(brief.error) } : {}),
    excerpt: typeof brief.excerpt === "string" ? brief.excerpt : "",
    ...(testsOf(brief.tests) ? { tests: testsOf(brief.tests) } : {}),
    ...(text(back.state) ? { rollback: { state: text(back.state), ...(errorOf(back.reason) ? { reason: errorOf(back.reason) } : {}), ...(count(back.waited_seconds) ? { waited_seconds: count(back.waited_seconds) } : {}), ...(count(back.down_seconds) ? { down_seconds: count(back.down_seconds) } : {}) } } : {}),
    ...(count(brief.down_seconds) ? { down_seconds: count(brief.down_seconds) } : {}),
    ...(missingOf(brief.missing) ? { missing: missingOf(brief.missing) } : {}),
    ...(count(brief.missing_more) ? { missing_more: count(brief.missing_more) } : {}),
  };
}

/** The action a call asked for. */
export const serviceAction = (args: unknown): string => text(object(args).action);
const details = (call: TimelineCall): Fields => call.result && !call.result.is_error ? object(call.result.details) : {};
/** The server's own error of a refused call: `{code, message, details}`. */
export function serviceError(call: TimelineCall): BriefError | undefined {
  return call.result?.is_error ? errorOf(object(call.result.details).error) : undefined;
}

// ── which service ───────────────────────────────────────────────────────────

// What the page's standing services are called, by unit (`wu_…`): the panel
// reads them, and a step may have only the ID of one this conversation never
// read the name of.
const knownNames = shallowReactive(new Map<string, string>());
export function nameServices(services: readonly { id: string; name: string }[]) {
  for (const { id, name } of services) if (id && name && knownNames.get(id) !== name) knownNames.set(id, name);
}
export const serviceNameOf = (id: unknown): string => typeof id === "string" ? knownNames.get(id) ?? "" : "";

/** A counted phrase: "1 file changed", "3 files changed" — the form follows the number. */
export const counted = (key: string, n: number, params: Record<string, unknown> = {}): string =>
  (i18n.global as unknown as Composer).t(`webServiceSteps.${key}`, { n, ...params }, { plural: n });

/** A folder as the model names it: "./expand/" and "expand" are one. */
export const folderKey = (root: unknown): string => text(root).replace(/^(\.\/)+/, "").replace(/\/+$/, "");

/**
 * Names the service each web_service call is about, from what this
 * conversation read of its services: the replies that name one, and the
 * folders the copies of standing services are in — a build names the folder,
 * not the service, until it has run. A later name wins: the service was
 * renamed.
 */
export function linkServiceCalls(items: TimelineItem[]): void {
  const calls = items.flatMap(item => item.kind === "turn" ? item.calls : []).filter(call => call.name === "web_service");
  if (!calls.length) return;
  const names = new Map<string, string>(), folders = new Map<string, string>();
  const learn = (value: unknown) => {
    const fields = object(value), id = text(fields.service_id), name = text(fields.display_name) || text(fields.name);
    if (id && name) names.set(id, name);
  };
  // A preview is of a service's copy: its replies name both.
  const previews = new Map<string, string>();
  for (const call of calls) {
    const args = object(call.args), reply = details(call);
    learn(reply);
    if (text(reply.preview_id).startsWith(PREVIEW) && text(reply.service_id).startsWith("wu_")) previews.set(text(reply.preview_id), text(reply.service_id));
    for (const list of [reply.services, reply.standing_services]) if (Array.isArray(list)) list.forEach(learn);
    // A website is started with its name; its receipt names it by its ID.
    if (serviceAction(args) === "start" && text(reply.service_id) && text(args.name)) names.set(text(reply.service_id), text(args.name));
    if (serviceAction(args) === "rename" && text(args.service_id) && text(args.display_name)) names.set(text(args.service_id), text(args.display_name));
    const folder = folderKey(reply.project_root ?? args.project_root), id = text(reply.service_id) || text(args.service_id);
    if (folder && id.startsWith("wu_")) folders.set(folder, id);
  }
  for (const call of calls) {
    const args = object(call.args), reply = details(call);
    // A call on a preview is about the service whose copy it runs.
    const asked = text(args.service_id), previewed = asked.startsWith(PREVIEW);
    const id = (previewed ? previews.get(asked) ?? "" : text(reply.service_id) || asked) || folders.get(folderKey(args.project_root)) || "";
    const name = (id && names.get(id)) || "";
    if (id || name) call.service = { ...(id ? { id } : {}), ...(name ? { name } : {}) };
  }
}

/** A service's name where the call says nothing better: the folder its copy is in. */
function fallbackName(args: Fields): string {
  return text(args.display_name) || text(args.name) || folderKey(args.project_root).split("/").pop() || "";
}

// ── the row ─────────────────────────────────────────────────────────────────

const GLYPHS: Record<string, ToolGlyphKind> = {
  list: "list", status: "service", logs: "read", open: "service", start: "service", stop: "service", restart: "service", renew: "service", rename: "change",
  checkout: "list", build: "build", test: "test", builds: "build", cancel_build: "build", propose: "propose", preview: "service",
};
/** A preview's ID (web/web_units_agent.go): status, logs, open and stop take it in place of a service's. */
const PREVIEW = "wp_";
/** The calls that read or stop a preview, rather than a service. */
const onPreview = (fields: Fields): boolean => text(fields.service_id).startsWith(PREVIEW) && ["status", "logs", "open", "stop"].includes(text(fields.action));
const ACTIONS = new Set(Object.keys(GLYPHS));

export interface WebServiceIdentity { glyph: ToolGlyphKind; verb: string; doing: string; target?: string }

/** What a call is called before anything came of it: the verb, and the service where the call names it. */
export function webServiceIdentity(args: unknown, name = ""): WebServiceIdentity {
  const fields = object(args), action = text(fields.action);
  const key = !ACTIONS.has(action) ? "other" : action === "builds" && typeof fields.step === "number" ? "buildOutput" : onPreview(fields) ? `preview_${action}` : action;
  const target = name || (onPreview(fields) ? "" : serviceNameOf(fields.service_id)) || fallbackName(fields);
  // What only the owner does is asked of them: its step has a verb of its own (agent/webServiceAsks.ts).
  const asked = askRowVerb(action);
  if (asked) return { glyph: action === "activate" ? "propose" : action === "create" ? "service" : "change", ...asked, ...(target ? { target } : {}) };
  // Backups, packages and what it asked for (web/web_units_manage.go).
  const managedStep = manageRowVerb(action);
  if (managedStep) return { ...managedStep, ...(target && action !== "requests" ? { target } : {}) };
  return {
    glyph: GLYPHS[action] ?? "service", verb: gt(`webServiceSteps.verb.${key}`), doing: gt(`webServiceSteps.doing.${key}`),
    ...(target && action !== "list" ? { target } : {}),
  };
}

/** The confirmation of a swap, named as a step: "换上 扩线原料". */
export function swapIdentity(args: unknown): WebServiceIdentity {
  const fields = object(args);
  return { glyph: "propose", verb: gt("webServiceSteps.verb.swap"), doing: gt("webServiceSteps.verb.swap"), ...(text(fields.name) ? { target: text(fields.name) } : {}) };
}

export interface StepOutcome {
  text: string;
  /** Only the icon and these words carry a colour (board 54): red for what did not pass, amber for what waits or did not start, the accent for what was kept as a request (board 60). */
  tone?: "bad" | "wait" | "accent";
}

/** What failed and how, for a build or a test that did not pass. */
function buildFailure(brief: BuildBrief): string {
  if (brief.state === "timed-out" || brief.error?.code === "BUILD_TIMEOUT") return gt("webServiceSteps.outcome.timedOut");
  if (brief.state === "cancelled") return gt("webServiceSteps.outcome.cancelled");
  // What was missing is why, not where it stopped (ui-details 60, F2): "缺 3 个依赖", never "编译没过".
  if (brief.missing?.length) { const n = brief.missing.length + (brief.missing_more ?? 0); return counted("outcome.missing", n); }
  const tests = brief.tests;
  if (tests && tests.failed > 0) return gt("webServiceSteps.outcome.testsFailed", { n: tests.failed });
  const step = brief.steps.find(one => one.state === "failed");
  if (step?.kind === "build") return gt("webServiceSteps.outcome.compileFailed");
  if (step?.kind === "test" || brief.error?.code === "TESTS_FAILED") return gt("webServiceSteps.outcome.testFailed");
  if (step?.kind === "source") return gt("webServiceSteps.outcome.sourceFailed");
  return gt("webServiceSteps.outcome.failed");
}

function testsPassed(tests: BriefTests): string {
  const all = tests.passed + tests.failed;
  if (!all) return gt("webServiceSteps.outcome.noTests");
  return gt(tests.skipped ? "webServiceSteps.outcome.testsSkipped" : "webServiceSteps.outcome.tests", { passed: tests.passed, all, skipped: tests.skipped });
}

/** A build or a test, by its brief. */
export function buildOutcome(brief: BuildBrief, purpose: "build" | "test"): StepOutcome {
  if (!briefOver(brief)) return { text: gt(purpose === "test" ? "webServiceSteps.outcome.testing" : "webServiceSteps.outcome.building") };
  if (brief.state === "cancelled") return { text: gt("webServiceSteps.outcome.cancelled") };
  if (brief.state !== "succeeded") return { text: buildFailure(brief), tone: "bad" };
  if (purpose === "test" && brief.tests) return { text: testsPassed(brief.tests) };
  return { text: gt(brief.reused ? "webServiceSteps.outcome.reused" : "webServiceSteps.outcome.passed") };
}

/** How a proposal ended, from what its call answered. */
export type ProposalEnd = "swapped" | "swapping" | "declined" | "pending" | "rolledBack" | "notRestored" | "notSwapped";
export function proposalEnd(reply: Fields): ProposalEnd | undefined {
  const state = text(reply.state);
  if (state === "declined") return "declined";
  if (state === "pending") return "pending";
  if (state !== "accepted") return undefined;
  const brief = briefOf(reply.build);
  if (!brief) return "swapped";
  if (brief.rollback) return brief.rollback.state === "restored" ? "rolledBack" : brief.rollback.state === "failed" ? "notRestored" : "swapping";
  if (!briefOver(brief)) return "swapping";
  return brief.state === "succeeded" ? "swapped" : "notSwapped";
}

/** A proposal that came to something: it was decided on, or left for its owner. */
export function proposalSettled(call: TimelineCall): boolean {
  return call.name === "web_service" && serviceAction(call.args) === "propose" && !!call.result && !call.result.is_error && !!proposalEnd(details(call)) && !!labelOf(details(call).service_version);
}

/** What the version a proposal is of is called, where the call or its card says. */
export function proposedVersion(call: TimelineCall): string {
  const card = object(call.gate?.args);
  return labelOf(details(call).service_version) || labelOf(card.service_version, card.service_version_label);
}

/**
 * What the row says after the service: how the step went, in a few words.
 * `waitingFor` is the line of a group conversation where someone else decides.
 */
export function webServiceOutcome(call: TimelineCall, waitingFor = ""): StepOutcome | undefined {
  const action = serviceAction(call.args);
  // A request of the owner says how they answered it.
  const asked = askStepOutcome(call);
  if (asked) return waitingFor && call.gate && !call.result ? { text: waitingFor, tone: "wait" } : asked;
  if (action === "propose" && call.gate) {
    const n = proposedVersion(call);
    return { text: n ? gt(waitingFor ? "webServiceSteps.outcome.waitingFor" : "webServiceSteps.outcome.awaiting", { n, who: waitingFor }) : waitingFor || gt("webServiceSteps.outcome.awaitingPlain"), tone: "wait" };
  }
  if (!call.result || call.inputInvalid) return undefined;
  if (call.result.is_error) return serviceError(call) ? { text: gt("webServiceSteps.outcome.failed"), tone: "bad" } : undefined;
  const reply = details(call);
  switch (action) {
    case "build":
    case "test": {
      const brief = briefOf(reply.build);
      return brief ? buildOutcome(brief, action) : undefined;
    }
    case "builds": {
      const brief = briefOf(reply.build);
      if (brief && typeof object(call.args).step !== "number") return buildOutcome(brief, brief.purpose === "test" ? "test" : "build");
      return Array.isArray(reply.builds) ? { text: gt("webServiceSteps.outcome.count", { n: reply.builds.length }) } : undefined;
    }
    case "checkout": {
      const n = labelOf(reply.service_version);
      return n ? { text: gt("webServiceSteps.outcome.version", { n }) } : undefined;
    }
    case "propose": {
      const n = labelOf(reply.service_version), end = proposalEnd(reply);
      if (!n || !end) return undefined;
      if (end === "rolledBack" || end === "notSwapped") return { text: gt("webServiceSteps.outcome.notStarted", { n }), tone: "wait" };
      if (end === "notRestored") return { text: gt("webServiceSteps.outcome.notStarted", { n }), tone: "bad" };
      if (end === "swapping") return { text: gt("webServiceSteps.outcome.swapping", { n }) };
      // Swapped, declined or left waiting: the line under the step says which, as it stands now.
      return { text: gt("webServiceSteps.outcome.version", { n }) };
    }
    case "list": {
      const listed = (Array.isArray(reply.services) ? reply.services.length : 0) + (Array.isArray(reply.standing_services) ? reply.standing_services.length : 0);
      return { text: gt("webServiceSteps.outcome.count", { n: listed }) };
    }
    case "preview":
      return previewOutcome(reply);
    case "status": {
      if (onPreview(object(call.args))) return previewOutcome(reply);
      const state = text(reply.state);
      return STATES[state] ? { text: gt(`webServicePanel.state.${STATES[state]}`), ...(state === "failed" || state === "interrupted" ? { tone: "bad" as const } : state === "degraded" ? { tone: "wait" as const } : {}) } : undefined;
    }
  }
  return undefined;
}
/**
 * How a preview does, from what a call answered: running, being built, not
 * started — or the newest change did not start while the one before still runs.
 */
export function previewOutcome(reply: Fields): StepOutcome | undefined {
  switch (text(reply.state)) {
    case "ready": return { text: gt("webServiceSteps.outcome.previewReady") };
    case "queued":
    case "building": return { text: gt("webServiceSteps.outcome.previewBuilding") };
    case "failed": return reply.ready === true ? { text: gt("webServiceSteps.outcome.previewStale"), tone: "wait" } : { text: gt("webServiceSteps.outcome.previewFailed"), tone: "bad" };
    case "inactive": return { text: gt("webServiceSteps.outcome.previewStopped") };
  }
  return undefined;
}
const STATES: Record<string, string> = {
  ready: "running", degraded: "unresponsive", reconciling: "unresponsive", preparing: "starting", starting: "starting",
  stopping: "stopping", stopped: "stopped", expired: "stopped", failed: "failed", interrupted: "failed", deleting: "deleting",
};

/** A build or a test that did not pass, and a swap that left nothing running: the step failed. */
export function webServiceFailed(call: TimelineCall): boolean {
  if (!call.result || call.result.is_error) return false;
  const action = serviceAction(call.args), brief = briefOf(details(call).build);
  if (action === "preview") return text(details(call).state) === "failed" && details(call).ready !== true;
  if (!brief) return false;
  if (action === "build" || action === "test") return brief.state === "failed" || brief.state === "timed-out";
  return action === "propose" && brief.rollback?.state === "failed";
}

/** The seconds the right edge of a build's row says: how long the build took, not how long the call waited. */
export function webServiceSeconds(call: TimelineCall): number | undefined {
  const action = serviceAction(call.args);
  if (action !== "build" && action !== "test") return undefined;
  const brief = briefOf(details(call).build);
  return brief && briefOver(brief) && brief.seconds !== undefined ? brief.seconds : undefined;
}

/** The standing services a turn opened or proposed a version of: each gets a card under the answer (board 54). */
export function cardServices(calls: readonly TimelineCall[]): string[] {
  const ids: string[] = [];
  for (const call of calls) {
    if (call.name !== "web_service" || !call.result || call.result.is_error) continue;
    const action = serviceAction(call.args);
    // Opening a preview is not opening the service: the preview has a card of its own (cardPreviews).
    if (action !== "propose" && action !== "open" || onPreview(object(call.args))) continue;
    const id = text(details(call).service_id) || call.service?.id || text(object(call.args).service_id);
    if (id.startsWith("wu_") && !ids.includes(id)) ids.push(id);
  }
  return ids;
}

/** A preview a turn started or looked at, with the copy it runs (board 54's card, for a preview). */
export interface PreviewRef { previewId: string; serviceId: string; projectRoot: string }

/**
 * The previews a turn started or opened, each once, as the latest call left
 * it: each gets a card under the answer, to open it or stop it. One the turn
 * stopped at the end has none.
 */
export function cardPreviews(calls: readonly TimelineCall[]): PreviewRef[] {
  const found = new Map<string, PreviewRef | null>();
  for (const call of calls) {
    if (call.name !== "web_service" || !call.result || call.result.is_error) continue;
    const args = object(call.args), action = text(args.action), reply = details(call);
    const id = text(reply.preview_id) || (onPreview(args) ? text(args.service_id) : "");
    if (!id.startsWith(PREVIEW)) continue;
    if (action === "stop") { found.delete(id); found.set(id, null); continue; }
    if (action !== "preview" && action !== "open") continue;
    const serviceId = text(reply.service_id), projectRoot = text(reply.project_root);
    if (!serviceId.startsWith("wu_") || !projectRoot) continue;
    found.delete(id);
    found.set(id, { previewId: id, serviceId, projectRoot });
  }
  return [...found.values()].filter((ref): ref is PreviewRef => !!ref);
}

/** What is drawn under a step before it is opened: a build's progress while it runs, why the step did not work, the tests that did not pass. */
export type ServiceNotes = "progress" | "reason" | "tests" | "";
export function webServiceNotes(call: TimelineCall): ServiceNotes {
  const action = serviceAction(call.args);
  if (!call.result) return call.running && !call.gate && (action === "build" || action === "test" || action === "propose") ? "progress" : "";
  if (serviceError(call)) return "reason";
  if (action === "build" || action === "test" || action === "builds" && typeof object(call.args).step !== "number") {
    const tests = briefOf(details(call).build)?.tests;
    if (tests && (tests.failed > 0 || tests.failures.length > 0)) return "tests";
  }
  return "";
}

/** A step under way whose progress a folded log keeps in view under its status line. */
export const webServiceWorking = (call: TimelineCall | undefined): boolean => !!call && call.name === "web_service" && webServiceNotes(call) === "progress";

// ── the card ────────────────────────────────────────────────────────────────

/** The question of a swap's card: "把“扩线原料”换成 v8.0.0 吗？" — or, where nothing was in use, whether to use it. */
export function swapTitle(args: unknown): string {
  const fields = object(args), n = labelOf(fields.service_version, fields.service_version_label), name = text(fields.name);
  if (!name) return gt("webServiceSteps.card.titleNameless", { n });
  return gt(version(fields.current_version) ? "webServiceSteps.card.title" : "webServiceSteps.card.titleFirst", { name, n });
}

/**
 * The facts under a swap's question: how many files it changes, and how its
 * tests went (board 54). `built`: the service has build steps, so tests that
 * ran say it was built too; the card itself does not say.
 */
export function swapFacts(args: unknown, built = false): { mark: "files" | "pass" | "fail" | "none"; text: string; tone?: "good" | "bad" }[] {
  const fields = object(args), files = object(fields.files);
  const changed = count(files.added) + count(files.modified) + count(files.deleted);
  const facts: { mark: "files" | "pass" | "fail" | "none"; text: string; tone?: "good" | "bad" }[] = [
    { mark: "files", text: changed ? counted("card.files", changed) : gt("webServiceSteps.card.sameFiles") },
  ];
  const tests = fields.tests && typeof fields.tests === "object" ? object(fields.tests) : undefined;
  if (!tests) return [...facts, { mark: "none", text: gt("webServiceSteps.card.untested") }];
  const passed = count(tests.passed), failed = count(tests.failed), state = text(tests.state);
  // A test that passed ran on what was built.
  if (passed && built) facts.push({ mark: "pass", text: gt("webServiceSteps.card.built"), tone: "good" });
  if (failed > 0) return [...facts, { mark: "fail", text: counted("card.testsFailed", failed), tone: "bad" }];
  if (state && state !== "succeeded") return [...facts, { mark: "fail", text: gt("webServiceSteps.card.testsBroken"), tone: "bad" }];
  return [...facts, { mark: "pass", text: gt("webServiceSteps.card.tests", { passed, all: passed + failed }), tone: "good" }];
}

/** A swap's card as a notification says it: in its own words (board 54); undefined for any other card. */
export const swapNotice = (tool: string | undefined, args: unknown): string | undefined =>
  tool === WEB_SERVICE_SWAP && args ? gt("webServiceSteps.card.notify", { title: swapTitle(args) }) : undefined;

/** A swap's card whose tests did not pass: Enter does not put it into use. */
export const swapAtRisk = (gate: PendingGate | undefined): boolean => gate?.tool === WEB_SERVICE_SWAP && swapFacts(gate.args).some(fact => fact.tone === "bad");

/**
 * Puts a swap's card on the propose call that asks it: the card has no call
 * ID of its own (web/web_services.go askWebServiceSwap). The call of the same
 * service, or the one propose under way. False where none is in view yet.
 */
export function adoptSwapGate(calls: readonly TimelineCall[], gate: PendingGate): boolean {
  const asking = calls.filter(call => call.name === "web_service" && serviceAction(call.args) === "propose" && !call.result && !call.gate);
  const id = text(object(gate.args).service_id);
  const call = asking.find(one => !!id && (one.service?.id || text(object(one.args).service_id)) === id) ?? (asking.length === 1 ? asking[0] : undefined);
  if (!call) return false;
  call.gate = gate;
  return true;
}

/** The row a swap's card stands on while its propose call is not in view: one made of the card. */
export function swapCall(gate: PendingGate): TimelineCall {
  const args = object(gate.args), id = text(args.service_id), name = text(args.name);
  return {
    callId: `swap:${gate.gate_id}`, name: "web_service", args: { action: "propose", ...(id ? { service_id: id } : {}) },
    running: true, orphaned: false, gate, ...(id || name ? { service: { ...(id ? { id } : {}), ...(name ? { name } : {}) } } : {}),
  };
}

/** A build or a test that did not pass for want of dependencies: its step opens by itself (ui-details 60, F2). */
export function webServiceMissing(call: TimelineCall): boolean {
  if (call.name !== "web_service" || !call.result || call.result.is_error) return false;
  const action = serviceAction(call.args);
  if (action !== "build" && action !== "test" && action !== "builds") return false;
  const brief = briefOf(details(call).build);
  return !!brief && briefOver(brief) && brief.state !== "succeeded" && !!brief.missing?.length;
}
