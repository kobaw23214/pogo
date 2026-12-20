import { afterEach, describe, expect, it, vi } from "vitest";
import { computed, createSSRApp, h, provide, ref } from "vue";
import { renderToString } from "vue/server-renderer";
import type { PendingGate, ToolName } from "@/api/types";
import { approvalUiKey, type ApprovalUiState } from "@/agent/approvalState";
import { ROOM_GATE_POLICY } from "@/agent/roomGate";
import { forgetGateDecisions, gateDecision, recordGateAllowed } from "@/agent/gateDecisions";
import { i18n, setLocale } from "@/i18n";
import ApprovalBar from "./ApprovalBar.vue";
import { gateMoreItems } from "@/agent/gateMore";
import { summarizeGate } from "@/agent/gateSummary";
import GateCard from "./GateCard.vue";
import { tidy } from "./base/testing";

setLocale("zh-CN");
const baseGate: PendingGate = { gate_id: "g1", call_id: "c1", tool: "bash", args: { command: "echo <hello>" }, deadline: 61000 };
function uiState(gates: PendingGate[], extra: Partial<ApprovalUiState> = {}): ApprovalUiState {
  return { pending: ref({}), errors: ref({}), activeGateIds: computed(() => new Set(gates.map(g => g.gate_id))), serverOffset: ref(0), canDecide: true, sessionId: ref("session-a"), ...extra };
}
function renderGate(gate: PendingGate, state?: ApprovalUiState, props: Record<string, unknown> = {}) {
  return renderToString(createSSRApp({ setup() {
    if (state) provide(approvalUiKey, state);
    return () => h(GateCard, { gate, live: false, ...props });
  } }).use(i18n));
}
function renderBar(gates: PendingGate[], props: Record<string, unknown> = {}) {
  return renderToString(createSSRApp({ setup() {
    provide(approvalUiKey, uiState(gates));
    return () => h(ApprovalBar, { gates, ...props });
  } }).use(i18n));
}
afterEach(() => vi.restoreAllMocks());

