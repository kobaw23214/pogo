import { planPutAside, planRefused } from "./planDecision";
import { receiptCounts } from "./displayDiff";
import { bashDispatchStatus, dispatchStatusLabel, shellJobActive } from "./shellTasks";
import { deniedByRule } from "./allowRules";
import type { ToolDetails } from "@/api/types";
import { projectGitCommitHash } from "@/api/projectGit";
import { BUILTIN_TOOL_GLYPHS, resolveToolIdentity, type ToolIdentityCatalog } from "./toolIdentity";
import { missingToolReasonOf, type MissingToolReason } from "./missingTool";
import { getLocale, gt } from "@/i18n";
import { isWebFetchDetails, isWebSearchDetails, webFetchMeta } from "./webTools";
import { serviceAction, serviceNameOf, webServiceFailed, webServiceIdentity, webServiceOutcome, webServiceSeconds } from "./webServiceSteps";
import { formatDuration, isBashDetails, isMCPDetails, isSubagentDetails, isTodoDetails, type TimelineCall } from "./timeline";

export type ToolGlyphKind = "thinking" | "explore" | "command" | "change" | "read" | "list" | "browser" | "computer" | "office" | "mcp" | "skill" | "subagent" | "todo" | "shortcut" | "background" | "tool"
  // A Web service's steps (board 54): the service, a build, a test, a version proposed, and a step that did not pass.
  | "service" | "build" | "test" | "propose" | "failed";
export type ToolCallState = "gate" | "running" | "orphaned" | "error" | "done";

export interface ToolPresentation {
  glyph: ToolGlyphKind;
  name: string;
  /** The step said as it happens ("正在读取"), for a line that stands in for a running row. */
  doing?: string;
  /** Lines a write or an edit added and removed, shown after the file's name: "+5", "+3 −1". */
  change?: { added: number; removed: number };
  target?: string;
  /** The object is a name in words (a Web service's), drawn in the text's own face. */
  plainTarget?: boolean;
  /** How the step went, after its object: "通过", "14 / 14 通过", "编译没过" (board 54). */
  outcome?: string;
  /** The outcome's colour, and its icon's: red for what did not pass, amber for what waits, the accent for what was kept as a request. */
  tone?: "bad" | "wait" | "accent";
  /** The row is a sentence said in passing, in the secondary ink: a step that was skipped, not one that ran or failed. */
  quiet?: boolean;
  secondary?: string;
  meta?: string;
  protocolName: string;
  state: ToolCallState;
  statusLabel?: string;
}

export function toolGlyph(name: string, details?: ToolDetails): ToolGlyphKind {
  return resolveToolIdentity(name, undefined, details).glyph;
}

export type ToolControlOutcome = "denied" | "rule-denied" | "approval-timeout" | "unconfirmed" | "human-control" | "cancelled" | "plan-refused" | "unanswered" | "undecided" | "missing-tool";

export type { MissingToolReason };

/** Why this call never ran, when the conversation had no tool of its name (missingTool.ts). */
export function missingToolReason(call: TimelineCall): MissingToolReason | undefined {
  return call.inputInvalid ? undefined : missingToolReasonOf(call.name, call.result);
}

/** The skipped step's line: "这个 Agent 没开「执行命令」，跳过了这一步". A native tool is named as the conversation names it elsewhere. */
function missingToolLine(name: string, reason: MissingToolReason): string {
  const tool = Object.prototype.hasOwnProperty.call(BUILTIN_TOOL_GLYPHS, name) ? gt(`toolCall.names.${name}`) : name;
  return gt(`toolCall.missingTool.${reason}`, { tool });
}

/** What the skipped step was for, on one short line: a skipped step is not the place to read a whole script. */
function oneLine(text: string | undefined): string | undefined {
  const line = text?.split("\n")[0].trim();
  if (!line) return undefined;
  const characters = Array.from(line);
  if (characters.length > 80) return characters.slice(0, 79).join("") + "…";
  return text!.trim().includes("\n") ? line + " …" : line;
}

/**
 * A step that was waiting at its confirmation card when the server stopped
 * (session/recovery.go UnconfirmedResult; web/gate.go writes the same words
 * when the server stops the ordinary way): it was not run.
 */
