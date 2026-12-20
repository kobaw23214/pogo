/**
 * What "written against the tokens" means, as code.
 *
 * Three rules, each one a place where the source had drifted into dozens of
 * near-identical literals (ui-details 10, 11):
 *
 *   type     nothing is set below 12px, and nothing between two steps of the
 *            scale (12.5, 13.5) — it takes the step's token instead.
 *   radius   a corner is one of the four tokens or the pill. Up to 4px is left
 *            alone: that is a detail (a progress bar, a tick, inline code), not
 *            a surface with a shape.
 *   colour   a semantic colour used as text is its -text token, the one that
 *            is held to 4.5:1 on every skin; the raw colour is for dots, fills
 *            and borders.
 *
 * The same functions drive the one-off rewrite (scripts/style-tokens.mjs) and
 * the guard that keeps the source from drifting back (styleRules.test.ts), so
 * the two cannot disagree about what counts.
 *
 * Plain text in, plain text out: nothing here knows about files or the DOM.
 */

export type StyleRule = "type" | "unit" | "radius" | "colour";

export interface StyleFinding {
  rule: StyleRule;
  /** Offset of the text to replace, in the string that was scanned. */
  index: number;
  /** The text as written. */
  found: string;
  /** What it should be, or null when a person has to choose (see radiusToken). */
  fix: string | null;
}

/** The token a font size belongs to, or null when the size is fine as written. */
export function fontToken(px: number): string | null {
  if (px < 12.5 && px !== 12) return "var(--pg-font-note)";
  if (px < 13.5 && px !== 13 && px > 12) return "var(--pg-font-aux)";
  if (px < 14 && px > 13) return "var(--pg-font-ui)";
  return null;
}

/**
 * A length in pixels as the same length in root ems (ui-details 46): equal at
 * the browser's default text size of 16px, and following the reader's own
 * setting — 200% doubles it. Text sizes and line heights are written this
 * way; icons and lines stay in pixels.
 */
export function remOf(px: number): string {
  return `${Number((px / 16).toFixed(4))}rem`;
}

/**
 * The token a corner radius belongs to.
 *
 * "" means leave it (4px and under). null means it is off the scale but sits
 * exactly between two steps — 10px is as near to 8 as to 12 — and which one is
 * right depends on what the element is: a control takes 8, a container 12.
 */
export function radiusToken(px: number): string | null {
  if (px <= 4) return "";
  if (px <= 6) return "var(--pg-radius-tag)";
  if (px < 10) return "var(--pg-radius-control)";
  if (px === 10) return null;
  if (px <= 14) return "var(--pg-radius-card)";
  if (px <= 24) return "var(--pg-radius-bubble)";
  return "var(--pg-radius-full)";
}

const SEMANTIC_TEXT: Record<string, string> = {
  primary: "var(--pg-accent-text)",
  success: "var(--pg-success-text)",
  warning: "var(--pg-warning-text)",
  danger: "var(--pg-danger-text)",
  error: "var(--pg-danger-text)",
};

const PX = /(?<![\w.-])(\d*\.?\d+)px\b/g;

/**
 * findStyleDrift scans stylesheet text for the three kinds of drift.
 *
 * It reads declarations, not a syntax tree: `font-size:` and the `font:`
 * shorthand, `border-radius:` and its corner longhands, and `color:` exactly
 * (not border-color, background-color or a custom property). That is enough
 * for CSS as it is written in this project, and a regex that finds a little
 * too much in a comment only makes the comment agree with the code.
 */
export function findStyleDrift(css: string): StyleFinding[] {
  const findings: StyleFinding[] = [];

  // A size off the scale goes to its step; any other size in pixels to the
  // same size in rem, so text follows the reader's setting.
  for (const match of css.matchAll(/(?<![\w-])font-size\s*:\s*(\d*\.?\d+)px/g)) {
    const px = Number(match[1]);
    if (px === 0) continue;
    const token = fontToken(px);
    const found = `${match[1]}px`;
    findings.push({ rule: token ? "type" : "unit", index: match.index + match[0].length - found.length, found, fix: token ?? remOf(px) });
  }

  for (const match of css.matchAll(/(?<![\w-])line-height\s*:\s*(\d*\.?\d+)px/g)) {
    const px = Number(match[1]);
    if (px === 0) continue;
    const found = `${match[1]}px`;
    findings.push({ rule: "unit", index: match.index + match[0].length - found.length, found, fix: remOf(px) });
  }

  // font: [style] [weight] SIZE[/line-height] family — the first length is
  // the size, a length after "/" the line height.
  for (const match of css.matchAll(/(?<![\w-])font\s*:\s*([^;{}]+)/g)) {
    const valueAt = match.index + match[0].length - match[1].length;
    let first = true;
    for (const length of match[1].matchAll(PX)) {
      const px = Number(length[1]);
      const lineHeight = /\/\s*$/.test(match[1].slice(0, length.index));
      if (px === 0) { first = false; continue; }
      const token = first && !lineHeight ? fontToken(px) : null;
      findings.push({ rule: token ? "type" : "unit", index: valueAt + length.index, found: length[0], fix: token ?? remOf(px) });
      first = false;
    }
  }

  for (const match of css.matchAll(/(?<![\w-])border(?:-(?:top|bottom|start|end)-(?:left|right|start|end))?-radius\s*:\s*([^;{}]+)/g)) {
    const valueAt = match.index + match[0].length - match[1].length;
    for (const length of match[1].matchAll(PX)) {
      const fix = radiusToken(Number(length[1]));
      if (fix === "") continue;
      findings.push({ rule: "radius", index: valueAt + length.index, found: length[0], fix });
    }
  }

  for (const match of css.matchAll(/(?<![\w-])color\s*:\s*(var\(--el-color-(primary|success|warning|danger|error)\))/g)) {
    findings.push({ rule: "colour", index: match.index + match[0].length - match[1].length, found: match[1], fix: SEMANTIC_TEXT[match[2]] });
  }

  return findings.sort((a, b) => a.index - b.index);
}

