import { afterEach, describe, expect, it } from "vitest";
import { ref } from "vue";
import { treeExpanded, treeReveal } from "@/components/fileTreeStore";
import type { DockTab } from "@/components/dockSheets";
import { useFilePreview } from "./useFilePreview";

// Only what opening a path reads; the rest of the page is not reached.
function page() {
  const p = {
    canUse: () => true,
    unsupported: () => undefined,
    current: ref<string | null>("conversation-a"),
    currentWorkspace: ref("users/u/agents/a"),
    workspacePath: ref(""),
    cwd: ref("/home/pogo"),
    cancelPendingAnswerFile: ref(() => {}),
    browserFocusPolicy: { manual: () => {} },
    hubTabs: ref<DockTab[]>([]),
    hubActiveTab: ref(""),
    hubAt: ref<number | null>(null),
    activeSheet: ref<string | null>(null),
    attachPop: ref(true),
  };
  return { p, preview: useFilePreview(p as unknown as Parameters<typeof useFilePreview>[0]) };
}

afterEach(() => {
  treeExpanded.clear();
  treeReveal.value = null;
});

describe("a folder named in the work log", () => {
  it("opens in the files tree, down to the folder, instead of in a preview tab", () => {
    const { p, preview } = page();
    preview.openAttachmentPreview({ path: "/home/pogo/users/u/agents/a/expand-mcp/world", name: "world", folder: true });
    expect(p.activeSheet.value).toBe("files");
    expect(p.attachPop.value).toBe(false);
    expect(p.hubTabs.value).toEqual([]);
    expect(treeReveal.value?.path).toBe("users/u/agents/a/expand-mcp/world");
    expect(treeExpanded.has("users/u/agents/a/expand-mcp")).toBe(true);

    // A path the model gave relative to its working directory is the workspace's.
    preview.openAttachmentPreview({ path: "expand-mcp/other", name: "other", folder: true });
    expect(treeReveal.value?.path).toBe("users/u/agents/a/expand-mcp/other");
  });

  it("falls back to a preview tab for a folder the tree cannot show", () => {
    const { p, preview } = page();
    preview.openAttachmentPreview({ path: "/etc/elsewhere", name: "elsewhere", folder: true });
    expect(treeReveal.value).toBeNull();
    expect(p.activeSheet.value).toBe("hub");
    expect(p.hubTabs.value.map((tab) => tab.kind)).toEqual(["preview"]);
  });

  it("opens a preview tab's folder, which names it from the server's root", () => {
    const { p, preview } = page();
    expect(preview.openFolderInTree("users/u/agents/a/expand-mcp/world")).toBe(true);
    expect(p.activeSheet.value).toBe("files");
    expect(treeReveal.value?.path).toBe("users/u/agents/a/expand-mcp/world");
    expect(preview.openFolderInTree("users/someone-else/x")).toBe(false);
  });

  it("still opens a file in a preview tab", () => {
    const { p, preview } = page();
    preview.openAttachmentPreview({ path: "expand-mcp/world/World.java", name: "World.java" });
    expect(treeReveal.value).toBeNull();
    expect(p.hubTabs.value.map((tab) => tab.kind)).toEqual(["preview"]);
  });
});
