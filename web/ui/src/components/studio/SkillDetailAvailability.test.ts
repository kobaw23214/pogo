import { describe, expect, it, vi } from "vitest";
import { renderWithWords, textOf } from "@/components/markupTesting";
import { setLocale, SUPPORTED_LOCALES } from "@/i18n";
vi.mock("./SkillIcon.vue", () => ({ default: { render: () => null } }));
import SkillDetail from "./SkillDetail.vue";

describe("skill detail actions", () => {
  it.each(SUPPORTED_LOCALES)("offers deletion without a disable action in %s", async locale => {
    setLocale(locale);
    const html = await renderWithWords(SkillDetail, {
      skill: { id: "bundle", name: "demo", description: "Demo", hidden: false, tool_count: 0, state: "available", package: { id: "org.demo", version: "1.0.0" } },
      tools: [], usedBy: [], canRemove: true, canDisable: true,
    });
    const buttons = [...html.matchAll(/<button\b[^>]*>([\s\S]*?)<\/button>/g)].map(match => textOf(match[1]!));
    // Only deletion and the parameter toggle belong to this detail header.
    expect(buttons).toHaveLength(2);
    expect(html).not.toContain("skillLibrary.detail.disable");
    if (locale === "zh-CN") { expect(buttons).toContain("删除"); expect(buttons).not.toContain("停用"); }
  });
});
