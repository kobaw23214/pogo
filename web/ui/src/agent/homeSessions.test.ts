import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { SessionHit, SessionInfo } from "@/api/types";
import { isRouterSession } from "./assistantMode";
import type { PlatformAgent } from "./platformTypes";
import { chooseBootSession, requestedSessionId } from "./studioContext";
import {
  HOME_RECENT_MAX,
  HOME_RECENT_PAGE,
  foundConversations,
  homeSessionPath,
  leaveLocateOnOpen,
  reachedBack,
  recentConversations,
  recentConversationPage,
  recentSettled,
  takeLocateOnOpen,
} from "./homeSessions";

const agent = (id: string, status: "ready" | "draft" = "ready"): PlatformAgent => ({
  id, name: `Agent ${id}`, description: "", instructions: "", model: "m", color: "#5965e8", icon: "spark", category: "general",
  starters: [], status, revision: 1, created_at: "", updated_at: "", conversation_count: 0,
});
const row = (id: string, updated: number, more: Partial<SessionInfo> = {}): SessionInfo => ({
  id, path: "", title: `title ${id}`, messages: 1, updated, agent_id: "a", ...more,
});

describe("the Agents page's recent conversations", () => {
  const agents = [agent("a"), agent("b"), agent("d", "draft")];

  it("lists the latest five in which something was said, newest first, each with its Agent", () => {
    const rows = [row("s1", 10), row("s2", 70, { agent_id: "b" }), row("s3", 30), row("s4", 50), row("s5", 20), row("s6", 60), row("s7", 40)];
    const recent = recentConversations(rows, agents);
    expect(recent.map((r) => r.session.id)).toEqual(["s2", "s6", "s4", "s7", "s3"]);
    expect(recent[0]!.agent.id).toBe("b");
    expect(recent).toHaveLength(HOME_RECENT_MAX);
  });

  it("lists both modes for published Agents with messages, without group conversations or duplicates", () => {
    const rows = [
      row("plain", 90, { agent_id: undefined }),
      row("room", 80, { room: { id: "r", members: 2, my_role: "member", workspace: "", participation: "open" } as never }),
      row("router", 70, { assistant: { role: "router" } }),
      row("draft", 60, { agent_id: "d" }),
      row("gone", 50, { agent_id: "x" }),
      row("empty", 40, { messages: 0 }),
      row("empty-router", 35, { assistant: { role: "router" }, messages: 0 }),
      row("kept", 30),
      row("kept", 30),
      row("worker", 20, { assistant: { role: "worker", work_id: "w1" } }),
    ];
    expect(recentConversations(rows, agents).map((r) => [r.session.id, r.kind])).toEqual([
      ["router", "assistant"], ["kept", "session"], ["worker", "session"],
    ]);
  });

  it("knows when the pages read settle the list", () => {
    const five = recentConversations([row("s1", 50), row("s2", 40), row("s3", 30), row("s4", 20), row("s5", 10)], agents);
    // No more pages: whatever there is.
    expect(recentSettled([], false, Infinity)).toBe(true);
    // Five in hand and nothing unread is newer than the fifth.
    expect(recentSettled(five, true, 10)).toBe(true);
    // Fewer than five, and more pages.
    expect(recentSettled(five.slice(0, 3), true, 30)).toBe(false);
    // Five in hand, but one is a pinned old one: an unread page may hold newer.
    const pinnedOld = recentConversations([row("s1", 50), row("s2", 40), row("s3", 30), row("s4", 20), row("p", 1, { pinned: true })], agents);
    const reached = reachedBack([row("s1", 50), row("s2", 40), row("s3", 30), row("s4", 20), row("p", 1, { pinned: true })]);
    expect(reached).toBe(20);
    expect(recentSettled(pinnedOld, true, reached)).toBe(false);
  });

  it("reveals twenty more at a time and has no more at the end", () => {
    const rows = Array.from({ length: 48 }, (_, i) => row(`s${i}`, 100 - i));
    let max = HOME_RECENT_MAX;
    const first = recentConversationPage(rows, agents, false);
    expect(first.recent).toHaveLength(5);
    expect(first.hasMore).toBe(true);
    for (const count of [25, 45, 48]) {
      max += HOME_RECENT_PAGE;
      const page = recentConversationPage(rows, agents, false, max);
      expect(page.recent).toHaveLength(count);
      expect(page.recent.slice(0, 5)).toEqual(first.recent);
      expect(page.hasMore).toBe(count < rows.length);
    }
  });

  it("offers more from unread pages, but not for five or fewer at the end", () => {
    const rows = Array.from({ length: 5 }, (_, i) => row(`s${i}`, 10 - i));
    expect(recentConversationPage(rows, agents, true).hasMore).toBe(true);
    expect(recentConversationPage(rows, agents, false).hasMore).toBe(false);
    expect(recentConversationPage(rows.slice(0, 3), agents, false).hasMore).toBe(false);
  });

  it("still reads past an old pinned row to settle an expanded list", () => {
    const rows = [row("p", 1, { pinned: true }), ...Array.from({ length: 24 }, (_, i) => row(`s${i}`, 100 - i))];
    const max = HOME_RECENT_MAX + HOME_RECENT_PAGE;
    expect(recentSettled(recentConversations(rows, agents, max), true, reachedBack(rows), max)).toBe(false);
    rows.push(row("newer", 50));
    const recent = recentConversations(rows, agents, max);
    expect(recentSettled(recent, true, reachedBack(rows), max)).toBe(true);
    expect(recent[recent.length - 1]!.session.id).toBe("newer");
  });

  it("links to the exact assistant or session even when a different chat is remembered", () => {
    const rows = [row("s1", 20), row("router", 10, { assistant: { role: "router" } })];
    const recent = recentConversations(rows, agents);
    expect(recent.map(homeSessionPath)).toEqual(["/manage/agents/a/chat?c=s1", "/manage/agents/a/chat?c=router"]);
    const fromLink = (row: typeof recent[number], remembered: string) =>
      chooseBootSession(rows, requestedSessionId(homeSessionPath(row).split("?")[1]!), remembered);
    expect(isRouterSession(rows, fromLink(recent[1]!, "s1"))).toBe(true);
    expect(isRouterSession(rows, fromLink(recent[0]!, "router"))).toBe(false);
  });
});

