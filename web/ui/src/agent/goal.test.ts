import { beforeEach, describe, expect, it } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { gt, i18n, setLocale } from "@/i18n";
import { SUPPORTED_LOCALES } from "@/i18n/locales";
import { emptyLive, type AgentEvent, type Goal } from "@/api/types";
import GoalBar from "@/components/GoalBar.vue";
import { goalFormErrors, goalNoteLine, goalNoteMissing, goalRounds, goalView, isGoalNote } from "./goal";
import { isVisibleActivityNotice, noticeText } from "./activityRuns";
import { useAgentStream } from "./useAgentStream";

// The host's continuation note, as web/goal.go writes it.
const note = (missing = "") => "[pogo] Goal not met yet: keep working toward it.\n\nGoal: tests/ 下的测试全部通过" +
  (missing ? `\n\nWhat the evidence so far does not show yet: ${missing}` : "") +
  "\n\nKeep the whole goal: do not redefine success around a smaller or easier task. Check the current state of the workspace before relying on what was said earlier.";
const goal = (extra: Partial<Goal> = {}): Goal => ({
  condition: "tests/ 下的测试全部通过", budget: { rounds: 10, tokens: 500_000 }, used: { rounds: 3, tokens: 123_000 },
  state: "active", started_at: 1, since: 0, ...extra,
});
const t = (key: string, params?: Record<string, unknown>) => gt(key, params);
const bar = (g: Goal, extra: Record<string, unknown> = {}) => renderToString(createSSRApp({ render: () => h(GoalBar, { goal: g, canAct: true, ...extra }) }).use(i18n));
const words = (html: string) => html.replace(/<!--.*?-->/g, "").replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim();

beforeEach(() => setLocale("zh-CN"));

describe("a goal's continuation note (parity 8, web/goal.go)", () => {
  it("is known by its words, and carries what the judge said is still missing", () => {
    expect(isGoalNote(note())).toBe(true);
    expect(isGoalNote("[pogo] Turn checkpoint: you have used 40 turns.")).toBe(false);
    expect(goalNoteMissing(note("test_parse 还没跑过"))).toBe("test_parse 还没跑过");
    expect(goalNoteMissing(note())).toBe("");
    expect(goalNoteLine(note("test_parse 还没跑过"))).toBe("目标还没达成，接着做 · 还差：test_parse 还没跑过");
  });

  it("numbers the rounds: the first note starts round 2, and the answer before it ended round 1", () => {
    const { starts, ended } = goalRounds([
      { id: "n1", text: note("a"), afterTurnId: "t1" },
      { id: "x", text: "[pogo] Turn checkpoint", afterTurnId: "t2" },
      { id: "n2", text: note("b"), afterTurnId: "t3" },
    ]);
    expect([...starts]).toEqual([["n1", 2], ["n2", 3]]);
    expect([...ended]).toEqual([["t1", 1], ["t3", 2]]);
  });

  it("is drawn, in words, where the kernel's other reminders are not", () => {
    expect(isVisibleActivityNotice({ kind: "notice", id: "n", text: note("a") }, [])).toBe(true);
    expect(isVisibleActivityNotice({ kind: "notice", id: "x", text: "[pogo] Your task list still has 2 items" }, [])).toBe(false);
    expect(noticeText(note("还差一步"))).toBe("目标还没达成，接着做 · 还差：还差一步");
  });
});

