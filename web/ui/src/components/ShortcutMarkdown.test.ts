import { describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, h, ref } from "vue";
import { renderToString } from "vue/server-renderer";
import type { MessageInputPart } from "@/api/types";
import { inputPartsText } from "@/agent/shortcutStructure";
vi.mock("vue-i18n", () => ({ useI18n: () => ({ t: (key: string) => key }) }));
vi.mock("@/i18n", () => ({ gt: (key: string) => key }));
vi.mock("@/agent/useCitePopover", () => ({ useCitePopover: () => ({ bindRoot() {}, card: ref(null), cardId: "test-citation", dismissCard() {}, cancelHide() {}, scheduleHide() {}, onCardBlur() {}, onLocate() {}, canLocate: false, canOpenFile: false, onOpenFile() {}, positionCard() {} }) }));
vi.mock("@/agent/useInlineCiteFavicons", () => ({ useInlineCiteFavicons() {} }));
vi.mock("./CodeBlock.vue", () => ({ default: defineComponent({ props: ["code", "lang", "uncollapsed", "lineNumbers"], setup: props => () => h("pre", { "data-language": props.lang, "data-uncollapsed": String(!!props.uncollapsed), "data-line-numbers": String(!!props.lineNumbers) }, props.code) }) }));
vi.mock("./MermaidDiagram.vue", () => ({ default: defineComponent({ setup: () => () => h("div", { "data-diagram": "mermaid" }) }) }));
vi.mock("./EChartsDiagram.vue", () => ({ default: defineComponent({ setup: () => () => h("div", { "data-diagram": "echarts" }) }) }));
vi.mock("./ShortcutLanguageSelect.vue", () => ({ default: defineComponent({ setup: () => () => h("span") }) }));
vi.mock("./OrderedMessageContent.vue", () => ({ default: defineComponent({ props: ["blocks", "parseSkill"], setup: props => () => h("span", { "data-reference": true, "data-parse-skill": String(props.parseSkill) }, JSON.stringify(props.blocks)) }) }));
import MarkdownView from "./MarkdownView.vue";
import AnswerText from "./AnswerText.vue";
import ShortcutContent from "./ShortcutContent.vue";
import ShortcutDetails from "./ShortcutDetails.vue";
import { loadMath } from "./markdownMath";
async function render(component: object, props: Record<string, unknown>) { return renderToString(createSSRApp({ render: () => h(component, props) })); }

