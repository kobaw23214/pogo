import { beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, h } from "vue";
import { agentWorkflowNavigationKey } from "@/agent/agentWorkflowNavigation";
import { renderToString } from "vue/server-renderer";
import type { AssistantWorkItem } from "@/api/platform";
import type { SessionInfo } from "@/api/types";
import type { RowStatus } from "@/agent/sessionGroups";
import type { Exchange } from "@/agent/exchanges";
const source = vi.hoisted(() => ({ items: [] as AssistantWorkItem[], archived: [] as AssistantWorkItem[], pending: false, loading: false, failed: false }));
vi.mock("@/agent/assistantStatus", async () => {
  const { ref } = await import("vue");
  return { useAssistantStatus: () => ({
    router: ref("router-1"), items: ref(source.items), history: ref([...source.items, ...source.archived]), historyPending: ref(source.pending),
    loading: ref(source.loading), failed: ref(source.failed), refresh: async () => {}, setRouter: () => {}, wantArchive: () => {}, fetchArchived: async () => {},
  }) };
});
import { i18n, setLocale } from "@/i18n";
import AssistantModeSwitch from "./AssistantModeSwitch.vue";
import AssistantWorkbench from "./AssistantWorkbench.vue";
import AssistantWorkCards from "./AssistantWorkCards.vue";
import AssistantReplies from "./AssistantReplies.vue";
import AssistantDelegatedMessage from "./AssistantDelegatedMessage.vue";
import AssistantDriverBar from "./AssistantDriverBar.vue";
import AssistantWelcome from "./AssistantWelcome.vue";
import AssistantBridgeCard from "./AssistantBridgeCard.vue";
import AssistantPreferences from "./AssistantPreferences.vue";
import SteeringMessage from "../SteeringMessage.vue";
import { delegatedMessage } from "@/agent/assistantDelegated";
import { resetCards } from "./workCards";
import { filterChoice } from "./peekFocus";

setLocale("zh-CN");
// The cards on screen are listed for the replies (workCards.ts): each test
// starts from a conversation with none, and from a status that loaded.
beforeEach(() => { resetCards(); filterChoice.clear(); source.loading = false; source.failed = false; });
const item = (id: string, state: AssistantWorkItem["state"], extra: Partial<AssistantWorkItem> = {}): AssistantWorkItem =>
  ({ id, title: `标题 ${id}`, state, worker_session_id: `worker-${id}`, pending_gates: 0, created_at: "", updated_at: "", ...extra });
function render(component: object, props: Record<string, unknown>, items: AssistantWorkItem[] = [], archived: AssistantWorkItem[] = [], pending = false) {
  source.items = items;
  source.archived = archived;
  source.pending = pending;
  return renderToString(createSSRApp({ render: () => h(component, props) }).provide(agentWorkflowNavigationKey, { agentId: () => "agent-1", open: vi.fn() }).use(i18n));
}

describe("mode switch", () => {
  it("leads with the assistant, marks the current mode and shows what waits", async () => {
    const html = await render(AssistantModeSwitch, { mode: "assistant", waiting: 2, active: true });
    expect(html.indexOf("助理")).toBeLessThan(html.indexOf("会话"));
    expect(html).toContain('aria-pressed="true" data-mode="assistant"');
    expect(html).toContain('aria-pressed="false" data-mode="session"');
    expect(html).toContain('data-testid="assistant-mode-waiting"');
    expect(html).toContain(">2<");
    expect(html).not.toContain("ms-live");
  });

  it("marks neither before the page has opened on one", async () => {
    const html = await render(AssistantModeSwitch, { mode: null, waiting: 0, active: false });
    expect(html.match(/aria-pressed="false"/g)).toHaveLength(2);
    expect(html).not.toMatch(/aria-pressed="true"|class="[^"]*\bon\b|aria-disabled/);
    // The highlight belongs to a mode.
    expect(/<div[^>]*data-testid="assistant-mode-switch"[^>]*>/.exec(html)![0]).not.toContain("data-mode");
  });

  it("shows a live dot instead when work runs and nothing waits", async () => {
    const html = await render(AssistantModeSwitch, { mode: "session", waiting: 0, active: true });
    expect(html).toContain("ms-live");
    expect(html).not.toContain("assistant-mode-waiting");
    expect(html).toContain('aria-pressed="true" data-mode="session"');
  });
});

