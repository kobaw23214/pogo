import { getLocale, gt, i18n } from "@/i18n";
import type { PendingGate } from "@/api/types";
import { memorySize, reasonOf } from "@/api/webServiceErrors";
import { languageName } from "@/components/web-services/model";
import { formatSize } from "./fileRows";
import type { TimelineCall } from "./timeline";
import type { ToolGlyphKind } from "./toolPresentation";
import { compareLabels, versionName, versionOf } from "@/components/web-services/versionLabel";

// What an Agent asks its owner to do to a standing service, on a card of its
// own (web/web_units_asks.go WebServiceRequestCard, webunit.AskCard): make one,
// start, stop or restart it, put one of its versions into use, rename it,
// change its settings, fill in one of its secrets. Plain functions over the
// card's arguments, so the card, the step it stands on and the notifications
// say the same; the card itself is GateCard.vue.

/** The card that asks the owner to let something be done to a service. */
export const WEB_SERVICE_REQUEST = "web-service-request";

export const ASK_KINDS = ["create", "start", "stop", "restart", "activate", "rename", "configure", "secret", "restore", "delete", "unset_secret"] as const;
export type AskKind = typeof ASK_KINDS[number];

// What the panel alone did before (webunit/asks_manage.go): put a data backup
// back, delete the service, take a secret's value away. Their words are in
// webServiceAskManage; the card is the same.
const MANAGE_KINDS: readonly string[] = ["restore", "delete", "unset_secret"];
const managed = (kind: string) => MANAGE_KINDS.includes(kind);
const manage = (key: string, params: Record<string, unknown> = {}) => gt(`webServiceAskManage.${key}`, params);
/** A moment the card names: "11/30 17:20". */
function when(iso: string): string {
  const at = new Date(iso);
  return iso && !Number.isNaN(at.getTime()) ? new Intl.DateTimeFormat(getLocale(), { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" }).format(at) : "";
}

/** One setting a change of settings changes: what it is, and what it would be. */
export interface AskSetting { field: string; name?: string; before: unknown; after: unknown; before_default?: boolean; after_default?: boolean }

/** A card's arguments, read as far as they can be: a field that is not there is empty. */
export interface AskCard {
  kind: AskKind | "";
  serviceId: string;
  name: string;
  message: string;
  state: string;
  running: boolean;
  current: number;
  profile: string;
  profileVersion: string;
  websiteId: string;
  agentName: string;
  quota?: { current: number; limit: number };
  version: number;
  /** What the version, and the one in use, are called (components/web-services/versionLabel.ts). */
  versionLabel: string;
  currentLabel: string;
  note: string;
  createdAt: string;
  outcome: string;
  files: number;
  newName: string;
  settings: AskSetting[];
  restarts: boolean;
  secret: string;
  secretSet: boolean;
  secretAt: string;
  /** A restore's backup. */
  backup?: { id: string; at: string; bytes: number; kind: string };
  /** What deleting the service deletes with it. */
  gone?: { versions: number; backups: number; data: boolean };
}

type Fields = Record<string, unknown>;
const object = (value: unknown): Fields => value && typeof value === "object" && !Array.isArray(value) ? value as Fields : {};
const text = (value: unknown): string => typeof value === "string" ? value.trim() : "";
const count = (value: unknown): number => typeof value === "number" && Number.isFinite(value) && value >= 0 ? value : 0;
/** What a version is called: its label where the card or reply says it, else what one numbered so is called. */
const labelOf = (value: unknown, label?: unknown): string => typeof label === "string" && label ? label : versionOf(value);

export function askCardOf(args: unknown): AskCard {
  const fields = object(args), files = object(fields.files), quota = object(fields.quota), backup = object(fields.backup), gone = object(fields.gone);
  const kind = text(fields.kind);
  return {
    kind: (ASK_KINDS as readonly string[]).includes(kind) ? kind as AskKind : "",
    serviceId: text(fields.service_id), name: text(fields.name), message: text(fields.message), state: text(fields.state),
    running: fields.running === true, current: count(fields.current_version),
    profile: text(fields.profile), profileVersion: text(fields.profile_version), websiteId: text(fields.website_id), agentName: text(fields.agent_name),
    ...(typeof quota.limit === "number" ? { quota: { current: count(quota.current), limit: count(quota.limit) } } : {}),
    version: count(fields.service_version), note: text(fields.note), createdAt: text(fields.created_at), outcome: text(fields.outcome),
    versionLabel: labelOf(fields.service_version, fields.service_version_label), currentLabel: labelOf(fields.current_version, fields.current_version_label),
    files: count(files.added) + count(files.modified) + count(files.deleted),
    newName: text(fields.new_name),
    settings: (Array.isArray(fields.settings) ? fields.settings : []).map(object).filter(row => text(row.field)).map(row => ({
      field: text(row.field), ...(text(row.name) ? { name: text(row.name) } : {}), before: row.before ?? null, after: row.after ?? null,
      ...(row.before_default === true ? { before_default: true } : {}), ...(row.after_default === true ? { after_default: true } : {}),
    })),
    restarts: fields.restarts === true, secret: text(fields.secret), secretSet: fields.secret_set === true, secretAt: text(fields.secret_updated_at),
    ...(text(backup.backup_id) ? { backup: { id: text(backup.backup_id), at: text(backup.created_at), bytes: count(backup.bytes), kind: text(backup.kind) } } : {}),
    ...(fields.gone && typeof fields.gone === "object" ? { gone: { versions: count(gone.versions), backups: count(gone.backups), data: gone.data === true } } : {}),
  };
}

const say = (key: string, params: Record<string, unknown> = {}) => gt(`webServiceAsk.${key}`, params);

/** Which way a switch of versions goes: back to an earlier one, on to a later one, or the one in use started again. */
function direction(card: AskCard): "back" | "forward" | "again" {
  if (!card.current || card.version === card.current) return "again";
  return card.version < card.current ? "back" : "forward";
}

/** A change of settings that turns on putting tested versions into use: the owner is asked less from then on. */
const turnsSwapOn = (card: AskCard) => card.kind === "configure" && card.settings.some(row => row.field === "swap_when_tested" && row.after === true);

/** The card's question: "重启“请假”吗？" */
export function askTitle(args: unknown): string {
  const card = askCardOf(args), name = card.name || say("unnamed");
  if (managed(card.kind)) return manage(`title.${card.kind}`, { name, secret: card.secret, at: when(card.backup?.at ?? "") });
  switch (card.kind) {
    case "create": return say(card.websiteId ? "title.keep" : "title.create", { name });
    case "activate": return say(`title.${direction(card)}`, { name, n: card.versionLabel });
    case "rename": return say("title.rename", { name, to: card.newName });
    case "configure": return say("title.configure", { name, n: card.settings.length });
    case "secret": return say(card.secretSet ? "title.secretReplace" : "title.secret", { name, secret: card.secret });
    case "": return say("title.other", { name });
  }
  return say(`title.${card.kind}`, { name });
}

/** One fact under the question, worked out by Pogo. Only the mark, and a fact that is bad news, carry a colour. */
export interface AskFact {
  mark: "now" | "info" | "files" | "pass" | "fail" | "restart" | "play" | "link" | "clock" | "agent" | "server";
  text: string;
  tone?: "good" | "bad" | "warn" | "off";
}

const STATES: Record<string, string> = {
  ready: "running", degraded: "unresponsive", reconciling: "unresponsive", preparing: "starting", starting: "starting",
  stopping: "stopping", stopped: "stopped", expired: "stopped", failed: "failed", interrupted: "failed", deleting: "deleting",
};
const DOTS: Record<string, AskFact["tone"]> = { running: "good", unresponsive: "warn", starting: "warn", stopping: "off", stopped: "off", failed: "bad", deleting: "off" };
function stateKey(card: AskCard): string {
  return STATES[card.state] ?? (card.running ? "running" : "stopped");
}

/** Spaces where a name in Latin letters meets Chinese or Japanese words: "挂在 Code Helper 上", "挂在代码讲解上". */
function spaced(text: string): string {
  return text.replace(/([\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}])([A-Za-z0-9])/gu, "$1 $2").replace(/([A-Za-z0-9])([\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}])/gu, "$1 $2");
}

