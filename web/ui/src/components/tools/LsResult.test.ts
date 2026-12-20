import { beforeEach, describe, expect, it } from "vitest";
import { renderWithWords, textOf } from "@/components/markupTesting";
import { setLocale } from "@/i18n";
import LsResult from "./LsResult.vue";

beforeEach(() => setLocale("zh-CN"));

describe("directory results", () => {
  it.each(["ls", "read"])("keeps a workspace note out of %s entries and counts", async tool => {
    const header = tool === "read" ? "[A directory, not a file]\n" : "";
    const text = header + "docs/\nhello.txt\n\n[工作区概览] 当前工作区\n.pogo/uploads/\n<report>.html";
    const html = await renderWithWords(LsResult, {
      result: { call_id: "c1", text },
      details: { path: ".", directory: tool === "read", entries: 2, dirs: 1, files: 1 },
    });
    expect(textOf(html)).toContain("1 个目录 1 个文件");
    expect(textOf(html.match(/<ul\b[^>]*>(.*?)<\/ul>/s)![1])).toBe("docs/ hello.txt");
    expect(html).toContain("工作区概览");
    expect(html).toContain(".pogo/uploads/");
    expect(html).toContain("&lt;report&gt;.html");
  });

  it("preserves bracketed project filenames and hides only the read preamble", async () => {
    const html = await renderWithWords(LsResult, {
      result: { call_id: "c3", text: "[cite:S1 | read | .]\n[A directory, not a file: its entries follow]\n[设计].md\n[工作区概览].txt" },
      details: { path: ".", directory: true, entries: 2, files: 2 },
    });
    expect(textOf(html)).toContain("[设计].md [工作区概览].txt");
    expect(html).not.toContain("workspace-overview");
    expect(html).not.toContain("cite:S1");
  });

  it("preserves older truncated listings without an overview", async () => {
    const html = await renderWithWords(LsResult, {
      result: { call_id: "c2", text: "docs/\n\n[1 entries limit reached, use limit=2 for more]" },
      details: { path: ".", entries: 1, dirs: 1, entry_limited: true },
    });
    expect(html).toContain("docs/");
    expect(html).not.toContain("workspace-overview");
    expect(html).not.toContain("limit reached");
    expect(textOf(html)).toContain("列出更多条目");
  });
});
