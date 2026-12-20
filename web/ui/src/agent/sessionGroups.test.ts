import { describe, expect, it } from "vitest";
import type { SessionInfo } from "@/api/types";
import { archivedSessions, calendarDaysAgo, finishedElsewhere, groupSessionsByTime, resumeCardTime, resumeKinds, resumePlans, resumeWhen, rowStatus, rowTimeText, viewGroups, waitingSessions } from "./sessionGroups";

// Walkthrough 32: under 昨天 a row says the time of day; the heading already
// says yesterday, and three rows all saying it again could not be told apart.
describe("rowTimeText", () => {
  const now = new Date(2026, 10, 15, 10, 0).getTime();
  it("gives yesterday's rows their time of day", () => {
    expect(rowTimeText(new Date(2026, 10, 14, 17, 21).getTime(), "yesterday", now, "zh-CN")).toBe("17:21");
  });
  it("says how long ago everywhere else", () => {
    expect(rowTimeText(new Date(2026, 10, 15, 7, 0).getTime(), "today", now, "zh-CN")).toMatch(/3\s*小时前/);
    expect(rowTimeText(new Date(2026, 10, 14, 17, 21).getTime(), "pinned", now, "zh-CN")).toBe("昨天");
  });
});

const at = (y: number, m: number, d: number, h = 12, min = 0) => new Date(y, m - 1, d, h, min).getTime();
const NOW = at(2026, 11, 13, 10, 30); // a Friday
const row = (id: string, updated: number | undefined, extra: Partial<SessionInfo> = {}): SessionInfo => ({ id, path: `/s/${id}`, title: id, messages: 1, updated, ...extra });

describe("groupSessionsByTime", () => {
  it("puts each session under today, yesterday, the past seven days or earlier, newest first", () => {
    const groups = groupSessionsByTime([
      row("old", at(2026, 11, 1)),
      row("today-early", at(2026, 11, 13, 0, 5)),
      row("yesterday-late", at(2026, 11, 12, 23, 59)),
      row("today-late", at(2026, 11, 13, 10, 0)),
      row("monday", at(2026, 11, 9)),
      row("six-days", at(2026, 11, 7)),
      row("seven-days", at(2026, 11, 6)),
    ], NOW);
    expect(groups.map(g => [g.key, g.sessions.map(s => s.id)])).toEqual([
      ["today", ["today-late", "today-early"]],
      ["yesterday", ["yesterday-late"]],
      ["week", ["monday", "six-days"]],
      ["earlier", ["seven-days", "old"]],
    ]);
  });

  it("keeps pinned sessions together on top, whatever their age", () => {
    const groups = groupSessionsByTime([row("a", at(2026, 11, 13)), row("p", at(2025, 1, 1), { pinned: true })], NOW);
    expect(groups.map(g => g.key)).toEqual(["pinned", "today"]);
    expect(groups[0].sessions.map(s => s.id)).toEqual(["p"]);
  });

  it("lists a session waiting for you first in its group", () => {
    const groups = groupSessionsByTime([row("new", at(2026, 11, 13, 10)), row("asks", at(2026, 11, 13, 8))], NOW, id => id === "asks");
    expect(groups[0].sessions.map(s => s.id)).toEqual(["asks", "new"]);
  });

  it("uses the creation time when a session has no update yet, and files one with neither as earlier", () => {
    const groups = groupSessionsByTime([row("created", undefined, { created: at(2026, 11, 13, 9) }), row("unknown", undefined)], NOW);
    expect(groups.map(g => [g.key, g.sessions.map(s => s.id)])).toEqual([["today", ["created"]], ["earlier", ["unknown"]]]);
  });

  it("leaves out empty groups", () => {
    expect(groupSessionsByTime([], NOW)).toEqual([]);
  });
});

describe("calendarDaysAgo", () => {
  it("counts calendar days, not 24-hour spans", () => {
    expect(calendarDaysAgo(at(2026, 11, 12, 23, 59), at(2026, 11, 13, 0, 1))).toBe(1);
    expect(calendarDaysAgo(at(2026, 11, 13, 0, 1), at(2026, 11, 13, 23, 59))).toBe(0);
  });
});

