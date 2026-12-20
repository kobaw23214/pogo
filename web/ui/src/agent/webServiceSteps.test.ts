import { beforeEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { emptyLive, type Live, type Message, type PendingGate, type ToolName, type ToolResult } from "@/api/types";
import { buildActivityRuns } from "./activityRuns";
import type { Exchange } from "./exchanges";
import { summarizeGate } from "./gateSummary";
import { summarizeActivityCalls } from "./runSummary";
import { buildTimeline, type TimelineCall, type TimelineItem, type TurnItem } from "./timeline";
import { presentToolCall, toolCallState } from "./toolPresentation";
import { resolveToolIdentity } from "./toolIdentity";
import {
  adoptSwapGate, briefOf, cardPreviews, cardServices, linkServiceCalls, nameServices, swapAtRisk, swapFacts, swapNotice, swapTitle, webServiceFailed,
  webServiceIdentity, webServiceNotes, webServiceOutcome, WEB_SERVICE_SWAP,
} from "./webServiceSteps";
import { ownServiceLink } from "./webServiceLinks";

beforeEach(() => setLocale("zh-CN"));

const build = (over: Record<string, unknown> = {}) => ({
  build_id: "bld_1", purpose: "artifact", state: "succeeded", seconds: 14,
  steps: [{ step: 0, kind: "source", name: "source", state: "succeeded" }, { step: 1, kind: "build", name: "mvn package", state: "succeeded", seconds: 12 }], ...over,
});
const done = (details: Record<string, unknown>, over: Partial<ToolResult> = {}): ToolResult => ({ call_id: "c", text: JSON.stringify(details), is_error: false, details, ...over } as unknown as ToolResult);
const call = (action: string, over: Partial<TimelineCall> = {}, args: Record<string, unknown> = {}): TimelineCall =>
  ({ callId: `c_${action}`, name: "web_service" as ToolName, args: { action, ...args }, running: false, orphaned: false, ...over });
const refused = (code: string, details: Record<string, unknown> = {}): ToolResult => done({ error: { code, message: code, details } }, { is_error: true, text: `${code}: x` });
const swapArgs = (over: Record<string, unknown> = {}) => ({
  service_id: "wu_1", name: "扩线原料", service_version: 8, current_version: 7, based_on: 7, request_id: "wr_1", message: "修掉上传接口的空指针",
  files: { added: 1, modified: 2, deleted: 0 }, changes: [], tests: { state: "succeeded", passed: 14, failed: 0, skipped: 0 }, session: "s1", ...over,
});
const gate = (args = swapArgs()): PendingGate => ({ gate_id: "g1", call_id: "", tool: WEB_SERVICE_SWAP as ToolName, args, deadline: 0 });

describe("the rows", () => {
  it("say what was done to which service, never the tool and its action", () => {
    expect(resolveToolIdentity("web_service", { action: "build", project_root: "expander" })).toMatchObject({ verb: "构建", doing: "正在构建", target: "expander", glyph: "build", plainTarget: true });
    expect(resolveToolIdentity("web_service", { action: "builds", build_id: "bld_1", step: 2 }).verb).toBe("查看构建输出");
    expect(resolveToolIdentity("web_service", { action: "list" })).toMatchObject({ verb: "查看 Web 服务", target: undefined });
    expect(resolveToolIdentity("web_service", { action: "unheard-of", name: "旧版" }).verb).toBe("Web 服务");
    expect(resolveToolIdentity(WEB_SERVICE_SWAP, swapArgs())).toMatchObject({ verb: "换上", target: "扩线原料", glyph: "propose" });
  });

  it("names a service by what the panel calls it where the call has only its unit", () => {
    nameServices([{ id: "wu_named", name: "订单接口" }]);
    expect(webServiceIdentity({ action: "status", service_id: "wu_named" }).target).toBe("订单接口");
    // A name the call gives, or the conversation learned, comes first.
    expect(webServiceIdentity({ action: "status", service_id: "wu_named" }, "旧名").target).toBe("旧名");
    // Nothing known: the folder its copy is in.
    expect(webServiceIdentity({ action: "build", project_root: "./apps/expander/" }).target).toBe("expander");
  });

  it("say how it went after the service: passed, the counts, what did not pass", () => {
    const outcome = (action: string, details: Record<string, unknown>) => webServiceOutcome(call(action, { result: done(details) }));
    expect(outcome("build", { build: build() })).toEqual({ text: "通过" });
    expect(outcome("build", { build: build({ reused: true }) })).toEqual({ text: "通过，用了上次的结果" });
    expect(outcome("test", { build: build({ purpose: "test", tests: { passed: 14, failed: 0, skipped: 0 } }) })).toEqual({ text: "14 / 14 通过" });
    expect(outcome("test", { build: build({ purpose: "test", tests: { passed: 12, failed: 0, skipped: 2 } }) })).toEqual({ text: "12 / 12 通过，跳过 2 个" });
    expect(outcome("build", { build: build({ state: "failed", steps: [{ step: 1, kind: "build", name: "mvn", state: "failed" }] }) })).toEqual({ text: "编译没过", tone: "bad" });
    expect(outcome("test", { build: build({ state: "failed", tests: { passed: 12, failed: 2, skipped: 0 } }) })).toEqual({ text: "2 个没过", tone: "bad" });
    expect(outcome("build", { build: build({ state: "timed-out", steps: [] }) })).toEqual({ text: "超时了", tone: "bad" });
    expect(outcome("build", { build: build({ state: "building" }) })).toEqual({ text: "还在构建" });
    expect(outcome("checkout", { service_version: 8 })).toEqual({ text: "v8.0.0" });
    expect(outcome("list", { services: [{}], standing_services: [{}, {}] })).toEqual({ text: "3 个" });
    expect(outcome("status", { state: "failed" })).toEqual({ text: "出错了", tone: "bad" });
    expect(webServiceOutcome(call("build", { result: refused("BUILD_UNAVAILABLE") }))).toEqual({ text: "没成功", tone: "bad" });
  });

  it("say a proposal is waiting, and who decides in a group", () => {
    const waiting = call("propose", { running: true, gate: gate() });
    expect(webServiceOutcome(waiting)).toEqual({ text: "v8.0.0，等你确认", tone: "wait" });
    expect(webServiceOutcome(waiting, "等待 阿明 决定")?.text).toBe("v8.0.0，等待 阿明 决定");
    const reply = (state: string, extra: Record<string, unknown> = {}) => webServiceOutcome(call("propose", { result: done({ service_version: 8, state, ...extra }) }));
    expect(reply("accepted", { build: build({ activate: true }) })).toEqual({ text: "v8.0.0" });
    expect(reply("declined")).toEqual({ text: "v8.0.0" });
    expect(reply("accepted", { build: build({ activate: true, state: "failed", rollback: { state: "restored" } }) })).toEqual({ text: "v8.0.0，没启动起来", tone: "wait" });
    expect(reply("accepted", { build: build({ activate: true, state: "failed", rollback: { state: "failed" } }) })).toEqual({ text: "v8.0.0，没启动起来", tone: "bad" });
    expect(reply("accepted", { build: build({ activate: true, state: "activating" }) })).toEqual({ text: "v8.0.0，正在换上" });
  });

  it("count a build or a test that did not pass, and a swap left standing still, as a failed step", () => {
    const failed = (action: string, over: Record<string, unknown>) => call(action, { result: done({ build: build(over) }) });
    expect(webServiceFailed(failed("build", { state: "failed" }))).toBe(true);
    expect(webServiceFailed(failed("test", { state: "timed-out" }))).toBe(true);
    expect(webServiceFailed(failed("build", { state: "cancelled" }))).toBe(false);
    expect(webServiceFailed(failed("builds", { state: "failed" }))).toBe(false);
    expect(webServiceFailed(failed("propose", { state: "failed", rollback: { state: "failed" } }))).toBe(true);
    expect(webServiceFailed(failed("propose", { state: "failed", rollback: { state: "restored" } }))).toBe(false);
    expect(toolCallState(failed("build", { state: "failed" }))).toBe("error");
    const row = presentToolCall(failed("build", { state: "failed", steps: [{ step: 1, kind: "build", name: "mvn", state: "failed" }] }));
    expect(row).toMatchObject({ glyph: "failed", name: "构建", outcome: "编译没过", tone: "bad", meta: "14 秒", statusLabel: undefined });
  });

  it("put at the right edge how long the build took, and nothing for a proposal", () => {
    expect(presentToolCall(call("build", { result: done({ build: build({ seconds: 14 }) }) })).meta).toBe("14 秒");
    expect(presentToolCall(call("propose", { result: done({ service_version: 8, state: "accepted", build: build({ seconds: 14 }) }, { duration_ms: 99_000 }) })).meta).toBeUndefined();
    // Waiting on its card, the words say so once: no second pill.
    expect(presentToolCall(call("propose", { running: true, gate: gate() }))).toMatchObject({ outcome: "v8.0.0，等你确认", tone: "wait", statusLabel: undefined });
  });
});

describe("naming the services of a conversation", () => {
  const items = (calls: TimelineCall[]) => [{ kind: "turn", calls } as unknown as TurnItem] as TimelineItem[];
  it("reads names from replies and finds a build's service by the folder its copy is in", () => {
    const listed = call("list", { result: done({ standing_services: [{ service_id: "wu_1", name: "扩线原料" }] }) });
    const copied = call("checkout", { callId: "c2", result: done({ service_id: "wu_1", name: "扩线原料", service_version: 7, project_root: "expander" }) }, { service_id: "wu_1" });
    const built = call("build", { callId: "c3", running: true }, { project_root: "./expander" });
    const calls = [listed, copied, built];
    linkServiceCalls(items(calls));
    expect(built.service).toEqual({ id: "wu_1", name: "扩线原料" });
  });
  it("takes the latest name of a renamed service", () => {
    const first = call("status", { result: done({ service_id: "wu_2", name: "旧名" }) });
    const renamed = call("rename", { callId: "c4", result: done({}) }, { service_id: "wu_2", display_name: "新名" });
    linkServiceCalls(items([first, renamed]));
    expect(first.service?.name).toBe("新名");
  });
});

describe("the swap's card", () => {
  const proposing = (over: Partial<TimelineCall> = {}, args: Record<string, unknown> = { service_id: "wu_1", message: "x" }) => call("propose", { running: true, ...over }, args);

  it("goes on the propose call of its service, and nowhere while that is not in view", () => {
    const other = proposing({ callId: "p0" }, { service_id: "wu_9" }), mine = proposing({ callId: "p1" });
    expect(adoptSwapGate([other, mine], gate())).toBe(true);
    expect(mine.gate?.gate_id).toBe("g1");
    expect(other.gate).toBeUndefined();
    expect(adoptSwapGate([call("build", { running: true })], gate())).toBe(false);
    expect(adoptSwapGate([proposing({ result: done({}) })], gate())).toBe(false);
  });

  it("is on one row of the conversation, named from the card, with no second made-up row", () => {
    const live: Live = { ...emptyLive(), active: true, pending_gates: [gate()] };
    const messages: Message[] = [
      { id: "u", role: "user", content: [{ type: "text", text: "换上去" }] },
      { id: "a", role: "assistant", content: [{ type: "tool_use", id: "p1", name: "web_service", input: { action: "propose", project_root: "expander", message: "x" } }] },
    ];
    const calls = buildTimeline(messages, {}, live).flatMap(item => item.kind === "turn" ? item.calls : []);
    expect(calls).toHaveLength(1);
    expect(calls[0]).toMatchObject({ callId: "p1", gate: { gate_id: "g1" } });
  });

  it("stands on a row made of it while its call is not in view", () => {
    const live: Live = { ...emptyLive(), active: true, pending_gates: [gate()] };
    const calls = buildTimeline([{ id: "u", role: "user", content: [{ type: "text", text: "换上去" }] }], {}, live).flatMap(item => item.kind === "turn" ? item.calls : []);
    expect(calls).toHaveLength(1);
    expect(presentToolCall(calls[0])).toMatchObject({ name: "提交", target: "扩线原料", outcome: "v8.0.0，等你确认" });
  });

  it("asks with the service and the version, and states the files and the tests", () => {
    expect(swapTitle(swapArgs())).toBe("把“扩线原料”换成 v8.0.0 吗？");
    expect(swapTitle(swapArgs({ current_version: undefined }))).toBe("让“扩线原料”用上 v8.0.0 吗？");
    expect(swapFacts(swapArgs(), true).map(fact => fact.text)).toEqual(["改了 3 个文件", "构建通过", "测试 14 / 14 通过"]);
    expect(swapFacts(swapArgs(), false).map(fact => fact.text)).toEqual(["改了 3 个文件", "测试 14 / 14 通过"]);
    // Tests that did not all pass ran on what was built; none that passed says nothing of the build.
    expect(swapFacts(swapArgs({ tests: { state: "failed", passed: 12, failed: 2 } }), true).map(fact => fact.text)).toEqual(["改了 3 个文件", "构建通过", "测试有 2 个没过"]);
    expect(swapFacts(swapArgs({ tests: { state: "failed", passed: 0, failed: 1 } }), true).map(fact => fact.text)).toEqual(["改了 3 个文件", "测试有 1 个没过"]);
    expect(swapFacts(swapArgs({ tests: undefined })).pop()).toMatchObject({ mark: "none", text: "没有跑测试" });
    expect(swapFacts(swapArgs({ tests: { state: "failed", passed: 12, failed: 2 } })).pop()).toMatchObject({ mark: "fail", text: "测试有 2 个没过", tone: "bad" });
    expect(swapFacts(swapArgs({ tests: { state: "failed", passed: 0, failed: 0 } })).pop()).toMatchObject({ text: "测试没跑成", tone: "bad" });
    expect(swapFacts(swapArgs({ files: { added: 0, modified: 0, deleted: 0 } }))[0].text).toBe("和在用的那一版一样");
  });

  it("turns round when the tests did not pass: Enter declines, 仍然换上 is the other button", () => {
    const good = summarizeGate(gate(), "换上"), bad = summarizeGate(gate(swapArgs({ tests: { state: "failed", passed: 12, failed: 2 } })), "换上");
    expect(good.risky).toBe(false);
    expect(good.answers).toEqual({ allow: "换上 v8.0.0", allowAnyway: "仍然换上", reject: "先不换" });
    expect(good.remember).toBeUndefined();
    expect(good.rules ?? []).toEqual([]);
    expect(bad.risky).toBe(true);
    expect(swapAtRisk(gate(swapArgs({ tests: { state: "failed", passed: 12, failed: 2 } })))).toBe(true);
    expect(swapAtRisk(gate())).toBe(false);
    expect(swapAtRisk({ ...gate(), tool: "bash" as ToolName })).toBe(false);
  });

  it("is told in a notification in its own words", () => {
    expect(swapNotice(WEB_SERVICE_SWAP, swapArgs())).toBe("换版：把“扩线原料”换成 v8.0.0 吗？");
    expect(swapNotice("bash", { command: "go test" })).toBeUndefined();
    expect(swapNotice(WEB_SERVICE_SWAP, undefined)).toBeUndefined();
  });
});

describe("the work and the cards", () => {
  const exchange = (calls: TimelineCall[], finished = true): Exchange => ({
    id: "x", finished, turns: [{ kind: "turn", id: "t", index: 1, thinking: "", text: "", calls, streaming: false, sources: [] }], notices: [],
  } as unknown as Exchange);
  const settled = (over: Record<string, unknown>) => call("propose", { callId: "p", result: done({ service_id: "wu_1", service_version: 8, ...over }) });

  it("ends the run after a proposal and puts what came of it on a line of its own", () => {
    const nodes = buildActivityRuns(exchange([call("build", { callId: "b", result: done({ build: build() }) }), settled({ state: "declined" }), call("status", { callId: "s", result: done({}) })]));
    expect(nodes.map(node => node.kind)).toEqual(["run", "swap", "run"]);
    expect(buildActivityRuns(exchange([call("propose", { callId: "p", running: true })], false)).map(node => node.kind)).toEqual(["run"]);
    expect(buildActivityRuns(exchange([call("propose", { callId: "p", result: refused("VERSION_STALE") })])).map(node => node.kind)).toEqual(["run"]);
  });

  it("counts builds, tests and the rest apart", () => {
    const calls = [call("build", { callId: "a", result: done({ build: build() }) }), call("test", { callId: "b", result: done({ build: build() }) }), call("status", { callId: "c", result: done({}) })];
    expect(summarizeActivityCalls(calls).clauses.map(clause => clause.kind)).toEqual(["serviceBuild", "serviceTest", "serviceOther"]);
  });

  it("gives a card to a standing service the turn proposed a version of or opened, once each", () => {
    const calls = [
      call("open", { callId: "1", result: done({ service_id: "wu_2" }) }),
      settled({ state: "accepted" }),
      call("open", { callId: "2", result: done({ service_id: "wu_1" }) }),
      call("build", { callId: "3", result: done({ service_id: "wu_3" }) }),
      call("open", { callId: "4", result: done({ service_id: "ws_site" }) }),
      call("open", { callId: "5", result: refused("SERVICE_NOT_READY") }),
    ];
    expect(cardServices(calls)).toEqual(["wu_2", "wu_1"]);
  });

  it("says what is under a step before it is opened", () => {
    expect(webServiceNotes(call("build", { running: true }))).toBe("progress");
    expect(webServiceNotes(call("propose", { running: true, gate: gate() }))).toBe("");
    expect(webServiceNotes(call("logs", { running: true }))).toBe("");
    expect(webServiceNotes(call("propose", { result: refused("VERSION_STALE") }))).toBe("reason");
    expect(webServiceNotes(call("test", { result: done({ build: build({ state: "failed", tests: { passed: 1, failed: 1, skipped: 0 } }) }) }))).toBe("tests");
    expect(webServiceNotes(call("test", { result: done({ build: build({ tests: { passed: 2, failed: 0, skipped: 0 } }) }) }))).toBe("");
  });

  it("reads only a build it can make out", () => {
    expect(briefOf(undefined)).toBeUndefined();
    expect(briefOf({ state: "succeeded" })).toBeUndefined();
    expect(briefOf({ build_id: "b", state: "succeeded", tests: { passed: "x", failures: [{ name: " " }, { name: "A", message: "no" }] } })?.tests).toMatchObject({ passed: 0, failures: [{ name: "A", message: "no" }] });
  });
});

describe("an Agent's preview of its copy", () => {
  const P = "wp_0123456789abcdef0123456789abcdef";
  const preview = (state: string, over: Record<string, unknown> = {}) => ({ preview_id: P, service_id: "wu_1", project_root: "orders", state, ready: state === "ready", ...over });

  it("is a row of its own, named after the service whose copy it runs", () => {
    expect(resolveToolIdentity("web_service", { action: "preview", project_root: "orders" })).toMatchObject({ verb: "预览", doing: "正在准备预览", target: "orders" });
    const calls = [
      call("checkout", { callId: "1", result: done({ service_id: "wu_1", name: "订单接口", project_root: "orders" }) }, { service_id: "wu_1" }),
      call("preview", { callId: "2", result: done(preview("ready")) }, { project_root: "orders" }),
      call("status", { callId: "3", result: done(preview("building")) }, { service_id: P }),
      call("logs", { callId: "4", result: done({ service_id: P, text: "listening" }) }, { service_id: P }),
      call("stop", { callId: "5", result: done({ preview_id: P, state: "inactive" }) }, { service_id: P, operation_id: "o" }),
    ];
    linkServiceCalls([{ kind: "turn", calls } as unknown as TimelineItem]);
    expect(calls.map(one => one.service)).toEqual(Array(5).fill({ id: "wu_1", name: "订单接口" }));
    expect(webServiceIdentity(calls[2].args, calls[2].service?.name)).toMatchObject({ verb: "查看预览", target: "订单接口" });
    expect(webServiceIdentity(calls[3].args, calls[3].service?.name)).toMatchObject({ verb: "查看预览日志", target: "订单接口" });
    expect(webServiceIdentity(calls[4].args, calls[4].service?.name)).toMatchObject({ verb: "停止预览", doing: "正在停止预览", target: "订单接口" });
    // A preview's ID is no service's: nothing is named after the ID itself.
    const nameless = webServiceIdentity({ action: "open", service_id: P, operation_id: "o" });
    expect(nameless.verb).toBe("打开预览");
    expect(nameless.target).toBeUndefined();
  });

  it("says how the preview does: running, being built, not started, the newest change not started, stopped", () => {
    const outcome = (state: string, over: Record<string, unknown> = {}) => webServiceOutcome(call("preview", { result: done(preview(state, over)) }, { project_root: "orders" }));
    expect(outcome("ready")).toEqual({ text: "在运行" });
    expect(outcome("building")).toEqual({ text: "正在构建" });
    expect(outcome("queued")).toEqual({ text: "正在构建" });
    expect(outcome("failed")).toEqual({ text: "没起来", tone: "bad" });
    expect(outcome("failed", { ready: true })).toEqual({ text: "最新改动没起来", tone: "wait" });
    expect(outcome("inactive")).toEqual({ text: "已停止" });
    expect(webServiceOutcome(call("status", { result: done(preview("ready")) }, { service_id: P }))).toEqual({ text: "在运行" });
    // A preview that did not start failed as a step; one whose newest change did not, while the one before runs, did not.
    expect(webServiceFailed(call("preview", { result: done(preview("failed")) }))).toBe(true);
    expect(webServiceFailed(call("preview", { result: done(preview("failed", { ready: true })) }))).toBe(false);
    expect(webServiceFailed(call("preview", { result: done(preview("ready")) }))).toBe(false);
  });

  it("is asked about on the card in its own words, never as a change of the service", () => {
    const ask = (args: Record<string, unknown>, service?: { name: string }) =>
      summarizeGate({ gate_id: "g", call_id: "c", tool: "web_service" as ToolName, args, deadline: 0 }, "Web 服务", true, "", true, service);
    expect(ask({ action: "preview", operation_id: "o", project_root: "orders" }, { name: "订单接口" })).toMatchObject({
      title: "要预览“订单接口”的副本吗？", note: "预览在沙箱里跑，不动正在用的那一版；30 分钟没人用就自动停止。" });
    expect(ask({ action: "preview", operation_id: "o", project_root: "orders" }).title).toBe("要预览“orders”的副本吗？");
    expect(ask({ action: "open", operation_id: "o", service_id: P }, { name: "订单接口" })).toMatchObject({
      title: "要把“订单接口”预览的地址交给 Agent 吗？", note: "这个地址只能进这一次预览，30 分钟内有效。" });
    const stop = ask({ action: "stop", operation_id: "o", service_id: P }, { name: "订单接口" });
    expect(stop.title).toBe("要停止“订单接口”的预览吗？");
    expect(stop.note).toBeUndefined();
    // A website's stop is asked as it was.
    expect(ask({ action: "stop", operation_id: "o", service_id: "ws_1" }).title).toBe("要停止网站服务吗？");
  });

  it("gets a card under the answer, once, as the turn left it, and opening it is no service's card", () => {
    const Q = "wp_fedcba9876543210fedcba9876543210";
    const calls = [
      call("preview", { callId: "1", result: done(preview("building")) }, { project_root: "orders" }),
      call("open", { callId: "2", result: done({ ...preview("ready"), browser_url: null }) }, { service_id: P, operation_id: "o" }),
      call("preview", { callId: "3", result: done({ ...preview("ready"), preview_id: Q, project_root: "web" }) }, { project_root: "web" }),
      call("stop", { callId: "4", result: done({ preview_id: Q, state: "inactive" }) }, { service_id: Q, operation_id: "o2" }),
      call("preview", { callId: "5", result: refused("FEATURE_UNAVAILABLE") }, { project_root: "api" }),
    ];
    expect(cardPreviews(calls)).toEqual([{ previewId: P, serviceId: "wu_1", projectRoot: "orders" }]);
    expect(cardServices(calls)).toEqual([]);
  });
});

describe("a link to a service in an answer", () => {
  const here = { origin: "http://pogo.test", pathname: "/a/ag_1" };
  it("is the page's own only for this Agent's page and this conversation", () => {
    expect(ownServiceLink("/a/ag_1?c=s1&web_service=ws_1", here, "s1")).toEqual({ serviceId: "ws_1", sessionId: "s1" });
    expect(ownServiceLink("http://pogo.test/a/ag_1?c=s1&web_service=ws_1", here, "s1")).toEqual({ serviceId: "ws_1", sessionId: "s1" });
    expect(ownServiceLink("/a/ag_1?c=s1&web_service=ws_1", here, "s2")).toBeNull();
    expect(ownServiceLink("/a/ag_2?c=s1&web_service=ws_1", here, "s1")).toBeNull();
    expect(ownServiceLink("http://other.test/a/ag_1?c=s1&web_service=ws_1", here, "s1")).toBeNull();
    expect(ownServiceLink("/a/ag_1?c=s1", here, "s1")).toBeNull();
    expect(ownServiceLink("/a/ag_1?c=s1&web_service=ws_1", here, null)).toBeNull();
    expect(ownServiceLink("https://[bad", here, "s1")).toBeNull();
  });
});
