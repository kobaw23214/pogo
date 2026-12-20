// The page's keyboard shortcuts, in one place (ui-details 24). The shortcut
// list (⌘/), the command palette's action rows and every button's tooltip
// read their keys from here, so a key is written down once.
//
// Eleven, no more, and none a browser keeps for itself (⌘T, ⌘W, ⌘N, ⌘L, ⌘R…):
// the set follows what people already know from ChatGPT's web app. On
// Windows and Linux ⌘ is Ctrl. The eleventh, ⌘⇧Enter, is the side question
// (parity 4): Enter sends the box's words into the conversation, ⌘⇧Enter
// asks them beside it. None of the others, and nothing the composer does
// with Enter, uses it.

import type { MessageOrigin } from "@/api/types";
import { isTaskNotice } from "./timeline";

interface ExchangeLike { finished?: boolean; answer?: unknown; user?: { text: string; origin?: MessageOrigin } }

export type ShortcutId =
  | "palette" | "newSession" | "send" | "newline" | "sideQuestion" | "stop"
  | "editLast" | "rightPanel" | "sidebar" | "copyLast" | "shortcutList";

interface Combo {
  /** ⌘ on a Mac, Ctrl elsewhere. */
  mod?: boolean;
  shift?: boolean;
  /** KeyboardEvent.key, lower case for letters. */
  key: string;
  /** KeyboardEvent.code, for layouts where the key gives another character. */
  code?: string;
  /** How the key itself is written. */
  label: string;
}

export interface Shortcut {
  id: ShortcutId;
  combo: Combo;
  /** Handled by the page wherever focus is, rather than by one control. */
  global: boolean;
}

export const SHORTCUTS: readonly Shortcut[] = [
  { id: "palette", combo: { mod: true, key: "k", code: "KeyK", label: "K" }, global: true },
  { id: "newSession", combo: { mod: true, shift: true, key: "o", code: "KeyO", label: "O" }, global: true },
  { id: "send", combo: { key: "Enter", label: "Enter" }, global: false },
  { id: "newline", combo: { shift: true, key: "Enter", label: "Enter" }, global: false },
  { id: "sideQuestion", combo: { mod: true, shift: true, key: "Enter", label: "Enter" }, global: true },
  { id: "stop", combo: { key: "Escape", label: "Esc" }, global: false },
  { id: "editLast", combo: { key: "ArrowUp", label: "↑" }, global: false },
  { id: "rightPanel", combo: { mod: true, key: "\\", code: "Backslash", label: "\\" }, global: true },
  { id: "sidebar", combo: { mod: true, shift: true, key: "s", code: "KeyS", label: "S" }, global: true },
  { id: "copyLast", combo: { mod: true, shift: true, key: "c", code: "KeyC", label: "C" }, global: true },
  { id: "shortcutList", combo: { mod: true, key: "/", code: "Slash", label: "/" }, global: true },
];

const byId = new Map(SHORTCUTS.map((shortcut) => [shortcut.id, shortcut]));
// Local controls (save, file search) use the same spelling without adding
// another page-wide shortcut or changing which keys the page intercepts.
type ShortcutLabel = ShortcutId | Pick<Combo, "mod" | "shift" | "label">;
const labelCombo = (shortcut: ShortcutLabel) => typeof shortcut === "string" ? byId.get(shortcut)!.combo : shortcut;

interface PlatformHint { platform?: string; userAgent?: string; userAgentData?: { platform?: string } }

/** Whether ⌘ is the modifier: macOS, and iPadOS with a keyboard. */
export function isMacPlatform(nav: PlatformHint | undefined = typeof navigator === "undefined" ? undefined : navigator as PlatformHint): boolean {
  if (!nav) return false;
  const name = nav.userAgentData?.platform || nav.platform || nav.userAgent || "";
  return /mac|iphone|ipad|ipod/i.test(name);
}

/** The keys one after another, for a row of key caps: ["⌘", "⇧", "O"] or ["Ctrl", "Shift", "O"]. */
export function shortcutKeys(id: ShortcutLabel, mac = isMacPlatform()): string[] {
  const combo = labelCombo(id);
  const keys: string[] = [];
  if (combo.mod) keys.push(mac ? "⌘" : "Ctrl");
  if (combo.shift) keys.push(mac && combo.mod ? "⇧" : "Shift");
  keys.push(combo.label);
  return keys;
}

/** The keys as one word, for a tooltip: "⌘⇧O" on a Mac, "Ctrl+Shift+O" elsewhere. */
export function shortcutText(id: ShortcutLabel, mac = isMacPlatform()): string {
  const keys = shortcutKeys(id, mac);
  const combo = labelCombo(id);
  return mac && combo.mod ? keys.join("") : keys.join("+");
}

/** A button's label stays plain; its tip carries this computer's keys. */
export function shortcutTip(id: ShortcutId, text: string, mac = isMacPlatform()): { text: string; shortcut: string } {
  return { text, shortcut: shortcutText(id, mac) };
}

type KeyLike = Pick<KeyboardEvent, "key" | "code" | "metaKey" | "ctrlKey" | "shiftKey" | "altKey">;

/**
 * Which of the page-wide shortcuts a key press is, if any. Only the ones with
 * ⌘/Ctrl are matched here; Enter, Esc and ↑ belong to the control that has
 * focus. A key is matched by the character it types. A letter is also matched
 * by the key's place when the layout types no Latin letter there (Cyrillic,
 * Greek); punctuation never is, since on another layout that place is another
 * key with its own meaning (⌘- zooms out on a German keyboard).
 */
export function matchShortcut(event: KeyLike, mac = isMacPlatform()): ShortcutId | null {
  const mod = mac ? event.metaKey && !event.ctrlKey : event.ctrlKey && !event.metaKey;
  if (!mod || event.altKey) return null;
  const key = event.key.length === 1 ? event.key.toLowerCase() : event.key;
  const typedAscii = /^[\x20-\x7e]$/.test(key);
  for (const shortcut of SHORTCUTS) {
    const combo = shortcut.combo;
    if (!shortcut.global || !combo.mod || !!combo.shift !== event.shiftKey) continue;
    if (key === combo.key) return shortcut.id;
    if (/^[a-z]$/.test(combo.key) && !typedAscii && event.code === combo.code) return shortcut.id;
  }
  return null;
}

/**
 * What ⌘⇧C copies: the last exchange that someone asked and that has finished
 * with an answer. A task notice opens an exchange nobody asked, and has none.
 */
export function lastAnswered<T extends ExchangeLike>(exchanges: readonly T[]): T | undefined {
  for (let i = exchanges.length - 1; i >= 0; i--) {
    const ex = exchanges[i];
    if (ex.finished && ex.answer && ex.user && !isTaskNotice(ex.user)) return ex;
  }
  return undefined;
}

/** What ↑ brings back into an empty composer: the last question asked. */
export function lastAsked<T extends ExchangeLike>(exchanges: readonly T[]): T | undefined {
  for (let i = exchanges.length - 1; i >= 0; i--) {
    const ex = exchanges[i];
    if (ex.user && !isTaskNotice(ex.user)) return ex;
  }
  return undefined;
}
