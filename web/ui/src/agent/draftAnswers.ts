import type { Exchange } from "./exchanges";
import { isLoopNoticeItem } from "./timeline";

/**
 * The answers a run gave before the one it ended on (core-finish, "收尾提醒
 * 之后的两段回答"). When the host sends a run round once more — the completion
 * audit, an unfinished task list, a citation that did not hold — the
 * transcript has a first answer, the host's "[pogo] …" nudge, and then the
 * final answer. The rule is the server's own: an assistant message with text
 * and no tool call, directly followed by one of the loop's notices — a
 * "[pogo] " user message, or one the host marked as the loop's, as the
 * correction after a broken tool call is — was not the last word.
 *
 * The reader is given one answer: the final one stays outside the folded
 * work, and these stay inside it, marked "核对前的回答" when the work is open.
 */
export function draftAnswerIds(exchange: Pick<Exchange, "turns" | "notices" | "answer">): Set<string> {
  const nudged = new Set(exchange.notices.filter(notice => isLoopNoticeItem(notice) && notice.afterTurnId).map(notice => notice.afterTurnId!));
  const drafts = new Set<string>();
  for (const turn of exchange.turns) {
    if (!nudged.has(turn.id) || turn.id === exchange.answer?.id) continue;
    if (turn.text.trim() && !turn.calls.length) drafts.add(turn.id);
  }
  return drafts;
}
