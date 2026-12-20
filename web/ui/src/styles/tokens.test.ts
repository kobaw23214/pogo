import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

/**
 * The structural tokens, pinned to the design boards (ui-details 10, 11, 32,
 * 33). They are plain numbers in a stylesheet, so nothing else would notice
 * one being nudged — and every component in the app is drawn against them.
 */
const read = (name: string) => readFileSync(new URL(name, import.meta.url), "utf8");
const strip = (source: string) => source.replace(/\/\*[\s\S]*?\*\//g, "");

function declarations(source: string): Record<string, string> {
  const found: Record<string, string> = {};
  for (const match of strip(source).matchAll(/(--[\w-]+)\s*:\s*([^;]+);/g)) found[match[1]] = match[2].replace(/\s+/g, " ").trim();
  return found;
}

const tokens = declarations(read("./_tokens.scss"));
const motion = strip(read("./_motion.scss"));

describe("type", () => {
  it("has five sizes and one mono, each with its line height", () => {
    const scale = ["title", "body", "ui", "aux", "note", "code"].map((name) => [
      name,
      tokens[`--pg-font-${name}`],
      tokens[`--pg-line-${name}`],
    ]);
    // In rem, so text follows the reader's text size; in pixels at the default 16.
    const px = (value: string) => `${Math.round(parseFloat(value) * 16 * 100) / 100}px`;
    for (const [, size, line] of scale) {
      expect(size, "a size in rem").toMatch(/^\d*\.?\d+rem$/);
      expect(line, "a line height in rem").toMatch(/^\d*\.?\d+rem$/);
    }
    expect(scale.map(([name, size, line]) => [name, px(size), px(line)])).toEqual([
      ["title", "20px", "28px"],
      ["body", "16px", "28px"],
      ["ui", "14px", "22px"],
      ["aux", "13px", "20px"],
      ["note", "12px", "18px"],
      ["code", "13px", "20px"],
    ]);
    expect(Object.keys(tokens).filter((name) => name.startsWith("--pg-font-"))).toHaveLength(6);
  });

  it("stops at 12px", () => {
    const sizes = Object.entries(tokens)
      .filter(([name]) => name.startsWith("--pg-font-"))
      .map(([, value]) => parseFloat(value) * 16);
    expect(Math.min(...sizes)).toBe(12);
  });
});

describe("radii", () => {
  it("are four, and the pill", () => {
    const radii = Object.fromEntries(Object.entries(tokens).filter(([name]) => name.startsWith("--pg-radius-")));
    expect(radii).toEqual({
      "--pg-radius-tag": "6px",
      "--pg-radius-control": "8px",
      "--pg-radius-card": "12px",
      "--pg-radius-bubble": "16px",
      "--pg-radius-full": "999px",
    });
  });
});

describe("motion", () => {
  it("has three durations and one curve", () => {
    expect(tokens["--pg-dur-fast"]).toBe("120ms");
    expect(tokens["--pg-dur-mid"]).toBe("180ms");
    expect(tokens["--pg-dur-slow"]).toBe("240ms");
    expect(tokens["--pg-ease"]).toBe("cubic-bezier(0.2, 0, 0.38, 0.9)");
    // The three steps of everything a stylesheet moves; the others are the next test's.
    expect(Object.keys(tokens).filter((name) => name.startsWith("--pg-dur-") && !/^--pg-dur-(stage|float)-/.test(name))).toHaveLength(3);
  });

  // What travels the width of the window (the browser going immersive, the floating conversation folding away) is
  // moved by scripts, on steps of its own and a second curve. Named here so that they are not numbers in three files.
  it("names the two pairs of steps and the curve of what travels the width of the window", () => {
    expect([tokens["--pg-dur-stage-in"], tokens["--pg-dur-stage-out"]]).toEqual(["420ms", "340ms"]);
    expect([tokens["--pg-dur-float-in"], tokens["--pg-dur-float-out"]]).toEqual(["260ms", "220ms"]);
    expect(tokens["--pg-ease-stage"]).toBe("cubic-bezier(0.22, 1, 0.36, 1)");
    expect(Object.keys(tokens).filter((name) => name.startsWith("--pg-dur-")).sort()).toEqual(["--pg-dur-fast", "--pg-dur-float-in", "--pg-dur-float-out", "--pg-dur-mid", "--pg-dur-slow", "--pg-dur-stage-in", "--pg-dur-stage-out"]);
    expect(Object.keys(tokens).filter((name) => name.startsWith("--pg-ease"))).toHaveLength(2);
  });

  it("keeps --pg-transition as the fast one, for the components already written against it", () => {
    expect(tokens["--pg-transition"]).toBe("var(--pg-dur-fast) var(--pg-ease)");
  });

  it("puts Element Plus on the same durations and curve instead of its 300ms", () => {
    expect(tokens["--el-transition-duration"]).toBe("var(--pg-dur-mid)");
    expect(tokens["--el-transition-duration-fast"]).toBe("var(--pg-dur-fast)");
    expect(tokens["--el-transition-function-ease-in-out-bezier"]).toBe("var(--pg-ease)");
    expect(tokens["--el-transition-function-fast-bezier"]).toBe("var(--pg-ease)");
  });

  it("breathes once every 1.6s, between 40% and full, 82% and full size", () => {
    expect(tokens["--pg-breathe"]).toBe("pg-breathe 1.6s ease-in-out infinite");
    const frames = motion.slice(motion.indexOf("@keyframes pg-breathe"), motion.indexOf("@keyframes pg-spin"));
    expect(frames).toMatch(/0%,\s*100%\s*\{\s*opacity: 1;\s*transform: scale\(1\);/);
    expect(frames).toMatch(/50%\s*\{\s*opacity: 0\.4;\s*transform: scale\(0\.82\);/);
  });
});

describe("reduced motion", () => {
  const start = motion.indexOf("@media (prefers-reduced-motion: reduce)");
  const rule = motion.slice(start);

  it("is one global rule", () => {
    expect(start).toBeGreaterThan(-1);
    expect(rule).toMatch(/\*,\s*\*::before,\s*\*::after\s*\{/);
  });

  it("ends every keyframe animation at once and stops every loop", () => {
    expect(rule).toContain("animation-duration: 0.01ms !important;");
    expect(rule).toContain("animation-iteration-count: 1 !important;");
    expect(rule).toContain("scroll-behavior: auto !important;");
  });

  it("lets a transition fade but not move", () => {
    const properties = rule.match(/transition-property:([^;]+)!important;/)?.[1] ?? "";
    const list = properties.split(",").map((name) => name.trim());
    expect(list).toContain("opacity");
    expect(list).toContain("background-color");
    for (const moving of ["transform", "all", "height", "width", "top", "left", "translate", "scale", "max-height", "grid-template-rows"]) {
      expect(list, moving).not.toContain(moving);
    }
  });

  it("collapses the three durations to the fast one", () => {
    const collapsed = declarations(rule.slice(0, rule.indexOf("*,")));
    expect(collapsed).toEqual({ "--pg-dur-mid": "120ms", "--pg-dur-slow": "120ms" });
  });
});
