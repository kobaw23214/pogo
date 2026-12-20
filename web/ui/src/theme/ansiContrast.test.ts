import { describe, expect, it } from "vitest";
import { buildTokens, contrast } from "./build";
import { THEME_SEEDS } from "./themes";
import { terminalTheme } from "./terminal";

describe("interactive terminal", () => {
  it.each(THEME_SEEDS)("keeps ANSI text and the cursor readable on $id", ({ term: { bg, fg } }) => {
    const theme = terminalTheme(bg, fg);
    expect(theme.background).toBe(bg);
    expect(theme.foreground).toBe(fg);
    expect(contrast(theme.cursor!, theme.cursorAccent!)).toBeGreaterThanOrEqual(4.5);
    const colors = Object.entries(theme).filter(([key]) => /^(bright|black|red|green|yellow|blue|magenta|cyan|white)/.test(key));
    expect(new Set(colors.map(([, value]) => value)).size).toBe(16);
    for (const [name, value] of colors) {
      if (name !== "black") expect(contrast(value, bg), name).toBeGreaterThanOrEqual(4.5);
    }
  });
});

/**
 * The sixteen colours a program asks for in its output (LogLines.vue) are
 * words, so each has to read as text on every skin: 4.5:1 on every surface
 * text rests on, the build's output card (the lighter fill) among them. Red,
 * green and yellow are the page's own status colours as text, so a program's
 * red and the page's red are one red. And six hues stay six.
 */
const NAMES = ["black", "red", "green", "yellow", "blue", "magenta", "cyan", "white", "bright-black", "bright-red", "bright-green", "bright-yellow", "bright-blue", "bright-magenta", "bright-cyan", "bright-white"];
const SURFACES = ["--el-bg-color", "--el-bg-color-page", "--el-bg-color-overlay", "--el-fill-color-lighter", "--el-fill-color-light", "--el-fill-color", "--pg-chrome-hover", "--pg-chrome-active"];

describe("a program's sixteen colours", () => {
  it.each(THEME_SEEDS)("read at 4.5:1 on every surface text rests on, on $id", seed => {
    const tokens = buildTokens(seed);
    const under: string[] = [];
    for (const name of NAMES) {
      for (const surface of SURFACES) {
        const ratio = contrast(tokens[`--pg-ansi-${name}`], tokens[surface]);
        if (ratio < 4.5) under.push(`${name} on ${surface}: ${ratio.toFixed(2)}`);
      }
    }
    expect(under).toEqual([]);
  });
  it.each(THEME_SEEDS)("are the page's red, green and yellow, and its text levels, on $id", seed => {
    const tokens = buildTokens(seed);
    expect(tokens["--pg-ansi-red"]).toBe(tokens["--pg-danger-text"]);
    expect(tokens["--pg-ansi-green"]).toBe(tokens["--pg-success-text"]);
    expect(tokens["--pg-ansi-yellow"]).toBe(tokens["--pg-warning-text"]);
    expect(tokens["--pg-ansi-bright-black"]).toBe(tokens["--el-text-color-secondary"]);
    expect(tokens["--pg-ansi-white"]).toBe(tokens["--el-text-color-regular"]);
    expect(tokens["--pg-ansi-bright-white"]).toBe(tokens["--el-text-color-primary"]);
  });
  it.each(THEME_SEEDS)("keep six hues apart, and the bright from the plain, on $id", seed => {
    const tokens = buildTokens(seed);
    const hues = ["red", "green", "yellow", "blue", "magenta", "cyan"].map(name => tokens[`--pg-ansi-${name}`]);
    expect(new Set(hues).size).toBe(6);
    for (const name of ["red", "green", "yellow", "blue", "magenta", "cyan"]) expect(tokens[`--pg-ansi-bright-${name}`], name).not.toBe(tokens[`--pg-ansi-${name}`]);
  });
});
