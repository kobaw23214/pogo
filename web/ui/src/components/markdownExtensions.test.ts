import { describe, expect, it } from "vitest";
import MarkdownIt from "markdown-it";
import { installMarkdownExtensions, type MarkdownExtensionLabels } from "./markdownExtensions";
import markdownRich from "../i18n/messages/markdownRich";
import { blockGlyphPath } from "./blocks/blockGlyphs";

function engine(labels: Partial<MarkdownExtensionLabels> = {}) {
  const md = new MarkdownIt({ html: false, breaks: true });
  installMarkdownExtensions(md, labels);
  return md;
}

describe("Markdown document extensions", () => {
  it("renders read-only task lists without persisting interaction", () => {
    const html = engine().render("- [x] 已完成\n- [ ] 待处理");
    expect(html).toContain("task-list-item");
    expect(html).toContain("disabled checked");
    expect(html).toContain('aria-label="Not completed"');
    expect(html).not.toContain("[x]");
  });

  it("adds unique heading anchors and a linked table of contents", () => {
    const html = engine().render("[TOC]\n\n## 相同标题\n\n### 相同标题\n\n#### 下级");
    expect(html).toContain('id="相同标题"');
    expect(html).toContain('id="相同标题-2"');
    expect(html).toContain("markdown-toc");
    expect(html).toContain("toc-level-3");
    expect(html).toContain("heading-anchor");
  });

  it("links footnotes in both directions and escapes definition HTML", () => {
    const html = engine().render("正文[^source]\n\n[^source]: 说明 <img src=x onerror=alert(1)>");
    expect(html).toContain('href="#fn-1"');
    expect(html).toContain('href="#fnref-1-1"');
    expect(html).toContain("footnotes");
    expect(html).not.toContain("<img");
  });

  it("renders collapsible details with nested Markdown", () => {
    const html = engine().render(":::details 查看细节\n**折叠内容**\n:::");
    expect(html).toContain("<details");
    expect(html).toContain("<summary>查看细节</summary>");
    expect(html).toContain("<strong>折叠内容</strong>");
  });

  it("keeps the first footnote definition and gives repeated references unique anchors", () => {
    const html = engine().render("一[^a]二[^a]\n\n[^a]: 第一\n[^a]: 第二");
    expect(html).toContain("fnref-1-1");
    expect(html).toContain("fnref-1-2");
    expect(html).toContain("第一");
    expect(html).not.toContain("第二");
  });

  it("does not close a details block on fence markers inside code", () => {
    const html = engine().render(":::details 代码\n```text\n:::\n```\n\n正文\n:::");
    expect(html.match(/<details/g)).toHaveLength(1);
    expect(html).toContain("正文");
    expect(html).toContain("<summary>代码</summary>");
  });

  it("resolves localized labels at render time", () => {
    let english = false;
    const md = new MarkdownIt({ html: false });
    installMarkdownExtensions(md, { toc: () => english ? "Contents" : "目录" });
    expect(md.render("[TOC]\n\n## 标题")).toContain("<strong>目录</strong>");
    english = true;
    expect(md.render("[TOC]\n\n## 标题")).toContain("<strong>Contents</strong>");
  });
});

