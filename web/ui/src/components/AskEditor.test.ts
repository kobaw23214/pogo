import { describe, expect, it } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import AskEditor from "./AskEditor.vue";

const render = (props: Record<string, unknown>) => renderToString(createSSRApp({ render: () => h(AskEditor, { text: "帮我评估一下这个工作区", turns: 2, ...props }) }).use(i18n));

describe("a message edited where it stands", () => {
  it("holds the text, says what sending replaces, and offers Cancel and Send", async () => {
    setLocale("zh-CN");
    const html = await render({});
    expect(html).toMatch(/<textarea[^>]*aria-label="编辑这条消息"[^>]*>帮我评估一下这个工作区<\/textarea>/);
    expect(html).toContain("发送后，这条之后的 2 轮对话会被替换");
    expect(html).toMatch(/aria-describedby="([^"]+)"[\s\S]*id="\1"/);
    expect(html).toContain(">取消<");
    expect(html).toMatch(/发送\s*<kbd class="enter"[^>]*>↵<\/kbd>/);
  });

  it("counts the turns in the reader's language", async () => {
    setLocale("en");
    expect(await render({ turns: 1 })).toContain("Sending replaces the 1 turn from here");
    expect(await render({ turns: 3 })).toContain("Sending replaces the 3 turns from here");
    setLocale("zh-CN");
  });
});
