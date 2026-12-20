import { describe, expect, it } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import type { CiteSource } from "@/api/types";
import { i18n, setLocale } from "@/i18n";
import SourcesPanel from "./SourcesPanel.vue";

const source = (label: string): CiteSource => ({
  label, type: "file", title: `${label}.md`, locator: `${label}.md`,
  call_id: `tool-${label}`, excerpt: "原始资料", hash: label, ts: 1,
});

async function panel(sources: CiteSource[], text = "甲[1](#cite:S1)，乙[2](#cite:S2)。") {
  setLocale("zh-CN");
  return renderToString(createSSRApp({
    render: () => h(SourcesPanel, { sources, text }),
  }).use(i18n));
}

describe("the sources tag below an answer", () => {
  it("keeps the closed button's name and controls while adding the touch target", async () => {
    const html = await panel([source("S1"), source("S2")]);
    const button = html.match(/(<button\b[^>]*>)([\s\S]*?)<\/button>/);
    expect(button).not.toBeNull();
    const attrs = button![1];
    const classes = attrs.match(/\bclass="([^"]*)"/)?.[1].split(/\s+/) ?? [];
    expect(classes).toEqual(expect.arrayContaining(["trigger", "pg-tap"]));
    expect(attrs).toContain('aria-expanded="false"');
    expect(attrs).toMatch(/\baria-controls="[^"]+"/);
    expect(button![2]).toMatch(/^\s*<span\b[^>]*>来源<\/span>\s*<span\b[^>]*class="count"[^>]*>2<\/span>/);
  });

  it("names what an answer that cites nothing consulted as consulted, not as its sources", async () => {
    const html = await panel([source("S1"), source("S2"), source("S3")], "甲。乙。");
    const button = html.match(/(<button\b[^>]*>)([\s\S]*?)<\/button>/);
    expect(button![2]).toMatch(/^\s*<span\b[^>]*>查阅材料<\/span>\s*<span\b[^>]*class="count"[^>]*>3<\/span>/);
    // An answer that cites some of them keeps "来源" for what it cites.
    const cited = await panel([source("S1"), source("S2"), source("S3")], "甲[1](#cite:S1)。");
    expect(cited.match(/(<button\b[^>]*>)([\s\S]*?)<\/button>/)![2]).toMatch(/^\s*<span\b[^>]*>来源<\/span>\s*<span\b[^>]*class="count"[^>]*>1<\/span>/);
  });

  it("renders nothing when there are no sources", async () => {
    expect(await panel([])).toBe("<!---->");
  });
});