/** The stretches of a source file that are stylesheet text. */
export function styleRegions(path: string, source: string): { start: number; end: number }[] {
  if (!path.endsWith(".vue")) return [{ start: 0, end: source.length }];
  const regions: { start: number; end: number }[] = [];
  for (const block of source.matchAll(/<style\b[^>]*>([\s\S]*?)<\/style>/g)) {
    const start = block.index + block[0].indexOf(">") + 1;
    regions.push({ start, end: start + block[1].length });
  }
  // A static style="" in the template is CSS too. A bound :style is script.
  const template = /<template\b[^>]*>[\s\S]*<\/template>/.exec(source);
  if (template) {
    for (const attribute of template[0].matchAll(/(?<=[\s"'])style="([^"]*)"/g)) {
      const start = template.index + attribute.index + 'style="'.length;
      regions.push({ start, end: start + attribute[1].length });
    }
  }
  return regions.sort((a, b) => a.start - b.start);
}

/** Every finding in a source file, with offsets into the file itself. */
export function findFileDrift(path: string, source: string): StyleFinding[] {
  return styleRegions(path, source).flatMap(({ start, end }) =>
    findStyleDrift(source.slice(start, end)).map((finding) => ({ ...finding, index: finding.index + start })),
  );
}

/** Apply fixes to a source string. Findings without a fix are left as written. */
export function applyFixes(source: string, findings: readonly StyleFinding[]): string {
  let out = source;
  for (const finding of [...findings].sort((a, b) => b.index - a.index)) {
    if (finding.fix === null) continue;
    out = out.slice(0, finding.index) + finding.fix + out.slice(finding.index + finding.found.length);
  }
  return out;
}

// ── Poppers placed by a transform ───────────────────────────────────────────

/**
 * Element places a tooltip or a popover with an inline transform unless told
 * otherwise (gpu-acceleration, on by default for el-tooltip and for el-popover
 * with its default fade). An entrance that animates transform then animates
 * the placement as well: the popper is created where its container starts,
 * gets its transform a moment later, and the browser carries it there across
 * the page. In its first frame it sits where it was created, at the foot of
 * the page; the follow-up chips' preview hung its arrow under the window there
 * and the whole page reflowed around a scroll bar for a frame.
 *
 * So: a popper that enters with el-zoom-in-* (whose scale is a transform, see
 * _element.scss) is placed with top and left, `:gpu-acceleration="false"` —
 * as Element's own selects and dropdowns are — and no stylesheet gives the
 * fade that transform-placed poppers use a transform of its own.
 */
export interface PopperFinding {
  /** Offset into the scanned text. */
  index: number;
  /** The tag or rule as written, shortened. */
  found: string;
}

const short = (text: string) => text.replace(/\s+/g, " ").slice(0, 120);

/** Components in a template that enter with a zoom but are placed by a transform. */
export function findTransformPlacedZoom(source: string): PopperFinding[] {
  const template = /<template\b[^>]*>[\s\S]*<\/template>/.exec(source);
  if (!template) return [];
  const findings: PopperFinding[] = [];
  for (const tag of template[0].matchAll(/<[a-zA-Z][\w-]*\s[^>]*?(?<![\w-]):?transition="[^"]*el-zoom-in-[^"]*"[^>]*>/g)) {
    if (/(?<![\w-]):gpu-?[aA]cceleration="false"/.test(tag[0])) continue;
    findings.push({ index: template.index + tag.index, found: short(tag[0]) });
  }
  return findings;
}

/** Stylesheet rules that give Element's fade transitions a transform. */
export function findTransformedFade(css: string): PopperFinding[] {
  const findings: PopperFinding[] = [];
  for (const rule of css.matchAll(/([^{}]*\.el-fade-in[\w-]*[^{}]*)\{([^{}]*)\}/g)) {
    if (/(?<![\w-])transform\s*:|(?<![\w-])transition(?:-property)?\s*:[^;]*(?<![\w-])transform\b/.test(rule[2])) {
      findings.push({ index: rule.index, found: short(rule[1]) });
    }
  }
  return findings;
}

/** Both checks over one source file, with offsets into the file itself. */
export function findPopperDrift(path: string, source: string): PopperFinding[] {
  const fades = styleRegions(path, source).flatMap(({ start, end }) =>
    findTransformedFade(source.slice(start, end)).map((finding) => ({ ...finding, index: finding.index + start })),
  );
  const zooms = path.endsWith(".vue") ? findTransformPlacedZoom(source) : [];
  return [...zooms, ...fades].sort((a, b) => a.index - b.index);
}
