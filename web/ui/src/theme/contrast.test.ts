import { describe, expect, it } from "vitest";
import { buildTokens, CONTROL_CONTRAST, contrast, legible, TEXT_CONTRAST } from "./build";
import { mix } from "./color";
import { THEME_SEEDS } from "./themes";

/**
 * Text contrast, skin by skin (ui-details 11).
 *
 * Four kinds of text are small type on every page: body text (primary and
 * regular), secondary text, placeholder text, and a semantic colour used as
 * text. Each has to read at WCAG's 4.5:1 on the surfaces it actually rests on,
 * on every skin — a palette that is comfortable on its own canvas is not
 * automatically comfortable for a 12px label on its chrome.
 *
 * The surfaces mirror build.ts: the canvas, the chrome, the overlay, and a row
 * at rest in a tinted block, hovered, and selected. Placeholder text is only
 * ever inside an input, so it is measured on the canvas.
 */
const NEUTRAL = [
  "--el-bg-color",
  "--el-bg-color-page",
  "--el-bg-color-overlay",
  "--el-fill-color-lighter",
  "--el-fill-color-light",
  "--el-fill-color",
  "--pg-chrome-hover",
  "--pg-chrome-active",
] as const;

const BODY = ["--el-text-color-primary", "--el-text-color-regular", "--el-text-color-secondary"] as const;

/** A semantic colour used as text, and the wash it is also read on. */
const SEMANTIC_TEXT = [
  ["--pg-accent-text", "--pg-accent-wash"],
  ["--pg-success-text", "--el-color-success-light-9"],
  ["--pg-warning-text", "--el-color-warning-light-9"],
  ["--pg-danger-text", "--el-color-danger-light-9"],
] as const;

const weakest = (tokens: Record<string, string>, text: string, surfaces: readonly string[]) =>
  Math.min(...surfaces.map((surface) => contrast(tokens[text], tokens[surface])));

describe("text contrast on every skin", () => {
  it.each(THEME_SEEDS)("$id: body and secondary text read at 4.5:1 on every surface", (seed) => {
    const tokens = buildTokens(seed);
    for (const text of BODY) {
      for (const surface of NEUTRAL) {
        expect(contrast(tokens[text], tokens[surface]), `${seed.id} ${text} on ${surface}`).toBeGreaterThanOrEqual(TEXT_CONTRAST);
      }
    }
  });

  it.each(THEME_SEEDS)("$id: placeholder text reads at 4.5:1 inside an input", (seed) => {
    const tokens = buildTokens(seed);
    expect(contrast(tokens["--el-text-color-placeholder"], tokens["--el-fill-color-blank"])).toBeGreaterThanOrEqual(TEXT_CONTRAST);
    expect(contrast(tokens["--el-text-color-placeholder"], tokens["--el-bg-color"])).toBeGreaterThanOrEqual(TEXT_CONTRAST);
  });

  it.each(THEME_SEEDS)("$id: the accent and the status colours read at 4.5:1 as text", (seed) => {
    const tokens = buildTokens(seed);
    for (const [text, wash] of SEMANTIC_TEXT) {
      for (const surface of [...NEUTRAL, wash]) {
        expect(contrast(tokens[text], tokens[surface]), `${seed.id} ${text} on ${surface}`).toBeGreaterThanOrEqual(TEXT_CONTRAST);
      }
    }
  });

  // A corrected skin must not come out as one grey: each level stays louder
  // than the one below it, on its hardest surface.
  it.each(THEME_SEEDS)("$id: keeps primary above regular above secondary above placeholder", (seed) => {
    const tokens = buildTokens(seed);
    const [primary, regular, secondary] = BODY.map((text) => weakest(tokens, text, NEUTRAL));
    expect(primary).toBeGreaterThan(regular);
    expect(regular).toBeGreaterThan(secondary);
    const canvas = ["--el-bg-color"];
    expect(weakest(tokens, "--el-text-color-secondary", canvas)).toBeGreaterThanOrEqual(
      weakest(tokens, "--el-text-color-placeholder", canvas),
    );
  });
});

