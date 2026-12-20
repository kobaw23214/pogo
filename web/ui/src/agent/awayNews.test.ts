import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setLocale } from "@/i18n";
import type { BackgroundTaskRun } from "@/api/taskCenterApi";
import type { RoomLogEntry } from "@/api/types";
import { NEWS_POLL_MS, createMentionWatch, createTaskWatch, newestMention, taskRunEnd, type MentionWatchDeps, type RoomUnread, type TaskWatchDeps } from "./awayNews";
import type { Notice } from "./notifications";

// Board 42's last two rows: someone names the user in a group conversation,
// and a background task's run ends — told by a system notification when the
// page is not being looked at.

beforeEach(() => { setLocale("zh-CN"); });
afterEach(() => { vi.restoreAllMocks(); });

function clock() {
  let now = 0;
  const timers: { at: number; run: () => void }[] = [];
  return {
    timers,
    later: (run: () => void, ms: number) => { const timer = { at: now + ms, run }; timers.push(timer); return timer; },
    cancel: (handle: unknown) => { const at = timers.indexOf(handle as never); if (at >= 0) timers.splice(at, 1); },
    /** Lets `ms` pass: what is due runs, and what it started settles. */
    async pass(ms = NEWS_POLL_MS) {
      now += ms;
      const due = timers.filter((t) => t.at <= now);
      for (const timer of due) timers.splice(timers.indexOf(timer), 1);
      for (const timer of due) timer.run();
      for (let i = 0; i < 6; i += 1) await new Promise((resolve) => setTimeout(resolve, 0));
    },
  };
}

const line = (seq: number, name: string, text: string, mentions: string[] = [], extra: Partial<RoomLogEntry> = {}): RoomLogEntry =>
  ({ seq, id: `l${seq}`, ts: seq, kind: "chat", author: { id: name, name }, text, mentions, ...extra });

describe("the line a mention is about", () => {
  const lines = [line(1, "bob", "@alice 早上的数字对吗", ["alice"]), line(2, "alice", "对的"), line(3, "carol", "周五前要"), line(4, "bob", "@alice 周五前能给我吗？", ["alice"]), line(5, "carol", "+1")];

  it("is the newest one that names the user, said by someone else", () => {
    expect(newestMention(lines, "alice")?.seq).toBe(4);
    expect(newestMention(lines, "carol")).toBeUndefined();
  });
  it("is looked for only among the lines that are new since the last look", () => {
    // Two new lines by others: 4 and 5. One: only 5, which names nobody.
    expect(newestMention(lines, "alice", 2)?.seq).toBe(4);
    expect(newestMention(lines, "alice", 1)).toBeUndefined();
  });
  it("is never the user's own line, a line taken back, or an Agent's answer", () => {
    expect(newestMention([line(1, "alice", "@alice 记一下", ["alice"])], "alice")).toBeUndefined();
    expect(newestMention([line(1, "bob", "", ["alice"], { recalled: true })], "alice")).toBeUndefined();
    expect(newestMention([line(1, "bob", "@alice", ["alice"], { kind: "answer" })], "alice")).toBeUndefined();
  });
});

function mentionHarness(over: Partial<MentionWatchDeps> = {}) {
  const c = clock();
  const pushed: Notice[] = [];
  const answers: (RoomUnread | Error)[] = [];
  const fetched: string[] = [];
  let inFront = false;
  const logs: Record<string, RoomLogEntry[]> = { r1: [line(7, "bob", "@alice 周五前能给我吗？", ["alice"])], r2: [line(3, "carol", "@alice 看一下这个", ["alice"])] };
  const deps: MentionWatchDeps = {
    rooms: vi.fn(async () => { const next = answers.shift() ?? {}; if (next instanceof Error) throw next; return next; }),
    lines: vi.fn(async (sid: string) => { fetched.push(sid); return logs[sid] ?? []; }),
    me: () => "alice",
    title: (sid) => ({ r1: "产品周会", r2: "" } as Record<string, string>)[sid] ?? "",
    push: (notice) => { if (notice) pushed.push(notice); },
    wanted: () => true,
    inFront: () => inFront,
    later: c.later,
    cancel: c.cancel,
    ...over,
  };
  return { watch: createMentionWatch(deps), deps, pushed, answers, fetched, logs, clock: c, front: (value: boolean) => { inFront = value; } };
}

