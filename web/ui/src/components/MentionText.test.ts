import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { ID_INJECTION_KEY, ZINDEX_INJECTION_KEY } from "element-plus";
import { describe, expect, it } from "vitest";
import { i18n, setLocale } from "@/i18n";
import MentionText from "./MentionText.vue";

setLocale("zh-CN");

const render = (text: string) => {
  const app = createSSRApp({ render: () => h(MentionText, { text, agents: ["写作"], members: ["test1"] }) });
  app.provide(ID_INJECTION_KEY, { prefix: 1024, current: 0 });
  app.provide(ZINDEX_INJECTION_KEY, { current: 0 });
  return renderToString(app.use(i18n));
};

describe("mention pills in a sent request", () => {
  it("draws an @Agent as a pill led by the spark on its tile, and keeps the @ for copying", async () => {
    const html = await render("@写作 帮 @test1 写首诗");
    expect(html).toContain('data-testid="mention-agent"');
    // A click on it says whose Agent it is.
    expect(html).toMatch(/class="mention-pill agent[^"]*"[^>]*role="button"[^>]*tabindex="0"/);
    expect(html).toMatch(/class="mention-hidden"[^>]*>@<\/span><span class="mention-spark"[^>]*><svg[^>]*class="agent-mention-icon"/);
    expect(html.replace(/<!--.*?-->/g, "")).toMatch(/<\/svg><\/span>写作<\/span>/);
    expect(html).toContain('data-testid="mention-member"');
    expect(html).toContain(">@test1<");
    expect(html).toContain("帮 ");
  });

  it("leaves text without the room's names as it is", async () => {
    expect((await render("hello @nobody")).replace(/<!--.*?-->/g, "")).toBe("hello @nobody");
  });
});