describe("the conversations the Agents page's search finds", () => {
  const agents = [agent("a")];
  const hit = (id: string, title: string, block?: string): SessionHit => ({
    ...row(id, 1, { title }), score: -1, blocks: block ? [{ text: block, anchor: block }] : undefined,
  });

  it("lists the ones whose name has it first, then the ones where it was said", () => {
    const found = foundConversations([
      { ...hit("said1", "Monday", "we spoke of the pangolin"), assistant: { role: "router" } },
      hit("named", "The pangolin plan"),
      hit("said2", "Tuesday", "a pangolin again"),
      hit("neither", "Wednesday"),
    ], agents, "Pangolin");
    expect(found.map((f) => f.session.id)).toEqual(["named", "said1", "said2"]);
    expect(found.map((f) => f.kind)).toEqual(["session", "assistant", "session"]);
    // The name says it: no sentence beside it, which would often repeat it.
    expect(found[0]!.block).toBeUndefined();
    expect(found[1]!.block?.anchor).toBe("we spoke of the pangolin");
  });

  it("keeps search at eight results when the recent list expands", () => {
    const hits = Array.from({ length: 30 }, (_, i) => hit(`s${i}`, `pangolin ${i}`));
    const before = foundConversations(hits, agents, "pangolin");
    recentConversationPage(hits, agents, false, HOME_RECENT_MAX + HOME_RECENT_PAGE);
    expect(before).toHaveLength(8);
    expect(foundConversations(hits, agents, "pangolin")).toEqual(before);
  });
});

describe("landing on what was found", () => {
  // The tab's own storage, as a page has it.
  beforeEach(() => {
    const kept = new Map<string, string>();
    vi.stubGlobal("sessionStorage", {
      getItem: (key: string) => kept.get(key) ?? null,
      setItem: (key: string, value: string) => void kept.set(key, String(value)),
      removeItem: (key: string) => void kept.delete(key),
    });
  });
  afterEach(() => vi.unstubAllGlobals());

  it("is handed over once, to that conversation, while it is fresh", () => {
    leaveLocateOnOpen({ sid: "s1", anchor: "the pangolin", query: "pangolin" }, 1000);
    expect(takeLocateOnOpen("s2", 1500)).toBeNull();
    // Taken or not, it is gone: another page never lands on it later.
    expect(takeLocateOnOpen("s1", 1500)).toBeNull();

    leaveLocateOnOpen({ sid: "s1", anchor: "the pangolin", query: "pangolin" }, 1000);
    expect(takeLocateOnOpen("s1", 1500)).toEqual({ sid: "s1", anchor: "the pangolin", query: "pangolin" });
    expect(takeLocateOnOpen("s1", 1600)).toBeNull();

    leaveLocateOnOpen({ sid: "s1", anchor: "the pangolin", query: "pangolin" }, 1000);
    expect(takeLocateOnOpen("s1", 1000 + 61_000)).toBeNull();
  });
});