describe("work panel", () => {
  const sessions = [
    { path: "/r", id: "router-1", title: "助理", messages: 4, updated: Date.now(), assistant: { role: "router" as const } },
    { path: "/w", id: "worker-w2", title: "工作项 w2：写周报", messages: 1, updated: Date.now() - 60_000, assistant: { role: "worker" as const, work_id: "w2" } },
    { path: "/s", id: "site", title: "做一个天坛网站", messages: 6, updated: Date.now() - 2 * 3600_000 },
    { path: "/o", id: "old", title: "看下 MCP 工具", messages: 3, updated: Date.now() - 3 * 86400_000 },
  ];
  const items = [
    item("w3", "running", { worker_session_id: "site", title: "重启天坛网站" }),
    item("w2", "idle", { worker_session_id: "worker-w2", last_report: { status: "done", summary: "写好了", at: "" } }),
  ];
  const waitingOld = item("w4", "waiting_human", { worker_session_id: "old", pending_gates: 1, gates: [{ gate_id: "g", call_id: "c", tool: "bash", deadline: 1 }] });
  const row = (html: string, id: string) => new RegExp(`<li[^>]*data-session-id="${id}"[^>]*>([\\s\\S]*?)</li>`).exec(html)?.[1] ?? "";

  it("says in one line what a narrow window needs to know: what waits for you, else what runs, else how many", async () => {
    const strip = (html: string) => /data-testid="assistant-sessions-strip"[^>]*>([\s\S]*?)<\/button>/.exec(html)?.[1].replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim();
    expect(strip(await render(AssistantWorkbench, { agentId: "agent-1", enabled: true, sessions }, [waitingOld, ...items]))).toBe("会话 1 个等你确认");
    expect(strip(await render(AssistantWorkbench, { agentId: "agent-1", enabled: true, sessions }, [items[0]]))).toBe("会话 1 个正在运行");
    expect(strip(await render(AssistantWorkbench, { agentId: "agent-1", enabled: true, sessions }))).toBe("会话 共 3 个");
    // Closed until asked for: the strip says so, and names what it opens.
    expect(await render(AssistantWorkbench, { agentId: "agent-1", enabled: true, sessions })).toMatch(/class="wb-strip" aria-expanded="false" aria-controls="assistant-sessions-pane"/);
  });

  it("holds the Agent's sessions and no task list", async () => {
    const empty = await render(AssistantWorkbench, { agentId: "agent-1", enabled: true });
    expect(empty).toContain("这个 Agent 还没有其他会话");
    expect(empty).not.toContain("任务");
    // Nothing to narrow down yet: no filter.
    expect(empty).not.toContain("radiogroup");
    const html = await render(AssistantWorkbench, { agentId: "agent-1", enabled: true, sessions }, [waitingOld, ...items]);
    expect(html).toContain('aria-label="会话"');
    // The strip is what a narrow window shows in place of the column (ui-details 13).
    expect(html.match(/data-testid="assistant-[a-z-]+"/g)).toEqual(['data-testid="assistant-workbench"', 'data-testid="assistant-sessions-strip"', 'data-testid="assistant-sessions"']);
    for (const gone of ["任务", "data-group=", "简报", "进展", "最近回执", "产出", "停止", "工作台"]) expect(html).not.toContain(gone);
    // A session waiting on the user says so at the right of its row.
    expect(html).toMatch(/class="tone-waiting ws-row"[^>]*data-session-id="old"/);
    expect(row(html, "old")).toMatch(/class="ws-state"[^>]*>(<!--[^>]*-->)*等你确认</);
  });

  it.each([
    ["waiting", "等你确认"],
    ["stopped", "这一步没有确认，已停下"],
  ] as const)("uses the sidebar's %s status for an ordinary session and counts it as active", async (state, label) => {
    const statusOf = (session: SessionInfo): RowStatus => session.id === "old" ? state : "time";
    const html = await render(AssistantWorkbench, { agentId: "agent-1", enabled: true, sessions, busyIds: { old: state === "waiting" }, statusOf });
    expect(row(html, "old")).toContain(label);
    expect(row(html, "old")).not.toContain("正在运行");
    expect(html).toContain(`class="tone-${state} ws-row"`);
    expect(html).toContain("进行中 1");
    expect(html.includes("1 个等你确认")).toBe(state === "waiting");
  });

  it("uses the sidebar's wait before a work item reports that its running session needs a decision", async () => {
    const statusOf = (session: SessionInfo): RowStatus => session.id === "site" ? "waiting" : "time";
    const html = await render(AssistantWorkbench, { agentId: "agent-1", enabled: true, sessions, busyIds: { site: true }, statusOf }, [items[0]!]);
    expect(row(html, "site")).toContain("等你确认");
    expect(row(html, "site")).not.toContain("正在运行");
    expect(html).toContain("进行中 1");
    expect(html).toContain("1 个等你确认");
    expect(html).not.toContain("1 个正在运行");
  });

  it("counts only live sidebar waits in the narrow strip, then falls back to running", async () => {
    const states: Record<string, RowStatus> = { old: "waiting", "worker-w2": "stopped", site: "running" };
    const props = { agentId: "agent-1", enabled: true, sessions, busyIds: { old: true, site: true }, statusOf: (session: SessionInfo) => states[session.id] ?? "time" };
    const html = await render(AssistantWorkbench, props);
    expect(html).toContain("进行中 3");
    expect(html).toContain("1 个等你确认");
    states.old = "resuming";
    states["worker-w2"] = "time";
    const running = await render(AssistantWorkbench, props);
    expect(running).toContain("进行中 1");
    expect(running).toContain("1 个正在运行");
    expect(running).not.toContain('data-session-id="old"');
    expect(running).not.toContain('data-session-id="worker-w2"');
  });

  it("shows an interrupted step independently of an older report", async () => {
    const work = item("w4", "idle", { worker_session_id: "old", last_report: { status: "needs_user", summary: "请决定", at: "" } });
    const statusOf = (): RowStatus => "stopped";
    const html = await render(AssistantWorkbench, { agentId: "agent-1", enabled: true, sessions, statusOf }, [work]);
    expect(row(html, "old")).not.toContain("需要你决定");
    expect(row(html, "old")).toContain("这一步没有确认，已停下");
  });

  it("lists a session stopped at a step nobody confirmed among those going on, in the session page's words", async () => {
    const stopped = item("w4", "idle", { worker_session_id: "old", end_reason: "unconfirmed", last_report: { status: "needs_user", summary: "旧的问题", at: "" } });
    const html = await render(AssistantWorkbench, { agentId: "agent-1", enabled: true, sessions }, [stopped]);
    expect(html).toMatch(/aria-checked="true"[^>]*>(<!--[^>]*-->)*进行中 1</);
    expect(html).toMatch(/class="tone-stopped ws-row"[^>]*data-session-id="old"/);
    expect(row(html, "old")).toMatch(/class="ws-state"[^>]*>(<!--[^>]*-->)*这一步没有确认，已停下</);
    expect(html).not.toContain("需要你决定");
  });

  it("opens on the sessions that are going on, with the rest one choice away", async () => {
    const html = await render(AssistantWorkbench, { agentId: "agent-1", enabled: true, sessions }, [waitingOld, ...items]);
    // The filter says how many of each; the one chosen is "going on".
    expect(html).toMatch(/role="radiogroup"[^>]*aria-label="筛选会话"/);
    expect(html).toMatch(/aria-checked="true"[^>]*>(<!--[^>]*-->)*进行中 2</);
    expect(html).toMatch(/aria-checked="false"[^>]*>(<!--[^>]*-->)*全部 3</);
    expect(html).toContain('data-session-id="site"');
    expect(html).toContain('data-session-id="old"');
    // The finished one waits behind "All".
    expect(html).not.toContain('data-session-id="worker-w2"');
    expect(html).not.toContain('data-session-id="router-1"');
  });

  it("says so when nothing is going on, and offers the whole list", async () => {
    const html = await render(AssistantWorkbench, { agentId: "agent-1", enabled: true, sessions }, [items[1]!]);
    expect(html).toContain('data-testid="assistant-sessions-none-active"');
    expect(html).toContain("现在没有正在运行或等你确认的会话。");
    expect(html).toContain("看全部会话");
    expect(html).toMatch(/aria-checked="true"[^>]*>(<!--[^>]*-->)*进行中 0</);
    expect(html).not.toContain("ws-row");
  });

  it("draws a row as the sidebar does: the title, and at the right what is true of it now", async () => {
    const html = await render(AssistantWorkbench, { agentId: "agent-1", enabled: true, sessions, busyIds: { old: true } }, items);
    // A session the assistant works in looks like one the user runs: no badge,
    // no task name, no highlight.
    for (const gone of ["助理 ·", "data-work-id", "carried", "重启天坛网站", "在原会话中进行", "条消息</span>"]) expect(html).not.toContain(gone);
    expect(html).toMatch(/class="tone-running ws-row"[^>]*data-session-id="site"/);
    expect(html).toMatch(/class="tone-running ws-row"[^>]*data-session-id="old"/);
    const site = row(html, "site");
    expect(site.match(/<button/g)?.length).toBe(1);
    expect(site).toMatch(/<span class="ws-title"[^>]*>做一个天坛网站<\/span>/);
    expect(site).toContain("pg-dot");
    expect(site).toContain("正在运行");
    // How many messages and when: in the row's tip, not on the row.
    expect(site).toMatch(/data-pg-tip="[^"]*6 条消息"/);
    // The list explains nothing about itself.
    expect(html).not.toContain("点开可以看完整过程");
  });
});

