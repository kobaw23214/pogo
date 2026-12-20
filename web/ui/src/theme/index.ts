import { computed, ref } from "vue";
import { buildTokens } from "./build";
import type { ThemeSeed, Tokens } from "./build";
import { RETIRED_SKINS, THEME_FAMILY_SEEDS, THEME_SEEDS } from "./themes";

export type { ThemeSeed } from "./build";
export {
  DIAGRAM_PALETTES,
  applyDiagramPalette,
  currentDiagramPalette,
  diagramPaletteId,
  diagramPaletteVersion,
  paletteVariables,
} from "./diagramPalettes";
export type { DiagramPaletteSeed } from "./diagramPalettes";

/** A skin held to, whatever the system says. Absent: the page follows the system. */
const STORAGE_KEY = "pogo:theme";
/** The family worn while following the system; absent, the first one. A key of
 *  its own, so that a build from before it existed reads "nothing chosen" and
 *  follows the system in the default family rather than tripping on a value it
 *  does not know. */
const FAMILY_KEY = "pogo:theme-family";

/**
 * The skins, built once at module load.
 *
 * Eagerly rather than on demand: the whole set is a few kilobytes of derived
 * strings, and building them up front means a bad hex in a palette throws at boot
 * — where it is one stack trace — instead of the first time somebody picks that
 * skin.
 */
export interface Theme extends ThemeSeed {
  tokens: Tokens;
}

export const THEMES: Theme[] = THEME_SEEDS.map((seed) => ({ ...seed, tokens: buildTokens(seed) }));

const byId = new Map(THEMES.map((t) => [t.id, t]));

/** A day skin and its night counterpart (themes.ts, THEME_FAMILY_SEEDS). */
export interface ThemeFamily {
  id: string;
  light: Theme;
  dark: Theme;
}

export const THEME_FAMILIES: ThemeFamily[] = THEME_FAMILY_SEEDS.map((family) => ({ id: family.id, light: byId.get(family.light)!, dark: byId.get(family.dark)! }));

const familyById = new Map(THEME_FAMILIES.map((family) => [family.id, family]));

/** The family a skin belongs to. */
export function familyOf(skinId: string): ThemeFamily {
  return THEME_FAMILIES.find((family) => family.light.id === skinId || family.dark.id === skinId) ?? THEME_FAMILIES[0];
}

/** Following the system, or held to its light or its dark side. */
export type Appearance = "system" | "light" | "dark";

function prefersDark(): boolean {
  return typeof matchMedia === "function" && matchMedia("(prefers-color-scheme: dark)").matches;
}

/**
 * The skin this browser chose, or null when it never chose one.
 *
 * A choice of a skin that has since been retired reads as the skin that took
 * its place (themes.ts, RETIRED_SKINS), so it is still a choice: the page does
 * not fall back to the default and start following the system. The key is
 * left as it was written; nothing else reads it.
 */
export function storedSkin(read: () => string | null = readStored): string | null {
  const id = read();
  if (!id) return null;
  return RETIRED_SKINS[id] ?? id;
}

function readStored(): string | null {
  return read(STORAGE_KEY);
}

function read(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    // Private mode; the choice is then session-only.
    return null;
  }
}

function write(key: string, value: string | null): void {
  try {
    if (value === null) localStorage.removeItem(key);
    else localStorage.setItem(key, value);
  } catch {
    // Private mode — session-only, same as the locale.
  }
}

/** The family this browser follows the system in: the one it chose, or the first. */
export function storedFamily(readKey: () => string | null = () => read(FAMILY_KEY)): ThemeFamily {
  const id = readKey();
  return (id ? familyById.get(id) : undefined) ?? THEME_FAMILIES[0];
}

/**
 * The skin in effect. A ref rather than a plain variable so a component can watch
 * it — the two consumers that cannot read CSS variables (the mermaid runtime and
 * xterm) need to be told when it changes.
 */
export const currentThemeId = ref<string>(resolveInitial());
export const currentTheme = computed(() => byId.get(currentThemeId.value) ?? THEMES[0]);
export const isDark = computed(() => currentTheme.value.mode === "dark");
/**
 * Whether the page follows the system or is held to one side. Held is what a
 * stored skin means; a browser that never chose follows.
 */
export const appearance = ref<Appearance>(initialAppearance());
export const currentFamily = computed(() => familyOf(currentThemeId.value));

/**
 * themeVersion counts applications, including re-applying the same skin.
 *
 * It exists for the JS-side consumers: a diagram already rendered into SVG carries
 * its colours inline, so it has to be re-rendered rather than re-styled, and
 * watching the id would miss nothing today but would silently stop working the
 * first time a skin is edited in place.
 */
export const themeVersion = ref(0);