const UNCONFIRMED_AT_RESTART = "[pogo] This step was waiting for the user's confirmation when the conversation stopped";

/**
 * What the host tells the model when the person puts a question aside
 * ("先不回答", web/user_input.go Cancel); a plan put aside ("先不决定") is
 * planDecision.planPutAside. Their own choice, said on the step in the words
 * of the button they pressed: the step did not fail.
 */
const QUESTION_PUT_ASIDE = "The user chose not to answer these questions.";


/** Compatibility for exact host-generated receipts. Arbitrary error prose is
 * not a trustworthy permission or recovery signal. */
export function toolControlOutcome(call: TimelineCall): ToolControlOutcome | undefined {
  if (!call.result?.is_error || call.inputInvalid) return undefined;
  if (missingToolReason(call)) return "missing-tool";
  const text = call.result.text.trim();
  if (text === "用户拒绝了这次调用" || text === "The user rejected this call" || text === "Tool execution was blocked") return "denied";
  if (/^The user did not approve this call within [0-9a-z.µ]+$/.test(text)) return "approval-timeout";
  // The same, in a run nobody is in (web/gate.go since 2026-11-16).
  if (/^Nobody was there to confirm this call within [0-9a-z.µ]+ \(this run has no one to answer it\), so it was not run$/.test(text)) return "approval-timeout";
  if (text.startsWith(UNCONFIRMED_AT_RESTART)) return "unconfirmed";
  if (text === "Run was cancelled" || text === "Operation aborted") return "cancelled";
  if (planRefused(call.result)) return "plan-refused";
  // A saved "always deny" rule refused it without a card (web/policy.go denyRefusal).
  if (deniedByRule(text) !== undefined) return "rule-denied";
  if (call.name === "submit_plan" && planPutAside(call.result)) return "undecided";
  if ((call.name === "request_user_input" || call.name === "request_user_input_async") && text.startsWith(QUESTION_PUT_ASIDE)) return "unanswered";
  if (call.name === "browser") {
    const details = call.result.details as unknown as Record<string, unknown> | undefined;
    if (details?.error_code === "TAB_HUMAN_CONTROL" || details?.code === "TAB_HUMAN_CONTROL") return "human-control";
    // formatBrowserError prefixes native error codes with this exact envelope.
    const nativeError = text.replace(/^browser [a-z_]+ failed: /, "");
    if (/^TAB_HUMAN_CONTROL(?=[:\s]|$)/.test(nativeError)) return "human-control";
    try {
      const receipt = JSON.parse(text);
      if (receipt && typeof receipt === "object" && receipt.error && typeof receipt.error === "object" && receipt.error.code === "TAB_HUMAN_CONTROL") return "human-control";
    } catch { /* Missing structured metadata keeps the ordinary error. */ }
  }
  return undefined;
}

export function toolCallState(call: TimelineCall): ToolCallState {
  if (call.inputInvalid) return "error";
  if (call.gate || call.childGates?.length) return "gate";
  const background = call.name === "subagent" ? call.bgTask : undefined;
  if (background ? background.status === "running" : call.running) return "running";
  if (call.orphaned) return "orphaned";
  if (toolControlOutcome(call)) return "done";
  if (background) return background.status === "failed" ? "error" : "done";
  const details = call.result?.details;
  if (call.name === "bash" && isBashDetails(details) && details.background) {
    if (!details.status) return "orphaned";
    if (shellJobActive(details.status)) return "running";
    if (details.status && details.status !== "completed") return "error";
  }
  if (call.name === "subagent" && isSubagentDetails(details) && details.background) {
    return call.taskNotice ? call.taskNotice.failed ? "error" : "done" : "orphaned";
  }
  if (call.name === "browser" && details && "action" in details && "ok" in details && details.ok === false) return "error";
  // A build that did not pass answers in the ordinary way: the step failed all the same.
  if (call.name === "web_service" && webServiceFailed(call)) return "error";
  return call.result?.is_error || (call.name === "bash" && isBashDetails(details) && typeof details.exit_code === "number" && details.exit_code !== 0) ? "error" : "done";
}

