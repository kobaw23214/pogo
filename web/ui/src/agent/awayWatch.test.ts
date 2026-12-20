import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setLocale } from "@/i18n";
import type { SessionRunBrief } from "@/api/types";
import { AWAY_POLL_MS, createAwayWatch, type AwayWatchDeps } from "./awayWatch";
import type { Notice } from "./notifications";

beforeEach(() => { setLocale("zh-CN"); });

function harness(over: Partial<AwayWatchDeps> = {}) {
  let now = 0;
  const timers: { at: number; run: () => void }[] = [];
  const pushed: Notice[] = [];
  const answers: (Record<string, SessionRunBrief> | Error)[] = [];
  const asked: string[][] = [];
  const deps: AwayWatchDeps = {
    running: () => ["s1", "s2"],
    ask: vi.fn(async (ids: string[]) => {
      asked.push(ids);
      const next = answers.shift() ?? {};
      if (next instanceof Error) throw next;
      return next;
    }),
    agentName: () => "代码讲解",
    title: (sid) => ({ s1: "梳理登录模块", s2: "补运行步骤" } as Record<string, string>)[sid] ?? "",
    push: (notice) => { if (notice) pushed.push(notice); },
    wanted: () => true,
    now: () => now,
    later: (run, ms) => { const timer = { at: now + ms, run }; timers.push(timer); return timer; },
    cancel: (handle) => { const at = timers.indexOf(handle as never); if (at >= 0) timers.splice(at, 1); },
    ...over,
  };
  const watch = createAwayWatch(deps);
  async function beat() {
    now += AWAY_POLL_MS;
    const due = timers.filter((t) => t.at <= now);
    for (const timer of due) timers.splice(timers.indexOf(timer), 1);
    for (const timer of due) timer.run();
    await new Promise((resolve) => setTimeout(resolve, 0));
  }
  return { watch, deps, pushed, answers, asked, timers, beat };
}
afterEach(() => { vi.restoreAllMocks(); });

describe("a hidden page asking after its runs", () => {
  it("asks nothing when the user has not turned notifications on", async () => {
    const h = harness({ wanted: () => false });
    h.watch.leave();
    await h.beat();
    expect(h.asked).toEqual([]);
    expect(h.timers).toHaveLength(0);
  });

  it("asks every fifteen seconds about what was running when the user left", async () => {
    const h = harness();
    h.watch.leave();
    expect(h.watch.watching()).toEqual(["s1", "s2"]);
    expect(h.asked).toEqual([]);
    h.answers.push({ s1: { active: true, run_id: "r1" }, s2: { active: true } });
    await h.beat();
    expect(h.asked).toEqual([["s1", "s2"]]);
    expect(h.timers).toHaveLength(1);
    expect(h.pushed).toEqual([]);
  });

  it("tells what waits on the user, under the same names as the page's own stream", async () => {
    const h = harness();
    h.watch.leave();
    h.answers.push({ s1: { active: true, run_id: "r1", gates: [{ gate_id: "g1", tool: "bash", subject: "npm test" }], questions: [{ request_id: "q1", question: "用哪个分支？" }] } });
    await h.beat();
    expect(h.pushed.map((n) => [n.key, n.title, n.body])).toEqual([
      ["wait:s1:g1", "代码讲解 · 等你确认", "要运行命令 npm test，允许吗？"],
      ["wait:s1:q1", "代码讲解 · 等你回答", "用哪个分支？"],
    ]);
  });

  it("tells a run that ended, by the run it saw going, then stops asking about it", async () => {
    const h = harness();
    h.watch.leave();
    h.answers.push({ s1: { active: true, run_id: "r1" }, s2: { active: true } });
    await h.beat();
    h.answers.push({ s1: { active: false, end_reason: "completed", answer: "## 结论\n\n改了 4 个文件，测试全部通过。" }, s2: { active: false, end_reason: "transport_error", error: "连接断了" } });
    await h.beat();
    expect(h.pushed.map((n) => [n.key, n.title, n.body])).toEqual([
      ["run:s1:r1", "代码讲解 · 已完成", "梳理登录模块：改了 4 个文件，测试全部通过。"],
      [expect.stringMatching(/^run:s2:/), "代码讲解 · 出错停下了", "补运行步骤：连接断了"],
    ]);
    expect(h.watch.watching()).toEqual([]);
    expect(h.timers).toHaveLength(0);
  });

  it("keeps the thirty seconds for a run whose start the page saw, and says nothing of one the user stopped", async () => {
    const h = harness({ known: (sid) => (sid === "s1" ? { startedAt: -10_000, runId: "r1" } : undefined) });
    h.watch.leave();
    h.answers.push({ s1: { active: false, end_reason: "completed", answer: "好了" }, s2: { active: false, end_reason: "aborted" } });
    await h.beat();
    expect(h.pushed).toEqual([]);
  });

  it("goes by the server's measure of the run when it has one", async () => {
    const h = harness();
    h.watch.leave();
    // Never seen starting, but the server says it took twelve seconds: too short to tell.
    h.answers.push({ s1: { active: false, end_reason: "completed", answer: "好了", took_ms: 12_000 }, s2: { active: false, end_reason: "completed", took_ms: 95_000 } });
    await h.beat();
    expect(h.pushed.map((n) => [n.title, n.body])).toEqual([["代码讲解 · 已完成", "补运行步骤：用了 2 分钟"]]);
  });

  it("drops what the server no longer knows, and asks again after a failed poll", async () => {
    const h = harness();
    h.watch.leave();
    h.answers.push(new Error("offline"));
    await h.beat();
    expect(h.watch.watching()).toEqual(["s1", "s2"]);
    h.answers.push({ s1: { active: true } });
    await h.beat();
    expect(h.watch.watching()).toEqual(["s1"]);
    expect(h.asked).toHaveLength(2);
  });

  it("lets go when the user is back, and ignores an answer that arrives after", async () => {
    let release: (runs: Record<string, SessionRunBrief>) => void = () => {};
    const h = harness({ ask: (_ids, signal) => new Promise((resolve, reject) => { release = resolve; signal.addEventListener("abort", () => reject(new Error("aborted"))); }) });
    h.watch.leave();
    await h.beat();
    h.watch.back();
    release({ s1: { active: false, end_reason: "completed", answer: "好了" } });
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(h.pushed).toEqual([]);
    expect(h.watch.watching()).toEqual([]);
    expect(h.timers).toHaveLength(0);
  });
});
