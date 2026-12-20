/**
 * The colours an Agent can be given: its tile (AgentAvatar.vue) and the row of
 * swatches in its editor (AgentColorPicker.vue).
 *
 * An Agent stores the `id`, a hex the server checks against the same list
 * (web/studio_look.go; agentColors.test.ts holds the two together). The id is
 * not what is drawn. Each colour has two steps, one for the day skins and one
 * for the night skins, and buildTokens hands the one for the skin in use to
 * the page as `--pg-agent-<name>`: a colour stated once, taken as far as it has
 * to go to read on every skin. agentColors.test.ts holds each step to it, on
 * every skin:
 *
 *   - the mark on a tile (1.5px lines on 8% of the colour over the surface the
 *     tile sits on) at 3:1 or more;
 *   - the skin's ink for a filled control (--pg-on-solid: white by day,
 *     near-black by night), the tick on a chosen swatch, at 4.5:1 or more.
 *
 * Until 2026-12-04 there were six, drawn as their ids on every skin: four of
 * them were under 3:1 on a day tile (amber 1.9:1), indigo under it on a night
 * one. Those six keep their ids and their look; their day steps are the
 * nearest that read.
 *
 * The order is the row the editor shows (two rows of five on a phone). It
 * keeps every pair of neighbours apart, across and down, for normal vision
 * (OKLab ΔE ≥ 15) and under simulated protanopia and deuteranopia (≥ 7, with
 * the colour's name on each swatch as the second cue). The four added
 * colours sit a step darker by day and lighter by night than the six, which
 * is what keeps them apart from the hues next to them.
 */
export const AGENT_COLOURS = [
  { id: "#5965e8", name: "indigo", light: "#5965e8", dark: "#7587f3" },
  { id: "#2fa37c", name: "green", light: "#058662", dark: "#2fa37c" },
  { id: "#e8734a", name: "orange", light: "#c5521c", dark: "#e8734a" },
  { id: "#4a90c2", name: "blue", light: "#327bac", dark: "#4a90c2" },
  { id: "#d6474b", name: "red", light: "#ac2531", dark: "#e54151" },
  { id: "#1f9aa5", name: "teal", light: "#046869", dark: "#65d2d3" },
  { id: "#d9a036", name: "amber", light: "#966c01", dark: "#d9a036" },
  { id: "#6b7a8f", name: "slate", light: "#3f4855", dark: "#959fae" },
  { id: "#c65d8f", name: "pink", light: "#ba5285", dark: "#c65d8f" },
  { id: "#9061d8", name: "violet", light: "#6e32a8", dark: "#c9a9f5" },
] as const;
export type AgentColour = (typeof AGENT_COLOURS)[number];
export type AgentColourName = AgentColour["name"];

/** What an Agent stores, in the order the editor shows them. */
export const AGENT_COLOR_IDS: readonly string[] = AGENT_COLOURS.map((colour) => colour.id);

/** The colour of an Agent that has none, or one this page does not know. */
export const DEFAULT_AGENT_COLOR = AGENT_COLOURS[0].id;

/** The colour an Agent's stored value names; anything else is the first. */
export function agentColour(id: string | undefined): AgentColour {
  const wanted = (id ?? "").toLowerCase();
  return AGENT_COLOURS.find((colour) => colour.id === wanted) ?? AGENT_COLOURS[0];
}

/** The skin's variable for a colour: what a tile or a swatch paints with. */
export const agentColourVar = (colour: AgentColour) => `var(--pg-agent-${colour.name})`;

/** The tokens buildTokens adds for a skin: each colour's step for the skin's side. */
export function agentColourTokens(dark: boolean): Record<string, string> {
  return Object.fromEntries(AGENT_COLOURS.map((colour) => [`--pg-agent-${colour.name}`, dark ? colour.dark : colour.light]));
}
