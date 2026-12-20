import { shallowRef } from "vue";

/**
 * What became of a service that its owner has seen on its page (ui-details 50): a way back to the
 * version before is said on the list's second line until then, and not after. Kept in this browser,
 * by the notice's id; the newest few hundred are enough.
 */
const KEY = "pogo:web-unit-seen-news";
const KEPT = 200;

function read(): Set<string> {
  try {
    const value: unknown = JSON.parse(globalThis.localStorage?.getItem(KEY) || "[]");
    return new Set(Array.isArray(value) ? value.filter((id): id is string => typeof id === "string").slice(-KEPT) : []);
  } catch {
    return new Set();
  }
}

const seen = shallowRef<Set<string>>(read());

export const newsSeen = (id: string): boolean => seen.value.has(id);

export function markNewsSeen(id: string | undefined): void {
  if (!id || seen.value.has(id)) return;
  const list = [...seen.value, id].slice(-KEPT);
  seen.value = new Set(list);
  try { globalThis.localStorage?.setItem(KEY, JSON.stringify(list)); } catch { /* full or off: this page remembers it */ }
}
