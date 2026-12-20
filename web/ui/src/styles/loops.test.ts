import { readdirSync, readFileSync, statSync } from "node:fs";
import { describe, expect, it } from "vitest";

/**
 * Three things may loop (ui-details 31, 32, 33): the breathing dot that means
 * "in progress", a spinner for a wait that ends in a moment, and a skeleton's
 * blocks breathing while the content loads. All are shared keyframes
 * (styles/_motion.scss), so a component that wants one writes
 *
 *   animation: var(--pg-breathe);            the dot, 1.6s
 *   animation: var(--pg-spin);               a spinner, one turn in 0.8s
 *   animation: var(--pg-skeleton);           a skeleton's block, 1.6s
 *
 * and declares no looping animation of its own. There used to be 49 loops on
 * 18 different periods — a sonar ring, pulsing dots, three bouncing dots,
 * spinners, a text sheen, a sliding bar — which is why none of them read as a
 * signal.
 */
const root = new URL("../", import.meta.url);

/** Loops not moved yet, with the reason. Removing an entry declares the file done. */
const LOOP_EXEMPT: Readonly<Record<string, string>> = {
};

function stylesheets(dir = ""): string[] {
  return readdirSync(new URL(dir, root)).flatMap((name) => {
    const path = dir + name;
    if (statSync(new URL(path, root)).isDirectory()) return stylesheets(`${path}/`);
    return /\.(vue|scss|css)$/.test(name) ? [path] : [];
  });
}

/** The looping animations a stylesheet declares that are not one of the shared ones. */
function ownLoops(path: string): string[] {
  const source = readFileSync(new URL(path, root), "utf8");
  const css = (path.endsWith(".vue") ? source.slice(source.indexOf("<style")) : source).replace(/\/\*[\s\S]*?\*\//g, "");
  return [...css.matchAll(/(?<![\w-])animation(?:-name)?\s*:\s*([^;}]+)/g)]
    .map((match) => match[1].replace(/\s+/g, " ").trim())
    .filter((value) => /\binfinite\b/.test(value) && !/^pg-spin\b/.test(value) && !/^pg-breathe\b/.test(value) && !/^pg-skeleton\b/.test(value));
}

describe("what is allowed to loop", () => {
  const files = stylesheets();

  it("is the breathing dot, the spinner and the skeleton's breath, from the shared keyframes", () => {
    const loops = files.filter((path) => !LOOP_EXEMPT[path]).flatMap((path) => ownLoops(path).map((value) => `${path}: animation: ${value}`));
    expect(loops).toEqual([]);
  });

  // 0.8, 0.9 and 1 second, in eight places, until 2026-12-03.
  it("turns every spinner at the one pace: the token, not a period written out", () => {
    const tokens = readFileSync(new URL("styles/_tokens.scss", root), "utf8");
    expect(tokens).toContain("--pg-spin: pg-spin 0.8s linear infinite;");
    const own = files.filter((path) => path !== "styles/_tokens.scss").flatMap((path) => {
      const css = readFileSync(new URL(path, root), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
      return [...css.matchAll(/(?<![\w-])animation(?:-name)?\s*:\s*pg-spin\b[^;}]*/g)].map((match) => `${path}: ${match[0]}`);
    });
    expect(own).toEqual([]);
    const users = files.filter((path) => readFileSync(new URL(path, root), "utf8").includes("var(--pg-spin)"));
    expect(users.length).toBeGreaterThanOrEqual(8);
  });

  it("declares the shared loops once", () => {
    const motion = readFileSync(new URL("styles/_motion.scss", root), "utf8");
    expect(motion.match(/@keyframes pg-breathe\b/g)).toHaveLength(1);
    expect(motion.match(/@keyframes pg-spin\b/g)).toHaveLength(1);
    expect(motion.match(/@keyframes pg-skeleton\b/g)).toHaveLength(1);
    const redeclared = files.filter((path) => path !== "styles/_motion.scss" && /@keyframes pg-(breathe|spin|skeleton)\b/.test(readFileSync(new URL(path, root), "utf8")));
    expect(redeclared).toEqual([]);
  });

  it("lists only files that exist and still loop on their own", () => {
    for (const path of Object.keys(LOOP_EXEMPT)) {
      expect(files, `${path} is exempt but is not a stylesheet under src/`).toContain(path);
      expect(ownLoops(path).length, `${path} no longer loops on its own: remove it from LOOP_EXEMPT`).toBeGreaterThan(0);
    }
  });
});
