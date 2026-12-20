import { afterEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import type { SubagentFrame } from "@/api/types";
import { subagentSteps, type TimelineCall } from "./timeline";
import { summarizeActivityCalls } from "./runSummary";
import { subagentSummary } from "./subagentSummary";
import { missingToolReason, presentToolCall, toolCallState, toolControlOutcome } from "./toolPresentation";

// Server 24, 12-04: an Agent without bash had its model run `mkdir -p` before
// writing a page. The step was drawn as a failed command in red with
// `Tool "bash" not found` under it, and the work as "1 步失败", which read as a
// fault. The host's receipt (tools/missing_tool.go) now says why the step did
// not run; the page says it in one quiet line and counts it as not executed.

const mkdir = (result: TimelineCall["result"]): TimelineCall => ({
  callId: "mkdir", name: "bash", args: { command: "mkdir -p artifacts/uds-report" }, running: false, orphaned: false, result,
});
const receipt = (reason: string, name = "bash"): TimelineCall["result"] => ({
  call_id: "mkdir", is_error: true, text: `The ${name} tool is not enabled for this Agent, so this call did nothing; …`, details: { missing_tool: reason } as never,
});

setLocale("zh-CN");
afterEach(() => setLocale("zh-CN"));

describe("a call to a tool the conversation does not have", () => {
  it("is one quiet line saying why it was skipped, not a failed command", () => {
    const call = mkdir(receipt("not_enabled"));
    expect(missingToolReason(call)).toBe("not_enabled");
    expect(toolControlOutcome(call)).toBe("missing-tool");
    expect(toolCallState(call)).toBe("done");
    expect(presentToolCall(call)).toEqual({
      glyph: "command", name: "这个 Agent 没开「执行命令」，跳过了这一步", quiet: true,
      target: "mkdir -p artifacts/uds-report", protocolName: "bash", state: "done",
    });
  });

  it("says each reason in its own words, a native tool by the name the page gives it elsewhere", () => {
    expect(presentToolCall(mkdir(receipt("unavailable"))).name).toBe("这次对话用不了「执行命令」，跳过了这一步");
    const retired = { ...mkdir(receipt("retired")), name: "background_task" };
    expect(presentToolCall(retired).name).toBe("「定时与监听」已经停用，跳过了这一步");
    const unknown = { ...mkdir(receipt("unknown")), name: "python" };
    expect(presentToolCall(unknown).name).toBe("没有「python」这个工具，跳过了这一步");
    setLocale("en");
    expect(presentToolCall(mkdir(receipt("not_enabled"))).name).toBe("This Agent doesn’t have “Run command” turned on, so this step was skipped");
  });

  it("reads an old transcript's exact not-found the same way, without guessing why", () => {
    const old = mkdir({ call_id: "mkdir", is_error: true, text: 'Tool "bash" not found' });
    expect(missingToolReason(old)).toBe("unavailable");
    expect(presentToolCall(old)).toMatchObject({ name: "这次对话用不了「执行命令」，跳过了这一步", quiet: true, state: "done" });
    // Only the host's own words for this very call: another tool's failure that
    // mentions a missing tool is that tool's failure.
    const other = { ...mkdir({ call_id: "mkdir", is_error: true, text: 'Tool "write" not found' }) };
    expect(missingToolReason(other)).toBeUndefined();
    expect(toolCallState(other)).toBe("error");
    // A receipt with a reason the page does not know is not read as one.
    expect(missingToolReason(mkdir(receipt("elsewhere")))).toBeUndefined();
    // A result that is not an error is never a skipped step.
    expect(missingToolReason(mkdir({ call_id: "mkdir", text: "ok", details: { missing_tool: "not_enabled" } as never }))).toBeUndefined();
  });

  it("names what the step was for on one short line", () => {
    const script = mkdir(receipt("not_enabled"));
    script.args = { command: "cat > build.sh <<'EOF'\nset -e\nnpm run build\nEOF" };
    expect(presentToolCall(script).target).toBe("cat > build.sh <<'EOF' …");
    script.args = { command: "x".repeat(200) };
    expect(Array.from(presentToolCall(script).target!).length).toBe(80);
  });

  it("is counted as not executed, not as a failure", () => {
    const old = { ...mkdir({ call_id: "old", is_error: true, text: 'Tool "bash" not found' }), callId: "old" };
    const facts = summarizeActivityCalls([mkdir(receipt("not_enabled")), old]);
    expect(facts.failuresObserved).toBe(0);
    expect(facts.notExecuted).toBe(2);
  });

  it("is skipped, not failed, among a subagent's steps (an explore child has no bash)", () => {
    const frames: SubagentFrame[] = [
      { type: "turn_start", turn: 1 },
      { type: "tool_start", turn: 1, call_id: "c1", name: "bash", args: { command: "ls" } },
      { type: "tool_end", turn: 1, call_id: "c1", name: "bash", is_error: true,
        text: "The bash tool is not available in this conversation, so this call did nothing; …", details: { missing_tool: "unavailable" } },
      { type: "tool_start", turn: 1, call_id: "c2", name: "read", args: { path: "a.txt" } },
      { type: "tool_end", turn: 1, call_id: "c2", name: "read", is_error: true, text: "read a.txt: no such file or directory" },
    ];
    const [skipped, failed] = subagentSteps(frames).filter(step => step.kind === "tool");
    expect(skipped).toMatchObject({ skipped: true, bad: false, done: true });
    expect(skipped.detail).toBeUndefined();
    expect(failed).toMatchObject({ bad: true, detail: "失败" });
    expect(failed).not.toHaveProperty("skipped");
    expect(subagentSummary({ running: false, args: { task: "看一下目录", mode: "explore" }, frames }).recordedFailures).toBe(1);
  });
});
