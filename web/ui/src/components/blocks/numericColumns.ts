/**
 * Which columns of a table are numbers (ui-details 06): those are set flush
 * right in tabular figures, so 12, 0 and 1,204 line up by their units and can
 * be compared down the column.
 *
 * A cell is a number when it is digits with the dressing numbers come in — a
 * sign, a comparison mark, a currency symbol, thousands separators, a decimal
 * part, a percent sign or a short unit (600 KB, 12ms, 3.5x). It is not one
 * when it merely contains digits: a date, a time, a version (1.2.3), a range
 * (10–20) and an identifier with letters in it all stay left, because lining
 * those up by their last character tells nobody anything.
 *
 * A column is numeric when it has at least one number and every cell that is
 * not empty is one. A dash or "n/a" counts as empty, the way a table marks a
 * missing value.
 */

const NUMBER = /^[~≈<>≤≥]?\s?[+\-−]?\s?[$€£¥]?\s?\d[\d,_  ]*(?:\.\d+)?\s?(?:%|‰|°|[A-Za-zµ]{1,4}(?:\/[A-Za-z]{1,3})?)?$/;
const EMPTY = /^(?:[-–—·]|n\/?a|null|none|nil)?$/i;

/** Whether one cell's text reads as a number. */
export function isNumericCell(text: string): boolean {
  const value = text.trim();
  // A unit-looking suffix made only of letters after digits also matches a
  // hex-like identifier (3f2a, 12ab); a real quantity has no digit after its
  // unit, which the pattern already demands, and has at most four letters.
  return value.length > 0 && value.length <= 24 && NUMBER.test(value);
}

/** Whether a cell says "no value here". */
export function isEmptyCell(text: string): boolean {
  return EMPTY.test(text.trim());
}

/**
 * For each of `columns` columns, whether it is numeric. `rows` is the body
 * only: a header is words either way.
 */
export function numericColumns(rows: readonly (readonly string[])[], columns: number): boolean[] {
  return Array.from({ length: columns }, (_, column) => {
    let numbers = 0;
    for (const row of rows) {
      const cell = row[column] ?? "";
      if (isEmptyCell(cell)) continue;
      if (!isNumericCell(cell)) return false;
      numbers += 1;
    }
    return numbers > 0;
  });
}

/** One row as tab-separated text; tabs and line breaks inside a cell become spaces. */
function tsvRow(cells: readonly string[]): string {
  return cells.map(cell => cell.replace(/[\t\r\n]+/g, " ").trim()).join("\t");
}

const escapeHTML = (text: string) => text.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");

/**
 * A table as the two things a clipboard can carry: tab-separated text, which
 * is what an editor gets, and a bare HTML table, which is what a spreadsheet
 * or a document asks for first and pastes as cells. Both are built from the
 * cells' text, never from rendered markup.
 */
export function tableClipboard(header: readonly string[], rows: readonly (readonly string[])[]): { text: string; html: string } {
  const text = [header, ...rows].map(tsvRow).join("\n");
  const cells = (tag: string, row: readonly string[]) => `<tr>${row.map(cell => `<${tag}>${escapeHTML(cell.trim())}</${tag}>`).join("")}</tr>`;
  const html = `<table><thead>${cells("th", header)}</thead><tbody>${rows.map(row => cells("td", row)).join("")}</tbody></table>`;
  return { text, html };
}