function recordedDuration(call: TimelineCall): number | undefined {
  const details = call.result?.details;
  if (call.name === "bash" && isBashDetails(details) && details.background) {
    return !bashDispatchStatus(details) && typeof details.duration_ms === "number" && Number.isFinite(details.duration_ms) && details.duration_ms >= 0 ? details.duration_ms : undefined;
  }
  if (call.name === "subagent" && isSubagentDetails(details) && details.background && !call.bgTask) return undefined;
  const ms = call.name === "subagent" && call.bgTask ? call.bgTask.duration_ms
    : (isBashDetails(details) || isMCPDetails(details)) ? details.duration_ms ?? call.result?.duration_ms : call.result?.duration_ms;
  return typeof ms === "number" && Number.isFinite(ms) && ms >= 0 ? ms : undefined;
}

/**
 * Whether a read's path named a directory. Its result is then ls's listing with
 * the details marked directory (Read.readDirectory); a transcript from before
 * that has the read failed with the system's "is a directory" instead.
 */
export function readNamedDirectory(result: TimelineCall["result"]): boolean {
  if (!result) return false;
  const details = result.details as { directory?: unknown } | undefined;
  if (details && typeof details === "object" && details.directory === true) return true;
  return !!result.is_error && /: is a directory\s*$/.test(result.text ?? "");
}

function recordedResultLabel(call: TimelineCall): string | undefined {
  if (!call.result || call.inputInvalid || toolControlOutcome(call)) return undefined;
  const details = call.result.details as unknown as Record<string, unknown> | undefined;
  if (!details || typeof details !== "object") return undefined;
  const count = (value: unknown) => typeof value === "number" && Number.isFinite(value) && value >= 0 ? value : undefined;
  if (call.name === "bash" && isBashDetails(call.result.details)) {
    if (bashDispatchStatus(call.result.details)) return undefined;
    const code = call.result.details.exit_code;
    return typeof code === "number" && code !== 0 ? gt("toolCall.exitCode", { code }) : undefined;
  }
  if (call.name === "browser" && Array.isArray(details.step_results)) {
    const steps = details.step_results as Array<{ ok?: boolean }>;
    return gt("toolCall.stepsSucceeded", { n: steps.filter(step => step.ok === true).length, total: steps.length });
  }
  if (call.result.is_error) return undefined;
  if (call.name === "project_git") {
    const hash = projectGitCommitHash(details)?.slice(0, 8);
    return hash && details.warning === "index_refresh_failed" ? gt("projectGit.indexWarning", { hash }) : hash;
  }
  // A read that named a directory got its listing: counted like ls, not in lines.
  if (call.name === "read" && details.directory === true && count(details.entries) !== undefined) return gt("toolCall.items", { n: details.entries });
  if (call.name === "read" && count(details.shown_lines) !== undefined) return gt("toolCall.lines", { n: details.shown_lines });
  if (call.name === "read" && Array.isArray(details.files)) return gt("toolCall.files", { n: details.files.length });
  if ((call.name === "find" || call.name === "grep") && count(details.matches) !== undefined) return gt("toolCall.matches", { n: details.matches });
  if (call.name === "ls" && count(details.entries) !== undefined) return gt("toolCall.items", { n: details.entries });
  if (call.name === "web_search" && isWebSearchDetails(details)) return gt("toolCall.matches", { n: details.results.length });
  if (call.name === "web_fetch" && isWebFetchDetails(details)) return webFetchMeta(details, getLocale()) || undefined;
  if (details.structured_content) {
    const value = details.structured_content;
    if (Array.isArray(value)) return gt("toolCall.items", { n: value.length });
    if (typeof value === "object") {
      const entries = Object.values(value);
      if (entries.length === 1 && Array.isArray(entries[0])) return gt("toolCall.items", { n: entries[0].length });
    }
  }
  return undefined;
}

/** What a write or an edit did to the file, in lines. The server leaves a zero out, so one side alone is enough. */
function recordedChange(call: TimelineCall): ToolPresentation["change"] {
  if ((call.name !== "write" && call.name !== "edit") || !call.result || call.result.is_error || call.inputInvalid || toolControlOutcome(call)) return undefined;
  const details = call.result.details as unknown as Record<string, unknown> | undefined;
  if (!details || typeof details !== "object") return undefined;
  const counts = receiptCounts(details);
  return counts && counts.added + counts.removed > 0 ? counts : undefined;
}