describe("the session list before and without its states", () => {
  const sessions = [{ path: "/s", id: "site", title: "做一个天坛网站", messages: 6, updated: Date.now() }];

  it("says it is loading instead of saying there are no sessions", async () => {
    source.loading = true;
    const html = await render(AssistantWorkbench, { agentId: "agent-1", enabled: true });
    expect(html).toMatch(/role="status"[^>]*>正在读取会话…</);
    expect(html).not.toContain("这个 Agent 还没有其他会话");
  });

  it("says the states could not be read, with a way to try again, and still lists the sessions", async () => {
    source.failed = true;
    const html = await render(AssistantWorkbench, { agentId: "agent-1", enabled: true, sessions, busyIds: { site: true } });
    expect(html).toMatch(/data-testid="assistant-status-failed"[^>]*role="alert"|role="alert"[^>]*data-testid="assistant-status-failed"/);
    expect(html).toContain("会话的状态没有取到，稍后会自动重试。");
    expect(html).toMatch(/<button[^>]*pg-btn--text[^>]*>(<!--[^>]*-->)*重试</);
    expect(html).toContain('data-session-id="site"');
  });

  it("keeps a very long title on one line, with the state still in view", async () => {
    const long = "把上个季度所有渠道的投放数据按地区和产品线重新汇总一遍并给出异常点的初步解释";
    const html = await render(AssistantWorkbench, { agentId: "agent-1", enabled: true, sessions: [{ ...sessions[0]!, title: long }], busyIds: { site: true } });
    // The title is its own shrinking cell; the state is a cell that does not shrink.
    expect(html).toMatch(new RegExp(`<span class="ws-title"[^>]*>${long}</span><span class="ws-state"`));
  });
});

