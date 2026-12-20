import type { AssistantWorkflowAction, AssistantWorkItem } from "@/api/platform";
import type { SessionInfo } from "@/api/types";
import { validAgentWorkflowId } from "./agentWorkflowNavigation";
import type { RowStatus } from "./sessionGroups";

// Assistant mode presentation rules (docs/assistant-mode-p0.md): the Router is
// the assistant window, kept out of the session list. Group conversations are
// kept out too, except on a group conversation's own page, where the list is
// the group conversations, as a chat app lists its chats. Every other
// conversation — whoever opened it, whether a work item runs in it — is just
// a session.

export type AssistantView = "assistant" | "session";

/**
 * Where an Agent's page opens when its address names no conversation: where
 * this account last chose to work with it (the server remembers, so another
 * device follows), and the assistant when it never chose.
 */
export function entryView(remembered: string | null | undefined): AssistantView {
  return remembered === "session" ? "session" : "assistant";
}

const isRouter = (session: Pick<SessionInfo, "assistant">) => session.assistant?.role === "router";

/** A group conversation: one of a room's, reached from the group chat page. */
export const isRoomConversation = (session: Pick<SessionInfo, "room">) => !!session.room;

/** The session list: on a group conversation's page, the group
 * conversations; anywhere else, the rest, without the assistant window
 * (unless it is the one open). */
export function listedSessions(sessions: SessionInfo[], current: string | null): SessionInfo[] {
  if (current && sessions.some(session => session.id === current && isRoomConversation(session))) return sessions.filter(isRoomConversation);
  return sessions.filter(session => !isRoomConversation(session) && (!isRouter(session) || session.id === current));
}

/** The session to return to when leaving assistant mode: the latest one that
 * the session list shows. */
export function latestOrdinarySession(sessions: SessionInfo[]): string | null {
  let latest: SessionInfo | null = null;
  for (const session of sessions) {
    if (!isRouter(session) && !isRoomConversation(session) && (!latest || (session.updated ?? 0) > (latest.updated ?? 0))) latest = session;
  }
  return latest?.id ?? null;
}

/** A session the workflow canvas borrows in assistant mode: the conversation
 * over the canvas is never the read-only assistant conversation. */
export interface CanvasBorrow { router: string; session: string; peek: boolean; used: boolean }

/** The session to put over the canvas: the one open in the peek, else the one
 * session mode would open; null when the Agent has none (a new one is made). */
export function canvasSession(peek: string | null, sessions: SessionInfo[]): string | null {
  return peek || latestOrdinarySession(sessions);
}

/** Where closing the canvas goes: back to the assistant, with the borrowed
 * session in the peek when it was there before or the user wrote to it
 * meanwhile; nowhere when the user has moved to another conversation. */
export function canvasReturn(borrow: CanvasBorrow, current: string | null, sessions: SessionInfo[]): { router: string; peek: string | null } | null {
  if (current !== borrow.session || !sessions.some(session => session.id === borrow.router)) return null;
  return { router: borrow.router, peek: borrow.peek || borrow.used ? borrow.session : null };
}

export function isRouterSession(sessions: SessionInfo[], id: string | null): boolean {
  return !!id && sessions.some(session => session.id === id && session.assistant?.role === "router");
}

/**
 * Whether the conversation open on an Agent's page is its assistant's, the
 * one assistant mode shows: the Router as the list marks it, or as the
 * assistant's status names it before the list has it.
 */
export function isAssistantConversation(managedChat: boolean, sessions: SessionInfo[], current: string | null, router: string): boolean {
  return managedChat && !!current && (isRouterSession(sessions, current) || current === router);
}

/** The item's conversation stopped at a step that waited for confirmation
 * when the server stopped: nothing runs and nothing asks there now, and the
 * user goes on from there ("继续", which asks again). */
export function workStoppedUnconfirmed(item: AssistantWorkItem): boolean {
  return item.state === "idle" && item.end_reason === "unconfirmed";
}

/** Stable across polling and scoped to the specific step, including parallel confirmations. */
export function workflowDecisionIds(actions?: AssistantWorkflowAction[]): string[] {
  return (actions ?? []).filter(action => action.kind === "confirm_step" && validAgentWorkflowId(action.workflow_id)
    && validAgentWorkflowId(action.run_id) && validAgentWorkflowId(action.step_id))
    .map(action => `workflow:${action.workflow_id}:${action.run_id}:${action.step_id}`);
}

/** A session always offers its pending workflow nodes. A trial can be reviewed
 * only alongside the finished worker turn that actually produced it. */
export function sessionWorkflowActions(items: readonly AssistantWorkItem[], sessionId: string, idleTurn?: string): AssistantWorkflowAction[] {
  const work = items.filter(item => item.worker_session_id === sessionId);
  const confirmations = work.flatMap(item => (item.workflow_actions ?? []).filter(action => action.kind === "confirm_step"));
  if (confirmations.length || !idleTurn || work.some(item => item.state === "running" || item.state === "queued" || workNeedsUser(item))) return confirmations;
  return work.flatMap(item => {
    const reports = item.reports ?? [];
    const report = item.last_report ?? reports[reports.length - 1];
    if (item.state === "dropped" || workStoppedUnconfirmed(item) || report?.run_id !== idleTurn ||
        report.status === "blocked") return [];
    return (item.workflow_actions ?? []).filter(action => action.kind === "review_trial" && action.turn_id === idleTurn);
  });
}

/** Only live, blocking requests that can be answered in the owning session. */
export function blockingDecisionCount(item: AssistantWorkItem): number {
  const sessionRequests = item.state === "waiting_human"
    ? (item.gates?.length ?? 0) + (item.questions?.filter(question => !question.async).length ?? 0) : 0;
  return sessionRequests + workflowDecisionIds(item.workflow_actions).length;
}

