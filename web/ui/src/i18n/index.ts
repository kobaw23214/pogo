import { loaders, preloaded } from "virtual:pogo-locales";
import { createLocaleRuntime } from "./runtime";
export { SUPPORTED_LOCALES, LOCALE_LABELS, preferredLocale, resolveLocale, type Locale } from "./locales";
export type { MessageTree } from "./runtime";

// The one runtime of the app, fed with the language packs of this build
// (localeCatalogs in vite.config.ts): a chunk per language in a build, all of
// them in memory under vitest. See runtime.ts for what it does with them.
export const {
  i18n,
  /** The catalogs installed so far, by language. Under vitest every language is installed from the start. */
  messageCatalogs,
  getLocale,
  setLocale,
  loadLocaleMessages,
  localeReady,
  onLocaleLoadFailure,
  gt,
} = createLocaleRuntime({ loaders, preloaded });