describe("someone names the user in a group conversation", () => {
  it("tells it once the unread count goes up in a group that names them, in the board's words", async () => {
    const h = mentionHarness();
    await h.watch.observe({});
    await h.watch.observe({ r1: { unread: 1, mentioned: true } });
    expect(h.pushed).toHaveLength(1);
    expect(h.pushed[0]).toMatchObject({ kind: "mention", key: "mention:l7", title: "产品周会 · 有人 @ 你", body: "bob：@alice 周五前能给我吗？", sessionId: "r1" });
  });

  it("does not tell what was already unread when watching began", async () => {
    const h = mentionHarness();
    await h.watch.observe({ r1: { unread: 2, mentioned: true } });
    expect(h.pushed).toEqual([]);
    expect(h.fetched).toEqual([]);
    // Nothing new: the same answer again says nothing either.
    await h.watch.observe({ r1: { unread: 2, mentioned: true } });
    expect(h.pushed).toEqual([]);
  });

  it("says nothing for unread lines that name nobody, and reads no lines for them", async () => {
    const h = mentionHarness();
    await h.watch.observe({});
    await h.watch.observe({ r1: { unread: 3 } });
    expect(h.pushed).toEqual([]);
    expect(h.fetched).toEqual([]);
  });

  it("says nothing while the user is looking at the page: the sidebar tells them", async () => {
    const h = mentionHarness();
    h.front(true);
    await h.watch.observe({});
    await h.watch.observe({ r1: { unread: 1, mentioned: true } });
    expect(h.pushed).toEqual([]);
    // And what they saw is not told later, when they look away.
    h.front(false);
    await h.watch.observe({ r1: { unread: 1, mentioned: true } });
    expect(h.pushed).toEqual([]);
  });

  it("says nothing when the user has that kind off", async () => {
    const h = mentionHarness({ wanted: () => false });
    await h.watch.observe({});
    await h.watch.observe({ r1: { unread: 1, mentioned: true } });
    expect(h.pushed).toEqual([]);
    expect(h.fetched).toEqual([]);
  });

  it("names a group that has no name of its own", async () => {
    const h = mentionHarness();
    await h.watch.observe({});
    await h.watch.observe({ r2: { unread: 1, mentioned: true } });
    expect(h.pushed[0]).toMatchObject({ title: "群聊 · 有人 @ 你", body: "carol：@alice 看一下这个" });
  });

  // The room's activity lists every member's conversation of the group; the
  // log behind them is one. A page that has one of them in its list tells the
  // line through that one, by the group's name.
  it("tells a line once, whichever of the group's conversations report it, by the name this page knows", async () => {
    const h = mentionHarness();
    h.logs.other = h.logs.r1!; // bob's conversation of the same group: the same lines
    await h.watch.observe({});
    await h.watch.observe({ other: { unread: 1, mentioned: true }, r1: { unread: 1, mentioned: true } });
    expect(h.pushed).toHaveLength(1);
    expect(h.pushed[0]).toMatchObject({ key: "mention:l7", title: "产品周会 · 有人 @ 你", sessionId: "r1" });
    // The other order gives the same.
    const again = mentionHarness();
    again.logs.other = again.logs.r1!;
    await again.watch.observe({});
    await again.watch.observe({ r1: { unread: 1, mentioned: true }, other: { unread: 1, mentioned: true } });
    expect(again.pushed).toHaveLength(1);
    expect(again.pushed[0]).toMatchObject({ title: "产品周会 · 有人 @ 你", sessionId: "r1" });
  });

  it("starts over for a group once it has been read", async () => {
    const h = mentionHarness();
    await h.watch.observe({});
    await h.watch.observe({ r1: { unread: 1, mentioned: true } });
    await h.watch.observe({}); // read
    h.logs.r1 = [line(7, "bob", "@alice 周五前能给我吗？", ["alice"]), line(9, "bob", "@alice 还在吗", ["alice"])];
    await h.watch.observe({ r1: { unread: 1, mentioned: true } });
    expect(h.pushed.map((n) => n.key)).toEqual(["mention:l7", "mention:l9"]);
  });

  it("asks for itself every fifteen seconds once the tab is out of sight, and stops when it is back", async () => {
    const h = mentionHarness();
    h.answers.push({}, { r1: { unread: 1, mentioned: true } });
    h.watch.leave();
    expect(h.deps.rooms).not.toHaveBeenCalled();
    await h.clock.pass();
    expect(h.deps.rooms).toHaveBeenCalledTimes(1);
    expect(h.pushed).toEqual([]);
    await h.clock.pass();
    expect(h.pushed.map((n) => n.key)).toEqual(["mention:l7"]);
    h.watch.back();
    expect(h.clock.timers).toHaveLength(0);
    await h.clock.pass();
    expect(h.deps.rooms).toHaveBeenCalledTimes(2);
  });

  it("keeps asking after a look that failed, and asks nothing with that kind off", async () => {
    const h = mentionHarness();
    h.answers.push(new Error("offline"), {});
    h.watch.leave();
    await h.clock.pass();
    await h.clock.pass();
    expect(h.deps.rooms).toHaveBeenCalledTimes(2);

    const off = mentionHarness({ wanted: () => false });
    off.watch.leave();
    await off.clock.pass();
    expect(off.deps.rooms).not.toHaveBeenCalled();
    expect(off.clock.timers).toHaveLength(0);
  });
});

