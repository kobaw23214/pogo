import { describe, expect, it } from "vitest";
import { luminance, mix, parse, readable } from "./color";
import { buildTokens } from "./build";
import { storedSkin } from "./index";
import { THEME_SEEDS, DEFAULT_DARK, DEFAULT_LIGHT, RETIRED_SKINS } from "./themes";
import themeMessages from "@/i18n/messages/theme";
import de from "@/i18n/locales/de.json";
import es from "@/i18n/locales/es.json";
import fr from "@/i18n/locales/fr.json";
import ja from "@/i18n/locales/ja.json";
import ko from "@/i18n/locales/ko.json";
import zhTW from "@/i18n/locales/zh-TW.json";

/**
 * A colour as a person sees it: OKLCH lightness (0–1), chroma and hue (degrees).
 * The skins are told apart by hue, and sRGB has no hue to measure, so the tests
 * about what a skin is made of read it here. Only the tests need it: the
 * builder mixes in sRGB, as it always has.
 */
function oklch(hex: string): { l: number; c: number; h: number } {
  const { r, g, b } = parse(hex);
  const [lr, lg, lb] = [r, g, b].map((v) => {
    const s = v / 255;
    return s <= 0.04045 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
  });
  const l = Math.cbrt(0.4122214708 * lr + 0.5363325363 * lg + 0.0514459929 * lb);
  const m = Math.cbrt(0.2119034982 * lr + 0.6806995451 * lg + 0.1073969566 * lb);
  const s = Math.cbrt(0.0883024619 * lr + 0.2817188376 * lg + 0.6299787005 * lb);
  const a = 1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s;
  const bb = 0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s;
  return { l: 0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s, c: Math.hypot(a, bb), h: ((Math.atan2(bb, a) * 180) / Math.PI + 360) % 360 };
}
/** How far apart two hues are round the wheel, 0–180. */
const apart = (a: number, b: number) => {
  const d = Math.abs(a - b) % 360;
  return d > 180 ? 360 - d : d;
};

describe("colour arithmetic", () => {
  it("parses both hex forms and rejects anything else", () => {
    expect(parse("#fff")).toEqual({ r: 255, g: 255, b: 255 });
    expect(parse("1e1e2e")).toEqual({ r: 30, g: 30, b: 46 });
    // A typo in a palette has to fail at boot rather than paint one token black.
    expect(() => parse("#12345")).toThrow();
    expect(() => parse("nord0")).toThrow();
  });

  it("mixes towards the target and clamps the ends", () => {
    expect(mix("#000000", "#ffffff", 0.5)).toBe("#808080");
    expect(mix("#000000", "#ffffff", 0)).toBe("#000000");
    expect(mix("#000000", "#ffffff", 2)).toBe("#ffffff");
  });

  it("puts light text on a dark solid and dark text on a light one", () => {
    expect(readable("#1e1e2e")).toBe("#ffffff");
    expect(readable("#f9e2af")).toBe("#141414");
  });

  // A solid can be an accent, anywhere on the lightness scale. White goes on
  // it wherever white reads at 4.5:1; a pink at 0.42 luminance used to get a
  // white label it reads at 2.2:1 under.
  it("labels a mid-tone solid with whichever of the two reads", () => {
    expect(readable("#1b56ca")).toBe("#ffffff");
    expect(readable("#fb9ebb")).toBe("#141414");
    expect(readable("#f7c243")).toBe("#141414");
  });
});

