import { createSSRApp, h, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
import { describe, expect, it } from "vitest";
import { Model, Send, Server, Stop } from "@/components/icons/lineIcons";
import * as family from "./lineIcons";
import { ICON_STROKE } from "./stroke";

/**
 * The family's line is 1.5 pixels at any size (./stroke.ts): the <svg> states
 * the width, and every stroked shape states that it does not scale —
 * vector-effect is not inherited, so the svg cannot say it for them.
 */
const draw = (icon: Component) => renderToString(createSSRApp({ render: () => h(icon) }));
const shapes = (markup: string) => [...markup.matchAll(/<(path|circle|rect)\b([^>]*)>/g)].map(([, tag, attrs]) => ({ tag, attrs }));
const filled = (attrs: string) => /\bstroke="none"/.test(attrs) || /\bfill="currentColor"/.test(attrs);

describe("the family's line", () => {
  const icons = Object.entries(family) as [string, Component][];

  it("is drawn by every icon of the family", async () => {
    expect(icons.length).toBeGreaterThan(60);
    for (const [name, icon] of icons) {
      const markup = await draw(icon);
      const svg = /^<svg\b[^>]*>/.exec(markup)?.[0] ?? "";
      expect(svg, name).toContain(`stroke-width="${ICON_STROKE}"`);
      expect(svg, name).toContain('viewBox="0 0 24 24"');
      expect(svg, name).toContain('stroke="currentColor"');
      const drawn = shapes(markup);
      expect(drawn.length, name).toBeGreaterThan(0);
      for (const shape of drawn) {
        if (filled(shape.attrs)) expect(shape.attrs, `${name} ${shape.tag}`).not.toContain("vector-effect");
        else expect(shape.attrs, `${name} ${shape.tag}`).toContain('vector-effect="non-scaling-stroke"');
      }
    }
  });

  // A filled mark has no stroke to keep from scaling: it grows and shrinks with its icon.
  it("leaves a filled mark as it is", async () => {
    const dots = shapes(await draw(family.MoreFilled));
    expect(dots.length).toBe(3);
    for (const dot of dots) expect(filled(dot.attrs)).toBe(true);
    expect(await draw(Stop)).not.toContain("vector-effect");
  });

  it("is drawn by the conversation page's icons and the Web services panel's too", async () => {
    for (const icon of [Model, Send, Server]) {
      const markup = await draw(icon);
      expect(markup).toContain(`stroke-width="${ICON_STROKE}"`);
      const drawn = shapes(markup);
      expect(drawn.length).toBeGreaterThan(0);
      for (const shape of drawn) expect(shape.attrs, shape.tag).toContain('vector-effect="non-scaling-stroke"');
    }
  });

  // The chip of the model has a rect drawn by its caller: it takes the line as the paths do.
  it("gives the line to a shape an icon adds by hand", async () => {
    const rect = shapes(await draw(Model)).find((shape) => shape.tag === "rect");
    expect(rect?.attrs).toContain('vector-effect="non-scaling-stroke"');
  });
});
