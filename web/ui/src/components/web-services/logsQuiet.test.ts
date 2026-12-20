import { beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, h, ref } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { tidy } from "@/components/base/testing";
import { textOf } from "@/components/markupTesting";
import LogsTab from "./LogsTab.vue";
import { quietLog } from "./logsQuiet";
import { siteItem, unitItem, type ServiceItem } from "./model";
import { askAgentKey, webServicesPanelKey } from "./panelKey";
import { aSite, aUnit, at, DAY, HOUR, MINUTE, NOW } from "./testing";
import type { WebServicesPanel } from "./useWebServicesPanel";

// The log as useOutput has it once the server answered: here, nothing at all, and what its last page said of itself; or,
// read from its end, its lines and what is above the first of them (useBuildOutput.ts).
const answered = vi.hoisted(() => ({ page: null as null | Record<string, unknown>, text: "", head: "", earlierError: "" }));
vi.mock("./useBuildOutput", () => ({
  useOutput: () => ({ text: ref(answered.text), loading: ref(false), error: ref(""), cut: ref(false), last: ref(answered.page), more: vi.fn(), restart: vi.fn(), head: ref(answered.head), above: ref(0), earlier: vi.fn(), earlierError: ref(answered.earlierError) }),
  readWhole: vi.fn(),
  TAIL_LINES: 200,
}));

beforeEach(async () => { vi.useFakeTimers(); vi.setSystemTime(NOW); await setLocale("zh-CN"); Object.assign(answered, { page: null, text: "", head: "", earlierError: "" }); });

const say = (key: string, params: Record<string, unknown> = {}) => i18n.global.t(`webServicePanel.${key}`, params);

describe("what an empty log says (the user's question on 11-28: a program that never prints is not a broken page)", () => {
  const running = (startedAt?: string) => quietLog({ generation: 3, startedAt }, true, NOW);
  it("says how long this start has been up, in the one unit that matters, and where a log comes from", () => {
    expect(running(at(42 * HOUR))).toEqual({ key: "logs.quiet.hours", params: { n: 42 }, plural: 42, why: true });
    expect(running(at(5 * MINUTE))).toEqual({ key: "logs.quiet.minutes", params: { n: 5 }, plural: 5, why: true });
    expect(running(at(3 * DAY))).toEqual({ key: "logs.quiet.days", params: { n: 3 }, plural: 3, why: true });
  });
  it("gives a start its first minute before it says anything of the program", () => {
    expect(running(at(30_000))).toEqual({ key: "logs.quietJustStarted", why: false });
  });
  it("of a start whose time is not known says only that there is nothing yet, and where a log comes from", () => {
    expect(running(undefined)).toEqual({ key: "logs.none", why: true });
  });
  it("of a service that stopped, of the last start and of one never started", () => {
    expect(quietLog({ generation: 3, startedAt: at(HOUR) }, false, NOW)).toEqual({ key: "logs.quietStopped", why: true });
    expect(quietLog({ generation: 0 }, false, NOW)).toEqual({ key: "logs.neverStarted", why: false });
  });
});

const panelOf = () => ({ sessionId: ref("s1"), shown: ref(true), admin: ref(true), agentName: ref("代码讲解") }) as unknown as WebServicesPanel;
async function render(item: ServiceItem, ask?: (text: string) => void): Promise<string> {
  const app = createSSRApp({ render: () => h(LogsTab, { item }) }).use(i18n);
  app.provide(webServicesPanelKey, panelOf());
  if (ask) app.provide(askAgentKey, ask);
  return tidy(await renderToString(app));
}
const askButton = (html: string) => /data-testid="web-service-logs-ask"/.test(html);