describe("skins", () => {
  // Eight, and these eight: four families, each a day side and a night side,
  // in the order the picker lists them. Fifteen had run together (themes.ts);
  // a ninth is a decision to make here, with its two colours named in every
  // language (the picker's second line, below).
  it("ships eight: a day side and a night side for each of four families", () => {
    expect(THEME_SEEDS.filter((s) => s.mode === "light").map((s) => s.id)).toEqual(["paper", "porcelain", "lotus", "wisteria"]);
    expect(THEME_SEEDS.filter((s) => s.mode === "dark").map((s) => s.id)).toEqual(["graphite", "lantern", "camellia", "fig"]);
  });

  it("has unique ids and names, and the two defaults exist", () => {
    const ids = THEME_SEEDS.map((s) => s.id);
    expect(new Set(ids).size).toBe(ids.length);
    const names = THEME_SEEDS.map((s) => s.name);
    expect(new Set(names).size).toBe(names.length);
    expect(ids).toContain(DEFAULT_LIGHT);
    expect(ids).toContain(DEFAULT_DARK);
  });

  // The point of deriving rather than authoring tokens: no skin can ship with one
  // missing. Compared against the house skin's set, which is the one the fallback
  // block in styles.scss mirrors.
  it("builds the same token set for every skin", () => {
    const reference = Object.keys(buildTokens(THEME_SEEDS[0])).sort();
    for (const seed of THEME_SEEDS) {
      expect(Object.keys(buildTokens(seed)).sort(), seed.id).toEqual(reference);
    }
  });

  it("produces a complete, well-formed value for every token", () => {
    for (const seed of THEME_SEEDS) {
      for (const [name, value] of Object.entries(buildTokens(seed))) {
        expect(value.trim(), `${seed.id} ${name}`).not.toBe("");
        expect(value, `${seed.id} ${name}`).not.toContain("NaN");
      }
    }
  });

  it("keeps text legible against the surface it sits on", () => {
    for (const seed of THEME_SEEDS) {
      const tokens = buildTokens(seed);
      const canvas = luminance(seed.canvas);
      const ink = luminance(tokens["--el-text-color-primary"]);
      const muted = luminance(tokens["--el-text-color-secondary"]);
      // Not a WCAG assertion — these are published palettes and a few of them are
      // deliberately low-contrast. What this pins is the direction: primary text
      // must be further from the canvas than secondary text is, in whichever
      // direction the skin runs. A skin that got `ink` and `muted` the wrong way
      // round would look like a bug nobody could name.
      expect(Math.abs(ink - canvas), `${seed.id} ink`).toBeGreaterThan(Math.abs(muted - canvas));
      expect(Math.abs(ink - canvas), `${seed.id} contrast`).toBeGreaterThan(0.25);
    }
  });

  it("agrees with itself about which mode it is", () => {
    for (const seed of THEME_SEEDS) {
      const light = luminance(seed.canvas) > 0.5;
      expect(light, seed.id).toBe(seed.mode === "light");
      // The chrome is a step away from the canvas, never the same surface: that
      // step is what separates the sidebar from the conversation without a border.
      expect(seed.page, seed.id).not.toBe(seed.canvas);
      // Command output is dark in every skin, including the light ones, because
      // that is what output is written for.
      expect(luminance(seed.term.bg), `${seed.id} terminal`).toBeLessThan(0.2);
    }
  });

  it("gives the affirmative solid a readable label", () => {
    for (const seed of THEME_SEEDS) {
      const tokens = buildTokens(seed);
      const solid = luminance(tokens["--pg-solid"]);
      const label = luminance(tokens["--pg-on-solid"]);
      expect(Math.abs(solid - label), `${seed.id} solid`).toBeGreaterThan(0.35);
    }
  });

  // The citation chip's number sits on its own fill: WCAG's 4.5:1 text ratio,
  // stated as an actual ratio rather than the luminance-distance shorthand
  // above, because this is small text a reader must be able to scan.
  it("keeps the citation chip's number legible on its fill, rest and hover", () => {
    const ratio = (a: string, b: string) => {
      const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
      return (hi + 0.05) / (lo + 0.05);
    };
    for (const seed of THEME_SEEDS) {
      const tokens = buildTokens(seed);
      expect(ratio(tokens["--pg-cite-fg"], tokens["--pg-cite-bg"]), `${seed.id} cite rest`).toBeGreaterThanOrEqual(4.5);
      expect(ratio(tokens["--pg-cite-fg"], tokens["--pg-cite-bg-hover"]), `${seed.id} cite hover`).toBeGreaterThanOrEqual(
        4.5,
      );
    }
  });

  it("keeps readable source links legible across every skin and hover surface", () => {
    for (const seed of THEME_SEEDS) {
      const tokens = buildTokens(seed);
      for (const background of [seed.canvas, tokens["--el-fill-color-light"], tokens["--pg-cite-bg-hover"]]) {
        const [hi, lo] = [luminance(tokens["--pg-link-color"]), luminance(background)].sort((a, b) => b - a);
        expect((hi + 0.05) / (lo + 0.05), `${seed.id} source link`).toBeGreaterThanOrEqual(4.5);
      }
    }
  });
});

/**
 * What a skin is made of.
 *
 * Six of the eight are built on two hues from opposite sides of the wheel:
 * the surface is one, the accent is the other. That is what tells a skin from
 * its neighbour at a glance, and it is the thing the fifteen before them
 * lacked — an editor palette's surface and its accent were the same blue
 * twice. These hold the pair to what makes it a pair, and good-looking rather
 * than loud.
 */
