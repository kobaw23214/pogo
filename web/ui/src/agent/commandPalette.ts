import type { Component } from "vue";
import { fuzzyScore } from "./fuzzy";

// The command palette's rows and how typing narrows them (ui-details 24).
// Sessions, with their state, and actions, with their keys; and between them,
// when what is typed names no session, the sessions where it was said.

export interface PaletteItem {
  id: string;
  label: string;
  icon?: Component;
  /** A session's state, drawn at the right in place of its time. */
  status?: "waiting" | "running";
  /** Words at the right: when a session was last active, or "Current". */
  detail?: string;
  /** Key caps at the right, for an action with a shortcut. */
  keys?: string[];
  /** Colours drawn as a swatch: a skin's chrome, canvas and accent. */
  swatch?: string[];
  /** The one in use: the highlight starts on it. */
  current?: boolean;
  /** Picking it opens a list of its own in the palette instead (the skins). */
  submenu?: PaletteSubmenu;
  /** What was said in that session that matched, drawn beside its name with the match marked. */
  quote?: string;
}

export interface PaletteSubmenu {
  heading: string;
  placeholder: string;
  hint: string;
  items: PaletteItem[];
}

export interface PaletteGroup {
  id: string;
  heading: string;
  items: PaletteItem[];
}

/** How well a label answers what was typed: the words in order beat letters scattered through it. */
export function paletteScore(query: string, label: string): number | null {
  const q = query.trim().toLowerCase();
  if (!q) return 0;
  const text = label.toLowerCase();
  const at = text.indexOf(q);
  if (at >= 0) return 1000 - at + (at === 0 ? 100 : 0);
  return fuzzyScore(q, text);
}

/** The items that match, best first; with nothing typed, the first `idle` as they come. */
export function narrow(query: string, items: readonly PaletteItem[], idle: number, matched: number): PaletteItem[] {
  if (!query.trim()) return items.slice(0, idle);
  return items
    .map((item, order) => ({ item, order, score: paletteScore(query, item.label) }))
    .filter((x): x is { item: PaletteItem; order: number; score: number } => x.score !== null)
    .sort((a, b) => b.score - a.score || a.order - b.order)
    .slice(0, matched)
    .map((x) => x.item);
}

/** How many sessions found by what was said in them are listed. */
export const PALETTE_FOUND_MAX = 6;

/**
 * Sessions most recent first; the five latest when nothing is typed, up to
 * eight matches. `found` are sessions the server matched by what was said in
 * them (the owner asks; the palette only draws): they come after the sessions
 * matched by name, without one that is already there, and before the actions.
 */
export function paletteGroups(query: string, sessions: PaletteGroup, actions: PaletteGroup, found?: PaletteGroup): PaletteGroup[] {
  const named = narrow(query, sessions.items, 5, 8);
  const taken = new Set(named.map((item) => item.id));
  const said = found && query.trim() ? found.items.filter((item) => !taken.has(item.id)).slice(0, PALETTE_FOUND_MAX) : [];
  return [
    { ...sessions, items: named },
    ...(found ? [{ ...found, items: said }] : []),
    { ...actions, items: narrow(query, actions.items, actions.items.length, actions.items.length) },
  ].filter((group) => group.items.length);
}

/**
 * A quoted passage as it is read: a heading's "##", backticks and stars taken
 * out, the lines run together. The sidebar's search results quote this way
 * too (walkthrough 25).
 */
export function plainQuote(text: string): string {
  return text.replace(/(^|\s)#{1,6}\s+/g, "$1").replace(/[`*]/g, "").replace(/\s+/g, " ").trim();
}

/**
 * A quoted passage cut for one line: the match a few characters in, so the
 * row's ellipsis falls after it, and Markdown's marks taken out (a heading's
 * "##", backticks) since the line is read, not rendered.
 */
export function quoteAround(text: string, query: string, lead = 14): string {
  const plain = plainQuote(text);
  const needle = query.trim().toLowerCase();
  const at = needle ? plain.toLowerCase().indexOf(needle) : -1;
  if (at <= lead) return plain;
  return `…${plain.slice(at - lead)}`;
}
