import { readdirSync, readFileSync, statSync } from "node:fs";
import { describe, expect, it } from "vitest";

/**
 * styles/_press.scss gives a pressed state to controls that are drawn in their
 * own components, by naming their classes in three rules: compact controls
 * give a little, rows and tabs go one step deeper than their hover, links in
 * a control dim. A name in a global rule is a promise about someone else's
 * file: this holds the lists to the components, so renaming a class cannot
 * quietly take its press away.
 */
const root = new URL("../", import.meta.url);
const press = readFileSync(new URL("styles/_press.scss", root), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");

/** Everything that can give an element a class: the components, and the scripts that write markup. */
function sources(dir = ""): string[] {
  return readdirSync(new URL(dir, root)).flatMap((name) => {
    const path = dir + name;
    if (statSync(new URL(path, root)).isDirectory()) return sources(`${path}/`);
    return /\.vue$/.test(name) || (/\.ts$/.test(name) && !/\.test\.ts$/.test(name)) ? [path] : [];
  });
}

const ENABLED = ':where(:not(:disabled, [aria-disabled="true"])):active';
const rules = press.split("}").map((block) => block.trim()).filter(Boolean).map((block) => {
  const [selector, declarations = ""] = block.split("{").map((part) => part.replace(/\s+/g, " ").trim());
  const shape = /^:where\(([^)]*)\)(?::where\(([^()]*(?:\[[^\]]*\][^()]*)*)\))?(:where\(:not\(:disabled, \[aria-disabled="true"\]\)\):active)$/.exec(selector);
  return { selector, declarations, names: (shape?.[1] ?? "").split(",").map((name) => name.trim()).filter(Boolean), only: shape?.[2]?.trim() ?? "", wellFormed: !!shape && shape[3] === ENABLED };
});

describe("the press of hand-drawn controls", () => {
  it("is three rules of no specificity, each on the enabled control while it is pressed", () => {
    expect(rules).toHaveLength(3);
    for (const rule of rules) {
      expect(rule.wellFormed, rule.selector).toBe(true);
      expect(rule.names.length, rule.selector).toBeGreaterThan(5);
      for (const name of rule.names) expect(name, name).toMatch(/^\.[a-z][\w-]*$/);
    }
    // A class has one answer to the press.
    const all = rules.flatMap((rule) => rule.names);
    expect(new Set(all).size).toBe(all.length);
  });

  it("shrinks a compact control with `scale`, which leaves its own transform alone", () => {
    expect(rules[0].declarations).toBe("scale: 0.97;");
    expect(rules[0].only).toBe("");
    expect(rules[0].names).toContain(".rail-btn");
  });

  // 3% off a wide row is a twitch: a row goes one step deeper than its hover instead.
  it("veils a row, a card, a tab or a segment with the ink, and does not shrink it", () => {
    expect(rules[1].declarations).toBe("box-shadow: inset 0 0 0 100vmax var(--pg-press);");
    for (const name of [".srow-open", ".rail-tab", ".pal-row", ".pg-menu__row", ".pg-seg__item", ".pg-tabs__tab"]) expect(rules[1].names, name).toContain(name);
    const tokens = readFileSync(new URL("styles/_tokens.scss", root), "utf8");
    expect(tokens).toMatch(/--pg-press:\s*color-mix\(in srgb, var\(--el-text-color-primary\) \d+%, transparent\);/);
  });

  it("dims a link in a control", () => {
    expect(rules[2].declarations).toBe("opacity: 0.7;");
    expect(rules[2].names).toContain(".cfg-link");
  });

  // Their lists name classes that other things carry too: a table's cell, a diagram's node.
  it("holds the last two to what can be pressed: a button, a link, a pressable role", () => {
    expect(rules[1].only.split(",").map((part) => part.trim())).toEqual(["button", "a", '[role="button"]', '[role="tab"]', '[role="option"]', '[role="radio"]', '[role="menuitem"]', '[role="menuitemradio"]', '[role="menuitemcheckbox"]']);
    expect(rules[2].only.split(",").map((part) => part.trim())).toEqual(["button", "a", '[role="button"]']);
  });

  it("names only classes that a component still gives to something", () => {
    const texts = sources().map((path) => readFileSync(new URL(path, root), "utf8"));
    for (const name of rules.flatMap((rule) => rule.names)) {
      const cls = name.slice(1);
      // In a class attribute, a bound class object or array, or a class list in script.
      const used = new RegExp(`(?:class|:class)=\\\\?"[^"]*(?<![\\w-])${cls}(?![\\w-])|["'\`]${cls}["'\`]`);
      expect(texts.some((text) => used.test(text)), `${name} is in styles/_press.scss but nothing gives it to an element`).toBe(true);
    }
  });
});
