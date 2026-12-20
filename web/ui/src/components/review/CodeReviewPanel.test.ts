import { defineComponent, h, reactive, type App } from "vue";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { i18n } from "@/i18n";
import type { CodeReviewFinding } from "@/api/types";
import type { TimelineItem } from "@/agent/timeline";
import CodeReviewPanel from "./CodeReviewPanel.vue";
import { deferred, flush, mountComponent, type HostNode } from "../websiteComponentTestHarness";

const readPatch = vi.hoisted(() => vi.fn());
vi.mock("@/api/client", async original => {
  const module = await original<typeof import("@/api/client")>();
  return { ...module, api: { ...module.api, turnChangeDiff: readPatch } };
});
function edit(id: string, path: string, frozen: boolean): TimelineItem[] {
  return [
    { kind: "user", id, text: "edit", ...(frozen ? { turnChangeCount: 1 } : {}) },
    { kind: "turn", id: id + "-turn", index: 1, thinking: "", text: "", streaming: false, incoming: [],
      calls: [{ callId: id + "-edit", name: "edit", args: { path }, running: false, orphaned: false, result: { call_id: id, text: "",
        details: { path, edits: 1, patch: "", added: 1, removed: 1, diff: "-1 old\n+1 legacy" } } }] },
  ];
}
const apps: App[] = [];
const text = (node: HostNode): string => node.text + node.children.map(text).join("");
beforeEach(() => readPatch.mockReset().mockResolvedValue({ patch: "@@ -1 +1 @@\n-old\n+new" }));
afterEach(() => apps.splice(0).forEach(app => app.unmount()));
function mount(items: TimelineItem[]) {
  let show!: (f: CodeReviewFinding) => Promise<string>;
  const props = reactive({ sessionId: "s1", items, hasChanges: true });
  const { app, root } = mountComponent(CodeReviewPanel, "./review/CodeReviewPanel.vue", props, app => {
    app.use(i18n);
    app.component("CodeReviewSection", defineComponent({ props: ["locate"], setup(props) { show = props.locate; return () => null; } }));
    app.component("ReviewFileLabel", defineComponent({ props: ["path"], render() { return h("span", this.path); } }));
    app.component("ChangeDiff", defineComponent({ props: ["lines", "mark"], render() { return h("pre", this.lines.map((line: { text: string }) => line.text).join("\n")); } }));
    app.component("ReviewSubmitBar", defineComponent({ render: () => null }));
  });
  apps.push(app);
  return { props, root, locate: (file: string, line = 1) => show({ id: file, file, line, severity: "low", title: "" }) };
}
describe("finding details", () => {
  it("loads one matching turn on demand and reads legacy receipts locally", async () => {
    const view = mount([...edit("first", "a.ts", true), ...edit("recent", "a.ts", true), ...edit("older-format", "legacy.ts", false)]);
    expect(readPatch).not.toHaveBeenCalled();
    expect(text(view.root)).not.toContain("a.ts");
    expect(await view.locate("a.ts")).toBe("shown");
    expect(readPatch).toHaveBeenCalledExactlyOnceWith("s1", "recent", "a.ts", expect.any(AbortSignal));
    expect(text(view.root)).toContain("new");
    expect(await view.locate("legacy.ts")).toBe("shown");
    expect(text(view.root)).toContain("legacy");
    expect(text(view.root)).not.toContain("a.ts");
    expect(await view.locate("missing.ts")).toBe("not-changed");
    expect(readPatch).toHaveBeenCalledTimes(1);
  });
  it("discards a late patch after switching sessions", async () => {
    const pending = deferred<{ patch: string }>();
    readPatch.mockReturnValue(pending.promise);
    const view = mount(edit("u1", "a.ts", true));
    const shown = view.locate("a.ts");
    view.props.sessionId = "s2";
    await flush();
    pending.resolve({ patch: "@@ -1 +1 @@\n-old\n+stale" });
    expect(await shown).toBe("not-in-diff");
    expect(text(view.root)).not.toContain("stale");
  });
});