export function presentToolCall(call: TimelineCall, catalog?: ToolIdentityCatalog): ToolPresentation {
  const identity = resolveToolIdentity(call.name, call.args, call.result?.details, catalog);
  const details = call.result?.details;
  const state = toolCallState(call);
  const bash = call.name === "bash" && isBashDetails(details) ? details : undefined;
  const dispatch = bashDispatchStatus(bash);
  const backgroundLabel = dispatch ? gt(dispatchStatusLabel(dispatch)) : undefined;
  const outcome = toolControlOutcome(call);
  // A call to a tool the conversation does not have is one quiet line, not a
  // failed command: why it was skipped, then what it was for.
  const missing = outcome === "missing-tool" ? missingToolReason(call) : undefined;
  if (missing) {
    return { glyph: identity.glyph, name: missingToolLine(call.name, missing), quiet: true, target: oneLine(identity.target), protocolName: call.name, state };
  }
  const statusLabel = call.inputInvalid ? gt("toolCall.notExecuted") : outcome === "rule-denied" ? gt("allowRules.refusedStep") : outcome ? gt(`toolCall.outcomes.${outcome}`) : backgroundLabel ?? (state === "running" ? gt(call.name === "submit_plan" ? "workLog.live.awaitingPlan" : call.name === "request_user_input" || call.name === "request_user_input_async" ? "userInput.waiting" : "toolCall.running") : state === "gate" ? gt("toolCall.waitingApproval") : state === "orphaned" ? gt("toolCall.orphaned") : state === "error" ? gt("toolCall.failed") : undefined);
  const duration = recordedDuration(call);
  const resultLabel = recordedResultLabel(call);
  // A plan update is one line in the work log (board 03): what happened and how
  // far along, "更新了任务清单 · 2 / 4". The plan itself lives in one place, the
  // bar above the composer.
  if (call.name === "todo" && isTodoDetails(details) && !call.inputInvalid) {
    const todos = details.todos ?? [];
    const done = todos.filter((x) => x.status === "completed").length;
    return {
      glyph: identity.glyph, name: gt(todos.length ? "todoResult.updated" : "todoResult.cleared"), secondary: undefined,
      target: undefined, meta: todos.length ? `${done} / ${todos.length}` : undefined,
      protocolName: call.name, state, statusLabel,
    };
  }
  // A Web service's step (board 54): the verb, the service by its name, how it
  // went after it — the only words in colour with the icon — and at the right
  // how long a build took. A proposal says nothing there: it waited on a person.
  if (call.name === "web_service" && !call.inputInvalid) {
    const said = outcome ? undefined : webServiceOutcome(call);
    const step = webServiceIdentity(call.args, call.service?.name || serviceNameOf(call.service?.id) || (typeof (details as { name?: unknown } | undefined)?.name === "string" ? (details as { name: string }).name.trim() : ""));
    const seconds = webServiceSeconds(call);
    const action = serviceAction(call.args);
    return {
      glyph: state === "error" && said ? "failed" : step.glyph, name: step.verb, doing: step.doing, target: step.target, plainTarget: true,
      ...(said ? { outcome: said.text, ...(said.tone ? { tone: said.tone } : {}) } : {}),
      meta: action === "propose" ? undefined : seconds !== undefined ? formatDuration(seconds * 1000) || undefined : duration === undefined ? undefined : formatDuration(duration),
      protocolName: call.name, state, statusLabel: said && (state === "gate" || state === "error") ? undefined : statusLabel,
    };
  }
  return {
    // A row is the verb and its object (board 02); a call that never ran has no object to complete it.
    glyph: identity.glyph, name: call.inputInvalid ? identity.name : identity.verb ?? identity.name, doing: call.inputInvalid ? undefined : identity.doing, secondary: identity.secondary,
    target: call.inputInvalid ? gt("toolCall.invalidArguments") : identity.target,
    change: recordedChange(call),
    // A step that failed with a reason to give says that at its right edge — "失败 · 退出码 2" (board 17) — and leaves how long it took to its details.
    meta: (state === "error" && resultLabel ? resultLabel : [resultLabel, duration === undefined ? undefined : formatDuration(duration)].filter(Boolean).join(" · ")) || undefined,
    protocolName: call.name, state, statusLabel,
  };
}
