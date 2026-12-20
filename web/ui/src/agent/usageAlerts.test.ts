import { beforeEach, describe, expect, it, vi } from "vitest";
import type { UsageLines, UsageWindow } from "@/api/usage";

const answers: UsageLines[] = [];
vi.mock("@/api/usage", () => ({
  usageApi: {
    lines: vi.fn(async () => {
      const next = answers.shift();
      if (!next) throw Object.assign(new Error("用量记录不可用"), { status: 503 });
      return next;
    }),
  },
}));
const shown: { message: string; action?: string }[] = [];
vi.mock("@/components/base/toast", () => ({
  toast: (message: string, options?: { action?: { label: string } }) => { shown.push({ message, action: options?.action?.label }); return 1; },
}));

const { resetUsageAlerts, tellUsageAlerts, usageAlerts, windowName } = await import("./usageAlerts");
const { setLocale } = await import("@/i18n");

const win = (over: Partial<UsageWindow>): UsageWindow => ({ id: "aliyun/5h/requests", line: "aliyun", hours: 5, metric: "requests", percent: 50, state: "ok", ...over });
const linesOf = (...windows: UsageWindow[]): UsageLines => ({
  admin: true, warn_percent: 80, rearm_percent: 70, max_window_hours: 744, metrics: ["requests", "tokens", "cost"],
  lines: [{ line: "aliyun", configured: true, windows }],
});

beforeEach(() => {
  setLocale("zh-CN");
  resetUsageAlerts();
  shown.length = 0;
  answers.length = 0;
});

describe("a quota past the line, outside the usage page", () => {
  it("names a window in a few words", () => {
    expect(windowName(win({ hours: 168, metric: "tokens" }))).toBe("aliyun · 近 7 天 · Token");
  });

  it("says a crossing once, with the way to the usage page, and again only after a new crossing", async () => {
    answers.push(linesOf(win({ percent: 82, state: "warn", since: 1 })));
    await tellUsageAlerts();
    expect(shown).toEqual([{ message: "aliyun · 近 5 小时 · 调用次数 已用到 82%", action: "查看用量" }]);
    expect(usageAlerts.value).toHaveLength(1);

    // The same crossing, nudged again: nothing new to say.
    answers.push(linesOf(win({ percent: 85, state: "warn", since: 1 })));
    await tellUsageAlerts();
    expect(shown).toHaveLength(1);

    // Over the limit is news; so is a crossing after it fell back.
    answers.push(linesOf(win({ percent: 101, state: "over", since: 1 })));
    await tellUsageAlerts();
    expect(shown[shown.length - 1]?.message).toBe("aliyun · 近 5 小时 · 调用次数 已到上限（101%）");
  });

  it("says several at once as a count", async () => {
    answers.push(linesOf(win({ percent: 90, state: "warn", since: 1 }), win({ id: "aliyun/24h/tokens", hours: 24, metric: "tokens", percent: 81, state: "warn", since: 2 })));
    await tellUsageAlerts();
    expect(shown).toEqual([{ message: "2 个额度快到上限了", action: "查看用量" }]);
  });

  it("stays quiet when the lines cannot be read", async () => {
    await tellUsageAlerts();
    expect(shown).toEqual([]);
  });
});
