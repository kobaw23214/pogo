import { afterEach, describe, expect, it } from "vitest";
import { STUDIO_NAV, STUDIO_SECTION_LABELS, studioSettingsTabs } from "@/agent/studioPresentation";
import type { Composer } from "vue-i18n";
import { SUPPORTED_LOCALES, gt, i18n, setLocale } from "./index";

afterEach(() => setLocale("zh-CN"));

/**
 * The Studio rail in all eight languages (ui-details 36, 44): a module is a
 * noun, and a navigation item fits its 208px rail — eighteen Latin letters at
 * most, so nothing is cut off in German.
 */
describe("Studio navigation names", () => {
  it.each(SUPPORTED_LOCALES)("%s: settings tabs use translated personal, workspace and runtime names", (locale) => {
    setLocale(locale);
    const tabs = studioSettingsTabs(true);
    expect(tabs.map(tab => tab.label)).toEqual([
      gt("studioManagement.text500"), gt("notify.settingsTitle"), gt("studioShell.about"), gt("settingsDialog.navWorkspace"), gt("runtimeEnvironment.title"),
    ]);
    for (const tab of tabs) {
      expect(tab.label.trim()).not.toBe("");
      expect(tab.label).not.toMatch(/^(studioManagement|notify|studioShell|settingsDialog|runtimeEnvironment)\./);
    }
    expect(gt("studioShell.personalSettingsNote")).not.toBe("studioShell.personalSettingsNote");
  });

  it.each(SUPPORTED_LOCALES)("%s: names the four renamed modules without 'management' or 'configuration'", (locale) => {
    setLocale(locale);
    const names = [gt("studioShell.navAgents"), gt("studioShell.navModels"), gt("studioShell.navMcp"), gt("studioShell.navSkills")];
    for (const name of names) {
      expect(name, locale).not.toMatch(/管理|配置|設定|management|configuration|verwaltung|konfiguration|gestion|gestión|configuración|관리|설정/i);
      expect(name.trim(), locale).not.toBe("");
    }
    expect(gt("studioShell.navMcp")).toBe("MCP");
  });

  // Every item of the rail, the two that used to be cut off included (German
  // "Erinnerungen und Einstellungen", Japanese "アカウントとセキュリティ").
  it.each(SUPPORTED_LOCALES)("%s: every item fits the rail", (locale) => {
    setLocale(locale);
    for (const name of STUDIO_NAV.map((item) => item.label)) {
      // A Han, kana or hangul glyph is about as wide as two Latin letters.
      const width = [...name].reduce((sum, char) => sum + (/[\u2e80-\u9fff\uac00-\ud7af\u3040-\u30ff]/.test(char) ? 2 : 1), 0);
      expect(width, `${locale}: ${name}`).toBeLessThanOrEqual(18);
    }
  });

  it("uses the same name for a module in the rail and at the top of its page", () => {
    for (const locale of SUPPORTED_LOCALES) {
      setLocale(locale);
      for (const item of STUDIO_NAV.filter((entry) => entry.section !== "rooms")) {
        expect(STUDIO_SECTION_LABELS[item.section], `${locale}: ${item.section}`).toBe(item.label);
      }
    }
  });

  it("counts Agents by each language's own plural", () => {
    const count = (locale: string, n: number) => {
      setLocale(locale);
      return (i18n.global as unknown as Composer).t("studioShell.agentCount", { count: n }, n);
    };
    expect([0, 1, 2].map((n) => count("en", n))).toEqual(["None yet", "1 Agent", "2 Agents"]);
    expect([0, 1, 5].map((n) => count("zh-CN", n))).toEqual(["还没有", "1 个", "5 个"]);
    expect([1, 3].map((n) => count("de", n))).toEqual(["1 Agent", "3 Agents"]);
  });
});
