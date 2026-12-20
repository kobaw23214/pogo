import { beforeEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import type { UsageLines, UsageReport, UsageRow } from "@/api/usage";
import { attr, renderWithWords, textOf } from "@/components/markupTesting";
import UsageReportView from "./UsageReport.vue";

beforeEach(() => { setLocale("zh-CN"); });

const row = (over: Partial<UsageRow>): UsageRow => ({
  day: "2026-11-16", account: "u_alice", agent: "ag_team", line: "aliyun", model: "glm-5.3",
  calls: 10, input: 300000, cache_read: 240000, output: 4000, reasoning: 1000, ms: 65_000, cost: 0, priced_calls: 0, ...over,
});

const report = (over: Partial<UsageReport> = {}): UsageReport => ({
  from: "2026-10-16", to: "2026-11-17", today: "2026-11-16", timezone: "Local", zone: "CST",
  admin: false, accounts_enabled: true, self: "u_alice",
  accounts: [{ id: "u_alice", name: "alice" }, { id: "u_bob", name: "bob" }],
  agents: [{ id: "ag_team", name: "Team Bot" }, { id: "ag_gone", name: "" }],
  rows: [
    row({}),
    row({ day: "2026-11-15", agent: "ag_gone", model: "deepseek-v4", line: "deepseek", input: 100000, cache_read: 0, output: 2000, calls: 4 }),
    row({ day: "2026-10-20", calls: 2 }),
  ],
  total: { calls: 0, input: 0, cache_read: 0, output: 0, reasoning: 0, ms: 0, cost: 0, priced_calls: 0 },
  ...over,
});

const lines = (over: Partial<UsageLines> = {}): UsageLines => ({
  admin: false, warn_percent: 80, rearm_percent: 70, max_window_hours: 744, metrics: ["requests", "tokens", "cost"],
  lines: [{ line: "aliyun", windows: [{ id: "aliyun/5h/requests", line: "aliyun", hours: 5, metric: "requests", percent: 81.7, state: "warn" }] }],
  ...over,
});

const render = (props: Record<string, unknown>) => renderWithWords(UsageReportView, { period: "week", lines: null, now: Date.parse("2026-11-16T15:00:00+08:00"), ...props });

describe("the usage page", () => {
  it("leads with the numbers: tokens are input plus output, never the cache or thinking again", async () => {
    const html = await render({ report: report() });
    const text = textOf(html);
    // The week: today's row and yesterday's, not the one from October.
    expect(text).toContain("近 7 天");
    expect(html).toMatch(/data-testid="usage-tokens"[^>]*>40.6万</);
    expect(html).toMatch(/data-testid="usage-calls"[^>]*>14</);
    expect(text).toContain("输入 40万 · 输出 6000");
    // No price declared: no "0", and a sentence that says why.
    expect(html).toMatch(/data-testid="usage-cost"[^>]*>—</);
    expect(text).toContain("模型没有声明单价");
  });

  it("says where most of it went, in sentences, and names a deleted Agent as one", async () => {
    const text = textOf(await render({ report: report() }));
    expect(text).toContain("主要花在哪");
    expect(text).toContain("74% 用在 Team Bot。");
    expect(text).toContain("glm-5.3 占 74%。");
    expect(text).toContain("输入里有 60% 命中了缓存。");
    expect(text).toContain("已删除的 Agent");
  });

  it("splits by Agent and by model in tables with headers, a model's provider beside it", async () => {
    const html = await render({ report: report() });
    const agents = /<table[^>]*data-testid="usage-table-agents"[\s\S]*?<\/table>/.exec(html)?.[0] ?? "";
    expect(attr(/<table[^>]*>/.exec(agents)?.[0], "aria-labelledby")).toBe("usage-agents-title");
    expect(agents).toContain('<th scope="col"');
    expect(agents).toMatch(/<th scope="row"[^>]*>[\s\S]*Team Bot/);
    expect(textOf(/<table[^>]*data-testid="usage-table-models"[\s\S]*?<\/table>/.exec(html)?.[0] ?? "")).toContain("glm-5.3 aliyun");
    // An ordinary account has no split by account.
    expect(html).not.toContain("usage-table-accounts");
  });

  it("shows an administrator every account's split, and one account's when narrowed", async () => {
    const both = report({ admin: true, rows: [row({}), row({ account: "u_bob", input: 100000, output: 0 })] });
    const html = await render({ report: both });
    expect(html).toContain('data-testid="usage-table-accounts"');
    expect(textOf(html)).toContain("alice（你） 用了 75%。");
    const one = textOf(await render({ report: both, account: "u_bob" }));
    expect(one).toContain("bob · 近 7 天");
    expect(one).not.toContain("用了 75%");
  });

  it("writes the amount only for what has a price, and says when part of it has none", async () => {
    const priced = report({ rows: [row({ calls: 4, priced_calls: 3, cost: 0.4213 })] });
    const html = await render({ report: priced });
    expect(html).toMatch(/data-testid="usage-cost"[^>]*>0.42</);
    expect(textOf(html)).toContain("只算了有单价的 3 次，共 4 次");
  });

  it("has an empty period say so, and why history starts now", async () => {
    const text = textOf(await render({ report: report({ rows: [] }), period: "today" }));
    expect(text).toContain("这段时间还没有用量记录");
    expect(text).toContain("用量从这一版上线起开始记");
  });

  it("puts a window past the line first, in words, and gives every window its state in words", async () => {
    const html = await render({ report: report(), lines: lines() });
    const alert = /<div[^>]*data-testid="usage-alert"[\s\S]*?<\/div>/.exec(html)?.[0] ?? "";
    expect(textOf(alert)).toContain("1 个额度用到了 80% 以上");
    expect(textOf(alert)).toContain("aliyun · 近 5 小时 · 调用次数 · 81%");
    const lineText = textOf(/<section[^>]*data-testid="usage-lines"[\s\S]*?<\/section>/.exec(html)?.[0] ?? "");
    expect(lineText).toContain("近 5 小时 · 调用次数 81% 快到上限");
    // The bar is drawn for the eye only; the figure and the words carry it.
    expect(html).toMatch(/class="usage-meter__bar" aria-hidden="true"/);
    // An ordinary account sees no amounts and cannot set quotas.
    expect(html).not.toContain("usage-edit-aliyun");
    expect(lineText).not.toContain(" / ");
  });

  it("gives an administrator the amounts, the time it crossed, and a way to set each provider's quotas", async () => {
    const since = Date.parse("2026-11-16T14:05:00+08:00");
    const adminLines = lines({
      admin: true,
      lines: [
        { line: "aliyun", configured: true, windows: [{ id: "aliyun/5h/requests", line: "aliyun", hours: 5, metric: "requests", limit: 1200, used: 980, percent: 81.7, state: "warn", since }] },
        { line: "zhipu", configured: true, windows: [] },
        { line: "old", configured: false, windows: [] },
      ],
    });
    const html = await render({ report: report({ admin: true }), lines: adminLines });
    const text = textOf(html);
    expect(text).toContain("980 / 1,200 · 14:05 起");
    expect(text).toContain("没有设额度");
    expect(text).toContain("已不在配置里");
    const edit = /<button[^>]*data-testid="usage-edit-aliyun"[^>]*>/.exec(html)?.[0];
    // The name starts with the words on the button (label in name).
    expect(attr(edit, "aria-label")).toBe("设置额度：aliyun");
    expect(html).toContain('data-testid="usage-edit-zhipu"');
    expect(html).not.toContain('data-testid="usage-edit-old"');
  });

  it("counts in each language's own way", async () => {
    setLocale("en");
    const html = await render({ report: report(), lines: lines() });
    const text = textOf(html);
    expect(html).toMatch(/data-testid="usage-tokens"[^>]*>406K</);
    expect(text).toContain("Last 5 hours · Calls");
    expect(text).toContain("1 quota is past 80%");
  });
});