/** The Agent a new service is for, in a sentence: "挂在代码讲解上". */
const onAgent = (card: AskCard) => card.agentName ? spaced(say("fact.onAgent", { agent: card.agentName })) : say("fact.onThisAgent");

/** The facts that decide it: how the service is now, and what doing it means (board 60). */
export function askFacts(args: unknown): AskFact[] {
  const card = askCardOf(args), facts: AskFact[] = [];
  const now = (n = card.currentLabel): AskFact => {
    const state = gt(`webServicePanel.state.${stateKey(card)}`);
    return { mark: "now", text: n ? say("fact.nowVersion", { state, n }) : say("fact.now", { state }), tone: DOTS[stateKey(card)] };
  };
  switch (card.kind) {
    case "create":
      // A new service from a skeleton shows its name, language and Agent as rows of its own (askCreate).
      if (card.websiteId) facts.push({ mark: "clock", text: say("fact.keepHere") }, { mark: "agent", text: onAgent(card) }, { mark: "link", text: say("fact.keep") });
      break;
    case "start":
      facts.push(now(), { mark: "play", text: card.current ? say("fact.startsVersion", { n: card.currentLabel }) : say("fact.starts") });
      break;
    case "stop":
      facts.push(now(), { mark: "link", text: say("fact.stop") });
      break;
    case "restart":
      facts.push(now(), { mark: "restart", text: say(card.running ? "fact.restart" : "fact.restartStopped") });
      break;
    case "activate": {
      facts.push(now());
      if (card.outcome === "failed" || card.outcome === "rolled-back") facts.push({ mark: "fail", text: say("fact.failedBefore", { n: card.versionLabel }), tone: "bad" });
      else if (card.outcome === "ready") facts.push({ mark: "pass", text: say("fact.ranBefore", { n: card.versionLabel }), tone: "good" });
      if (direction(card) !== "again") facts.push({ mark: "files", text: card.files ? say("fact.files", { n: card.files, current: card.currentLabel }) : say("fact.sameFiles", { current: card.currentLabel }) });
      break;
    }
    case "rename":
      facts.push({ mark: "link", text: say("fact.rename") }, { mark: "server", text: say("fact.renameEverywhere") });
      break;
    case "restore":
      facts.push(now());
      if (card.backup) facts.push({ mark: "clock", text: manage("fact.backup", { at: when(card.backup.at), size: formatSize(card.backup.bytes, getLocale()) }) });
      facts.push({ mark: "info", text: manage("fact.backupKept") });
      break;
    case "delete":
      facts.push(now());
      if (card.gone) facts.push({ mark: "fail", text: manage(card.gone.data ? "fact.gone" : "fact.goneNoData", { versions: card.gone.versions, backups: card.gone.backups }), tone: "bad" });
      break;
    case "unset_secret":
      if (card.secretSet) facts.push({ mark: "clock", text: manage("fact.secretSaved", { secret: card.secret, at: when(card.secretAt) }) });
      facts.push(now());
      break;
  }
  return facts;
}