describe("callouts", () => {
  const chinese = markdownRich.messages["zh-CN"];
  const kinds = [
    ["NOTE", "calloutNote", "说明", "Note", '<circle cx="12" cy="12" r="8"/><path d="M12 11v5.5"/><path d="M12 7.8v.4"/>'],
    ["TIP", "calloutTip", "提示", "Tip", '<path d="M9.5 18h5M10.5 21h3"/><path d="M8.5 14.5a6 6 0 1 1 7 0c-.6.5-1 1.2-1 2h-5c0-.8-.4-1.5-1-2z"/>'],
    ["IMPORTANT", "calloutImportant", "重要", "Important", '<path d="M7 4.5h10A2.5 2.5 0 0 1 19.5 7v6.5A2.5 2.5 0 0 1 17 16h-5l-4 3.5V16H7a2.5 2.5 0 0 1-2.5-2.5V7A2.5 2.5 0 0 1 7 4.5z"/><path d="M12 7.5v3.8"/><path d="M12 13.4v.2"/>'],
    ["WARNING", "calloutWarning", "注意", "Warning", '<path d="M12 4.5l8.5 15h-17z"/><path d="M12 10v4.5"/><path d="M12 17.2v.3"/>'],
    ["CAUTION", "calloutCaution", "警告", "Caution", '<path d="M8.4 3.5h7.2l4.9 4.9v7.2l-4.9 4.9H8.4l-4.9-4.9V8.4z"/><path d="M12 8v4.6"/><path d="M12 15.8v.2"/>'],
  ] as const;

  it("starts the first paragraph with a localized inline label and no extra break", () => {
    const html = engine(chinese).render("> [!TIP]\n> 想继续深挖的话可以告诉我方向。");
    expect(html).toContain('<blockquote class="callout callout-tip">\n<p><span class="callout-label"><svg');
    expect(html).toContain('</svg>提示</span> 想继续深挖的话可以告诉我方向。</p>');
    expect(html).not.toContain("<br>");
    expect(html).not.toContain("[!TIP]");
    expect(html).not.toContain("callout-title");
  });

  it.each(kinds)("renders %s with its localized labels and board 35 icon", (marker, key, zh, en, icon) => {
    for (const [labels, expected] of [[chinese, zh], [markdownRich.messages.en, en]] as const) {
      expect(labels[key]).toBe(expected);
      const html = engine(labels).render(`> [!${marker}]\n> 正文。`);
      expect(html).toContain(`<blockquote class="callout callout-${marker.toLowerCase()}">`);
      expect(html).toContain(`<svg class="callout-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${icon}</svg>${expected}</span> 正文。`);
      expect(html).not.toContain(marker);
      expect(html).not.toContain("<br>");
    }
    expect(engine().render(`> [!${marker}]\n> Body.`)).toContain(`</svg>${en}</span> Body.`);
  });

  it("uses the same bulb drawing as block glyphs", () => {
    const html = engine().render("> [!TIP]\n> Body.");
    expect(html.match(/<svg[^>]*>(.*?)<\/svg>/)?.[1]).toBe(blockGlyphPath("bulb"));
  });

  it.each(["", "  "])("removes the marker break and leading whitespace (%j), keeping later breaks", (trailing) => {
    const html = engine(chinese).render(`> [!TIP]${trailing}\n>   **想继续深挖**的话可以告诉我方向。\n> 第二行。`);
    expect(html).toContain('</svg>提示</span> <strong>想继续深挖</strong>的话可以告诉我方向。<br>\n第二行。');
    expect(html.match(/<br>/g)).toHaveLength(1);
  });

  it("recognizes lowercase markers", () => {
    expect(engine(chinese).render("> [!tip]\n> 正文。")).toContain('</svg>提示</span> 正文。');
  });

  it("leaves unknown markers as ordinary quotes", () => {
    const html = engine().render("> [!OTHER]\n> 正文。");
    expect(html).toContain("<blockquote>\n<p>[!OTHER]<br>\n正文。</p>");
    expect(html).not.toContain("callout");
  });

  it.each(["", "\n> - 列表项", "\n>\n> - 列表项", "\n> ```text\n> code\n> ```", "\n>\n> ```text\n> code\n> ```"])("keeps a label-only paragraph before another block (%j)", (body) => {
    const html = engine(chinese).render(`> [!TIP]${body}`);
    expect(html).toContain('</svg>提示</span> </p>');
    expect(html).not.toContain("<br>");
    if (body.includes("列表项")) expect(html).toContain("<li>列表项</li>");
    if (body.includes("code")) expect(html).toContain('<pre><code class="language-text">code\n</code></pre>');
  });

  it("escapes localized label text and resolves it again on each render", () => {
    let label = '<b>提示</b> & "更多"';
    const md = engine({ calloutTip: () => label });
    expect(md.render("> [!TIP]\n> 正文。")).toContain('</svg>&lt;b&gt;提示&lt;/b&gt; &amp; &quot;更多&quot;</span> 正文。');
    label = "Tip";
    expect(md.render("> [!TIP]\n> 正文。")).toContain('</svg>Tip</span> 正文。');
  });
});
