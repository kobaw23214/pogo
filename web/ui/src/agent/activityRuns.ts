import { askKept } from "./webServiceAsks";
import { isLiveFileTool, typingFileCalls } from "./liveFileArgs";
import type { IncomingArgs } from "@/api/types";
import { goalNoteLine, isGoalNote } from "./goal";
import type { Exchange } from "./exchanges";
import { isLoopNoticeItem, type NoticeItem, type TimelineCall, type TurnItem, type UserItem } from "./timeline";
import { activityCallNeedsAttention, buildActivityProjection } from "./activityProjection";
import { answerReviewNoticeKind, answerReviewNoticeText, showAnswerReviewNotice } from "./answerReview";
import { shortcutCallTool } from "./shortcutToolNames";
import { proposalSettled } from "./webServiceSteps";

export interface ActivityCallItem {
  kind: "call";
  /** Shared by the generating-arguments placeholder and the actual call. */
  id: string;
  turn: TurnItem;
  call?: TimelineCall;
  incoming?: IncomingArgs;
}

export interface ActivityThinkingItem {
  kind: "thinking";
  id: string;
  turn: TurnItem;
}

export type ActivityRunItem = ActivityCallItem | ActivityThinkingItem;

export interface ActivityRun {
  kind: "run";
  id: string;
  items: ActivityRunItem[];
  calls: TimelineCall[];
  turnIds: string[];
  citeLabels: string[];
  /** A content boundary closed membership; running leaves may still exist. */
  closed: boolean;
}

export type ActivityRunNode = ActivityRun
  | { kind: "prose"; id: string; turn: TurnItem }
  | { kind: "review"; id: string; turn: TurnItem }
  | { kind: "card"; id: string; item: ActivityCallItem; turn: TurnItem; independent: boolean | undefined }
  /** What came of a proposal to put a version of a Web service into use: a line after its step (board 54). */
  | { kind: "swap"; id: string; call: TimelineCall; turn: TurnItem }
  /** What came of a request kept for its owner because nobody could be asked: a line after its step (board 60). */
  | { kind: "ask"; id: string; call: TimelineCall; turn: TurnItem }
  | { kind: "steering"; id: string; message: UserItem }
  | { kind: "notice"; id: string; notice: NoticeItem };

export interface ActivityRunOptions {
  crossTurns?: boolean;
  /** The host retains ids first observed before their tool name was known.
   * Their neutral host must not move when the name subsequently arrives. */
  reservedCallIds?: ReadonlySet<string>;
}

const INDEPENDENT = new Set([
  "subagent", "todo", "request_user_input", "request_user_input_async", "submit_plan", "skill_save",
  "shortcut_create", "shortcut_update", "shortcut_folder_create", "shortcut_folder_rename",
  "shortcut_move", "shortcut_delete", "shortcut_manage", "agent_workflow_enable",
]);
// These declarations always form a boundary, even in historical replay. Their
// eventual arguments only decide whether the fixed host shows a receipt or row.
const ARGUMENT_BOUNDARY = new Set(["shortcut_merge", "background_task"]);
const record = (value: unknown): Record<string, unknown> => value && typeof value === "object" && !Array.isArray(value) ? value as Record<string, unknown> : {};

export function isIndependentActivityCall(call: Pick<TimelineCall, "name" | "args">): boolean {
  const name = shortcutCallTool(call.name, call.args);
  if (INDEPENDENT.has(name)) return true;
  if (name === "shortcut_merge") return record(call.args).apply === true;
  return name === "background_task" && record(call.args).action === "create";
}

export function activityRunDisclosureKey(exchangeId: string, runId: string): string {
  return `row:${exchangeId}:${runId}`;
}

// A submitted plan waits on the person the same way a question does.
const QUESTION_TOOLS = ["request_user_input", "request_user_input_async", "submit_plan"];
/** A question to the person that has not been answered yet: still being asked, or asked in passing and left open. */
export function isOpenQuestion(item: ActivityRunItem): boolean {
  if (item.kind === "thinking" || !item.call || !QUESTION_TOOLS.includes(item.call.name)) return false;
  return !item.call.result || record(item.call.result.details).status === "pending";
}

/**
 * A write or an edit whose lines are typing in under its row: its arguments
 * are arriving, it has started and not finished, or it has finished but its
 * lines have not caught up yet (LiveFileBody). Folded work shows it under the
 * status line, as it shows thinking: that is what a one-line header cannot carry.
 */
export function activityFileTyping(item: ActivityRunItem): boolean {
  if (item.kind !== "call") return false;
  if (item.incoming) return isLiveFileTool(item.incoming.name);
  const call = item.call;
  if (!call || !isLiveFileTool(call.name)) return false;
  return typingFileCalls.has(call.callId) || (call.running && !call.result && !call.gate && !call.inputInvalid);
}

export function activityItemNeedsAttention(item: ActivityRunItem, finished = false): boolean {
  if (item.kind === "thinking") return item.turn.streaming;
  if (item.call && QUESTION_TOOLS.includes(item.call.name)
    && record(item.call.result?.details).status === "pending") return true;
  // A file still typing in under its row stays in view until its lines have caught up (LiveFileBody).
  if (item.call && typingFileCalls.has(item.call.callId)) return true;
  return !!item.incoming || !!item.call && activityCallNeedsAttention(item.call, finished);
}