/** A new service from a skeleton: what it is made of, and whose it is (board 60, G1). */
export function askCreate(args: unknown): { name: string; language: string; agent: string; quota: string } | undefined {
  const card = askCardOf(args);
  if (card.kind !== "create" || card.websiteId) return undefined;
  return {
    name: card.name,
    language: card.profile ? say("fact.language", { language: languageName(card.profile, card.profileVersion) }) : "",
    agent: card.agentName || gt("webServiceAsk.fact.onThisAgent"),
    quota: card.quota && card.quota.limit ? say("fact.quota", { n: card.quota.current + 1, limit: card.quota.limit }) : "",
  };
}

/** What a version to go to says of itself: "v5.0.0 的说明：" and its note. */
export function askVersionNote(args: unknown): { label: string; note: string } | undefined {
  const card = askCardOf(args);
  return card.kind === "activate" && card.note ? { label: say("versionNote", { n: card.versionLabel }), note: card.note } : undefined;
}

/** A setting as the card lists it: its name, what it is and what it would be; "（默认）" goes after a default in the secondary ink. */
export interface AskRow { label: string; before: string; beforeDefault: boolean; after: string; afterDefault: boolean; removed: boolean }

function settingValue(field: string, value: unknown): string {
  if (value === null || value === undefined) return say(field === "env" ? "value.unset" : "value.default");
  if (typeof value === "boolean") return say(value ? "value.on" : "value.off");
  if (typeof value === "number") {
    return field === "memory_mib" ? memorySize(value) : field === "cpus" ? say("value.cores", { n: value })
      : field === "start_timeout_seconds" ? say("value.seconds", { n: value }) : String(value);
  }
  return String(value) === "" ? say("value.empty") : String(value);
}

