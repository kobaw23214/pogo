import { describe, expect, it } from "vitest";
import { isEmptyCell, isNumericCell, numericColumns, tableClipboard } from "./numericColumns";

describe("what counts as a number in a table cell", () => {
  it("takes plain, signed, separated and decimal numbers", () => {
    for (const value of ["0", "12", "1,204", "1 204", "3.14", "-2", "−2", "+14", "0012"]) expect(isNumericCell(value), value).toBe(true);
  });

  it("takes numbers with the dressing they usually wear", () => {
    for (const value of ["35%", "35 %", "$1,200", "¥ 300", "600 KB", "12ms", "3.5x", "~5", "≈ 40", "<1", "≥ 90%", "120 req/s", "20°"]) expect(isNumericCell(value), value).toBe(true);
  });

  it("leaves dates, times, versions, ranges and identifiers alone", () => {
    for (const value of ["2026-11-13", "18:05", "1.2.3", "10–20", "10-20", "v2", "a1b2", "r53", "3 行", "12 个文件", "第 4 行", "", "好", "N/A"]) expect(isNumericCell(value), value).toBe(false);
  });

  it("does not mistake a long run of digits and letters for a quantity", () => {
    expect(isNumericCell("123456789012345678901234567890")).toBe(false);
    expect(isNumericCell("12 packages")).toBe(false);
  });

  it("knows the ways a table says a value is missing", () => {
    for (const value of ["", " ", "-", "–", "—", "n/a", "N/A", "null", "none"]) expect(isEmptyCell(value), value).toBe(true);
    expect(isEmptyCell("0")).toBe(false);
  });
});

describe("which columns are numeric", () => {
  it("is a column whose cells are all numbers", () => {
    const rows = [
      ["目录结构", "入口在根目录，配置集中", "12", "好"],
      ["测试", "没有统一的入口说明", "0", "欠缺"],
      ["文档", "README 只有简介", "1", "一般"],
    ];
    expect(numericColumns(rows, 4)).toEqual([false, false, true, false]);
  });

  it("looks past missing values but needs at least one number", () => {
    expect(numericColumns([["a", "—", "—"], ["b", "3", "n/a"], ["c", "", "-"]], 3)).toEqual([false, true, false]);
  });

  it("is not numeric when one cell is words", () => {
    expect(numericColumns([["1"], ["2"], ["很多"]], 1)).toEqual([false]);
  });

  it("copes with short rows and an empty table", () => {
    expect(numericColumns([["1", "2"], ["3"]], 2)).toEqual([true, true]);
    expect(numericColumns([], 2)).toEqual([false, false]);
  });
});

describe("a table on the clipboard", () => {
  it("is tab-separated text and a bare HTML table, from the cells' text", () => {
    const { text, html } = tableClipboard(["维度", "文件数"], [["目录\t结构", "12"], ["a<b>&c", "0"]]);
    expect(text).toBe("维度\t文件数\n目录 结构\t12\na<b>&c\t0");
    expect(html).toBe("<table><thead><tr><th>维度</th><th>文件数</th></tr></thead><tbody><tr><td>目录\t结构</td><td>12</td></tr><tr><td>a&lt;b&gt;&amp;c</td><td>0</td></tr></tbody></table>");
  });

  it("keeps a cell on one line", () => {
    expect(tableClipboard(["x"], [["第一行\n第二行"]]).text).toBe("x\n第一行 第二行");
  });
});