const run = (id: string, extra: Partial<BackgroundTaskRun> = {}): BackgroundTaskRun => ({
  id, task_id: "schedule:j1", source: "schedule", source_id: "j1", title: "每天的行业简报", agent_id: "a", trigger: "schedule", status: "running", revision: 1, attempt: 1,
  cancel_requested: false, created_at: 1, session_id: `s-${id}`, can_cancel: true, can_retry: false, waiting_human: false, ...extra,
});

describe("how a background run ended, for a notice", () => {
  it("is done or not gone through; nothing while it runs, waits on the user, or was stopped by them", () => {
    expect(taskRunEnd(run("a", { status: "completed" }))).toBe("done");
    expect(taskRunEnd(run("a", { status: "failed" }))).toBe("failed");
    expect(taskRunEnd(run("a", { status: "interrupted" }))).toBe("failed");
    expect(taskRunEnd(run("a", { status: "running" }))).toBeNull();
    expect(taskRunEnd(run("a", { status: "queued" }))).toBeNull();
    expect(taskRunEnd(run("a", { status: "cancelled" }))).toBeNull();
    expect(taskRunEnd(run("a", { status: "completed", waiting_human: true }))).toBeNull();
  });
});

function taskHarness(over: Partial<TaskWatchDeps> = {}) {
  const c = clock();
  const pushed: Notice[] = [];
  const answers: (BackgroundTaskRun[] | Error)[] = [];
  const deps: TaskWatchDeps = {
    runs: vi.fn(async () => { const next = answers.shift() ?? []; if (next instanceof Error) throw next; return next; }),
    agentName: () => "代码讲解",
    push: (notice) => { if (notice) pushed.push(notice); },
    wanted: () => true,
    later: c.later,
    cancel: c.cancel,
    ...over,
  };
  return { watch: createTaskWatch(deps), deps, pushed, answers, clock: c };
}