export function askSettingRows(args: unknown): AskRow[] {
  return askCardOf(args).settings.map(row => {
    const removed = row.field === "env" && (row.after === null || row.after === undefined);
    return {
      label: row.field === "env" ? say("setting.env", { name: row.name ?? "" }) : say(`setting.${["cpus", "memory_mib", "pids", "start_timeout_seconds", "swap_when_tested"].includes(row.field) ? row.field : "other"}`, { field: row.field }),
      before: settingValue(row.field, row.before), beforeDefault: !!row.before_default,
      after: removed ? say("value.removed") : settingValue(row.field, row.after), afterDefault: !removed && !!row.after_default, removed,
    };
  });
}

/** The line under the facts: what doing it does besides, red where it is the risk. */
export function askNote(args: unknown): { text: string; tone?: "bad" } | undefined {
  const card = askCardOf(args);
  if (card.kind === "delete") return { text: manage("note.delete"), tone: "bad" };
  if (card.kind === "restore" && card.restarts) return { text: manage("note.restore") };
  if (card.kind === "unset_secret" && card.restarts) return { text: manage("note.unsetRestart") };
  if (turnsSwapOn(card)) return { text: say("note.swapOn"), tone: "bad" };
  if ((card.kind === "configure" || card.kind === "secret") && card.restarts) return { text: say("note.restarts") };
  if (card.kind === "activate" && (card.outcome === "failed" || card.outcome === "rolled-back")) return { text: say("note.failedBefore"), tone: "bad" };
  if (card.kind === "activate" && direction(card) !== "again") return { text: say("note.back", { n: card.versionLabel }) };
  return undefined;
}

/** A switch to a version that did not start the last time, or settings that have the owner asked less: Enter does not answer yes. */
export function askRisky(args: unknown): boolean {
  const card = askCardOf(args);
  // Deleting a service and putting a backup back cannot be taken back by the card: Enter does not answer yes.
  return card.kind === "delete" || card.kind === "restore" || card.kind === "activate" && (card.outcome === "failed" || card.outcome === "rolled-back") || turnsSwapOn(card);
}

/** The answers' own words: "重启" and "先不重启", "退回 v5.0.0" and "先不换"; a restart's third, "重启，以后不用问". */
export function askAnswers(args: unknown): { allow: string; allowAnyway: string; reject: string; always?: string } {
  const card = askCardOf(args);
  if (managed(card.kind)) {
    const key = card.kind === "unset_secret" && card.restarts ? "unset_secretRestart" : card.kind;
    return { allow: manage(`answer.${key}`), allowAnyway: manage(`anyway.${card.kind}`), reject: manage(`decline.${card.kind}`) };
  }
  let key: string = card.kind || "other";
  if (card.kind === "create" && card.websiteId) key = "keep";
  if (card.kind === "activate") key = direction(card);
  if ((card.kind === "configure" || card.kind === "secret") && card.restarts) key = `${card.kind}Restart`;
  const decline = card.kind === "create" && card.websiteId ? "keep" : card.kind || "other";
  return {
    allow: say(`answer.${key}`, { n: card.versionLabel }), allowAnyway: say(turnsSwapOn(card) ? "answer.anywayOn" : "answer.anyway"), reject: say(`decline.${decline}`),
    ...(card.kind === "restart" && card.serviceId ? { always: say("answer.restartAlways") } : {}),
  };
}

