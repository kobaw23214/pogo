import { describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, h } from "vue";
import { renderToString } from "vue/server-renderer";
import type { TimelineCall } from "@/agent/timeline";
import { i18n, setLocale } from "@/i18n";
vi.mock("./CodeBlock.vue", () => ({ default: defineComponent({ props: ["code"], setup: props => () => h("pre", props.code) }) }));
import ToolCall from "./ToolCall.vue";
import SubagentStepRow from "./tools/SubagentStepRow.vue";

setLocale("zh-CN");
// What the page shows: the template's own comments (which quote "失败") left out.
const render = async (call: TimelineCall, layered = true) =>
  (await renderToString(createSSRApp({ render: () => h(ToolCall, { call, runActive: false, layered }) }).use(i18n))).replace(/<!--[\s\S]*?-->/g, "");
const said = "The bash tool is not enabled for this Agent, so this call did nothing; do not call it again unless it appears among your tools.";
const skipped: TimelineCall = {
  callId: "mkdir", name: "bash", args: { command: "mkdir -p artifacts/uds-report" }, running: false, orphaned: false,
  result: { call_id: "mkdir", is_error: true, text: said, details: { missing_tool: "not_enabled" } },
};

// Server 24, 12-04: the step was a red "运行 mkdir … 失败" with `Tool "bash" not found` under it.
describe("a step skipped for a tool the conversation does not have", () => {
  it("is one quiet line in the opened work: no failure, nothing to open, not the model's text", async () => {
    const html = await render(skipped);
    expect(html).toContain("这个 Agent 没开「执行命令」，跳过了这一步");
    expect(html).toContain("mkdir -p artifacts/uds-report");
    expect(html).toContain('data-tool-state="done"');
    expect(html).toContain("quiet");
    expect(html).not.toContain("失败");
    expect(html).not.toContain('data-testid="step-failure-reason"');
    expect(html).not.toContain("aria-expanded");
    expect(html).not.toContain(said);
    expect(html).not.toContain("not found");
  });

  it("shows no body where a card opens its details at once", async () => {
    const html = await render(skipped, false);
    expect(html).toContain("这个 Agent 没开「执行命令」，跳过了这一步");
    expect(html).not.toContain(said);
    expect(html).not.toContain("<pre");
  });

  it("draws an old transcript's bare not-found the same way", async () => {
    const html = await render({ ...skipped, result: { call_id: "mkdir", is_error: true, text: 'Tool "bash" not found' } });
    expect(html).toContain("这次对话用不了「执行命令」，跳过了这一步");
    expect(html).not.toContain("失败");
    expect(html).not.toContain("Tool &quot;bash&quot; not found");
  });

  it("is the same quiet line among a subagent's steps, with no red box of the model's text", async () => {
    const step = { kind: "tool" as const, label: "bash", name: "bash", callId: "c1", done: true, skipped: true, bad: false,
      args: { command: "ls" }, text: "The bash tool is not available in this conversation, so this call did nothing; …", details: { missing_tool: "unavailable" as const } };
    const html = (await renderToString(createSSRApp({ render: () => h(SubagentStepRow, { step, open: false }) }).use(i18n))).replace(/<!--[\s\S]*?-->/g, "");
    expect(html).toContain("这次对话用不了「执行命令」，跳过了这一步");
    expect(html).not.toContain("error-text");
    expect(html).not.toContain("failed");
    expect(html).not.toContain("this call did nothing");
    expect(html).not.toContain("aria-expanded");
  });
});
