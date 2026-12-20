import { beforeEach, describe, expect, it } from "vitest";
import type { ProjectGitState } from "@/api/projectGit";
import { setLocale } from "@/i18n";
import { openingTags } from "./base/testing";
import { renderWithWords, textOf } from "./markupTesting";
import WorkspaceGitPanel from "./WorkspaceGitPanel.vue";

const state: ProjectGitState = {
  enabled: true, existing: true, canWrite: true, folder: "project", branch: "main", revision: "r1", head: "h1",
  changes: [
    { path: "src/a.ts", index: "M", worktree: "M", combined: "M", stats: {
      staged: {added: 3, removed: 4}, working: {added: 2, removed: 1}, combined: {added: 1, removed: 2},
    }},
    { path: "b.md", index: "?", worktree: "?", combined: "A", stats: {combined: {added: 4, removed: 0}} },
  ],
};
const render = (override: Partial<ProjectGitState> = {}) => renderWithWords(WorkspaceGitPanel, {
  sessionId: "s1", dir: "project", state: {...state, ...override},
});
beforeEach(() => setLocale("zh-CN"));

describe("workspace Git review", () => {
  it("scopes an empty list when the repository also tracks protected files", async () => {
    const html = textOf(await render({ protectedTracked: true, changes: [] }));
    expect(html).toContain("此仓库已跟踪受保护的文件");
    expect(html).toContain("此范围内没有可审阅的文件改动");
    expect(textOf(await render())).not.toContain("此仓库已跟踪受保护的文件");
  });
  it("shows tracked system files and unclassified uploads as separate read-only lists", async () => {
    const html = await render({
      ignoreDotDirectories: true,
      trackedSystemFiles: [".pogo/uploads/picture.png"],
      possibleLegacyUploads: ["uploads/project.png"], changes: [],
    });
    const text = textOf(html);
    expect(text).toContain("已跟踪的系统文件 · 1");
    expect(text).toContain(".pogo/uploads/picture.png");
    expect(text).toContain("归属待确认的 uploads 文件 · 1");
    expect(text).toContain("uploads/project.png");
    expect(openingTags(html, "button").filter(b => b.includes('class="file-toggle"'))).toHaveLength(0);
    expect(text).toContain("忽略其他以点开头的目录");
  });
  it("lists mixed staged and working edits once, using the net totals", async () => {
    const html = await render();
    expect(openingTags(html, "button").filter(b => b.includes('class="file-toggle"'))).toHaveLength(2);
    expect(textOf(html)).toContain("未提交 +5 −2");
    expect(textOf(html)).toContain("main");
  });
  it("explains an unresolved index even when all visible files have ordinary changes", async () => {
    const html = await render({hasConflicts: true});
    expect(textOf(html)).toContain("请先解决合并冲突");
    expect(openingTags(html, "button").filter(b => b.includes('class="file-toggle"'))).toHaveLength(2);
  });
  it("omits incomplete totals and respects read-only workspaces", async () => {
    const html = await render({canWrite: false, changes: [...state.changes!, { path: "image.png", index: "?", worktree: "?" }]});
    expect(textOf(html)).not.toContain("未提交 +5");
    expect(textOf(html)).toContain("3 个文件");
    expect(html).not.toContain('type="checkbox"');
  });
});
