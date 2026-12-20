// The Agents page's conversations (walk of 2026-11-15, items 2 and 3): the
// caller's most recent ones across Agents, one click from the page; and, while
// something is typed in the page's search field, the ones it is found in, by
// name or by what was said.
//
// Both come from the account-wide list and search, whose rows name their
// Agent (web/session_pages.go) and whether the row is its assistant window.
// Both modes appear for published Agents on this page. Group conversations
// have their own page, and draft Agents open in the editor.

import type { SearchBlock, SessionHit, SessionInfo } from "@/api/types";
import type { AssistantView } from "./assistantMode";
import type { PlatformAgent } from "./platformTypes";
import { studioPath } from "./studioContext";

/** How many recent conversations the page lists at first. */
export const HOME_RECENT_MAX = 5;
/** How many more conversations each request to expand the list reveals. */
export const HOME_RECENT_PAGE = 20;
/** How many found conversations the page lists. */
export const HOME_FOUND_MAX = 8;

export interface HomeSession {
  session: SessionInfo;
  agent: PlatformAgent;
  kind: AssistantView;
  /** When it was last active, in ms. */
  at: number;
  /** A run in it waits on the person: a confirmation, a question. */
  waiting?: boolean;
}

export interface HomeSessionHit extends HomeSession {
  /** The first stretch of the conversation that matched; absent when only its name did. */
  block?: SearchBlock;
}

/** When a conversation was last active: its transcript's last change, else its start. */
export const lastActive = (row: Pick<SessionInfo, "updated" | "created">): number => row.updated || row.created || 0;

function toHomeSession(session: SessionInfo, agents: ReadonlyMap<string, PlatformAgent>): HomeSession | null {
  if (!session.agent_id || session.room) return null;
  const agent = agents.get(session.agent_id);
  if (agent?.status !== "ready") return null;
  return { session, agent, kind: session.assistant?.role === "router" ? "assistant" : "session", at: lastActive(session) };
}

const byId = (agents: readonly PlatformAgent[]) => new Map(agents.map((agent) => [agent.id, agent]));

/**
 * The conversations to list as recent: the latest `max` in which something
 * was said, most recently active first. `rows` is what the list's pages gave
 * so far, in any order (the first page puts pinned ones in front).
 */
export function recentConversations(rows: readonly SessionInfo[], agents: readonly PlatformAgent[], max = HOME_RECENT_MAX): HomeSession[] {
  const known = byId(agents);
  const seen = new Set<string>();
  const out: HomeSession[] = [];
  for (const session of rows) {
    if (seen.has(session.id) || !session.messages) continue;
    const row = toHomeSession(session, known);
    if (!row) continue;
    seen.add(session.id);
    out.push(row);
  }
  return out.sort((a, b) => b.at - a.at || (a.session.id < b.session.id ? 1 : -1)).slice(0, max);
}

/** A short list, with more either already read or on the next server page. */
export function recentConversationPage(rows: readonly SessionInfo[], agents: readonly PlatformAgent[], more: boolean, max = HOME_RECENT_MAX) {
  const recent = recentConversations(rows, agents, max + 1);
  return { recent: recent.slice(0, max), hasMore: more || recent.length > max };
}

/**
 * How far down the list the pages read so far reach: the last activity of the
 * oldest row that is neither pinned nor a group conversation. Pages come
 * newest first among those rows, so every conversation not read yet is older
 * than this; the pinned ones are all on the first page, however old.
 * Infinity when no such row was read.
 */
export function reachedBack(rows: readonly SessionInfo[]): number {
  let reached = Infinity;
  for (const row of rows) if (!row.pinned && !row.room) reached = Math.min(reached, lastActive(row));
  return reached;
}

/**
 * Whether the pages read so far settle the recent list: there are no more
 * pages, or `max` conversations are in hand and none of them is older than
 * where the pages reach (`reachedBack`). An old pinned conversation in the
 * list does not settle it: a page not read yet may hold a newer one.
 */
export function recentSettled(recent: readonly HomeSession[], more: boolean, reached: number, max = HOME_RECENT_MAX): boolean {
  if (!more) return true;
  return recent.length >= max && recent[max - 1]!.at >= reached;
}

/**
 * The conversations a search found, as the page lists them: the ones whose
 * name has what was typed first, then the ones where it was said, each group
 * in the server's order (best match first).
 */
export function foundConversations(hits: readonly SessionHit[], agents: readonly PlatformAgent[], query: string, max = HOME_FOUND_MAX): HomeSessionHit[] {
  const known = byId(agents);
  const needle = query.trim().toLowerCase();
  const named: HomeSessionHit[] = [];
  const said: HomeSessionHit[] = [];
  for (const hit of hits) {
    const session = toHomeSession(hit, known);
    if (!session) continue;
    const row: HomeSessionHit = { ...session, block: hit.blocks?.[0] };
    // Found by its name: the name says it, as in the palette; no sentence
    // beside it, which would often be the same words twice.
    if (needle && (hit.title || "").toLowerCase().includes(needle)) named.push({ ...row, block: undefined });
    else if (row.block) said.push(row);
    // A hit with neither (the index matched a word form the name does not
    // show) has nothing to show for itself: left out.
  }
  return [...named, ...said].slice(0, max);
}

/** The managed chat opens in the mode of the conversation named by ?c=. */
export function homeSessionPath(row: Pick<HomeSession, "session" | "agent">): string {
  return studioPath(row.agent.id, row.session.id, { managedChat: true });
}

// ── Landing on the sentence ─────────────────────────────────────────────────
//
// A found conversation opens on what matched. The Agents page is another page
// than the conversation's, so what to land on is handed over in the tab's own
// storage, once: the conversation page takes it when it has opened that
// conversation (agent/page/useBoot.ts) and nothing else ever reads it. The
// address stays the plain link to the conversation.

const LOCATE_KEY = "pogo:locate-on-open";
/** A hand-over older than this was for a page that never opened. */
const LOCATE_TTL_MS = 60_000;

export interface LocateOnOpen {
  /** The conversation. */
  sid: string;
  /** The matched stretch verbatim, to find the message that holds it. */
  anchor: string;
  /** What was typed, to mark it in the conversation. */
  query: string;
}

export function leaveLocateOnOpen(target: LocateOnOpen, now = Date.now()): void {
  try {
    sessionStorage.setItem(LOCATE_KEY, JSON.stringify({ ...target, at: now }));
  } catch {
    // Private mode: the conversation opens at its latest instead.
  }
}

/** Takes the hand-over if it is for this conversation; it is gone either way. */
export function takeLocateOnOpen(sid: string, now = Date.now()): LocateOnOpen | null {
  try {
    const raw = sessionStorage.getItem(LOCATE_KEY);
    if (!raw) return null;
    sessionStorage.removeItem(LOCATE_KEY);
    const value = JSON.parse(raw) as Partial<LocateOnOpen> & { at?: number };
    if (value.sid !== sid || typeof value.anchor !== "string" || !value.anchor || typeof value.query !== "string") return null;
    if (typeof value.at !== "number" || now - value.at > LOCATE_TTL_MS || now < value.at) return null;
    return { sid, anchor: value.anchor, query: value.query };
  } catch {
    return null;
  }
}
