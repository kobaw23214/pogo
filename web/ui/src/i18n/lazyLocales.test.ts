// How a language's strings arrive in a build: one chunk per language, fetched
// when it is about to be shown. Under vitest the app's own runtime gets every
// catalog preloaded (see localeCatalogs in vite.config.ts), so these tests
// build a runtime of their own over loaders they control.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { watchEffect } from "vue";
import { SUPPORTED_LOCALES } from "./locales";
import { createLocaleRuntime, type MessageTree } from "./runtime";

const catalogs: Record<string, MessageTree> = {
  en: { greeting: { hello: "Hello", onlyEnglish: "English only" } },
  "zh-CN": { greeting: { hello: "你好" } },
  ja: { greeting: { hello: "こんにちは" } },
  fr: { greeting: { hello: "Bonjour" } },
  ko: { greeting: { hello: "안녕하세요" } },
};
interface Deferred { resolve: () => void; reject: (cause: unknown) => void }
let calls: string[];
let held: Record<string, Deferred[]>;
/** Languages whose fetch waits until the test lets it through. */
let hold: Set<string>;
const stale = vi.hoisted(() => ({ reload: vi.fn() }));

vi.mock("../staleChunk", () => ({
  isStaleChunkError: (cause: unknown) => String(cause).includes("dynamically imported module"),
  reloadOnceForStaleChunk: () => stale.reload(),
}));

const loaders = Object.fromEntries(SUPPORTED_LOCALES.map(locale => [locale, () => {
  calls.push(locale);
  if (!hold.has(locale)) return Promise.resolve(catalogs[locale] ?? {});
  return new Promise<MessageTree>((resolve, reject) => {
    (held[locale] ??= []).push({ resolve: () => resolve(catalogs[locale] ?? {}), reject });
  });
}]));

const settle = async () => { for (let i = 0; i < 5; i++) await Promise.resolve(); };
async function start(browserLanguages: string[], saved: string | null = null) {
  const setItem = vi.fn();
  vi.stubGlobal("localStorage", { getItem: () => saved, setItem });
  vi.stubGlobal("navigator", { languages: browserLanguages, language: browserLanguages[0] });
  const listeners: Record<string, (event: { key: string; newValue: string | null }) => void> = {};
  vi.stubGlobal("window", { addEventListener: (type: string, listener: (event: { key: string; newValue: string | null }) => void) => { listeners[type] = listener; } });
  const runtime = createLocaleRuntime({ preloaded: {}, loaders });
  await runtime.localeReady;
  return { ...runtime, setItem, listeners };
}

beforeEach(() => {
  calls = [];
  held = {};
  hold = new Set();
  stale.reload.mockReset();
  vi.spyOn(console, "warn").mockImplementation(() => {});
  vi.spyOn(console, "error").mockImplementation(() => {});
});
afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks(); });

