// Element Plus's own strings — the buttons of a message box, "no data" in an
// empty select — for the languages whose packs are in memory.
//
// They are not imported here. A language pack carries the Element strings of
// its language and registers them as it loads (localeCatalogs in
// vite.config.ts writes that call into the pack), so a browser downloads one
// language's worth of them instead of eight.
import { shallowReactive } from "vue";
import type { Language } from "element-plus/es/locale";

const languages = shallowReactive<Record<string, Language>>({});

/** Called by a language pack when it loads. */
export function registerElementLocale(locale: string, language: Language): void {
  languages[locale] = language;
}

/**
 * Element's strings for a language, once its pack is in. Before that it is
 * undefined and Element falls back to its built-in English — which nobody
 * sees, because the app only switches to a language after its pack arrived.
 */
export function elementLocale(locale: string): Language | undefined {
  return languages[locale];
}
