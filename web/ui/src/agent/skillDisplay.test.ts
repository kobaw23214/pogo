import { afterEach, describe, expect, it } from "vitest";
import { messageCatalogs, setLocale, SUPPORTED_LOCALES, type MessageTree } from "@/i18n";
import { NAMED_SKILLS, skillAbout, skillDisplayName, skillNameById, skillOrigin, skillSummary, skillWhenUsed } from "./skillDisplay";

afterEach(() => { void setLocale("en"); });

const office = { name: "office", description: "在 Pogo 内置在线 Office 中读取、编辑和保存 Word/Excel", builtin: true };
const uploaded = { name: "quarterly-report", description: "Builds the quarterly report from the finance export.", builtin: false };

describe("how a skill is shown", () => {
  it("gives a built-in skill a name to read, in the interface language", () => {
    void setLocale("zh-CN");
    expect(skillDisplayName(office)).toBe("办公文档");
    expect(skillSummary(office)).toBe("读写 Word、Excel、PDF");
    expect(skillWhenUsed(office)).toContain("Word");
    void setLocale("en");
    expect(skillDisplayName(office)).toBe("Office documents");
    expect(skillDisplayName({ ...office, name: "agent-workflows" })).toBe("Workflows");
  });

  it("shows an uploaded skill as it came", () => {
    expect(skillDisplayName(uploaded)).toBe("quarterly-report");
    expect(skillSummary(uploaded)).toBe(uploaded.description);
    expect(skillAbout(uploaded)).toBe(uploaded.description);
    expect(skillWhenUsed(uploaded)).toBe("");
    expect(skillOrigin(uploaded)).toBe("uploaded");
    expect(skillOrigin(office)).toBe("builtin");
  });

  it("does not rename an uploaded skill that happens to share a built-in's name", () => {
    expect(skillDisplayName({ name: "office", description: "mine", builtin: false })).toBe("office");
  });

  it("has a name, a summary and a when-used line for every named skill in every language", () => {
    for (const locale of SUPPORTED_LOCALES) {
      const catalog = messageCatalogs[locale].skillCatalog as Record<string, MessageTree>;
      for (const part of ["names", "summaries", "whenUsed"]) {
        expect(Object.keys(catalog[part]!).sort(), `${locale} ${part}`).toEqual([...NAMED_SKILLS].sort());
      }
    }
  });

  it("keeps the names short enough for a card", () => {
    for (const locale of SUPPORTED_LOCALES) {
      const names = (messageCatalogs[locale].skillCatalog as Record<string, Record<string, string>>).names!;
      for (const [id, name] of Object.entries(names)) expect(Array.from(name).length, `${locale} ${id}: ${name}`).toBeLessThanOrEqual(30);
    }
  });
});

describe("a skill a step knows only by its identifier", () => {
  it("is the built-in skill's display name, in the interface language", () => {
    setLocale("zh-CN");
    expect(skillNameById("office")).toBe("办公文档");
    expect(skillNameById("browser-use")).toBe("浏览器");
    setLocale("en");
    expect(skillNameById("office")).toBe("Office documents");
    setLocale("zh-CN");
    // An uploaded skill keeps the name it came with.
    expect(skillNameById("weekly-report")).toBe("weekly-report");
  });
});
