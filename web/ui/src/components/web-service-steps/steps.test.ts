import { beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, h, ref, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { tidy } from "@/components/base/testing";
import { textOf } from "@/components/markupTesting";
import { aUnit } from "@/components/web-services/testing";
import { unitItem } from "@/components/web-services/model";
import { webServicesPanelKey } from "@/components/web-services/panelKey";
import type { WebServicesPanel } from "@/components/web-services/useWebServicesPanel";
import type { PendingGate, ToolName, ToolResult } from "@/api/types";
import type { TimelineCall } from "@/agent/timeline";
import { WEB_SERVICE_SWAP } from "@/agent/webServiceSteps";
import type { UnitRequest } from "@/api/webUnits";
import GateCard from "@/components/GateCard.vue";
import ToolCall from "@/components/ToolCall.vue";
import ServiceCards from "./ServiceCards.vue";
import SwapChanges from "./SwapChanges.vue";
import SwapOutcome from "./SwapOutcome.vue";
import WebServiceDetails from "./WebServiceDetails.vue";
import { excerptLines, excerptPieces, refusalNote, testName } from "./stepWords";
import { swapLine } from "./swapLine";

beforeEach(async () => { await setLocale("zh-CN"); });

const unit = aUnit({ id: "wu_1", name: "扩线原料", profile: "java-web", current_version: 8, latest_version: 8 });
function panelOf(units = [unit]): WebServicesPanel {
  const items = units.map(one => unitItem(one));
  return { units: ref(units), itemOf: (key: string) => items.find(item => item.key === key), open: vi.fn(), reveal: vi.fn(() => true), sessionId: ref("s1") } as unknown as WebServicesPanel;
}
async function render(component: Component, props: Record<string, unknown> = {}, panel: WebServicesPanel | null = panelOf()): Promise<string> {
  const app = createSSRApp({ render: () => h(component, props) }).use(i18n);
  if (panel) app.provide(webServicesPanelKey, panel);
  return tidy(await renderToString(app));
}

const swapArgs = (over: Record<string, unknown> = {}) => ({
  service_id: "wu_1", name: "扩线原料", service_version: 8, current_version: 7, based_on: 7, request_id: "wr_1", message: "修掉上传接口的空指针",
  files: { added: 1, modified: 2, deleted: 0 }, changes: [{ path: "src/UploadController.java", status: "modified" }, { path: "src/FileNames.java", status: "added" }],
  tests: { state: "succeeded", passed: 14, failed: 0, skipped: 0 }, session: "s1", ...over,
});
const gate = (args = swapArgs()): PendingGate => ({ gate_id: "g1", call_id: "", tool: WEB_SERVICE_SWAP as ToolName, args, deadline: 0 });
const result = (details: Record<string, unknown>, over: Partial<ToolResult> = {}): ToolResult => ({ call_id: "c", text: JSON.stringify(details), is_error: false, details, ...over } as unknown as ToolResult);
const call = (action: string, over: Partial<TimelineCall> = {}): TimelineCall => ({ callId: `c_${action}`, name: "web_service" as ToolName, args: { action }, running: false, orphaned: false, service: { id: "wu_1", name: "扩线原料" }, ...over });

describe("the swap's card", () => {
  it("asks the question, shows the Agent's line and three facts, and answers in its own words", async () => {
    const html = await render(GateCard, { gate: gate(), live: true });
    const text = textOf(html);
    expect(text).toContain("把“扩线原料”换成 v8.0.0 吗？");
    expect(text).toContain("修掉上传接口的空指针");
    expect(text).toContain("改了 3 个文件"); expect(text).toContain("构建通过"); expect(text).toContain("测试 14 / 14 通过");
    expect(text).toContain("换上 v8.0.0"); expect(text).toContain("先不换"); expect(text).toContain("查看改动"); expect(text).toContain("写一句原因");
    // Nothing to keep: no menu that would allow for good.
    expect(html).not.toContain("data-gate-more");
    expect(html).toMatch(/data-gate-kind="swap"/);
    // Enter puts it into use.
    expect(html).toMatch(/data-gate-primary[^>]*data-gate-answer="allow"|data-gate-answer="allow"[^>]*data-gate-primary/);
  });
  it("turns round when the tests did not pass", async () => {
    const html = await render(GateCard, { gate: gate(swapArgs({ tests: { state: "failed", passed: 12, failed: 2 } })), live: true });
    expect(textOf(html)).toContain("测试有 2 个没过"); expect(textOf(html)).toContain("仍然换上");
    expect(html).toMatch(/data-gate-primary[^>]*data-gate-answer="reject"|data-gate-answer="reject"[^>]*data-gate-primary/);
  });
  it("lists what it changes when asked, with the failed tests and the version it stands on", async () => {
    const html = await render(SwapChanges, { args: swapArgs({ files: { added: 3, modified: 22, deleted: 0 }, based_on: 5, tests: { state: "failed", passed: 1, failed: 1, failures: [{ suite: "com.x.UploadTest", name: "keepsName", message: "期望 report" }] } }) });
    const text = textOf(html);
    expect(text).toContain("和在用的 v7.0.0 比"); expect(text).toContain("src/UploadController.java"); expect(text).toContain("还有 23 个文件");
    expect(text).toContain("UploadTest.keepsName"); expect(text).toContain("期望 report");
    expect(text).toContain("v5.0.0 没有换上过");
  });
});

describe("the line after a proposal", () => {
  const reply = (state: string, extra: Record<string, unknown> = {}) => ({ service_id: "wu_1", service_version: 8, request_id: "wr_1", state, ...extra });
  const build = (extra: Record<string, unknown> = {}) => ({ build_id: "bld_1", purpose: "deploy", activate: true, state: "succeeded", seconds: 12, steps: [], ...extra });
  const line = (r: Record<string, unknown>, more: Partial<Parameters<typeof swapLine>[0]> = {}) => swapLine({ reply: r, mine: true, ...more })!;

  it("says what came of it", () => {
    expect(line(reply("accepted", { build: build() }))).toMatchObject({ mark: "check", tone: "good", text: "已换上 v8.0.0", aside: "用了 12 秒" });
    expect(line(reply("declined"))).toMatchObject({ mark: "square", text: "没有换", aside: "v8.0.0 留在“版本”里，随时可以换上" });
    expect(line(reply("declined", { reason: "先看看日志" })).aside).toBe("原因：先看看日志");
    expect(line(reply("declined", { reason: "a later version was decided on instead" })).text).toBe("有更新的一版了，这一版不用再定了");
    expect(line(reply("accepted", { build: build({ state: "failed", rollback: { state: "restored", reason: { code: "HEALTH_CHECK_FAILED", message: "x" }, waited_seconds: 120, down_seconds: 5 } }) }), { outcome: { state: "rolled-back", at: "", restored: 7 } }))
      .toMatchObject({ mark: "warn", tone: "wait", text: "v8.0.0 没启动起来，已退回 v7.0.0", aside: "2 分里健康检查一直没过 · 中间断了大约 5 秒" });
    expect(line(reply("accepted", { build: build({ state: "failed", rollback: { state: "failed" } }) }))).toMatchObject({ tone: "bad", text: "v8.0.0 没启动起来，退回也没成功，服务现在停着" });
    expect(line(reply("accepted", { build: build({ state: "failed" }) }))).toMatchObject({ text: "v8.0.0 没换上", aside: "在用的那一版照常运行" });
    expect(line(reply("accepted", { build: build({ state: "activating" }) }))).toMatchObject({ mark: "wait", text: "正在换上 v8.0.0" });
  });

  /** A request as the server answers it: only what a case is about is named. */
  const decided = (state: UnitRequest["state"]): UnitRequest => ({ id: "wr_1", state, service_version: 8, based_on: 7, current_version: 7, files: { added: 0, modified: 1, deleted: 0 }, changes: [], message: "", agent: "ag_1", session: "s1", created_at: "", created_by: "" });
  it("stays open to its owner while nobody decided, and follows what became of it", () => {
    expect(line(reply("pending"))).toMatchObject({ text: "v8.0.0 还等你确认", open: true });
    expect(line(reply("pending"), { mine: false })).toMatchObject({ text: "v8.0.0 还等服务的主人确认", open: false });
    expect(line(reply("pending", { reason: "it was accepted, but could not be put into use: QUOTA_EXCEEDED: no room" }))).toMatchObject({ aside: "确认了，但没换上：QUOTA_EXCEEDED: no room", open: true });
    expect(line(reply("pending"), { request: decided("declined") })).toMatchObject({ text: "后来决定先不换" });
    expect(line(reply("pending"), { request: decided("superseded") }).text).toBe("有更新的一版了，这一版不用再定了");
    expect(line(reply("pending"), { request: decided("accepted") })).toMatchObject({ text: "正在换上 v8.0.0" });
    expect(line(reply("pending"), { outcome: { state: "ready", at: "" } })).toMatchObject({ mark: "check", text: "后来换上了 v8.0.0" });
    expect(line(reply("pending"), { outcome: { state: "rolled-back", at: "", restored: 7 } }).text).toBe("v8.0.0 没启动起来，已退回 v7.0.0");
    expect(swapLine({ reply: { state: "accepted" }, mine: true })).toBeUndefined();
  });

  it("is drawn as a line, with its two answers for its owner and a way to the panel", async () => {
    const mine = await render(SwapOutcome, { call: call("propose", { result: result(reply("pending")) }) });
    expect(textOf(mine)).toContain("v8.0.0 还等你确认"); expect(textOf(mine)).toContain("换上 v8.0.0"); expect(textOf(mine)).toContain("先不换"); expect(textOf(mine)).toContain("在面板里看");
    const others = await render(SwapOutcome, { call: call("propose", { result: result(reply("pending")) }) }, panelOf([]));
    expect(textOf(others)).toContain("还等服务的主人确认"); expect(textOf(others)).not.toContain("先不换");
    const done = await render(SwapOutcome, { call: call("propose", { result: result(reply("declined")) }) });
    expect(textOf(done)).toContain("没有换"); expect(done).not.toContain("swap-outcome-accept");
    const failing = await render(SwapOutcome, { call: call("propose", { result: result(reply("pending", { tests: { state: "failed", failed: 2 } })) }) });
    expect(textOf(failing)).toContain("仍然换上");
  });
});

describe("a step's row and what is under it", () => {
  const failedBuild = call("build", { result: result({ build: { build_id: "bld_1", purpose: "artifact", state: "failed", seconds: 9, steps: [{ step: 1, kind: "build", name: "mvn", state: "failed" }], excerpt: "UploadController.java:42: 错误: 找不到符号\n  符号: 变量 FileNames\n" } }) });

  it("says how it went in the row's own button, in its colour, and says nothing a second time", async () => {
    const html = await render(ToolCall, { call: failedBuild, runActive: false, layered: true });
    expect(textOf(html)).toContain("构建"); expect(textOf(html)).toContain("扩线原料"); expect(textOf(html)).toContain("· 编译没过");
    expect(html).toContain("tone-bad");
    const button = /<button[^>]*class="tool-label"[\s\S]*?<\/button>/.exec(html)?.[0] ?? "";
    expect(button).toContain("编译没过");
    expect(html).not.toContain("step-failure-reason");
  });
  it("opens to the lines that failed and that the task goes on", async () => {
    const html = await render(WebServiceDetails, { call: failedBuild });
    expect(textOf(html)).toContain("符号: 变量 FileNames");
    expect(textOf(html)).toContain("任务照常继续");
    expect(html).toMatch(/<b[^>]*>错误<\/b>/);
  });
  it("shows the tests that did not pass in a block under the row", async () => {
    const html = await render(ToolCall, { call: call("test", { result: result({ build: { build_id: "bld_2", purpose: "test", state: "failed", seconds: 21, steps: [], tests: { passed: 12, failed: 2, skipped: 0, seconds: 21, failures: [{ suite: "UploadTest", name: "keepsName", message: "期望 report" }], failures_omitted: 1 } } }) }), runActive: false, layered: true });
    const text = textOf(html);
    expect(text).toContain("测试 · 扩线原料"); expect(text).toContain("12 个通过"); expect(text).toContain("2 个没过"); expect(text).toContain("UploadTest.keepsName"); expect(text).toContain("还有 1 个没过的没列出来"); expect(text).toContain("看完整输出");
  });
  it("says why a refused call did not work", async () => {
    const html = await render(ToolCall, { call: call("propose", { result: result({ error: { code: "VERSION_STALE", message: "x", details: { latest: 8, changed: ["src/a/EnrichService.java"] } } }, { is_error: true, text: "VERSION_STALE: x" }) }), runActive: false, layered: true });
    expect(textOf(html)).toContain("这期间服务已经更新到 v8.0.0，改过 EnrichService.java");
    expect(textOf(html)).toContain("· 没成功");
  });
});

describe("the cards under an answer", () => {
  it("give a service its dot, name and state, and the two ways to it", async () => {
    const html = await render(ServiceCards, { ids: ["wu_1", "wu_missing"] });
    expect(textOf(html)).toContain("扩线原料"); expect(textOf(html)).toContain("Java 17 · v8.0.0 · 正在运行");
    expect(textOf(html)).toContain("在面板里看"); expect(textOf(html)).toContain("打开");
    expect(html.match(/service-card"/g)).toHaveLength(1);
  });
  it("are none for a service the panel does not have", async () => {
    expect(await render(ServiceCards, { ids: ["wu_other"] })).not.toContain("service-card");
    expect(await render(ServiceCards, { ids: ["wu_1"] }, null)).not.toContain("service-card");
  });
});

describe("the words under a step", () => {
  it("name a test the way it is read and take the last lines of an excerpt", () => {
    expect(testName({ suite: "com.acme.UploadTest", name: "keepsName" })).toBe("UploadTest.keepsName");
    expect(testName({ suite: "tests/test_a.py", name: "test_b" })).toBe("test_a.test_b");
    expect(testName({ name: "TestThing" })).toBe("TestThing");
    expect(excerptLines("a\nb\n\n").pop()).toBe("b");
    expect(excerptLines(Array.from({ length: 30 }, (_, i) => String(i)).join("\n"))).toHaveLength(12);
    expect(excerptPieces("x: error: boom").map(piece => piece.bad)).toEqual([false, true, false]);
  });
  it("says a refusal by its code, and the server's words only for a code the page does not know", () => {
    expect(refusalNote({ code: "CONFIRMATION_UNAVAILABLE", message: "x" })).toBe("这时没有人能确认，所以没有提交。");
    expect(refusalNote({ code: "CHECKOUT_CONFLICT", message: "x", details: { reason: "edited", project_root: "expander" } })).toBe("文件夹 expander 里有没提交的改动，没有动它。");
    expect(refusalNote({ code: "SOMETHING_NEW", message: "server words" })).toBe("服务端说：server words");
    expect(refusalNote({ code: "BUILD_UNAVAILABLE", message: "x" })).toBe("现在不能构建。");
  });
  it("says which files changed meanwhile cannot be told where the version the copy was made of keeps only its record, or its name", async () => {
    // As an Agent's copy that fell behind is refused (pogo/webunit/agent.go staleCopy): changed is empty for that, not because nothing was changed.
    const stale = (kept?: string) => refusalNote({ code: "VERSION_STALE", message: "x", details: { based_on: 2, based_on_label: "v26.12.5-rc.2", latest: 3, latest_label: "v26.12.5-rc.3", changed: [], ...(kept ? { based_on_kept: kept } : {}) } });
    expect(stale("record")).toBe("这期间服务已经更新到 v26.12.5-rc.3。v26.12.5-rc.2 只留了记录，比不出具体改了哪些文件。Agent 会先取最新的一版，再把自己的改动放上去。");
    expect(stale("name")).toBe("这期间服务已经更新到 v26.12.5-rc.3。v26.12.5-rc.2 已经不在了，比不出改了什么。Agent 会先取最新的一版，再把自己的改动放上去。");
    expect(stale()).toBe("这期间服务已经更新到 v26.12.5-rc.3。Agent 会先取最新的一版，再把自己的改动放上去。");
    await setLocale("en");
    expect(stale("record")).toBe("The service was updated to v26.12.5-rc.3 meanwhile. Only the record of v26.12.5-rc.2 is kept, so which files changed cannot be shown. The Agent takes the newest version first and puts its own changes on it.");
  });
  it("says so as well where the refusal is an edit's, which names the version base and says what is kept of it as base_kept", () => {
    // As Store.stale refuses what was made from a version that is not the newest any more (pogo/webunit/edit.go), storing an
    // older one again from a page that showed the newest, say: base, base_label and base_kept, not based_on.
    const stale = (kept: string) => refusalNote({ code: "VERSION_STALE", message: "x", details: { base: 2, base_label: "v26.12.5-rc.2", latest: 3, latest_label: "v26.12.5-rc.3", changed: [], base_kept: kept } });
    expect(stale("record")).toBe("这期间服务已经更新到 v26.12.5-rc.3。v26.12.5-rc.2 只留了记录，比不出具体改了哪些文件。Agent 会先取最新的一版，再把自己的改动放上去。");
    expect(stale("name")).toBe("这期间服务已经更新到 v26.12.5-rc.3。v26.12.5-rc.2 已经不在了，比不出改了什么。Agent 会先取最新的一版，再把自己的改动放上去。");
  });
});
