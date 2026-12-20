import { describe, expect, it } from "vitest";
import { getLocale, setLocale } from "@/i18n";
import { parseDataTable, serializeCSV } from "./dataTable";

describe("data table parsing", () => {
  it("parses quoted CSV cells, escaped quotes and embedded newlines", () => {
    const result = parseDataTable('name,notes\r\nAlpha,"a,b"\r\nBeta,"say ""hello""\nnext"\r\n', "csv");
    expect(result).toMatchObject({ ok: true });
    if (!result.ok) return;
    expect(result.table.columns.map(column => column.label)).toEqual(["name", "notes"]);
    expect(result.table.rows).toEqual([["Alpha", "a,b"], ["Beta", "say \"hello\"\nnext"]]);
  });

  it("joins uneven CSV overflow into the last column while preserving literal quotes", () => {
    const result = parseDataTable(`边界地带,UTC偏移,当地状态(UTC 16:26 时),越界原因
基里巴斯·圣诞岛,+14,11月17日 06:26 周二,1995年基里巴斯把日期变更线东移,让全国同一天,并抢"最早进入新千年"
萨摩亚,+13,11月17日 05:26 周二,2011年从-11改+13,与澳大利亚/新西兰贸易对齐,跳过了2011-12-30
美属萨摩亚,-11,116年11月16日 05:26 周一,保持与萨摩亚仅1小时(钟面)但相差一天
贝克岛,-12,11月16日 04:26 周一,无人岛,理论下限`, "csv");
    expect(result).toMatchObject({ ok: true });
    if (!result.ok) return;
    expect(result.table.columns).toHaveLength(4);
    expect(result.table.rows.map(row => row[3])).toEqual([
      '1995年基里巴斯把日期变更线东移,让全国同一天,并抢"最早进入新千年"',
      "2011年从-11改+13,与澳大利亚/新西兰贸易对齐,跳过了2011-12-30",
      "保持与萨摩亚仅1小时(钟面)但相差一天",
      "无人岛,理论下限",
    ]);
    expect(result.table.rows.every(row => row.length === 4)).toBe(true);
  });

  it("joins thousands separators in over-wide CSV rows before aligning columns", () => {
    const result = parseDataTable(`输入,普通双递归栈深,小侧递归+大侧循环栈深
已排序 n=900,900,2
随机 n=1,000,000,约 n log n 级别但深度仍不可控,14 (≈log₂n=19 的量级)
已排序 n=1500,RecursionError (默认上限1000),1~2`, "csv");
    expect(result).toMatchObject({ ok: true });
    if (!result.ok) return;
    expect(result.table.columns).toHaveLength(3);
    expect(result.table.rows).toEqual([
      ["已排序 n=900", "900", "2"],
      ["随机 n=1,000,000", "约 n log n 级别但深度仍不可控", "14 (≈log₂n=19 的量级)"],
      ["已排序 n=1500", "RecursionError (默认上限1000)", "1~2"],
    ]);
  });

  it("keeps quoted commas and escaped quotes in standard CSV", () => {
    const result = parseDataTable('a,b\n"x, y","say ""hi"""', "csv");
    expect(result).toMatchObject({ ok: true });
    if (!result.ok) return;
    expect(result.table.rows).toEqual([["x, y", 'say "hi"']]);
  });

  it("adds localized headers when all CSV data rows have the same extra width", () => {
    const locale = getLocale();
    setLocale("zh-CN");
    try {
      const result = parseDataTable("a,b\n1,2,3\n4,5,6", "csv");
      expect(result).toMatchObject({ ok: true });
      if (!result.ok) return;
      expect(result.table.columns.map(column => column.label)).toEqual(["a", "b", "列 3"]);
      expect(result.table.rows).toEqual([["1", "2", "3"], ["4", "5", "6"]]);
    } finally {
      setLocale(locale);
    }
  });

  it("pads short CSV rows with empty cells", () => {
    const result = parseDataTable("a,b,c\nx,y\nz", "csv");
    expect(result).toMatchObject({ ok: true });
    if (!result.ok) return;
    expect(result.table.rows).toEqual([["x", "y", ""], ["z", "", ""]]);
  });

  it("leaves thousands-like fields separate when the CSV row already fits", () => {
    const result = parseDataTable("a,b,c,d\nx,1,000,y", "csv");
    expect(result).toMatchObject({ ok: true });
    if (!result.ok) return;
    expect(result.table.rows).toEqual([["x", "1", "000", "y"]]);
  });

  it("retries CSV with unclosed quotes as literal text", () => {
    const result = parseDataTable('a,b\n"x,1', "csv");
    expect(result).toMatchObject({ ok: true });
    if (!result.ok) return;
    expect(result.table.rows).toEqual([['"x', "1"]]);
  });

  it("reparses earlier rows too when a later CSV quote is unclosed", () => {
    const result = parseDataTable('a,b\n"left","say ""hi"""\n"x,1', "csv");
    expect(result).toMatchObject({ ok: true });
    if (!result.ok) return;
    expect(result.table.rows).toEqual([['"left"', '"say ""hi"""'], ['"x', "1"]]);
  });

  it("accepts object arrays and explicit column/row JSON shapes", () => {
    const objects = parseDataTable('[{"name":"Alpha","value":2},{"name":"Beta","value":10,"extra":true}]', "json");
    expect(objects).toMatchObject({ ok: true });
    if (objects.ok) {
      expect(objects.table.columns.map(column => column.label)).toEqual(["name", "value", "extra"]);
      expect(objects.table.rows[1]).toEqual(["Beta", "10", "true"]);
    }
    const explicit = parseDataTable('{"columns":["name","value"],"rows":[["Alpha",2],["Beta",10]]}', "json");
    expect(explicit).toMatchObject({ ok: true });
  });

  it("rejects malformed and oversized input without rendering it", () => {
    expect(parseDataTable('"a\nb",c\n1,2', "csv")).toEqual({ ok: false, reason: "invalid" });
    expect(parseDataTable("[1,2,3]", "json")).toEqual({ ok: false, reason: "invalid" });
    expect(parseDataTable("x".repeat(257 * 1024), "csv")).toEqual({ ok: false, reason: "tooLarge" });
    expect(parseDataTable(`a\n${Array.from({ length: 1001 }, () => "1").join("\n")}`, "csv")).toEqual({ ok: false, reason: "tooLarge" });
    expect(parseDataTable(`a\n${Array.from({ length: 41 }, () => "x").join(",")}`, "csv")).toEqual({ ok: false, reason: "tooLarge" });
    const wideRow = Array.from({ length: 20 }, () => "x").join(",");
    expect(parseDataTable(`a\n${Array.from({ length: 501 }, () => wideRow).join("\n")}`, "csv")).toEqual({ ok: false, reason: "tooLarge" });
  });

  it("exports valid CSV with quoting and CRLF rows", () => {
    const parsed = parseDataTable('name,notes\nAlpha,"a,b"', "csv");
    if (!parsed.ok) throw new Error("fixture did not parse");
    expect(serializeCSV(parsed.table)).toBe('name,notes\r\nAlpha,"a,b"');
    expect(parsed.table.rows[0][0]).toBe("Alpha");
  });

  it("keeps duplicate headers independent and stringifies nested values", () => {
    const csv = parseDataTable("name,name\nAlpha,Beta", "csv");
    if (!csv.ok) throw new Error("duplicate headers were rejected");
    expect(csv.table.columns.map(column => column.id)).toEqual(["c0", "c1"]);
    expect(csv.table.rows[0]).toEqual(["Alpha", "Beta"]);
    const json = parseDataTable('[{"name":"Alpha","meta":{"rank":2}}]', "json");
    if (!json.ok) throw new Error("nested JSON was rejected");
    expect(json.table.rows[0][1]).toBe('{"rank":2}');
  });

  it("classifies empty JSON tables as empty rather than oversized", () => {
    expect(parseDataTable("[]", "json")).toEqual({ ok: false, reason: "empty" });
    expect(parseDataTable('{"columns":["name"],"rows":[]}', "json")).toEqual({ ok: false, reason: "empty" });
  });

  it("classifies blank CSV input and rows as empty", () => {
    expect(parseDataTable(" \n", "csv")).toEqual({ ok: false, reason: "empty" });
    expect(parseDataTable(", ,\n,,", "csv")).toEqual({ ok: false, reason: "empty" });
  });
});
