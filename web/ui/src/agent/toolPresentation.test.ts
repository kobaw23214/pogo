import { afterEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { targetOf, type TimelineCall } from "./timeline";
import { presentToolCall, readNamedDirectory, toolCallState, toolControlOutcome, toolGlyph } from "./toolPresentation";

const call = (name: string, extra: Partial<TimelineCall> = {}): TimelineCall => ({ callId: "c1", name: name as TimelineCall["name"], args: {}, running: false, orphaned: false, ...extra });
const gate = { gate_id: "g1", call_id: "c1", tool: "read" as const, deadline: 123 };
setLocale("zh-CN");
afterEach(() => setLocale("zh-CN"));

describe("tool presentation", () => {
  it("shows the memory search query and optional limit without treating it as a result count", () => {
    const lookup = (args: unknown) => presentToolCall(call("memory_search", {
      args, result: { call_id: "c1", text: ".pogo/memory/release.md\n发布目录已调整" },
    }));
    expect(lookup({ query: "  发布目录  ", limit: 5 })).toMatchObject({
      name: "搜索记忆", doing: "正在搜索记忆", glyph: "explore", target: "发布目录 · 最多 5 条",
      meta: undefined, protocolName: "memory_search", state: "done",
    });
    expect(lookup({ query: "发布目录" }).target).toBe("发布目录");
    expect(lookup({ query: "发布目录", limit: 0 }).target).toBe("发布目录");
    expect(lookup({ query: {}, limit: 1 }).target).toBeUndefined();
    // An unrelated memory search must not look like a retry of a failed one.
    expect(targetOf("memory_search", { query: " 发布目录 ", limit: 3 })).toBe("发布目录");
    setLocale("en");
    expect(lookup({ query: "release", limit: 1 })).toMatchObject({
      name: "Search memories", doing: "Searching memories", target: "release · Up to 1",
    });
  });

  it("shows a read attachment ID until its actual path arrives", () => {
    const args = { attachment_id: "attachment-a" };
    expect(presentToolCall(call("read", { args })).target).toBe("attachment-a");
    const result = { call_id: "c1", text: "contents", details: { path: ".pogo/uploads/sample.txt" } };
    expect(presentToolCall(call("read", { args, result })).target).toBe(result.details.path);
  });
  it("distinguishes a status read from a commit and shows the hash only from its receipt", () => {
    expect(presentToolCall(call("project_git", { args: { action: "status", dir: "site" } })))
      .toMatchObject({ name: "查看 Git 状态", target: "site", glyph: "list" });
    const args = { action: "commit", message: "更新首页" };
    const hash = "1234567890".repeat(4);
    const result = { call_id: "c1", text: "ok", details: { action: "commit" as const, committedHash: hash } };
    expect(presentToolCall(call("project_git", { args, result })))
      .toMatchObject({ name: "提交项目改动", target: args.message, meta: hash.slice(0, 8) });
    expect(presentToolCall(call("project_git", { args, result: { call_id: "c1", text: hash, is_error: true } })).meta).toBeUndefined();
    expect(presentToolCall(call("project_git", { args, result: { ...result, details: { ...result.details, warning: "index_refresh_failed" } } })).meta)
      .toContain("暂存区更新失败");
  });
  it("records a plan update as one line: what happened and how far along (board 03)", () => {
    const todos = [
      { task: "了解工作区结构", status: "completed" as const },
      { task: "把观察写进 report.md", status: "completed" as const },
      { task: "确认运行环境", status: "in_progress" as const },
      { task: "汇总并给出建议", status: "pending" as const },
    ];
    expect(presentToolCall(call("todo", { args: { todos }, result: { call_id: "c1", text: "ok", details: { todos } } }))).toMatchObject({ name: "更新了任务清单", target: undefined, meta: "2 / 4" });
    expect(presentToolCall(call("todo", { result: { call_id: "c1", text: "ok", details: { todos: null } } }))).toMatchObject({ name: "清空了任务清单", meta: undefined });
  });

  it("counts a read of a directory in entries, and knows a read named one, old transcripts included", () => {
    const listing = { call_id: "c1", text: "[A directory, not a file]\nsub/\nWorld.java", details: { path: "world", entries: 2, dirs: 1, files: 1, directory: true } };
    expect(presentToolCall(call("read", { args: { path: "world" }, result: listing })).meta).toBe("2 项");
    expect(readNamedDirectory(listing)).toBe(true);
    // Before the read tool listed directories it failed on them with the system's words.
    expect(readNamedDirectory({ call_id: "c1", text: "read expand-mcp/src/world: is a directory", is_error: true })).toBe(true);
    expect(readNamedDirectory({ call_id: "c1", text: "class World {}", details: { path: "World.java", total_lines: 1, shown_lines: 1, first_line: 1 } })).toBe(false);
    expect(readNamedDirectory({ call_id: "c1", text: "open world.txt: no such file or directory", is_error: true })).toBe(false);
    expect(readNamedDirectory(undefined)).toBe(false);
  });

  it("gives built-ins exact semantic identities before checking external families", () => {
    expect(presentToolCall(call("read", { args: { path: "src/main.go" } }))).toMatchObject({ name: "读取", doing: "正在读取", glyph: "read", target: "src/main.go", protocolName: "read" });
    expect(presentToolCall(call("skill_read", { args: { path: "SKILL.md" } }))).toMatchObject({ name: "读取技能", glyph: "skill", target: "SKILL.md" });
    expect(presentToolCall(call("skill_search", { args: { query: "reports" } })).name).toBe("查找技能");
    expect(presentToolCall(call("skill_save")).name).toBe("保存技能");
    expect(toolGlyph("browser")).toBe("browser");
    expect(toolGlyph("subagent")).toBe("subagent");
    expect(presentToolCall(call("docs_office", { args: { action: "open", path: "report.docx" } }))).toMatchObject({ name: "在线 Office 文档", glyph: "office", target: "report.docx", protocolName: "docs_office" });
  });

  it("uses trusted result fields for external identities without decoding wire names", () => {
    const mcp = presentToolCall(call("mcp_hash_truncated", { result: { call_id: "c1", text: "ok", details: { server: "example", tool: "lookup", title: "Lookup record", duration_ms: 125 } } }));
    expect(mcp).toMatchObject({ glyph: "mcp", name: "Lookup record", secondary: "example · lookup", protocolName: "mcp_hash_truncated" });
    // A call that took under a second carries no length; one that took longer says so in whole seconds.
    expect(mcp.meta).toBeUndefined();
    expect(presentToolCall(call("mcp_hash_truncated", { result: { call_id: "c1", text: "ok", details: { server: "example", tool: "lookup", title: "Lookup record", duration_ms: 2400 } } })).meta).toBe("2 秒");
    expect(presentToolCall(call("mcp_hash_truncated"))).toMatchObject({ glyph: "mcp", name: "mcp_hash_truncated" });
    expect(presentToolCall(call("skill_contract_hash", { result: { call_id: "c1", text: "ok", details: { capability: "reports.summary", callId: "s1" } } }))).toMatchObject({ glyph: "skill", name: "reports.summary", secondary: "技能调用" });
    expect(presentToolCall(call("vendor_action"))).toMatchObject({ glyph: "tool", name: "vendor_action" });
    expect(toolGlyph("vendor_action", { server: "example", tool: "lookup" })).toBe("mcp");
    expect(toolGlyph("mcp_display_only", { capability: "reports.summary", callId: "s1" })).toBe("skill");
  });

  it("normalizes shortcut action labels without changing their wire identity", () => {
    expect(presentToolCall(call("shortcut_manage", { args: { action: "update", title: "Reference", id: "s1" } }))).toMatchObject({ name: "更新快捷方式", glyph: "shortcut", protocolName: "shortcut_manage" });
  });

  it("keeps complete commands inspectable and does not guess a browser target", () => {
    const command = "for item in one two; do\n  printf '%s\\n' \"$item\"\ndone";
    expect(presentToolCall(call("bash", { args: { command } })).target).toBe(command);
    expect(presentToolCall(call("browser", { args: { unknown_action: "opaque", payload: { large: "data" } } })).target).toBeUndefined();
  });

  it("preserves state priority and treats a nonzero bash exit as a failure", () => {
    const all = call("bash", { inputInvalid: true, gate, running: true, orphaned: true, result: { call_id: "c1", text: "error", is_error: true } });
    expect(toolCallState(all)).toBe("error");
    expect(presentToolCall(all).statusLabel).toBe("未执行");
    expect(toolCallState({ ...all, inputInvalid: false })).toBe("gate");
    expect(toolCallState({ ...all, inputInvalid: false, gate: undefined })).toBe("running");
    expect(toolCallState({ ...all, inputInvalid: false, gate: undefined, running: false })).toBe("orphaned");
    expect(toolCallState(call("bash", { result: { call_id: "c1", text: "exit", details: { command: "false", exit_code: 1, duration_ms: 7 } } }))).toBe("error");
  });

  it("shows only recorded valid durations of a second or more, with details taking precedence", () => {
    expect(presentToolCall(call("read")).meta).toBeUndefined();
    // Under a second there is nothing worth writing (agent/timeText.ts).
    expect(presentToolCall(call("read", { result: { call_id: "c1", text: "", duration_ms: 0 } })).meta).toBeUndefined();
    expect(presentToolCall(call("bash", { result: { call_id: "c1", text: "", duration_ms: 9, details: { command: "pwd", exit_code: 0, duration_ms: 2 } } })).meta).toBeUndefined();
    expect(presentToolCall(call("bash", { result: { call_id: "c1", text: "", duration_ms: 9000, details: { command: "make", exit_code: 0, duration_ms: 2400 } } })).meta).toBe("2 秒");
    expect(presentToolCall(call("read", { result: { call_id: "c1", text: "", duration_ms: -1 } })).meta).toBeUndefined();
    expect(presentToolCall(call("read", { result: { call_id: "c1", text: "", duration_ms: NaN } })).meta).toBeUndefined();
  });

  it("keeps background bash acknowledgements distinct from completed commands", () => {
    const queued = call("bash", { result: { call_id: "c1", text: "ACK", details: { command: "npm test", background: true, task_id: "shell_one", status: "queued", exit_code: 0 } } });
    expect(presentToolCall(queued)).toMatchObject({ state: "running", statusLabel: "排队中" });
    const dispatched = call("bash", { result: { call_id: "c1", text: "ACK", details: { command: "npm test", background: true, task_id: "shell_one", status: "running", duration_ms: 2 } } });
    expect(presentToolCall(dispatched)).toMatchObject({ state: "running", statusLabel: "后台运行中" });
    const unknown = call("bash", { result: { call_id: "c1", text: "ACK", details: { command: "npm test", task_id: "shell_one", background: true, duration_ms: 2 } } });
    expect(toolCallState(unknown)).toBe("orphaned");
    expect(presentToolCall(unknown)).toMatchObject({ state: "orphaned", statusLabel: "已交后台，状态未知" });
    const terminalWithoutDuration = call("bash", { result: { call_id: "c1", text: "done", duration_ms: 2, details: { command: "npm test", task_id: "shell_one", background: true, status: "completed", exit_code: 0, duration_ms: undefined } } });
    expect(presentToolCall(terminalWithoutDuration).state).toBe("done");
    expect(presentToolCall(terminalWithoutDuration).meta).toBeUndefined();
    expect(toolCallState({ ...dispatched, result: { ...dispatched.result!, details: { command: "npm test", background: true, task_id: "shell_one", status: "interrupted", duration_ms: 2 } } })).toBe("error");
  });

  it("uses background subagent state and task duration instead of a dispatch acknowledgement", () => {
    const background = call("subagent", { result: { call_id: "c1", text: "dispatched", duration_ms: 11 }, bgTask: { task_id: "bg1", mode: "read", task: "review", status: "running", started_at: 1000 } });
    expect(presentToolCall(background)).toMatchObject({ state: "running", statusLabel: "执行中" });
    expect(presentToolCall(background).meta).toBeUndefined();
    expect(toolCallState({ ...background, gate })).toBe("gate");
    expect(presentToolCall({ ...background, bgTask: { ...background.bgTask!, status: "failed", duration_ms: 3200 } })).toMatchObject({ state: "error", statusLabel: "失败", meta: "3 秒" });
    expect(presentToolCall({ ...background, bgTask: { ...background.bgTask!, status: "done", duration_ms: 0 } })).toMatchObject({ state: "done" });
    expect(presentToolCall({ ...background, bgTask: { ...background.bgTask!, status: "done" } }).meta).toBeUndefined();
  });

  it("localizes built-in labels while keeping third-party names unchanged", () => {
    setLocale("en");
    expect(presentToolCall(call("read")).name).toBe("Read");
    expect(presentToolCall(call("read", { running: true })).statusLabel).toBe("Running");
    expect(presentToolCall(call("vendor_action")).name).toBe("vendor_action");
  });

  it("does not treat a background dispatch without task state as completed", () => {
    const dispatched = call("subagent", { result: { call_id: "c1", text: "ACK", duration_ms: 5, details: { id: "bg1", mode: "explore", background: true } } });
    expect(toolCallState(dispatched)).toBe("orphaned"); expect(presentToolCall(dispatched).meta).toBeUndefined();
    expect(toolCallState({ ...dispatched, taskNotice: { id: "bg1", brief: "task", failed: false, result: "actual result" } })).toBe("done");
    expect(toolCallState({ ...dispatched, childGates: [{ ...gate, origin: "bg1" }] })).toBe("gate");
  });

  it("says a submitted plan is waiting for a decision, not running", () => {
    expect(presentToolCall(call("submit_plan", { running: true }))).toMatchObject({ state: "running", statusLabel: "在等你决定这份计划" });
  });

  it("keeps host refusals and cancellations distinct from execution failures without guessing arbitrary error text", () => {
    const receipt = (text: string) => call("read", { result: { call_id: "c1", text, is_error: true } });
    expect(toolControlOutcome(receipt("用户拒绝了这次调用"))).toBe("denied");
    expect(presentToolCall(receipt("The user did not approve this call within 1m0s"))).toMatchObject({ state: "done", statusLabel: "超时未确认" });
    expect(presentToolCall(receipt("Run was cancelled"))).toMatchObject({ state: "done", statusLabel: "已停止" });
    // A run nobody is in: nobody was there to answer the card (web/gate.go, since 2026-11-16).
    expect(presentToolCall(receipt("Nobody was there to confirm this call within 5m0s (this run has no one to answer it), so it was not run"))).toMatchObject({ state: "done", statusLabel: "超时未确认" });
    // The server stopped while the card waited (session/recovery.go, web/gate.go): not run, and not a failure.
    const unconfirmed = receipt("[pogo] This step was waiting for the user's confirmation when the conversation stopped (the server restarted), so it was not run. If it is still needed, ask for it again: the user will be asked to confirm it.");
    expect(toolControlOutcome(unconfirmed)).toBe("unconfirmed");
    expect(presentToolCall(unconfirmed)).toMatchObject({ state: "done", statusLabel: "没有确认，未执行" });
    // Plan mode turned it away: not run, not a failure (web/policy.go PlanRefusal).
    const refused = receipt("Plan mode is on: nothing may be changed yet, so this call was not run. Keep investigating …");
    expect(toolControlOutcome(refused)).toBe("plan-refused");
    expect(presentToolCall(refused)).toMatchObject({ state: "done", statusLabel: "计划档：没有执行" });
    // A saved "always deny" rule turned it away: the user's choice, not a failure (web/policy.go denyRefusal).
    const ruled = receipt('Not run: the user has a saved rule to always refuse "git push". Do not try to get the same done another way; if it is needed, say so and leave the decision to the user.');
    expect(toolControlOutcome(ruled)).toBe("rule-denied");
    expect(presentToolCall(ruled)).toMatchObject({ state: "done", statusLabel: "按规则拒绝" });
    expect(toolControlOutcome(receipt("remote API denied access"))).toBeUndefined();
    expect(toolCallState(receipt("remote API denied access"))).toBe("error");
  });

  it("takes a question or a plan the person put aside as their answer, in the words of the button, and not as a failed step", () => {
    const ASIDE = "The user chose not to answer these questions. Do not infer a preference or treat this as approval for another tool.";
    const result = (text: string) => ({ result: { call_id: "c1", text, is_error: true } });
    // "先不决定" on a plan card (web/plan.go wraps the question's reason).
    const plan = call("submit_plan", result(`The plan was not decided: ${ASIDE}. Do not treat it as approved.`));
    expect(toolControlOutcome(plan)).toBe("undecided");
    expect(presentToolCall(plan)).toMatchObject({ state: "done", statusLabel: "先不决定" });
    // "先不回答" on a question card.
    const question = call("request_user_input", result(ASIDE));
    expect(toolControlOutcome(question)).toBe("unanswered");
    expect(presentToolCall(question)).toMatchObject({ state: "done", statusLabel: "先不回答" });
    expect(toolControlOutcome(call("request_user_input_async", result(ASIDE)))).toBe("unanswered");
    // A plan nobody could be shown, or one that ran out of time, is not the person's choice: it stays what it was.
    expect(toolControlOutcome(call("submit_plan", result("The plan was not decided: the user did not answer within 5m0s; do not infer a preference. Do not treat it as approved.")))).toBeUndefined();
    expect(toolCallState(call("submit_plan", result("No one is attached to this run to decide on a plan, so it was not shown to anyone.")))).toBe("error");
    // The same sentence from any other tool is that tool's own text.
    expect(toolControlOutcome(call("read", result(ASIDE)))).toBeUndefined();
    expect(toolControlOutcome(call("browser", { result: { call_id: "c1", is_error: true, text: '{"ok":false,"error":{"code":"TAB_HUMAN_CONTROL"}}' } }))).toBe("human-control");
    expect(toolControlOutcome(call("browser", { result: { call_id: "c1", is_error: true, text: "browser snapshot failed: TAB_HUMAN_CONTROL: user owns tab" } }))).toBe("human-control");
  });

  it("reports observed result counts without turning missing metadata into zero or task success", () => {
    expect(presentToolCall(call("read", { result: { call_id: "c1", text: "content", details: { path: "a", first_line: 1, total_lines: 20, shown_lines: 10, truncated: true } } })).meta).toBe("10 行");
    expect(presentToolCall(call("read", { result: { call_id: "c1", text: "content" } })).meta).toBeUndefined();
    expect(presentToolCall(call("browser", { result: { call_id: "c1", text: "partial", details: { action: "batch", ok: false, step_results: [{ action: "click", ok: true }, { action: "fill", ok: false }] } } })).meta).toBe("1/2 步成功");
    expect(toolCallState(call("browser", { result: { call_id: "c1", text: "partial", details: { action: "batch", ok: false } } }))).toBe("error");
    expect(presentToolCall(call("shell_stop", { args: { task_id: "job-4" } }))).toMatchObject({ name: "停止后台命令", target: "job-4" });
    // One shell_task tool now does all three (core-toolsurface): it reads as what it did.
    expect(presentToolCall(call("shell_task", { args: { action: "stop", task_id: "job-4" } }))).toMatchObject({ name: "停止后台命令", target: "job-4", glyph: "background" });
    expect(presentToolCall(call("shell_task", { args: { action: "output", task_id: "job-4" } }))).toMatchObject({ name: "读取后台输出", glyph: "command" });
    expect(presentToolCall(call("shell_task", { args: { action: "list" } }))).toMatchObject({ name: "查看后台命令" });
    // An action it does not know keeps the tool's own name.
    expect(presentToolCall(call("shell_task", { args: { action: "pause" } }))).toMatchObject({ name: "后台命令", glyph: "background" });
  });
  it("names a workspace overview with the folder icon and no synthetic path or count", () => {
    const overview = call("workspace_info", { args: {}, result: { call_id: "c1", text: '{"cwd":".","entries":["docs/"]}' } });
    expect(presentToolCall(overview)).toMatchObject({
      name: "工作区概览", protocolName: "workspace_info", glyph: "list", target: undefined, meta: undefined, state: "done",
    });
    setLocale("en");
    expect(presentToolCall(overview).name).toBe("Workspace overview");
  });
  it("labels shell lookups with the query, exact name or localized overview", () => {
    const lookup = (args: unknown) => presentToolCall(call("shell_describe", {
      args, result: { call_id: "c1", text: '{"commands":[]}' },
    }));
    expect(lookup({ query: "  video tools  " })).toMatchObject({
      name: "查询 Shell 环境", target: "video tools", glyph: "explore", state: "done",
    });
    expect(lookup({ name: "ffmpeg" }).target).toBe("ffmpeg");
    expect(lookup({}).target).toBe("概览");
    setLocale("en");
    expect(lookup({})).toMatchObject({ name: "Query shell environment", target: "Overview" });
  });
  it("says what a write did to the file in lines, with one side left out by the server", () => {
    const write = (details: Record<string, unknown>, extra: Partial<TimelineCall> = {}) => presentToolCall(call("write", { args: { path: "report.md", content: "x" }, result: { call_id: "c", text: "ok", details: { path: "report.md", bytes: 1, created: true, ...details } as never }, ...extra }));
    // A created file: every line is an addition, and the server omits the zero.
    expect(write({ added: 5 })).toMatchObject({ name: "写入", target: "report.md", change: { added: 5, removed: 0 } });
    expect(write({ added: 3, removed: 1 }).change).toEqual({ added: 3, removed: 1 });
    expect(write({ removed: 4 }).change).toEqual({ added: 0, removed: 4 });
    // Nothing recorded, or nothing changed: no count.
    expect(write({}).change).toBeUndefined();
    expect(write({ added: 0, removed: 0 }).change).toBeUndefined();
    // The count is not the row's right-hand label any more.
    expect(write({ added: 5 }).meta ?? "").not.toContain("+5");
    // A step that was never read has none.
    expect(presentToolCall(call("read", { args: { path: "a.txt" } })).change).toBeUndefined();
  });
  it("names a shortcut step by the shortcut's title, from the receipt once there is one, and never by its id", () => {
    const update = (args: Record<string, unknown>, details?: Record<string, unknown>) => presentToolCall(call("shortcut_update", { args, result: details ? { call_id: "c", text: "ok", details: details as never } : undefined, running: !details })).target;
    expect(update({ id: "sc_8f3a", content: "…" })).toBe("更新快捷方式");
    expect(update({ id: "sc_8f3a", title: "周报" })).toBe("更新快捷方式 · 周报");
    expect(update({ id: "sc_8f3a", content: "…" }, { type: "shortcut", action: "update", shortcut: { id: "sc_8f3a", title: "周报模板", content: "…" } })).toBe("更新快捷方式 · 周报模板");
    const rename = presentToolCall(call("shortcut_folder_rename", { args: { id: "folder_1" }, result: { call_id: "c", text: "ok", details: { type: "shortcut", action: "folder_rename", folder: { id: "folder_1", name: "分析" } } as never } })).target;
    expect(rename).toBe("重命名文件夹 · 分析");
  });
  it("says why a command failed in words, and leaves how long it took to the details", () => {
    const failed = presentToolCall(call("bash", { args: { command: "make test" }, result: { call_id: "c", text: "make: *** No rule to make target", duration_ms: 1200, details: { command: "make test", exit_code: 2, duration_ms: 1200 } as never } }));
    expect(failed).toMatchObject({ state: "error", statusLabel: "失败", name: "运行", target: "make test", meta: "退出码 2" });
    // One that worked keeps its time, and has no code to give.
    expect(presentToolCall(call("bash", { args: { command: "ls" }, result: { call_id: "c", text: "a", duration_ms: 2100, details: { command: "ls", exit_code: 0, duration_ms: 2100 } as never } })).meta).toBe("2 秒");
  });
});
