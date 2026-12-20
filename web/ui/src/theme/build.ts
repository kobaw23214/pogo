import { agentColourTokens } from "./agentColors";
import { alpha, luminance, mix, parse, readable } from "./color";

/**
 * A skin, as authored.
 *
 * Twelve colours and two surfaces (a night skin built as a pair states one
 * more, `wash`). That is the entire contract: everything the
 * interface actually styles against — six fills, seven borders, five text
 * weights, a nine-step ramp for each of five semantic colours, shadows, rings,
 * the terminal block, the syntax colours — is derived from these by buildTokens
 * below.
 *
 * The reason for the small seed is not brevity, it is consistency. A skin
 * authored token by token drifts: its hover fill ends up a different distance
 * from its rest fill than the next skin's, and the interface reads as slightly
 * broken in some skins and not others. Deriving means every skin has the same
 * internal proportions and differs only where it is supposed to — in its palette.
 */
export interface ThemeSeed {
  /** Stable id; goes in localStorage and in the data-theme attribute. */
  id: string;
  /** Display name. A proper noun, so it is never translated. */
  name: string;
  mode: "light" | "dark";

  /** The chrome surface: sidebar, dock rail, topbar. */
  page: string;
  /** The content surface: conversation, composer card, dialogs. */
  canvas: string;
  /** Primary text, and the colour every fill and border is mixed towards. */
  ink: string;
  /** Secondary text. Also the comment colour and the scrollbar. */
  muted: string;

  /**
   * The one saturated colour: live state, focus, progress, active session —
   * and, on a skin built as a pair of opposite hues, the affirmative solid too
   * (see `solid`).
   */
  accent: string;
  success: string;
  warning: string;
  danger: string;
  /** A fifth hue, for the type/violet slot in syntax and the context chart. */
  violet: string;

  /**
   * The affirmative solid (Send, Approve, a switch that is on). Defaults to
   * the skin's own ink, the strongest contrast it has: a near-black button on
   * paper, a light one on a dark canvas. That is the house pair. A skin built
   * on two opposite hues states its accent here instead (themes.ts, `pair`):
   * the accent is half of what such a skin is, and the solid is where it is
   * seen at rest. Whatever it is, it has to read at 4.5:1 on the canvas and
   * carry a label at 4.5:1 (contrast.test.ts).
   */
  solid?: string;

  /**
   * What the accent's washes are mixed from, where that cannot be the accent:
   * a chosen row, selected text, the fill of an @Agent pill, a match in a
   * search.
   *
   * A wash is the accent mixed most of the way into the canvas. On a skin
   * whose accent is the opposite of its surface that mix passes through grey —
   * gold a fifth of the way into navy is a dull olive — and on a dark surface
   * there is enough of the surface in it for that to show (on paper there is
   * not: cobalt into cream is a clean pale blue). So a night pair states a
   * bright tone of the surface's own hue here, and its washes are lifts of the
   * surface with the accent as the text on them: gold on a deeper blue, which
   * is the pair again. The solid steps of the ramp (light-3, light-5) stay the
   * accent.
   */
  wash?: string;

  /**
   * Tokens the skin states outright; each replaces the derived value of the
   * same name, and the derivations that read a surface read the stated one.
   *
   * Only the house skin uses it. Paper was drawn by hand before skins existed —
   * its fills and lines are warmer than any mix of white towards its ink can
   * produce, which is the point of it — and the design boards are drawn in those
   * exact values. No other skin has business here: it is derived, so it keeps
   * the proportions every other skin has.
   */
  authored?: Tokens;

  /**
   * The terminal block: command output and the shell panel.
   *
   * Explicit per skin rather than derived, and always dark. Terminal output is
   * the one surface with its own convention, and every family has a night side
   * — so a day skin takes its own family's night surface here instead of
   * inventing a grey. That is why Porcelain's output block is Lantern's navy
   * and not a washed-out beige.
   */
  term: { bg: string; fg: string };
}

/** The built token set: CSS custom property name → value. */
export type Tokens = Record<string, string>;

/** WCAG's text threshold. Small text below it is a readability bug, not a taste. */
export const TEXT_CONTRAST = 4.5;
/** What the edge of a control needs against the surface it is on (WCAG 1.4.11). */
export const CONTROL_CONTRAST = 3;

/** The least step, in contrast ratio, that still reads as "one level quieter".
 *  It is the distance Paper keeps between secondary and placeholder text. */
