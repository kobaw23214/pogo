import { describe, expect, it } from "vitest";
import { createSSRApp, defineComponent, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import TaskNotice from "./TaskNotice.vue";

setLocale("zh-CN");
const work = (id: string, status: string, title: string, summary: string) => [
  "<task-notification>",
  "[SYSTEM NOTIFICATION - NOT USER INPUT] A work item's run completed. Tell the user in one or two sentences what was done.",
  `Work item: ${id}`, `Title: ${JSON.stringify(title)}`, `Status: ${status}`, "Run ended: completed",
  "The summary is the last answer in the item's conversation.", `Summary: ${JSON.stringify(summary)}`,
  "</task-notification>",
].join("\n");
// The app registers Element Plus globally; the chevron's el-icon gets a stub.
const ElIcon = defineComponent((_, { slots }) => () => h("i", slots.default?.()));
const render = (text: string) =>
  renderToString(createSSRApp({ render: () => h(TaskNotice, { text }) }).use(i18n).component("ElIcon", ElIcon));

describe("work item notices in the assistant window", () => {
  it("shows one quiet line per notice, never the words meant for the model", async () => {
    const html = await render(`${work("w1", "done", "写周报", "写好了")}\n${work("w2", "needs_user", "选格式", "需要你决定：用哪种？")}`);
    expect(html.match(/data-notice-kind="work"/g)).toHaveLength(2);
    expect(html).toContain("会话完成");
    expect(html).toContain("写周报");
    expect(html).toContain("会话需要你决定");
    expect(html).toContain("选格式");
    expect(html).toMatch(/class="(ask tn|tn ask)"/);
    for (const hidden of ["SYSTEM NOTIFICATION", "Work item:", "Tell the user"]) expect(html).not.toContain(hidden);
  });

  it("shows a notice it cannot read as one line, its text behind the details", async () => {
    const html = await render("<task-notification>\nsomething else\n</task-notification>");
    expect(html).toContain('data-notice-kind="other"');
    expect(html).toContain("内部通知");
    expect(html).toContain("技术详情");
    expect(html).not.toContain("something else");
  });

  it("shows a late answer to an optional question as what was answered, not its JSON", async () => {
    const answer = `<task-notification>${JSON.stringify({ kind: "user_input_answer", request_id: "uir_1", call_id: "c1", questions: [{ id: "q", question: "用哪种格式？" }], answers: { q: ["Markdown"] }, note: "This is the user's answer to the earlier optional question, not an execution approval." })}</task-notification>`;
    const html = await render(answer);
    expect(html).toContain('data-notice-kind="answer"');
    expect(html).toContain("你回答了之前的问题");
    expect(html).toContain("Markdown");
    for (const hidden of ["request_id", "user_input_answer", "not an execution approval"]) expect(html).not.toContain(hidden);
  });
});
