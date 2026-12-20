import { replacementLines } from "./editPreview";
export { replacementLines } from "./editPreview";
import type { PendingGate, RuleOption, RuleSpec } from "@/api/types";
import { gt } from "@/i18n";
import { swapFacts, swapTitle, WEB_SERVICE_SWAP } from "./webServiceSteps";
import { askAnswers, askCardOf, askCreate, askFacts, askNote, askRisky, askSettingRows, askTitle, askVersionNote, WEB_SERVICE_REQUEST, type AskFact, type AskRow } from "./webServiceAsks";
import { versionName } from "@/components/web-services/versionLabel";

// What a confirmation card shows, worked out from the call itself.
//
// The card used to print the call's arguments as JSON, which asks a person to
// read a wire format before deciding. A decision needs three things instead: a
// question in plain words, the thing being decided — the command, the change
// to the file, the service being started — and nothing else. This module turns
// a pending gate into exactly that, as data, so the card is only layout and
// the wording is testable without mounting anything.

export interface GateSegment { text: string; risky: boolean }
export interface GateDiffLine { sign: "+" | "-" | " "; text: string; no?: number }
export interface GateField { label: string; value: string; mono?: boolean }

export type GateBody =
  | { kind: "command"; command: string; segments: GateSegment[]; workdir?: string }
  | { kind: "change"; path: string; lines: GateDiffLine[]; added: number; removed: number; hidden: number }
  | { kind: "fields"; rows: GateField[] }
  /** Whether to put a proposed version of a Web service into use (board 54): what it changes, in a line, and three facts. */
  | { kind: "swap"; message: string; facts: GateFact[] }
  /**
   * What an Agent asks the owner to do to a Web service (agent/webServiceAsks.ts):
   * the Agent's line, the facts, each setting as it is and would be, the version's
   * own note, and the secret to fill in, whose value goes from the card to the
   * service's secrets and nowhere else.
   */
  | {
    kind: "ask"; message: string; facts: AskFact[]; settings: AskRow[]; versionNote?: { label: string; note: string };
    /** A new service from a skeleton: its name, which the owner may change on the card, its language and Agent. */
    create?: { name: string; language: string; agent: string; quota: string };
    secret?: { unit: string; name: string; set: boolean };
    note?: { text: string; tone?: "bad" };
    changes: boolean; unit: string; name: string;
  };

/** One fact of a swap: how many files, how the tests went. Only the mark and a fact that is bad news carry a colour. */
export interface GateFact { mark: "files" | "pass" | "fail" | "none" | "now" | "info"; text: string; tone?: "good" | "bad" }

export interface GateSummary {
  /** Which glyph leads the title; a swap's title stands alone (board 54). */
  icon: "command" | "change" | "service" | "delete" | "delegate" | "tool" | "none";
  /** A question, in the reader's words. */
  title: string;
  body: GateBody;
  /** One line under the body: where it runs, or why it is flagged. */
  note?: string;
  /** Set when the call matched a danger pattern: Enter refuses, nothing is remembered. */
  risky: boolean;
  riskNote?: string;
  /** What "do not ask again" would grant, absent when nothing may be remembered. */
  remember?: { scope: "tool" | "command"; label: string };
  /**
   * The allow rules "以后都允许" can save for this Agent, in every
   * conversation: this exact command, and a prefix that covers it when the
   * server offers one. Absent or empty when nothing may be saved.
   */
  rules?: { rule: RuleSpec; label: string }[];
  /**
   * The "always deny" rules a refusal can save, in the same words: offered
   * for a risky call too, since a deny rule only narrows. Absent or empty
   * when none may be saved.
   */
  denies?: { rule: RuleSpec; label: string }[];
  /** Why the model asks to run outside the conversation's boundary, in its words. */
  escalate?: string;
  /** What the command sends off this machine. */
  outboundNote?: string;
  /** Why it asks, when outside content the conversation read is the reason. */
  externalNote?: string;
  /** What the editor edits: the command text, or the arguments as a whole. */
  rewrite?: "command" | "arguments";
  /** The answers' own words, where they are not allowing and refusing: "换上第 8 版", "仍然换上", "先不换"; a restart's third, "重启，以后不用问". */
  answers?: { allow: string; allowAnyway: string; reject: string; always?: string };
  /** What else the card offers under "更多", beside what gateMoreItems makes of the rest. */
  offers?: { key: string; label: string; description?: string }[];
}

