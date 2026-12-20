import type { ThemeSeed } from "./build";

/**
 * The skins: eight, in four families, each a day side and a night side.
 *
 * Paper and Graphite are the house pair: warm neutrals with a clay accent,
 * drawn by the design boards, calm on purpose. The other three families are
 * each built on two hues from opposite sides of the colour wheel — one is the
 * surface, the other is the accent — because that is what tells one skin from
 * another at a glance:
 *
 *   blue ↔ gold       Porcelain (cream paper, cobalt)    Lantern (navy, gold)
 *   green ↔ pink      Lotus (mint, berry)                Camellia (pine, pink)
 *   violet ↔ green    Wisteria (lilac, emerald)          Fig (aubergine, lime)
 *
 * WHY THESE AND NOT THE FIFTEEN BEFORE. Until 2026-12-03 thirteen of the skins
 * were published editor palettes (Catppuccin, Nord, Tokyo Night, …). Measured in
 * this interface they ran together: seven of the nine dark ones had a surface
 * within 33° of hue of each other, and an accent 1°–45° from that surface, so a
 * skin was a slightly different blue-grey with a slightly different blue on it.
 * What sets those palettes apart is their syntax colours, and this interface is
 * mostly prose. The palettes people single out for their colour — Cobalt2, Ayu,
 * Shades of Purple, Kanagawa, Solarized, Flexoki — put the accent 154°–180°
 * from the surface. These six do the same (136°–174°), and no two skins of a
 * mode come within 60° of each other's surface hue or 40° of each other's
 * accent (theme.test.ts holds both).
 *
 * HOW A PAIR IS KEPT GOOD-LOOKING RATHER THAN LOUD.
 *   - The surface carries its hue quietly (OKLCH chroma 0.01–0.04) and takes
 *     nearly all of the window; the accent is saturated and takes little: the
 *     solid buttons, the focus ring, links, what is live. Two saturated
 *     complements side by side at the same lightness shimmer, so they never
 *     are: by day the accent is nearly 50 points of OKLCH lightness under the
 *     paper, by night some 60 over the surface.
 *   - On a night skin the accent is never thinned into the surface for a
 *     wash (a chosen row, selected text). Complements cancel: gold a fifth of
 *     the way into navy is a dull olive. Those skins state a `wash`, a bright
 *     tone of the surface's own hue, and the accent is the text on it. By day
 *     there is too little of the surface in the mix to matter — cobalt into
 *     cream is a clean pale blue — and the wash is the accent's.
 *   - A status colour that would sit beside the accent moves away from it.
 *     Lantern's accent is gold, so its warning is orange; Lotus' and
 *     Camellia's is pink, so their danger is vermilion; Fig's is lime, so its
 *     success is a blue-green.
 *   - The text of a night skin leans to the accent's side (ivory on navy),
 *     the text of a day skin to the surface's dark (blue-black on cream).
 *
 * The values were chosen in OKLCH and are written here as the sRGB they come
 * to. docs/theme-research.md has the measurements and the palettes studied.
 */

/**
 * A skin built as a pair spends its accent on the affirmative solid (New
 * conversation, Send, a switch that is on): the accent is half of what the skin
 * is, and a person has to see it without waiting for something to run. The
 * house pair keeps the boards' rule — the solid is the ink, the accent is for
 * what is live.
 */
const pair = (seed: Omit<ThemeSeed, "solid">): ThemeSeed => ({ ...seed, solid: seed.accent });

