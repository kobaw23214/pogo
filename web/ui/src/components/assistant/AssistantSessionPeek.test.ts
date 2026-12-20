import { describe, expect, it, vi, beforeEach } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
const host = vi.hoisted(() => ({ send: vi.fn() }));
vi.mock("@/api/client", () => ({ api: { inboxSend: host.send } }));
vi.mock("@/agent/conversationInbox", async original => ({ ...await original<typeof import("@/agent/conversationInbox")>(), inboxId: () => "inbox-test" }));
vi.mock("../TaskSessionResult.vue", () => ({ default: { props: ["sessionId", "agentId", "visible", "conversation", "peek", "hideContextRing"], render(this: { sessionId: string; conversation: boolean; peek: boolean }) {
  return h("div", { "data-testid": "peek-body", "data-session-id": this.sessionId, "data-conversation": String(this.conversation), "data-peek": String(this.peek) });
} } }));
import { i18n, setLocale } from "@/i18n";
import AssistantSessionPeek from "./AssistantSessionPeek.vue";

setLocale("zh-CN");
const props = () => ({ agentId: "agent-1", sessionId: "site", title: "做一个天坛网站" });
beforeEach(() => { host.send.mockReset().mockResolvedValue({ accepted: true }); });

describe("a session seen from the assistant window", () => {
  it("shows the live session as an ordinary conversation, with a way back, out and in", async () => {
    const html = await renderToString(createSSRApp({ render: () => h(AssistantSessionPeek, props()) }).use(i18n));
    expect(html).toContain('data-testid="assistant-peek"');
    expect(html).toContain('aria-label="做一个天坛网站"');
    // One row on top: back (an icon with a name), the session's name, the way out.
    expect(html).toMatch(/<button[^>]*class="[^"]*pg-iconbtn[^"]*ap-back[^"]*"[^>]*aria-label="回到会话列表"/);
    expect(html).toMatch(/<h2 class="ap-title"[^>]*>做一个天坛网站<\/h2>/);
    expect(html).toMatch(/data-testid="assistant-peek-expand"[^>]*>(<!--[^>]*-->)*在会话里打开</);
    expect(html).toMatch(/data-testid="peek-body" data-session-id="site" data-conversation data-peek /);
    // One input, and under it what writing there means; the sentence describes the input.
    expect(html).toMatch(/<textarea[^>]*aria-label="对这个会话说一句"[^>]*aria-describedby="ap-hint-site"/);
    expect(html).toMatch(/<p id="ap-hint-site" class="ap-hint"[^>]*>你发言后由你接手，这一轮结束自动交还助理<\/p>/);
    // Like the full composer, the editor sits above its action row.
    expect(html).toMatch(/<textarea[^>]*data-testid="assistant-peek-input"[\s\S]*?<div[^>]*role="toolbar"/);
    for (const control of ["attach-add", "model-picker", "assistant-peek-layout"]) {
      expect(html).toContain(`data-testid="${control}"`);
    }
    const send = html.match(/<button[^>]*data-testid="assistant-peek-send"[^>]*>/)?.[0];
    expect(send).toContain('aria-label="发送"');
    expect(send).toContain('disabled');
    // Nothing is running: no stop button.
    expect(html).not.toContain('data-testid="assistant-peek-stop"');
  });

  it("keeps the conversation visible without a send toolbar for a room viewer", async () => {
    const html = await renderToString(createSSRApp({ render: () => h(AssistantSessionPeek, { ...props(), room: true, roomRole: "viewer" }) }).use(i18n));
    expect(html).toContain('data-testid="peek-body"');
    expect(html).toContain('data-testid="assistant-peek-viewer"');
    expect(html).not.toContain('data-testid="assistant-peek-input"');
  });
});
