import { readdirSync, readFileSync, statSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { STYLE_EXEMPT } from "./styleExemptions";
import { applyFixes, findFileDrift, findPopperDrift, findStyleDrift, findTransformedFade, findTransformPlacedZoom, fontToken, radiusToken, styleRegions } from "./styleRules";

describe("the type scale", () => {
  it("lifts anything under 12px to the floor", () => {
    for (const px of [6, 9, 10, 10.5, 11, 11.5, 11.8]) expect(fontToken(px), `${px}px`).toBe("var(--pg-font-note)");
  });

  it("snaps a size between two steps to the nearer one, halves upward", () => {
    expect(fontToken(12.3)).toBe("var(--pg-font-note)");
    expect(fontToken(12.5)).toBe("var(--pg-font-aux)");
    expect(fontToken(12.8)).toBe("var(--pg-font-aux)");
    expect(fontToken(13.2)).toBe("var(--pg-font-aux)");
    expect(fontToken(13.5)).toBe("var(--pg-font-ui)");
  });

  it("leaves the steps themselves and everything above the interface size alone", () => {
    for (const px of [12, 13, 14, 15, 16, 17, 20, 28]) expect(fontToken(px), `${px}px`).toBeNull();
  });
});

describe("the radius scale", () => {
  it("leaves a detail of 4px or less alone", () => {
    for (const px of [0, 1, 2, 3, 4]) expect(radiusToken(px)).toBe("");
  });

  it("puts every other corner on one of the four steps, or the pill", () => {
    expect([5, 6].map(radiusToken)).toEqual(Array(2).fill("var(--pg-radius-tag)"));
    expect([7, 8, 9].map(radiusToken)).toEqual(Array(3).fill("var(--pg-radius-control)"));
    expect([11, 12, 13, 14].map(radiusToken)).toEqual(Array(4).fill("var(--pg-radius-card)"));
    expect([16, 18, 20].map(radiusToken)).toEqual(Array(3).fill("var(--pg-radius-bubble)"));
    expect([99, 999, 9999].map(radiusToken)).toEqual(Array(3).fill("var(--pg-radius-full)"));
  });

  it("asks a person about 10px, which is as near to 8 as to 12", () => {
    expect(radiusToken(10)).toBeNull();
  });
});

describe("finding drift in a stylesheet", () => {
  const fixed = (css: string) => applyFixes(css, findStyleDrift(css));

  it("rewrites small and in-between font sizes, in either spelling", () => {
    expect(fixed(".a{font-size:11px}.b { font-size: 12.5px !important; }")).toBe(
      ".a{font-size:var(--pg-font-note)}.b { font-size: var(--pg-font-aux) !important; }",
    );
  });

  it("rewrites the size inside the font shorthand and nothing else in it", () => {
    expect(fixed(".a { font: 500 10px/1.3 system-ui; }")).toBe(".a { font: 500 var(--pg-font-note)/1.3 system-ui; }");
    expect(fixed(".a { font: 11px/1.6 var(--pg-mono); }")).toBe(".a { font: var(--pg-font-note)/1.6 var(--pg-mono); }");
    expect(fixed(".a { font: inherit; } .b { font: 14px/1.6 system-ui; }")).toBe(".a { font: inherit; } .b { font: 0.875rem/1.6 system-ui; }");
  });

  it("does not mistake other properties for font-size", () => {
    const css = ".a { --el-font-size-base: 11px; height: 10px; width: 14px; font-family: a; }";
    expect(findStyleDrift(css)).toEqual([]);
  });

  it("writes text sizes and line heights in rem, so text follows the reader's text size", () => {
    expect(fixed(".a { font-size: 14px; line-height: 22px; }")).toBe(".a { font-size: 0.875rem; line-height: 1.375rem; }");
    expect(fixed(".a { font-size: 18px !important; }")).toBe(".a { font-size: 1.125rem !important; }");
    expect(fixed(".a { font: 600 13px/20px var(--pg-mono); }")).toBe(".a { font: 600 0.8125rem/1.25rem var(--pg-mono); }");
    // Nothing to follow in a zero, a unitless line height, or a size already in rem.
    expect(findStyleDrift(".a { font-size: 0; line-height: 1.5; } .b { font-size: 0.75rem; }")).toEqual([]);
  });

  it("rewrites each corner of a radius, and leaves percentages, small details and tokens", () => {
    expect(fixed(".a { border-radius: 8px 8px 0 0; }")).toBe(".a { border-radius: var(--pg-radius-control) var(--pg-radius-control) 0 0; }");
    expect(fixed(".a { border-top-left-radius: 14px; }")).toBe(".a { border-top-left-radius: var(--pg-radius-card); }");
    expect(fixed(".a { border-radius: 999px; }")).toBe(".a { border-radius: var(--pg-radius-full); }");
    for (const css of [".a { border-radius: 50%; }", ".a { border-radius: 3px; }", ".a { border-radius: var(--pg-radius-card); }", ".a { border-radius: inherit; }", ".a { --el-border-radius-base: 8px; }"]) {
      expect(findStyleDrift(css), css).toEqual([]);
    }
  });

  it("reports 10px without choosing for it", () => {
    const [finding] = findStyleDrift(".card { border-radius: 10px; }");
    expect(finding).toMatchObject({ rule: "radius", found: "10px", fix: null });
    expect(fixed(".card { border-radius: 10px; }")).toBe(".card { border-radius: 10px; }");
  });

  it("moves a semantic colour used as text to its text token", () => {
    expect(fixed(".a { color: var(--el-color-primary); }")).toBe(".a { color: var(--pg-accent-text); }");
    expect(fixed(".a{color:var(--el-color-danger)!important}")).toBe(".a{color:var(--pg-danger-text)!important}");
    expect(fixed(".a { color: var(--el-color-error); }")).toBe(".a { color: var(--pg-danger-text); }");
    expect(fixed(".a { color: var(--el-color-warning); }")).toBe(".a { color: var(--pg-warning-text); }");
    expect(fixed(".a { color: var(--el-color-success); }")).toBe(".a { color: var(--pg-success-text); }");
  });

  it("leaves the raw colour where it is a dot, a fill or a line", () => {
    for (const css of [
      ".a { background: var(--el-color-primary); }",
      ".a { background-color: var(--el-color-primary); }",
      ".a { border-color: var(--el-color-danger); }",
      ".a { outline: 2px solid var(--el-color-primary); }",
      ".a { --dot-color: var(--el-color-primary); }",
      ".a { color: var(--el-color-primary-light-3); }",
      ".a { fill: var(--el-color-success); stroke: var(--el-color-warning); }",
    ]) {
      expect(findStyleDrift(css), css).toEqual([]);
    }
  });
});

describe("where the stylesheet text of a file is", () => {
  const sfc = [
    "<script setup lang=\"ts\">",
    "const size = 'font-size: 10px';",
    "</script>",
    "<template>",
    "  <p class=\"a\" style=\"font-size: 11px\" :style=\"{ fontSize: '10px' }\">x</p>",
    "</template>",
    "<style scoped>",
    ".a { font-size: 10px; border-radius: 7px; }",
    "</style>",
  ].join("\n");

  it("is the whole of a .css or .scss file", () => {
    expect(styleRegions("a.scss", "abc")).toEqual([{ start: 0, end: 3 }]);
  });

  it("is the style blocks and static style attributes of a component, not its script", () => {
    const findings = findFileDrift("A.vue", sfc);
    expect(findings.map((finding) => finding.found)).toEqual(["11px", "10px", "7px"]);
    const out = applyFixes(sfc, findings);
    expect(out).toContain("const size = 'font-size: 10px';");
    expect(out).toContain(":style=\"{ fontSize: '10px' }\"");
    expect(out).toContain("style=\"font-size: var(--pg-font-note)\"");
    expect(out).toContain(".a { font-size: var(--pg-font-note); border-radius: var(--pg-radius-control); }");
  });
});

// ── The guard ───────────────────────────────────────────────────────────────

const root = new URL("../", import.meta.url);

function sources(dir = ""): string[] {
  return readdirSync(new URL(dir, root)).flatMap((name) => {
    const path = dir + name;
    if (statSync(new URL(path, root)).isDirectory()) return sources(`${path}/`);
    return /\.(vue|scss|css)$/.test(name) ? [path] : [];
  });
}

describe("the source is written against the tokens", () => {
  const files = sources();

  it("finds the stylesheets", () => {
    expect(files.length).toBeGreaterThan(250);
    expect(files).toContain("styles.scss");
    expect(files).toContain("views/ManageView.vue");
  });

  it("has no font size under 12px or between two steps, no text size or line height in px, no corner off the scale, and no raw semantic colour as text", () => {
    const drift = files
      .filter((path) => !STYLE_EXEMPT[path])
      .flatMap((path) => findFileDrift(path, readFileSync(new URL(path, root), "utf8")).map((finding) => `${path}: ${finding.found}${finding.fix ? ` → ${finding.fix}` : " (off the radius scale)"}`));
    // To fix a line this prints: use the token it names. A corner at 10px is
    // 8 for a control and 12 for a container. `node scripts/style-tokens.mjs
    // --write` does all of it.
    expect(drift).toEqual([]);
  });

  it("lists only files that exist and still need the exemption", () => {
    for (const path of Object.keys(STYLE_EXEMPT)) {
      expect(files, `${path} is exempt but is not a stylesheet under src/`).toContain(path);
      const drift = findFileDrift(path, readFileSync(new URL(path, root), "utf8"));
      // A file that has been cleaned up comes off the list, so it stays clean.
      expect(drift.length, `${path} no longer drifts: remove it from styleExemptions.ts`).toBeGreaterThan(0);
    }
  });
});

describe("a popper's entrance and its placement do not share a transform", () => {
  // The follow-up chips' preview as it was: a zoom entrance on a tooltip
  // Element places with a transform.
  const before = [
    "<template>",
    "  <el-tooltip",
    "    placement=\"top\"",
    "    :show-after=\"0\"",
    "    transition=\"el-zoom-in-top\"",
    "    popper-class=\"followup-tip\"",
    "  >",
    "    <button>x</button>",
    "  </el-tooltip>",
    "</template>",
  ].join("\n");

  it("finds a zoom entrance on a popper placed by a transform", () => {
    const [finding, ...rest] = findTransformPlacedZoom(before);
    expect(rest).toEqual([]);
    expect(finding.found).toContain('transition="el-zoom-in-top"');
    expect(before.slice(finding.index).startsWith("<el-tooltip")).toBe(true);
  });

  it("leaves one placed with top and left, a bound transition and every other transition alone", () => {
    expect(findTransformPlacedZoom(before.replace('transition="el-zoom-in-top"', 'transition="el-zoom-in-top" :gpu-acceleration="false"'))).toEqual([]);
    expect(findTransformPlacedZoom(before.replace('transition="el-zoom-in-top"', ':gpuAcceleration="false" transition="el-zoom-in-bottom"'))).toEqual([]);
    expect(findTransformPlacedZoom(before.replace('transition="el-zoom-in-top"', ""))).toEqual([]);
    expect(findTransformPlacedZoom(before.replace("el-zoom-in-top", "el-fade-in-linear"))).toEqual([]);
    expect(findTransformPlacedZoom(before.replace('transition="el-zoom-in-top"', ":transition=\"'el-zoom-in-top'\""))).toHaveLength(1);
  });

  it("finds a transform given to the fade that transform-placed poppers use", () => {
    expect(findTransformedFade(".el-fade-in-linear-enter-from { opacity: 0; transform: scale(0.96); }")).toHaveLength(1);
    expect(findTransformedFade(".el-fade-in-linear-enter-active { transition: opacity 0.2s, transform 0.2s; }")).toHaveLength(1);
    expect(findTransformedFade(".el-fade-in-linear-enter-active { transition: opacity 0.2s linear; }")).toEqual([]);
    expect(findTransformedFade(".el-zoom-in-top-enter-from { transform: scale(0.96); }")).toEqual([]);
  });

  it("holds in the source", () => {
    const drift = sources().flatMap((path) => findPopperDrift(path, readFileSync(new URL(path, root), "utf8")).map((finding) => `${path}: ${finding.found}`));
    // To fix a line this prints: add :gpu-acceleration="false" to the tag, so
    // Element places it with top and left and the transform is the zoom's.
    expect(drift).toEqual([]);
  });
});