describe("the correction is the least that works", () => {
  it("uses the design board's values on Paper", () => {
    const paper = buildTokens(THEME_SEEDS.find((seed) => seed.id === "paper")!);
    expect(paper["--el-text-color-primary"]).toBe("#22201d");
    expect(paper["--el-text-color-secondary"]).toBe("#6b655d");
    expect(paper["--el-text-color-placeholder"]).toBe("#79736a");
    expect(paper["--pg-accent-text"]).toBe("#9c4b2d");
    // The board's own figures: 5.3:1 on the chrome, 4.7:1 and 6.1:1 on white.
    expect(contrast("#6b655d", "#f6f5f2")).toBeCloseTo(5.3, 1);
    expect(contrast("#79736a", "#ffffff")).toBeCloseTo(4.7, 1);
    expect(contrast("#9c4b2d", "#ffffff")).toBeCloseTo(6.1, 1);
    // What they replaced, and why.
    expect(contrast("#79736a", "#f6f5f2")).toBeLessThan(TEXT_CONTRAST);
    expect(contrast("#a9a29a", "#ffffff")).toBeLessThan(3);
    expect(contrast("#bd5f3c", "#ffffff")).toBeLessThan(TEXT_CONTRAST);
  });

  it("leaves Graphite's secondary text alone, which already passed", () => {
    const seed = THEME_SEEDS.find((entry) => entry.id === "graphite")!;
    expect(buildTokens(seed)["--el-text-color-secondary"]).toBe(seed.muted);
  });

  it("does not move a level that already reads on every surface", () => {
    for (const seed of THEME_SEEDS) {
      const tokens = buildTokens(seed);
      const surfaces = NEUTRAL.map((surface) => tokens[surface]);
      const passes = (color: string) => surfaces.every((surface) => contrast(color, surface) >= TEXT_CONTRAST);
      const stated = (name: string, derived: string) => seed.authored?.[name] ?? derived;
      if (!passes(seed.muted)) continue;
      // Nothing below moved, so nothing above has a reason to.
      expect(tokens["--el-text-color-secondary"], seed.id).toBe(seed.muted);
      expect(tokens["--el-text-color-regular"], seed.id).toBe(stated("--el-text-color-regular", mix(seed.ink, seed.canvas, 0.15)));
      expect(tokens["--el-text-color-primary"], seed.id).toBe(seed.ink);
    }
  });

  it("stops at the threshold instead of overshooting", () => {
    for (const seed of THEME_SEEDS) {
      const tokens = buildTokens(seed);
      const surfaces = NEUTRAL.map((surface) => tokens[surface]);
      const floor = (color: string) => Math.min(...surfaces.map((surface) => contrast(color, surface)));
      if (tokens["--el-text-color-secondary"] !== seed.muted) {
        // One 1/255 step past 4.5:1 is at most a few hundredths of a ratio.
        expect(floor(tokens["--el-text-color-secondary"]), seed.id).toBeLessThan(TEXT_CONTRAST + 0.15);
      }
      const placeholder = mix(seed.muted, seed.canvas, 0.3);
      if (!seed.authored?.["--el-text-color-placeholder"] && tokens["--el-text-color-placeholder"] !== placeholder) {
        expect(contrast(tokens["--el-text-color-placeholder"], seed.canvas), seed.id).toBeLessThan(TEXT_CONTRAST + 0.15);
      }
    }
  });

  it("keeps the surfaces themselves exactly as the palette gives them", () => {
    for (const seed of THEME_SEEDS) {
      const tokens = buildTokens(seed);
      expect(tokens["--el-bg-color"]).toBe(seed.canvas);
      expect(tokens["--el-bg-color-page"]).toBe(seed.page);
      expect(tokens["--el-fill-color"]).toBe(seed.authored?.["--el-fill-color"] ?? mix(seed.canvas, seed.ink, 0.09));
      expect(tokens["--el-color-primary"]).toBe(seed.accent);
    }
  });

  it("only lets a skin state tokens the builder knows", () => {
    const paper = THEME_SEEDS.find((seed) => seed.id === "paper")!;
    expect(() => buildTokens({ ...paper, authored: { "--el-fil-color": "#ffffff" } })).toThrow(/unknown token/);
    // Only the house skin is drawn by hand; every other skin is derived.
    expect(THEME_SEEDS.filter((seed) => seed.authored).map((seed) => seed.id)).toEqual(["paper"]);
  });
});

describe("a row on the chrome", () => {
  // The current module of a rail is drawn as a fill on the chrome. A fill
  // mixed from the canvas can land on the chrome's own colour — it did on
  // Solarized and Everforest, when those shipped, and would on any skin whose
  // chrome is a shade under its canvas — so these two are mixed from the chrome.
  it.each(THEME_SEEDS)("$id: the current row can be told from the chrome around it", (seed) => {
    const tokens = buildTokens(seed);
    expect(contrast(tokens["--pg-chrome-active"], seed.page), seed.id).toBeGreaterThanOrEqual(1.08);
    expect(contrast(tokens["--pg-chrome-active"], seed.page)).toBeGreaterThan(contrast(tokens["--pg-chrome-hover"], seed.page));
  });

  it("is the board's two fills on Paper", () => {
    const paper = buildTokens(THEME_SEEDS.find((seed) => seed.id === "paper")!);
    expect(paper["--pg-chrome-active"]).toBe("#ece8e2");
    expect(paper["--pg-chrome-hover"]).toBe("#f2efea");
  });
});

