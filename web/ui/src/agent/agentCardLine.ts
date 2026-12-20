// The last line of an Agent's card (ui-details 30): how much it has been
// used and when, in one quiet line.
//
//   published   3 个会话 · 上次用是今天 18:05
//   never used  还没有会话
//   draft       还没发布 · 上次编辑是昨天 18:05
//
// Call it from a render or a computed, so it follows the language.
import { getLocale, gt, i18n } from "@/i18n";
import { formatRelativeTime, spaced } from "./timeText";
import type { PlatformAgent } from "./platformTypes";

const time = (iso?: string) => {
  const ts = iso ? Date.parse(iso) : NaN;
  return Number.isFinite(ts) ? ts : null;
};

const counted = (key: string, count: number) => i18n.global.t(key, { count }, { plural: count });

type CardAgent = Pick<PlatformAgent, "status" | "conversation_count" | "last_conversation_at" | "last_conversation_id" | "updated_at">;

export function agentCardLine(agent: CardAgent, now = Date.now()): string {
  const { lead, last } = agentCardParts(agent, now);
  return last ? `${lead} · ${last}` : lead;
}

/**
 * The line in its two parts: what comes first, and "last used …", which the
 * card makes a link to that conversation (walk of 2026-11-15, item 2) when
 * the server said which one it was (`lastId`).
 */
export function agentCardParts(agent: CardAgent, now = Date.now()): { lead: string; last: string; lastId: string } {
  const locale = getLocale();
  if (agent.status === "draft") {
    const edited = time(agent.updated_at);
    return { lead: spaced([gt("agentCard.notPublished"), edited !== null && gt("agentCard.lastEdited", { when: formatRelativeTime(edited, now) })].filter(Boolean).join(" · "), locale), last: "", lastId: "" };
  }
  const count = agent.conversation_count ?? 0;
  const used = time(agent.last_conversation_at);
  const last = count > 0 && used !== null ? spaced(gt("agentCard.lastUsed", { when: formatRelativeTime(used, now) }), locale) : "";
  return { lead: spaced(counted("agentCard.sessions", count), locale), last, lastId: last ? agent.last_conversation_id ?? "" : "" };
}