export function workNeedsUser(item: AssistantWorkItem): boolean {
  return blockingDecisionCount(item) > 0;
}

export function waitingCount(items: AssistantWorkItem[]): number {
  return items.reduce((n, item) => n + blockingDecisionCount(item), 0);
}

export const hasActiveWork = (items: AssistantWorkItem[]) => items.some(item => item.state === "running" || workNeedsUser(item));

/** The work item a Router's work_item call started or addressed: from its
 * arguments for send, from its result text for start. Other actions name no
 * single new piece of work and get no card. */
export function workIdOfCall(call: { name: string; args?: unknown; result?: { text?: string } | null }): string | null {
  if (call.name !== "work_item" || !call.args || typeof call.args !== "object") return null;
  const args = call.args as Record<string, unknown>;
  if (args.action === "send" && typeof args.work_id === "string" && /^w\d{1,6}$/.test(args.work_id)) return args.work_id;
  if (args.action === "start") return /\bwork item (w\d{1,6})\b/.exec(call.result?.text ?? "")?.[1] ?? null;
  return null;
}

/** What a preference call did, when the host took it: the preference saved
 * or deleted (docs/assistant-mode-p0.md). A refused call shows nothing; the
 * assistant says why in its answer. */
export interface PreferenceChange { action: "save" | "delete"; id: string; title: string; text: string }
export function preferenceOfCall(call: { name: string; args?: unknown; result?: { text?: string; is_error?: boolean } | null }): PreferenceChange | null {
  if (call.name !== "preference" || !call.result || call.result.is_error || !call.args || typeof call.args !== "object") return null;
  const args = call.args as Record<string, unknown>;
  const str = (value: unknown) => typeof value === "string" ? value.trim() : "";
  const id = str(args.id);
  if (!/^[a-z0-9][a-z0-9-]{1,40}$/.test(id)) return null;
  const said = call.result.text ?? "";
  if (args.action === "save" && said.startsWith(`Saved preference ${id} `)) return { action: "save", id, title: str(args.title) || id, text: str(args.text) };
  if (args.action === "delete" && said.startsWith(`Deleted preference ${id}.`)) return { action: "delete", id, title: id, text: "" };
  return null;
}

/** Whole minutes since an RFC 3339 instant, for "started N minutes ago". */
export function minutesSince(iso: string | undefined, now = Date.now()): number | null {
  const at = iso ? Date.parse(iso) : NaN;
  return Number.isFinite(at) ? Math.max(0, Math.floor((now - at) / 60000)) : null;
}

/** One row of the assistant window's session list: a session of the Agent
 * and the unfinished work item the assistant runs in it, if any. Sessions the
 * assistant opened and sessions the user opened are the same kind of row. */
export interface SessionRow {
  id: string;
  title: string;
  updated?: number;
  messages: number;
  busy: boolean;
  /** The same decision the page's sidebar uses, when the page supplies it. */
  status?: RowStatus;
  work: AssistantWorkItem | null;
  /** A group conversation: the assistant window lists these apart. */
  room?: SessionInfo["room"];
}

/** Every session of the Agent except the Router, newest activity first,
 * joined with the work items (newest first, as the status route returns them). */
export function sessionRows(sessions: SessionInfo[], items: AssistantWorkItem[], busy: (id: string) => boolean = () => false, router: string | null = null, statusOf?: (session: SessionInfo) => RowStatus): SessionRow[] {
  const byConversation = new Map<string, AssistantWorkItem>();
  for (const item of items) {
    if (!item.worker_session_id) continue;
    const previous = byConversation.get(item.worker_session_id);
    if (!previous || workNeedsUser(item) && !workNeedsUser(previous)) byConversation.set(item.worker_session_id, item);
  }
  return sessions
    .filter(session => !isRouter(session) && session.id !== router && (session.messages > 0 || byConversation.has(session.id)))
    .map(session => {
      const item = byConversation.get(session.id) ?? null;
      const work = item && (workNeedsUser(item) || item.state !== "done" && item.state !== "dropped") ? item : null;
      return { id: session.id, title: session.title, updated: session.updated, messages: session.messages, busy: busy(session.id) || work?.state === "running", status: statusOf?.(session), work, ...(session.room ? { room: session.room } : {}) };
    })
    .sort((a, b) => (b.updated ?? 0) - (a.updated ?? 0));
}

export type SessionRowStatus = "waiting" | "stopped" | "running" | "queued" | "idle";

/** The sidebar's decision comes before the work item's running state: its
 * activity poll may already know of a wait the work item has not reported.
 * Standalone lists without that decision keep their busy signal. */
export function sessionRowStatus(row: SessionRow): SessionRowStatus {
  if ((row.work && workNeedsUser(row.work)) || row.status === "waiting") return "waiting";
  if (row.status === "stopped" || (row.work && workStoppedUnconfirmed(row.work))) return "stopped";
  if (row.status === "running" || row.work?.state === "running" || (row.status === undefined && row.busy)) return "running";
  if (row.work?.state === "queued") return "queued";
  return "idle";
}

/** Sessions opened for work items before 2026-11-08 took their title from
 * the brief ("# 工作项 w2：notes/weekly.md 这是协调助手交给你的一项工作…"); the
 * assistant window shows the task named in it instead. */
export function sessionDisplayTitle(title: string): string {
  const legacy = /^#\s*工作项\s*w\d{1,6}\s*[：:]\s*([\s\S]*)$/.exec(title.trim());
  if (!legacy) return title;
  return legacy[1].replace(/\s*这是协调助手[\s\S]*$/, "").trim() || title;
}