describe("a skin built as a pair", () => {
  const pairs = THEME_SEEDS.filter((seed) => seed.solid === seed.accent);

  it("is every skin but the house two", () => {
    expect(THEME_SEEDS.filter((seed) => !pairs.includes(seed)).map((seed) => seed.id)).toEqual(["paper", "graphite"]);
  });

  // The palettes people single out for their colour sit at 154°–180° (Cobalt2,
  // Ayu, Shades of Purple, Kanagawa, Solarized, Flexoki); the editor palettes
  // retired on 2026-12-03 sat at 1°–45°.
  it.each(pairs)("$id: its accent is across the wheel from its surface", (seed) => {
    const surface = oklch(seed.page);
    const accent = oklch(seed.accent);
    expect(apart(surface.h, accent.h), `${seed.id} hues apart`).toBeGreaterThanOrEqual(130);
    // The canvas is the same hue as the chrome: one surface, two depths.
    expect(apart(surface.h, oklch(seed.canvas).h), `${seed.id} canvas`).toBeLessThan(15);
  });

  // Quiet where it is large, saturated where it is small. A surface as loud as
  // its accent would be two colours shouting; one too grey to have a hue would
  // not be half of a pair at all.
  it.each(pairs)("$id: the surface carries its hue quietly and the accent does not", (seed) => {
    const surface = oklch(seed.page).c;
    const canvas = oklch(seed.canvas).c;
    expect(surface, `${seed.id} surface`).toBeGreaterThan(0.015);
    expect(surface, `${seed.id} surface`).toBeLessThan(0.05);
    expect(canvas, `${seed.id} canvas`).toBeLessThan(0.05);
    expect(oklch(seed.accent).c, `${seed.id} accent`).toBeGreaterThan(0.1);
  });

  // Two saturated complements at one lightness shimmer along their edge. The
  // accent is always far from the surface in lightness: a deep button on
  // paper, a bright one on a dark surface.
  it.each(pairs)("$id: the two are never at one lightness", (seed) => {
    expect(Math.abs(oklch(seed.accent).l - oklch(seed.canvas).l), seed.id).toBeGreaterThan(0.4);
  });

  // The accent is a button here, so a colour that means "this destroys
  // something" or "look out" must not be its neighbour: gold moves the warning
  // to orange, pink moves danger to vermilion. Success may sit near a green
  // accent; both say yes.
  it.each(pairs)("$id: neither danger nor warning sits beside the accent", (seed) => {
    const accent = oklch(seed.accent).h;
    expect(apart(accent, oklch(seed.danger).h), `${seed.id} danger`).toBeGreaterThanOrEqual(30);
    expect(apart(accent, oklch(seed.warning).h), `${seed.id} warning`).toBeGreaterThanOrEqual(30);
  });
});

// A wash is the accent mixed most of the way into the canvas: a chosen row,
// selected text, the fill of an @Agent pill. Opposite hues mix to grey, and on
// a dark surface it shows — gold a fifth of the way into navy is a dull olive
// — so a night pair's washes are mixed from a bright tone of its own surface
// (ThemeSeed.wash), with the accent as the words on them.
describe("the washes of a pair", () => {
  const pairs = THEME_SEEDS.filter((seed) => seed.solid === seed.accent);
  const night = pairs.filter((seed) => seed.mode === "dark");

  it("are stated by the night pairs and by no other skin", () => {
    expect(THEME_SEEDS.filter((seed) => seed.wash).map((seed) => seed.id)).toEqual(night.map((seed) => seed.id));
  });

  it.each(night)("$id: are the surface's own hue, lifted — never the accent thinned to grey", (seed) => {
    const tokens = buildTokens(seed);
    const surface = oklch(seed.canvas);
    expect(apart(oklch(seed.wash!).h, surface.h), `${seed.id} wash`).toBeLessThan(15);
    for (const step of ["--el-color-primary-light-7", "--el-color-primary-light-8", "--el-color-primary-light-9", "--pg-accent-wash", "--pg-selection-bg"]) {
      const wash = oklch(tokens[step]);
      expect(apart(wash.h, surface.h), `${seed.id} ${step} hue`).toBeLessThan(15);
      expect(wash.c, `${seed.id} ${step} is a colour`).toBeGreaterThan(surface.c);
      expect(wash.l, `${seed.id} ${step} is a lift`).toBeGreaterThan(surface.l);
    }
    // What mixing the accent itself would have given: next to no colour at all.
    expect(oklch(mix(seed.accent, seed.canvas, 0.8)).c, `${seed.id} thinned accent`).toBeLessThan(0.03);
    // The solid steps of the ramp are still the accent.
    expect(tokens["--el-color-primary-light-3"]).toBe(mix(seed.accent, seed.canvas, 0.3));
    expect(tokens["--el-color-primary-light-5"]).toBe(mix(seed.accent, seed.canvas, 0.5));
  });

  // By day there is too little of the surface in the mix to grey it.
  it.each(pairs.filter((seed) => seed.mode === "light"))("$id: are the accent's own by day, and still a colour", (seed) => {
    const tokens = buildTokens(seed);
    expect(tokens["--pg-selection-bg"]).toBe(mix(seed.accent, seed.canvas, 0.8));
    // The paper pulls the hue a little its own way (Wisteria's emerald, into lilac, by 25°); it stays the accent's colour.
    expect(apart(oklch(tokens["--pg-selection-bg"]).h, oklch(seed.accent).h), seed.id).toBeLessThan(40);
    expect(oklch(tokens["--pg-selection-bg"]).c, seed.id).toBeGreaterThan(0.02);
  });

  it.each(night)("$id: selected text still reads", (seed) => {
    const tokens = buildTokens(seed);
    const ratio = (a: string, b: string) => {
      const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
      return (hi + 0.05) / (lo + 0.05);
    };
    expect(ratio(tokens["--el-text-color-primary"], tokens["--pg-selection-bg"]), seed.id).toBeGreaterThanOrEqual(7);
    expect(ratio(tokens["--pg-accent-text"], tokens["--pg-accent-wash"]), seed.id).toBeGreaterThanOrEqual(4.5);
  });
});

