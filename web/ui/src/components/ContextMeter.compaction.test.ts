import { afterEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, effectScope, h, reactive, type ComputedRef } from "vue";
import { renderToString } from "@vue/server-renderer";
import type { CompactionView, ContextMessage, Message, ToolResult } from "@/api/types";
import ContextMeter from "./ContextMeter.vue";
import { contextUsageWindow } from "@/agent/contextUsage";

vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), useSSRContext: () => ({ modules: new Set() }) }));
vi.mock("vue-i18n", async original => { const { ref } = await import("vue"); return { ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: (key: string) => key, te: () => false, locale: ref("zh-CN") }) }; });

const visibleMessages: Message[] = [
  { id: "old-user", role: "user", content: [{ type: "text", text: "old question" }] },
  { id: "old-assistant", role: "assistant", content: [{ type: "tool_use", id: "old-call", name: "read", input: { path: "old.txt" } }] },
];
const visibleResults: Record<string, ToolResult> = { "old-call": { call_id: "old-call", name: "read", text: "removed tool result" } };
const contextMessages: ContextMessage[] = [{ role: "user", content: [{ type: "text", text: "compressed summary" }] }];
const latestCompaction: CompactionView = { id: "c1", after: 2, ts: 100, summary: "compressed summary", before: 115, before_tokens: 10000, after_tokens: 500 };
const props = () => ({ used: 10500, estimated: true, window: 100000, overhead: 10000, messages: visibleMessages, results: visibleResults, contextMessages, latestCompaction });

interface Controller {
  raw: ComputedRef<{ user: number; assistant: number; tools: number }>;
  compactionStatus: ComputedRef<{ current: boolean; text: string } | null>;
  alreadyCompacted: ComputedRef<boolean>;
}
const scopes: ReturnType<typeof effectScope>[] = [];
afterEach(() => { scopes.splice(0).forEach(scope => scope.stop()); });
function mount(overrides: Record<string, unknown> = {}): Controller {
  const scope = effectScope(); scopes.push(scope);
  return scope.run(() => (ContextMeter as unknown as { setup(props: unknown, context: unknown): Controller }).setup(reactive({ ...props(), ...overrides }), { emit: vi.fn(), expose() {} }))!;
}
async function render(overrides: Record<string, unknown> = {}) {
  const app = createSSRApp(ContextMeter, { ...props(), ...overrides });
  app.component("el-popover", defineComponent({ setup(_, { slots }) { return () => h("div", [slots.reference?.(), slots.default?.()]); } }));
  app.component("el-icon", defineComponent({ setup(_, { slots }) { return () => h("i", slots.default?.()); } }));
  return renderToString(app);
}

describe("compacted context breakdown", () => {
  it.each([
    { run: { context_window: 1000000, working_window: 200000 }, window: "200k", fraction: 0.5 },
    { run: { context_window: 1000000 }, window: "1M", fraction: 0.1 },
  ])("the meter ring and label use the same resolved budget: $run", async ({ run, window, fraction }) => {
    const html = await render({ used: 100000, window: contextUsageWindow(run) });
    expect(html).toContain(`100.0k / ${window}`);
    const dash = html.match(/class="arc"[^>]*stroke-dasharray="([\d.]+) ([\d.]+)"/);
    expect(dash).not.toBeNull();
    expect(Number(dash![1]) / Number(dash![2])).toBeCloseTo(fraction);
  });
  it("uses the model-facing summary instead of counting removed visible tool results", () => {
    const controller = mount();
    // The summary is what the model reads now; the tool results it replaced are not counted.
    expect(controller.raw.value.user).toBeGreaterThan(0);
    expect(controller.raw.value.tools).toBe(0);
    expect(controller.compactionStatus.value?.current).toBe(true);
    expect(controller.alreadyCompacted.value).toBe(true);
  });
  it("shows the estimated compacted total and status without obsolete tool-output advice", async () => {
    const html = await render();
    // The head says the share first, then the numbers (ui-details 26).
    expect(html).toMatch(/data-testid="context-total"[^>]*>~10\.5k \/ /);
    expect(html).toContain("contextMeter.compact.statusCurrent");
    expect(html).toContain("contextMeter.compact.currentAdvice");
    expect(html).toContain("contextMeter.compact.doneLabel");
    expect(html).not.toContain("contextMeter.advice.toolsPost");
  });
  it("marks an earlier compaction as historical once new conversation arrives", async () => {
    const controller = mount({
      messages: [...visibleMessages, { id: "new-user", role: "user", content: [{ type: "text", text: "new question" }] }],
      contextMessages: [...contextMessages, { role: "user", content: [{ type: "text", text: "new question" }] }],
    });
    expect(controller.compactionStatus.value?.current).toBe(false);
    expect(controller.alreadyCompacted.value).toBe(false);
    const html = await render({
      messages: [...visibleMessages, { id: "new-user", role: "user", content: [{ type: "text", text: "new question" }] }],
      contextMessages: [...contextMessages, { role: "user", content: [{ type: "text", text: "new question" }] }],
    });
    expect(html).toContain("contextMeter.compact.statusPrevious");
    expect(html).toContain("contextMeter.compact.label");
  });
});