describe("Markdown shortcut display", () => {
  it("renders actual headings, formatting, lists and tables through the shared safe Markdown renderer", async () => {
    const source = "## 数据说明\n\n**重点**与`字段`\n\n- 第一项\n- 第二项\n\n| 名称 | 值 |\n| --- | --- |\n| 数据库 | example |";
    const html = await render(ShortcutContent, { content: source, language: "markdown" });
    expect(html).toMatch(/<h2 id="数据说明"[^>]*>数据说明/); expect(html).toContain('class="heading-anchor"'); expect(html).toContain("<strong>重点</strong>");
    expect(html).toContain("<code>字段</code>"); expect(html).toContain("<ul>"); expect(html).toContain("<table>");
    expect(html).not.toContain('data-language="markdown"');
    expect(source).toContain("## 数据说明");
  });
  it("keeps code languages literal without converting stored text", async () => {
    for (const language of ["sql", "yml", "bash", "properties"]) {
      const html = await render(ShortcutContent, { content: "# 保留原文\nkey=value", language });
      expect(html).toContain(`data-language="${language}"`); expect(html).toContain("# 保留原文"); expect(html).not.toContain("<h1>");
    }
  });
  it.each([undefined, "", "text", "markdown"])("uses passive answer Markdown and math for prose language %s, with or without parts", async language => {
    await loadMath();
    const content = "**说明**\n下一行\n\n$$\\mathrm{Attention}(Q,K,V) = \\frac{QK^T}{\\sqrt{d_k}}V$$\n\n行内 $x^2$";
    for (const structured of [false, true]) {
      const parts: MessageInputPart[] | undefined = structured ? [{ type: "text", text: content }] : undefined;
      const before = JSON.stringify(parts);
      const html = await render(ShortcutContent, { content, language, parts });
      expect(html).toContain('class="katex"'); expect(html).not.toContain("$$");
      expect(html).toContain("<strong>说明</strong><br>"); expect(html).toContain("下一行");
      expect(html).toContain("answer shortcut-markdown"); expect(html).not.toContain('data-language="text"');
      expect(JSON.stringify(parts)).toBe(before);
    }
  });
  it("renders formulas in the reference card details, including a nested default-language card", async () => {
    await loadMath();
    const content = "$$x^2$$";
    for (const structured of [false, true]) {
      const html = await render(ShortcutDetails, { title: "引用资料", content, ...(structured ? { parts: [{ type: "text", text: content }, { type: "shortcut", shortcut_id: "child", title: "内层", text: "$$y^2$$" }] } : {}) });
      expect(html).toContain('class="katex"'); expect(html).not.toContain("$$");
      if (structured) { expect(html).toContain('data-reference-kind="shortcut"'); expect(html.match(/class="katex"/g)).toHaveLength(2); }
    }
  });
  it("keeps SQL formulas literal in details and structured text", async () => {
    const content = "SELECT $$x^2$$, '$y$';";
    for (const structured of [false, true]) {
      const html = await render(ShortcutDetails, { title: "SQL", content, language: "sql", ...(structured ? { parts: [{ type: "text", text: content }] } : {}) });
      expect(html).toContain('data-language="sql"'); expect(html).toContain("$$x^2$$"); expect(html).not.toContain('class="katex"');
    }
  });
  it("uses the same Markdown rule in card/information details and preserves ordered nested reference contents", async () => {
    const parts: MessageInputPart[] = [
      { type: "text", text: "## 前文\n\n**开始**" },
      { type: "file", path: "uploads/资料.csv" },
      { type: "text", text: "## 后文" },
      { type: "skill", name: "office" },
      { type: "shortcut", shortcut_id: "child", title: "嵌套资料", text: "### 嵌套标题\n\n**内容**", language: "markdown" },
    ];
    const before = JSON.stringify(parts), raw = inputPartsText(parts);
    const html = await render(ShortcutDetails, { title: "有序资料", content: raw, language: "markdown", parts });
    const markers = ['<h2 id="前文" class="md-h2">前文', "资料.csv", '<h2 id="后文" class="md-h2">后文', "office", '<h3 id="嵌套标题" class="md-h3">嵌套标题'];
    let previous = -1; for (const marker of markers) { const index = html.indexOf(marker); expect(index).toBeGreaterThan(previous); previous = index; }
    expect(html).toContain('data-parse-skill="false"'); expect(html).toContain("<strong>内容</strong>");
    expect(JSON.stringify(parts)).toBe(before); expect(inputPartsText(parts)).toBe(raw);
  });
});