describe("what the bar says about a goal", () => {
  it("is going: the round of the budget, what was spent, what is still missing; pause, change, stop", async () => {
    const g = goal({ verdict: { met: false, missing: "test_parse 还没跑过", at: 2 } });
    const view = goalView(g, t, "zh-CN");
    expect(view).toMatchObject({ state: "active", stateKey: "goal.active", rounds: "第 3/10 轮", canPause: true, canResume: false, needsBudget: false });
    expect(view.tokens).toMatch(/^12\.3万 \/ 50万 token$/);
    expect(view.judged).toEqual({ key: "goal.missing", text: "test_parse 还没跑过" });
    const html = await bar(g);
    expect(words(html)).toContain("目标 tests/ 下的测试全部通过");
    expect(words(html)).toMatch(/进行中 · 第 3\/10 轮 · 12\.3万 \/ 50万 token/);
    expect(words(html)).toContain("还差：test_parse 还没跑过");
    for (const id of ["goal-pause", "goal-edit", "goal-clear"]) expect(html).toContain(`data-testid="${id}"`);
    expect(html).not.toContain('data-testid="goal-resume"');
    expect(html).toContain('aria-live="polite"');
  });

  it("is met: why, and nothing to pause; 收起 instead of 停止", async () => {
    const g = goal({ state: "met", verdict: { met: true, reason: "pytest 输出 12 passed", at: 3 } });
    const html = await bar(g);
    expect(words(html)).toContain("已达成");
    expect(words(html)).toContain("依据：pytest 输出 12 passed");
    expect(html).not.toContain('data-testid="goal-pause"');
    expect(words(html)).toContain("收起");
  });

  it("waits with its reason; a spent budget asks for more before going on", async () => {
    const spent = goalView(goal({ state: "paused", reason: "budget", used: { rounds: 10, tokens: 200_000 } }), t, "zh-CN");
    expect(spent).toMatchObject({ stateKey: "goal.paused.budget", canResume: false, needsBudget: true });
    expect(words(await bar(goal({ state: "paused", reason: "budget", used: { rounds: 10, tokens: 200_000 } })))).toContain("预算用完了，还没达成");
    const stopped = goalView(goal({ state: "paused", reason: "no_progress" }), t, "zh-CN");
    expect(stopped).toMatchObject({ stateKey: "goal.paused.no_progress", canResume: true, needsBudget: false });
    // A reason the page does not know reads as plainly paused.
    expect(goalView(goal({ state: "paused", reason: "something_new" }), t, "zh-CN").stateKey).toBe("goal.paused.by_user");
    // A budget of tokens alone counts no rounds against it.
    expect(goalView(goal({ budget: { tokens: 1_000_000 } }), t, "zh-CN").rounds).toBe("第 3 轮");
  });

  it("offers nothing to do to a reader who cannot act", async () => {
    expect(await bar(goal(), { canAct: false })).not.toContain('data-testid="goal-edit"');
  });

  it("says it all in every language", async () => {
    for (const locale of SUPPORTED_LOCALES) {
      setLocale(locale);
      for (const g of [goal({ verdict: { met: false, missing: "x", at: 1 } }), goal({ state: "met", verdict: { met: true, reason: "y", at: 1 } }),
        ...["by_user", "budget", "limit", "stopped", "failed", "no_progress", "judge_failed", "restart"].map(reason => goal({ state: "paused", reason }))]) {
        const html = await bar(g);
        expect(html, `${locale} ${g.state} ${g.reason ?? ""}`).not.toMatch(/goal\.[a-z]/);
      }
      expect(goalNoteLine(note("x")), locale).not.toMatch(/goal\./);
    }
  });
});

describe("what is wrong with a goal before it is sent", () => {
  const errors = (condition: string, rounds: string, tokens: string) => goalFormErrors(condition, rounds, tokens, t, n => String(n));
  it("needs a condition, and a budget of rounds or tokens within the server's limits", () => {
    expect(errors("", "5", "")).toEqual({ condition: "写下做到什么程度算完成", budget: "" });
    expect(errors("x", "", "")).toEqual({ condition: "", budget: "至少填一项预算：轮数或 token" });
    expect(errors("x", "0", "0").budget).toBe("至少填一项预算：轮数或 token");
    expect(errors("x", "", "200000")).toEqual({ condition: "", budget: "" });
    expect(errors("x", "101", "").budget).toBe("轮数最多 100，token 最多 50000000");
    expect(errors("x", "3.5", "").budget).toBe("轮数最多 100，token 最多 50000000");
    expect(errors("x".repeat(2001), "5", "").condition).toBe("最多 2000 个字");
  });
});

describe("the goal, in the stream", () => {
  it("comes with the snapshot, follows goal_changed whole, and goes when cleared", () => {
    const stream = useAgentStream();
    const snapshot = (g?: Goal): AgentEvent => ({ type: "snapshot", seq: 1, ts: 1, snapshot: {
      seq: 1, messages: [], results: {}, live: emptyLive(), run: { active: false }, policy: { mode: "standard" }, usage: { input: 0, output: 0 }, context_tokens: 0,
      ...(g ? { goal: g } : {}),
    } });
    stream.apply(snapshot(goal()));
    expect(stream.goal.value?.used.rounds).toBe(3);
    stream.apply({ type: "goal_changed", seq: 2, ts: 2, goal: goal({ used: { rounds: 4, tokens: 150_000 } }), goal_reason: "round" });
    expect(stream.goal.value?.used.rounds).toBe(4);
    stream.apply({ type: "goal_changed", seq: 3, ts: 3, goal_reason: "cleared" });
    expect(stream.goal.value).toBeNull();
    stream.apply(snapshot());
    expect(stream.goal.value).toBeNull();
    stream.disconnect();
  });
});