describe("legible", () => {
  it("returns the colour itself when it already passes", () => {
    expect(legible("#22201d", ["#ffffff", "#f6f5f2"])).toBe("#22201d");
  });

  it("darkens on a light surface and lightens on a dark one", () => {
    const onLight = legible("#a9a29a", ["#ffffff"]);
    expect(contrast(onLight, "#ffffff")).toBeGreaterThanOrEqual(TEXT_CONTRAST);
    expect(contrast(onLight, "#000000")).toBeLessThan(contrast("#a9a29a", "#000000"));
    const onDark = legible("#565f89", ["#1a1b26"]);
    expect(contrast(onDark, "#1a1b26")).toBeGreaterThanOrEqual(TEXT_CONTRAST);
    expect(contrast(onDark, "#ffffff")).toBeLessThan(contrast("#565f89", "#ffffff"));
  });

  it("honours a higher target", () => {
    expect(contrast(legible("#79736a", ["#ffffff"], 7), "#ffffff")).toBeGreaterThanOrEqual(7);
  });

  it("falls back to the stronger extreme when no colour can pass on both surfaces", () => {
    // Mid-grey against both black and white cannot reach 4.5:1 on each.
    const result = legible("#808080", ["#000000", "#ffffff"], 15);
    expect(["#000000", "#ffffff"]).toContain(result);
  });
});

describe("the affirmative solid", () => {
  // The boards' rule (ui-details 12): the solid is the ink, and the accent is
  // spent on what is live. Paper and Graphite are the boards' own skins.
  it("is the ink on the house pair, and never its accent", () => {
    for (const seed of THEME_SEEDS.filter((entry) => entry.id === "paper" || entry.id === "graphite")) {
      const tokens = buildTokens(seed);
      expect(seed.solid, seed.id).toBeUndefined();
      expect(tokens["--pg-solid"], seed.id).not.toBe(seed.accent);
      expect(contrast(tokens["--pg-solid"], seed.ink), `${seed.id} solid against its ink`).toBeLessThan(1.3);
    }
  });

  // A skin built on two opposite hues spends the accent here: it is half of
  // what the skin is, and the solid is where it is seen at rest.
  it("is the accent on a skin built as a pair", () => {
    const pairs = THEME_SEEDS.filter((entry) => entry.id !== "paper" && entry.id !== "graphite");
    expect(pairs.length).toBe(6);
    for (const seed of pairs) expect(buildTokens(seed)["--pg-solid"], seed.id).toBe(seed.accent);
  });

  // Either way it is a filled control on the canvas with a label on it: both
  // have to be seen. The solid is also a line and a dot in places (a chosen
  // card's edge, a step that is done), which is why it is held to the text
  // threshold against the canvas and not to 3:1.
  it.each(THEME_SEEDS)("$id: reads on the canvas, and its label reads on it, at rest and hovered", (seed) => {
    const tokens = buildTokens(seed);
    expect(contrast(tokens["--pg-solid"], seed.canvas), `${seed.id} solid on canvas`).toBeGreaterThanOrEqual(TEXT_CONTRAST);
    expect(contrast(tokens["--pg-on-solid"], tokens["--pg-solid"]), `${seed.id} label`).toBeGreaterThanOrEqual(TEXT_CONTRAST);
    expect(contrast(tokens["--pg-on-solid"], tokens["--pg-solid-hover"]), `${seed.id} hover label`).toBeGreaterThanOrEqual(
      TEXT_CONTRAST,
    );
    // Hover is a change a person can see, not the same fill again.
    expect(tokens["--pg-solid-hover"], `${seed.id} hover`).not.toBe(tokens["--pg-solid"]);
  });
});

/**
 * The edge of a control that is off (ui-details 38, 45): an empty checkbox,
 * an unchosen radio, a switch at rest. Nothing but that edge tells it from
 * the page, so it is held to WCAG 1.4.11's 3:1 on the surfaces a form sits on
 * — the canvas, the chrome, an overlay, and the tinted block under an open row.
 */
describe("the edge of a control that is off", () => {
  const FORM_SURFACES = ["--el-bg-color", "--el-bg-color-page", "--el-bg-color-overlay", "--el-fill-color-extra-light"] as const;

  it.each(THEME_SEEDS)("$id: reads at 3:1 wherever a form sits", (seed) => {
    const tokens = buildTokens(seed);
    for (const surface of FORM_SURFACES) {
      expect(contrast(tokens["--pg-control-edge"], tokens[surface]), `${seed.id} on ${surface}`).toBeGreaterThanOrEqual(CONTROL_CONTRAST);
    }
  });

  it.each(THEME_SEEDS)("$id: is stronger than the border of a text field, which has its content to be seen by", (seed) => {
    const tokens = buildTokens(seed);
    const on = (token: string) => contrast(tokens[token], tokens["--el-bg-color"]);
    expect(on("--pg-control-edge")).toBeGreaterThan(on("--el-border-color"));
  });

  it("is the boards' own value on Paper", () => {
    expect(buildTokens(THEME_SEEDS.find((seed) => seed.id === "paper")!)["--pg-control-edge"]).toBe("#948d82");
  });
});
