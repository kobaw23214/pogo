import { describe, expect, it } from "vitest";
import type { ShortcutFolder, ShortcutSnapshot } from "@/api/shortcuts";
import { shortcutPreviewPieces, shortcutRowAfter, shortcutRowParentKey, shortcutSearchRows, shortcutTreeRows } from "./shortcutRows";

const folders: ShortcutFolder[] = [{ id: "db", name: "数据库" }, { id: "q", name: "查询模板", parent_id: "db" }, { id: "flow", name: "固定流程" }];
const items: ShortcutSnapshot[] = [
  { id: "bg", title: "项目背景", language: "markdown", content: "# 项目背景\n\nPogo 是一个本地运行的 Agent 平台。\n\n- 目标用户：小团队" },
  { id: "sql", title: "常用 SQL", language: "sql", parent_id: "db", content: "-- 按天统计\nSELECT date(created_at)\nFROM sessions;" },
  { id: "release", title: "发布前检查", parent_id: "flow", content: "1. 全量测试\n2. 回滚排练" },
];

describe("the shortcut tree (ui-details 47)", () => {
  it("lists folders before shortcuts at each level, closed until opened, with how many each holds", () => {
    const rows = shortcutTreeRows(folders, items, new Set());
    expect(rows.map(row => row.key)).toEqual(["f:db", "f:flow", "s:bg"]);
    expect(rows.map(row => [row.posinset, row.setsize])).toEqual([[1, 3], [2, 3], [3, 3]]);
    const db = rows[0];
    expect(db.kind === "folder" && [db.count, db.open]).toEqual([2, false]);
  });

  it("opens a folder in place: its rows follow it, one level in, and know the way back", () => {
    const rows = shortcutTreeRows(folders, items, new Set(["db", "q"]));
    expect(rows.map(row => `${row.key}@${row.level}`)).toEqual(["f:db@1", "f:q@2", "s:sql@2", "f:flow@1", "s:bg@1"]);
    const q = rows[1];
    expect(q.kind === "folder" && [q.count, q.open]).toEqual([0, true]);
    expect(shortcutRowParentKey(rows[2])).toBe("f:db");
    expect(shortcutRowParentKey(rows[0])).toBe("");
  });

  it("keeps a shortcut whose folder is missing from the view at the root instead of losing it", () => {
    const rows = shortcutTreeRows([], [{ id: "lost", title: "孤儿", content: "x", parent_id: "gone" }], new Set());
    expect(rows.map(row => row.key)).toEqual(["s:lost"]);
  });

  it("searches every folder, open or not, and says where each match is", () => {
    const rows = shortcutSearchRows(folders, items, "SQL");
    expect(rows.map(row => [row.key, row.level, row.path.map(folder => folder.name)])).toEqual([["s:sql", 1, ["数据库"]]]);
    const folderHits = shortcutSearchRows(folders, items, "模板");
    expect(folderHits.map(row => [row.key, row.path.map(folder => folder.name)])).toEqual([["f:q", ["数据库"]]]);
    const content = shortcutSearchRows(folders, items, "回滚");
    const hit = content[0];
    expect(hit.kind === "item" && hit.preview.some(piece => piece.match && piece.text === "回滚")).toBe(true);
  });

  it("moves through the rows with the arrow keys, stopping at the ends", () => {
    const rows = shortcutTreeRows(folders, items, new Set());
    expect(shortcutRowAfter(rows, "f:db", "next")).toBe("f:flow");
    expect(shortcutRowAfter(rows, "s:bg", "next")).toBe("s:bg");
    expect(shortcutRowAfter(rows, "f:db", "prev")).toBe("f:db");
    expect(shortcutRowAfter(rows, "f:flow", "last")).toBe("s:bg");
    expect(shortcutRowAfter(rows, "nowhere", "next")).toBe("f:db");
    expect(shortcutRowAfter([], "", "first")).toBe("");
  });
});