const TEXT_STEP = 1.25;

/** contrast is the WCAG ratio between two colours, 1 (none) to 21. */
export function contrast(a: string, b: string): number {
  const x = luminance(a);
  const y = luminance(b);
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
}

/** The ratio a colour keeps on the surface where it is hardest to read. */
function weakest(color: string, surfaces: readonly string[]): number {
  return Math.min(...surfaces.map((surface) => contrast(color, surface)));
}

/**
 * legible returns `color` if it already reads at `target` on every surface, and
 * otherwise the nearest colour that does.
 *
 * A palette's ink is not necessarily a reachable endpoint, so both
 * real luminance extremes are tried, in bounded 1/255 steps, and the candidate
 * with the least RGB displacement from the original wins — the correction is
 * as small as the threshold allows, and keeps the colour's own hue.
 */
export function legible(color: string, surfaces: readonly string[], target = TEXT_CONTRAST): string {
  if (weakest(color, surfaces) >= target) return color;
  const original = parse(color);
  const distance = (candidate: string) => {
    const rgb = parse(candidate);
    return (rgb.r - original.r) ** 2 + (rgb.g - original.g) ** 2 + (rgb.b - original.b) ** 2;
  };
  const endpoints = ["#000000", "#ffffff"];
  let best: string | undefined;
  for (const endpoint of endpoints) {
    if (weakest(endpoint, surfaces) < target) continue;
    for (let step = 1; step <= 255; step++) {
      const candidate = mix(color, endpoint, step / 255);
      if (weakest(candidate, surfaces) < target) continue;
      if (!best || distance(candidate) < distance(best)) best = candidate;
      break;
    }
  }
  // All supported skins have a qualifying endpoint. For an arbitrary future
  // palette whose surfaces straddle the threshold, return the strongest
  // available extreme rather than loop indefinitely or emit an invalid token.
  return best ?? endpoints.reduce((a, b) => (weakest(a, surfaces) >= weakest(b, surfaces) ? a : b));
}

/**
 * buildTokens turns a seed into every variable the app and Element Plus read.
 *
 * The percentages are the design, and they are the same for all skins:
 *
 *   fills     canvas → ink at 2/4/6/9/13/18%   (rest, hover, press ladder)
 *   borders   canvas → ink at 9/14/20/28/34/42/50%
 *   text      ink, ink→canvas 15%, muted, muted→canvas 30%, muted→canvas 50%
 *   ramps     colour → canvas at 30/50/70/80/90%  (Element's light-3 … light-9)
 *
 * Element's own light-N means "N tenths towards white"; towards the canvas is the
 * same thing on a light skin and the only sensible reading on a dark one, where a
 * tint has to sit *on* the canvas rather than glow above it.
 *
 * TEXT IS THE ONE PLACE A PALETTE IS CORRECTED. The four text levels are small
 * type on every surface of the app, and a palette is easily tuned for its own
 * canvas alone — the published editor palettes this shipped with until
 * 2026-12-03 were: Solarized's and Everforest's body colours sat under 4.5:1
 * on their own chrome. So each level starts from the formula above
 * and is then moved, by the least amount that works, until it reads at 4.5:1
 * on every surface text rests on: the canvas, the chrome, the overlay, and the
 * hover and selected fills. Placeholder text is measured on the canvas only,
 * which is the surface of an input. A level that had to move pushes the level
 * above it just far enough to stay one step louder, so a corrected skin keeps
 * its hierarchy instead of collapsing into one grey. A palette that already
 * passes comes through untouched; contrast.test.ts pins both halves.
 */