describe("handing work to sessions", () => {
  const exchange = (calls: object[], extra: object = {}) => ({ id: "e1", turns: [{ id: "t1", calls }], finished: true, ...extra }) as unknown as Exchange;
  const at = (ms: number) => new Date(ms).toISOString();
  const t0 = Date.parse("2026-11-09T02:00:00Z");
  const started = (id: string, title: string, args: object = {}) =>
    ({ callId: `c-${id}`, name: "work_item", args: { action: "start", title, ...args }, result: { text: `Started work item ${id} (${title}) in a new conversation worker-${id}.` } });
  const card = (html: string, id: string) => new RegExp(`<article[^>]*data-work-id="${id}"[\\s\\S]*?</article>`).exec(html)?.[0] ?? "";

  it("shows one card per session the work went to, named after the session, with its live state", async () => {
    const html = await render(AssistantWorkCards, { agentId: "agent-1", enabled: true, exchange: exchange([
      started("w3", "整理竞品", { objective: "整理本周的竞品动态" }),
      { callId: "c2", name: "work_item", args: { action: "send", work_id: "w3" } },
      { callId: "c3", name: "work_item", args: { action: "start", title: "新任务" }, result: { text: "Queued work item w9 (新任务) in a new conversation x: 3 items are already running." } },
    ]) }, [item("w3", "running", { title: "整理本周竞品动态", worker_session_id: "worker-w3" })]);
    expect(html.match(/data-work-id="/g)?.length).toBe(2);
    const running = card(html, "w3");
    expect(running).toContain('class="tone-running awc"');
    expect(running).toContain(">交给会话<");
    expect(running).toMatch(/class="awc-session"[^>]*>整理本周竞品动态</);
    // A breathing dot and the words; what was asked is the line under the head.
    expect(running).toContain("pg-dot");
    expect(running).toMatch(/role="status"[^>]*>正在运行</);
    expect(running).toMatch(/<p class="awc-line"[^>]*>整理本周的竞品动态<\/p>/);
    // Once the session is at a step, the line names it, as its own work log does.
    const stepping = await render(AssistantWorkCards, { agentId: "agent-1", enabled: true, exchange: exchange([started("w3", "整理竞品", { objective: "整理本周的竞品动态" })]) },
      [item("w3", "running", { title: "整理本周竞品动态", worker_session_id: "worker-w3", doing: [{ name: "read", args: { path: "notes/competitors.md" } }] })]);
    expect(card(stepping, "w3")).toMatch(/<p class="awc-line"[^>]*>[^<]*notes\/competitors\.md<\/p>/);
    // "Open" is always there, at the right, and says which session it opens.
    expect(running).toMatch(/<button[^>]*class="[^"]*pg-btn--sm[^"]*awc-open[^"]*"[^>]*aria-label="打开会话“整理本周竞品动态”"/);
    expect(card(html, "w9")).toMatch(/role="status"[^>]*>排队中</);
    expect(card(html, "w9")).toMatch(/class="awc-session"[^>]*>新任务</);
    for (const gone of ["工作项", "在会话中查看", "「", "委托：", "展开", "新会话", "awc-progress"]) expect(html).not.toContain(gone);
  });

  it("says what it waits on the user for, as a tag and one line", async () => {
    const waiting = (extra: Partial<AssistantWorkItem>) => render(AssistantWorkCards, { agentId: "agent-1", enabled: true, exchange: exchange([started("w5", "评估工作区", { objective: "梳理结构" })]) },
      [item("w5", "waiting_human", { title: "评估工作区", pending_gates: 1, ...extra })]);
    const command = await waiting({ gates: [{ gate_id: "g", call_id: "c", tool: "bash", deadline: 1 }] });
    expect(command).toContain('class="tone-waiting awc"');
    expect(command).toMatch(/class="awc-badge awc-state-text"[^>]*>等你确认</);
    expect(command).toMatch(/<p class="awc-line"[^>]*>想运行一条命令，在下面等你确认<\/p>/);
    expect(command).not.toContain("pg-dot");
    expect(await waiting({ gates: [{ gate_id: "g", call_id: "c", tool: "edit", deadline: 1 }] })).toContain("想改一个文件，在下面等你确认");
    expect(await waiting({ gates: [{ gate_id: "g", call_id: "c", tool: "browser", deadline: 1 }] })).toContain("想用一个工具，在下面等你确认");
    expect(await waiting({ pending_gates: 0, questions: [{ request_id: "q", revision: 1 } as never] })).toContain("有问题要问你，在下面等你回答");
    expect(await waiting({ pending_gates: 2, gates: [{ gate_id: "g", call_id: "c", tool: "bash", deadline: 1 }, { gate_id: "h", call_id: "d", tool: "edit", deadline: 1 }] })).toContain("有 2 件事在下面等你确认");
    // A session that stopped to ask: its own words, on the card.
    const asks = await render(AssistantWorkCards, { agentId: "agent-1", enabled: true, exchange: exchange([started("w5", "换配图")]) },
      [item("w5", "idle", { title: "换配图", last_report: { status: "needs_user", summary: "春季还是**夏季**？", open_questions: ["改用夏季配图？"], at: "" } })]);
    expect(asks).toContain('class="tone-done awc"');
    expect(asks).not.toContain("awc-badge");
    expect(asks).toContain("可选下一步");
    expect(asks).toContain("改用夏季配图？");
    expect(asks).toContain("<strong>夏季</strong>");
  });

  it("says a session stopped at a step nobody confirmed, in the session page's words, and no older reply", async () => {
    const html = await render(AssistantWorkCards, { agentId: "agent-1", enabled: true, exchange: exchange([started("w5", "评估工作区", { objective: "梳理结构" })]) },
      [item("w5", "idle", { title: "评估工作区", end_reason: "unconfirmed", last_report: { status: "blocked", summary: "旧的**回执**", at: "" } })]);
    expect(html).toContain('class="tone-stopped awc"');
    expect(html).toMatch(/class="awc-state-text"[^>]*>这一步没有确认，已停下</);
    // What was asked; "打开" leads to the session's "继续".
    expect(html).toMatch(/<p class="awc-line"[^>]*>梳理结构<\/p>/);
    expect(html).not.toContain("<strong>回执</strong>");
  });

  it("turns into the session's answer when it is done: a tick, how long, the reply and its files", async () => {
    const html = await render(AssistantWorkCards, { agentId: "agent-1", enabled: true, exchange: exchange([started("w5", "评估工作区", { objective: "梳理结构" })]) },
      [item("w5", "done", { title: "评估工作区", created_at: at(t0), reports: [
        { status: "done", summary: "## 结论\n\n这个工作区**结构清晰**，观察都记在了 `report.md` 里。", artifacts: ["notes/report.md", "b", "c", "d", "e", "f"], run_id: "r1", at: at(t0 + 16_400) },
      ] })]);
    expect(html).toContain('class="tone-done awc"');
    expect(html).toContain(">会话做完了<");
    expect(html).toContain("用时 16 秒");
    expect(html).toContain("<strong>结构清晰</strong>");
    for (const mark of ["##", "**"]) expect(html).not.toContain(mark);
    expect(html).toMatch(/class="awc-file"[^>]*data-pg-tip="notes\/report\.md"[\s\S]*?report\.md</);
    expect(html).toContain("另有 2 个文件");
    // The goal gives way to the answer; nothing says "running" any more.
    expect(html).not.toContain("awc-line");
    expect(html).not.toContain("pg-dot");
    expect(html).not.toContain("正在运行");
  });

  it("shows a worker's verified HTML on the handoff and detached reply with a direct download, without starting an iframe", async () => {
    const worker = { id: "worker-w5", cwd: "/home/me/project", title: "汇总", path: "/w5", messages: 5, assistant: { role: "worker" as const } };
    const session = { conversationId: worker.id, cwd: worker.cwd, root: "/home/me", workspace: "project" };
    const previewScope = vi.fn(() => session);
    const props = { agentId: "agent-1", enabled: true, sessions: [worker], previewScope };
    const path = "reports/weekly.html";
    const work = item("w5", "done", { created_at: at(t0), last_report: {
      status: "done", run_id: "turn-1", at: at(t0 + 1000),
      summary: '本周**总结**\n\n```html-preview\n{"path":"./reports/weekly.html"}\n```\n\n下周计划',
      html_previews: [{ path, title: "周报" }, { path, title: "周报" }], artifacts: [`${worker.cwd}/${path}`, "links.md"],
    } });
    const replies = await render(AssistantReplies, { ...props, from: t0 }, [work]);
    const cards = await render(AssistantWorkCards, { ...props, exchange: exchange([started("w5", "汇总")]) }, [work]);
    expect(previewScope).toHaveBeenCalledWith(worker.id);
    for (const html of [cards, replies]) {
      expect(html).toContain("<strong>总结</strong>");
      expect(html).toContain("下周计划");
      expect(html).toContain("周报");
      expect(html).toContain("加载预览");
      expect(html).toContain("project%2Freports%2Fweekly.html");
      expect(html).toContain("links.md");
      expect(html.match(/download=1/g)).toHaveLength(1);
      expect(html).not.toContain('data-pg-tip="/home/me/project/reports/weekly.html"');
      for (const text of ["html-preview", "<iframe", "在侧边栏打开", "源码"]) expect(html).not.toContain(text);
    }
  });

  it("keeps the worker link but never opens the router, a room, an unrelated directory, or an unverified report", async () => {
    const session = { id: "worker-w5", cwd: "/home/me/project", title: "汇总", path: "/w5", messages: 5 };
    const scope = { conversationId: session.id, cwd: session.cwd, root: "/home/me", workspace: "project" };
    const context = { agentId: "agent-1", enabled: true, sessions: [session], previewScope: () => scope, exchange: exchange([started("w5", "汇总")]) };
    const reply = (path?: string) => item("w5", "done", { created_at: at(t0), last_report: {
      status: "done", summary: "已生成周报", at: at(t0 + 1000), artifacts: ["report.html"],
      html_previews: path ? [{ path }] : undefined,
    } });
    for (const [overrides, path] of [
      [{ sessions: [] }, "report.html"],
      [{ sessions: [{ ...session, room: { id: "r1" } }] }, "report.html"],
      [{ sessions: [{ ...session, assistant: { role: "router" } }] }, "report.html"],
      [{ sessions: [{ ...session, agent_id: "agent-2" }] }, "report.html"],
      [{ previewScope: () => ({ ...scope, conversationId: "router-1" }) }, "report.html"],
      [{ previewScope: () => ({ ...scope, cwd: "/unrelated" }) }, "report.html"],
      [{ previewScope: () => ({ ...scope, workspace: "other" }) }, "report.html"],
      [{ previewScope: () => null }, "report.html"],
      [{ enabled: false }, "report.html"],
      [{}, undefined], [{}, "../other/report.html"], [{}, "https://example.test/report.html"], [{}, "/home/me/project/report.html"],
    ] as const) {
      const html = await render(AssistantWorkCards, { ...context, ...overrides }, [reply(path)]);
      expect(html).toContain("已生成周报");
      expect(html).toContain('class="awc-file"');
      expect(html).toContain("awc-open");
      expect(html).not.toContain("html-artifact");
      expect(html).not.toContain("download=1");
    }
  });

  it("keeps the completed worker report visible while its workflow needs an actual confirmation", async () => {
    const action = { kind: "confirm_step" as const, name: "讲解流程", workflow_id: "flow", run_id: "trial", turn_id: "r1", step_id: "review" };
    const props = { agentId: "agent-1", enabled: true, exchange: exchange([started("w5", "试跑")]) };
    const done = item("w5", "done", { last_report: { status: "done", summary: "已提交试跑", run_id: "r1", at: at(t0 + 2000) }, workflow_actions: [action] });
    const complete = await render(AssistantWorkCards, props, [done]);
    expect(complete).toContain("会话做完了");
    expect(complete).toContain("已提交试跑");
    expect(complete).toContain("查看待确认节点");
    const waiting = await render(AssistantWorkCards, props, [{ ...done, state: "waiting_human", pending_gates: 1,
      gates: [{ gate_id: "g", call_id: "c", tool: "bash", deadline: 1 }] }]);
    expect(waiting).toContain("想运行一条命令，在下面等你确认");
    expect(waiting).toContain("查看待确认节点");
    const draft = await render(AssistantWorkCards, props, [{ ...done, workflow_actions: [{ ...action, kind: "review_trial", step_id: undefined }] }]);
    expect(draft).toContain("查看并启用工作流");
    expect(draft).toContain("会话做完了");
    expect(draft).not.toContain("awc-badge");
  });

  it("says a part was done when the session reported so, and nothing of the time under a second", async () => {
    const html = await render(AssistantWorkCards, { agentId: "agent-1", enabled: true, exchange: exchange([started("w6", "修格式")]) },
      [item("w6", "idle", { title: "修格式", created_at: at(t0), last_report: { status: "partial", summary: "修了三个，剩一个打不开", at: at(t0 + 400) } })]);
    expect(html).toContain(">会话做了一部分<");
    expect(html).toContain("修了三个，剩一个打不开");
    expect(html).not.toContain("用时");
  });

  it("names an earlier session by its own title and a forwarded follow-up by its kind", async () => {
    const sessions = [{ path: "/s", id: "site", title: "做一个天坛网站", messages: 6 }];
    const html = await render(AssistantWorkCards, { agentId: "agent-1", enabled: true, sessions, exchange: exchange([
      { callId: "c1", name: "work_item", args: { action: "start", title: "重启网站", objective: "重启网站容器", constraints: "只动天坛的容器", session_id: "site", session_title: "「做一个天坛网站」" }, result: { text: "Started work item w4 (重启网站) in the earlier conversation site." } },
    ]) }, [item("w4", "done", { title: "重启网站", worker_session_id: "site", adopted: true })]);
    expect(html).toMatch(/class="awc-session"[^>]*>做一个天坛网站</);
    expect(html).toContain(">原会话<");
    expect(html).toContain(">会话做完了<");
    expect(html).toContain('class="tone-done awc"');
    // The rest of the brief is in the session, not on the card.
    expect(html).not.toContain("只动天坛的容器");
    expect(html).not.toContain("aria-expanded");

    const forwarded = await render(AssistantWorkCards, { agentId: "agent-1", enabled: true, sessions, exchange: exchange([
      { callId: "c2", name: "work_item", args: { action: "send", work_id: "w4", kind: "revision", message: "首页换成春季配图" } },
    ]) }, [item("w4", "running", { title: "重启网站", worker_session_id: "site", adopted: true })]);
    expect(forwarded).toContain(">转给会话<");
    expect(forwarded).toContain(">修改要求<");
    expect(forwarded).toContain("首页换成春季配图");
    expect(forwarded).not.toContain("原会话");
  });

  it("gives each handing-over the reply it got: a follow-up's card takes the later one", async () => {
    const reports = [
      { status: "done" as const, summary: "已重启容器", run_id: "r1", at: at(t0 + 60_000) },
      { status: "done" as const, summary: "换好了春季配图", run_id: "r2", at: at(t0 + 600_000) },
    ];
    const work = item("w4", "done", { title: "重启网站", created_at: at(t0), reports });
    const first = exchange([started("w4", "重启网站")]);
    const second = { id: "e2", finished: true, turns: [{ id: "t2", ts: t0 + 300_000, calls: [{ callId: "c9", name: "work_item", args: { action: "send", work_id: "w4", kind: "revision", message: "首页换成春季配图" } }] }] } as unknown as Exchange;
    // Alone on screen, the first card shows the newest reply.
    expect(await render(AssistantWorkCards, { agentId: "agent-1", enabled: true, exchange: first }, [work])).toContain("换好了春季配图");
    // With the follow-up's card listed after it, each shows its own.
    const later = await render(AssistantWorkCards, { agentId: "agent-1", enabled: true, exchange: second }, [work]);
    expect(later).toContain("换好了春季配图");
    expect(later).toContain("用时 5 分");
    const earlier = await render(AssistantWorkCards, { agentId: "agent-1", enabled: true, exchange: first }, [work]);
    expect(earlier).toContain("已重启容器");
    expect(earlier).not.toContain("换好了春季配图");
    expect(earlier).toContain("用时 1 分");
    // While the follow-up runs, the first card stays done with its answer.
    const going = await render(AssistantWorkCards, { agentId: "agent-1", enabled: true, exchange: first }, [{ ...work, state: "running", reports: [reports[0]!] }]);
    expect(going).toContain('class="tone-done awc"');
    expect(going).toContain("已重启容器");
  });

  it("leaves a reply out of the list of replies once a card shows it", async () => {
    const work = item("w4", "done", { title: "重启网站", created_at: at(t0), reports: [{ status: "done", summary: "已重启容器", run_id: "r1", at: at(t0 + 60_000) }] });
    const before = await render(AssistantReplies, { agentId: "agent-1", enabled: true, from: t0, to: t0 + 300_000 }, [work]);
    expect(before).toContain("已重启容器");
    await render(AssistantWorkCards, { agentId: "agent-1", enabled: true, exchange: exchange([started("w4", "重启网站")]) }, [work]);
    expect(await render(AssistantReplies, { agentId: "agent-1", enabled: true, from: t0, to: t0 + 300_000 }, [work])).toBe("<!---->");
    // Another Agent's conversation has no such card.
    expect(await render(AssistantReplies, { agentId: "agent-2", enabled: true, from: t0, to: t0 + 300_000 }, [work])).toContain("已重启容器");
  });

  it("reads an archived item for an earlier exchange and waits for it rather than guess", async () => {
    const calls = exchange([started("w2", "旧事")]);
    const archived = await render(AssistantWorkCards, { agentId: "agent-1", enabled: true, exchange: calls }, [], [item("w2", "done", { title: "上个月的旧事" })]);
    expect(archived).toMatch(/class="awc-session"[^>]*>上个月的旧事</);
    expect(archived).toContain(">会话做完了<");
    const waiting = await render(AssistantWorkCards, { agentId: "agent-1", enabled: true, exchange: calls }, [], [], true);
    expect(waiting).toMatch(/class="awc-session"[^>]*>旧事</);
    expect(waiting).not.toContain("awc-state");
    expect(waiting).not.toContain("正在运行");
  });

  it("renders nothing for exchanges without work", async () => {
    expect(await render(AssistantWorkCards, { agentId: "agent-1", enabled: true, exchange: exchange([{ callId: "c", name: "read", args: {} }]) })).toBe("<!---->");
  });
});

describe("the assistant's right column", () => {
  it("carries nothing about memory: memory is the Agent's own business", async () => {
    const html = await render(AssistantWorkbench, { agentId: "agent-1", enabled: true, sessions: [] });
    expect(html).toContain('data-testid="assistant-workbench"');
    expect(html).not.toContain("assistant-memory-review");
    expect(html).not.toContain("记忆");
  });
});

describe("preferences the assistant keeps", () => {
  const exchange = (calls: object[]) => ({ id: "e1", turns: [{ id: "t1", calls }], finished: true }) as unknown as Exchange;
  it("shows each one it saved or deleted, and nothing it was refused", async () => {
    const html = await render(AssistantPreferences, { agentId: "agent-1", exchange: exchange([
      { callId: "c1", name: "preference", args: { action: "save", id: "weekly-report", title: "周报格式", text: "周报分三段：本周完成、遇到的问题、下周计划" }, result: { text: "Saved preference weekly-report (周报格式). It is listed…" } },
      { callId: "c2", name: "preference", args: { action: "save", id: "upload", title: "上传", text: "都上传" }, result: { text: "the quote is not in the user's recent messages", is_error: true } },
      { callId: "c3", name: "preference", args: { action: "delete", id: "old-style" }, result: { text: "Deleted preference old-style. Tell the user it is forgotten." } },
    ]) });
    expect(html.match(/data-pref-id="/g)?.length).toBe(2);
    expect(html).toContain("记下了你的偏好");
    expect(html).toContain("「周报格式」");
    expect(html).toContain("周报分三段：本周完成、遇到的问题、下周计划");
    expect(html).toContain("不再按这条偏好");
    expect(html).toContain("「old-style」");
    // A passive line: it leads nowhere and asks for nothing.
    expect(html).not.toContain("在记忆中查看");
    expect(html).not.toContain("<button");
    expect(html).not.toContain("上传");
    expect(await render(AssistantPreferences, { agentId: "agent-1", exchange: exchange([{ callId: "c", name: "read", args: {} }]) })).toBe("<!---->");
  });
});

describe("sessions' replies in the assistant conversation", () => {
  const at = (ms: number) => new Date(ms).toISOString();
  const t0 = Date.parse("2026-11-09T02:00:00Z");
  const items = [
    item("w1", "done", { title: "重启网站", worker_session_id: "site", reports: [
      { status: "done", summary: "已重启容器，首页返回 200", artifacts: ["deploy/a.yaml", "b", "c", "d", "e", "f"], run_id: "r1", at: at(t0 + 60_000) },
      { status: "needs_user", summary: "需要你决定：春季还是夏季？", run_id: "r2", at: at(t0 + 120_000) },
      { status: "done", summary: "换好了春季配图", run_id: "r3", at: at(t0 + 600_000) },
    ] }),
    item("w2", "idle", { title: "写周报", worker_session_id: "notes", last_report: { status: "done", summary: "写好了 notes/weekly.md", at: at(t0 + 90_000) } }),
  ];
  const sessions = [{ path: "/s", id: "site", title: "做一个天坛网站", messages: 6 }];

  it("shows the replies that arrived in its window, oldest first, named after their sessions", async () => {
    const html = await render(AssistantReplies, { agentId: "agent-1", enabled: true, sessions, from: t0, to: t0 + 300_000 }, items);
    expect(html.match(/class="awr"/g)?.length).toBe(2);
    expect(html.indexOf("已重启容器")).toBeLessThan(html.indexOf("写好了 notes/weekly.md"));
    expect(html).toContain("「做一个天坛网站」");
    expect(html).toContain("「写周报」");
    expect(html).toContain(">答复了<");
    // A reply that asked the user woke the assistant: its own turn shows it.
    expect(html).not.toContain("春季还是夏季");
    expect(html).not.toContain("换好了春季配图");
    expect(html).toMatch(/data-pg-tip="deploy\/a\.yaml"[^>]*>a\.yaml</);
    expect(html).toContain("另有 2 个文件");
  });

  it("renders what a session answered as Markdown, never as its source", async () => {
    const answered = [item("w5", "done", { title: "评估工作区", worker_session_id: "eval", reports: [
      { status: "done", summary: "## 结论\n\n这个工作区**结构清晰、可以直接上手**，主要缺口在测试入口。\n\n- 入口在根目录\n- 缺少 `make test`", run_id: "r1", at: at(t0 + 60_000) },
    ] })];
    const html = await render(AssistantReplies, { agentId: "agent-1", enabled: true, from: t0, to: t0 + 300_000 }, answered);
    expect(html).toMatch(/<h2[^>]*>结论</);
    expect(html).toContain("<strong>结构清晰、可以直接上手</strong>");
    expect(html).toMatch(/<li>入口在根目录<\/li>/);
    expect(html).toContain("<code>make test</code>");
    for (const mark of ["##", "**", "`"]) expect(html).not.toContain(mark);
    // A long answer folds to its first lines and opens in place.
    expect(html).toMatch(/class="art-more pg-tap"[^>]*aria-expanded="false"[^>]*>展开</);
    const brief = await render(AssistantReplies, { agentId: "agent-1", enabled: true, from: t0, to: t0 + 300_000 }, [items[1]!]);
    expect(brief).toContain("写好了 notes/weekly.md");
    expect(brief).not.toContain("art-more");
  });

  it("shows archived items' replies in their window too", async () => {
    const html = await render(AssistantReplies, { agentId: "agent-1", enabled: true, sessions, from: t0, to: t0 + 300_000 }, [items[1]!], [items[0]!]);
    expect(html).toContain("已重启容器");
    expect(html).toContain("写好了 notes/weekly.md");
  });

  it("leaves the window open-ended at both ends when asked to", async () => {
    const tail = await render(AssistantReplies, { agentId: "agent-1", enabled: true, from: t0 + 300_000 }, items);
    expect(tail).toContain("换好了春季配图");
    expect(tail).not.toContain("已重启容器");
    expect(await render(AssistantReplies, { agentId: "agent-1", enabled: true, to: t0 }, items)).toBe("<!---->");
  });
});

describe("messages the assistant delivers into a session", () => {
  const brief = "重启天坛网站\n\n（助理转来的任务 w3：用户在助理那里交代了这件事，请在这个会话里完成。）\n\n## 目标\n重启网站容器\n\n## 约束\n只动 tiantan 的容器";

  it("are signed and show the brief without the note to the model", async () => {
    const html = await render(AssistantDelegatedMessage, { message: delegatedMessage("brief-w3", brief) });
    expect(html).toContain("助理替你交办");
    expect(html).toContain('data-work-id="w3"');
    // The goal, in one sentence; the rest folds behind a line that names it.
    expect(html).toMatch(/<div class="ad-lead"[^>]*>重启网站容器<\/div>/);
    expect(html).not.toContain(">目标<");
    expect(html).toMatch(/class="ad-more pg-tap" aria-expanded="false"[\s\S]*?<span[^>]*>限制<\/span>/);
    expect(html).toMatch(/<dl[^>]*class="ad-sections"[^>]*style="display:none;"[^>]*>[\s\S]*<dt[^>]*>限制<\/dt><dd[^>]*>只动 tiantan 的容器<\/dd>/);
    expect(html).not.toContain("助理转来的任务");
    expect(html).not.toContain("##");
    // Several folded parts are named together, in the language's own way.
    const full = await render(AssistantDelegatedMessage, { message: delegatedMessage("brief-w3", `${brief}\n\n## 完成标准\n首页返回 200\n\n## 上下文\n昨晚改过配置`) });
    expect(full).toMatch(/<span[^>]*>限制、完成标准和背景<\/span>/);
    // A brief that states no goal leads with the task's name.
    expect(await render(AssistantDelegatedMessage, { message: delegatedMessage("brief-w3", "重启天坛网站\n\n## 约束\n只动 tiantan 的容器") })).toMatch(/<div class="ad-lead"[^>]*>重启天坛网站<\/div>/);
  });

  it("show the references that came with it under the brief, and what could not come", async () => {
    const references = [{ type: "text" as const, text: "[资料：写作要求]\n三段式", input_shortcut: { id: "writing-guide", title: "写作要求", text: "三段式" } }];
    const html = await render(AssistantDelegatedMessage, { message: delegatedMessage("brief-w3", brief), references, notes: ["用户还附了技能「x」，这个会话用不了，没有带过来。"] });
    expect(html).toContain('data-testid="assistant-delegated-refs"');
    expect(html).toContain('data-testid="shortcut-reference"'); // the chip (its title renders on the client)
    expect(html).toContain("没有带过来");
    expect(await render(AssistantDelegatedMessage, { message: delegatedMessage("brief-w3", brief) })).not.toContain("assistant-delegated-refs");
  });

  it("sign a follow-up forwarded mid-run too", async () => {
    const message = { kind: "user", id: "m1", text: "【助理转来的追问：补充要求】顺便压缩图片\n\n这改变了任务要求。先核对已经产出的文件和中间结果，再继续。", inboxId: "followup-w3-1", steering: true };
    const html = await render(SteeringMessage, { message });
    expect(html).toContain("助理 · 代你转达");
    expect(html).toContain(">补充要求<");
    expect(html).toContain("顺便压缩图片");
    expect(html).not.toContain("这改变了任务要求");
    const own = await render(SteeringMessage, { message: { kind: "user", id: "m2", text: "我自己补一句", steering: true } });
    expect(own).toContain('data-testid="steering-message"');
    expect(own).not.toContain("代你转达");
  });
});

describe("welcome and session-mode bridge", () => {
  it("names the Agent and offers requests to start from", async () => {
    const html = await render(AssistantWelcome, { agentName: "研究助理" });
    expect(html).toContain("在这里交代所有事情");
    expect(html).toContain("研究助理会把要动手的事交给这个 Agent 的会话去做");
    expect(html).not.toContain("工作项");
    expect(html.match(/class="aw-example"/g)?.length).toBe(3);
    expect(html).toContain("会话在右侧");
    expect(html).not.toContain("工作项在右侧");
  });

  it("reminds session mode of unfinished work only", async () => {
    expect(await render(AssistantBridgeCard, { agentId: "agent-1", enabled: true }, [item("w1", "done")])).toBe("<!---->");
    const html = await render(AssistantBridgeCard, { agentId: "agent-1", enabled: true }, [item("w1", "running"), item("w2", "waiting_human", { pending_gates: 1, gates: [{ gate_id: "g", call_id: "c", tool: "bash", deadline: 1 }] })]);
    expect(html).toContain("助理在 2 个会话里工作");
    expect(html).toContain("1 项等你处理");
    expect(html).toContain("切换到助理模式");
  });
});

describe("who follows a session the assistant handed work to", () => {
  const props = (sessionId = "site") => ({ agentId: "agent-1", enabled: true, sessionId });

  it("says the assistant follows a session it is working in", async () => {
    const html = await render(AssistantDriverBar, props(), [item("w3", "running", { worker_session_id: "site", driver: "assistant" })]);
    expect(html).toContain('data-driver="assistant"');
    expect(html).toContain("助理在跟进这个会话 · 你说话时由你接手，跑完自动交还");
    expect(html).not.toContain("交还助理");
  });

  it("offers to hand it back once the user follows it, with the follow-ups waiting there", async () => {
    const html = await render(AssistantDriverBar, props(), [item("w3", "done", { worker_session_id: "site", driver: "user",
      queued_followups: [{ id: "q1", kind: "revision", message: "首页换成春季配图", at: "" }] })]);
    expect(html).toContain('data-driver="user"');
    expect(html).toContain("你在跟进这个会话 · 你这一轮跑完后自动交还助理");
    expect(html).toContain("交还助理");
    expect(html).toContain('data-followup-id="q1"');
    expect(html).toMatch(/助理的追问在排队(<!--\[-->)? · 修改要求/);
    expect(html).toContain("首页换成春季配图");
    expect(html).toContain(">送达<");
    expect(html).toContain(">丢弃<");
  });

  it("leaves the assistant's line out of the peek, whose input says it, and keeps the user's", async () => {
    const peek = { ...props(), compact: true, peek: true };
    expect(await render(AssistantDriverBar, peek, [item("w3", "running", { worker_session_id: "site", driver: "assistant" })])).toBe("<!---->");
    const mine = await render(AssistantDriverBar, peek, [item("w3", "running", { worker_session_id: "site", driver: "user" })]);
    expect(mine).toContain("你在跟进这个会话");
    expect(mine).toContain("交还助理");
    // A follow-up of the assistant's waiting there shows in the peek as well.
    const queued = await render(AssistantDriverBar, peek, [item("w3", "running", { worker_session_id: "site", driver: "assistant",
      queued_followups: [{ id: "q1", kind: "revision", message: "首页换成春季配图", at: "" }] })]);
    expect(queued).toContain('data-followup-id="q1"');
    expect(queued).not.toContain("助理在跟进这个会话");
  });

  it("shows nothing for a finished session with nothing waiting, or for another session", async () => {
    expect(await render(AssistantDriverBar, props(), [item("w3", "done", { worker_session_id: "site", driver: "user" })])).toBe("<!---->");
    expect(await render(AssistantDriverBar, props("other"), [item("w3", "running", { worker_session_id: "site", driver: "assistant" })])).toBe("<!---->");
  });
});

describe("preferences in the right column", () => {
  it("offers appearance and language even when there are no sessions", async () => {
    const html = await render(AssistantWorkbench, { agentId: "agent-1", enabled: true, sessions: [] });
    expect(html).toContain('role="toolbar" aria-label="外观和语言"');
    expect(html).not.toContain("有事需要你时发系统通知");
  });
});