describe("a shortcut row's second line", () => {
  it("drops Markdown marks and a first line that only repeats the title", () => {
    expect(shortcutPreviewPieces(items[0])).toEqual([{ text: "Pogo 是一个本地运行的 Agent 平台。 目标用户：小团队" }]);
  });
  it("shows code as it is written", () => {
    expect(shortcutPreviewPieces(items[1])).toEqual([{ text: "-- 按天统计 SELECT date(created_at) FROM sessions;" }]);
  });
  it("names what structured content holds rather than spelling out its bodies", () => {
    const nested: ShortcutSnapshot = { id: "weekly", title: "周报", content: "", parts: [{ type: "text", text: "按下面的格式写：\n" }, { type: "shortcut", shortcut_id: "fmt", title: "周报格式", text: "很长的正文" }, { type: "file", path: "uploads/plan.md", name: "plan.md" } as never] };
    expect(shortcutPreviewPieces(nested)).toEqual([{ text: "按下面的格式写：" }, { text: "周报格式", ref: true }, { text: "plan.md", ref: true }]);
  });
  it("is empty for empty content", () => {
    expect(shortcutPreviewPieces({ id: "e", title: "空", content: "  \n " })).toEqual([]);
  });
  it.each([undefined, "", "text", "markdown"])("extracts formulas and drops prose markup for language %s, with or without parts", language => {
    const content = String.raw`**重点** __说明__ ~~旧文~~ ` + "`字段`" + String.raw` $$\frac{QK^T}{\sqrt{d_k}}$$ 与 $x^2$、\[y^2\]、\(z^2\)`;
    for (const structured of [false, true]) {
      const item: ShortcutSnapshot = { id: "math", title: "公式", language, content, ...(structured ? { parts: [{ type: "text", text: content }] } : {}) };
      const before = JSON.stringify(item), pieces = shortcutPreviewPieces(item);
      expect(pieces.filter(piece => piece.math).map(piece => piece.text)).toEqual([String.raw`\frac{QK^T}{\sqrt{d_k}}`, "x^2", "y^2", "z^2"]);
      const text = pieces.filter(piece => !piece.math).map(piece => piece.text).join(" ");
      for (const marker of ["$", String.raw`\(`, String.raw`\[`, "**", "__", "~~", "`"]) expect(text).not.toContain(marker);
      for (const word of ["重点", "说明", "旧文", "字段"]) expect(text).toContain(word);
      expect(JSON.stringify(item)).toBe(before);
    }
  });
  it("shares answer boundaries for currency, escapes and inline code", () => {
    const content = ["总价 $5 和 $6", String.raw`\$escaped\$`, "`$code$`", "$x$ 和 $y$"].join("\n");
    const pieces = shortcutPreviewPieces({ id: "bounds", title: "边界", content });
    expect(pieces.filter(piece => piece.math).map(piece => piece.text)).toEqual(["x", "y"]);
    expect(pieces.filter(piece => !piece.math).map(piece => piece.text).join(" ")).toContain("$5 和 $6");
  });
  it("keeps multiline display math as one source piece and preserves reference names", () => {
    const pieces = shortcutPreviewPieces({ id: "parts", title: "资料", content: "", parts: [
      { type: "text", text: "说明\n\n$$\n\\frac{a}{b}\n$$\n\n\\[\nc^2\n\\]" },
      { type: "shortcut", shortcut_id: "child", title: "内层", text: "private body" },
    ] });
    expect(pieces.filter(piece => piece.math).map(piece => piece.text)).toEqual([String.raw`\frac{a}{b}`, "c^2"]);
    expect(pieces[pieces.length - 1]).toEqual({ text: "内层", ref: true });
  });
  it.each(["$$x$$ 与 $$y$$", String.raw`\[x\] 与 \[y\]`])("keeps separate display formulas free of delimiters: %s", content => {
    expect(shortcutPreviewPieces({ id: "adjacent", title: "相邻公式", content })).toEqual([{ text: "x", math: true }, { text: "与" }, { text: "y", math: true }]);
  });
  it("keeps SQL source literal, including formulas and Markdown marks", () => {
    const content = "SELECT $$x^2$$, '$y$', '**literal**';";
    for (const structured of [false, true]) {
      expect(shortcutPreviewPieces({ id: "sql", title: "SQL", content, language: "sql", ...(structured ? { parts: [{ type: "text" as const, text: content }] } : {}) })).toEqual([{ text: content }]);
    }
  });
  it("budgets 200 Unicode source characters, counting TeX instead of delimiters or HTML", () => {
    const content = "题".repeat(180) + "$$" + "x".repeat(30) + "$$尾部";
    for (const structured of [false, true]) {
      const pieces = shortcutPreviewPieces({ id: "budget", title: "预算", content, ...(structured ? { parts: [{ type: "text" as const, text: content }] } : {}) });
      expect(pieces).toEqual([{ text: "题".repeat(180) }, { text: "x".repeat(20), math: true }]);
      expect(pieces.reduce((sum, piece) => sum + [...piece.text].length, 0)).toBe(200);
    }
  });
  it("preserves math while highlighting a late search hit without exposing cut delimiters", () => {
    const content = "前言".repeat(200) + "\n\n$$x^2$$\n\n**关键词** 与 $y$";
    const [row] = shortcutSearchRows([], [{ id: "search", title: "搜索", content }], "关键词");
    expect(row.kind).toBe("item");
    if (row.kind !== "item") throw new Error("missing item");
    expect(row.preview).toContainEqual({ text: "关键词", match: true });
    expect(row.preview.filter(piece => piece.math).map(piece => piece.text)).toEqual(["x^2", "y"]);
    expect(row.preview.filter(piece => !piece.math).map(piece => piece.text).join(" ")).not.toContain("$");
  });
});

describe("oneLineTex", () => {
  it("writes fractions on the line, with an operand that has an operator in parentheses", async () => {
    const { oneLineTex } = await import("./shortcutRows");
    expect(oneLineTex(String.raw`\mathrm{softmax}\left(\frac{QK^T}{\sqrt{d_k}}\right)V`)).toBe(String.raw`\mathrm{softmax}({QK^T}/{\sqrt{d_k}})V`);
    expect(oneLineTex(String.raw`\dfrac{a+b}{2} = \tfrac{1}{n}`)).toBe(String.raw`(a+b)/{2} = {1}/{n}`);
    expect(oneLineTex(String.raw`\frac{\frac{1}{x}}{y \cdot z}`)).toBe(String.raw`{{1}/{x}}/(y \cdot z)`);
    expect(oneLineTex(String.raw`\fraction \frac12 x^2`)).toBe(String.raw`\fraction \frac12 x^2`);
    expect(oneLineTex(String.raw`\left.\Bigl[x\Bigr]\right| \leftarrow \bigg\{y\bigg\}`)).toBe(String.raw`[x]| \leftarrow \{y\}`);
  });
});

