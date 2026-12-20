// The interface language at run time: which one is shown, which catalogs are
// in memory, and how the others arrive.
//
// Language packs are bundled locally: changing a preference never sends user
// content to a translation service and works without an external network.
//
// Each language is a chunk of its own (localeCatalogs in vite.config.ts builds
// them out of messages/*.ts and locales/*.json). The page fetches the language
// it is about to show and nothing else: the app mounts once that one is in
// (localeReady), and choosing another language fetches it before switching, so
// neither moment shows a message key in place of its text.
import { createI18n } from "vue-i18n";
import type { Composer } from "vue-i18n";
import { watch } from "vue";
import { isStaleChunkError, reloadOnceForStaleChunk } from "../staleChunk";
import { LOCALE_STORAGE_KEY, SUPPORTED_LOCALES, preferredLocale, resolveLocale, type Locale } from "./locales";

export interface MessageTree { [key: string]: string | MessageTree }
export interface LocaleSources {
  /** Catalogs that are already in memory. */
  preloaded: Record<string, MessageTree>;
  /** How to fetch each supported language. */
  loaders: Record<string, () => Promise<MessageTree>>;
}
type LoadFailure = (locale: Locale, cause: unknown) => void;

const FALLBACK: Locale = "en";

/**
 * index.ts makes the one instance the app uses. The sources are a parameter
 * so that the fetching can be tested with loaders a test controls.
 */
export function createLocaleRuntime({ preloaded, loaders }: LocaleSources) {
  /** The catalogs installed so far, by language. */
  const messageCatalogs = Object.fromEntries(SUPPORTED_LOCALES.map(locale => [locale, preloaded[locale] ?? {}])) as Record<Locale, MessageTree>;
  const installed = new Set<Locale>(SUPPORTED_LOCALES.filter(locale => locale in preloaded));
  const loading = new Map<Locale, Promise<void>>();

  function detectLocale(): Locale {
    let saved: string | null = null;
    try { saved = typeof localStorage !== "undefined" ? localStorage.getItem(LOCALE_STORAGE_KEY) : null; } catch { /* Private mode. */ }
    const languages = typeof navigator === "undefined" ? [] : navigator.languages?.length ? navigator.languages : [navigator.language];
    return preferredLocale(saved, languages);
  }
  const short: Intl.DateTimeFormatOptions = { year: "numeric", month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false };
  // The date alone, e.g. when a room was created.
  const day: Intl.DateTimeFormatOptions = { year: "numeric", month: "numeric", day: "numeric" };
  const datetimeFormats = Object.fromEntries(SUPPORTED_LOCALES.map(locale => [locale, locale === "en"
    ? { short: { ...short, month: "short" as const }, day: { ...day, month: "short" as const } }
    : { short, day }]));
  const i18n = createI18n({
    legacy: false, locale: detectLocale(), fallbackLocale: FALLBACK, messages: preloaded, datetimeFormats,
    // English is the fallback and is not fetched for a reader of another
    // language: the coverage test keeps every language complete, so a healthy
    // build never needs it. If a key is missing all the same, English is
    // fetched then, and its text replaces the key as soon as it arrives.
    missing(locale, key) {
      const shown = resolveLocale(composer().locale.value);
      if (shown && installed.has(shown) && !installed.has(FALLBACK)) void loadLocaleMessages(FALLBACK).catch(() => { /* The key stays; the next miss tries again. */ });
      if (import.meta.env.DEV) console.warn(`[i18n] Not found '${key}' key in '${locale}' locale messages.`);
    },
  });
  function composer(): Composer { return i18n.global as unknown as Composer; }
  function getLocale(): Locale { return resolveLocale(composer().locale.value) ?? "en"; }

  /** Fetches one language's strings and installs them. Resolves at once when they are already here. */
  function loadLocaleMessages(locale: Locale): Promise<void> {
    if (installed.has(locale)) return Promise.resolve();
    let load = loading.get(locale);
    if (!load) {
      load = loaders[locale]!().then(catalog => {
        messageCatalogs[locale] = catalog;
        composer().setLocaleMessage(locale, catalog);
        installed.add(locale);
      }).finally(() => { loading.delete(locale); });
      loading.set(locale, load);
    }
    return load;
  }

  let reportLoadFailure: LoadFailure = (locale, cause) => { console.error(`[i18n] could not load the ${locale} language pack`, cause); };
  /** Lets the app say so when a chosen language could not be fetched; the page stays in the language it had. */
  function onLocaleLoadFailure(report: LoadFailure): void { reportLoadFailure = report; }

  function remember(locale: Locale): void {
    try { localStorage.setItem(LOCALE_STORAGE_KEY, locale); } catch { /* Session-only preference. */ }
  }
  // The language asked for last. A slow fetch for an earlier choice must not
  // switch the page back when it finally lands.
  let wanted = getLocale();
  function show(locale: Locale, persist: boolean): void {
    composer().locale.value = locale;
    if (persist) remember(locale);
  }
  function switchLocale(value: unknown, persist: boolean): Promise<boolean> {
    const locale = resolveLocale(value);
    if (!locale) return Promise.resolve(false);
    wanted = locale;
    // Already here: the switch is synchronous, as it was when every language shipped in one bundle.
    if (installed.has(locale)) { show(locale, persist); return Promise.resolve(true); }
    return loadLocaleMessages(locale).then(() => {
      if (wanted === locale) show(locale, persist);
      return wanted === locale;
    }, cause => {
      if (wanted !== locale) return false;
      wanted = getLocale();
      // A tab left open across a redeploy asks for a chunk that no longer
      // exists. Reloading heals it, and the choice survives the reload.
      if (isStaleChunkError(cause)) { if (persist) remember(locale); reloadOnceForStaleChunk(); }
      reportLoadFailure(locale, cause);
      return false;
    });
  }
  /**
   * Switches the interface language and remembers the choice. The page changes
   * when the language's strings are in — at once if they already are — and the
   * promise says whether it did. It does not reject.
   */
  function setLocale(locale: Locale | string): Promise<boolean> { return switchLocale(locale, true); }

  /**
   * Resolves when the language the page starts in can be shown. Mount after it:
   * a frame rendered earlier would show message keys.
   */
  const localeReady: Promise<void> = loadLocaleMessages(getLocale()).catch(cause => {
    if (isStaleChunkError(cause)) reloadOnceForStaleChunk();
    console.error(`[i18n] could not load the ${getLocale()} language pack`, cause);
  });

  watch(() => composer().locale.value, locale => {
    if (typeof document !== "undefined" && document.documentElement) document.documentElement.lang = resolveLocale(locale) ?? "en";
  }, { immediate: true, flush: "sync" });
  if (typeof window !== "undefined" && typeof window.addEventListener === "function") window.addEventListener("storage", event => {
    // Another tab chose a language; this one follows without writing it again.
    if (event.key === LOCALE_STORAGE_KEY) void switchLocale(event.newValue, false);
  });

  /** Shared translation entry for presenters outside Vue component setup. */
  function gt(key: string, params?: Record<string, unknown>): string {
    const t = composer().t;
    return params ? t(key, params) : t(key);
  }

  return { i18n, messageCatalogs, getLocale, setLocale, loadLocaleMessages, localeReady, onLocaleLoadFailure, gt };
}
