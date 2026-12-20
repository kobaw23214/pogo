import { writeChangedFile } from "./turnResults";
import type { CompactionView } from "@/api/types";
import type { NoticeItem, TimelineItem, TurnItem, UserItem } from "./timeline";

// This module is deliberately free of Vue imports, like timeline.ts: it is a
// pure projection over the flat timeline, unit tested without a component.

/**
 * An exchange is one question and the work it set off.
 *
 * The flat timeline answers "what happened, in order"; the exchange grouping
 * answers "what did each question cost". The activity host retains this unit
 * while it runs and after it ends; completion itself does not fold its content.
 *
 * A new request starts an exchange. A server-marked steering message continues
 * its current exchange: a follow-up must never imply the original task ended.
 */
export interface Exchange {
  /** The opening user message id; a synthetic "head" if turns precede it. */
  id: string;
  compaction?: CompactionView;
  user?: UserItem;
  turns: TurnItem[];
  /**
   * The last turn with visible text — the conclusion. It never enters the
   * fold: a folded exchange is its summary line plus this answer. (Codex once
   * shipped the bug of folding the answer in; the fold gate below exists
   * because an exchange without one has nothing to keep outside.)
   */
  answer?: TurnItem;
  stats: ExchangeStats;
  /** user.ts, falling back to the first settled turn; absent on old transcripts. */
  startedAt?: number;
  /** The last settled turn's ts; the live turn carries none. */
  endedAt?: number;
  /**
   * Harness nudges that landed inside this exchange (see NoticeItem in
   * timeline.ts). They ride along rather than splitting the exchange: the run
   * they interrupted was still this one, and a soft-cap checkpoint that opened
   * a new exchange restarted the turn numbering and doubled the work logs.
   */
  notices: Array<NoticeItem & { afterTurnId?: string; timelineOrder?: number }>;
  /** Follow-ups stay at their chronological position, including in replay. */
  steering?: Array<UserItem & { afterTurnId?: string; timelineOrder?: number }>;
  /**
   * The parent run ended or a newer question follows this exchange. Background
   * children can still report updates; this flag does not imply their success.
   */
  finished: boolean;
}

export interface ExchangeStats {
  calls: number;
  /** Calls whose result is an error — surfaced on the folded line, never buried. */
  failed: number;
  /** Distinct file paths that edit/write calls touched. */
  files: number;
  /** Call counts by tool name, for the folded line's "read (5), edit (2)" scent. */
  tools: Record<string, number>;
}

function pathOf(args: unknown): string | undefined {
  if (typeof args !== "object" || args === null) return undefined;
  const p = (args as { path?: unknown }).path;
  return typeof p === "string" ? p : undefined;
}

export function buildExchanges(items: TimelineItem[], runActive: boolean): Exchange[] {
  const out: Exchange[] = [];
  let current: Exchange | undefined;

  for (const [timelineOrder, item] of items.entries()) {
    if (item.kind === "user") {
      if (item.steering && current) {
        (current.steering ??= []).push({ ...item, afterTurnId: current.turns[current.turns.length - 1]?.id, timelineOrder });
        continue;
      }
      current = { id: item.id, user: item, turns: [], notices: [], stats: { calls: 0, failed: 0, files: 0, tools: {} }, finished: false };
      out.push(current);
      continue;
    }
    if (item.kind === "notice") {
      // A nudge with no exchange yet rides the synthetic head, the same place
      // orphan turns go: a restored session can open on either.
      if (!current) {
        current = { id: "head", turns: [], notices: [], stats: { calls: 0, failed: 0, files: 0, tools: {} }, finished: false };
        out.push(current);
      }
      current.notices.push({ ...item, afterTurnId: current.turns[current.turns.length - 1]?.id, timelineOrder });
      continue;
    }
    if (!current) {
      // Turns before any user message: a restored session can open mid-run.
      current = { id: "head", turns: [], notices: [], stats: { calls: 0, failed: 0, files: 0, tools: {} }, finished: false };
      out.push(current);
    }
    current.turns.push(item);
  }

  for (const ex of out) {
    const files = new Set<string>();
    for (const turn of ex.turns) {
      for (const call of turn.calls) {
        ex.stats.calls++;
        ex.stats.tools[call.name] = (ex.stats.tools[call.name] ?? 0) + 1;
        if (call.result?.is_error) ex.stats.failed++;
        // "改动 N 个文件" counts the files that are different now: not a write
        // that failed or that plan mode turned away, and not one that wrote
        // back what the file already said — the same count the card under
        // the answer gives (agent/turnResults.ts).
        if (writeChangedFile(call)) {
          const p = pathOf(call.args);
          if (p) files.add(p);
        }
      }
      if (turn.text.trim() !== "") ex.answer = turn;
      if (turn.ts !== undefined) ex.endedAt = turn.ts;
    }
    ex.stats.files = ex.user?.turnChangeCount ?? files.size;
    ex.startedAt = ex.user?.ts ?? ex.turns.find((t) => t.ts !== undefined)?.ts;
  }

  // Only the last exchange can still be running; every earlier one is sealed
  // by the question that followed it.
  for (let i = 0; i < out.length; i++) {
    out[i].finished = i < out.length - 1 || !runActive;
  }
  return out;
}

