import type { Author, RoomAgent, RoomAuditEntry, RoomCard, RoomEvent, RoomLogEntry, RoomMember, RoomParticipation, RoomRole, RoomView } from "@/api/types";

// Group conversation presentation rules. Free of Vue imports like timeline.ts:
// pure functions the conversation view and the room components share, tested
// without a component.

type Translate = (key: string, params?: Record<string, unknown>) => string;

/** The letter a member's avatar shows. */
export function roomInitial(name: string): string {
  const trimmed = name.trim();
  return trimmed ? Array.from(trimmed)[0]!.toUpperCase() : "?";
}

/** A room's line under its name in the room list: how many are in it, when
 * it was created, and when it was last talked in and how often. The Agent it
 * was created with is not named: every member brings their own.
 *
 * The two moments are written by the caller, with the product's one way of
 * writing a time (agent/timeText.ts): `day` a date alone, `ago` a moment in a
 * list row. This module stays free of the language packs. */
export function roomListMeta(
  room: Pick<RoomView, "members" | "created_at" | "talks" | "last_talk">,
  t: Translate,
  when: { day: (ms: number) => string; ago: (ms: number) => string },
): string {
  const parts = [t("rooms.members", { n: room.members.length })];
  if (room.created_at) parts.push(t("rooms.createdOn", { date: when.day(room.created_at) }));
  if (room.talks && room.last_talk) parts.push(t("rooms.lastTalk", { ago: when.ago(room.last_talk) }), t("rooms.talks", { n: room.talks }));
  else parts.push(t("rooms.noTalk"));
  return parts.join(" · ");
}

/**
 * Whether the viewer decides the current run's approvals and questions. The
 * server enforces the same rule; the page only avoids offering buttons that
 * would be refused. Outside a room (no role) the viewer always decides.
 */
export function decidesForRun(role: RoomRole | "" | undefined, driver: Author | undefined, me: string): boolean {
  if (!role) return true;
  if (role === "owner") return true;
  // A member made a viewer while their run is under way no longer decides.
  if (role === "viewer") return false;
  return !!driver && driver.name === me;
}

/**
 * The line shown to those who do not decide, naming who does. The run's
 * driver decides only while still a member: one who left the room or was made
 * a viewer leaves the decision to the owner alone. members is what is known
 * of the room's list; a driver it does not name has left, and without any
 * list the driver is taken to be a member.
 */
export function waitingLine(driver: Author | undefined, t: Translate, members?: ReadonlyArray<Pick<RoomMember, "username" | "role">>): string {
  if (!driver) return t("rooms.waitingOwner");
  const role = members ? members.find((m) => m.username === driver.name)?.role ?? "" : "member";
  return role === "member" || role === "owner" ? t("rooms.waitingFor", { name: driver.name }) : t("rooms.waitingOwnerOnly");
}

/** Whether the viewer may edit, withdraw or push in a queued message. */
export function ownsQueued(role: RoomRole | "" | undefined, author: Author | undefined, me: string): boolean {
  if (!role || role === "owner") return true;
  if (role === "viewer") return false;
  return !!author && author.name === me;
}

// ── Public rooms ────────────────────────────────────────────────────────────

export type RoomCardState = "joined" | "pending" | "declined" | "full" | "open";

/**
 * What a public room's card offers the person looking at it: the way in when
 * they are already a member, their request's state when they have asked, and
 * otherwise whether there is room to ask. A decline is shown even when the
 * room has since filled up: it is the answer to their own request.
 */
export function roomCardState(card: Pick<RoomCard, "my_role" | "request" | "members" | "max">): RoomCardState {
  if (card.my_role) return "joined";
  if (card.request === "pending") return "pending";
  if (card.request === "declined") return "declined";
  return card.members >= card.max ? "full" : "open";
}

/**
 * The room's first page, the conversation it was made with, for someone who
 * can open it: a public room's card names that conversation's Agent only to
 * the room's own people. Anyone else has nothing to open.
 */
export function roomFirstPage(room: { agent_id?: string; session_id?: string }): { agentId: string; sessionId: string } | null {
  return room.agent_id && room.session_id ? { agentId: room.agent_id, sessionId: room.session_id } : null;
}

