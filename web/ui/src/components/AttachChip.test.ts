import { beforeEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { openingTags } from "@/components/base/testing";
import AttachChip from "./AttachChip.vue";
import AskUploadCard from "./AskUploadCard.vue";
import ComposerAttachMenu from "./ComposerAttachMenu.vue";
import { attr, renderWithWords, textOf } from "./markupTesting";

beforeEach(() => { setLocale("zh-CN"); });

const chip = (props: Record<string, unknown>) => renderWithWords(AttachChip, { name: "report.md", ...props });

describe("an attachment's card", () => {
  it("is its name; ready, the name opens a quick look and a cross removes it, both by name", async () => {
    const html = await chip({ opens: true, removable: true });
    const buttons = openingTags(html, "button");
    expect(buttons.map((b) => attr(b, "aria-label"))).toEqual(["预览 report.md", "移除 report.md"]);
    expect(buttons.every((b) => attr(b, "type") === "button")).toBe(true);
    expect(textOf(html)).toBe("report.md");
    expect(html).toContain('data-status="ready"');
    expect(html).not.toContain("progressbar");
  });

  it("is plain text when it opens nothing", async () => {
    const html = await chip({});
    expect(openingTags(html, "button")).toEqual([]);
  });

  it("says how far it has got, in a number and a line that says the same", async () => {
    const html = await chip({ name: "截图.png", kind: "image", status: "uploading", percent: 61.6 });
    expect(textOf(html)).toBe("截图.png 62%");
    const line = openingTags(html, "span").find((tag) => attr(tag, "role") === "progressbar");
    expect(attr(line, "aria-valuenow")).toBe("62");
    expect(attr(line, "aria-label")).toBe("截图.png，已上传 62%");
    expect(html).toContain("width:62%");
  });

  it("says it is being prepared when no bytes are going anywhere yet", async () => {
    const html = await chip({ name: "截图.png", kind: "image", status: "uploading" });
    expect(textOf(html)).toBe("截图.png 处理中");
    expect(html).not.toContain("progressbar");
  });

  it("says why it was refused, in a few words, and can still be removed", async () => {
    const html = await chip({ name: "录屏.mov", status: "error", note: "超过 20 MB", removable: true });
    expect(textOf(html)).toBe("录屏.mov 超过 20 MB");
    expect(html).toContain("is-error");
    expect(openingTags(html, "button").map((b) => attr(b, "aria-label"))).toEqual(["移除 录屏.mov"]);
  });

  it("shows a picture's thumbnail, without words of its own", async () => {
    const html = await chip({ name: "截图.png", kind: "image", preview: "blob:x" });
    const img = openingTags(html, "img")[0];
    expect(attr(img, "src")).toBe("blob:x");
    // An empty alt: the name beside it already says what it is.
    expect(img).toMatch(/ alt(=""|[ >])/);
  });

  it("counts a folder's files", async () => {
    expect(textOf(await chip({ name: "docs", kind: "folder", count: "2/5", status: "uploading", percent: 40 }))).toBe("docs 2/5 40%");
  });
});

describe("a bubble whose files are still going up", () => {
  const state = (extra: Record<string, unknown> = {}) => ({
    total: 3000, loaded: 620, count: 2, done: 1, phase: "uploading",
    files: [
      { key: "a", name: "report.md", kind: "file", total: 1000, loaded: 1000, count: 1, done: 1 },
      { key: "b", name: "截图.png", kind: "image", total: 2000, loaded: 1240, count: 1, done: 0 },
    ],
    ...extra,
  });

  it("shows each as its card: landed ones plain, the others with how far they are", async () => {
    const html = await renderWithWords(AskUploadCard, { state: state() });
    expect(textOf(html)).toBe("report.md 截图.png 62%");
    const group = openingTags(html, "div")[0];
    expect(attr(group, "role")).toBe("group");
    expect(attr(group, "aria-label")).toBe("正在上传附件，1/2 个传完");
  });

  it("says the message is being sent once everything is up", async () => {
    const files = state().files.map((f) => ({ ...f, loaded: f.total, done: 1 }));
    const html = await renderWithWords(AskUploadCard, { state: state({ files, done: 2, phase: "sending" }) });
    expect(textOf(html)).toBe("report.md 截图.png 传完了，正在发送…");
  });

  it("keeps to a few cards and counts the rest", async () => {
    const files = Array.from({ length: 9 }, (_, i) => ({ key: `k${i}`, name: `f${i}.md`, kind: "file", total: 10, loaded: 0, count: 1, done: 0 }));
    const html = await renderWithWords(AskUploadCard, { state: state({ files, count: 9, done: 0 }) });
    expect(textOf(html)).toContain("f4.md 0% 还有 4 个");
    expect(html).not.toContain("f5.md");
  });

  it("draws one line for all of them when nobody listed the files", async () => {
    const html = await renderWithWords(AskUploadCard, { state: { total: 3000, loaded: 1500, count: 2, done: 1, phase: "uploading" } });
    expect(textOf(html)).toBe("正在上传附件（1/2） 50%");
  });
});

describe("the + of the input's tool row", () => {
  it("is a button that says what it adds and that it opens a menu", async () => {
    const html = await renderWithWords(ComposerAttachMenu);
    const button = openingTags(html, "button")[0];
    expect(attr(button, "aria-label")).toBe("添加文件");
    expect(attr(button, "aria-haspopup")).toBe("menu");
    expect(attr(button, "aria-expanded")).toBe("false");
  });
});
