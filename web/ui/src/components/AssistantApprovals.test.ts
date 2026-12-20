import { describe, expect, it, vi } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import type { AssistantWorkItem } from "@/api/platform";
import type { PendingGate, PendingUserInput, SessionInfo } from "@/api/types";
const source = vi.hoisted(() => ({ items: [] as AssistantWorkItem[], archived: [] as AssistantWorkItem[], pending: false }));
vi.mock("@/agent/assistantStatus", async () => {
  const { ref } = await import("vue");
  return { useAssistantStatus: () => ({
    router: ref("router-1"), items: ref(source.items), history: ref([...source.items, ...source.archived]), historyPending: ref(source.pending),
    loading: ref(false), failed: ref(false), refresh: async () => {}, setRouter: () => {}, wantArchive: () => {}, fetchArchived: async () => {},
  }) };
});
import { i18n, setLocale } from "@/i18n";
import AssistantApprovals from "./AssistantApprovals.vue";

setLocale("zh-CN");
const gate: PendingGate = { gate_id: "g1", call_id: "c1", tool: "bash", args: { command: "echo <approved>" }, deadline: Date.now() + 600000 };
const question: PendingUserInput = { request_id: "q1", call_id: "c2", revision: 1, deadline: Date.now() + 600000, questions: [
  { id: "format", header: "格式", question: "用 Markdown 还是纯文本？", multi_select: false, options: [{ label: "Markdown", description: "带标题" }, { label: "纯文本", description: "不带格式" }] },
] };
const item = (id: string, extra: Partial<AssistantWorkItem>): AssistantWorkItem =>
  ({ id, title: `整理 ${id} 的周报`, state: "waiting_human", worker_session_id: `worker-${id}`, pending_gates: 1, created_at: "", updated_at: "", ...extra });
function render(items: AssistantWorkItem[], currentSession: string | null = "router-1", sessions?: SessionInfo[]) {
  source.items = items;
  return renderToString(createSSRApp({ render: () => h(AssistantApprovals, { agentId: "agent-1", enabled: true, currentSession, sessions }) }).use(i18n));
}

describe("assistant approvals view", () => {
  it("shows a session's approval as a live card named after the session", async () => {
    const html = await render([item("w1", { gates: [gate] })]);
    expect(html).toContain('data-testid="assistant-approvals"');
    expect(html).toContain('data-work-id="w1"');
    // One more line than the conversation's own card: which session asks.
    expect(html).toMatch(/<span class="aw-from"[^>]*>来自会话<\/span><span class="aw-title"[^>]*>整理 w1 的周报<\/span>/);
    expect(html).not.toContain("等你处理");
    expect(html).not.toContain("工作项");
    expect(html).toContain("整理 w1 的周报");
    // The session's own title wins over the task's once the list has it.
    expect(await render([item("w1", { gates: [gate] })], "router-1", [{ path: "/w1", id: "worker-w1", title: "周报会话", messages: 1 }])).toContain(">周报会话<");
    expect(html).toContain('data-testid="approval-bar"');
    expect(html).toContain("echo &lt;approved&gt;");
    expect(html).toContain('data-gate-answer="allow"');
    expect(html).toContain("要运行这条命令吗？");
    expect(html).not.toContain('class="gate expired');
    expect(html).toMatch(/data-testid="assistant-approvals-open"[^>]*>打开这个会话</);
    expect(html).not.toContain("aw-pager");
  });

  it("pages between waiting sessions and shows a question with its own bar", async () => {
    const html = await render([item("w2", { questions: [question] }), item("w1", { gates: [gate] })]);
    expect(html).toContain('data-work-id="w2"');
    expect(html).toContain('data-testid="user-input-bar"');
    expect(html).toContain("用 Markdown 还是纯文本？");
    expect(html).not.toContain('data-testid="approval-bar"');
    // Several sessions wait: the pager at the right of the source line.
    expect(html).toMatch(/class="aw-position"[^>]*>1 \/ 2</);
    expect(html).toContain('aria-label="上一个"');
    expect(html).toContain('aria-label="下一个"');
  });

  it("renders nothing outside the assistant conversation or when nothing waits", async () => {
    expect(await render([item("w1", { gates: [gate] })], "some-other-session")).toBe("<!---->");
    expect(await render([item("w1", { state: "running", pending_gates: 0 })])).toBe("<!---->");
  });
});