/** When a declined account may ask again, as "in 5 h" or "in 20 min". */
export function roomRetryText(retryAt: number | undefined, t: Translate, now = Date.now()): string {
  const minutes = Math.ceil(Math.max(0, (retryAt ?? 0) - now) / 60000);
  if (minutes >= 60) return t("rooms.retryHours", { n: Math.ceil(minutes / 60) });
  return t("rooms.retryMinutes", { n: Math.max(1, minutes) });
}

/**
 * Whether the activity poll names a group conversation the page has not met:
 * one absent from the previous poll and from the conversation list on screen.
 * That is what being let into a room looks like (invited, or a request
 * approved), and the list should be read again. The first poll has nothing to
 * compare with and reports nothing; a room of another Agent, which this list
 * never holds, is reported once and not on every poll after.
 */
export function joinedRoomSince(previous: ReadonlySet<string> | null, current: readonly string[], listed: ReadonlySet<string>): boolean {
  return !!previous && current.some((sid) => !previous.has(sid) && !listed.has(sid));
}

/** The message key naming a role. */
export function roomRoleKey(role: RoomRole | ""): string {
  // Every account in a room is a member now; an old "viewer" row reads as one.
  return role === "owner" ? "rooms.owner" : "rooms.member";
}

export type RoomMemberAction = "transfer" | "remove";

/**
 * What the person looking at the member list may do to one of its rows. Only
 * the owner manages, and never their own row: a member can be handed the
 * room or removed. There are no viewers any more (2026-11-11). The server
 * holds the same rules.
 */
export function roomMemberActions(myRole: RoomRole | "", member: Pick<RoomMember, "username" | "role">, me: string): RoomMemberAction[] {
  if (myRole !== "owner" || member.username === me || member.role === "owner") return [];
  return ["transfer", "remove"];
}


/** The sentence announcing what a member did to the room. */
export function roomEventText(e: RoomEvent, t: Translate): string {
  if (e.kind === "participation") return t(e.subject === "every" ? "rooms.ev_participation_every" : e.subject === "auto" ? "rooms.ev_participation_auto" : "rooms.ev_participation_mention", { actor: e.actor });
  // A budget change carries the new figure, 0 for "no budget".
  if (e.kind === "budget") {
    const tokens = Number(e.subject) || 0;
    return tokens > 0 ? t("rooms.ev_budget", { actor: e.actor, tokens: roomTokensExact(tokens) }) : t("rooms.ev_budget_none", { actor: e.actor });
  }
  return t(`rooms.ev_${e.kind}`, { actor: e.actor, subject: e.subject ?? "" });
}

// ── Usage, budget and audit ─────────────────────────────────────────────────

/** A token count in full, grouped in threes whatever the language. */
export function roomTokensExact(n: number): string {
  return Math.max(0, Math.round(n)).toString().replace(/\B(?=(\d{3})+(?!\d))/g, ",");
}

/** A token count at a glance: "8,420", "1.2 万", "3.4M", as the language writes it.
 *  Chinese sets a number apart from the character after it (ui-details 34);
 *  Intl writes them closed up. */
export function roomTokens(n: number, locale: string): string {
  const value = Math.max(0, Math.round(n));
  if (value < 10_000) return roomTokensExact(value);
  try {
    const text = new Intl.NumberFormat(locale, { notation: "compact", maximumFractionDigits: 1 }).format(value);
    return locale.startsWith("zh") ? text.replace(/(\d)(?=\p{Script=Han})/gu, "$1 ") : text;
  } catch {
    return roomTokensExact(value);
  }
}

export type RoomBudgetLevel = "none" | "ok" | "near" | "spent";

/**
 * Where a room stands against its monthly budget: no budget set, room to
 * spare, four fifths gone (everyone is warned), or spent (new requests to the
 * Agent are refused). pct is whole percent, capped for display at 999.
 */
export function roomBudgetState(spent: number, budget: number | undefined): { level: RoomBudgetLevel; pct: number } {
  if (!budget || budget <= 0) return { level: "none", pct: 0 };
  const ratio = Math.max(0, spent) / budget;
  const pct = Math.min(999, Math.floor(ratio * 100));
  return { level: ratio >= 1 ? "spent" : ratio >= 0.8 ? "near" : "ok", pct };
}

/** What a budget field holds as tokens: empty means none; null means not a count. */
export function parseRoomBudget(text: string): number | null {
  const cleaned = text.replace(/[,\s_]/g, "");
  if (cleaned === "") return 0;
  if (!/^\d{1,15}$/.test(cleaned)) return null;
  return Number(cleaned);
}

