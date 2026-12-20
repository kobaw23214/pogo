import { describe, expect, it } from "vitest";
import { createSSRApp, defineComponent, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import TaskNotice from "@/components/TaskNotice.vue";
import { parseTaskNotification } from "./timeline";
import { delegatedMessage } from "./assistantDelegated";
import { superAssistantPath, superItemState, superWorkPath, type SuperWorkItem } from "@/api/superAssistant";

setLocale("zh-CN");

// A notice as web/super_assistant_work.go writes it.
const notice = (status: string) => [
  "<task-notification>",
  "[SYSTEM NOTIFICATION - NOT USER INPUT] A work item's run completed. Tell the user in one or two sentences what was done and by which Agent.",
  "Work item: s3", `Title: ${JSON.stringify("写周报")}`, `Agent: ${JSON.stringify("写作")}`, "Agent id: ag_0123abcd",
  "Conversation: 20261111T130000Z-1a2b", `Status: ${status}`, "Run ended: completed",
  "The summary is the last answer in the item's conversation.", `Summary: ${JSON.stringify("写好了 notes/weekly.md")}`,
  "</task-notification>",
].join("\n");

const ElIcon = defineComponent((_, { slots }) => () => h("i", slots.default?.()));
const render = (text: string) =>
  renderToString(createSSRApp({ render: () => h(TaskNotice, { text }) }).use(i18n).component("ElIcon", ElIcon));

describe("the account assistant's hand-offs", () => {
  it("reads which Agent did the work and where it ran", () => {
    const parsed = parseTaskNotification(notice("done"));
    expect(parsed).toMatchObject({ id: "s3", kind: "work", workStatus: "done", brief: "写周报", result: "写好了 notes/weekly.md",
      workAgent: "写作", workAgentId: "ag_0123abcd", workSession: "20261111T130000Z-1a2b" });
  });

  it("names the Agent on the card, never the words meant for the model", async () => {
    const html = await render(notice("done"));
    expect(html).toContain('data-notice-kind="work"');
    expect(html).toContain("交给 写作");
    expect(html).toContain("写周报");
    for (const hidden of ["SYSTEM NOTIFICATION", "Work item:", "Agent id:", "Conversation:"]) expect(html).not.toContain(hidden);
  });

  it("signs its briefs and follow-ups in the conversation that does the work", () => {
    const brief = delegatedMessage("brief-s3", "写周报\n\n（助理转来的任务 s3：用户在助理那里交代了这件事，请在这个会话里完成。）\n\n## 目标\n写 notes/weekly.md");
    expect(brief).toMatchObject({ kind: "brief", workId: "s3", title: "写周报" });
    expect(delegatedMessage("followup-s3-1", "【助理转来的提问】进度如何？")).toMatchObject({ kind: "followup", workId: "s3" });
    expect(delegatedMessage("brief-x3", "写周报")).toBeNull();
  });

  it("states an item the way its list shows it", () => {
    const item = (over: Partial<SuperWorkItem>): SuperWorkItem => ({ id: "s1", title: "t", agent_id: "ag_1", agent_name: "写作", worker_session_id: "sid", state: "open", ...over });
    expect(superItemState(item({ live: "running" }))).toBe("running");
    expect(superItemState(item({ live: "waiting" }))).toBe("waiting");
    expect(superItemState(item({}))).toBe("open");
    expect(superItemState(item({ state: "done", live: "running" }))).toBe("done");
  });

  it("opens its own page on the plain chat surface and the work in the Agent's own page", () => {
    expect(superAssistantPath("ag_s", "sid1")).toBe("/a/ag_s?c=sid1");
    expect(superWorkPath("ag_w", "sid2")).toBe("/manage/agents/ag_w/chat?c=sid2");
  });
});