/** The line under the composer while the card waits: its own keys and words (board 60, 键盘与读屏). */
export function askHint(args: unknown, n: number): string {
  const card = askCardOf(args), words = askAnswers(args);
  const key = card.kind === "secret" ? "hint.secret" : askRisky(args) ? "hint.risky" : "hint.plain";
  return i18n.global.t(`webServiceAsk.${key}`, { n, allow: words.allow, reject: words.reject }, Math.max(n, 1));
}

/** The card as a notification says it. */
export const askNotice = (tool: string | undefined, args: unknown): string | undefined =>
  tool === WEB_SERVICE_REQUEST && args ? say("notify", { title: askTitle(args) }) : undefined;

/** The card's step, named: "重启 请假". */
export function askIdentity(args: unknown): { glyph: ToolGlyphKind; verb: string; doing: string; target?: string } {
  const card = askCardOf(args), kind = card.kind || "other";
  const glyph: ToolGlyphKind = kind === "activate" ? "propose" : kind === "rename" || kind === "configure" || kind === "secret" || managed(kind) ? "change" : "service";
  const target = card.name;
  const words = managed(kind) ? manage : say;
  return { glyph, verb: words(`verb.${kind}`), doing: words(`doing.${kind}`), ...(target ? { target } : {}) };
}

/** The steps of an Agent's own management of a service that ask nobody: "查看备份 请假", "导出服务包 请假". */
export function manageRowVerb(action: string): { glyph: ToolGlyphKind; verb: string; doing: string } | undefined {
  if (!["backups", "backup", "export", "requests", "versions", "diff"].includes(action)) return undefined;
  return { glyph: ["backups", "requests", "versions", "diff"].includes(action) ? "list" : "service", verb: manage(`verb.${action}`), doing: manage(`doing.${action}`) };
}

/** The tool's action that asks for each kind: they are named alike. */
const actionOf = (card: AskCard): string => card.kind;

/**
 * Puts a request's card on the web_service call that asked for it: the card
 * has no call ID of its own. The call of that action on the same service, or
 * the one call of that action under way. False where none is in view yet.
 */
export function adoptAskGate(calls: readonly TimelineCall[], gate: PendingGate): boolean {
  const card = askCardOf(gate.args), action = actionOf(card);
  if (!action) return false;
  const asking = calls.filter(call => call.name === "web_service" && text(object(call.args).action) === action && !call.result && !call.gate);
  const call = asking.find(one => !!card.serviceId && (one.service?.id || text(object(one.args).service_id)) === card.serviceId) ?? (asking.length === 1 ? asking[0] : undefined);
  if (!call) return false;
  call.gate = gate;
  return true;
}

/** The row a request's card stands on while its call is not in view: one made of the card. */
export function askCall(gate: PendingGate): TimelineCall {
  const card = askCardOf(gate.args);
  return {
    callId: `ask:${gate.gate_id}`, name: "web_service", args: { action: actionOf(card) || "status", ...(card.serviceId ? { service_id: card.serviceId } : {}) },
    running: true, orphaned: false, gate, ...(card.serviceId || card.name ? { service: { ...(card.serviceId ? { id: card.serviceId } : {}), ...(card.name ? { name: card.name } : {}) } } : {}),
  };
}

/** How a secret's value is stored: the owner's own route for it (webUnitsApi.setSecret). */
export type SecretSaver = (unit: string, name: string, value: string) => Promise<unknown>;

