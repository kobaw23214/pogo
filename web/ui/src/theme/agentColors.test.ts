import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { AGENT_COLOURS, AGENT_COLOR_IDS, DEFAULT_AGENT_COLOR, agentColour, agentColourVar } from "./agentColors";
import { buildTokens } from "./build";
import { luminance, mix } from "./color";
import { THEME_SEEDS } from "./themes";

const ratio = (a: string, b: string) => {
  const x = luminance(a), y = luminance(b);
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
};

// Colour difference: Euclidean distance in OKLab, ×100, for normal vision and
// under simulated protanopia and deuteranopia (Machado, Oliveira & Fernandes
// 2009, severity 1, on linear RGB) — the measure the context panel's palette
// was checked with (build.ts, "--pg-ctx-*").
const MACHADO = {
  protan: [[0.152286, 1.052583, -0.204868], [0.114503, 0.786281, 0.099216], [-0.003882, -0.048116, 1.051998]],
  deutan: [[0.367322, 0.860646, -0.227968], [0.280085, 0.672501, 0.047413], [-0.01182, 0.04294, 0.968881]],
} as const;
const linear = (hex: string) => [1, 3, 5].map((i) => {
  const c = parseInt(hex.slice(i, i + 2), 16) / 255;
  return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
});
function oklab([r, g, b]: number[]) {
  const l = Math.cbrt(0.4122214708 * r! + 0.5363325363 * g! + 0.0514459929 * b!);
  const m = Math.cbrt(0.2119034982 * r! + 0.6806995451 * g! + 0.1073969566 * b!);
  const s = Math.cbrt(0.0883024619 * r! + 0.2817188376 * g! + 0.6299787005 * b!);
  return [0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s, 1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s, 0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s];
}
function difference(a: string, b: string, kind?: keyof typeof MACHADO) {
  const seen = (hex: string) => {
    const rgb = linear(hex);
    return kind ? MACHADO[kind].map((row) => Math.max(0, Math.min(1, row[0] * rgb[0]! + row[1] * rgb[1]! + row[2] * rgb[2]!))) : rgb;
  };
  const x = oklab(seen(a)), y = oklab(seen(b));
  return 100 * Math.hypot(x[0]! - y[0]!, x[1]! - y[1]!, x[2]! - y[2]!);
}

/** Neighbours in the editor: across a row of ten, and across and down two rows of five. */
function neighbours(count: number): [number, number][] {
  const pairs: [number, number][] = [];
  for (let i = 0; i + 1 < count; i++) pairs.push([i, i + 1]);
  for (let i = 0; i + count / 2 < count; i++) pairs.push([i, i + count / 2]);
  return pairs;
}

/** The surfaces a tile or a swatch sits on: a card, the page, a row's fills, a chosen row, a chosen tile. */
const SURFACES = ["--el-bg-color", "--el-bg-color-page", "--el-fill-color-lighter", "--el-fill-color-light", "--el-fill-color", "--pg-accent-wash", "--el-color-primary-light-9"];
const TINT = 0x14 / 255;

