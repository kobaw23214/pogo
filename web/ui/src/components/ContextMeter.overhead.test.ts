import { describe, expect, it, vi } from "vitest";
import { createI18n } from "vue-i18n";
import contextMeter from "@/i18n/messages/contextMeter";
import contextUsage from "@/i18n/messages/contextUsage";

vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), useSSRContext: () => ({ modules: new Set() }) }));
vi.mock("vue-i18n", async original => ({
  ...(await original() as Record<string, unknown>),
  useI18n: () => {
    const composer = meterI18n("zh-CN").global;
    return {
      t: (key: string, params?: Record<string, string | number>) => params ? composer.t(key, params) : composer.t(key),
      te: (key: string) => composer.te(key),
    };
  },
}));

// The server's itemized overhead comes with stable keys. Every key the
// server sends must have copy in both locales.

// Every prompt section key agent.PromptPart* can produce.
const SECTION_KEYS = ["base", "project", "ui", "skills", "memory", "citations", "agent", "runtime", "other", "background", "mcp_deferred", "skill_tools"];

function leaves(value: unknown, prefix = ""): Record<string, string> {
  if (!value || typeof value !== "object") return {};
  return Object.fromEntries(Object.entries(value).flatMap(([key, child]) =>
    typeof child === "string" ? [[prefix + key, child]] : Object.entries(leaves(child, `${prefix}${key}.`))));
}
const parameters = (message: string) => [...message.matchAll(/\{([A-Za-z][A-Za-z0-9_]*)\}/g)].map((match) => match[1]!).sort();

const meterI18n = (locale: "zh-CN" | "en") => createI18n({
  legacy: false, locale, fallbackLocale: false,
  messages: { "zh-CN": { contextMeter: contextMeter.messages["zh-CN"], contextUsage: contextUsage.messages["zh-CN"] }, en: { contextMeter: contextMeter.messages.en, contextUsage: contextUsage.messages.en } },
});

describe("context meter overhead breakdown", () => {
  it("ships matching Chinese and English part labels for every server key", () => {
    const chinese = leaves(contextMeter.messages["zh-CN"].overheadParts), english = leaves(contextMeter.messages.en.overheadParts);
    expect(Object.keys(chinese).sort()).toEqual(Object.keys(english).sort());
    for (const key of Object.keys(english)) {
      expect(chinese[key]?.trim(), `overheadParts.${key}`).toBeTruthy();
      expect(parameters(chinese[key]!), `overheadParts.${key} parameters`).toEqual(parameters(english[key]!));
    }
    for (const locale of ["zh-CN", "en"] as const) {
      const i18n = meterI18n(locale);
      const t = i18n.global.t as (key: string, params?: Record<string, string | number>) => string;
      for (const key of SECTION_KEYS) {
        expect(i18n.global.te(`contextMeter.overheadParts.sections.${key}`), `${locale} section ${key}`).toBe(true);
      }
      expect(t("contextMeter.overheadParts.skillTools", { name: "agent-workflows", n: 4 })).toMatch(/agent-workflows.*4/);
      expect(t("contextMeter.overheadParts.mcp", { name: "github", n: 12 })).toMatch(/github.*12/);
    }
  });

});
