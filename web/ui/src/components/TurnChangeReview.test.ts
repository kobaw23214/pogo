import { defineComponent, h, reactive, type App } from "vue";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { i18n, setLocale } from "@/i18n";
import { rewindTurnFilesKey, redoTurnFilesKey } from "@/agent/turnResults";
import type { TurnChangeFile, TurnChanges } from "@/api/types";
import TurnChangeReview from "./TurnChangeReview.vue";
import TurnChangeCard from "./review/TurnChangeCard.vue";
import TurnChangeImage from "./review/TurnChangeImage.vue";
import { bumpWorkspaceChanges } from "./changesStore";
import { clientComponent, deferred, flush, mountComponent, type HostNode } from "./websiteComponentTestHarness";

const api = vi.hoisted(() => ({ turnChanges: vi.fn(), turnChangeDiff: vi.fn(), turnChangeImage: vi.fn() }));
vi.mock("@/api/client", async original => ({ ...await original<typeof import("@/api/client")>(), api }));
const restore = vi.fn(), redo = vi.fn();
const apps: App[] = [];
let changeVisibility: (entries: { isIntersecting: boolean }[]) => void;
const file = (path: string, canUndo = true): TurnChangeFile => ({ path, canUndo, status: "M", source: canUndo ? "tool" : "workspace", added: 1, removed: 1 });
const list = (...files: TurnChangeFile[]): TurnChanges => ({ available: true, files });
const flat = (node: HostNode): HostNode[] => [node, ...node.children.flatMap(flat)];
const text = (node: HostNode): string => node.text + node.children.map(text).join("");
function mount(options = {}) {
  const props = reactive({ sessionId: "s1", messageId: "u1", count: 2, writable: true, ...options });
  const { root, app } = mountComponent(TurnChangeReview, "./TurnChangeReview.vue", props, app => {
    app.use(i18n).provide(rewindTurnFilesKey, restore).provide(redoTurnFilesKey, redo);
    app.component("TurnChangeCard", clientComponent(TurnChangeCard, "./review/TurnChangeCard.vue"));
    app.component("TurnChangeImage", clientComponent(TurnChangeImage, "./review/TurnChangeImage.vue"));
    app.component("ElImageViewer", defineComponent({ props: ["urlList"], render() { return h("div", { "data-viewer": this.urlList }); } }));
    app.component("ReviewFileLabel", defineComponent({ props: ["path"], render() { return h("span", this.path); } }));
    app.component("PgIconButton", defineComponent({ props: ["label"], render() { return h("button", { "aria-label": this.label }, this.label); } }));
    for (const name of ["Search", "ChevronLeft", "ChevronRight", "ChevronDown", "Diff", "Undo"]) app.component(name, defineComponent({ render: () => null }));
    app.component("BlockGlyph", defineComponent({ render: () => null }));
    app.component("ReviewSubmitBar", defineComponent({ render: () => null }));
    app.component("ChangeDiff", defineComponent({ props: ["lines"], render() { return h("div", this.lines.map((l: {text: string}) => l.text).join("\n")); } }));
    app.component("PgButton", defineComponent({ setup: (_p, { slots }) => () => h("button", slots.default?.()) }));
  });
  apps.push(app);
  const button = (label: string) => flat(root).find(n => n.tag === "button" && (text(n).includes(label) || n.props["aria-label"] === label));
  async function press(label: string) {
    const b = button(label);
    expect(b, label).toBeDefined();
    const handler = b!.props.onClick as () => unknown;
    handler();
    await flush();
  }
  return { props, root, button, press };
}
beforeEach(() => {
  vi.resetAllMocks();
  vi.stubGlobal("IntersectionObserver", class {
    constructor(callback: typeof changeVisibility) { changeVisibility = callback; }
    observe() {}
    disconnect() {}
  });
  setLocale("zh-CN");
  api.turnChanges.mockResolvedValue(list(file("src/app.ts"), file("index.html")));
  api.turnChangeDiff.mockResolvedValue({ patch: "@@ -1 +1 @@\n-before\n+after\n" });
  restore.mockResolvedValue(true); redo.mockResolvedValue(true);
});
afterEach(() => { apps.splice(0).forEach(app => app.unmount()); vi.unstubAllGlobals(); });