function resolveInitial(): string {
  const saved = storedSkin();
  if (saved && byId.has(saved)) return saved;
  const family = storedFamily();
  return prefersDark() ? family.dark.id : family.light.id;
}

function initialAppearance(): Appearance {
  const saved = storedSkin();
  return saved && byId.has(saved) ? byId.get(saved)!.mode : "system";
}

/** The skin's colours onto the document, and nothing else: no state, no record. */
function paint(theme: Theme): void {
  const root = document.documentElement;
  for (const [name, value] of Object.entries(theme.tokens)) {
    root.style.setProperty(name, value);
  }
  root.dataset.theme = theme.id;
  root.classList.toggle("dark", theme.mode === "dark");
  root.style.colorScheme = theme.mode;
}

/**
 * applyTheme writes the skin onto the document element.
 *
 * Inline custom properties rather than a stylesheet swap: they win over the :root
 * block in styles.scss without a specificity contest, they cost one pass over a
 * few dozen strings, and there is no moment where two skins are both live. The
 * SCSS block stays as the pre-script paint — see the comment there.
 *
 * Three things ride along with the tokens because they are not tokens:
 *
 *   data-theme    so a rule can key off a specific skin if one ever needs it,
 *                 and so the choice is visible in devtools.
 *   class="dark"  Element Plus' own dark-mode hook: its dark stylesheet (imported
 *                 in main.ts) is scoped to html.dark, which is what supplies the
 *                 handful of framework tokens no skin declares. Our inline
 *                 properties still win wherever both set the same one.
 *   color-scheme  so form controls, the caret and any native scrollbar the
 *                 -webkit- rules do not reach follow the skin.
 */
export function applyTheme(id: string, persist = true): void {
  const theme = byId.get(id) ?? THEMES[0];
  paint(theme);

  currentThemeId.value = theme.id;
  themeVersion.value++;

  // persist is false for the paths that are *following* rather than choosing:
  // the boot paint, the system's dark-mode flip, and a family worn while
  // following. Writing the key there would record a choice nobody made, and
  // the record is exactly what stops the following — one visit in dark would
  // pin the skin forever.
  if (!persist) return;
  appearance.value = theme.mode;
  write(STORAGE_KEY, theme.id);
  // The family goes along, so that going back to following keeps it.
  write(FAMILY_KEY, familyOf(theme.id).id);
}

/**
 * Follow the system, or hold to the light or the dark side. The family stays:
 * someone in Lantern who chooses "light" gets Porcelain, and "follow the
 * system" gives them the pair, each at its hour.
 */
export function chooseAppearance(next: Appearance): void {
  const family = familyOf(currentThemeId.value);
  if (next !== "system") {
    applyTheme(next === "dark" ? family.dark.id : family.light.id);
    return;
  }
  appearance.value = "system";
  write(STORAGE_KEY, null);
  write(FAMILY_KEY, family.id);
  applyTheme(prefersDark() ? family.dark.id : family.light.id, false);
}

/** Another family. Following or held stays as it was. */
export function chooseFamily(id: string): void {
  const family = familyById.get(id) ?? THEME_FAMILIES[0];
  if (appearance.value === "system") {
    write(FAMILY_KEY, family.id);
    applyTheme(prefersDark() ? family.dark.id : family.light.id, false);
    return;
  }
  applyTheme(appearance.value === "dark" ? family.dark.id : family.light.id);
}

/**
 * Show a skin without choosing it — a pointer resting on it in the picker —
 * and, with null, put the chosen one back.
 *
 * Only the colours on the document change. currentThemeId and themeVersion do
 * not, so nothing that redraws itself for a skin (a diagram, the terminal)
 * does so for a glance; they follow once the skin is chosen.
 */
export function previewTheme(id: string | null): void {
  const theme = id === null ? currentTheme.value : byId.get(id);
  if (theme) paint(theme);
}

/**
 * initTheme runs before the app mounts, so the first frame is already in the right
 * skin. It also follows the system while nothing has been chosen explicitly: a
 * laptop that flips to dark at sunset should not leave a light skin behind on a
 * tab that has never been told otherwise.
 */
export function initTheme(): void {
  applyTheme(resolveInitial(), false);
  if (typeof matchMedia !== "function") return;
  matchMedia("(prefers-color-scheme: dark)").addEventListener("change", (e) => {
    if (appearance.value !== "system") return;
    const family = familyOf(currentThemeId.value);
    applyTheme(e.matches ? family.dark.id : family.light.id, false);
  });
}

/** cssVar reads a token off the document, for the JS consumers that need a real
 * colour value rather than a var() reference. */
export function cssVar(name: string, fallback = ""): string {
  const value = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
  return value || fallback;
}