describe("Passive Markdown boundary and default compatibility", () => {
  const source = '![remote](https://example.invalid/private.png)\n\n[网站](https://example.invalid/) [1](#cite:S1)\n\n<script>alert(1)</script>\n\n```mermaid\ngraph TD; A-->B\n```\n\n```echarts\n{"series":[]}\n```\n\n```bash\necho preserved\n```';
  it("does not mount diagrams, load images, create citation actions or interpret raw HTML in passive materials", async () => {
    const html = await render(MarkdownView, { source, passive: true, fileLinks: true });
    expect(html).not.toContain("<img"); expect(html).not.toContain("<script>"); expect(html).toContain("&lt;script&gt;");
    expect(html).toContain('class="markdown-image-alt">remote</span>');
    expect(html).not.toContain("data-markdown-image-preview");
    expect(html).not.toContain("data-diagram"); expect(html).not.toContain("data-cite-anchor"); expect(html).not.toContain("data-workspace-file");
    expect(html).toContain('target="_blank" rel="noopener noreferrer"');
    for (const language of ["mermaid", "echarts", "bash"]) expect(html).toContain(`data-language="${language}" data-uncollapsed="true" data-line-numbers="false"`);
    expect(html).toContain("echo preserved");
  });
  it("preserves ordinary answer images, diagrams, citation anchors and code behavior when passive is omitted", async () => {
    const html = await render(MarkdownView, { source });
    expect(html).toContain('<img src="https://example.invalid/private.png"');
    expect(html).toContain('class="markdown-image"'); expect(html).toContain('data-markdown-image-preview="true"'); expect(html).toContain('tabindex="0"');
    expect(html).toContain('data-diagram="mermaid"'); expect(html).toContain('data-diagram="echarts"');
    expect(html).toContain('data-cite-anchor="0"');
    expect(html).toContain('data-language="bash" data-uncollapsed="false" data-line-numbers="true"');
  });
  it("reuses the answer typography wrapper while forwarding passive safety only for saved materials", async () => {
    const passive = await render(AnswerText, { source, passive: true });
    expect(passive).toContain('class="markdown-view answer"');
    expect(passive).not.toContain("<img"); expect(passive).not.toContain("data-diagram"); expect(passive).not.toContain("data-cite-anchor");
    const answer = await render(AnswerText, { source });
    expect(answer).toContain('<img src="https://example.invalid/private.png"');
    expect(answer).toContain('data-diagram="mermaid"'); expect(answer).toContain('data-cite-anchor="0"');
  });
  it("keeps unsafe markdown URI schemes inert and escapes image-alt HTML", async () => {
    const html = await render(MarkdownView, { source: '[x](javascript:alert(1))\n\n![<img onerror=alert(1)>](https://example.invalid/a)', passive: true });
    expect(html).not.toContain('href="javascript:'); expect(html).not.toContain("<img"); expect(html).toContain("&lt;img onerror=alert(1)&gt;");
  });
});

describe("HTML Artifact Markdown segments", () => {
  const source = '```html-preview\n{"path":"artifacts/app.html","title":"Demo"}\n```';
  it("mounts an artifact only after the active answer settles", async () => {
    const html = await render(MarkdownView, { source });
    expect(html).toContain('class="html-artifact'); expect(html).toContain("Demo"); expect(html).toContain("htmlArtifact.unavailable");
    const streaming = await render(MarkdownView, { source, streaming: true });
    // While the answer is written it holds its place in a frame (ui-details 14).
    expect(streaming).not.toContain('class="html-artifact'); expect(streaming).toContain("contentBlock.generating");
  });
  it("keeps passive metadata and ordinary HTML fences as inert source code", async () => {
    const passive = await render(MarkdownView, { source, passive: true });
    expect(passive).not.toContain('class="html-artifact');
    expect(passive).toContain('data-language="html-preview" data-uncollapsed="true"');
    const code = await render(MarkdownView, { source: '```html\n<script>alert(1)</script>\n```' });
    expect(code).not.toContain('class="html-artifact'); expect(code).not.toContain("<script>");
    expect(code).toContain('data-language="html"'); expect(code).toContain("&lt;script&gt;");
  });
});

describe("Managed website Markdown segments", () => {
  const source = '```web-preview\n{"service_id":"ws_example","title":"Demo site"}\n```';
  it("renders a scoped website card only after streaming completes", async () => {
    const html = await render(MarkdownView, { source });
    expect(html).toContain('data-testid="web-artifact"'); expect(html).toContain("webArtifact.unavailable");
    expect(html).not.toContain("iframe");
    const streaming = await render(MarkdownView, { source, streaming: true });
    expect(streaming).not.toContain('data-testid="web-artifact"'); expect(streaming).toContain("contentBlock.generating");
  });
  it("leaves shared/passive website metadata as inert code", async () => {
    const passive = await render(MarkdownView, { source, passive: true });
    expect(passive).not.toContain('data-testid="web-artifact"'); expect(passive).not.toContain("iframe");
    expect(passive).toContain('data-language="web-preview" data-uncollapsed="true"');
  });
});
