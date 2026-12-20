import { beforeEach, describe, expect, it } from "vitest";
import { createSSRApp, h, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import DeletingAgentCard from "./DeletingAgentCard.vue";
import type { DeletingAgent } from "@/agent/platformTypes";

const agent: DeletingAgent = { id: "ag_1", name: "周报助手", color: "#c65d8f", icon: "pen", started_at: "", updated_at: "", running: true, done: 3, steps: 12 };
async function render(props: Record<string, unknown>) {
  return renderToString(createSSRApp({ render: () => h(DeletingAgentCard as Component, props) }).use(i18n));
}
const words = (html: string) => html.replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim();

describe("an Agent being deleted, on My Agents", () => {
  beforeEach(() => setLocale("zh-CN"));

  it("says it is being deleted and how far it got, with nothing to press", async () => {
    const html = await render({ agent });
    expect(words(html)).toBe("周报助手 正在删除 已完成 3/12 步");
    expect(html).toContain('aria-label="周报助手，正在删除"');
    expect(html).not.toContain("deleting-agent-resume");
  });

  it("says where it stopped, in the reader's language, and offers to go on", async () => {
    const stopped = { ...agent, running: false, step: "sessions", done: 5, error: "删除停在「删除会话」：有会话还在回答，请稍后再点一次接着删除" };
    const html = await render({ agent: stopped });
    expect(words(html)).toBe("周报助手 没删完 删除停在「删除会话」：有会话还在回答，请稍后再点一次接着删除 接着删除");
    expect(html).toContain('data-testid="deleting-agent-resume"');
    await setLocale("en");
    expect(words(await render({ agent: stopped }))).toBe("周报助手 Not fully deleted Deletion stopped at “deleting conversations”: A conversation is still answering; continue the deletion again later Continue deleting");
    // Asked to go on: it is being deleted again, until the list says otherwise.
    expect(words(await render({ agent: stopped, busy: true }))).toBe("周报助手 Deleting 5 of 12 steps done");
  });
});
