import { beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import type { PendingGate, ToolName } from "@/api/types";
import { i18n, setLocale } from "@/i18n";
import { vTip } from "@/components/base/tip";
import GateCard from "@/components/GateCard.vue";
import { summarizeGate } from "./gateSummary";
import { gateMoreItems } from "./gateMore";
import { resolveToolIdentity } from "./toolIdentity";
import { webServiceIdentity, webServiceOutcome } from "./webServiceSteps";
import type { TimelineCall } from "./timeline";
import { serviceNotice } from "@/components/web-services/serviceNews";
import {
  adoptAskGate, askAnswers, askCall, askCreate, askFacts, askHint, askKept, askLater, askNote, askNotice, askRisky, askRowVerb, askSettingRows, askStepOutcome, askTitle, askVersionNote, asksOwner,
  staleReason, storeAskedSecret, WEB_SERVICE_REQUEST,
} from "./webServiceAsks";

// The card of what an Agent asks its owner to do to a standing service
// (web/web_units_asks.go, webunit.AskCard): its question, facts and answers in
// the owner's words, and the secret's box whose value never goes into the answer.

const card = (fields: Record<string, unknown>) => ({ service_id: "wu_1", name: "请假", session: "s1", state: "ready", running: true, current_version: 7, ...fields });
const gate = (args: Record<string, unknown>): PendingGate => ({ gate_id: "g1", call_id: "", tool: WEB_SERVICE_REQUEST as ToolName, args, deadline: 0 });
async function render(args: Record<string, unknown>) {
  const app = createSSRApp({ render: () => h(GateCard, { gate: gate(args), live: true }) }).use(i18n);
  app.directive("tip", vTip);
  return renderToString(app);
}
const plain = (html: string) => html.replace(/<!--.*?-->/g, "").replace(/<[^>]+>/g, " ").replace(/\s+/g, " ");

beforeEach(() => setLocale("zh-CN"));

describe("what an Agent asks for, on its card", () => {
  it("asks each kind in its own words, and answers it in them (board 60's table)", () => {
    const rows = [
      [card({ kind: "start", running: false, state: "stopped" }), "启动“请假”吗？", "启动", "先不启动"],
      [card({ kind: "stop" }), "停止“请假”吗？", "停止", "先不停"],
      [card({ kind: "restart" }), "重启“请假”吗？", "重启", "先不重启"],
      [card({ kind: "activate", service_version: 5 }), "把“请假”退回 v5.0.0 吗？", "退回 v5.0.0", "先不换"],
      [card({ kind: "activate", service_version: 9 }), "把“请假”换成 v9.0.0 吗？", "换上 v9.0.0", "先不换"],
      [card({ kind: "activate", service_version: 7, running: false }), "用 v7.0.0 重新启动“请假”吗？", "重新启动", "先不换"],
      [card({ kind: "rename", new_name: "请假审批" }), "把“请假”改名为“请假审批”吗？", "改名", "先不改"],
      [card({ kind: "configure", settings: [{ field: "cpus", before: 1, after: 2 }, { field: "env", name: "A", before: null, after: "b" }], restarts: true }), "改“请假”的 2 项配置吗？", "保存并重启", "先不改"],
      [card({ kind: "configure", settings: [{ field: "env", name: "A", before: null, after: "b" }] }), "改“请假”的 1 项配置吗？", "保存", "先不改"],
      [card({ kind: "secret", secret: "DB_PASSWORD", restarts: true }), "“请假”要用密钥 DB_PASSWORD，现在填吗？", "保存并重启", "先不填"],
      [card({ kind: "secret", secret: "DB_PASSWORD", secret_set: true }), "要换掉“请假”的密钥 DB_PASSWORD 吗？", "保存", "先不填"],
      [{ kind: "create", name: "请假", profile: "java-web", profile_version: "17", session: "s1" }, "新建服务“请假”吗？", "新建", "先不建"],
      [{ kind: "create", name: "会话里的", website_id: "ws_1", session: "s1" }, "把这个会话里的“会话里的”留下来吗？", "留下来", "先不留"],
    ] as const;
    for (const [args, title, allow, reject] of rows) {
      expect(askTitle(args)).toBe(title);
      expect(askAnswers(args)).toMatchObject({ allow, reject });
    }
    // Only a restart may be allowed for good, on a button of its own.
    expect(askAnswers(card({ kind: "restart" })).always).toBe("重启，以后不用问");
    expect(askAnswers(card({ kind: "start", running: false })).always).toBeUndefined();
    expect(askTitle({})).toBe("要对“这个服务”做这件事吗？");
    setLocale("en");
    expect(askTitle(card({ kind: "restart" }))).toBe("Restart “请假”?");
    expect(askAnswers(card({ kind: "restart" })).reject).toBe("Not now");
  });

  it("says how the service is now and what doing it means", () => {
    expect(askFacts(card({ kind: "restart" }))).toEqual([{ mark: "now", text: "现在：正在运行 · v7.0.0", tone: "good" }, { mark: "restart", text: "会断几秒，运行数据不动" }]);
    expect(askFacts(card({ kind: "restart", running: false, state: "stopped" })).map(fact => fact.text)).toEqual(["现在：已停止 · v7.0.0", "现在没在运行，会直接启动"]);
    expect(askFacts(card({ kind: "restart", state: "degraded" }))[0]!.tone).toBe("warn");
    expect(askFacts(card({ kind: "stop" })).map(fact => fact.text)[1]).toBe("停了打不开，运行数据留着");
    expect(askFacts(card({ kind: "start", running: false, state: "stopped", current_version: 2 })).map(fact => fact.text)).toEqual(["现在：已停止 · v2.0.0", "用 v2.0.0 启动"]);
    expect(askFacts(card({ kind: "rename", new_name: "x" })).map(fact => fact.text)).toEqual(["地址和数据不变，也不重启", "面板、对话里都换成新名字"]);
    // A new service: its name, language and Agent as rows; the name may be changed on the card.
    expect(askFacts({ kind: "create", name: "请假", profile: "java-web", profile_version: "17", agent_name: "代码讲解", quota: { current: 3, limit: 10 } })).toEqual([]);
    expect(askCreate({ kind: "create", name: "请假", profile: "java-web", profile_version: "17", agent_name: "代码讲解", quota: { current: 3, limit: 10 } }))
      .toEqual({ name: "请假", language: "Java 17 · 从骨架新建", agent: "代码讲解", quota: "你的第 4 个服务，最多 10 个" });
    expect(askFacts({ kind: "create", name: "x", website_id: "ws_1", agent_name: "代码讲解" }).map(fact => fact.text)).toEqual(["现在只在这个会话里", "挂在代码讲解上", "地址和数据都不变"]);
    // A Latin name keeps its spaces among Chinese words.
    expect(askFacts({ kind: "create", name: "x", website_id: "ws_1", agent_name: "Code Helper" })[1]!.text).toBe("挂在 Code Helper 上");
    expect(askCreate({ kind: "create", name: "x", website_id: "ws_1" })).toBeUndefined();
    // Going back: whether that version ran, and what it changes against the one in use.
    const back = card({ kind: "activate", service_version: 5, outcome: "ready", note: "加了导出接口", files: { added: 1, modified: 2, deleted: 0 } });
    expect(askFacts(back)).toEqual([
      { mark: "now", text: "现在：正在运行 · v7.0.0", tone: "good" }, { mark: "pass", text: "v5.0.0 以前正常跑过", tone: "good" }, { mark: "files", text: "和 v7.0.0 比改了 3 个文件" },
    ]);
    expect(askVersionNote(back)).toEqual({ label: "v5.0.0 的说明：", note: "加了导出接口" });
    expect(askNote(back)).toEqual({ text: "不重新构建，用 v5.0.0 当时的构建结果；运行数据不退回。" });
    expect(askRisky(back)).toBe(false);
    const broken = card({ kind: "activate", service_version: 6, outcome: "rolled-back" });
    expect(askRisky(broken)).toBe(true);
    expect(askFacts(broken)[1]).toEqual({ mark: "fail", text: "v6.0.0 上次没启动起来", tone: "bad" });
    expect(askNote(broken)).toEqual({ text: "上次没启动起来，已经退回过一次。", tone: "bad" });
    expect(askAnswers(broken).allowAnyway).toBe("仍然换上");
    // Settings that have the owner asked less are a risk: Enter does not answer yes.
    const swap = card({ kind: "configure", settings: [{ field: "swap_when_tested", before: false, after: true }] });
    expect(askRisky(swap)).toBe(true);
    expect(askNote(swap)).toEqual({ text: "开了以后，Agent 提交的新的一版测试全过就直接换上，不再问你。", tone: "bad" });
    expect(askAnswers(swap).allowAnyway).toBe("仍然打开");
    expect(askNote(card({ kind: "secret", secret: "X", restarts: true }))).toEqual({ text: "改完会重启：断几秒，运行数据不动。" });
  });

  it("lists each setting as it is and as it would be: what is now is not struck out, a default is named after it", () => {
    const rows = askSettingRows(card({ kind: "configure", settings: [
      { field: "env", name: "APP_MODE", before: "demo", after: "live" },
      { field: "env", name: "LOG_LEVEL", before: null, after: "debug" },
      { field: "env", name: "OLD", before: "x", after: null },
      { field: "memory_mib", before: 512, after: 1024, before_default: true },
      { field: "memory_mib", before: 1024, after: 512, after_default: true },
      { field: "cpus", before: 1, after: 0.5 },
      { field: "start_timeout_seconds", before: 60, after: 120 },
      { field: "swap_when_tested", before: false, after: true },
    ] }));
    const plainRow = { beforeDefault: false, afterDefault: false, removed: false };
    expect(rows).toEqual([
      { ...plainRow, label: "环境变量 APP_MODE", before: "demo", after: "live" },
      { ...plainRow, label: "环境变量 LOG_LEVEL", before: "没有", after: "debug" },
      { ...plainRow, label: "环境变量 OLD", before: "x", after: "删掉", removed: true },
      { ...plainRow, label: "内存", before: "512 MB", beforeDefault: true, after: "1 GB" },
      { ...plainRow, label: "内存", before: "1 GB", after: "512 MB", afterDefault: true },
      { ...plainRow, label: "CPU", before: "1 核", after: "0.5 核" },
      { ...plainRow, label: "启动等待", before: "60 秒", after: "120 秒" },
      { ...plainRow, label: "测试全过就自动换上", before: "关", after: "开" },
    ]);
  });

  it("is a card of its own: nothing on it may be remembered, and only a restart is allowed for good, on its own button", () => {
    const restart = summarizeGate(gate(card({ kind: "restart" })), "web-service-request");
    expect(restart).toMatchObject({ icon: "none", title: "重启“请假”吗？", risky: false, body: { kind: "ask", unit: "wu_1", name: "请假" } });
    expect(restart.remember).toBeUndefined();
    expect(restart.rewrite).toBeUndefined();
    expect(restart.offers).toBeUndefined();
    expect(gateMoreItems(restart, false, { rewrite: "改", always: "总是" })).toEqual([]);
    expect(restart.answers?.always).toBe("重启，以后不用问");
    expect(summarizeGate(gate(card({ kind: "stop" })), "x").answers?.always).toBeUndefined();
    const secret = summarizeGate(gate(card({ kind: "secret", secret: "DB_PASSWORD", restarts: true })), "x");
    expect(secret.body).toMatchObject({ kind: "ask", secret: { unit: "wu_1", name: "DB_PASSWORD", set: false }, note: { text: "改完会重启：断几秒，运行数据不动。" } });
    expect(summarizeGate(gate({ kind: "create", name: "请假", profile: "java-web", profile_version: "17", agent_name: "代码讲解" }), "x").body).toMatchObject({ kind: "ask", create: { name: "请假", language: "Java 17 · 从骨架新建", agent: "代码讲解" } });
    // The step it stands on is named by what it asks for.
    expect(resolveToolIdentity(WEB_SERVICE_REQUEST, card({ kind: "configure" }))).toMatchObject({ name: "改配置", target: "请假", glyph: "change" });
    expect(askNotice(WEB_SERVICE_REQUEST, card({ kind: "restart" }))).toBe("等你确认：重启“请假”吗？");
    expect(askNotice("bash", card({ kind: "restart" }))).toBeUndefined();
    // The line under the composer names the card's own keys.
    expect(askHint(card({ kind: "restart" }), 1)).toBe("有一条确认在等你 · Enter 重启 · Esc 先不重启 · Shift+Tab 到卡片上看细节");
    expect(askHint(card({ kind: "secret", secret: "X" }), 2)).toBe("有 2 条确认在等你 · Enter 去填写 · Esc 先不填");
    expect(askHint(card({ kind: "activate", service_version: 6, outcome: "failed" }), 1)).toBe("有一条确认在等你 · Enter 或 Esc 先不换 · Shift+Tab 到卡片上看细节");
  });

  it("stands on the call that asked for it, or on a row of its own", () => {
    const call = (id: string, args: Record<string, unknown>, more: Partial<TimelineCall> = {}): TimelineCall => ({ callId: id, name: "web_service", args, running: true, orphaned: false, ...more });
    const calls = [
      call("c1", { action: "restart", service_id: "wu_2" }),
      call("c2", { action: "restart", service_id: "wu_1" }),
      call("c3", { action: "stop", service_id: "wu_1" }, { result: { call_id: "c3", text: "{}", is_error: false } }),
    ];
    const restart = gate(card({ kind: "restart" }));
    expect(adoptAskGate(calls, restart)).toBe(true);
    expect(calls[1]!.gate).toBe(restart);
    expect(calls[0]!.gate).toBeUndefined();
    // A stop whose only call is over: the card makes its own row.
    const stop = gate(card({ kind: "stop" }));
    expect(adoptAskGate(calls, stop)).toBe(false);
    expect(askCall(stop)).toMatchObject({ callId: "ask:g1", name: "web_service", args: { action: "stop", service_id: "wu_1" }, running: true, gate: stop, service: { id: "wu_1", name: "请假" } });
    // A new service has no ID yet: the one create under way takes it.
    const created = [call("c4", { action: "create", display_name: "请假" })];
    expect(adoptAskGate(created, gate({ kind: "create", name: "请假", session: "s1" }))).toBe(true);
  });

  it("stores a secret's value through the owner's route before the card is answered, and only then", async () => {
    const save = vi.fn(async () => ({}));
    expect(await storeAskedSecret({ unit: "wu_1", name: "DB_PASSWORD" }, "", save)).toBe("empty");
    expect(save).not.toHaveBeenCalled();
    expect(await storeAskedSecret({ unit: "wu_1", name: "DB_PASSWORD" }, "s3cr3t", save)).toBe("stored");
    expect(save).toHaveBeenCalledWith("wu_1", "DB_PASSWORD", "s3cr3t");
    const refused = new Error("too long");
    expect(await storeAskedSecret({ unit: "wu_1", name: "DB_PASSWORD" }, "x", async () => { throw refused; })).toEqual({ failed: refused });
  });

  it("draws each kind: the facts, the settings, the secret's box, a new service's name", async () => {
    const restart = await render(card({ kind: "restart", message: "连接池卡住了" }));
    expect(restart).toMatch(/data-gate-kind="ask"/);
    expect(plain(restart)).toContain("重启“请假”吗？");
    expect(plain(restart)).toContain("连接池卡住了");
    expect(plain(restart)).toContain("现在：正在运行 · v7.0.0");
    expect(plain(restart)).toMatch(/先不重启 Esc 重启，以后不用问 重启 ↵/);
    expect(restart).toContain("data-ask-reason");
    expect(restart).toContain('data-testid="ask-restart-always"');
    expect(restart).not.toContain("data-gate-more");

    const configure = await render(card({ kind: "configure", restarts: true, settings: [{ field: "memory_mib", before: 512, after: 1024, before_default: true }, { field: "env", name: "OLD", before: "x", after: null }] }));
    expect(configure).toContain('data-testid="ask-settings"');
    expect(configure).toContain('role="table"');
    expect(plain(configure)).toMatch(/配置 现在 改成 内存 512 MB ?（默认） 1 GB 环境变量 OLD x 删掉/);
    expect(configure).toMatch(/class="(removed gate-after|gate-after removed)"[^>]*>删掉/);
    expect(plain(configure)).toContain("改完会重启：断几秒，运行数据不动。");
    expect(plain(configure)).toContain("保存并重启");
    expect(configure).not.toContain("<s>");

    const secret = await render(card({ kind: "secret", secret: "DB_PASSWORD", running: false }));
    expect(secret).toMatch(/<input[^>]*type="password"[^>]*autocomplete="new-password"|<input[^>]*autocomplete="new-password"[^>]*type="password"/);
    expect(secret).toContain('data-testid="ask-secret"');
    expect(secret).toContain('data-testid="ask-secret-show"');
    expect(secret).toContain('aria-pressed="false"');
    expect(plain(secret)).toContain("DB_PASSWORD");
    expect(plain(secret)).toContain("值只存进这个服务的密钥");
    expect(plain(secret)).toContain("先不填");
    expect(secret).not.toMatch(/<input[^>]*type="password"[^>]*value=/);
    const replace = await render(card({ kind: "secret", secret: "DB_PASSWORD", secret_set: true, secret_updated_at: "2026-11-20T08:00:00Z" }));
    expect(plain(replace)).toMatch(/已保存 · 11月20日|已保存 · 11 月 20 日/);
    expect(plain(replace)).toContain("填了会换掉它");
    expect(plain(replace)).toContain("新的值");

    const create = await render({ kind: "create", name: "请假", profile: "java-web", profile_version: "17", agent_name: "代码讲解", quota: { current: 3, limit: 10 }, session: "s1" });
    expect(create).toContain('data-testid="ask-name"');
    expect(create).toMatch(/<input[^>]*data-testid="ask-name"|data-testid="ask-name"[^>]*/);
    expect(plain(create)).toMatch(/名字 语言 Java 17 · 从骨架新建 挂在 代码讲解 · 你的第 4 个服务，最多 10 个/);

    const back = await render(card({ kind: "activate", service_version: 6, outcome: "failed", files: { added: 0, modified: 1, deleted: 0 }, changes: [{ path: "app.py", status: "modified" }] }));
    expect(back).toContain("data-swap-changes");
    // A version that did not start the last time: Enter does not put it into use.
    expect(back).toMatch(/data-gate-primary[^>]*data-gate-answer="reject"|data-gate-answer="reject"[^>]*data-gate-primary/);
    expect(plain(back)).toContain("仍然换上");
    expect(plain(back)).toContain("上次没启动起来，已经退回过一次。");
  });

  it("says on the step that asked how it went, in the table's words", () => {
    const step = (args: Record<string, unknown>, reply?: Record<string, unknown>, more: Partial<TimelineCall> = {}): TimelineCall => ({
      callId: "c1", name: "web_service", args, running: !reply, orphaned: false,
      ...(reply ? { result: { call_id: "c1", text: JSON.stringify(reply), is_error: false, details: reply } } : {}), ...more,
    });
    const restart = { action: "restart", service_id: "wu_1" };
    expect(asksOwner(restart)).toBe(true);
    expect(asksOwner({ action: "restart", service_id: "ws_1" })).toBe(false);
    expect(asksOwner({ action: "configure", service_id: "wu_1" })).toBe(true);
    expect(askStepOutcome(step(restart, undefined, { gate: gate(card({ kind: "restart" })) }))).toEqual({ text: "等你确认", tone: "wait" });
    expect(askStepOutcome(step(restart, { request: "restart", answer: "accepted", state: "starting" }))).toEqual({ text: "已重启" });
    expect(askStepOutcome(step(restart, { request: "restart", answer: "allowed" }))).toEqual({ text: "你允许过，没有问" });
    expect(askStepOutcome(step(restart, { request: "restart", answer: "declined", reason: "晚上再说" }))).toEqual({ text: "没有重启", tone: "wait" });
    expect(askStepOutcome(step(restart, { request: "restart", answer: "undecided" }))).toEqual({ text: "没有回答，按没同意处理", tone: "wait" });
    expect(askStepOutcome(step(restart, { request: "restart", answer: "accepted", reason: "it was accepted, but could not be done: RUNNER_UNAVAILABLE" }))).toEqual({ text: "同意了，但没重启成", tone: "bad" });
    expect(askStepOutcome(step({ action: "stop", service_id: "wu_1" }, { request: "stop", answer: "accepted" }))).toEqual({ text: "已停止" });
    expect(askStepOutcome(step({ action: "activate", service_id: "wu_1", service_version: 5 }, { request: "activate", answer: "accepted", service_version: 5 }, { gate: gate(card({ kind: "activate", service_version: 5 })) }))).toEqual({ text: "已退回 v5.0.0" });
    expect(askStepOutcome(step({ action: "activate", service_id: "wu_1", service_version: 9 }, { request: "activate", answer: "accepted", service_version: 9 }))).toEqual({ text: "已换上 v9.0.0" });
    expect(askStepOutcome(step({ action: "rename", service_id: "wu_1", display_name: "请假审批" }, { request: "rename", answer: "accepted" }))).toEqual({ text: "已改名为“请假审批”" });
    expect(askStepOutcome(step({ action: "configure", service_id: "wu_1", settings: { env: { A: "1", B: "2" }, resources: { memory_mib: 1024 } } }, { request: "configure", answer: "accepted", restarted: true }))).toEqual({ text: "已改 3 项配置，服务已重启" });
    expect(askStepOutcome(step({ action: "secret", service_id: "wu_1", secret: "X" }, { request: "secret", answer: "accepted", secret: "X", filled: true, restarted: true }))).toEqual({ text: "已填上密钥 X" });
    expect(askStepOutcome(step({ action: "secret", service_id: "wu_1", secret: "X" }, { request: "secret", answer: "accepted", secret: "X", filled: false }))).toEqual({ text: "没有填密钥", tone: "wait" });
    expect(askStepOutcome(step({ action: "create", service_id: "ws_1" }, { request: "create", answer: "accepted" }))).toEqual({ text: "已留下" });
    expect(askStepOutcome(step({ action: "start", service_id: "wu_1" }, { request: "start", answer: "unneeded", reason: "it is running already" }))).toEqual({ text: "已经在运行了，没有再启动" });
    // Nobody could be asked: it waits as a request, and its line follows.
    const kept = step(restart, { request: "restart", answer: "pending", request_id: "wa_1", reason: "nobody to ask now: it waits for the owner, who was told" });
    expect(askStepOutcome(kept)).toEqual({ text: "没人在场，已存成申请", tone: "accent", kept: "wa_1" });
    expect(askKept(kept)).toBe(true);
    expect(askStepOutcome(step({ action: "activate", service_id: "wu_1", service_version: 5 }, { request: "activate", answer: "pending", request_id: "wr_1" }))).toMatchObject({ text: "v5.0.0，已存成申请", tone: "accent" });
    expect(askKept(step(restart, { request: "restart", answer: "accepted" }))).toBe(false);
    // Could not be asked at all: what stood in the way.
    const refused = (error: Record<string, unknown>): TimelineCall => ({ callId: "c1", name: "web_service", args: { action: "create", display_name: "x" }, running: false, orphaned: false, result: { call_id: "c1", text: "", is_error: true, details: { error } as never } });
    expect(askStepOutcome(refused({ code: "QUOTA_EXCEEDED", message: "", details: { scope: "services", current: 10, limit: 10 } }))).toEqual({ text: "没提成：到上限了（10 / 10）", tone: "bad" });
    expect(askStepOutcome(refused({ code: "PERMISSION_DENIED", message: "", details: { role: "editor" } }))).toEqual({ text: "没提成：只有服务的主人能定", tone: "bad" });
    expect(askStepOutcome(step({ action: "status", service_id: "wu_1" }, { state: "ready" }))).toBeUndefined();
    expect(askRowVerb("configure")).toEqual({ verb: "改配置", doing: "正在改配置" });
    expect(askRowVerb("restart")).toBeUndefined();
    // The rows of the conversation say it so: the request's own verb, and how the owner answered.
    expect(webServiceIdentity({ action: "configure", service_id: "wu_1" }, "请假")).toMatchObject({ glyph: "change", verb: "改配置", target: "请假" });
    expect(webServiceIdentity({ action: "create", display_name: "请假" })).toMatchObject({ glyph: "service", verb: "新建", target: "请假" });
    expect(webServiceIdentity({ action: "restart", service_id: "wu_1" }, "请假").verb).toBe("重新启动");
    expect(webServiceOutcome(step(restart, { request: "restart", answer: "accepted" }))).toEqual({ text: "已重启" });
    expect(webServiceOutcome(step(restart, undefined, { gate: gate(card({ kind: "restart" })) }), "等张三确认")).toEqual({ text: "等张三确认", tone: "wait" });
  });

  it("says what a kept request came to since: later, or of no use any more", () => {
    const when = () => "11 月 27 日 09:10";
    expect(askLater({ kind: "restart", state: "pending" }, when)).toBeUndefined();
    expect(askLater({ kind: "restart", state: "accepted", decided_at: "x" }, when)).toEqual({ text: "后来重启了 · 11 月 27 日 09:10", tone: "good" });
    expect(askLater({ kind: "activate", state: "accepted", decided_at: "x", service_version: 8 }, when)).toEqual({ text: "后来换上了 v8.0.0 · 11 月 27 日 09:10", tone: "good" });
    expect(askLater({ kind: "stop", state: "declined", decided_at: "x" }, when)).toEqual({ text: "后来决定先不做 · 11 月 27 日 09:10", tone: "plain" });
    expect(askLater({ kind: "restart", state: "stale", reason: "recovered" }, when)).toEqual({ text: "不用再定了：服务已经自己恢复了", tone: "plain" });
    expect(askLater({ kind: "activate", state: "superseded" }, when)?.text).toBe("不用再定了：有了更新的一版");
    expect(staleReason("filled")).toBe("密钥已经填过了");
    expect(staleReason("nonsense")).toBe("不用再定了");
  });

  it("tells the owner of what waits for them", () => {
    const notice = serviceNotice({ id: "request-wr_1", unit_id: "wu_1", name: "请假", agent: "a1", kind: "proposed", version: 8, at: "2026-11-27T10:00:00Z" }, "approval" as never);
    expect(notice).toMatchObject({ key: "service:request-wr_1", what: "有新的一版等你确认" });
    expect(notice!.body).toContain("v8.0.0");
    const asked = serviceNotice({ id: "ask-wa_1", unit_id: "wu_1", name: "请假", agent: "a1", kind: "asked", ask: "restart", at: "2026-11-27T10:00:00Z" }, "approval" as never);
    expect(asked).toMatchObject({ key: "service:ask-wa_1", what: "等你确认" });
    expect(asked!.title).toContain("请假");
    expect(asked!.body).toContain("申请重启");
  });

  it("asks for a backup put back, the service deleted and a secret's value taken away in their own words, and Enter does not delete", async () => {
    const restore = card({ kind: "restore", restarts: true, backup: { backup_id: "bk_1", created_at: "2026-11-30T09:20:00Z", bytes: 2048, files: 3, kind: "made" } });
    expect(askTitle(restore)).toMatch(/^把“请假”的数据恢复到 .+ 的备份吗？$/);
    expect(askFacts(restore).map(f => f.text)).toEqual(["现在：正在运行 · v7.0.0", expect.stringMatching(/^备份：.+ · 2 KB$/), "现在的数据会先另存一份备份，需要时还能换回来"]);
    expect(askNote(restore)).toEqual({ text: "运行中的服务会先停下，换上备份的数据再启动。" });
    expect(askAnswers(restore)).toMatchObject({ allow: "恢复数据", allowAnyway: "仍然恢复", reject: "先不恢复" });
    expect(askRisky(restore)).toBe(true);
    const removal = card({ kind: "delete", gone: { versions: 4, backups: 2, data: true } });
    expect(askTitle(removal)).toBe("删除服务“请假”吗？");
    expect(askFacts(removal)[1]).toEqual({ mark: "fail", text: "4 个版本、2 个备份和运行数据都会删掉", tone: "bad" });
    expect(askNote(removal)).toEqual({ text: "删掉以后不能撤回，地址也会失效。", tone: "bad" });
    expect(askAnswers(removal)).toMatchObject({ allowAnyway: "仍然删除", reject: "先不删" });
    expect(askRisky(removal)).toBe(true);
    expect(askHint(removal, 1)).toContain("Enter 或 Esc 先不删");
    const unset = card({ kind: "unset_secret", secret: "API_TOKEN", secret_set: true, secret_updated_at: "2026-11-29T01:00:00Z", restarts: true });
    expect(askTitle(unset)).toBe("删掉“请假”的密钥 API_TOKEN 吗？");
    expect(askAnswers(unset)).toMatchObject({ allow: "删掉并重启", reject: "先不删" });
    expect(askRisky(unset)).toBe(false);
    expect(plain(await render(removal))).toContain("4 个版本、2 个备份和运行数据都会删掉");
    // The step that asked, and how it went.
    const call = (action: string, details: Record<string, unknown>, extra: Record<string, unknown> = {}): TimelineCall =>
      ({ name: "web_service", args: { action, service_id: "wu_1", ...extra }, result: { is_error: false, details } }) as unknown as TimelineCall;
    expect(asksOwner({ action: "delete", service_id: "wu_1" })).toBe(true);
    expect(askRowVerb("restore")).toEqual({ verb: "恢复数据", doing: "正在恢复数据" });
    expect(askStepOutcome(call("restore", { answer: "accepted", restore: { backup_id: "bk_1", state: "running" } }))).toEqual({ text: "已开始恢复数据" });
    expect(askStepOutcome(call("delete", { answer: "declined" }))).toEqual({ text: "没有删除", tone: "wait" });
    expect(askStepOutcome(call("unset_secret", { answer: "accepted", secret: "API_TOKEN" }))).toEqual({ text: "已删掉密钥 API_TOKEN" });
    expect(askStepOutcome(call("unset_secret", { answer: "unneeded" }))).toEqual({ text: "这个密钥本来就没有值" });
    // The steps that ask nobody are named too.
    expect(webServiceIdentity({ action: "backups", service_id: "wu_1" }, "请假")).toMatchObject({ verb: "查看备份", target: "请假" });
    expect(webServiceIdentity({ action: "export", service_id: "wu_1" }, "请假")).toMatchObject({ verb: "导出服务包", target: "请假" });
    expect(webServiceIdentity({ action: "requests" })).toMatchObject({ verb: "查看申请" });
    expect(webServiceIdentity({ action: "versions", service_id: "wu_1" }, "请假")).toMatchObject({ verb: "查看版本", target: "请假" });
    expect(webServiceIdentity({ action: "diff", service_id: "wu_1" }, "请假")).toMatchObject({ verb: "对比版本", target: "请假" });
    setLocale("en");
    expect(askTitle(removal)).toBe("Delete the service “请假”?");
    setLocale("zh-CN");
  });
});
