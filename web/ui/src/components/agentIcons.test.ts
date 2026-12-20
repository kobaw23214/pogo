import { readFileSync } from "node:fs";
import { createSSRApp, h, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
import { describe, expect, it } from "vitest";
import { messageCatalogs, type MessageTree } from "@/i18n";
import { SUPPORTED_LOCALES } from "@/i18n/locales";
import { AGENT_ICONS, AGENT_ICON_COLUMNS, DEFAULT_AGENT_ICON, agentIconDrawing, isAgentIcon } from "./agentIcons";
import * as family from "./icons/lineIcons";
import { ICON_STROKE } from "./icons/stroke";

const draw = (icon: Component) => renderToString(createSSRApp({ render: () => h(icon) }));
const shapes = (markup: string) => [...markup.matchAll(/<(path|circle|rect)\b([^>]*)>/g)].map(([, tag, attrs]) => ({ tag, attrs }));
const filled = (attrs: string) => /\bstroke="none"/.test(attrs);

/** A Go string list as written in web/studio_look.go. */
function goList(name: string): string[] {
  const source = readFileSync(new URL("../../../studio_look.go", import.meta.url), "utf8");
  const body = new RegExp(`var ${name} = \\[\\]string\\{([^}]*)\\}`).exec(source)?.[1] ?? "";
  return [...body.matchAll(/"([^"]*)"/g)].map((match) => match[1]!);
}

describe("an Agent's marks", () => {
  it("are thirty, six to a row, the first row the six there were before 2026-12-04", () => {
    expect(AGENT_ICONS).toHaveLength(30);
    expect(new Set(AGENT_ICONS).size).toBe(30);
    expect(AGENT_ICONS.length % AGENT_ICON_COLUMNS).toBe(0);
    expect(AGENT_ICONS.slice(0, 6)).toEqual(["spark", "search", "pen", "code", "compass", "chart"]);
    expect(DEFAULT_AGENT_ICON).toBe("spark");
  });

  it("are the names the server keeps, in the same order", () => {
    expect(goList("studioAgentIcons")).toEqual([...AGENT_ICONS]);
  });

  it("each draw something with the family's line: 1.5 pixels at any size, round, unfilled", async () => {
    for (const name of AGENT_ICONS) {
      const markup = await draw(agentIconDrawing(name));
      const svg = /^<svg\b[^>]*>/.exec(markup)?.[0] ?? "";
      expect(svg, name).toContain(`stroke-width="${ICON_STROKE}"`);
      expect(svg, name).toContain('viewBox="0 0 24 24"');
      expect(svg, name).toContain('fill="none"');
      expect(svg, name).toContain('stroke-linecap="round"');
      const drawn = shapes(markup);
      expect(drawn.length, name).toBeGreaterThan(0);
      // Filled: only the spark's dot, one of the five exceptions of board 02.
      for (const shape of drawn) {
        if (filled(shape.attrs)) expect(name).toBe("spark");
        else expect(shape.attrs, `${name} ${shape.tag}`).toContain('vector-effect="non-scaling-stroke"');
      }
    }
  });

  it("draw the first six as AgentAvatar.vue drew them", async () => {
    const was: Record<string, string[]> = {
      spark: ['d="M12 4.2c.55 3.9 2 5.35 5.9 5.9-3.9.55-5.35 2-5.9 5.9-.55-3.9-2-5.35-5.9-5.9 3.9-.55 5.35-2 5.9-5.9Z"', 'cx="18.6" cy="5.6" r="1.15"'],
      search: ['cx="11" cy="11" r="6.2"', 'd="m15.7 15.7 4.1 4.1"'],
      pen: ['d="M4.8 19.2 5.9 15 15.7 5.2a2.05 2.05 0 0 1 2.9 0l.2.2a2.05 2.05 0 0 1 0 2.9L9 18.1l-4.2 1.1Z"', 'd="m13.9 7 3.1 3.1"'],
      code: ['d="m8.6 8.2-4 3.8 4 3.8"', 'd="m15.4 8.2 4 3.8-4 3.8"', 'd="M13.1 5.6 10.9 18.4"'],
      compass: ['cx="12" cy="12" r="8.1"', 'd="m14.9 9.1-1.6 4.2-4.2 1.6 1.6-4.2 4.2-1.6Z"'],
      chart: ['d="M4.5 19.5h15"', 'd="M8 16.5v-4"', 'd="M12 16.5V8.5"', 'd="M16 16.5v-6.5"'],
    };
    for (const [name, parts] of Object.entries(was)) {
      const markup = await draw(agentIconDrawing(name));
      expect(shapes(markup)).toHaveLength(parts.length);
      for (const part of parts) expect(markup, name).toContain(part);
    }
  });

  // One meaning, one drawing (docs/design/icons, board 04): a mail on a tile is the mail of a menu.
  it("are the family's own drawings for the other twenty-four", async () => {
    const same: Record<string, Component> = {
      file: family.Document, table: family.Table, mail: family.Mail, message: family.Chat, calendar: family.Calendar, translate: family.Translate,
      database: family.Database, server: family.Server, terminal: family.Terminal, network: family.Network, globe: family.Globe, bolt: family.Lightning,
      shield: family.Shield, lock: family.Lock, bug: family.Bug, lab: family.Lab, tool: family.Tool, money: family.Money,
      image: family.Picture, music: family.Music, video: family.Video, map: family.Places, cart: family.Shopping, heart: family.Care,
    };
    expect(Object.keys(same).sort()).toEqual(AGENT_ICONS.slice(6).sort());
    for (const [name, icon] of Object.entries(same)) expect(agentIconDrawing(name), name).toBe(icon);
  });

  it("are thirty different drawings", async () => {
    const drawn = await Promise.all(AGENT_ICONS.map((name) => draw(agentIconDrawing(name)).then((markup) => shapes(markup).map((shape) => shape.attrs).join("|"))));
    expect(new Set(drawn).size).toBe(30);
  });

  it("draw a name this page does not know as the spark", () => {
    for (const unknown of ["robot", "", "Spark", "ui_nothing", "__proto__", "constructor"]) {
      expect(isAgentIcon(unknown), unknown).toBe(false);
      expect(agentIconDrawing(unknown), unknown).toBe(agentIconDrawing("spark"));
    }
  });
});

describe("the names under an Agent's marks", () => {
  const icons = (locale: string) => ((((messageCatalogs[locale as keyof typeof messageCatalogs] as MessageTree).agentEditor as MessageTree).appearance as MessageTree).icons as Record<string, string>);

  it("are there in every language, for exactly the thirty", () => {
    for (const locale of SUPPORTED_LOCALES) expect(Object.keys(icons(locale)).sort(), locale).toEqual([...AGENT_ICONS].sort());
  });

  // A tile leaves a name 53px at 390 wide. The names were measured in the app's font in a browser
  // (12-04: the widest is "Kompass" at 51.4); this only keeps a new name from being plainly too long:
  // about nine Latin letters, or four wide characters.
  it("fit under a tile in every language", () => {
    const width = (text: string) => [...text].reduce((sum, ch) => sum + (/[ᄀ-ᇿ　-鿿가-힯＀-￯]/u.test(ch) ? 1 : 0.45), 0);
    const long: string[] = [];
    for (const locale of SUPPORTED_LOCALES) {
      for (const [name, label] of Object.entries(icons(locale))) if (!label.trim() || width(label) > 4.1) long.push(`${locale}:${name}=${label}`);
    }
    expect(long).toEqual([]);
  });

  // The picker of an opening card has its own words for the six; these were written for an Agent.
  it("name the pen as writing, not as something being written", () => {
    expect(icons("zh-TW").pen).toBe("寫作");
    expect(icons("ja").pen).toBe("執筆");
    expect(icons("de").pen).toBe("Texte");
  });
});