// The kinds an audit line can have beyond the room events, and how the audit
// view groups all of them for narrowing.
const AUDIT_OWN_KINDS = new Set([
  "ask", "steer", "usage", "approve", "deny", "answer", "model", "policy", "rewind", "compact",
  "join_requested", "join_withdrawn", "join_declined", "file_save", "file_mkdir", "file_rename", "file_delete", "upload", "recall",
  "lend", "lend_share", "lend_withhold",
]);
// What a room is told about itself, each with an ev_ sentence.
const ROOM_EVENT_KINDS = new Set([
  "member_added", "viewer_added", "member_removed", "member_left", "renamed", "stopped", "participation",
  "owner_transferred", "role_viewer", "role_member", "visibility_public", "visibility_private",
  "join_approved", "join_approved_viewer", "budget", "agent_added", "agent_removed",
  "agent_mention_all", "agent_mention_self", "agent_mention_some",
]);
export const ROOM_AUDIT_GROUPS: Record<"requests" | "approvals" | "usage" | "files" | "room", readonly string[]> = {
  requests: ["ask", "steer"],
  approvals: ["approve", "deny", "answer", "lend", "lend_share", "lend_withhold"],
  usage: ["usage", "auto"],
  files: ["file_save", "file_mkdir", "file_rename", "file_delete", "upload", "recall"],
  room: [
    "member_added", "viewer_added", "member_removed", "member_left", "owner_transferred", "role_viewer", "role_member",
    "join_requested", "join_withdrawn", "join_declined", "join_approved", "join_approved_viewer",
    "renamed", "participation", "visibility_public", "visibility_private", "budget", "model", "policy", "rewind", "compact", "stopped",
    "agent_added", "agent_removed", "agent_mention_all", "agent_mention_self", "agent_mention_some",
  ],
};

/**
 * The sentence for one line of the audit ledger. Changes to the room read as
 * they do in the conversation; the rest have their own wording. A kind this
 * build does not know is shown by name rather than dropped: an audit that
 * hides lines is worse than one with a plain one.
 */
export function roomAuditText(e: RoomAuditEntry, t: Translate): string {
  const actor = roomActorName(e.actor ?? "", t);
  if (e.kind === "usage") return t("rooms.au_usage", { actor, tokens: roomTokensExact((e.usage?.input ?? 0) + (e.usage?.output ?? 0)) });
  // One judgement of whether to speak up unasked: what came of it, and why.
  if (e.kind === "auto") {
    const outcome = ["speak", "wait", "no", "held", "stale"].includes(e.subject ?? "") ? t(`rooms.autoOutcome_${e.subject}`) : (e.subject ?? "");
    return t("rooms.au_auto", { outcome, detail: e.detail ?? "" }).trim();
  }
  // Why a lent result was not shared, in words.
  if (e.kind === "lend_withhold" && ["declined", "timeout", "stopped"].includes(e.detail ?? "")) {
    return t("rooms.au_lend_withhold", { actor, subject: e.subject ?? "", detail: t(`rooms.lendReason_${e.detail}`) });
  }
  if (AUDIT_OWN_KINDS.has(e.kind)) return t(`rooms.au_${e.kind}`, { actor, subject: e.subject ?? "", detail: e.detail ?? "" });
  if (ROOM_EVENT_KINDS.has(e.kind)) return roomEventText({ kind: e.kind as RoomEvent["kind"], actor, subject: e.subject }, t);
  return [actor, e.kind, e.subject, e.detail].filter(Boolean).join(" · ");
}

/** The same sentence for a system line of the room log. */
export function roomSystemText(e: RoomLogEntry, t: Translate): string {
  return e.event ? roomEventText({ kind: e.event, actor: e.author?.name ?? "", subject: e.subject }, t) : "";
}

/** Whether a room event removed the viewer: their view of the room ends. */
export function removesViewer(e: RoomEvent, me: string): boolean {
  return (e.kind === "member_removed" || e.kind === "member_left") && e.subject === me;
}

// ── Phase two: members talk among themselves ────────────────────────────────

/** How long a member can take a message back; the server holds the same line. */
export const ROOM_RECALL_WINDOW_MS = 10 * 60 * 1000;

/**
 * Folds room-log lines into a log: one line per id, a later copy replacing an
 * earlier one (a recall), ordered by seq. The log it was given is not changed.
 */
