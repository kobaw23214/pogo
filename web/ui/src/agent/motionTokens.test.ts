import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { MOTION_EASE, MOTION_FAST_MS, MOTION_FLOAT_IN_MS, MOTION_FLOAT_OUT_MS, MOTION_MID_MS, MOTION_SLOW_MS, MOTION_STAGE_EASE, MOTION_STAGE_IN_MS, MOTION_STAGE_OUT_MS } from "./motionTokens";
import { FOLD_COLLAPSE_MS, FOLD_EASING, FOLD_EXPAND_MS } from "./foldMotion";
import { MODE_SLIDE_IN_MS, MODE_SLIDE_OUT_MS } from "./modeSlideMotion";

// What a script animates with is what the stylesheet animates with.
const tokens = readFileSync(new URL("../styles/_tokens.scss", import.meta.url), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
const token = (name: string) => new RegExp(`${name}\\s*:\\s*([^;]+);`).exec(tokens)?.[1].trim();

describe("the motion tokens a script uses", () => {
  it("are the stylesheet's three durations and its one curve", () => {
    expect(token("--pg-dur-fast")).toBe(`${MOTION_FAST_MS}ms`);
    expect(token("--pg-dur-mid")).toBe(`${MOTION_MID_MS}ms`);
    expect(token("--pg-dur-slow")).toBe(`${MOTION_SLOW_MS}ms`);
    expect(token("--pg-ease")).toBe(MOTION_EASE);
  });

  it("are what the fold and the slide between modes run on: the slow step in, the mid step out", () => {
    expect([FOLD_EXPAND_MS, FOLD_COLLAPSE_MS, FOLD_EASING]).toEqual([MOTION_SLOW_MS, MOTION_MID_MS, MOTION_EASE]);
    expect([MODE_SLIDE_IN_MS, MODE_SLIDE_OUT_MS]).toEqual([MOTION_SLOW_MS, MOTION_MID_MS]);
  });

  // The browser going immersive and the floating conversation folding away: longer, and on a second curve.
  it("are the stylesheet's steps for what travels the width of the window, and its second curve", () => {
    expect(token("--pg-dur-stage-in")).toBe(`${MOTION_STAGE_IN_MS}ms`);
    expect(token("--pg-dur-stage-out")).toBe(`${MOTION_STAGE_OUT_MS}ms`);
    expect(token("--pg-dur-float-in")).toBe(`${MOTION_FLOAT_IN_MS}ms`);
    expect(token("--pg-dur-float-out")).toBe(`${MOTION_FLOAT_OUT_MS}ms`);
    expect(token("--pg-ease-stage")).toBe(MOTION_STAGE_EASE);
    // Leaving is the shorter of each pair, as everywhere else.
    expect(MOTION_STAGE_OUT_MS).toBeLessThan(MOTION_STAGE_IN_MS);
    expect(MOTION_FLOAT_OUT_MS).toBeLessThan(MOTION_FLOAT_IN_MS);
  });

  it("leaves the three files that move them with no curve and none of those durations written out", () => {
    for (const file of ["./immersiveMotion.ts", "./floatingChatMotion.ts", "../components/NativeBrowserPane.vue"]) {
      const source = readFileSync(new URL(file, import.meta.url), "utf8").replace(/\/\/.*$/gm, "");
      expect(source, file).not.toContain("cubic-bezier(");
      expect(source, file).not.toMatch(/\?\s*(?:420|340|260)\s*:\s*(?:340|220|0)\b/);
    }
  });

  it("leaves no script with the curve or the sidebar's durations written out again", () => {
    for (const file of ["./foldMotion.ts", "./modeSlideMotion.ts", "./page/useDock.ts"]) {
      const source = readFileSync(new URL(file, import.meta.url), "utf8").replace(/\/\/.*$/gm, "");
      expect(source, file).not.toContain("cubic-bezier(");
    }
  });
});
