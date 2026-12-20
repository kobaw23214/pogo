import { readdirSync, readFileSync, statSync } from "node:fs";
import { describe, expect, it } from "vitest";

/**
 * The focus ring is one rule for the whole app (styles.scss, ui-details 45):
 *
 *   :focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
 *
 * A component that draws the ring somewhere else — on the card around the
 * button that has focus — writes the same outline there.
 *
 * --pg-ring is not that colour. It is the glow of a text field, a whole
 * box-shadow ("0 0 0 3px …"), and as an outline's colour it makes the
 * declaration invalid: the browser then draws no outline at all, and because
 * the component's rule outranks the app's, the control has no ring. Three
 * places did this — the skill card, the Agent card and the turn rail's rows —
 * and could not be seen to have focus.
 */
const root = new URL("../", import.meta.url);

function stylesheets(dir = ""): string[] {
  return readdirSync(new URL(dir, root)).flatMap((name) => {
    const path = dir + name;
    if (statSync(new URL(path, root)).isDirectory()) return stylesheets(`${path}/`);
    return /\.(vue|scss|css)$/.test(name) ? [path] : [];
  });
}

/** Declarations that use the field's glow where a colour or a line belongs. */
export function ringMisuse(css: string): string[] {
  const plain = css.replace(/\/\*[\s\S]*?\*\//g, "");
  return [...plain.matchAll(/(?<![\w-])(outline(?:-color)?|border(?:-(?:top|right|bottom|left))?(?:-color)?|color|background(?:-color)?)\s*:\s*([^;}]*var\(--pg-ring\)[^;}]*)/g)]
    .map((match) => `${match[1]}: ${match[2].replace(/\s+/g, " ").trim()}`);
}

describe("the focus ring's colour", () => {
  it("finds the glow used as an outline, a border or a colour", () => {
    expect(ringMisuse(".a:focus-visible { outline: 2px solid var(--pg-ring); outline-offset: 2px; }")).toEqual(["outline: 2px solid var(--pg-ring)"]);
    expect(ringMisuse(".a { border-color: var(--pg-ring) }")).toEqual(["border-color: var(--pg-ring)"]);
  });

  it("leaves the glow where it belongs, as a shadow", () => {
    expect(ringMisuse(".a:focus-within { border-color: var(--el-border-color-hover); box-shadow: var(--pg-ring); }")).toEqual([]);
    expect(ringMisuse(".a { box-shadow: var(--el-box-shadow-light), var(--pg-ring); }")).toEqual([]);
    expect(ringMisuse("/* outline: 2px solid var(--pg-ring) */ .a { outline: 2px solid var(--el-color-primary); }")).toEqual([]);
  });

  it("is never the field's glow anywhere in the source", () => {
    const found = stylesheets().flatMap((path) => {
      const source = readFileSync(new URL(path, root), "utf8");
      const css = path.endsWith(".vue") ? source.slice(Math.max(0, source.indexOf("<style"))) : source;
      return ringMisuse(css).map((line) => `${path}: ${line}`);
    });
    // To fix a line this prints: the ring's colour is var(--el-color-primary).
    expect(found).toEqual([]);
  });
});
