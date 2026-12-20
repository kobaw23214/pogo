import { reactive } from "vue";
import type { AssistantWorkflowAction, AssistantWorkItem, AssistantWorkReport } from "@/api/platform";
import { parseTaskNotification, taskNotificationEnvelopes } from "@/agent/timeline";

// One card per handing-over (ui-details 28): the card that handed a piece of
// work to a session, or forwarded a follow-up to it, is also where that
// session's answer shows. The cards are drawn per exchange and the replies
// per stretch of the conversation, by components that do not know of each
// other, so the cards on screen are listed here: a card finds where its own
// stretch ends (the next card for the same work), and the list of replies
// leaves out the ones a card already shows.

/** A card on screen: which work, and when it was handed over (epoch ms). */
export interface ShownCard { workId: string; start: number }

// agent → the exchange that draws the cards → its cards.
const shown = reactive(new Map<string, Map<string, ShownCard[]>>());

/** The cards one exchange draws, replacing what it listed before. */
export function showCards(agentId: string, owner: string, cards: ShownCard[]): void {
  let byOwner = shown.get(agentId);
  if (!byOwner) shown.set(agentId, byOwner = new Map());
  if (cards.length) byOwner.set(owner, cards);
  else byOwner.delete(owner);
}

export function dropCards(agentId: string, owner: string): void {
  shown.get(agentId)?.delete(owner);
}

/** Forget every card: a test starts from an empty conversation. */
export function resetCards(): void {
  shown.clear();
}

function startsOf(agentId: string, workId: string): number[] {
  const out: number[] = [];
  for (const cards of shown.get(agentId)?.values() ?? []) for (const card of cards) if (card.workId === workId) out.push(card.start);
  return out.sort((a, b) => a - b);
}

/** Where a card's stretch ends: the next handing-over of the same work, if any. */
export function nextCardStart(agentId: string, workId: string, start: number): number | null {
  return startsOf(agentId, workId).find(other => other > start) ?? null;
}

/** Whether a reply that arrived at `at` shows on a card. */
export function replyOnCard(agentId: string, workId: string, at: number): boolean {
  const first = startsOf(agentId, workId)[0];
  return first !== undefined && at >= first;
}

/**
 * Whether a "this session's run ended" notice says nothing a card on screen
 * does not: every notice in the message is about a piece of work whose card
 * is in the conversation, and the card already shows how it ended and what
 * came of it (ui-details 28: one card per piece of work, no separate
 * completion line). A notice about anything else still shows.
 */
export function noticeOnCard(agentId: string, text: string): boolean {
  const notices = taskNotificationEnvelopes(text).map(parseTaskNotification);
  return notices.length > 0 && notices.every(notice => notice?.kind === "work" && startsOf(agentId, notice.id).length > 0);
}

const reportTime = (report: AssistantWorkReport) => { const at = Date.parse(report.at); return Number.isFinite(at) ? at : null; };

/** A work item's replies, oldest first. */
export function reportsOf(item: AssistantWorkItem | null | undefined): AssistantWorkReport[] {
  if (!item) return [];
  return item.reports?.length ? item.reports : item.last_report ? [item.last_report] : [];
}

function inCard(report: AssistantWorkReport, start: number, end: number | null): boolean {
  const at = reportTime(report);
  return at === null ? end === null : at >= start && (end === null || at < end);
}

export function workflowActionsOfCard(item: AssistantWorkItem | null, start: number, end: number | null): AssistantWorkflowAction[] {
  const reports = reportsOf(item);
  return (item?.workflow_actions ?? []).filter(action => {
    const report = reports.find(candidate => candidate.run_id === action.turn_id);
    if (report) return inCard(report, start, end);
    // A waiting step can be live before its worker turn has produced a report.
    return action.kind === "confirm_step" && end === null;
  });
}

/**
 * The reply a card shows: the newest one that arrived in its stretch, from
 * its handing-over up to the next one. A reply without a readable time
 * belongs to the newest card.
 */
export function reportOfCard(item: AssistantWorkItem | null | undefined, start: number, end: number | null): AssistantWorkReport | null {
  let found: AssistantWorkReport | null = null;
  for (const report of reportsOf(item)) {
    if (inCard(report, start, end)) found = report;
  }
  return found;
}
