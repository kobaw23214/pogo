import { describe, expect, it, vi } from "vitest";
import { createSSRApp, h, ref, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
vi.mock("vue-i18n", () => ({ useI18n: () => ({ t: (key: string) => key }) }));
vi.mock("@/i18n", () => ({ gt: (key: string) => key }));
vi.mock("@/agent/useCitePopover", () => ({ useCitePopover: () => ({ bindRoot() {}, card: ref(null), cardId: "test-citation", dismissCard() {}, cancelHide() {}, scheduleHide() {}, onCardBlur() {}, onLocate() {}, canLocate: false, canOpenFile: false, onOpenFile() {}, positionCard() {} }) }));
vi.mock("@/agent/useInlineCiteFavicons", () => ({ useInlineCiteFavicons() {} }));
import MarkdownView from "./MarkdownView.vue";

const render = (props: Record<string, unknown>) => renderToString(createSSRApp({ render: () => h(MarkdownView as Component, props) }));
const source = "# 结论\n\n## 依据\n\n#### 细节\n\n###### 最深";

describe("headings in an answer, in the page's outline", () => {
  it("start under the turn's h2 and keep the look of what was written", async () => {
    const html = await render({ source, headingBase: 3 });
    expect(html).toMatch(/<h3[^>]*class="md-h1"[^>]*>结论/);
    expect(html).toMatch(/<h4[^>]*class="md-h2"[^>]*>依据/);
    expect(html).toMatch(/<h6[^>]*class="md-h4"[^>]*>细节/);
    // Nothing goes past h6.
    expect(html).toMatch(/<h6[^>]*class="md-h6"[^>]*>最深/);
    expect(html).not.toMatch(/<h[12][\s>]/);
    // The anchor closes the same element it opened.
    expect(html).toMatch(/结论<a class="heading-anchor"[^>]*>#<\/a><\/h3>/);
  });

  it("move by the answer's own top level, so an answer that starts at ## skips none", async () => {
    const html = await render({ source: "## 结论\n\n### 依据\n\n### 细节", headingBase: 3 });
    expect(html).toMatch(/<h3[^>]*class="md-h2"[^>]*>结论/);
    expect(html).toMatch(/<h4[^>]*class="md-h3"[^>]*>依据/);
    expect(html).not.toMatch(/<h[56][\s>]/);
  });

  it("stay as written elsewhere", async () => {
    const html = await render({ source });
    expect(html).toMatch(/<h1[^>]*>结论/);
    expect(html).not.toContain("md-h1");
  });
});
