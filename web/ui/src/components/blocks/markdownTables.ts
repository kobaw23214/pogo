import { numericColumns } from "./numericColumns";

/**
 * A Markdown table, read off markdown-it's token stream.
 *
 * MarkdownView lifts a top-level table out of the prose and gives it the same
 * frame as a code block (ui-details 06). For that it needs three things the
 * renderer does not hand back: where the table ends, how many rows it has, and
 * what its cells say as plain text — for the row count in the header, for
 * deciding which columns are numbers, and for the copy button.
 *
 * Only the token shape is used here, so the functions take a structural type
 * rather than markdown-it's class and can be tested with a parser instance.
 */
export interface TableToken {
  type: string;
  content: string;
  children: TableToken[] | null;
  attrGet(name: string): string | null;
  attrJoin(name: string, value: string): void;
}

export interface TableSpan {
  /** Index of the matching table_close. */
  end: number;
  header: string[];
  rows: string[][];
}

/**
 * The text a cell shows, without what a reader would not copy: an inline
 * citation's number is a marker, not content, so `[1](#cite:S3)` contributes
 * nothing; an image contributes its alt text.
 */
export function cellText(inline: TableToken | undefined): string {
  if (!inline?.children) return inline?.content ?? "";
  let out = "";
  let citeDepth = 0;
  for (const child of inline.children) {
    if (child.type === "link_open") {
      if (citeDepth > 0 || (child.attrGet("href") ?? "").startsWith("#cite:")) citeDepth += 1;
    } else if (child.type === "link_close") {
      if (citeDepth > 0) citeDepth -= 1;
    } else if (citeDepth > 0) {
      continue;
    } else if (child.type === "softbreak" || child.type === "hardbreak") {
      out += " ";
    } else if (child.type === "text" || child.type === "code_inline" || child.type === "image") {
      out += child.content;
    } else if (child.children?.length) {
      out += cellText(child);
    } else if (!child.type.endsWith("_open") && !child.type.endsWith("_close")) {
      out += child.content;
    }
  }
  return out.replace(/\s+/g, " ").trim();
}

/** Reads the table that opens at `start`; null when the tokens there are not one whole table. */
export function tableSpan(tokens: readonly TableToken[], start: number): TableSpan | null {
  if (tokens[start]?.type !== "table_open") return null;
  const header: string[] = [];
  const rows: string[][] = [];
  let depth = 0;
  let inHead = false;
  let row: string[] | null = null;
  for (let i = start; i < tokens.length; i += 1) {
    const token = tokens[i]!;
    if (token.type === "table_open") depth += 1;
    else if (token.type === "table_close") {
      depth -= 1;
      if (depth === 0) return { end: i, header, rows };
    } else if (depth !== 1) continue;
    else if (token.type === "thead_open") inHead = true;
    else if (token.type === "thead_close") inHead = false;
    else if (token.type === "tr_open") row = [];
    else if (token.type === "tr_close") {
      if (row) {
        if (inHead) header.push(...row);
        else rows.push(row);
      }
      row = null;
    } else if ((token.type === "th_open" || token.type === "td_open") && row) {
      row.push(cellText(tokens[i + 1]?.type === "inline" ? tokens[i + 1] : undefined));
    }
  }
  return null;
}

/**
 * Marks the cells of numeric columns with class "num" so the stylesheet can
 * set them flush right in tabular figures. A column the author aligned by
 * hand (`:---`, `:--:`, `--:`) keeps the author's alignment: markdown-it puts
 * that on the cell as an inline style, which a class never overrides.
 */
export function markNumericColumns(tokens: readonly TableToken[], start: number, span: TableSpan): boolean[] {
  const columns = Math.max(span.header.length, ...span.rows.map(row => row.length), 0);
  const numeric = numericColumns(span.rows, columns);
  if (!numeric.some(Boolean)) return numeric;
  let column = 0;
  let depth = 0;
  for (let i = start; i <= span.end; i += 1) {
    const token = tokens[i]!;
    if (token.type === "table_open") depth += 1;
    else if (token.type === "table_close") depth -= 1;
    else if (depth !== 1) continue;
    else if (token.type === "tr_open") column = 0;
    else if (token.type === "th_open" || token.type === "td_open") {
      if (numeric[column]) token.attrJoin("class", "num");
      column += 1;
    }
  }
  return numeric;
}