/** The choices under "以后都允许", in the card's words: "这条命令", "所有 go test … 命令". */
function ruleChoices(options: readonly RuleOption[] | undefined): NonNullable<GateSummary["rules"]> {
  return (options ?? []).filter(option => option && (option.kind === "exact" || option.kind === "prefix")).map(option => {
    const { label, ...rule } = option;
    return { rule, label: option.kind === "prefix" ? gt("gateCard.rulePrefix", { prefix: label || (option.prefix ?? []).join(" ") }) : gt("gateCard.ruleExact") };
  });
}

/** The most lines of a change the card lays out; the rest is counted. */
export const GATE_DIFF_LIMIT = 200;

const record = (value: unknown): Record<string, unknown> =>
  value && typeof value === "object" && !Array.isArray(value) ? value as Record<string, unknown> : {};
const text = (value: unknown): string => typeof value === "string" ? value : "";
const baseName = (path: string): string => path.replace(/[\\/]+$/, "").split(/[\\/]/).pop() || path;

/** Split a command so the parts that matched a danger pattern can be marked. */
export function riskySegments(command: string, patterns: readonly string[] = []): GateSegment[] {
  const wanted = patterns.map(p => p.trim()).filter(Boolean);
  if (!command || !wanted.length) return command ? [{ text: command, risky: false }] : [];
  // Longest first, so "git push --force" wins over a shorter pattern inside it.
  const source = [...wanted].sort((a, b) => b.length - a.length).map(p => p.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("|");
  const out: GateSegment[] = [];
  let at = 0;
  for (const match of command.matchAll(new RegExp(source, "gi"))) {
    const start = match.index ?? 0;
    if (!match[0]) continue;
    if (start > at) out.push({ text: command.slice(at, start), risky: false });
    out.push({ text: match[0], risky: true });
    at = start + match[0].length;
  }
  if (at < command.length) out.push({ text: command.slice(at), risky: false });
  return out;
}

function splitLines(value: string): string[] {
  if (value === "") return [];
  const lines = value.split("\n");
  // A file that ends with a newline has no extra empty last line.
  if (lines[lines.length - 1] === "") lines.pop();
  return lines;
}

function clip(lines: GateDiffLine[]): { lines: GateDiffLine[]; hidden: number } {
  return lines.length > GATE_DIFF_LIMIT ? { lines: lines.slice(0, GATE_DIFF_LIMIT), hidden: lines.length - GATE_DIFF_LIMIT } : { lines, hidden: 0 };
}

/** A whole file being written: every line is new, numbered from one. */
export function writeLines(content: string): GateDiffLine[] {
  return splitLines(content).map((line, index) => ({ sign: "+", text: line, no: index + 1 }));
}

// A value written for reading: no braces, no quotes, nesting as indentation.
function plain(value: unknown, depth = 0): string {
  const pad = "  ".repeat(depth);
  if (value === null || value === undefined) return "";
  if (typeof value === "string") return value;
  if (typeof value === "number" || typeof value === "boolean") return String(value);
  if (Array.isArray(value)) {
    if (value.every(item => item === null || ["string", "number", "boolean"].includes(typeof item))) return value.map(item => String(item ?? "")).join(depth ? ", " : "\n");
    return value.map(item => `${pad}- ${plain(item, depth + 1).trimStart()}`).join("\n");
  }
  return Object.entries(value as Record<string, unknown>)
    .filter(([, item]) => item !== null && item !== undefined && item !== "")
    .map(([key, item]) => {
      const nested = item !== null && typeof item === "object";
      return nested ? `${pad}${key}:\n${plain(item, depth + 1)}` : `${pad}${key}: ${plain(item, depth + 1)}`;
    }).join("\n");
}

// Arguments people recognise get a word; the rest keep the name the tool gave them.
const KNOWN_FIELDS = ["path", "command", "url", "query", "action", "name", "task", "title", "content", "text", "id", "ids", "file", "pattern", "workdir", "server", "tool", "message", "description", "schedule", "target"];
function fieldLabel(key: string): string {
  return KNOWN_FIELDS.includes(key) ? gt(`gateCard.fields.${key}`) : key;
}
const MONO_FIELDS = new Set(["path", "command", "url", "file", "pattern", "workdir", "id", "ids", "start_argv", "build_argv", "project_root", "health_path", "service_id"]);

/** Every argument as a labelled line, in the order the call gave them. */
export function argumentFields(args: unknown, skip: readonly string[] = []): GateField[] {
  if (typeof args === "string") return args.trim() ? [{ label: gt("gateCard.fields.arguments"), value: args, mono: true }] : [];
  return Object.entries(record(args))
    .filter(([key, value]) => !skip.includes(key) && value !== null && value !== undefined && value !== "" && !(Array.isArray(value) && !value.length))
    .map(([key, value]) => ({ label: fieldLabel(key), value: plain(value), mono: MONO_FIELDS.has(key) || (value !== null && typeof value === "object" && !Array.isArray(value)) }));
}

/**
 * Where a command runs, from the conversation's workspace (the folder it works
 * in): "" for the workspace itself, a path inside it, or the path as given when
 * it is outside (walkthrough 14). Never the workspace folder's own name — in
 * account mode that is the account's id ("230ef76db8fdc6f7").
 */
export function runsFrom(workdir: string, cwd: string): string {
  const base = cwd.trim().replace(/\/+$/, "");
  let dir = workdir.trim();
  if (dir.length > 1) dir = dir.replace(/\/+$/, "");
  if (dir.startsWith("/")) {
    if (base && dir === base) return "";
    if (!base || !dir.startsWith(`${base}/`)) return dir;
    dir = dir.slice(base.length + 1);
  }
  dir = dir.replace(/^(?:\.\/)+/, "");
  return dir === "." ? "" : dir;
}

const SERVICE_TITLES: Record<string, string> = { start: "askServiceStart", stop: "askServiceStop", restart: "askServiceRestart", delete: "askServiceDelete" };

/**
 * summarizeGate turns one pending confirmation into what its card shows.
 * `toolName` is the tool's display name (agent/toolIdentity.ts); `canRemember`
 * is false where a grant may not be kept at all — a subagent's call, a group
 * conversation. `cwd` is the conversation's working directory, named on a
 * command's card when the command does not pick one of its own. `canDeny` is
 * false where no rule may be saved at all (a group conversation); a
 * subagent's call may still be denied for good.
 */
export function summarizeGate(gate: PendingGate, toolName: string, canRemember = true, cwd = "", canDeny = canRemember, service?: { name?: string; builds?: boolean }): GateSummary {
  const args = record(gate.args);
  const patterns = gate.danger ?? [];
  const risky = patterns.length > 0;
  const riskNote = risky ? gt("gateCard.riskNote", { patterns: patterns.join(gt("gateCard.listSeparator")) }) : undefined;
  const remember = (scope: "tool" | "command", label: string) => canRemember && !risky ? { scope, label } : undefined;
  const rememberTool = remember("tool", gt("gateCard.rememberTool", { tool: toolName }));
  // One answer for both tools that change files (web/gate.go grants both).
  const rememberFiles = remember("tool", gt("gateCard.rememberFiles"));

  // A version an Agent proposed for a Web service (board 54): put into use or not, and nothing to remember.
  if (gate.tool === WEB_SERVICE_SWAP) {
    // What the version is called (versionLabel.ts): the card says, one from before labels gives its number.
    const n = typeof args.service_version_label === "string" && args.service_version_label ? args.service_version_label : versionName(undefined, typeof args.service_version === "number" ? args.service_version : 0);
    const facts = swapFacts(args, service?.builds === true);
    return {
      icon: "none", risky: facts.some(fact => fact.tone === "bad"), title: swapTitle(args),
      body: { kind: "swap", message: text(args.message), facts },
      answers: { allow: gt("webServiceSteps.card.accept", { n }), allowAnyway: gt("webServiceSteps.card.acceptAnyway"), reject: gt("webServiceSteps.card.decline") },
    };
  }

  // What an Agent asks its owner to do to a Web service: answered with its own words, and nothing to remember.
  if (gate.tool === WEB_SERVICE_REQUEST) {
    const card = askCardOf(args);
    const note = askNote(args), versionNote = askVersionNote(args), create = askCreate(args);
    return {
      icon: "none", risky: askRisky(args), title: askTitle(args),
      body: {
        kind: "ask", message: card.message, facts: askFacts(args), settings: askSettingRows(args),
        ...(versionNote ? { versionNote } : {}), ...(create ? { create } : {}), ...(note ? { note } : {}),
        ...(card.kind === "secret" && card.secret && card.serviceId ? { secret: { unit: card.serviceId, name: card.secret, set: card.secretSet } } : {}),
        changes: card.kind === "activate" && card.files > 0, unit: card.serviceId, name: card.name,
      },
      answers: askAnswers(args),
    };
  }

  if (gate.tool === "project_git" && args.action === "commit") {
    const paths = Array.isArray(args.paths) ? args.paths.filter((p): p is string => typeof p === "string") : [];
    const dir = text(args.dir);
    return {
      icon: "change", risky, riskNote, title: gt("projectGit.askCommit"),
      body: { kind: "fields", rows: [
        { label: gt("gateCard.fields.workdir"), value: dir && dir !== "." ? dir : gt("projectGit.rootFolder") },
        { label: gt("projectGit.commitMessage"), value: text(args.message) },
        { label: gt("projectGit.fileCount", { n: paths.length }), value: paths.join("\n"), mono: true },
      ] },
      note: gt("projectGit.localOnly"),
    };
  }

  if (gate.tool === "bash") {
    const command = text(args.command);
    const workdir = text(args.workdir).trim();
    // Where it runs, from the workspace: the directory the command names, else
    // the workspace's root. Nothing known, nothing claimed.
    const where = workdir || cwd.trim() ? runsFrom(workdir, cwd) : undefined;
    // A request to leave the conversation's boundary: the card asks that, and
    // shows the reason the model gave. Nothing about it can be remembered
    // (the server ignores it), so the card does not offer to.
    const escalate = text(args.escalate).trim();
    const outbound = (gate.outbound ?? []).filter(part => typeof part === "string" && part.trim());
    // A card a saved "always ask" rule raised: not asking again, here or for
    // good, would not hold — the rule asks first — so neither is offered.
    const asks = !!gate.ask_rule;
    return {
      icon: "command", risky, riskNote,
      title: gt(risky ? "gateCard.askRiskyCommand" : escalate ? "gateCard.askEscalate" : "gateCard.askCommand"),
      body: { kind: "command", command, segments: riskySegments(command, patterns), ...(workdir ? { workdir } : {}) },
      note: where === undefined ? undefined : where ? gt("gateCard.runsIn", { dir: where }) : gt("gateCard.runsInRoot"),
      remember: escalate || asks ? undefined : remember("command", gt("gateCard.rememberCommand")),
      rules: escalate || risky || asks || !canRemember ? [] : ruleChoices(gate.rule_options),
      denies: canDeny ? ruleChoices(gate.deny_options) : [],
      ...(escalate ? { escalate } : {}),
      ...(outbound.length ? { outboundNote: gt("gateCard.outboundNote", { parts: outbound.join(gt("gateCard.listSeparator")) }) } : {}),
      // "不用问" would have run it; the conversation has read outside content since.
      ...(gate.external?.kind === "command" ? { externalNote: gt("gateCard.externalCommandNote") } : {}),
      rewrite: "command",
    };
  }

  if (gate.tool === "write" && typeof args.path === "string" && typeof args.content === "string") {
    const all = writeLines(args.content);
    return {
      icon: "change", risky, riskNote,
      title: gt("gateCard.askWrite", { name: baseName(args.path) }),
      body: { kind: "change", path: args.path, added: all.length, removed: 0, ...clip(all) },
      remember: rememberFiles,
    };
  }

  if (gate.tool === "edit" && typeof args.path === "string") {
    const all: GateDiffLine[] = [];
    for (const edit of Array.isArray(args.edits) ? args.edits : [args]) {
      const { oldText, newText } = record(edit);
      if (typeof oldText !== "string" || typeof newText !== "string") continue;
      // A gap between two replacements in the same file.
      if (all.length) all.push({ sign: " ", text: "⋯" });
      all.push(...replacementLines(oldText, newText));
    }
    if (all.length) {
      return {
        icon: "change", risky, riskNote,
        title: gt("gateCard.askEdit", { name: baseName(args.path) }),
        body: { kind: "change", path: args.path, added: all.filter(line => line.sign === "+").length, removed: all.filter(line => line.sign === "-").length, ...clip(all) },
        remember: rememberFiles,
      };
    }
  }

  if (gate.tool === "web_service") {
    const action = text(args.action);
    // A standing service is named as its owner knows it, not by its ID.
    const name = text(args.display_name) || text(args.name) || service?.name || text(args.service_id);
    // An Agent's preview of its copy (F1): named after the service, or the copy's folder.
    const previewing = action === "preview" || text(args.service_id).startsWith("wp_") && ["open", "stop"].includes(action);
    if (previewing) {
      const named = service?.name || text(args.project_root) || gt("webServiceSteps.verb.preview");
      const key = action === "preview" ? "askPreview" : action === "open" ? "askPreviewOpen" : "askPreviewStop";
      return {
        icon: "service", risky, riskNote,
        title: gt(`gateCard.${key}`, { name: named }),
        body: { kind: "fields", rows: argumentFields(args, ["action", "operation_id"]) },
        ...(action !== "stop" ? { note: gt(action === "preview" ? "gateCard.previewNote" : "gateCard.previewOpenNote") } : {}),
        remember: rememberTool,
        rewrite: "arguments",
      };
    }
    if (action === "open" && text(args.service_id).startsWith("wu_")) {
      // The address of a standing service, which opens it until its next
      // generation. Asked each time: nothing on this card is remembered
      // (web/policy.go handsOutAddress).
      return {
        icon: "service", risky, riskNote,
        title: gt("gateCard.askServiceOpen", { name }),
        body: { kind: "fields", rows: argumentFields(args, ["action", "operation_id"]) },
        note: gt("gateCard.serviceOpenNote"),
        rewrite: "arguments",
      };
    }
    return {
      icon: "service", risky, riskNote,
      title: gt(`gateCard.${SERVICE_TITLES[action] ?? "askServiceChange"}`, { name }),
      body: { kind: "fields", rows: argumentFields(args, ["action", "operation_id"]) },
      remember: rememberTool,
      rewrite: "arguments",
    };
  }

  const fields = argumentFields(gate.args);
  // Fetching an address nobody gave, after the conversation read outside
  // content. What can be remembered is the host, and the server reads this
  // card's "do not ask again" as exactly that (web/gate.go).
  if (gate.tool === "web_fetch" && gate.external?.kind === "address") {
    const host = (gate.external.host ?? "").trim();
    return {
      icon: "tool", risky, riskNote,
      title: host ? gt("gateCard.askFetchAddress", { host }) : gt("gateCard.askFetchAddressBare"),
      body: { kind: "fields", rows: fields },
      externalNote: gt("gateCard.externalAddressNote"),
      remember: host ? remember("tool", gt("gateCard.rememberHost", { host })) : undefined,
      rewrite: "arguments",
    };
  }
  // The browser after outside content: going to an address nobody gave,
  // answered for its host on the same list as fetching (web/gate.go); or a
  // debugging command that can run code in the page, answered for such
  // commands. Neither is answered for the whole browser.
  if (gate.tool === "browser" && gate.external?.kind === "address") {
    const host = (gate.external.host ?? "").trim();
    return {
      icon: "tool", risky, riskNote,
      title: host ? gt("gateCard.askBrowserAddress", { host }) : gt("gateCard.askBrowserAddressBare"),
      body: { kind: "fields", rows: fields },
      externalNote: gt("gateCard.externalBrowserNote"),
      remember: host ? remember("tool", gt("gateCard.rememberHost", { host })) : undefined,
      rewrite: "arguments",
    };
  }
  if (gate.tool === "browser" && gate.external?.kind === "devtools") {
    return {
      icon: "tool", risky, riskNote, title: gt("gateCard.askDevTools"),
      body: { kind: "fields", rows: fields },
      externalNote: gt("gateCard.externalDevToolsNote"),
      remember: remember("tool", gt("gateCard.rememberDevTools")),
      rewrite: "arguments",
    };
  }
  const generic = (icon: GateSummary["icon"], title: string): GateSummary => ({
    icon, risky, riskNote, title, body: { kind: "fields", rows: fields }, remember: rememberTool, rewrite: "arguments",
  });
  if (gate.tool === "subagent") return generic("delegate", gt("gateCard.askDelegate"));
  if (gate.tool === "shortcut_delete") return generic("delete", gt("gateCard.askDelete"));
  return generic("tool", gt(risky ? "gateCard.askRisky" : "gateCard.askTool", { tool: toolName }));
}
