import { readFileSync } from "node:fs";
import { describe, expect, it, vi } from "vitest";
import { setLocale } from "@/i18n";
import DockArea from "./DockArea.vue";
import { attr, renderWithWords, textOf } from "./markupTesting";

/**
 * The empty "浏览器与终端" sheet: a card for the browser and one for the
 * terminal, each the whole of it a button — the mark on its base, the name,
 * and a line that says what it opens.
 *
 * What a reader hears as the button's name is the name alone; the line is the
 * button's description. People and scripts find these buttons by their name
 * ("终端", exactly: scripts/trial/offline-audit.cjs), as they could before the
 * line was there.
 */
setLocale("zh-CN");
const store = new Map<string, string>();
vi.stubGlobal("localStorage", {
  getItem: (key: string) => store.get(key) ?? null,
  setItem: (key: string, value: string) => void store.set(key, String(value)),
  removeItem: (key: string) => void store.delete(key),
});

async function emptyHub(): Promise<string> {
  const html = await renderWithWords(DockArea, {
    active: "hub", tabs: [], panels: [], activeTab: null, liveTabs: {}, maximized: false, items: [], sessionId: "s1", agentId: "a1",
  });
  const start = html.indexOf('<div class="hub-empty">');
  expect(start, "the empty sheet is drawn").toBeGreaterThan(-1);
  return html.slice(start);
}

/** The text of the element with this id. */
function textById(html: string, id: string | undefined): string {
  expect(id, "an id to point at").toBeTruthy();
  const at = html.indexOf(` id="${id}"`);
  expect(at, `an element with id ${id}`).toBeGreaterThan(-1);
  const open = html.lastIndexOf("<", at);
  const tag = /^<(\w+)/.exec(html.slice(open))![1];
  return textOf(html.slice(open, html.indexOf(`</${tag}>`, at)));
}

describe("the empty browser-and-terminal sheet", () => {
  it("offers the browser and the terminal as two buttons named by their names alone", async () => {
    const html = await emptyHub();
    const tiles = [...html.matchAll(/<button\b[^>]*class="tile"[^>]*>/g)].map((match) => match[0]);
    expect(tiles).toHaveLength(2);
    expect(tiles.map((tag) => attr(tag, "type"))).toEqual(["button", "button"]);
    expect(tiles.map((tag) => textById(html, attr(tag, "aria-labelledby")))).toEqual(["打开远程浏览器", "终端"]);
    expect(tiles.map((tag) => textById(html, attr(tag, "aria-describedby")))).toEqual(["打开网页和内网系统", "在工作区里运行命令"]);
  });

  it("draws each mark on its base, hidden from a reader, bigger than the old 20px", async () => {
    const html = await emptyHub();
    const marks = [...html.matchAll(/<span class="tile-mark" aria-hidden="true"><svg\b[^>]*>/g)].map((match) => match[0]);
    expect(marks).toHaveLength(2);
    for (const svg of marks) expect(Number(attr(svg, "width"))).toBeGreaterThanOrEqual(24);
  });

  it("leads with what opens here, then says where else things come from", async () => {
    const html = await emptyHub();
    expect(textOf(html.slice(0, html.indexOf("</p>")))).toBe("在这里打开网页或终端。 从对话里打开的网页和文件也会出现在这里。");
    expect(html).toContain('<span class="hub-empty-lead">在这里打开网页或终端。</span>');
  });

  it("lifts a card under the pointer only where motion is welcome", () => {
    const dock = readFileSync(new URL("./DockArea.vue", import.meta.url), "utf8");
    expect(dock).toMatch(/\.tile \{[\s\S]*?&:hover \{[\s\S]*?translate: 0 -1px;/);
    const reduced = /@media \(prefers-reduced-motion: reduce\) \{([\s\S]*?)\n\}/.exec(dock.slice(dock.indexOf(".tile {")));
    expect(reduced?.[1]).toMatch(/\.tile:hover[^{]*\{\s*translate: none;/);
  });
});