describe("turn file review", () => {
  it("opens a concurrent frame from this turn, enlarges it and releases the blob on collapse", async () => {
    const path = ".verify/frames/trailer/e0985.JPG";
    const image = new Blob(["test"], { type: "image/jpeg" });
    api.turnChanges.mockResolvedValue(list(file("index.html"), { ...file(path, false), status: "A", added: -1, removed: -1 }));
    api.turnChangeImage.mockResolvedValue(image);
    const create = vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:frame");
    const revoke = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
    try {
      const v = mount({ writable: false });
      await v.press("查看变更");
      expect(api.turnChangeImage).not.toHaveBeenCalled();
      await v.press(path);
      expect(api.turnChangeDiff).toHaveBeenCalledExactlyOnceWith("s1", "u1", "index.html", expect.any(AbortSignal));
      expect(api.turnChangeImage).toHaveBeenCalledExactlyOnceWith("s1", "u1", path, "after", expect.any(AbortSignal));
      expect(create).toHaveBeenCalledWith(image);
      expect(flat(v.root).find(n => n.tag === "img")?.props.src).toBe("blob:frame");
      await v.press("打开预览 " + path);
      expect(flat(v.root).find(n => n.props["data-viewer"])?.props["data-viewer"]).toEqual(["blob:frame"]);
      await v.press(path);
      expect(revoke).toHaveBeenCalledWith("blob:frame");
    } finally {
      create.mockRestore();
      revoke.mockRestore();
    }
  });

  it("compares frozen versions, cancels stale loads and retries only the deleted image's original", async () => {
    api.turnChanges.mockResolvedValue(list(file("both.webp"), { ...file("gone.png"), status: "D" }, file("archive.zip")));
    const pending = deferred<Blob>();
    api.turnChangeImage.mockReturnValue(pending.promise);
    const v = mount({ count: 3 });
    await v.press("查看变更");
    await v.press("both.webp");
    expect(api.turnChangeImage.mock.calls.map(c => c[3])).toEqual(["before", "after"]);
    api.turnChangeImage.mockRejectedValueOnce(new Error("missing"));
    await v.press("gone.png");
    expect(api.turnChangeImage.mock.calls.slice(0, 2).every(c => c[4].aborted)).toBe(true);
    pending.resolve(new Blob(["stale"]));
    await flush();
    expect(flat(v.root).some(n => n.tag === "img")).toBe(false);
    api.turnChangeImage.mockResolvedValueOnce(new Blob(["original"]));
    await v.press("重试");
    expect(api.turnChangeImage.mock.calls.slice(2).map(c => c.slice(2, 4))).toEqual([["gone.png", "before"], ["gone.png", "before"]]);
    expect(flat(v.root).find(n => n.tag === "img")?.props.alt).toBe("gone.png");
    api.turnChangeDiff.mockResolvedValueOnce({ binary: true });
    await v.press("archive.zip");
    expect(text(v.root)).toContain("二进制文件");
    expect(api.turnChangeImage).toHaveBeenCalledTimes(4);
  });

  it("previews nearby turns without fetching patches and opens the chosen file directly", async () => {
    const paths = Array.from({ length: 24 }, (_, n) => `src/${n}.ts`);
    api.turnChanges.mockResolvedValue(list(...paths.map(path => file(path))));
    const v = mount({ count: paths.length });
    await flush();
    changeVisibility([{ isIntersecting: false }]); await flush();
    expect(api.turnChanges).not.toHaveBeenCalled();
    changeVisibility([{ isIntersecting: true }]); await flush();
    expect(api.turnChanges).toHaveBeenCalledOnce();
    expect(api.turnChangeDiff).not.toHaveBeenCalled();
    expect(text(v.root)).toContain("已编辑 24 个文件");
    expect(v.button(paths[2])).toBeDefined();
    expect(v.button(paths[3])).toBeUndefined();
    await v.press("再显示 21 个文件");
    expect(v.button(paths[23])).toBeDefined();
    expect(api.turnChangeDiff).not.toHaveBeenCalled();
    await v.press(paths[2]);
    expect(api.turnChangeDiff).toHaveBeenCalledExactlyOnceWith("s1", "u1", paths[2], expect.any(AbortSignal));
    expect(flat(v.root).filter(n => n.tag === "button" && text(n).includes(paths[2]))).toHaveLength(1);
    await v.press("收起变更");
    expect(v.button(paths[0])).toBeDefined();
    v.props.sessionId = "s2"; await flush();
    expect(v.button(paths[3])).toBeUndefined();
    expect(v.button("再显示 21 个文件")).toBeDefined();
    expect(api.turnChangeDiff).toHaveBeenCalledTimes(1);
  });

  it("offers a verified turn restore on the summary and removes it when the list is incomplete", async () => {
    const v = mount();
    await flush();
    changeVisibility([{ isIntersecting: true }]); await flush();
    await v.press("撤销这一轮的改动");
    expect(restore).toHaveBeenCalledWith("u1", ["src/app.ts", "index.html"], { sessionId: "s1", singleFile: false });
    expect(v.button("恢复")).toBeDefined();
    await v.press("恢复");
    changeVisibility([{ isIntersecting: false }]);
    api.turnChanges.mockResolvedValue(list(file("src/app.ts")));
    bumpWorkspaceChanges(); await flush();
    expect(api.turnChanges).toHaveBeenCalledOnce();
    expect(v.button("撤销这一轮的改动")).toBeUndefined();
    changeVisibility([{ isIntersecting: true }]); await flush();
    expect(api.turnChanges).toHaveBeenCalledTimes(2);
    expect(v.button("撤销这一轮的改动")).toBeUndefined();
    expect(api.turnChangeDiff).not.toHaveBeenCalled();
  });

  it("opens one immutable diff in a large turn, pages by file, and searches complete paths without rewriting the turn", async () => {
    const paths = Array.from({ length: 24 }, (_, n) => `src/pkg-${n}/index.ts`);
    api.turnChanges.mockResolvedValue(list(...paths.map(path => file(path))));
    const v = mount({ count: paths.length });
    await v.press("查看变更");
    expect(api.turnChangeDiff).toHaveBeenCalledExactlyOnceWith("s1", "u1", paths[0], expect.any(AbortSignal));
    expect(text(v.root)).toContain("+24−24");
    expect(v.button(paths[0])).toBeDefined();
    expect(v.button(paths[1])).toBeUndefined();
    await v.press("下一个文件");
    expect(v.button(paths[1])).toBeDefined();
    expect(api.turnChangeDiff).toHaveBeenCalledTimes(2);
    const search = flat(v.root).find(n => n.tag === "input")!.props.onInput as (e: unknown) => void;
    search({ target: { value: "PKG-23/" } }); await flush();
    expect(v.button(paths[23])).toBeDefined();
    expect(v.button(paths[0])).toBeUndefined();
    expect(v.button("撤销这一轮的改动")).toBeUndefined();
    expect(api.turnChangeDiff).toHaveBeenCalledTimes(2);
    await v.press(paths[23]);
    expect(api.turnChangeDiff).toHaveBeenLastCalledWith("s1", "u1", paths[23], expect.any(AbortSignal));
    search({ target: { value: "not-here" } }); await flush();
    expect(text(v.root)).toContain("没有匹配的文件");
    search({ target: { value: "" } }); await flush();
    expect(v.button(paths[23])).toBeDefined();
    expect(text(v.root)).toContain("24 / 24");
  });

  it("omits aggregate line counts when the frozen list has unknown binary counts", async () => {
    api.turnChanges.mockResolvedValue(list(file("a.ts"), { ...file("a.png"), added: -1, removed: -1 }));
    const v = mount();
    await v.press("查看变更");
    expect(flat(v.root).some(n => n.props.class === "totals")).toBe(false);
  });

  it("opens on demand before visibility is observed, scopes a patch to its turn, and undoes the complete verified list", async () => {
    const v = mount();
    expect(api.turnChanges).not.toHaveBeenCalled();
    await v.press("查看变更");
    expect(api.turnChanges).toHaveBeenCalledWith("s1", "u1", expect.any(AbortSignal));
    expect(api.turnChangeDiff).toHaveBeenCalledExactlyOnceWith("s1", "u1", "src/app.ts", expect.any(AbortSignal));
    expect(text(v.root)).toContain("after");
    await v.press("src/app.ts"); await v.press("src/app.ts");
    expect(api.turnChangeDiff).toHaveBeenCalledTimes(1);
    await v.press("撤销这一轮的改动");
    expect(restore).toHaveBeenCalledWith("u1", ["src/app.ts", "index.html"], { sessionId: "s1", singleFile: false });
    await v.press("恢复");
    expect(redo).toHaveBeenCalledWith("u1", "s1");
  });

  it("ignores a pending first-file disclosure after closing, and retries a failed list on demand", async () => {
    const pending = deferred<TurnChanges>();
    api.turnChanges.mockReturnValueOnce(pending.promise);
    const v = mount();
    await v.press("查看变更");
    await v.press("收起变更");
    pending.resolve(list(file("a.ts"), file("b.ts"))); await flush();
    expect(api.turnChangeDiff).not.toHaveBeenCalled();
    v.props.messageId = "u2"; await flush();
    api.turnChanges.mockRejectedValueOnce(new Error("offline"));
    await v.press("查看变更");
    expect(text(v.root)).toContain("改动记录加载失败");
    expect(api.turnChangeDiff).not.toHaveBeenCalled();
    await v.press("重试");
    expect(api.turnChangeDiff).toHaveBeenCalledExactlyOnceWith("s1", "u2", "src/app.ts", expect.any(AbortSignal));
  });

  it("lets the reader inspect observed changes while offering restore only for a verified file", async () => {
    api.turnChanges.mockResolvedValue(list(file("mine.txt"), file("other.txt", false)));
    const v = mount();
    await flush();
    changeVisibility([{ isIntersecting: true }]); await flush();
    expect(text(v.button("other.txt")!)).toContain("同期变更");
    await v.press("查看变更");
    expect(v.button("撤销这一轮的改动")).toBeUndefined();
    await v.press("other.txt");
    expect(text(v.root)).toContain("同期变更");
    expect(v.button("还原这个文件")).toBeUndefined();
    await v.press("mine.txt"); await v.press("还原这个文件");
    expect(restore).toHaveBeenCalledWith("u1", ["mine.txt"], { sessionId: "s1", singleFile: true });
    expect(v.button("还原这个文件")).toBeUndefined();
  });

  // The question a restore asks first is part of the action. A button that is
  // disabled while it is asked cannot take focus back when the question
  // closes: focus was left on the page, and the page's own mending put it on
  // the first control of the area (the end-to-end case changes-review, about
  // one run in two). The button pressed says it is working and stays
  // focusable; only the others are off.
  it("keeps the button pressed focusable while its question is asked and its restore runs", async () => {
    const asked = deferred<boolean>();
    restore.mockReturnValue(asked.promise);
    const v = mount();
    await flush();
    changeVisibility([{ isIntersecting: true }]); await flush();
    await v.press("查看变更");
    await v.press("index.html");
    await v.press("还原这个文件");
    const pressed = v.button("还原这个文件")!;
    expect(pressed.props.loading).toBe(true);
    expect(pressed.props.disabled).toBe(false);
    // The turn's own "撤销" is another action: off until this one is over.
    const whole = v.button("撤销这一轮的改动")!;
    expect(whole.props.loading).toBe(false);
    expect(whole.props.disabled).toBe(true);
    // Pressed again while it waits, it does not ask twice.
    await v.press("还原这个文件");
    expect(restore).toHaveBeenCalledTimes(1);
    asked.resolve(true); await flush();
    expect(v.button("还原这个文件")).toBeUndefined();
    expect(text(v.root)).toContain("已还原");
  });

  it("gives the button back as it was when the question is answered no", async () => {
    const asked = deferred<boolean>();
    restore.mockReturnValue(asked.promise);
    const v = mount();
    await flush();
    changeVisibility([{ isIntersecting: true }]); await flush();
    await v.press("撤销这一轮的改动");
    expect(v.button("撤销这一轮的改动")!.props).toMatchObject({ loading: true, disabled: false });
    asked.resolve(false); await flush();
    expect(v.button("撤销这一轮的改动")!.props).toMatchObject({ loading: false, disabled: false });
    expect(restore).toHaveBeenCalledTimes(1);
  });

  it("refreshes restore eligibility without refetching an immutable patch or presenting stale session responses", async () => {
    const v = mount();
    await v.press("查看变更");
    const previous = deferred<TurnChanges>();
    api.turnChanges.mockReturnValueOnce(previous.promise);
    bumpWorkspaceChanges(); await flush();
    v.props.sessionId = "s2"; v.props.messageId = "u2"; await flush();
    previous.resolve(list(file("from-old-session"))); await flush();
    expect(text(v.root)).not.toContain("from-old-session");
    expect(api.turnChangeDiff).toHaveBeenCalledTimes(1);
    expect(v.button("撤销这一轮的改动")).toBeUndefined();
  });

  it("discards a late diff when another conversation uses the same message id", async () => {
    const v = mount();
    const old = deferred<{patch: string}>();
    api.turnChangeDiff.mockReturnValueOnce(old.promise);
    await v.press("查看变更");
    v.props.sessionId = "s2"; await flush();
    await v.press("查看变更");
    old.resolve({ patch: "@@ -1 +1 @@\n-old\n+different private chat\n" }); await flush();
    expect(text(v.root)).toContain("after");
    expect(text(v.root)).not.toContain("different private chat");
  });

  it.each([0, 1])("discloses an incomplete record with %i captured rows, without presenting a total or a whole-turn restore", async n => {
    api.turnChanges.mockResolvedValue({ ...list(...(n ? [file("mine.txt")] : [])), truncated: true });
    const v = mount({ count: n, partial: true });
    expect(text(v.root)).toContain("改动记录不完整");
    expect(text(v.root)).not.toContain("个文件有改动");
    expect(api.turnChanges).not.toHaveBeenCalled();
    await v.press("查看变更");
    expect(text(v.root)).toContain(n ? "仅显示部分改动" : "没有可展开的文件差异");
    expect(v.button("撤销这一轮的改动")).toBeUndefined();
    if (n > 0) expect(v.button("还原这个文件")).toBeDefined();
  });

  it("keeps read-only and zero-change turns free of write actions", async () => {
    const v = mount({ writable: false });
    await v.press("查看变更");
    expect(v.button("还原这个文件")).toBeUndefined();
    expect(v.button("撤销这一轮的改动")).toBeUndefined();
    v.props.count = 0; await flush();
    expect(v.button("查看变更")).toBeUndefined();
  });
});
