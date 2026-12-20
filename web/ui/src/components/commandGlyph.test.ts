import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { Terminal } from "./icons/lineIcons";
import WorkLogGlyph from "./WorkLogGlyph.vue";

describe("the shared command glyph", () => {
  it("draws the same terminal window in the work log, confirmation, citations, sources and the icon family", async () => {
    const source = (file: string) => readFileSync(new URL(file, import.meta.url), "utf8");
    const terminal = source("./blocks/blockGlyphs.ts").match(/^\s*terminal:\s*'([^']*)'/m)?.[1];
    const citation = source("../agent/citeIcons.ts").match(/^\s*command_exec:\s*'([^']*)'/m)?.[1];
    // The confirmation card draws the family's Terminal for a command; the family's is the same window.
    const gate = source("./GateCard.vue").split("\n").find(line => line.includes("summary.icon === 'command'"));
    expect(gate).toContain("<Terminal ");
    for (const drawing of [terminal, citation]) expect(drawing).toBeDefined();
    const work = await renderToString(createSSRApp({ render: () => h(WorkLogGlyph, { kind: "command" }) }));
    const family = await renderToString(createSSRApp({ render: () => h(Terminal) }));
    const drawings = [terminal!, citation!, work, family];
    // What is drawn, without what only says how: a scope id, the family's "the line does not scale".
    const elements = (markup: string) => markup.match(/<(?:rect|path)\b[^>]*>/g)?.map(element => element.replace(/\sdata-v-[\w-]+(?:="")?/g, "").replace(/\svector-effect="[^"]*"/g, "").replace(/\s*\/?>$/, ">"));
    for (const drawing of drawings) {
      expect(drawing.replace(/\svector-effect="[^"]*"/g, "")).toContain('rect x="3" y="4" width="18" height="16" rx="2.5"');
      expect(drawing).toContain('d="m7.5 9.5 2.5 2.5-2.5 2.5"');
      expect(drawing).toContain('d="M12.5 14.5h4"');
      for (const old of ["M5 7l5 5-5 5", "4 17 10 11 4 5", "m4 17 6-6-6-6"]) expect(drawing).not.toContain(old);
      expect(drawing).not.toContain("<polyline");
      expect(elements(drawing)).toEqual(elements(drawings[0]!));
    }
  });
});
