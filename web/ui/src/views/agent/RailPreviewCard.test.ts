import { describe, expect, it } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import RailPreviewCard from "./RailPreviewCard.vue";

const render = (answer?: string) => renderToString(createSSRApp({
  render: () => h(RailPreviewCard, { id: "rail-preview", question: "测试放在哪里？", time: "18:05", answer }),
}));

describe("the rail's answer preview", () => {
  it("renders the question, time, divider and answer as separate parts of one description", async () => {
    const html = await render("放在对应部件旁边，先覆盖用户能看见的行为。");
    expect(html).toContain('id="rail-preview"');
    expect(html).toContain('role="tooltip"');
    expect(html).toMatch(/class="rail-preview-question"[^>]*>测试放在哪里？<\/div>/);
    expect(html).toMatch(/class="rail-preview-time"[^>]*>18:05<\/div>/);
    expect(html).toMatch(/<hr class="rail-preview-divider"/);
    expect(html).toMatch(/class="rail-preview-answer"[^>]*>放在对应部件旁边，先覆盖用户能看见的行为。<\/p>/);
    expect(html.indexOf("rail-preview-divider")).toBeLessThan(html.indexOf("rail-preview-answer"));
  });

  it.each([undefined, "", "  "])("leaves out both the divider and answer when no answer text exists (%s)", async (answer) => {
    const html = await render(answer);
    expect(html).toContain("测试放在哪里？");
    expect(html).not.toContain("rail-preview-divider");
    expect(html).not.toContain("rail-preview-answer");
  });

  it("renders preview text as text rather than answer markup", async () => {
    expect(await render("<script> & 回答")).toContain("&lt;script&gt; &amp; 回答");
  });
});
