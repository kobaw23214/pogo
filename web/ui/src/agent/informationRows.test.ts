import { describe, expect, it } from "vitest";
import type { InformationEntry } from "@/api/information";
import { informationFileType, informationRowSummary } from "./informationRows";

const file = (name: string, mime = "application/octet-stream"): InformationEntry => ({ id: "file", parent_id: "", kind: "file", name: "Display name", version: 1, created_at: "", updated_at: "", file: { name, mime, size: 36 * 1024, sha256: "", asset: "" } });
const t = (key: string) => ({ "information.fileType.word": "Word 文档", "information.shortcut": "快捷方式" })[key] || key;

describe("Information row descriptions", () => {
  it.each([
    ["report.DOCX", "word"], ["report.doc", "word"], ["report.xlsx", "excel"], ["slides.pptx", "powerpoint"], ["report.pdf", "pdf"], ["image.png", "image"], ["notes.md", "text"], ["data.csv", "text"], ["source.ts", "text"], ["archive.zip", "file"],
  ])("uses a readable type for %s", (name, type) => expect(informationFileType(file(name))).toBe(type));

  it.each([
    ["application/msword", "word"], ["application/vnd.openxmlformats-officedocument.wordprocessingml.document", "word"], ["application/vnd.ms-excel", "excel"], ["application/vnd.openxmlformats-officedocument.presentationml.presentation", "powerpoint"], ["application/pdf", "pdf"], ["image/jpeg", "image"], ["TEXT/PLAIN; charset=utf-8", "text"], ["application/json", "text"], ["application/ld+json", "text"], ["application/octet-stream", "file"],
  ])("falls back to MIME %s", (mime, type) => expect(informationFileType(file("unknown", mime))).toBe(type));

  it("prefers excerpts, keeps empty shortcuts readable, and formats file sizes", () => {
    const entry = file("report.docx");
    expect(informationRowSummary(entry, t, "zh-CN")).toBe("Word 文档 · 36 KB");
    expect(informationRowSummary({ ...entry, excerpt: "First line" }, t, "zh-CN")).toBe("First line");
    expect(informationRowSummary({ ...entry, kind: "shortcut", file: undefined, excerpt: "" }, t, "zh-CN")).toBe("快捷方式");
    expect(informationRowSummary({ ...entry, kind: "shortcut", excerpt: "Shortcut text" }, t, "zh-CN")).toBe("Shortcut text");
    expect(informationRowSummary({ ...entry, kind: "folder" }, t, "zh-CN")).toBe("");
    expect(informationRowSummary({ ...entry, file: { ...entry.file!, size: 1536 } }, t, "de")).toBe("Word 文档 · 1,5 KB");
  });
});
