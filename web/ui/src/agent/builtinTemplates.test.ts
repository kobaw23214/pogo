import { afterEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import templateCopy from "@/i18n/messages/agentTemplates";
import { templateText } from "./builtinTemplates";

const seeded = templateCopy.messages["zh-CN"].writing;

describe("a seeded template is shown in the reader's language", () => {
  afterEach(() => setLocale("zh-CN"));

  it("translates the seeded name and description", async () => {
    await setLocale("en");
    expect(templateText(seeded)).toEqual({ name: "Writing partner", description: templateCopy.messages.en.writing.description });
  });

  it("leaves a renamed or rewritten template as its owner wrote it", async () => {
    await setLocale("en");
    expect(templateText({ name: "我的写作", description: seeded.description }).name).toBe("我的写作");
    expect(templateText({ name: seeded.name, description: "改过的说明" })).toEqual({ name: seeded.name, description: "改过的说明" });
  });

  it("has every template in every language", () => {
    const keys = Object.keys(templateCopy.messages["zh-CN"]).sort();
    for (const [locale, copy] of Object.entries(templateCopy.messages)) expect(Object.keys(copy).sort(), locale).toEqual(keys);
  });
});