/**
 * Stores the value typed on a secret's card, before the card is answered: the
 * value goes to the service's secrets and nowhere else, and the answer that
 * follows carries nothing but yes. "empty" when nothing was typed; the reason
 * when it was refused, and then the card is not answered.
 */
export async function storeAskedSecret(secret: { unit: string; name: string }, value: string, save: SecretSaver): Promise<"stored" | "empty" | { failed: unknown }> {
  if (!value) return "empty";
  try {
    await save(secret.unit, secret.name, value);
    return "stored";
  } catch (cause) {
    return { failed: cause };
  }
}

// ── the step that asked ─────────────────────────────────────────────────────

/** The actions that are only ever requests; start, stop, restart and rename are a website's too. */
export const ASK_ONLY_ACTIONS = ["create", "activate", "configure", "secret", "restore", "delete", "unset_secret"] as const;

/** A web_service call that asks the owner: one of the requests' own actions, or a website's naming a standing service. */
export function asksOwner(args: unknown): boolean {
  const fields = object(args), action = text(fields.action);
  return (ASK_ONLY_ACTIONS as readonly string[]).includes(action) || ["start", "stop", "restart", "rename"].includes(action) && text(fields.service_id).startsWith("wu_");
}

/** What a request-only action's step is called: "新建服务 请假", "改设置 请假". */
export function askRowVerb(action: string): { verb: string; doing: string } | undefined {
  if (!(ASK_ONLY_ACTIONS as readonly string[]).includes(action)) return undefined;
  const words = managed(action) ? manage : say;
  return { verb: words(`verb.${action}`), doing: words(`doing.${action}`) };
}

/** How a request's step went (board 60's table): from what the host answered (web/web_units_asks.go askReceipt). `kept` is the request it waits as, where nobody could be asked. */
export interface AskOutcome { text: string; tone?: "bad" | "wait" | "accent"; kept?: string }

/** The kind a call asks for, as the table names it: keeping a conversation's website is a new service of its own. */
function askedKind(args: unknown): string {
  const fields = object(args), action = text(fields.action);
  return action === "create" && text(fields.service_id).startsWith("ws_") ? "keep" : action;
}
const KINDS = ["create", "keep", "start", "stop", "restart", "activate", "rename", "configure", "secret"];
const kindKey = (kind: string) => KINDS.includes(kind) ? kind : "other";

/** How many settings a change of settings asked for. */
function settingsAsked(args: unknown): number {
  const settings = object(object(args).settings);
  return Object.keys(object(settings.env)).length + Object.keys(object(settings.resources)).length + (settings.swap_when_tested === undefined ? 0 : 1);
}

/** Why a request could not be made, where the page has words for it: "没提成：到上限了（10 / 10）". */
function refusedOutcome(call: TimelineCall): AskOutcome {
  const error = object(object(call.result?.details).error), code = text(error.code), more = object(error.details);
  let reason = "";
  if (code === "QUOTA_EXCEEDED" && text(more.scope) === "services") reason = say("refused.quota", { current: count(more.current), limit: count(more.limit) });
  else if (code === "PERMISSION_DENIED" && text(more.role) === "editor") reason = say("refused.editor");
  else if (code) reason = reasonOf(code, more);
  return { text: reason ? say("refused.because", { reason }) : say("refused.plain"), tone: "bad" };
}

