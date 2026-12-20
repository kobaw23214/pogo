import { beforeEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { liveActivity } from "./liveActivity";
import { emptyLive } from "@/api/types";

// The asserted copy is Chinese: pin the locale.
beforeEach(() => setLocale("zh-CN"));

describe("liveActivity", () => {
  it("prioritises a waiting approval over everything else", () => {
    const live = {
      ...emptyLive(),
      pending_gates: [{ gate_id: "g1", call_id: "c1", tool: "bash" as const, deadline: 0 }],
      pending_tools: [{ call_id: "c1", name: "bash" as const, started_at: 0, args: { command: "rm -rf x" } }],
      thinking: "在想",
    };
    expect(liveActivity(live)).toBe("等你确认");
  });

  it("says the run is waiting for an answer when a question holds it up, not when one was asked in passing", () => {
    const asking = { call_id: "c1", name: "request_user_input" as const, started_at: 0, args: {} };
    const request = { request_id: "r1", call_id: "c1", revision: 1, questions: [], deadline: 0 };
    expect(liveActivity({ ...emptyLive(), pending_tools: [asking], pending_user_inputs: [request] })).toBe("在等你选择");
    // A plan waits for a decision, not a choice.
    expect(liveActivity({ ...emptyLive(), pending_tools: [asking], pending_user_inputs: [{ ...request, plan: { plan: "## 步骤" } }] })).toBe("在等你决定这份计划");
    // In a group, the line names who is being waited for instead.
    expect(liveActivity({ ...emptyLive(), pending_tools: [asking], pending_user_inputs: [request] }, "等待 小林 决定")).toBe("等待 小林 决定");
    // A confirmation outranks it: that is the card on top.
    expect(liveActivity({ ...emptyLive(), pending_user_inputs: [request], pending_gates: [{ gate_id: "g1", call_id: "c2", tool: "bash" as const, deadline: 0 }] })).toBe("等你确认");
    // Asked in passing, the work goes on and the line stays with it.
    const reading = { call_id: "c3", name: "read" as const, started_at: 0, args: { path: "report.md" } };
    expect(liveActivity({ ...emptyLive(), pending_tools: [reading], pending_user_inputs: [{ ...request, async: true }] })).toBe("正在读取 report.md");
  });

  it("names the running step the way its row does: the action and what it acts on", () => {
    const run = (name: string, args?: unknown) => liveActivity({ ...emptyLive(), pending_tools: [{ call_id: "c1", name: name as "bash", started_at: 0, args }] });
    expect(run("bash", { command: "go build ./..." })).toBe("正在运行 go build ./...");
    // A read is a read: it used to say "正在执行 report.md".
    expect(run("read", { path: "report.md" })).toBe("正在读取 report.md");
    expect(run("ls", { path: "." })).toBe("正在列出目录 .");
    expect(run("write", { path: "docs/report.md", content: "x" })).toBe("正在写入 docs/report.md");
    // Nothing to act on: the action alone, never the wire name.
    expect(run("bash")).toBe("正在运行");
    expect(run("todo", { todos: [{ task: "了解工作区结构", status: "in_progress" }, { task: "汇总", status: "pending" }] })).toBe("任务计划 了解工作区结构");
    expect(run("subagent_tasks", {})).toBe("子 Agent 任务");
    // One line, whatever the command looks like.
    expect(run("bash", { command: "echo a\n  && echo b" })).toBe("正在运行 echo a && echo b");
  });

  it("reads an incoming call before any stream text", () => {
    const live = { ...emptyLive(), incoming: [{ call_id: "c9", name: "write", bytes: 3 }] };
    expect(liveActivity(live)).toBe("正在准备：写入文件");
    const anon = { ...emptyLive(), incoming: [{ call_id: "c9", name: "", bytes: 0 }] };
    expect(liveActivity(anon)).toBe("正在生成调用参数");
  });

  it.each([
    ["start", "交给会话"],
    ["send", "给会话带话"],
    ["close", "结束交办"],
    ["list", "查看交办的事"],
  ])("names an incoming work_item %s by its action", (action, name) => {
    const head = JSON.stringify({ action }).slice(0, -1) + ',"title":"评估';
    expect(liveActivity({ ...emptyLive(), incoming: [{ call_id: "w1", name: "work_item", head, bytes: head.length }] })).toBe("正在准备：" + name);
  });

  it("finds a work item's action in the tail after a long objective", () => {
    const incoming = { call_id: "w1", name: "work_item", head: '{"objective":"评估', tail: '工作区","action":"start","title":"评估工作区"', bytes: 9000 };
    expect(liveActivity({ ...emptyLive(), incoming: [incoming] })).toBe("正在准备：交给会话");
  });

  it.each([undefined, '{"action":"sta', '{"action":"start', '{"title":"评估工作区"'])("keeps the old name until the action's closing quote arrives: %s", head => {
    expect(liveActivity({ ...emptyLive(), incoming: [{ call_id: "w1", name: "work_item", head, bytes: head?.length ?? 0 }] })).toBe("正在准备：工作项");
  });

  it("uses the reader's language for an incoming work item's action", () => {
    setLocale("en");
    const incoming = { call_id: "w1", name: "work_item", head: '{"action":"start",', bytes: 18 };
    expect(liveActivity({ ...emptyLive(), incoming: [incoming] })).toBe("Preparing: Hand to a session");
  });

  it("keeps other incoming tools' names when an action is already present", () => {
    const incoming = { call_id: "b1", name: "browser", head: '{"action":"navigate","url":"https://example.test"', bytes: 50 };
    expect(liveActivity({ ...emptyLive(), incoming: [incoming] })).toBe("正在准备：浏览器");
  });

  it("falls back through thinking, answering, waiting", () => {
    expect(liveActivity({ ...emptyLive(), thinking: "嗯" })).toBe("思考中");
    expect(liveActivity({ ...emptyLive(), text: "答" })).toBe("正在回复");
    expect(liveActivity({ ...emptyLive(), thinking: "先核对", text: "已开始输出" })).toBe("正在回复");
    expect(liveActivity(emptyLive())).toBe("等待模型响应");
  });
});