export const THEME_SEEDS: ThemeSeed[] = [
  // ── Light ────────────────────────────────────────────────────────────────
  {
    id: "paper",
    name: "Paper",
    mode: "light",
    // The house skin: warm paper with a clay accent. Its reasoning is in
    // styles.scss — chrome on paper, content on white, one saturated colour spent
    // only on live state.
    page: "#f6f5f2",
    canvas: "#ffffff",
    ink: "#22201d",
    // Secondary text. It was #79736a, which is 4.3:1 on the chrome; ui-details 11
    // takes it a step darker and hands the old value to placeholder text, which
    // is only ever read on white.
    muted: "#6b655d",
    accent: "#bd5f3c",
    success: "#2f8659",
    warning: "#b07d1c",
    danger: "#c0392b",
    violet: "#7a5ea8",
    term: { bg: "#23201d", fg: "#d9d5cf" },
    // Paper is the one skin drawn by hand, and the design boards quote these
    // values directly. Its fills and lines are warmer than white mixed towards
    // its ink can be — that warmth is what makes a transcript on it read as a
    // page rather than a spreadsheet — so they are stated, not derived. The
    // same values are the :root block of styles.scss, which paints before this
    // script runs; fallback.test.ts keeps the two identical.
    authored: {
      "--el-color-primary-light-3": "#cd8163",
      "--el-color-primary-light-5": "#dba38b",
      "--el-color-primary-light-7": "#e9c7b6",
      "--el-color-primary-light-8": "#f1dbd0",
      "--el-color-primary-light-9": "#f9eee8",
      "--el-color-primary-dark-2": "#9c4b2d",
      "--el-color-success-light-3": "#5aa27c",
      "--el-color-success-light-5": "#85bd9f",
      "--el-color-success-light-7": "#b0d7c1",
      "--el-color-success-light-8": "#c6e2d3",
      "--el-color-success-light-9": "#ebf5f0",
      "--el-color-warning-light-3": "#c39a4f",
      "--el-color-warning-light-5": "#d7b782",
      "--el-color-warning-light-7": "#ead4b5",
      "--el-color-warning-light-8": "#f1e3cf",
      "--el-color-warning-light-9": "#faf2e4",
      "--el-color-danger-light-3": "#d06255",
      "--el-color-danger-light-5": "#df8b81",
      "--el-color-danger-light-7": "#edb5ad",
      "--el-color-danger-light-8": "#f4cac4",
      "--el-color-danger-light-9": "#fbedeb",
      "--el-color-error-light-3": "#d06255",
      "--el-color-error-light-5": "#df8b81",
      "--el-color-error-light-7": "#edb5ad",
      "--el-color-error-light-8": "#f4cac4",
      "--el-color-error-light-9": "#fbedeb",

      "--el-text-color-regular": "#46423c",
      "--el-text-color-placeholder": "#79736a",
      "--el-text-color-disabled": "#c2bbb2",

      "--el-border-color-extra-light": "#f1eeea",
      "--el-border-color-lighter": "#e9e5df",
      "--el-border-color-light": "#e1dcd4",
      "--el-border-color": "#d3ccc2",
      "--el-border-color-dark": "#c6bfb4",
      "--el-border-color-darker": "#aca496",
      "--el-border-color-hover": "#b9b1a5",

      "--el-fill-color-extra-light": "#fbfaf8",
      "--el-fill-color-lighter": "#f7f5f1",
      "--el-fill-color-light": "#f2efea",
      "--el-fill-color": "#ece8e2",
      "--el-fill-color-dark": "#e3ded6",
      "--el-fill-color-darker": "#d9d3c9",
      // A rail's row, hovered and current: the board's own fills, which on
      // Paper's chrome are already a step darker than it.
      "--pg-chrome-hover": "#f2efea",
      "--pg-chrome-active": "#ece8e2",
      // The edge of an empty checkbox and of a switch at rest: the boards' own.
      "--pg-control-edge": "#948d82",
      // A function's name in code: a step darker than the warning colour mixed towards the ink (#9f721c,
      // 4.3:1 on white), so it holds 5.1:1 on white and 4.6:1 on the caret line's fill (ui-details 57).
      "--pg-syn-func": "#91671a",

      "--el-mask-color": "rgba(34, 32, 29, 0.4)",
      "--el-box-shadow-lighter": "0 1px 2px rgba(43, 35, 26, 0.04)",
      "--el-box-shadow-light": "0 1px 2px rgba(43, 35, 26, 0.04), 0 6px 18px rgba(43, 35, 26, 0.06)",
      "--el-box-shadow": "0 2px 6px rgba(43, 35, 26, 0.06), 0 14px 38px rgba(43, 35, 26, 0.1)",
      "--el-box-shadow-dark": "0 4px 12px rgba(43, 35, 26, 0.1), 0 24px 56px rgba(43, 35, 26, 0.14)",

      "--pg-ring": "0 0 0 3px rgba(189, 95, 60, 0.16)",
      "--pg-accent-wash": "#f9eee8",
      "--pg-accent-line": "rgba(189, 95, 60, 0.28)",
      "--pg-shadow-raised": "0 1px 2px rgba(43, 35, 26, 0.08)",
      "--pg-shadow-float": "0 1px 2px rgba(43, 35, 26, 0.04), 0 6px 18px rgba(43, 35, 26, 0.06)",
      "--pg-shadow-sheet": "0 -8px 24px rgba(43, 35, 26, 0.08)",
      // ui-details 11 and 27: the accent, danger and warning as text.
      "--pg-accent-text": "#9c4b2d",
      "--pg-danger-text": "#a3271b",
      "--pg-warning-text": "#8a6113",

      "--pg-solid": "#2b2622",
      "--pg-solid-hover": "#443c34",
      "--pg-tooltip-bg": "#2b2622",
      "--pg-tooltip-fg": "#f6f5f2",
      "--pg-selection-bg": "#f1dbd0",
      "--pg-diagram-node": "#f2efea",
      "--pg-diagram-alt": "#f8f2e4",
      "--pg-diagram-cluster": "#f7f1ee",
    },
  },
  pair({
    id: "porcelain",
    name: "Porcelain",
    mode: "light",
    // Blue on cream: the oldest pair there is for something to be read —
    // blue-and-white ware, blue-black ink on a ledger page. The paper is the
    // warm half and takes the window; cobalt is the cool half and takes the
    // buttons; the text is the ink of the same blue, nearly black.
    page: "#f5efdf",
    canvas: "#fdfaf2",
    ink: "#1a263f",
    muted: "#556175",
    accent: "#1b56ca",
    success: "#1e8347",
    warning: "#ba7917",
    danger: "#c9302d",
    violet: "#7f4bb1",
    // Its night side's surface, as every family's terminal block is.
    term: { bg: "#0d1929", fg: "#e7e1d3" },
  }),
  pair({
    id: "lotus",
    name: "Lotus",
    mode: "light",
    // Green and pink, the pond in flower: a pale leaf-green for the surface
    // and a deep berry for the accent. Danger is a vermilion rather than a
    // crimson, so the one red that means "this destroys something" cannot be
    // taken for the button beside it.
    page: "#e7f4ec",
    canvas: "#f6fdf9",
    ink: "#122921",
    muted: "#50655b",
    accent: "#af1863",
    success: "#1d7d3e",
    warning: "#ba7917",
    danger: "#cf3d0b",
    violet: "#7347af",
    term: { bg: "#091b15", fg: "#ede2e1" },
  }),
  pair({
    id: "wisteria",
    name: "Wisteria",
    mode: "light",
    // Lilac and leaf. Violet's true opposite is a yellow-green, which cannot
    // be a button on a light page (a lime bright enough to be lime is 1.3:1 on
    // it), so the day side takes the green next to it, an emerald, and leaves
    // the lime to the night. Success stays a yellower green than the accent.
    page: "#f2edfc",
    canvas: "#fbf9ff",
    ink: "#261f3a",
    muted: "#615b71",
    accent: "#017654",
    success: "#34823b",
    warning: "#ba7917",
    danger: "#c9302d",
    violet: "#7541b8",
    term: { bg: "#211223", fg: "#e8e2eb" },
  }),

  // ── Dark ─────────────────────────────────────────────────────────────────
  {
    id: "graphite",
    name: "Graphite",
    mode: "dark",
    // Paper's night side, and the default for anyone whose system asks for dark:
    // the same warm neutrals inverted, same clay accent, nothing to get used to.
    page: "#1a1917",
    canvas: "#211f1d",
    ink: "#eae6df",
    muted: "#a09a90",
    accent: "#e08a63",
    success: "#5fbb8b",
    warning: "#e0b356",
    danger: "#e57668",
    violet: "#b39ae0",
    term: { bg: "#171614", fg: "#e0dbd3" },
  },
  pair({
    id: "lantern",
    name: "Lantern",
    mode: "dark",
    // Gold on navy, a lit window at night — the pair Cobalt2 and Ayu are known
    // for. The text is a warm ivory rather than a blue-white: on a cool
    // surface it is the warm half of the pair that should be read. Warning is
    // an orange, 33° away from the accent, because gold is taken.
    page: "#0c1728",
    canvas: "#121f32",
    ink: "#ece6d6",
    muted: "#95a3b7",
    accent: "#f7c243",
    // Washes are a brighter blue of the surface, not gold thinned into navy.
    wash: "#5793e6",
    success: "#66d592",
    warning: "#fa934e",
    danger: "#f56b76",
    violet: "#b9a6f3",
    term: { bg: "#07111f", fg: "#e7e1d3" },
  }),
  pair({
    id: "camellia",
    name: "Camellia",
    mode: "dark",
    // Pink on a deep leaf-green, the flower against its own leaves. Danger is
    // an orange-red, 36° from the pink.
    page: "#091b15",
    canvas: "#0f231c",
    ink: "#f0e5e4",
    muted: "#91a89d",
    accent: "#fb9ebb",
    wash: "#47bc96",
    success: "#72dc8c",
    warning: "#eec05b",
    danger: "#f5714e",
    violet: "#b3a8f6",
    term: { bg: "#04130d", fg: "#ede2e1" },
  }),
  pair({
    id: "fig",
    name: "Fig",
    mode: "dark",
    // Lime on aubergine: the skin of the fruit and the flesh under it, and
    // violet's opposite on the wheel. Lime sits between the green of success
    // and the yellow of a warning, so success moves to a blue-green and
    // warning to an amber, 50° and 60° clear of it; and it is a greener lime
    // than a yellow one, to stay 45° from Lantern's gold. The fifth hue is a
    // sky blue, violet being the surface.
    page: "#201122",
    canvas: "#28182b",
    ink: "#e9e4ec",
    muted: "#aa9bb1",
    accent: "#b4ec76",
    wash: "#bf6dcc",
    success: "#52d7c1",
    warning: "#f7ac4d",
    danger: "#f9667a",
    violet: "#7ac8f5",
    term: { bg: "#180b1a", fg: "#e8e2eb" },
  }),
];