describe("skins of one mode", () => {
  const modes = ["light", "dark"] as const;
  const each = (visit: (a: (typeof THEME_SEEDS)[number], b: (typeof THEME_SEEDS)[number]) => void) => {
    for (const mode of modes) {
      const list = THEME_SEEDS.filter((seed) => seed.mode === mode);
      for (let i = 0; i < list.length; i++) for (let j = i + 1; j < list.length; j++) visit(list[i], list[j]);
    }
  };
  /** A surface with a hue of its own. The house pair's is a warm neutral: no hue to share. */
  const tinted = (hex: string) => oklch(hex).c > 0.015;

  // The complaint that retired the editor palettes: seven dark surfaces within
  // 33° of each other. A new skin that lands beside an old one fails here.
  it("do not come within 60° of each other's surface hue", () => {
    each((a, b) => {
      if (!tinted(a.page) || !tinted(b.page)) return;
      expect(apart(oklch(a.page).h, oklch(b.page).h), `${a.id} ~ ${b.id}`).toBeGreaterThanOrEqual(60);
    });
  });

  it("do not come within 40° of each other's accent", () => {
    each((a, b) => {
      expect(apart(oklch(a.accent).h, oklch(b.accent).h), `${a.id} ~ ${b.id}`).toBeGreaterThanOrEqual(40);
    });
  });
});

describe("a skin that was retired", () => {
  const ids = new Set(THEME_SEEDS.map((seed) => seed.id));
  const night = ["mocha", "tokyo-night", "nord", "gruvbox-dark", "rose-pine", "dracula", "one-dark", "primer-dark"];

  it("has a successor that ships, of the mode it had", () => {
    expect(Object.keys(RETIRED_SKINS).sort()).toEqual(
      ["primer-light", "latte", "rose-pine-dawn", "everforest-light", "solarized-light", ...night].sort(),
    );
    for (const [old, successor] of Object.entries(RETIRED_SKINS)) {
      expect(ids.has(old), `${old} is retired`).toBe(false);
      const seed = THEME_SEEDS.find((entry) => entry.id === successor);
      expect(seed, `${old} → ${successor}`).toBeDefined();
      expect(seed!.mode, `${old} → ${successor}`).toBe(night.includes(old) ? "dark" : "light");
    }
  });

  // A browser that chose Nord still has a choice: it must not drop to the
  // default and start following the system's light and dark.
  it("is read from a browser's stored choice as its successor", () => {
    expect(storedSkin(() => "nord")).toBe("lantern");
    expect(storedSkin(() => "solarized-light")).toBe("porcelain");
    expect(storedSkin(() => "fig")).toBe("fig");
    expect(storedSkin(() => null)).toBeNull();
    // An id nobody knows is still a stored something; resolving it is the caller's.
    expect(storedSkin(() => "no-such-skin")).toBe("no-such-skin");
  });
});

// The picker's second line names the two colours a skin is made of, in the
// reader's language; the name above it is a proper noun and is not translated.
describe("the picker's line about what a skin is made of", () => {
  const ids = THEME_SEEDS.map((seed) => seed.id).sort();
  const packs: Record<string, { pair?: Record<string, string> }> = {
    "zh-CN": themeMessages.messages["zh-CN"],
    en: themeMessages.messages.en,
    de: de.theme,
    es: es.theme,
    fr: fr.theme,
    ja: ja.theme,
    ko: ko.theme,
    "zh-TW": zhTW.theme,
  };

  it.each(Object.keys(packs))("%s: has one for every skin and for nothing else", (locale) => {
    const pair = packs[locale].pair ?? {};
    expect(Object.keys(pair).sort()).toEqual(ids);
    for (const [id, words] of Object.entries(pair)) {
      // Surface, then accent, with the same separator in every language.
      expect(words.split(" · ").length, `${locale} ${id}`).toBe(2);
    }
  });
});