export function mergeRoomLog(log: readonly RoomLogEntry[], incoming: readonly RoomLogEntry[]): RoomLogEntry[] {
  if (!incoming.length) return [...log];
  const byId = new Map(log.map((e) => [e.id, e] as const));
  for (const e of incoming) byId.set(e.id, e);
  return [...byId.values()].sort((a, b) => a.seq - b.seq);
}

/** Whether the viewer can still take this line back. */
export function canRecallRoomLine(e: RoomLogEntry, me: string, now: number): boolean {
  return e.kind === "chat" && !e.recalled && !!me && e.author?.name === me && now - e.ts < ROOM_RECALL_WINDOW_MS;
}

/** A request the viewer sent an Agent of the room, offered back on the
 * message itself: their own, within the same window, and only while it is the
 * newest request in that Agent's conversation (taking it back rewinds the
 * conversation to before it; web/room_recall.go). */
export function canRecallRoomRequest(user: { author?: { name: string } | null; ts?: number } | undefined, me: string, now: number, newest: boolean): boolean {
  return newest && !!user && !!me && user.author?.name === me && !!user.ts && now - user.ts < ROOM_RECALL_WINDOW_MS;
}

/**
 * Places room-log lines among the conversation's exchanges by time. A line
 * follows the last exchange that started at or before it, so chat written
 * while the Agent works sits under that work; lines older than every exchange
 * lead the conversation. An exchange without a start time (very old
 * transcripts, a compaction card) takes its predecessor's. Answer marks are
 * bookkeeping for unread counts and are not drawn.
 */
/** Anything a room page places among its exchanges by time: a room log
 * line, or another Agent's exchange (roomPeers.ts). */
export interface RoomPlaceable {
  kind: string;
  ts: number;
  agent?: { id: string };
  text?: string;
}

export function placeRoomLines<T extends RoomPlaceable>(starts: ReadonlyArray<number | undefined>, entries: readonly T[], pageAgent = ""): { lead: T[]; after: T[][] } {
  const lead: T[] = [];
  const after = starts.map(() => [] as T[]);
  const effective: number[] = [];
  let previous = -Infinity;
  for (const s of starts) {
    if (typeof s === "number" && s > previous) previous = s;
    effective.push(previous);
  }
  for (const e of entries) {
    // An answer mark is drawn only for another of the room's Agents: this
    // page's own answers are its exchanges.
    if (e.kind === "answer" && !otherAgentAnswer(e, pageAgent)) continue;
    let lo = 0, hi = effective.length;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if (effective[mid]! <= e.ts) lo = mid + 1;
      else hi = mid;
    }
    if (lo === 0) lead.push(e);
    else after[lo - 1]!.push(e);
  }
  return { lead, after };
}

/**
 * An Agent's Markdown as plain reading text, for the short excerpts a room
 * shows outside the conversation (another Agent's answer, messages brought
 * from a private conversation): emphasis, heading marks and code ticks go,
 * the words stay.
 */