describe("rowStatus", () => {
  const none = { waiting: false, running: false, stopped: false, unread: false, fresh: false };
  it("says one thing, the most pressing", () => {
    expect(rowStatus({ ...none, waiting: true, running: true, fresh: true })).toBe("waiting");
    expect(rowStatus({ ...none, running: true, unread: true })).toBe("running");
    // Stopped at a step nobody confirmed: below a run in progress (a stale
    // "unconfirmed" from the list never hides one), above everything quieter.
    expect(rowStatus({ ...none, stopped: true, running: true })).toBe("running");
    expect(rowStatus({ ...none, stopped: true, unread: true, fresh: true })).toBe("stopped");
    expect(rowStatus({ ...none, unread: true, fresh: true })).toBe("unread");
    expect(rowStatus({ ...none, fresh: true })).toBe("fresh");
    expect(rowStatus(none)).toBe("time");
  });

  // Going on by itself after a provider's usage limit: below anything that
  // waits on the person or runs, above a room's count and a fresh result —
  // which a run that stopped at the limit just left.
  it("puts the time a conversation goes on by itself below what waits on you", () => {
    expect(rowStatus({ ...none, resuming: true, stopped: true })).toBe("stopped");
    expect(rowStatus({ ...none, resuming: true, unread: true, fresh: true })).toBe("resuming");
    expect(rowStatus({ ...none, resuming: false, fresh: true })).toBe("fresh");
  });
});

// The sidebar's "15:45 自动继续" (core-finish's plans to go on at a time).
describe("resumeWhen", () => {
  const now = at(2026, 11, 16, 10, 30);
  it("writes the clock alone today", () => {
    expect(resumeWhen(at(2026, 11, 16, 15, 45), now, "zh-CN")).toBe("15:45");
  });
  it("puts the day before it on any other day, as the list's dates are written", () => {
    expect(resumeWhen(at(2026, 11, 17, 0, 15), now, "zh-CN")).toMatch(/^11\s*月\s*17\s*日 00:15$/);
    expect(resumeWhen(at(2027, 1, 2, 9, 5), now, "zh-CN")).toMatch(/^2027\s*年\s*1\s*月\s*2\s*日 09:05$/);
  });
});

describe("resumePlans", () => {
  it("keeps the rows with a time to go on, by id", () => {
    expect(resumePlans([row("a", NOW, { resume_at: 1_800_000_000_000 }), row("b", NOW), row("c", NOW, { resume_at: 0 })])).toEqual({ a: 1_800_000_000_000 });
  });
  it("and the limit each waits on, for the plans there are", () => {
    expect(resumeKinds([
      row("a", NOW, { resume_at: 1_800_000_000_000, resume_kind: "usage" }),
      row("b", NOW, { resume_at: 1_800_000_000_000 }),
      row("c", NOW, { resume_kind: "usage" }),
    ])).toEqual({ a: "usage" });
  });
});

// The time in the card's own sentence ("额度用完，15:45 自动继续"), which the
// row's tip and reader say too (the 11-16 recheck, N6).
describe("resumeCardTime", () => {
  const now = at(2026, 11, 16, 10, 30);
  it("is the clock on the same day, as on the card", () => {
    expect(resumeCardTime(at(2026, 11, 16, 15, 45), now, "zh-CN")).toBe("15:45");
  });
  it("is the whole moment on another day", () => {
    expect(resumeCardTime(at(2026, 11, 17, 0, 15), now, "zh-CN")).toMatch(/2026.*11.*17.*00:15/);
  });
});

// Parity 10: the archive, and what waits on the person, as views of the list.
describe("the sidebar's views", () => {
  const list = [
    row("put-away", at(2026, 11, 12), { archived: true }),
    row("put-away-older", at(2026, 11, 1), { archived: true }),
    row("put-away-but-waiting", at(2026, 11, 13, 9), { archived: true, unconfirmed: true }),
    row("open", at(2026, 11, 13, 8)),
    row("needs-a-decision", at(2026, 11, 10)),
  ];
  const needsYou = (s: SessionInfo) => s.id === "needs-a-decision" || !!s.unconfirmed;

  it("leaves what was put away out of the whole list's groups", () => {
    const ids = groupSessionsByTime(list, NOW).flatMap((g) => g.sessions.map((s) => s.id));
    expect(ids).toEqual(["open", "needs-a-decision"]);
  });
  it("lists what waits on the person, archived or not, newest first", () => {
    expect(waitingSessions(list, needsYou).map((s) => s.id)).toEqual(["put-away-but-waiting", "needs-a-decision"]);
  });
  it("lists the archive newest first", () => {
    expect(archivedSessions(list).map((s) => s.id)).toEqual(["put-away-but-waiting", "put-away", "put-away-older"]);
  });
  it("gives each view one group, kept even when empty so the view can say so", () => {
    expect(viewGroups("waiting", [row("open", NOW)], NOW, () => false, () => false)).toEqual([{ key: "waiting", sessions: [] }]);
    expect(viewGroups("archived", list, NOW, () => false, needsYou).map((g) => g.key)).toEqual(["archived"]);
    expect(viewGroups("all", list, NOW, () => false, needsYou).map((g) => g.key)).toEqual(["today", "week"]);
  });
});

describe("finishedElsewhere", () => {
  it("marks runs that ended in sessions not on screen", () => {
    expect(finishedElsewhere({ a: true, b: true, c: true }, { c: true }, "a")).toEqual(["b"]);
    expect(finishedElsewhere({}, { a: true }, null)).toEqual([]);
  });
});