/** The skin a first visit gets, per what the system asks for. */
export const DEFAULT_LIGHT = "paper";
export const DEFAULT_DARK = "graphite";

/**
 * The four families: a skin for the day and its counterpart for the night.
 * A person who follows the system wears a family — its day skin while the
 * system is light, its night skin once it turns dark — and the picker offers
 * the four of them rather than eight proper nouns. The first is the default.
 */
export const THEME_FAMILY_SEEDS: readonly { id: string; light: string; dark: string }[] = [
  { id: "paper", light: "paper", dark: "graphite" },
  { id: "porcelain", light: "porcelain", dark: "lantern" },
  { id: "lotus", light: "lotus", dark: "camellia" },
  { id: "wisteria", light: "wisteria", dark: "fig" },
];

/**
 * The skins retired on 2026-12-03, each with the one that takes its place for
 * a browser that had chosen it: the nearest in surface, of the same mode. A
 * stored choice is a choice; it should come back as something like what was
 * picked, not as the default.
 */
export const RETIRED_SKINS: Record<string, string> = {
  "primer-light": "paper",
  latte: "wisteria",
  "rose-pine-dawn": "porcelain",
  "everforest-light": "lotus",
  "solarized-light": "porcelain",
  mocha: "fig",
  "tokyo-night": "lantern",
  nord: "lantern",
  "gruvbox-dark": "graphite",
  "rose-pine": "fig",
  dracula: "fig",
  "one-dark": "lantern",
  "primer-dark": "lantern",
};