export function roomPlainText(text: string): string {
  return text
    .replace(/^#{1,6}\s+/gm, "")
    .replace(/(\*\*|__)(?=\S)([\s\S]*?\S)\1/g, "$2")
    .replace(/`([^`\n]+)`/g, "$1")
    .replace(/^\s*[-*]\s+/gm, "• ");
}

/** Whether an answer line is another of the room's Agents' (with words to show). */
export function otherAgentAnswer(e: RoomPlaceable, pageAgent: string): boolean {
  return e.kind === "answer" && !!e.agent && !!pageAgent && e.agent.id !== pageAgent && !!e.text;
}

/** The name the `@` picker and a draft accept for the Agent besides its own. */
export const ROOM_AGENT_ALIAS = "Agent";

/** How many Agents a room can have, the first included; the server holds the same line. */
export const ROOM_MAX_AGENTS = 4;

interface MentionHit { start: number; end: number; name: string }

const asciiWord = /[A-Za-z0-9_]/;
const mentionLead = /[A-Za-z0-9._%+-]/;

/**
 * Finds `@name` runs for the given names. A name matches case-insensitively,
 * the longest first, after an `@` that does not continue a word (so an email
 * address is not a mention). An ASCII name must also end at a word boundary
 * ("@bobby" is not bob); a name ending in CJK can run straight into the
 * sentence ("@数据助手帮我…"), which is how such names are typed.
 */
function scanMentions(text: string, names: readonly string[]): MentionHit[] {
  const ordered = [...new Set(names.filter((n) => n.trim()))].sort((a, b) => b.length - a.length);
  const hits: MentionHit[] = [];
  const lower = text.toLowerCase();
  for (let i = text.indexOf("@"); i >= 0; i = text.indexOf("@", i + 1)) {
    if (i > 0 && mentionLead.test(text[i - 1]!)) continue;
    for (const name of ordered) {
      const end = i + 1 + name.length;
      if (lower.slice(i + 1, end) !== name.toLowerCase()) continue;
      const next = text[end];
      if (next !== undefined && asciiWord.test(name[name.length - 1]!) && asciiWord.test(next)) continue;
      hits.push({ start: i, end, name });
      i = end - 1;
      break;
    }
  }
  return hits;
}

/**
 * What a draft calls out: whether it names the Agent (by its name or as
 * "@Agent"), and which other members it mentions. The viewer's own name is
 * not a mention.
 */
export function roomMentions(text: string, agentName: string, members: readonly string[], me: string): { agent: boolean; members: string[] } {
  const memberSet = new Set(members);
  const names = [agentName, ...members, ROOM_AGENT_ALIAS].filter(Boolean);
  let agent = false;
  const named: string[] = [];
  for (const hit of scanMentions(text, names)) {
    if (memberSet.has(hit.name)) {
      if (hit.name !== me && !named.includes(hit.name)) named.push(hit.name);
    } else {
      agent = true;
    }
  }
  return { agent, members: named };
}

/**
 * The room's Agents a draft names, by id, in the order named: another of
 * them under its own name, the page's own Agent under its name or as
 * "@Agent". A message goes to one Agent, so the caller treats two as a
 * mistake to point out.
 */
export function roomNamedAgents(text: string, agents: readonly Pick<RoomAgent, "agent_id" | "name">[], pageAgent: string): string[] {
  const byName = new Map<string, string>();
  for (const a of agents) if (a.name.trim()) byName.set(a.name, a.agent_id);
  const out: string[] = [];
  for (const hit of scanMentions(text, [...byName.keys(), ROOM_AGENT_ALIAS])) {
    const id = byName.get(hit.name) ?? pageAgent;
    if (id && !out.includes(id)) out.push(id);
  }
  return out;
}

export interface RoomMentionSpan { start: number; end: number; name: string; kind: "agent" | "member" }

/**
 * Where a text calls out the room's Agents (by name, or as "@Agent") and its
 * members — the same runs the server and the destination hint go by — each
 * marked Agent or member, for drawing them as pills in the composer and in
 * the requests already sent. A name both an Agent and a member carry counts
 * as the Agent.
 */
export function roomMentionSpans(text: string, agents: readonly string[], members: readonly string[]): RoomMentionSpan[] {
  const agentSet = new Set(agents.filter(Boolean));
  return scanMentions(text, [...agentSet, ...members, ROOM_AGENT_ALIAS]).map((hit) => ({
    start: hit.start,
    end: hit.end,
    name: hit.name,
    kind: agentSet.has(hit.name) || hit.name === ROOM_AGENT_ALIAS || !members.includes(hit.name) ? "agent" : "member",
  }));
}

/** A chat line in runs of plain text and the `@name`s it calls out. */
export function roomLineSegments(text: string, mentions: readonly string[]): Array<{ text: string; mention?: string }> {
  const out: Array<{ text: string; mention?: string }> = [];
  let at = 0;
  for (const hit of scanMentions(text, mentions)) {
    if (hit.start > at) out.push({ text: text.slice(at, hit.start) });
    out.push({ text: text.slice(hit.start, hit.end), mention: hit.name });
    at = hit.end;
  }
  if (at < text.length) out.push({ text: text.slice(at) });
  return out;
}

/** How many files one chat line may carry; the server holds the same line. */
export const ROOM_MESSAGE_MAX_FILES = 9;

/** Whether members' plain messages stay in the room as chat: "mention", and
 * "auto", where the Agent may also speak up on its own. */
export function roomKeepsChatIn(participation: RoomParticipation | undefined): boolean {
  return participation === "mention" || participation === "auto";
}

/** The ledger's name for what the Agent spends speaking up unasked; no
 * account can be called this. */
export const ROOM_AUTO_ACTOR = "/auto";

/** An account name as the room's usage and audit show it. */
export function roomActorName(actor: string, t: Translate): string {
  return actor === ROOM_AUTO_ACTOR ? t("rooms.autoActor") : actor;
}

/**
 * Where a draft goes. In a room that hands the Agent every message, every
 * draft is a request. In a room that keeps chat among members, a draft is a
 * request when it names the Agent, or when it carries what only a request can
 * (a folder, Skills, references, picked page elements). chatCanCarry says the
 * draft holds nothing but words, images and plain files.
 */
export function roomDestination(participation: RoomParticipation | undefined, namesAgent: boolean, chatCanCarry: boolean): "agent" | "room" {
  if (!roomKeepsChatIn(participation)) return "agent";
  return namesAgent || !chatCanCarry ? "agent" : "room";
}

/**
 * What to tell a member after taking a line back: whether the Agent already
 * holds a copy, and what became of the line's files.
 */
export function roomRecallNotice(result: { seen_by_agent: boolean; files_removed?: number; files_kept?: number }, t: Translate): string {
  const parts = [t(result.seen_by_agent ? "rooms.recallSeen" : "rooms.recallDone")];
  if (result.files_removed) parts.push(t("rooms.recallFilesRemoved", { n: result.files_removed }));
  if (result.files_kept) parts.push(t("rooms.recallFilesKept", { n: result.files_kept }));
  // A separator rather than a sentence: the parts end differently from one
  // language to the next.
  return parts.join(" · ");
}

/**
 * The note under a request saying what the Agent read alongside it: how many
 * room lines, how many were left out, and how many shared images it was
 * handed to look at.
 */
export function roomContextNote(ctx: { count: number; omitted: number; images?: number }, t: Translate): string {
  const lines = ctx.omitted ? t("rooms.agentSawOmitted", { n: ctx.count, m: ctx.omitted }) : t("rooms.agentSaw", { n: ctx.count });
  return ctx.images ? lines + t("rooms.agentSawImages", { n: ctx.images }) : lines;
}

/** A file's size the way a chat bubble shows it. */
export function roomFileSize(bytes: number | undefined): string {
  if (!bytes || bytes < 0) return "";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(bytes < 10 * 1024 ? 1 : 0)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export interface RoomMentionCandidate { name: string; kind: "agent" | "member"; online: boolean }

/**
 * What the `@` picker offers for the text typed after `@`: the Agent first,
 * then the other members, names starting with the text ahead of names that
 * merely contain it.
 */
export function roomMentionCandidates(query: string, agentName: string, members: readonly string[], me: string, online: readonly string[], otherAgents: readonly string[] = []): RoomMentionCandidate[] {
  const q = query.trim().toLowerCase();
  const rank = (...names: string[]) => {
    if (!q) return 1;
    const lowered = names.filter(Boolean).map((n) => n.toLowerCase());
    if (lowered.some((n) => n.startsWith(q))) return 2;
    return lowered.some((n) => n.includes(q)) ? 1 : 0;
  };
  const on = new Set(online);
  const out: Array<RoomMentionCandidate & { score: number; order: number }> = [];
  const agentScore = rank(agentName, ROOM_AGENT_ALIAS);
  if (agentName && agentScore) out.push({ name: agentName, kind: "agent", online: true, score: agentScore + 0.5, order: 0 });
  // The room's other Agents follow the page's own, before the members.
  otherAgents.forEach((name, i) => {
    const score = rank(name);
    if (name && name !== agentName && score) out.push({ name, kind: "agent", online: true, score: score + 0.25, order: 0.1 + i / 100 });
  });
  members.forEach((name, i) => {
    if (name === me) return;
    const score = rank(name);
    if (score) out.push({ name, kind: "member", online: on.has(name), score, order: i + 1 });
  });
  return out.sort((a, b) => b.score - a.score || a.order - b.order).map(({ name, kind, online }) => ({ name, kind, online }));
}

/**
 * The `<room_events>` block a run was handed, as its line counts, for the
 * note under the request that says what the Agent read alongside it.
 */
export function roomEventsCounts(text: string): { count: number; omitted: number } | null {
  const m = /^<room_events\b([^>]*)>/.exec(text);
  if (!m) return null;
  const attr = (name: string) => Number(new RegExp(`\\b${name}="(\\d+)"`).exec(m[1]!)?.[1] ?? 0);
  return { count: attr("count"), omitted: attr("omitted") };
}
