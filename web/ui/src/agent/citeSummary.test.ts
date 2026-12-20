import { afterEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import type { CiteSource } from "@/api/types";
import { citedPlaces, summarizeSource } from "./citeSummary";

const stamp = (extra: Partial<CiteSource>): CiteSource => ({ label: "S1", type: "tool", title: "", locator: "", call_id: "c1", excerpt: "", hash: "h", ts: 0, ...extra });

describe("a source as a row of the list", () => {
  afterEach(() => { setLocale("zh-CN"); });
  setLocale("zh-CN");

  it("names a file read by its name and the lines it read", () => {
    const one = summarizeSource(stamp({ type: "file_read", title: "docs/report.md", locator: "file://docs/report.md#L4" }));
    expect(one).toMatchObject({ title: "report.md", glyph: "file", meta: "文件 · 第 4 行", place: "第 4 行", via: "读取文件时得到", mono: false });
    const range = summarizeSource(stamp({ type: "file_read", title: "a.go", locator: "file://a.go#L10-14" }));
    expect(range.meta).toBe("文件 · 第 10–14 行");
  });

  it("names a written file without a place", () => {
    expect(summarizeSource(stamp({ type: "file_write", title: "report.md", locator: "file://report.md" }))).toMatchObject({ title: "report.md", meta: "文件", via: "写入文件时得到" });
  });

  it("calls a folder listing what it is, counting its entries", () => {
    const root = summarizeSource(stamp({ type: "search_result", title: ".", locator: "file://.", content: "README.md\nsrc/\n" }));
    expect(root).toMatchObject({ title: "工作区根目录", glyph: "folder", meta: "目录清单 · 2 项", via: "列目录时得到" });
    const grep = summarizeSource(stamp({ type: "search_result", title: "def ", locator: "file://src" }));
    expect(grep).toMatchObject({ title: "def", glyph: "search", meta: "搜索结果" });
  });

  it("sets a command in the mono face, counts its output and says when it failed", () => {
    const ok = summarizeSource(stamp({ type: "command_exec", title: "uname -sm", locator: "cmd://uname -sm", content: "Darwin arm64\nok\nend\n", exit_code: 0 }));
    expect(ok).toMatchObject({ title: "uname -sm", mono: true, glyph: "terminal", meta: "命令输出 · 3 行", via: "运行命令时得到" });
    expect(ok.failure).toBeUndefined();
    const queued = summarizeSource(stamp({ type: "command_exec", command_status: "queued", title: "sleep 180", excerpt: "queued" }));
    expect(queued.meta).toBe("启动回执 · 排队中");
    const failed = summarizeSource(stamp({ type: "command_exec", title: "make test", locator: "cmd://make test", excerpt: "boom", exit_code: 2 }));
    expect(failed.failure).toBe("没有成功（退出码 2）");
  });

  it("names a web page by its title and shows its host", () => {
    const page = summarizeSource(stamp({ type: "web_page", title: "Release notes", locator: "https://www.example.com/notes" }));
    expect(page).toMatchObject({ title: "Release notes", glyph: "globe", meta: "example.com", via: "打开网页时得到" });
    const bare = summarizeSource(stamp({ type: "web_page", title: "https://example.com/a", locator: "https://example.com/a" }));
    expect(bare.title).toBe("example.com");
  });

  it("counts in the reader's language", () => {
    setLocale("en");
    expect(summarizeSource(stamp({ type: "command_exec", title: "ls", locator: "cmd://ls", content: "a" })).meta).toBe("Command output · 1 line");
    expect(summarizeSource(stamp({ type: "search_result", title: ".", locator: "file://.", content: "a\nb" })).meta).toBe("Folder listing · 2 items");
  });
});

describe("how many places an answer cites", () => {
  const sources = ["S1", "S2", "S3"].map(label => stamp({ label }));
  it("counts every marker the answer shows", () => {
    expect(citedPlaces("一[1](#cite:S1)。二[2](#cite:S2)[3](#cite:S3)。三[1](#cite:S1)。", sources)).toBe(4);
  });
  it("counts a source cited twice in a row once, as it is drawn", () => {
    expect(citedPlaces("一[1](#cite:S1)[1](#cite:S1)。", sources)).toBe(1);
  });
  it("leaves out citations of sources the answer never had, and code", () => {
    expect(citedPlaces("一[9](#cite:S9)。`[1](#cite:S1)`", sources)).toBe(0);
  });
});