describe("the confirmation card", () => {
  it("asks a question, shows the command itself and counts down on the server's clock", async () => {
    vi.spyOn(Date, "now").mockReturnValue(121000);
    const html = await renderGate(baseGate, uiState([baseGate], { serverOffset: ref(-120000) }));
    expect(html).toContain("要运行这条命令吗？");
    expect(html).toContain("echo &lt;hello&gt;");
    expect(html).toContain("1:00 后按拒绝处理");
    expect(html).not.toContain("gate expired");
    // Where it runs, from the workspace: its root, never its folder's own name.
    expect(html).not.toContain("目录下运行");
    expect(await renderGate(baseGate, uiState([baseGate], { serverOffset: ref(-120000) }), { cwd: "/srv/projects/workspace" })).toContain("在工作区根目录下运行");
    // No arguments as JSON, no tool name as a heading.
    expect(html).not.toContain("&quot;command&quot;");
    expect(html).not.toMatch(/\{\s*&quot;/);
  });

  it("has two answers on the right — refuse, allow — with the keys on them, and 更多 at the left", async () => {
    vi.spyOn(Date, "now").mockReturnValue(1000);
    // The buttons are the base button; tidy drops the markers a slot leaves in server-rendered markup.
    const html = tidy(await renderGate(baseGate, uiState([baseGate])));
    const order = ["data-gate-more", 'data-gate-answer="reject"', 'data-gate-answer="allow"'].map(part => html.indexOf(part));
    expect(order.every(at => at >= 0)).toBe(true);
    expect([...order].sort((a, b) => a - b)).toEqual(order);
    expect(html).toMatch(/拒绝<kbd[^>]*>Esc<\/kbd>/);
    // 改一下再运行 and 本会话不再问 are rows of 更多 now, not buttons beside 允许.
    expect(html).not.toContain('data-gate-answer="remember"');
    expect(html).not.toContain("本会话不再问这条命令");
    expect(html).toContain(">更多<");
    expect(html).toMatch(/data-gate-primary[^>]*data-gate-answer="allow"[^>]*>允许<kbd[^>]*>↵<\/kbd>/);
    expect(html).not.toContain('type="checkbox"');
  });

  it("turns a risky command around: Enter refuses, and nothing can be remembered", async () => {
    vi.spyOn(Date, "now").mockReturnValue(1000);
    const gate = { ...baseGate, args: { command: "rm -rf build/ && make dist" }, danger: ["rm -rf"] };
    const html = tidy(await renderGate(gate, uiState([gate])));
    expect(html).toContain("这条命令有风险，确定要运行吗？");
    expect(html).toMatch(/<mark class="gate-risk"[^>]*>rm -rf<\/mark>/);
    expect(html).toContain(" build/ &amp;&amp; make dist");
    expect(html).toContain("包含 rm -rf，可能造成无法恢复的改动");
    expect(html).toMatch(/data-gate-primary[^>]*data-gate-answer="reject"[^>]*>拒绝<kbd[^>]*>↵<\/kbd>/);
    expect(html).toContain("仍然运行</button>");
    expect(html).not.toContain('data-gate-answer="remember"');
    expect(html).not.toContain("本会话不再问");
    expect(html).toContain('class="gate risky"');
  });

  it("shows a file change as the change, with its size in the heading", async () => {
    vi.spyOn(Date, "now").mockReturnValue(1000);
    const gate: PendingGate = { ...baseGate, tool: "write", args: { path: "docs/report.md", content: "# 工作区评估记录\n\n- 目录结构清晰\n" } };
    const html = await renderGate(gate, uiState([gate]));
    expect(html).toContain("要写入 report.md 吗？");
    expect(html).toContain("+3 行");
    expect(html.match(/class="(?:add gate-diff-line|gate-diff-line add)"/g)).toHaveLength(3);
    expect(html).toContain("# 工作区评估记录");
    expect(html).toContain("docs/report.md");
    // Its one choice to remember is the only row under 更多: a file is not rewritten from a card.
    expect(html).toContain("data-gate-more");
    expect(gateMoreItems(summarizeGate(gate, "write"), false, { rewrite: "改一下再运行", always: "以后都允许" }).map(item => item.label)).toEqual(["本会话不再问改文件"]);
    expect(html).not.toContain("改一下");
  });

  it("lists the arguments of any other tool as labelled lines, never as JSON", async () => {
    vi.spyOn(Date, "now").mockReturnValue(1000);
    const gate: PendingGate = { ...baseGate, tool: "web_service" as ToolName, args: { action: "start", name: "demo", project_root: "site", profile: "node-web", start_argv: ["npm", "start"] } };
    const html = await renderGate(gate, uiState([gate]));
    expect(html).toContain("要启动网站服务吗？");
    expect(html).toContain("<dt");
    expect(html).toContain(">名称</dt>");
    expect(html).toContain(">demo</dd>");
    expect(html).not.toContain("&quot;");
    expect(html).not.toMatch(/[{}]/);
  });

  it("stays answerable while frozen for an edit, past its original deadline", async () => {
    vi.spyOn(Date, "now").mockReturnValue(121000);
    const gate = { ...baseGate, frozen: true, remaining_ms: 25000 };
    const html = await renderGate(gate, uiState([gate]));
    expect(html).toContain("修改时计时已暂停");
    expect(html).toContain('data-gate-answer="allow"');
    expect(html).not.toContain("这次确认已经失效");
  });

  it("disables every answer while one is being submitted, and shows a failure so it can be retried", async () => {
    vi.spyOn(Date, "now").mockReturnValue(1000);
    const state = uiState([baseGate], { pending: ref({ g1: true }) });
    const submitting = await renderGate(baseGate, state);
    // 更多, 拒绝, 允许: every one of them.
    expect(submitting.match(/<button[^>]*disabled/g)).toHaveLength(3);
    state.pending.value = { g1: false };
    state.errors.value = { g1: "网络暂时不可用，可重试" };
    const retry = await renderGate(baseGate, state);
    expect(retry).not.toMatch(/<button[^>]*disabled/);
    expect(retry).toContain('role="alert"');
    expect(retry).toContain("网络暂时不可用，可重试");
  });

  it("leaves no answer on a card that can no longer be answered here", async () => {
    vi.spyOn(Date, "now").mockReturnValue(1000);
    for (const state of [uiState([]), uiState([baseGate], { canDecide: false })]) {
      const html = await renderGate(baseGate, state);
      expect(html).toContain("这次确认已经失效");
      expect(html).toContain("超时没有确认会按拒绝处理");
      expect(html).not.toContain("data-gate-answer");
      expect(html).not.toContain("后按拒绝处理");
    }
  });

  it("offers nothing to remember for a subagent's call or in a group conversation", async () => {
    vi.spyOn(Date, "now").mockReturnValue(1000);
    const child = { ...baseGate, origin: "sub-1" };
    expect(await renderGate(child, uiState([child]))).not.toContain('data-gate-answer="remember"');
    expect(await renderGate(baseGate, uiState([baseGate]), { noRemember: true })).not.toContain('data-gate-answer="remember"');
  });

  it("shows those who do not decide who does, and no buttons", async () => {
    vi.spyOn(Date, "now").mockReturnValue(1000);
    const html = await renderToString(createSSRApp({ setup() {
      provide(approvalUiKey, uiState([baseGate]));
      provide(ROOM_GATE_POLICY, computed(() => ({ waitingFor: "等待 admin 决定", noRemember: true })));
      return () => h(GateCard, { gate: baseGate, live: true });
    } }).use(i18n));
    expect(html).toContain("等待 admin 决定");
    expect(html).toContain("echo &lt;hello&gt;");
    expect(html).not.toContain("data-gate-answer");
  });
});

describe("the bar above the composer", () => {
  it("is just the card when one question from this conversation is waiting", async () => {
    vi.spyOn(Date, "now").mockReturnValue(1000);
    const html = await renderBar([baseGate]);
    expect(html).toContain('data-testid="approval-bar"');
    expect(html).toContain('aria-label="等你确认"');
    expect(html).not.toContain("approval-meta");
    expect(html.match(/data-gate-id=/g)).toHaveLength(1);
  });

  it("takes several one at a time, says who asked, and pages between them", async () => {
    vi.spyOn(Date, "now").mockReturnValue(1000);
    const gates: PendingGate[] = [
      { ...baseGate, call_id: "", tool: "browser-arm" as ToolName, args: { url: "https://example.test/path" }, origin: "child" },
      { ...baseGate, gate_id: "g2", tool: "office_write" as ToolName, args: { path: "report.xlsx" } },
    ];
    const html = await renderBar(gates);
    expect(html).toContain("1 / 2");
    expect(html).toContain('aria-label="第 1 个，共 2 个"');
    expect(html).toContain("来自子 Agent · child");
    expect(html).toContain("https://example.test/path");
    expect(html.match(/data-gate-id=/g)).toHaveLength(1);
    expect(html).not.toContain("&quot;url&quot;");
    expect(html).not.toContain('data-gate-answer="remember"');
  });

  it("tells the members who do not decide that someone else will", async () => {
    vi.spyOn(Date, "now").mockReturnValue(1000);
    const html = await renderBar([baseGate], { waitingFor: "等待 admin 决定" });
    expect(html).toContain("等其他成员确认");
    expect(html).toContain("等待 admin 决定");
    expect(html).not.toContain("data-gate-answer");
  });
});

describe("what the person answered", () => {
  it("is remembered per session and call, and forgotten with the session", () => {
    expect(gateDecision("s1", "c1")).toBeUndefined();
    recordGateAllowed("s1", "c1");
    recordGateAllowed(null, "c9");
    recordGateAllowed("s1", "");
    expect(gateDecision("s1", "c1")).toBe("allowed");
    // The same call id in another session is another call.
    expect(gateDecision("s2", "c1")).toBeUndefined();
    expect(gateDecision(null, "c9")).toBeUndefined();
    forgetGateDecisions("s1");
    expect(gateDecision("s1", "c1")).toBeUndefined();
  });
});
