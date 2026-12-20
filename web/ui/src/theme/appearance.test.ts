import { afterEach, describe, expect, it, vi } from "vitest";

/**
 * Following the system or held to a side, and the family worn (theme/index.ts).
 *
 * There is no DOM in this project's test run: the document, the browser's
 * store and the system's light-or-dark are stood in for here, and the module
 * is loaded afresh for each case, as a page load would.
 */
const SKIN = "pogo:theme", FAMILY = "pogo:theme-family";

function browser({ skin, family, dark = false }: { skin?: string; family?: string; dark?: boolean } = {}) {
  const store = new Map<string, string>();
  if (skin) store.set(SKIN, skin);
  if (family) store.set(FAMILY, family);
  const root = { style: { setProperty: vi.fn(), colorScheme: "" }, dataset: {} as Record<string, string>, classList: { toggle: vi.fn() } };
  let listener: ((event: { matches: boolean }) => void) | undefined;
  const media = { matches: dark, addEventListener: (_: string, fn: (event: { matches: boolean }) => void) => { listener = fn; } };
  vi.stubGlobal("localStorage", { getItem: (key: string) => store.get(key) ?? null, setItem: (key: string, value: string) => void store.set(key, value), removeItem: (key: string) => void store.delete(key) });
  // Vue makes itself a <template> as soon as it sees a document.
  vi.stubGlobal("document", { documentElement: root, createElement: () => ({}) });
  vi.stubGlobal("matchMedia", () => media);
  return { store, root, system(next: boolean) { media.matches = next; listener?.({ matches: next }); } };
}

async function page() {
  vi.resetModules();
  const theme = await import("./index");
  theme.initTheme();
  return theme;
}

afterEach(() => vi.unstubAllGlobals());

describe("the four families", () => {
  it("hold every skin once: a light side and its dark counterpart, the default pair first", async () => {
    browser();
    const { THEME_FAMILIES, THEMES, familyOf } = await page();
    expect(THEME_FAMILIES.map((family) => [family.id, family.light.id, family.dark.id])).toEqual([
      ["paper", "paper", "graphite"], ["porcelain", "porcelain", "lantern"], ["lotus", "lotus", "camellia"], ["wisteria", "wisteria", "fig"],
    ]);
    for (const family of THEME_FAMILIES) expect([family.light.mode, family.dark.mode], family.id).toEqual(["light", "dark"]);
    expect(THEME_FAMILIES.flatMap((family) => [family.light.id, family.dark.id]).sort()).toEqual(THEMES.map((skin) => skin.id).sort());
    expect(familyOf("camellia").id).toBe("lotus");
    expect(familyOf("no-such-skin").id).toBe("paper");
  });
});

describe("a browser that never chose", () => {
  it("follows the system in the first family, and records nothing", async () => {
    const world = browser();
    const theme = await page();
    expect([theme.appearance.value, theme.currentThemeId.value]).toEqual(["system", "paper"]);
    world.system(true);
    expect(theme.currentThemeId.value).toBe("graphite");
    world.system(false);
    expect(theme.currentThemeId.value).toBe("paper");
    expect([...world.store.keys()]).toEqual([]);
  });
});

describe("following the system", () => {
  it("wears the family that was chosen, each side at its hour", async () => {
    const world = browser({ family: "porcelain", dark: true });
    const theme = await page();
    expect([theme.appearance.value, theme.currentThemeId.value, theme.currentFamily.value.id]).toEqual(["system", "lantern", "porcelain"]);
    world.system(false);
    expect(theme.currentThemeId.value).toBe("porcelain");
    expect(world.store.has(SKIN)).toBe(false);
  });

  it("takes another family without being held to a skin", async () => {
    const world = browser();
    const theme = await page();
    theme.chooseFamily("lotus");
    expect([theme.appearance.value, theme.currentThemeId.value]).toEqual(["system", "lotus"]);
    expect([world.store.get(FAMILY), world.store.has(SKIN)]).toEqual(["lotus", false]);
    world.system(true);
    expect(theme.currentThemeId.value).toBe("camellia");
  });

  it("falls back to the first family when the stored one is unknown", async () => {
    browser({ family: "gone" });
    expect((await page()).currentThemeId.value).toBe("paper");
  });
});

describe("holding to a side", () => {
  it("is what a stored skin means: the system's hour does not change it", async () => {
    const world = browser({ skin: "lotus" });
    const theme = await page();
    expect([theme.appearance.value, theme.currentThemeId.value]).toEqual(["light", "lotus"]);
    world.system(true);
    expect(theme.currentThemeId.value).toBe("lotus");
  });

  it("keeps the family: dark from Porcelain is Lantern", async () => {
    const world = browser({ family: "porcelain" });
    const theme = await page();
    theme.chooseAppearance("dark");
    expect([theme.appearance.value, theme.currentThemeId.value]).toEqual(["dark", "lantern"]);
    expect(world.store.get(SKIN)).toBe("lantern");
    theme.chooseAppearance("light");
    expect([theme.appearance.value, theme.currentThemeId.value, world.store.get(SKIN)]).toEqual(["light", "porcelain", "porcelain"]);
  });

  it("takes another family on the side it is held to", async () => {
    const world = browser({ skin: "graphite" });
    const theme = await page();
    theme.chooseFamily("wisteria");
    expect([theme.appearance.value, theme.currentThemeId.value, world.store.get(SKIN)]).toEqual(["dark", "fig", "fig"]);
  });

  it("can be let go: following again clears the skin and keeps the family", async () => {
    const world = browser({ skin: "fig" });
    const theme = await page();
    theme.chooseAppearance("system");
    expect([theme.appearance.value, theme.currentThemeId.value]).toEqual(["system", "wisteria"]);
    expect([world.store.has(SKIN), world.store.get(FAMILY)]).toEqual([false, "wisteria"]);
    world.system(true);
    expect(theme.currentThemeId.value).toBe("fig");
  });

  it("holds a retired skin's successor, in its family", async () => {
    browser({ skin: "nord" });
    const theme = await page();
    expect([theme.appearance.value, theme.currentThemeId.value, theme.currentFamily.value.id]).toEqual(["dark", "lantern", "porcelain"]);
  });

  // The command palette names a skin outright.
  it("is what choosing a skin by name does", async () => {
    const world = browser({ dark: true });
    const theme = await page();
    theme.applyTheme("wisteria");
    expect([theme.appearance.value, theme.currentThemeId.value, world.store.get(SKIN), world.store.get(FAMILY)]).toEqual(["light", "wisteria", "wisteria", "wisteria"]);
  });
});

describe("a glance at a skin", () => {
  it("paints it without choosing it, and puts the chosen one back", async () => {
    const world = browser();
    const theme = await page();
    const version = theme.themeVersion.value;
    theme.previewTheme("lantern");
    expect(world.root.dataset.theme).toBe("lantern");
    expect(world.root.style.colorScheme).toBe("dark");
    expect([theme.currentThemeId.value, theme.appearance.value, theme.themeVersion.value]).toEqual(["paper", "system", version]);
    expect([...world.store.keys()]).toEqual([]);
    theme.previewTheme(null);
    expect([world.root.dataset.theme, world.root.style.colorScheme]).toEqual(["paper", "light"]);
    theme.previewTheme("no-such-skin");
    expect(world.root.dataset.theme).toBe("paper");
  });
});
