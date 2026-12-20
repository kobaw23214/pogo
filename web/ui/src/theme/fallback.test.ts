import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { buildTokens } from "./build";
import { THEME_SEEDS } from "./themes";

/**
 * The boot paint and the live skin are the same Paper.
 *
 * styles.scss opens with a :root block that paints before any script runs; the
 * live skin is then written over it by buildTokens. Both claim to be Paper, and
 * the design boards quote the stylesheet's values — so if the two drift, the
 * app renders one palette, the boards and the first frame show another, and
 * nobody can say which token a hex on a board is. They had drifted: the live
 * fills and lines had gone neutral grey under the stylesheet's warm ones.
 *
 * This reads the block and holds every skin token to it, in both directions.
 */
function rootBlock(source: string): Record<string, string> {
  const start = source.indexOf(":root {");
  const body = source.slice(start + ":root {".length, source.indexOf("\n}", start)).replace(/\/\*[\s\S]*?\*\//g, "");
  const declared: Record<string, string> = {};
  for (const match of body.matchAll(/(--[\w-]+)\s*:\s*([^;]+);/g)) declared[match[1]] = match[2].replace(/\s+/g, " ").trim();
  // A few entries point at a neighbour (the disabled set); follow them.
  const resolve = (value: string): string =>
    value.replace(/var\((--[\w-]+)\)/g, (whole, name: string) => (name in declared ? resolve(declared[name]) : whole));
  return Object.fromEntries(Object.entries(declared).map(([name, value]) => [name, resolve(value)]));
}

// Read from disk: vitest hands a stylesheet import back as an empty string.
const stylesheet = readFileSync(new URL("../styles.scss", import.meta.url), "utf8");

describe("the stylesheet's Paper is the skin's Paper", () => {
  const declared = rootBlock(stylesheet);
  const paper = buildTokens(THEME_SEEDS.find((seed) => seed.id === "paper")!);

  it("finds the block", () => {
    expect(Object.keys(declared).length).toBeGreaterThan(100);
    expect(declared["--el-bg-color-page"]).toBe("#f6f5f2");
  });

  it("declares every token the skin sets, so no first frame meets an empty var()", () => {
    expect(Object.keys(paper).filter((name) => !(name in declared))).toEqual([]);
  });

  it("gives each of them the value the skin gives it", () => {
    const drift = Object.entries(paper)
      .filter(([name, value]) => declared[name] !== value)
      .map(([name, value]) => `${name}: stylesheet ${declared[name]}, skin ${value}`);
    expect(drift).toEqual([]);
  });

  // The values a board is drawn in, by the token that carries each.
  it.each([
    ["--el-bg-color-page", "#f6f5f2"],
    ["--el-fill-color-lighter", "#f7f5f1"],
    ["--el-fill-color-light", "#f2efea"],
    ["--el-fill-color", "#ece8e2"],
    ["--el-fill-color-dark", "#e3ded6"],
    ["--el-border-color-extra-light", "#f1eeea"],
    ["--el-border-color-lighter", "#e9e5df"],
    ["--el-border-color-light", "#e1dcd4"],
    ["--el-border-color", "#d3ccc2"],
    ["--el-border-color-hover", "#b9b1a5"],
    ["--el-text-color-primary", "#22201d"],
    ["--el-text-color-regular", "#46423c"],
    ["--el-text-color-secondary", "#6b655d"],
    ["--el-text-color-placeholder", "#79736a"],
    ["--el-color-primary", "#bd5f3c"],
    ["--pg-accent-text", "#9c4b2d"],
    ["--pg-danger-text", "#a3271b"],
    ["--pg-warning-text", "#8a6113"],
    ["--el-color-danger-light-7", "#edb5ad"],
    ["--pg-solid", "#2b2622"],
    ["--pg-tooltip-bg", "#2b2622"],
  ])("paints %s as the boards' %s", (name, value) => {
    expect(paper[name]).toBe(value);
  });
});
