import { readdirSync, readFileSync, statSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { ICON_STROKE } from "@/components/icons/stroke";

/**
 * styles/_icons.scss draws every line icon with one line: 1.5 pixels wide at
 * any size. It is a global rule about svgs it has never seen, so it has to be
 * exactly as strong as it means to be — strong enough to replace what an svg
 * says of itself in attributes, weak enough that a component's own rule (a
 * meter's ring, a spinner) wins without a fight. These hold it to that.
 */
const root = new URL("../", import.meta.url);
const sheet = readFileSync(new URL("styles/_icons.scss", root), "utf8").replace(/\/\/[^\n]*\n/g, "\n");

function files(dir = "", ext = ".vue"): string[] {
  return readdirSync(new URL(dir, root)).flatMap((name) => {
    const path = dir + name;
    if (statSync(new URL(path, root)).isDirectory()) return name === "node_modules" ? [] : files(`${path}/`, ext);
    return name.endsWith(ext) ? [path] : [];
  });
}

describe("the line of every line icon", () => {
  // The sheet is a list of shapes ($shapes), then one rule. Its selectors use #{$shapes}, so the
  // rule's own brace is the one that opens the declarations.
  const open = sheet.indexOf("{\n  vector-effect");
  const selectors = sheet.slice(sheet.lastIndexOf(";", open) + 1, open).split(/,\s*\n/).map((selector) => selector.trim()).filter(Boolean);
  const declarations = sheet.slice(open + 1, sheet.indexOf("}", open));

  it("is one rule: the stroke does not scale, and is the family's width in pixels", () => {
    expect(open, "the rule's shape").toBeGreaterThan(0);
    expect(declarations.replace(/\s+/g, " ").trim()).toBe(`vector-effect: non-scaling-stroke; stroke-width: ${ICON_STROKE}px;`);
    expect(ICON_STROKE).toBe(1.5);
    // Nothing after it.
    expect(sheet.slice(sheet.indexOf("}", open) + 1).trim()).toBe("");
  });

  // An svg with no fill whose stroke is the text colour; a shape of an unfilled
  // svg that takes the text colour itself; a shape that says both of itself
  // (an iconify body, the starter icons).
  it("recognises a line icon by how one is written, three ways", () => {
    expect(selectors).toEqual([
      ':where(svg[fill="none"][stroke="currentColor"]) :where(#{$shapes})',
      ':where(svg[fill="none"]) :where(:is(#{$shapes})[stroke="currentColor"])',
      ':where(:is(#{$shapes})[fill="none"][stroke="currentColor"])',
    ]);
    expect(sheet).toContain('$shapes: "path, circle, rect, line, polyline, polygon, ellipse";');
  });

  // Zero specificity: every part of every selector is inside :where().
  it("has no specificity, so any rule a component writes for its own svg wins", () => {
    for (const selector of selectors) {
      let depth = 0;
      let outside = "";
      for (let i = 0; i < selector.length; i++) {
        if (selector.startsWith(":where(", i) && depth === 0) { depth = 1; i += ":where(".length - 1; continue; }
        if (depth > 0) { if (selector[i] === "(") depth++; else if (selector[i] === ")") depth--; continue; }
        outside += selector[i];
      }
      expect(outside.trim(), selector).toBe("");
    }
  });

  // What is not an icon opts out in its own file: a ring whose width is part
  // of its reading and whose dashes are measured along the path.
  it("leaves the meter of the token icon alone", () => {
    const token = readFileSync(new URL("components/CommandTokenIcon.vue", root), "utf8");
    expect(token).toMatch(/\.command-token-icon circle \{ vector-effect: none; stroke-width: 2\.3; \}/);
  });

  // A dashed or measured stroke inside an svg the rule recognises would have
  // its dashes counted in screen pixels. Every such svg is listed here with
  // what was done about it; a new one has to be looked at.
  it("knows every dashed or measured stroke it could reach", () => {
    const reached = files().filter((path) => {
      const source = readFileSync(new URL(path, root), "utf8");
      return [...source.matchAll(/<svg\b[^>]*>[\s\S]*?<\/svg>/g)].some(([svg]) => {
        const open = /<svg\b[^>]*>/.exec(svg)![0];
        const recognised = (/fill="none"/.test(open) && /stroke="currentColor"/.test(open)) || /<(?:path|circle|rect|line|polyline|polygon|ellipse)\b[^>]*fill="none"[^>]*stroke="currentColor"/.test(svg) || (/fill="none"/.test(open) && /<(?:path|circle|rect|line|polyline|polygon|ellipse)\b[^>]*stroke="currentColor"/.test(svg));
        return recognised && /stroke-dasharray|pathLength/.test(svg);
      });
    });
    expect(reached.sort()).toEqual([
      // The ring opts out (above).
      "components/CommandTokenIcon.vue",
      // A dotted circle for "not known yet": its dashes are written in pixels (2 2).
      "components/GateCard.vue",
    ]);
  });
});
