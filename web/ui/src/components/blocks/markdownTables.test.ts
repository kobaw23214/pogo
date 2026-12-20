import { describe, expect, it } from "vitest";
import MarkdownIt from "markdown-it";
import { cellText, markNumericColumns, tableSpan, type TableToken } from "./markdownTables";

const md = new MarkdownIt({ html: false, linkify: true, breaks: true });
const parse = (source: string) => md.parse(source, {}) as unknown as TableToken[];
const render = (tokens: TableToken[]) => md.renderer.render(tokens as never, md.options, {});

const TABLE = [
  "| 维度 | 现状 | 文件数 | 评价 |",
  "|---|---|---|---|",
  "| 目录结构 | 入口在根目录，配置集中 | 12 | 好 |",
  "| 测试 | 没有统一的入口说明 [1](#cite:S2) | 0 | 欠缺 |",
  "| 文档 | `README` 只有**简介** | 1 | 一般 |",
].join("\n");

describe("reading a Markdown table off the token stream", () => {
  it("finds where the table ends and what its cells say", () => {
    const tokens = parse(`前言\n\n${TABLE}\n\n后记`);
    const start = tokens.findIndex(token => token.type === "table_open");
    const span = tableSpan(tokens, start)!;
    expect(tokens[span.end]!.type).toBe("table_close");
    expect(span.header).toEqual(["维度", "现状", "文件数", "评价"]);
    expect(span.rows).toHaveLength(3);
    expect(span.rows[0]).toEqual(["目录结构", "入口在根目录，配置集中", "12", "好"]);
  });

  it("reads formatted cells as their text and leaves citation markers out", () => {
    const tokens = parse(TABLE);
    const span = tableSpan(tokens, 0)!;
    expect(span.rows[1]![1]).toBe("没有统一的入口说明");
    expect(span.rows[2]![1]).toBe("README 只有简介");
  });

  it("is null when the tokens there are not a table", () => {
    const tokens = parse("一段话");
    expect(tableSpan(tokens, 0)).toBeNull();
  });

  it("keeps the text of an ordinary link and an image's alt", () => {
    const tokens = parse("| a |\n|---|\n| [文档](https://example.com) 和 ![图示](x.png) |");
    expect(tableSpan(tokens, 0)!.rows[0]).toEqual(["文档 和 图示"]);
  });

  it("reads an empty cell as empty", () => {
    expect(cellText(undefined)).toBe("");
  });
});

describe("numeric columns of a Markdown table", () => {
  it("marks every cell of a numeric column, header included", () => {
    const tokens = parse(TABLE);
    const span = tableSpan(tokens, 0)!;
    expect(markNumericColumns(tokens, 0, span)).toEqual([false, false, true, false]);
    const html = render(tokens);
    expect(html.match(/<th class="num">/g)).toHaveLength(1);
    expect(html.match(/<td class="num">/g)).toHaveLength(3);
    expect(html).toContain('<td class="num">12</td>');
    expect(html).toContain("<td>好</td>");
  });

  it("leaves an alignment the author chose in place", () => {
    const tokens = parse("| 项 | 数值 |\n|:---|:---|\n| 首屏 | 600 |\n| 会话页 | 800 |");
    markNumericColumns(tokens, 0, tableSpan(tokens, 0)!);
    // The class is there for the figures; the author's inline style still decides the side.
    expect(render(tokens)).toContain('<td style="text-align:left" class="num">600</td>');
  });

  it("marks nothing in a table of words", () => {
    const tokens = parse("| a | b |\n|---|---|\n| 好 | 一般 |");
    expect(markNumericColumns(tokens, 0, tableSpan(tokens, 0)!)).toEqual([false, false]);
    expect(render(tokens)).not.toContain("num");
  });
});