export function isVisibleActivityNotice(notice: NoticeItem, turns: readonly TurnItem[]): boolean {
  // Unshown harness nudges do not split a run. Ordinary visible notices retain
  // the legacy behaviour; review notices disappear when their real card exists.
  // A goal's continuation note is where a round begins (parity 8): drawn.
  if (isGoalNote(notice.text)) return true;
  // The loop's own, by the mark on the message or by how its text begins: the
  // correction after a broken tool call wears the mark and not the prefix.
  if (isLoopNoticeItem(notice) && !answerReviewNoticeKind(notice.text)) return false;
  return showAnswerReviewNotice(notice.text, turns);
}

/** The notices a transcript view draws: the kernel's own reminders to the
 * model ("[pogo] Turn checkpoint: …", "[pogo] Your task list still has …")
 * are its words to the model, never shown; a review reminder is, in the
 * reader's words, until its card exists. The work log, the subagent and
 * sentinel sheets and the share page all draw by this. */
/** A drawn notice in the reader's words: a goal's round going on, a review reminder, or the text itself. */
export function noticeText(text: string): string {
  return isGoalNote(text) ? goalNoteLine(text) : answerReviewNoticeText(text);
}

export function visibleNotices<T extends NoticeItem>(exchange: { notices?: readonly T[]; turns: readonly TurnItem[] }): T[] {
  return (exchange.notices ?? []).filter(notice => isVisibleActivityNotice(notice, exchange.turns));
}

/** A presentation-only projection. No result, error or approval changes a
 * call's original position, membership or identity. The existing turn-based
 * projection remains available to standalone TurnCard consumers. */
export function buildActivityRuns(exchange: Exchange, options: ActivityRunOptions = {}): ActivityRunNode[] {
  const nodes: ActivityRunNode[] = [];
  let current: ActivityRun | undefined;
  const seenCalls = new Set<string>();
  const close = () => { if (current) current.closed = true; current = undefined; };
  const append = (item: ActivityRunItem) => {
    if (!current) {
      current = { kind: "run", id: `run:${item.id}`, items: [], calls: [], turnIds: [], citeLabels: [], closed: false };
      nodes.push(current);
    }
    current.items.push(item);
    if (!current.turnIds.includes(item.turn.id)) current.turnIds.push(item.turn.id);
    if (item.kind === "call" && item.call) {
      current.calls.push(item.call);
      const label = item.call.result?.source?.label;
      if (label && !current.citeLabels.includes(label)) current.citeLabels.push(label);
    }
  };
  const appendCall = (item: ActivityCallItem) => {
    const callId = item.call?.callId ?? item.incoming!.call_id;
    if (seenCalls.has(callId)) return;
    seenCalls.add(callId);
    const name = item.call?.name ?? item.incoming!.name;
    const declaredBoundary = INDEPENDENT.has(name) || ARGUMENT_BOUNDARY.has(name) || !name || options.reservedCallIds?.has(callId);
    if (declaredBoundary || item.call && isIndependentActivityCall(item.call)) {
      close();
      nodes.push({ kind: "card", id: item.id, item, turn: item.turn,
        independent: item.call ? isIndependentActivityCall(item.call) : INDEPENDENT.has(name) ? true : undefined });
    } else {
      append(item);
      // A proposal that came to something closes the run: what came of it is a line of its own.
      if (item.call && proposalSettled(item.call)) { close(); nodes.push({ kind: "swap", id: `swap:${callId}`, call: item.call, turn: item.turn }); }
      else if (item.call && askKept(item.call)) { close(); nodes.push({ kind: "ask", id: `ask:${callId}`, call: item.call, turn: item.turn }); }
    }
  };

  for (const node of buildActivityProjection(exchange)) {
    if (node.kind === "steering") { close(); nodes.push(node); continue; }
    if (node.kind === "notice") {
      if (isVisibleActivityNotice(node.notice, exchange.turns)) { close(); nodes.push(node); }
      continue;
    }
    const turn = node.turn;
    if (options.crossTurns === false) close();
    // A review that ran introduces the answer it produced. A note that the
    // answer cites nothing is about the answer above it, so it follows it.
    const note = turn.answerReview?.state === "missing";
    if (turn.answerReview && !note) { close(); nodes.push({ kind: "review", id: `${turn.id}:review`, turn }); }
    if (turn.thinking) append({ kind: "thinking", id: `${turn.id}:thinking`, turn });
    if (turn.text) { close(); nodes.push({ kind: "prose", id: `${turn.id}:prose`, turn }); }
    if (note) { close(); nodes.push({ kind: "review", id: `${turn.id}:review`, turn }); }
    // A source can contain its last pending placeholder and actual call in the
    // same snapshot. The actual call owns the one shared slot, never two rows.
    const declaredIds = new Set(turn.calls.map(call => call.callId));
    for (const call of turn.calls) appendCall({ kind: "call", id: `call:${call.callId}`, turn, call });
    for (const incoming of turn.incoming ?? []) {
      if (!declaredIds.has(incoming.call_id)) appendCall({ kind: "call", id: `call:${incoming.call_id}`, turn, incoming });
    }
  }
  if (exchange.finished) close();
  return nodes;
}

export function activityRunsDisclosureKeys(exchange: Exchange, options?: ActivityRunOptions): string[] {
  return buildActivityRuns(exchange, options).flatMap(node => node.kind === "run"
    ? [activityRunDisclosureKey(exchange.id, node.id), ...node.items.map(item => item.kind === "thinking" ? item.id : `${item.id}:details`)]
    : node.kind === "card" ? [`${node.item.id}:details`, `${node.item.id}:subagent:result`] : []);
}
