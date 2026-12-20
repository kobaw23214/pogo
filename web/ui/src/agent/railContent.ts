import MarkdownIt from "markdown-it";
import type { Exchange } from "./exchanges";
import { isHarnessNotice, isTaskNotification, type TurnItem, type UserItem } from "./timeline";

export interface RailMessage {
  user: UserItem;
  turns: readonly TurnItem[];
}

/** Only a person's requests belong in the rail, including skill invocations and live input. */
export function isRailQuestion(user: Pick<UserItem, "text" | "retry" | "inboxId" | "origin">): boolean {
  if (user.retry) return false;
  // What the host has said a person sent is a question whatever it begins
  // with or is filed under: a notice pasted back to ask about is one.
  if (user.origin === "person") return true;
  // Otherwise the host uses the user role for notices and hand-offs too, so the role alone cannot identify a question.
  return !isHarnessNotice(user.text) && !isTaskNotification(user.text)
    && !/^(?:work-|brief-|followup-|shell-job:)/.test(user.inboxId ?? "");
}

/** The person's questions, including a live or optimistic opening question. */
export function railMessages(exchanges: readonly Exchange[]): RailMessage[] {
  const seen = new Set<string>();
  const out: RailMessage[] = [];
  const append = (user: UserItem, turns: readonly TurnItem[]) => {
    if (!isRailQuestion(user) || seen.has(user.id)) return;
    seen.add(user.id);
    out.push({ user, turns });
  };
  for (const exchange of exchanges) {
    // A compaction is a divider, not another question; its surviving messages keep their ids.
    if (exchange.compaction) continue;
    if (exchange.user) append(exchange.user, exchange.turns);
    for (const user of exchange.steering ?? []) {
      const after = exchange.turns.findIndex(turn => turn.id === user.afterTurnId);
      append(user, exchange.turns.slice(after + 1));
    }
  }
  return out;
}

export const RAIL_ANSWER_MAX_CHARS = 180;
const MAX_SOURCE_CHARS = 4096;
const markdown = new MarkdownIt({ html: true });

// Formula source must survive Markdown's emphasis and escape rules, especially subscripts.
markdown.inline.ruler.before("escape", "rail_math", (state, silent) => {
  const start = state.pos;
  const opening = ["$$", "$", "\\(", "\\["].find(mark => state.src.startsWith(mark, start));
  if (!opening || (start > 0 && state.src[start - 1] === "\\")) return false;
  const closing = opening === "\\(" ? "\\)" : opening === "\\[" ? "\\]" : opening;
  let end = state.src.indexOf(closing, start + opening.length);
  while (end >= 0 && state.src[end - 1] === "\\") end = state.src.indexOf(closing, end + closing.length);
  if (end < 0 || end + closing.length > state.posMax) return false;
  if (!silent) {
    const token = state.push("text", "", 0);
    token.content = state.src.slice(start, end + closing.length);
  }
  state.pos = end + closing.length;
  return true;
});

/** A bounded, plain-text opening from the answer already present, including streaming text. */
export function railAnswerPreview(turns: readonly Pick<TurnItem, "text">[], maxChars = RAIL_ANSWER_MAX_CHARS): string {
  if (maxChars <= 0) return "";
  let source = "";
  let clipped = false;
  for (const turn of turns) {
    if (!turn.text) continue;
    const room = MAX_SOURCE_CHARS - source.length;
    if (room <= 1) { clipped = true; break; }
    source += (source ? "\n" : "") + turn.text.slice(0, room - 1);
    if (turn.text.length > room - 1) { clipped = true; break; }
  }
  // Bound the input before parsing: a tooltip must not parse an entire long answer per delta.
  const words: string[] = [];
  type Token = ReturnType<typeof markdown.parse>[number];
  const read = (tokens: readonly Token[]) => {
    for (const token of tokens) {
      if (token.children) read(token.children);
      else if (token.type === "text" || token.type === "code_inline") words.push(token.content);
      else if (token.type === "softbreak" || token.type === "hardbreak" || token.block) words.push(" ");
    }
  };
  // Fenced and indented code blocks are omitted; tool arguments and reasoning never enter this source.
  read(markdown.parse(source, {}));
  const chars = Array.from(words.join("").replace(/\s+/g, " ").trim());
  if (!chars.length) return "";
  return chars.length > maxChars || clipped ? `${chars.slice(0, maxChars - 1).join("").trimEnd()}…` : chars.join("");
}
