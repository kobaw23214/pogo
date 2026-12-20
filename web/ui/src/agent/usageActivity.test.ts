import { describe, expect, it } from "vitest";
import type { UsageActivityRow } from "@/api/usage";
import { activityActive, activityCsv, activitySpan, activityTotal } from "./usageActivity";

const row = (over: Partial<UsageActivityRow>): UsageActivityRow => ({
  account: "a", conversations: 0, started: 0, agents: 0, task_runs: 0, task_failed: 0, web_versions: 0, web_failed: 0, calls: 0, tokens: 0, cost: 0, priced_calls: 0, ...over,
});

describe("each account's activity", () => {
  it("covers the usage page's period, ending on the server's today", () => {
    expect(activitySpan("2026-12-03", "today")).toEqual({ from: "2026-12-03", to: "2026-12-03" });
    expect(activitySpan("2026-12-03", "week")).toEqual({ from: "2026-11-27", to: "2026-12-03" });
    expect(activitySpan("2026-12-03", "month")).toEqual({ from: "2026-11-04", to: "2026-12-03" });
  });

  it("adds the rows up, and tells an account that did nothing", () => {
    const rows = [row({ account: "a", conversations: 3, started: 1, task_runs: 4, task_failed: 1, calls: 10, tokens: 500, cost: 1.5, priced_calls: 10 }),
      row({ account: "b", web_versions: 2, web_failed: 1 }), row({ account: "c" })];
    const total = activityTotal(rows);
    expect([total.conversations, total.started, total.task_runs, total.task_failed, total.web_versions, total.web_failed, total.calls, total.cost])
      .toEqual([3, 1, 4, 1, 2, 1, 10, 1.5]);
    expect(rows.map(activityActive)).toEqual([true, true, false]);
  });

  it("is a CSV a spreadsheet opens: UTF-8, quoted where it must be, a formula never", () => {
    const rows = [row({ account: "a", name: "张三, 研发", conversations: 2, calls: 3, tokens: 40, cost: 0.5, priced_calls: 3 }), row({ account: "b", name: "=cmd()" })];
    const csv = activityCsv(rows, ["账号", "会话", "新开", "Agent", "运行", "失败", "版本", "没换上", "调用", "token", "花费"], (r) => r.name ?? "", "合计");
    const lines = csv.split("\r\n");
    expect(csv.startsWith("\ufeff账号,会话,")).toBe(true);
    expect(lines[1]).toBe('"张三, 研发",2,0,0,0,0,0,0,3,40,0.50');
    expect(lines[2]).toBe(`"'=cmd()",0,0,0,0,0,0,0,0,0,`);
    expect(lines[3]).toBe("合计,2,0,0,0,0,0,0,3,40,0.50");
    expect(lines[4]).toBe("");
  });
});