describe("a background task's run ends while the page is not being looked at", () => {
  it("takes what is already over as it leaves, and tells what ends after that", async () => {
    const h = taskHarness();
    h.answers.push(
      [run("old", { status: "completed", summary: "昨天的简报。" }), run("now")],
      [run("old", { status: "completed" }), run("now", { status: "completed", summary: "今天值得看的三条消息：一、…\n二、…" })],
    );
    h.watch.leave();
    await h.clock.pass(0);
    expect(h.deps.runs).toHaveBeenCalledTimes(1);
    expect(h.pushed).toEqual([]);
    await h.clock.pass();
    expect(h.pushed).toHaveLength(1);
    expect(h.pushed[0]).toMatchObject({ kind: "task", key: "task:now", title: "代码讲解 · 后台任务已完成", sessionId: "s-now" });
    expect(h.pushed[0]!.body).toMatch(/^每天的行业简报：今天值得看的三条消息/);
  });

  it("tells one that did not go through, with why", async () => {
    const h = taskHarness();
    h.answers.push([run("r")], [run("r", { status: "failed", error: "模型没有回应\nstack…" })]);
    h.watch.leave();
    await h.clock.pass(0);
    await h.clock.pass();
    expect(h.pushed[0]).toMatchObject({ title: "代码讲解 · 后台任务没跑成", body: "每天的行业简报：模型没有回应" });
  });

  it("tells a run that started and ended between two looks", async () => {
    const h = taskHarness();
    h.answers.push([], [run("quick", { status: "completed", summary: "好了。" })]);
    h.watch.leave();
    await h.clock.pass(0);
    await h.clock.pass();
    expect(h.pushed.map((n) => n.key)).toEqual(["task:quick"]);
  });

  it("says nothing of a run the user stopped, one that waits on them, or one still going", async () => {
    const h = taskHarness();
    h.answers.push([run("a"), run("b"), run("c")], [run("a", { status: "cancelled" }), run("b", { status: "completed", waiting_human: true }), run("c")]);
    h.watch.leave();
    await h.clock.pass(0);
    await h.clock.pass();
    expect(h.pushed).toEqual([]);
  });

  it("tells each end once, however long the user stays away", async () => {
    const h = taskHarness();
    const done = [run("r", { status: "completed", summary: "好了。" })];
    h.answers.push([run("r")], done, done, done);
    h.watch.leave();
    await h.clock.pass(0);
    await h.clock.pass(); await h.clock.pass(); await h.clock.pass();
    expect(h.pushed).toHaveLength(1);
  });

  it("stops when the user is back, and takes a new baseline the next time they leave", async () => {
    const h = taskHarness();
    h.answers.push([run("r")]);
    h.watch.leave();
    await h.clock.pass(0);
    h.watch.back();
    expect(h.clock.timers).toHaveLength(0);
    // It ended while they were looking at the page: the page showed it.
    h.answers.push([run("r", { status: "completed" })], [run("r", { status: "completed" })]);
    h.watch.leave();
    await h.clock.pass(0);
    await h.clock.pass();
    expect(h.pushed).toEqual([]);
  });

  it("asks nothing unless the user turned that kind on, and keeps asking after a failed look", async () => {
    const off = taskHarness({ wanted: () => false });
    off.watch.leave();
    await off.clock.pass(0);
    await off.clock.pass();
    expect(off.deps.runs).not.toHaveBeenCalled();

    const h = taskHarness();
    h.answers.push(new Error("offline"), [run("r")], [run("r", { status: "completed", summary: "好了。" })]);
    h.watch.leave();
    await h.clock.pass(0);
    await h.clock.pass();
    await h.clock.pass();
    expect(h.deps.runs).toHaveBeenCalledTimes(3);
    // The first look that answered is the baseline; the end after it is told.
    expect(h.pushed.map((n) => n.key)).toEqual(["task:r"]);
  });
});
