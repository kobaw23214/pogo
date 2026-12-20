// The one behaviour of the language runtime that depends on being in a
// browser: text that was rendered as its key re-renders when the fallback
// language arrives later. vue-i18n keeps its messages in a deep ref in a
// browser and in a shallow one elsewhere (it decides when it is loaded, by
// whether `window` exists), and only the deep one notices a language being
// added. So this file gives it a window before anything is imported.
import { describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  (globalThis as { window?: unknown }).window ??= { addEventListener() {} };
});

import { watchEffect } from "vue";
import { createLocaleRuntime, type MessageTree } from "./runtime";

describe("in a browser", () => {
  it("re-renders what was showing a key when the fallback language arrives", async () => {
    vi.stubGlobal("navigator", { languages: ["zh-CN"], language: "zh-CN" });
    vi.spyOn(console, "warn").mockImplementation(() => {});
    let deliverEnglish!: (catalog: MessageTree) => void;
    const fetched: string[] = [];
    const runtime = createLocaleRuntime({
      preloaded: {},
      loaders: {
        "zh-CN": () => { fetched.push("zh-CN"); return Promise.resolve({ greeting: { hello: "你好" } }); },
        en: () => { fetched.push("en"); return new Promise<MessageTree>(resolve => { deliverEnglish = resolve; }); },
      },
    });
    await runtime.localeReady;

    // What a component's render does: read the text inside a reactive effect.
    const rendered: string[] = [];
    const stop = watchEffect(() => { rendered.push(runtime.gt("greeting.onlyEnglish")); }, { flush: "sync" });
    expect(rendered).toEqual(["greeting.onlyEnglish"]);
    expect(fetched).toEqual(["zh-CN", "en"]);

    deliverEnglish({ greeting: { hello: "Hello", onlyEnglish: "English only" } });
    for (let i = 0; i < 5; i++) await Promise.resolve();
    expect(rendered).toEqual(["greeting.onlyEnglish", "English only"]);
    // The language on screen did not change, only what the gap falls back to.
    expect(runtime.getLocale()).toBe("zh-CN");
    expect(runtime.gt("greeting.hello")).toBe("你好");
    stop();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });
});
