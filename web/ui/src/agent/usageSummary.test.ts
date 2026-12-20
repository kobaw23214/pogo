import { describe, expect, it } from "vitest";
import type { UsageRow } from "@/api/usage";
import {
  alertWindows,
  cacheShare,
  costCoverage,
  formatCost,
  formatPercentOf,
  formatShare,
  formatTokens,
  groupRows,
  leading,
  modelKey,
  requestSpan,
  rowsIn,
  shiftDay,
  splitModelKey,
  sumOf,
  tokensOf,
  windowSpan,
} from "./usageSummary";

const row = (over: Partial<UsageRow>): UsageRow => ({
  day: "2026-11-16", calls: 1, input: 100, cache_read: 0, output: 10, reasoning: 0, ms: 1000, cost: 0, priced_calls: 0, ...over,
});

describe("usage arithmetic", () => {
  it("moves days across months and years without a time zone", () => {
    expect(shiftDay("2026-11-16", -6)).toBe("2026-11-10");
    expect(shiftDay("2026-03-01", -1)).toBe("2026-02-28");
    expect(shiftDay("2026-12-31", 1)).toBe("2027-01-01");
  });

  it("asks for a span that holds the server's month even when its today is a day off", () => {
    const span = requestSpan("2026-11-16");
    expect(span).toEqual({ from: "2026-10-16", to: "2026-11-17" });
    // A server a day behind still has its 30 days inside the span.
    expect(shiftDay("2026-11-15", -29) >= span.from).toBe(true);
    expect("2026-11-17" <= span.to).toBe(true);
  });

  it("counts tokens as input plus output, never adding cache hits or thinking again", () => {
    const sum = sumOf([row({ input: 345000, cache_read: 300000, output: 4200, reasoning: 1200 })]);
    expect(tokensOf(sum)).toBe(349200);
    expect(cacheShare(sum)).toBeCloseTo(300000 / 345000);
  });

  it("cuts a period by the server's today and an account", () => {
    const rows = [
      row({ day: "2026-11-16", account: "a" }),
      row({ day: "2026-11-10", account: "b" }),
      row({ day: "2026-11-09", account: "a" }),
      row({ day: "2026-10-18", account: "a" }),
      row({ day: "2026-10-17", account: "a" }),
      row({ day: "2026-11-17", account: "a" }), // the browser's tomorrow: not in any period
    ];
    expect(rowsIn(rows, "2026-11-16", "today")).toHaveLength(1);
    expect(rowsIn(rows, "2026-11-16", "week").map((r) => r.day)).toEqual(["2026-11-16", "2026-11-10"]);
    expect(rowsIn(rows, "2026-11-16", "month")).toHaveLength(4);
    expect(rowsIn(rows, "2026-11-16", "month", "a")).toHaveLength(3);
  });

  it("groups the largest first, and tells the same model on two lines apart", () => {
    const rows = [
      row({ line: "aliyun", model: "glm-5.3", input: 50, output: 0 }),
      row({ line: "zhipu", model: "glm-5.3", input: 500, output: 0 }),
      row({ line: "aliyun", model: "glm-5.3", input: 70, output: 0 }),
    ];
    const groups = groupRows(rows, modelKey);
    expect(groups.map((g) => [splitModelKey(g.key), tokensOf(g.sum)])).toEqual([
      [{ line: "zhipu", model: "glm-5.3" }, 500],
      [{ line: "aliyun", model: "glm-5.3" }, 120],
    ]);
    expect(groups[1]!.sum.calls).toBe(2);
  });

  it("names a leader only when there is more than one", () => {
    const one = groupRows([row({ agent: "a" })], (r) => r.agent ?? "");
    expect(leading(one, sumOf([row({})]))).toBeNull();
    const rows = [row({ agent: "a", input: 300, output: 0 }), row({ agent: "b", input: 100, output: 0 })];
    expect(leading(groupRows(rows, (r) => r.agent ?? ""), sumOf(rows))).toEqual({ key: "a", share: 0.75 });
  });

  it("says when a cost is unknown or only part known", () => {
    expect(costCoverage(sumOf([row({ calls: 3 })]))).toBe("none");
    expect(costCoverage(sumOf([row({ calls: 3, priced_calls: 1, cost: 0.4 })]))).toBe("partial");
    expect(costCoverage(sumOf([row({ calls: 3, priced_calls: 3, cost: 1.2 })]))).toBe("all");
  });

  it("writes a window's length in days when it is whole days", () => {
    expect(windowSpan(5)).toEqual({ unit: "hours", n: 5 });
    expect(windowSpan(168)).toEqual({ unit: "days", n: 7 });
    expect(windowSpan(30)).toEqual({ unit: "hours", n: 30 });
  });

  it("lists the windows past the warning line, fullest first", () => {
    const w = (id: string, percent: number, state: "ok" | "warn" | "over") => ({ id, line: "x", hours: 5, metric: "requests" as const, percent, state });
    expect(alertWindows([w("a", 50, "ok"), w("b", 85, "warn"), w("c", 120, "over")]).map((x) => x.id)).toEqual(["c", "b"]);
  });
});

describe("usage numbers", () => {
  it("shortens tokens the language's way", () => {
    expect(formatTokens(345000, "zh-CN")).toBe("34.5万");
    expect(formatTokens(345000, "en")).toBe("345K");
    expect(formatTokens(812, "en")).toBe("812");
  });

  it("never rounds a window up to full, and shows a sliver as under one percent", () => {
    expect(formatPercentOf(99.6, "en")).toBe("99%");
    expect(formatPercentOf(81.7, "zh-CN")).toBe("81%");
    expect(formatShare(0.004, "en")).toBe("<1%");
    expect(formatShare(0, "en")).toBe("0%");
    expect(formatPercentOf(120, "en")).toBe("120%");
  });

  it("writes amounts without a currency, keeping small ones visible", () => {
    expect(formatCost(0.0042, "en")).toBe("0.0042");
    expect(formatCost(12.345, "en")).toBe("12.35");
    expect(formatCost(1234.5, "de")).toBe("1.234,5");
  });
});