export function buildTokens(seed: ThemeSeed): Tokens {
  const { canvas, ink, muted, mode } = seed;
  const dark = mode === "dark";
  const authored = seed.authored ?? {};
  // own() is the derived value unless the skin states that token outright. It
  // is used wherever a later derivation reads the value; everything else is
  // replaced by the final spread at the bottom.
  const own = (name: string, derived: string) => authored[name] ?? derived;

  const fill = (amount: number) => mix(canvas, ink, amount);
  const line = (amount: number) => mix(canvas, ink, amount);
  // The pale steps are washes; `tint` is what they are mixed from (see
  // ThemeSeed.wash). For every colour but a night pair's accent it is the
  // colour itself.
  const ramp = (name: string, color: string, tint = color) => ({
    base: color,
    l3: mix(color, canvas, 0.3),
    l5: mix(color, canvas, 0.5),
    l7: mix(tint, canvas, 0.7),
    l8: mix(tint, canvas, 0.8),
    l9: own(`--el-color-${name}-light-9`, mix(tint, canvas, dark ? 0.86 : 0.9)),
    d2: own(`--el-color-${name}-dark-2`, mix(color, dark ? "#ffffff" : "#000000", 0.14)),
  });

  const primary = ramp("primary", seed.accent, seed.wash);
  const success = ramp("success", seed.success);
  const warning = ramp("warning", seed.warning);
  const danger = ramp("danger", seed.danger);
  const info = ramp("info", muted);

  // The surfaces text rests on, as the skin ends up painting them.
  const overlay = own("--el-bg-color-overlay", dark ? fill(0.05) : canvas);
  const fillLighter = own("--el-fill-color-lighter", fill(0.04));
  const fillLight = own("--el-fill-color-light", fill(0.06));
  const fillBase = own("--el-fill-color", fill(0.09));
  // A row on the chrome — a rail's module, a sidebar's session — hovered and
  // current. The fills above are mixed from the canvas, and on a skin whose
  // chrome is a shade darker than its canvas (every day skin but Paper) they
  // can land on the chrome's own colour, and the row disappears; these two are
  // mixed from the chrome instead.
  const chromeHover = own("--pg-chrome-hover", mix(seed.page, ink, 0.05));
  const chromeActive = own("--pg-chrome-active", mix(seed.page, ink, 0.1));
  // The edge of a control that is off: an empty checkbox, an unchosen radio,
  // a switch at rest. Such a control is told from the page by its edge alone,
  // so the edge has to be seen — 3:1 on the surfaces a form sits on (WCAG
  // 1.4.11) — where the borders above are quiet dividers at half of that.
  const controlEdge = own("--pg-control-edge", legible(line(0.5), [canvas, seed.page, overlay, fill(0.02)], CONTROL_CONTRAST));

  const activitySurfaces = [canvas, fillLighter, fillLight];
  const activity = (color: string) => legible(color, activitySurfaces);
  const link = own("--pg-link-color", mix(dark ? "#91c4f2" : "#205e96", ink, 0.1));

  // ── Text ────────────────────────────────────────────────────────────────
  // Every surface a line of text can rest on: the canvas, the chrome, the
  // overlay (the canvas on a light skin, a lifted fill on a dark one), a row
  // at rest in a tinted block, hovered, and selected, and the same row on the
  // chrome.
  const textSurfaces = [canvas, seed.page, overlay, fillLighter, fillLight, fillBase, chromeHover, chromeActive];
  // louder keeps a level one step above the corrected level below it — by the
  // palette's own step where that was smaller than TEXT_STEP, so a skin whose
  // lower level did not move is not moved either.
  const louder = (color: string, below: string, belowWas: string) => {
    const step = Math.min(TEXT_STEP, weakest(color, textSurfaces) / weakest(belowWas, textSurfaces));
    return legible(color, textSurfaces, Math.max(TEXT_CONTRAST, weakest(below, textSurfaces) * step));
  };
  const textRegularWas = mix(ink, canvas, 0.15);
  const textSecondary = own("--el-text-color-secondary", legible(muted, textSurfaces));
  const textRegular = own("--el-text-color-regular", louder(textRegularWas, textSecondary, muted));
  const textPrimary = own("--el-text-color-primary", louder(ink, textRegular, textRegularWas));
  const textPlaceholder = legible(mix(muted, canvas, 0.3), [canvas]);
  // A semantic colour used as text: its darker (on a dark skin, lighter) ramp
  // step, read on the neutral surfaces and on its own wash, which is where a
  // status label or a selected chip puts it.
  const asText = (r: ReturnType<typeof ramp>) => legible(r.d2, [...textSurfaces, r.l9]);

  // The affirmative solid is the strongest contrast the skin has: its ink. On
  // paper that is a near-black button; on a dark canvas it is a light one
  // (ui-details 12), and the accent is spent on live state only. A skin built
  // as a pair states its accent as the solid instead (ThemeSeed.solid).
  const solid = own("--pg-solid", seed.solid ?? (dark ? textPrimary : mix(textPrimary, canvas, 0.06)));
  const onSolid = readable(solid);
  // Hover eases the solid towards the surface. Where a mid-tone solid would
  // take its label under the text threshold that way (a cobalt eased towards
  // white under a white label), it deepens away from the label instead.
  const eased = dark ? mix(solid, canvas, 0.14) : mix(solid, "#ffffff", 0.16);
  const solidHover = contrast(onSolid, eased) >= TEXT_CONTRAST ? eased : mix(solid, onSolid === "#ffffff" ? "#000000" : "#ffffff", 0.12);

  // ── What a program prints in colour ─────────────────────────────────────
  // The sixteen colours escape codes ask for (a build's and a service's output,
  // LogLines.vue), as this skin draws them: the status colours' text for red,
  // green and yellow — a program's red is the page's red — the link's blue, a
  // teal between the blue and the green, a magenta of its own (the violet slot
  // is not always violet: Fig's is a sky blue), and the text levels for black
  // and white. Each reads at 4.5:1 on every surface text rests on; the bright
  // ones are the hue a step lighter (ansiContrast.test.ts).
  const onText = (color: string) => legible(color, textSurfaces);
  const deeper = (color: string) => onText(mix(color, dark ? "#ffffff" : "#000000", 0.14));
  const brighter = (color: string) => onText(mix(color, dark ? "#ffffff" : canvas, dark ? 0.25 : 0.15));
  const teal = mix(link, seed.success, 0.5);
  const magenta = mix(dark ? "#d98ad3" : "#a8459f", ink, 0.08);
  const ansi: Tokens = {
    "--pg-ansi-black": textPrimary,
    "--pg-ansi-red": own("--pg-danger-text", asText(danger)),
    "--pg-ansi-green": own("--pg-success-text", asText(success)),
    "--pg-ansi-yellow": own("--pg-warning-text", asText(warning)),
    "--pg-ansi-blue": onText(link),
    "--pg-ansi-magenta": deeper(magenta),
    "--pg-ansi-cyan": deeper(teal),
    "--pg-ansi-white": textRegular,
    "--pg-ansi-bright-black": textSecondary,
    "--pg-ansi-bright-red": brighter(seed.danger),
    "--pg-ansi-bright-green": brighter(seed.success),
    "--pg-ansi-bright-yellow": brighter(seed.warning),
    "--pg-ansi-bright-blue": brighter(link),
    "--pg-ansi-bright-magenta": brighter(magenta),
    "--pg-ansi-bright-cyan": brighter(teal),
    "--pg-ansi-bright-white": textPrimary,
  };

  // Shadows are tinted with the ink on light skins — a neutral grey shadow on a
  // warm surface reads as dirt — and plain black on dark ones, where the only way
  // to suggest height is to remove light.
  const shade = dark ? "#000000" : ink;
  const s = (a: number) => alpha(shade, dark ? a * 2.2 : a);

  const semantic = (name: string, r: ReturnType<typeof ramp>): Tokens => ({
    [`--el-color-${name}`]: r.base,
    [`--el-color-${name}-light-3`]: r.l3,
    [`--el-color-${name}-light-5`]: r.l5,
    [`--el-color-${name}-light-7`]: r.l7,
    [`--el-color-${name}-light-8`]: r.l8,
    [`--el-color-${name}-light-9`]: r.l9,
    [`--el-color-${name}-dark-2`]: r.d2,
  });

  const derived: Tokens = {
    ...semantic("primary", primary),
    ...semantic("success", success),
    ...semantic("warning", warning),
    ...semantic("danger", danger),
    // Element treats error as a synonym of danger and reads both.
    ...semantic("error", ramp("error", seed.danger)),
    ...semantic("info", info),

    "--el-bg-color": canvas,
    "--el-bg-color-page": seed.page,
    "--el-bg-color-overlay": overlay,

    "--el-text-color-primary": textPrimary,
    "--el-text-color-regular": textRegular,
    "--el-text-color-secondary": textSecondary,
    "--el-text-color-placeholder": textPlaceholder,
    "--el-text-color-disabled": mix(muted, canvas, 0.5),

    "--el-border-color-extra-light": line(0.09),
    "--el-border-color-lighter": line(0.14),
    "--el-border-color-light": line(0.2),
    "--el-border-color": line(0.28),
    "--el-border-color-dark": line(0.34),
    "--el-border-color-darker": line(0.42),
    "--el-border-color-hover": line(0.5),

    "--el-fill-color-blank": canvas,
    "--el-fill-color-extra-light": fill(0.02),
    "--el-fill-color-lighter": fillLighter,
    "--el-fill-color-light": fillLight,
    "--el-fill-color": fillBase,
    "--el-fill-color-dark": fill(0.13),
    "--el-fill-color-darker": fill(0.18),

    "--pg-chrome-hover": chromeHover,
    "--pg-chrome-active": chromeActive,
    "--pg-control-edge": controlEdge,

    "--el-disabled-bg-color": fillLight,
    "--el-disabled-text-color": own("--el-text-color-disabled", mix(muted, canvas, 0.5)),
    "--el-disabled-border-color": own("--el-border-color-light", line(0.2)),
    "--el-mask-color": alpha(dark ? "#000000" : ink, 0.45),

    "--el-box-shadow-lighter": `0 1px 2px ${s(0.04)}`,
    "--el-box-shadow-light": `0 1px 2px ${s(0.04)}, 0 6px 18px ${s(0.06)}`,
    "--el-box-shadow": `0 2px 6px ${s(0.06)}, 0 14px 38px ${s(0.1)}`,
    "--el-box-shadow-dark": `0 4px 12px ${s(0.1)}, 0 24px 56px ${s(0.14)}`,

    // ── App tokens ────────────────────────────────────────────────────────
    "--pg-ring": `0 0 0 3px ${alpha(seed.accent, dark ? 0.3 : 0.18)}`,
    "--pg-accent-wash": primary.l9,
    "--pg-accent-line": alpha(seed.accent, dark ? 0.45 : 0.3),
    // The segmented control. Its track is the selected-row fill; the chosen
    // segment is the canvas on a light skin and, on a dark one, a fill lifted
    // above the track, since a dark canvas under a lighter track would read as
    // a hole rather than a raised chip. The shadow is the lift under it.
    "--pg-segment-thumb": dark ? fill(0.2) : canvas,
    "--pg-shadow-raised": `0 1px 2px ${s(0.08)}`,
    // A card that floats over the conversation: the composer, the task list
    // when it is open, a card waiting on the person. On a light skin it is the
    // canvas lifted by the soft shadow. On a dark one a shadow shows nothing,
    // so the card is the lighter surface (--el-bg-color-overlay) inside its
    // 1px line and casts none (board 12). The sheet a confirmation becomes on
    // a phone throws its shadow upward. A zero shadow rather than `none`: the
    // value is used in a list with the focus ring.
    "--pg-shadow-float": dark ? "0 0 0 0 transparent" : own("--el-box-shadow-light", `0 1px 2px ${s(0.04)}, 0 6px 18px ${s(0.06)}`),
    "--pg-shadow-sheet": dark ? "0 0 0 0 transparent" : `0 -8px 24px ${s(0.08)}`,
    // What is drawn on such a card. The pale fills are mixed from the canvas,
    // and on a dark skin the card is already lighter than they are — a hovered
    // row or the step in progress would vanish into it — so there they are
    // mixed from the card's own surface. A well is the opposite: a block set
    // into the card (a command, a change), which on a dark skin is the page's
    // own dark behind the card.
    "--pg-float-fill": dark ? mix(overlay, ink, 0.05) : fillLighter,
    "--pg-float-fill-strong": dark ? mix(overlay, ink, 0.09) : fillLight,
    "--pg-float-well": dark ? seed.page : fillLighter,

    // The accent and the three status colours, as text. The raw ones are for
    // dots, fills and borders: Paper's clay is 4.3:1 on white, fine for a live
    // dot and too light for a word.
    "--pg-accent-text": asText(primary),
    "--pg-success-text": asText(success),
    "--pg-warning-text": asText(warning),
    "--pg-danger-text": asText(danger),

    // Reading links keep a recognizable blue across skins. Mixing towards the
    // skin's ink keeps them legible on both the canvas and subtle hover fills.
    "--pg-link-color": link,

    // Local to the new execution layers. Semantic tokens also meet the text
    // threshold so the same colour can label a state as well as draw its icon.
    "--pg-activity-text": activity(textRegularWas),
    "--pg-activity-muted": activity(muted),
    "--pg-activity-live": activity(seed.accent),
    "--pg-activity-error": activity(seed.danger),
    "--pg-activity-warning": activity(seed.warning),
    "--pg-activity-link": activity(link),

    // The citation chip: a quiet fill with the accent on top. Dark skins can
    // reuse the ramp's d2 step; light ones cannot — an accent light enough to
    // be a dot (Paper's clay; before 2026-12-03 Everforest's olive and
    // Solarized's blue) sits under 4.5:1 on the chip fill even at d2, so the
    // light fg mixes 36% towards black (theme.test.ts pins the contrast).
    "--pg-cite-bg": dark ? fill(0.06) : fill(0.05),
    "--pg-cite-bg-hover": fill(0.09),
    "--pg-cite-fg": dark ? mix(seed.accent, "#ffffff", 0.14) : mix(seed.accent, "#000000", 0.36),
    "--pg-cite-line": alpha(seed.accent, dark ? 0.5 : 0.35),

    "--pg-solid": solid,
    "--pg-solid-hover": solidHover,
    "--pg-on-solid": onSolid,

    // The tooltip is a floating chip over an unknown surface, so it inverts on
    // light skins and lifts on dark ones rather than sharing either.
    "--pg-tooltip-bg": dark ? fill(0.16) : mix(ink, "#000000", 0.06),
    "--pg-tooltip-fg": dark ? ink : mix(canvas, "#ffffff", 0.5),

    "--pg-term-bg": seed.term.bg,
    "--pg-term-fg": seed.term.fg,
    "--pg-term-line": mix(seed.term.bg, seed.term.fg, 0.14),
    "--pg-term-fill": mix(seed.term.bg, seed.term.fg, 0.1),

    // Syntax: five hues plus the comment, mapped onto the semantic colours the
    // skin already declared. Nudged towards the ink on light skins, where a
    // colour chosen to be seen as a dot or a fill lands a shade too light as
    // a word of code on paper.
    "--pg-syn-comment": muted,
    "--pg-syn-string": dark ? seed.success : mix(seed.success, ink, 0.12),
    "--pg-syn-number": dark ? seed.accent : mix(seed.accent, ink, 0.12),
    "--pg-syn-keyword": dark ? seed.danger : mix(seed.danger, ink, 0.12),
    "--pg-syn-type": dark ? seed.violet : mix(seed.violet, ink, 0.12),
    "--pg-syn-func": dark ? seed.warning : mix(seed.warning, ink, 0.12),

    ...ansi,

    // The context meter's four categories, in the order it lists them.
    "--pg-chart-overhead": seed.violet,
    "--pg-chart-user": seed.accent,
    "--pg-chart-assistant": seed.success,
    "--pg-chart-tools": seed.warning,

    // The context panel's categories (ui-details 26), in the fixed order of its
    // bar: one categorical palette for every skin, stepped once for the dark
    // surfaces and validated as a set against both (adjacent pairs: CVD ΔE ≥ 8.4,
    // normal ≥ 19.3). Never cycled, never re-ordered by size. The room kept for
    // compaction is a neutral; the free room is the track itself.
    "--pg-ctx-messages": dark ? "#3987e5" : "#2a78d6",
    "--pg-ctx-system-tools": dark ? "#d95926" : "#eb6834",
    "--pg-ctx-mcp-tools": dark ? "#199e70" : "#1baf7a",
    "--pg-ctx-system-prompt": dark ? "#c98500" : "#eda100",
    "--pg-ctx-skills": dark ? "#d55181" : "#e87ba4",
    "--pg-ctx-memory": "#008300",
    "--pg-ctx-mcp-instructions": dark ? "#9085e9" : "#6250d6",
    "--pg-ctx-reserve": alpha(muted, dark ? 0.7 : 0.55),

    // The ten colours an Agent can be given, each in its step for this side
    // of the skins (agentColors.ts, where their contrast is accounted for).
    ...agentColourTokens(dark),

    "--pg-scroll-thumb": alpha(muted, dark ? 0.38 : 0.28),
    "--pg-scroll-thumb-strong": alpha(muted, dark ? 0.55 : 0.4),
    "--pg-scroll-thumb-hover": alpha(muted, dark ? 0.75 : 0.62),
    "--pg-selection-bg": primary.l8,

    // Mermaid runs in JS and cannot read scoped styles, so it reads these.
    "--pg-diagram-node": fill(0.06),
    "--pg-diagram-alt": mix(canvas, seed.warning, dark ? 0.14 : 0.1),
    "--pg-diagram-cluster": mix(canvas, seed.wash ?? seed.accent, dark ? 0.1 : 0.06),
  };

  // A stated token has to be one the builder knows: a typo would otherwise add
  // a variable nothing reads and leave the real one derived.
  for (const name of Object.keys(authored)) {
    if (!(name in derived)) throw new Error(`skin ${seed.id} states an unknown token: ${name}`);
  }
  return { ...derived, ...authored };
}
