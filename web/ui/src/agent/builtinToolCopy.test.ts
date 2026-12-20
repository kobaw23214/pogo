import { afterEach, describe, expect, it } from "vitest";
import { computed } from "vue";
import { gt, setLocale, SUPPORTED_LOCALES } from "@/i18n";
import { builtinToolDescription, builtinSkillDescription } from "./builtinToolCopy";

afterEach(() => setLocale("zh-CN"));

describe("native tool catalog language", () => {
  it.each(SUPPORTED_LOCALES)("uses the memory panel's wording for read-only memory search in %s", locale => {
    setLocale(locale);
    expect(gt("toolCall.names.memory_search")).toBe(gt("memoryPanel.search"));
    expect(gt("toolCall.doing.memory_search")).not.toContain("toolCall.");
    expect(gt("toolCall.memorySearchLimit", { n: 13 })).toContain("13");
    const description = builtinToolDescription("memory_search", "");
    expect(description.trim()).not.toBe("");
    expect(description).not.toContain("settingsCoverage.");
  });

  it.each(SUPPORTED_LOCALES)("localizes the workspace tool and its read-only access description in %s", locale => {
    setLocale(locale);
    const description = builtinToolDescription("workspace_info", "");
    expect(description.trim()).not.toBe("");
    expect(description).not.toContain("settingsCoverage.");
    expect(gt("toolCall.names.workspace_info")).not.toContain("toolCall.");
    if (locale === "zh-CN") expect(description).toContain("只读");
    if (locale === "en") expect(description).toContain("Read-only");
  });

  it("reacts to locale changes even when the host returns a Chinese description", () => {
    setLocale("zh-CN");
    const description = computed(() => builtinToolDescription("read", "读取工作区文件内容"));
    const shell = computed(() => builtinToolDescription("shell_describe", ""));
    expect(description.value).toBe("读取工作区文件内容");
    expect(shell.value).toContain("随 bash 权限提供，只读查询");
    setLocale("en");
    expect(description.value).toBe("Read workspace file contents");
    expect(shell.value).toMatch(/Read-only.*bash access/);
    expect(builtinToolDescription("shell_output", "分页读取本会话受管 Shell 输出；随 bash 权限提供")).toContain("Shell output");
  });

  it("preserves descriptions from unknown tools rather than rewriting external content", () => {
    setLocale("en");
    expect(builtinToolDescription("mcp__docs__read", "团队知识库查询说明")).toBe("团队知识库查询说明");
    expect(builtinToolDescription("custom_action", "User-authored description")).toBe("User-authored description");
  });

  it("localizes framework Skill summaries while preserving an installed Skill with the same name", () => {
    setLocale("en");
    expect(builtinSkillDescription("office", "Office 中文说明", true)).toContain("built-in Office");
    expect(builtinSkillDescription("office", "团队自己的说明", false)).toBe("团队自己的说明");
    expect(builtinSkillDescription("custom-skill", "Custom Skill", true)).toBe("Custom Skill");
  });
});