describe("the empty log page", () => {
  it("of a conversation's website up 42 hours in its first start: how long, why, and asking the Agent for an access log", async () => {
    const html = await render(siteItem(aSite({ name: "IOC 扩线结果", created_at: at(42 * HOUR) })), vi.fn());
    const words = textOf(html);
    expect(words).toContain("这次启动已经运行 42 小时，程序还没有写过任何输出。");
    expect(words).toContain("这里只显示程序写到标准输出和标准错误的内容。");
    expect(words).toContain("让 Agent 加上访问日志");
    expect(words).not.toContain("还没有输出。");
  });
  it("of a standing service takes its start's own time", async () => {
    expect(textOf(await render(unitItem(aUnit({ started_at: at(5 * MINUTE) })), vi.fn()))).toContain("这次启动已经运行 5 分钟，程序还没有写过任何输出。");
  });
  it("of a website restarted since it was made: no time, as its record has none", async () => {
    const words = textOf(await render(siteItem(aSite({ generation: 2, created_at: at(42 * HOUR) })), vi.fn()));
    expect(words).toContain("还没有输出。");
    expect(words).not.toContain("这次启动已经运行");
  });
  it("offers asking the Agent only where there is a conversation to ask it in, and not on a service shared with you", async () => {
    expect(askButton(await render(siteItem(aSite({ created_at: at(HOUR) }))))).toBe(false);
    expect(askButton(await render({ ...unitItem(aUnit({ started_at: at(HOUR) })), shared: true }, vi.fn()))).toBe(false);
    // Nor while it has only just started: it may yet print something.
    expect(askButton(await render(unitItem(aUnit({ started_at: at(10_000) })), vi.fn()))).toBe(false);
  });
  it("is the log of the run the service is in, and offers the one before only where the server says it is kept (12-04)", async () => {
    const html = await render(unitItem(aUnit({ generation: 4, started_at: at(HOUR) })), vi.fn());
    expect(html).not.toContain("pg-seg");
    expect(textOf(html)).not.toContain("上一次");
    answered.page = { generation: 4, from_cursor: "", next_cursor: "c", truncated: false, eof: false, run: "current", has_previous: true };
    const offered = await render(unitItem(aUnit({ generation: 4, started_at: at(HOUR) })), vi.fn());
    expect(offered).toContain("pg-seg");
    expect(offered).toMatch(/role="radiogroup" aria-label="看哪一次运行的日志"/);
    expect(textOf(offered)).toContain("这次");
    expect(textOf(offered)).toContain("上一次");
  });
  it("counts from when the run began, where the server says: a start after a crash begins one", async () => {
    answered.page = { generation: 9, from_cursor: "", next_cursor: "c", truncated: false, eof: false, run: "current", has_previous: true, started_at: at(5 * MINUTE) };
    expect(textOf(await render(unitItem(aUnit({ started_at: at(3 * DAY) })), vi.fn()))).toContain("这次启动已经运行 5 分钟，程序还没有写过任何输出。");
  });
  it("puts words for the Agent that fit the kind of service: restart a website, save a standing service as a new version", () => {
    expect(say("logs.quietDraftSite", { name: "IOC 扩线结果" })).toBe("「IOC 扩线结果」的日志一直是空的，程序没有往标准输出写东西。请让它每个请求写一行访问日志（关掉了框架自带的访问日志就打开它），改完重启。");
    expect(say("logs.quietDraftUnit", { name: "订单服务" })).toMatch(/改完存成新的一版。$/);
  });
  it("speaks every language the page does", async () => {
    for (const locale of ["zh-CN", "zh-TW", "en", "ja", "ko", "de", "fr", "es"]) {
      await setLocale(locale as never);
      for (const key of ["quiet.minutes", "quiet.hours", "quiet.days", "quietJustStarted", "quietStopped", "quietWhy", "quietAsk", "quietDraftSite", "quietDraftUnit", "quietPrevious", "previous", "runPick", "runCurrent", "runPrevious", "previousNote", "previousNoteUnknown",
        "loadEarlier", "loadingEarlier", "runStart", "previousStart", "startGone", "pageFull", "searchLoaded", "loadAll"]) {
        expect(i18n.global.te(`webServicePanel.logs.${key}`), `${locale} ${key}`).toBe(true);
      }
    }
    await setLocale("en");
    expect(i18n.global.t("webServicePanel.logs.quiet.hours", { n: 1 }, 1)).toBe("Up for 1 hour since this start, and the program has written nothing yet.");
    expect(i18n.global.t("webServicePanel.logs.quiet.hours", { n: 42 }, 42)).toBe("Up for 42 hours since this start, and the program has written nothing yet.");
  });
});

// The user on 12-05: "日志默认加载最新的200行就行 如果用户向上翻再进行动态加载". Above the first line read, what is there.
describe("a log read from its end", () => {
  const headOf = (html: string) => textOf(html.match(/<p[^>]*data-testid="web-service-logs-head"[^>]*>.*?<\/p>/s)?.[0] ?? "");
  const shown = async (head: string, earlierError = "") => {
    Object.assign(answered, { text: "line 801\nline 802\n", head, earlierError });
    return render(unitItem(aUnit({ started_at: at(HOUR) })), vi.fn());
  };
  it("offers the lines before the first one read, and says while they are read", async () => {
    expect(headOf(await shown("more"))).toBe("加载更早的日志");
    const loading = await shown("loading");
    expect(headOf(loading)).toBe("正在加载更早的日志…");
    expect(loading).toMatch(/<p[^>]*role="status"[^>]*data-testid="web-service-logs-head"/);
  });
  it("says where the run began, or that its beginning was not kept, or that the page holds no more", async () => {
    expect(headOf(await shown("start"))).toBe("已经是这次运行的开头");
    expect(headOf(await shown("gone"))).toBe("更早的输出超出了保留的上限，没有留下来");
    expect(headOf(await shown("full"))).toBe("更早的还有，页面上放不下了；下载可以看全。");
  });
  it("says what went wrong reading them, with a way to try again", async () => {
    expect(headOf(await shown("failed", "连不上服务器"))).toBe("连不上服务器 重试");
  });
  it("says nothing above a log read from its beginning, nor above an empty one", async () => {
    expect(await shown("")).not.toContain("web-service-logs-head");
    Object.assign(answered, { text: "", head: "start" });
    const empty = await render(unitItem(aUnit({ started_at: at(HOUR) })), vi.fn());
    expect(empty).not.toContain("web-service-logs-head");
    expect(empty).toContain("web-service-logs-quiet");
  });
});