export function askStepOutcome(call: TimelineCall): AskOutcome | undefined {
  if (call.name !== "web_service" || !asksOwner(call.args)) return undefined;
  if (call.gate && !call.result) return { text: say("outcome.waiting"), tone: "wait" };
  if (!call.result) return undefined;
  if (call.result.is_error) return refusedOutcome(call);
  const args = object(call.args), reply = object(call.result.details), answer = text(reply.answer);
  // The version asked for by what it is called: the Agent names it so, a call from before labels by its number.
  const kind = askedKind(call.args), key = kindKey(kind), n = versionOf(args.service_version) || versionOf(reply.service_version);
  if (managed(kind)) {
    switch (answer) {
      case "declined": return { text: manage(`declined.${kind}`), tone: "wait" };
      case "undecided": return { text: say("outcome.undecided"), tone: "wait" };
      case "unneeded": return { text: kind === "unset_secret" ? manage("unneeded.unset_secret") : say("unneeded.other") };
      case "accepted": return text(reply.reason) ? { text: manage(`failed.${kind}`), tone: "bad" } : { text: manage(`outcome.${kind}`, { secret: text(reply.secret) || text(args.secret) }) };
    }
    return undefined;
  }
  switch (answer) {
    case "pending": return { text: kind === "activate" ? say("outcome.keptVersion", { n }) : say("outcome.kept"), tone: "accent", ...(text(reply.request_id) ? { kept: text(reply.request_id) } : {}) };
    case "declined": return { text: say(`declined.${key === "keep" ? "keep" : key}`), tone: "wait" };
    case "undecided": return { text: say("outcome.undecided"), tone: "wait" };
    case "unneeded": return { text: say(`unneeded.${["start", "stop", "activate", "rename", "configure"].includes(kind) ? kind : "other"}`) };
    case "allowed": return { text: say("outcome.allowed") };
    case "accepted": break;
    default: return undefined;
  }
  if (text(reply.reason)) return { text: say(`failed.${key}`), tone: "bad" };
  if (kind === "secret" && reply.filled !== true) return { text: say("outcome.notFilled"), tone: "wait" };
  const restarted = reply.restarted === true;
  switch (kind) {
    case "activate": {
      const card = object(call.gate?.args), current = count(card.current_version) ? labelOf(card.current_version, card.current_version_label) : "";
      return { text: say(current && n === current ? "outcome.again" : current && compareLabels(n, current) < 0 ? "outcome.back" : "outcome.forward", { n }) };
    }
    case "rename": return { text: say("outcome.rename", { to: text(args.display_name) || text(reply.name) }) };
    case "configure": return { text: say(restarted ? "outcome.configureRestart" : "outcome.configure", { n: settingsAsked(call.args) }) };
    case "secret": return { text: say("outcome.secret", { secret: text(reply.secret) || text(args.secret) }) };
  }
  return { text: say(`outcome.${KINDS.includes(kind) ? kind : "done"}`) };
}

/** A request that waits for its owner because nobody could be asked: what came of it is a line of its own after the step. */
export function askKept(call: TimelineCall): boolean {
  if (call.name !== "web_service" || !asksOwner(call.args) || !call.result || call.result.is_error) return false;
  const reply = object(call.result.details);
  return text(reply.answer) === "pending" && !!text(reply.request_id);
}

/** What a request kept for its owner came to since: "后来重启了 · 11 月 27 日 09:10", "不用再定了：服务已经自己恢复了". Undefined while it waits. */
export function askLater(kept: { kind: string; state: string; reason?: string; decided_at?: string; service_version?: number; service_version_label?: string }, when: (iso: string) => string): { text: string; tone: "good" | "plain" } | undefined {
  const at = kept.decided_at ? when(kept.decided_at) : "";
  const stamp = (what: string) => at ? say("later.when", { what, time: at }) : what;
  switch (kept.state) {
    case "accepted": return { text: stamp(say(`later.${KINDS.includes(kept.kind) && kept.kind !== "keep" ? kept.kind : "other"}`, { n: versionName(kept.service_version_label, kept.service_version) })), tone: "good" };
    case "declined": return { text: stamp(say("later.declined")), tone: "plain" };
    case "stale": case "seen": case "superseded":
      return { text: say("later.stale", { reason: staleReason(kept.state === "superseded" ? "superseded" : kept.reason ?? "") }), tone: "plain" };
  }
  return undefined;
}

/** Why a request is of no use any more (webunit/asked.go Stale…), in words. */
export function staleReason(reason: string): string {
  return say(`stale.${["gone", "running", "stopped", "restarted", "recovered", "renamed", "reconfigured", "filled", "again", "superseded"].includes(reason) ? reason : "other"}`);
}
