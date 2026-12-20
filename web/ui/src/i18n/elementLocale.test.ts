// Element Plus's own strings ride in the language packs. Under vitest every
// pack is in memory from the start, so importing the app's i18n registers all
// eight; in a build each registers when its chunk loads.
import { describe, expect, it } from "vitest";
import "./index";
import { elementLocale, registerElementLocale } from "./elementLocale";
import { SUPPORTED_LOCALES } from "./locales";

describe("Element Plus strings come with the language pack", () => {
  it("has them for every language the app ships, under the app's own language ids", () => {
    for (const locale of SUPPORTED_LOCALES) {
      const language = elementLocale(locale);
      expect(language, locale).toBeDefined();
      // Element names its files in lower case: zh-CN is "zh-cn" there.
      expect(language!.name, locale).toBe(locale.toLowerCase());
      expect(typeof (language!.el as { messagebox: { confirm: string } }).messagebox.confirm, locale).toBe("string");
    }
  });

  it("speaks the language, not Element's English default", () => {
    const cancel = (locale: string) => (elementLocale(locale)!.el as { messagebox: { cancel: string } }).messagebox.cancel;
    expect(cancel("zh-CN")).toBe("取消");
    expect(cancel("en")).toBe("Cancel");
    for (const locale of SUPPORTED_LOCALES) if (locale !== "en") expect(cancel(locale), locale).not.toBe("Cancel");
  });

  it("has nothing for a language whose pack never loaded", () => {
    expect(elementLocale("tlh")).toBeUndefined();
    registerElementLocale("tlh", { name: "tlh", el: {} });
    expect(elementLocale("tlh")?.name).toBe("tlh");
  });
});