describe("language packs arrive on demand", () => {
  it("fetches the starting language and nothing else", async () => {
    const { gt, getLocale, messageCatalogs } = await start(["zh-CN", "en"]);
    expect(calls).toEqual(["zh-CN"]);
    expect(getLocale()).toBe("zh-CN");
    expect(gt("greeting.hello")).toBe("你好");
    expect(messageCatalogs["zh-CN"]).toEqual(catalogs["zh-CN"]);
    expect(messageCatalogs.ja).toEqual({});
  });

  it("prefers the saved choice over the browser's languages", async () => {
    const { getLocale } = await start(["zh-CN"], "ja");
    expect(calls).toEqual(["ja"]);
    expect(getLocale()).toBe("ja");
  });

  it("switches only once the new language's strings are in, then remembers the choice", async () => {
    const { setLocale, getLocale, gt, setItem } = await start(["en"]);
    hold.add("ja");
    const switched = setLocale("ja-JP");
    await settle();
    // Still English, and still readable: no frame without strings.
    expect(getLocale()).toBe("en");
    expect(gt("greeting.hello")).toBe("Hello");
    expect(setItem).not.toHaveBeenCalled();
    held.ja![0]!.resolve();
    expect(await switched).toBe(true);
    expect(getLocale()).toBe("ja");
    expect(gt("greeting.hello")).toBe("こんにちは");
    expect(setItem).toHaveBeenLastCalledWith("pogo-locale", "ja");
  });

  it("switches synchronously to a language that is already here", async () => {
    const { setLocale, getLocale } = await start(["en"]);
    await setLocale("fr");
    void setLocale("en");
    expect(getLocale()).toBe("en");
    void setLocale("fr");
    expect(getLocale()).toBe("fr");
    // Each language was fetched once, however often it is chosen.
    expect(calls).toEqual(["en", "fr"]);
  });

  it("fetches a language once even when it is asked for twice before it arrives", async () => {
    const { setLocale, getLocale } = await start(["en"]);
    hold.add("ko");
    const first = setLocale("ko"), second = setLocale("ko");
    await settle();
    expect(calls).toEqual(["en", "ko"]);
    held.ko![0]!.resolve();
    expect(await Promise.all([first, second])).toEqual([true, true]);
    expect(getLocale()).toBe("ko");
  });

  it("lets the last choice win when an earlier one arrives late", async () => {
    const { setLocale, getLocale, setItem } = await start(["en"]);
    hold.add("ja");
    const slow = setLocale("ja");
    const fast = setLocale("fr");
    expect(await fast).toBe(true);
    expect(getLocale()).toBe("fr");
    held.ja![0]!.resolve();
    expect(await slow).toBe(false);
    expect(getLocale()).toBe("fr");
    expect(setItem).toHaveBeenCalledTimes(1);
    expect(setItem).toHaveBeenLastCalledWith("pogo-locale", "fr");
  });

  it("keeps the current language when a pack cannot be fetched, says so, and can try again", async () => {
    const { setLocale, getLocale, gt, onLocaleLoadFailure, setItem } = await start(["en"]);
    const report = vi.fn();
    onLocaleLoadFailure(report);
    hold.add("ja");
    const failed = setLocale("ja");
    await settle();
    held.ja![0]!.reject(new Error("network down"));
    expect(await failed).toBe(false);
    expect(getLocale()).toBe("en");
    expect(gt("greeting.hello")).toBe("Hello");
    expect(report).toHaveBeenCalledWith("ja", expect.any(Error));
    expect(setItem).not.toHaveBeenCalled();
    expect(stale.reload).not.toHaveBeenCalled();

    hold.delete("ja");
    expect(await setLocale("ja")).toBe(true);
    expect(getLocale()).toBe("ja");
    expect(calls.filter(locale => locale === "ja")).toHaveLength(2);
  });

  it("reloads once when the pack is gone after a redeploy, keeping the choice for the reload", async () => {
    const { setLocale, setItem } = await start(["en"]);
    hold.add("ja");
    const failed = setLocale("ja");
    await settle();
    held.ja![0]!.reject(new TypeError("Failed to fetch dynamically imported module: /assets/ja-00000000.js"));
    expect(await failed).toBe(false);
    expect(setItem).toHaveBeenLastCalledWith("pogo-locale", "ja");
    expect(stale.reload).toHaveBeenCalledTimes(1);
  });

  it("ignores a language it does not ship", async () => {
    const { setLocale, getLocale, setItem } = await start(["en"]);
    expect(await setLocale("tlh")).toBe(false);
    expect(getLocale()).toBe("en");
    expect(setItem).not.toHaveBeenCalled();
    expect(calls).toEqual(["en"]);
  });

  it("follows another tab's choice without writing it back", async () => {
    const { getLocale, listeners, setItem } = await start(["en"]);
    listeners.storage!({ key: "something-else", newValue: "ja" });
    await settle();
    expect(getLocale()).toBe("en");
    listeners.storage!({ key: "pogo-locale", newValue: "ko" });
    await settle();
    expect(getLocale()).toBe("ko");
    expect(setItem).not.toHaveBeenCalled();
  });
});

describe("English as the fallback is fetched only when a key is missing", () => {
  it("does not fetch English for a reader of a complete language", async () => {
    const { gt } = await start(["zh-CN"]);
    expect(gt("greeting.hello")).toBe("你好");
    await settle();
    expect(calls).toEqual(["zh-CN"]);
  });

  it("fetches English on the first missing key and shows its text from then on", async () => {
    const { gt, i18n } = await start(["zh-CN"]);
    // The key itself for a moment: the same thing a missing translation
    // showed before, when English happened to lack it too.
    expect(gt("greeting.onlyEnglish")).toBe("greeting.onlyEnglish");
    expect(gt("greeting.onlyEnglish")).toBe("greeting.onlyEnglish");
    await settle();
    expect(calls).toEqual(["zh-CN", "en"]);
    expect(gt("greeting.onlyEnglish")).toBe("English only");
    expect(gt("greeting.hello")).toBe("你好");
    expect(i18n.global.fallbackLocale.value).toBe("en");
  });

  it("re-renders in the new language after a switch that had to fetch", async () => {
    const { gt, setLocale } = await start(["en"]);
    const rendered: string[] = [];
    const stop = watchEffect(() => { rendered.push(gt("greeting.hello")); }, { flush: "sync" });
    await setLocale("ja");
    expect(rendered).toEqual(["Hello", "こんにちは"]);
    stop();
  });
});