describe("the colours an Agent can be given", () => {
  it("are ten, stored as lower-case hex, the six from before 2026-12-04 among them and indigo first", () => {
    expect(AGENT_COLOURS).toHaveLength(10);
    expect(new Set(AGENT_COLOR_IDS).size).toBe(10);
    for (const id of AGENT_COLOR_IDS) expect(id).toMatch(/^#[0-9a-f]{6}$/);
    for (const old of ["#5965e8", "#e8734a", "#2fa37c", "#d9a036", "#c65d8f", "#4a90c2"]) expect(AGENT_COLOR_IDS).toContain(old);
    expect(DEFAULT_AGENT_COLOR).toBe("#5965e8");
    expect(new Set(AGENT_COLOURS.map((colour) => colour.name)).size).toBe(10);
  });

  it("are the colours the server keeps, in the same order", () => {
    const source = readFileSync(new URL("../../../studio_look.go", import.meta.url), "utf8");
    const body = /var studioAgentColors = \[\]string\{([^}]*)\}/.exec(source)?.[1] ?? "";
    expect([...body.matchAll(/"([^"]*)"/g)].map((match) => match[1])).toEqual([...AGENT_COLOR_IDS]);
  });

  it("name a colour by what is stored, whatever its case, and anything else as the first", () => {
    expect(agentColour("#2FA37C").name).toBe("green");
    expect(agentColour("#9061d8").name).toBe("violet");
    for (const other of ["", "indigo", "#000000", "red", undefined]) expect(agentColour(other).id).toBe("#5965e8");
    expect(agentColourVar(agentColour("#d6474b"))).toBe("var(--pg-agent-red)");
  });

  it("are handed to every skin as its own step, the day step on day skins and the night step at night", () => {
    for (const seed of THEME_SEEDS) {
      const tokens = buildTokens(seed);
      for (const colour of AGENT_COLOURS) expect(tokens[`--pg-agent-${colour.name}`], `${seed.id}/${colour.name}`).toBe(seed.mode === "dark" ? colour.dark : colour.light);
    }
  });

  it.each(THEME_SEEDS.map((seed) => [seed.id, seed] as const))("read on %s: the mark on its tile at 3:1, the tick on a swatch at 4.5:1", (_, seed) => {
    const tokens = buildTokens(seed);
    const weak: string[] = [];
    for (const colour of AGENT_COLOURS) {
      const shown = tokens[`--pg-agent-${colour.name}`]!;
      for (const name of SURFACES) {
        const surface = tokens[name]!;
        if (!surface.startsWith("#")) continue;
        // The tile: 8% of the colour over the surface (AgentAvatar.vue).
        const tile = mix(surface, shown, TINT);
        if (ratio(shown, tile) < 3) weak.push(`${colour.name} on ${name}: ${ratio(shown, tile).toFixed(2)}`);
      }
      // The swatch's tick, in the skin's ink for a filled control.
      if (ratio(tokens["--pg-on-solid"]!, shown) < 4.5) weak.push(`${colour.name} under ${tokens["--pg-on-solid"]}: ${ratio(tokens["--pg-on-solid"]!, shown).toFixed(2)}`);
    }
    expect(weak).toEqual([]);
  });

  // Two swatches side by side, or one above the other on a phone, are told
  // apart by anyone: OKLab ΔE ≥ 15 with normal vision, ≥ 7 under protanopia
  // or deuteranopia (where each swatch's name is the second cue).
  it.each(["light", "dark"] as const)("keep neighbours apart in the %s steps, for normal and colour-deficient vision", (side) => {
    const shown = AGENT_COLOURS.map((colour) => colour[side]);
    const close: string[] = [];
    for (const [a, b] of neighbours(shown.length)) {
      const pair = `${AGENT_COLOURS[a]!.name}–${AGENT_COLOURS[b]!.name}`;
      if (difference(shown[a]!, shown[b]!) < 15) close.push(`${pair} normal ${difference(shown[a]!, shown[b]!).toFixed(1)}`);
      for (const kind of ["protan", "deutan"] as const) {
        if (difference(shown[a]!, shown[b]!, kind) < 7) close.push(`${pair} ${kind} ${difference(shown[a]!, shown[b]!, kind).toFixed(1)}`);
      }
    }
    expect(close).toEqual([]);
  });

  // Any two, wherever they meet (two Agents in a list): no closer than the six were among themselves (indigo and blue, 9.6).
  it.each(["light", "dark"] as const)("keep any two %s steps as far apart as the six were", (side) => {
    let closest = Infinity;
    for (let a = 0; a < AGENT_COLOURS.length; a++) {
      for (let b = a + 1; b < AGENT_COLOURS.length; b++) closest = Math.min(closest, difference(AGENT_COLOURS[a]![side], AGENT_COLOURS[b]![side]));
    }
    expect(closest).toBeGreaterThanOrEqual(9.5);
  });
});