/**
 * Where the newest turn is in the list, or -1. A marker left where the
 * conversation was tidied is an entry of the list but not a turn: the answer
 * above it is still the newest, and keeps what the newest has — its row of
 * actions, the line about how its run ended.
 */
export function latestTurnIndex(exchanges: readonly Pick<Exchange, "compaction">[]): number {
  for (let i = exchanges.length - 1; i >= 0; i -= 1) if (!exchanges[i].compaction) return i;
  return -1;
}

export function buildConversationExchanges(items: TimelineItem[], compactions: CompactionView[], runActive: boolean): Exchange[] {
  const conversations = buildExchanges(items, runActive);
  if (!compactions.length) return conversations;
  const pending = compactions.map((value, index) => ({ value, index })).sort((a, b) => a.value.after - b.value.after || a.index - b.index);
  const out: Exchange[] = [];
  let cursor = 0, next = 0;
  const appendThrough = (after: number) => {
    while (next < pending.length && pending[next].value.after <= after) {
      const compaction = pending[next++].value;
      out.push({
        id: `compaction:${compaction.id}`,
        compaction,
        turns: [],
        notices: [],
        stats: { calls: 0, failed: 0, files: 0, tools: {} },
        finished: true,
      });
    }
  };
  for (const exchange of conversations) {
    appendThrough(cursor);
    out.push(exchange);
    cursor += (exchange.user ? 1 : 0) + exchange.turns.length + exchange.notices.length + (exchange.steering?.length ?? 0);
    appendThrough(cursor);
  }
  appendThrough(Number.POSITIVE_INFINITY);
  return out;
}

/**
 * The exchange that begins after `count` visible messages, counted the way
 * the markers above are placed. It is where the part an aimed compaction
 * summarised begins (CompactionView.from), so its line can say from which
 * message; undefined when no exchange starts exactly there.
 */
export function exchangeAfter(exchanges: readonly Exchange[], count: number): Exchange | undefined {
  let cursor = 0;
  for (const exchange of exchanges) {
    if (exchange.compaction) continue;
    if (cursor === count) return exchange;
    cursor += (exchange.user ? 1 : 0) + exchange.turns.length + exchange.notices.length + (exchange.steering?.length ?? 0);
  }
  return undefined;
}

/**
 * The first words of a message, for a line that names it ("从“…”到这里的内容
 * 已整理成摘要"): white space folded, cut to `max` characters by code point.
 */
export function firstWords(text: string | undefined, max = 16): string {
  const chars = Array.from((text ?? "").replace(/\s+/g, " ").trim());
  return chars.length > max ? `${chars.slice(0, max).join("")}…` : chars.join("");
}

/**
 * The first words of the message a "from here" compaction began at, for the
 * line it leaves. Empty when the message cannot be found or said nothing in
 * words (a picture alone), and the line then does without.
 */
export function spanStartLabel(exchanges: readonly Exchange[], from: number | undefined, max = 16): string {
  if (!from || from < 0) return "";
  return firstWords(exchangeAfter(exchanges, from)?.user?.text, max);
}

/** foldable is the one rule the view needs: finished, and with a conclusion
 * that stays outside the fold. */
export function foldable(ex: Exchange): boolean {
  return ex.finished && ex.answer !== undefined && ex.turns.length > 0;
}
