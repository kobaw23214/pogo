import { gt } from "@/i18n";
export type DataTableFormat = "csv" | "json";
export interface DataTableColumn { id: string; label: string }
export interface DataTableData { columns: DataTableColumn[]; rows: string[][] }
export type DataTableResult =
  | { ok: true; table: DataTableData }
  | { ok: false; reason: "empty" | "invalid" | "tooLarge" };

const MAX_SOURCE_BYTES = 256 * 1024;
const MAX_ROWS = 1_000;
const MAX_COLUMNS = 40;
const MAX_CELLS = 10_000;

function columns(labels: string[]): DataTableColumn[] {
  return labels.map((label, index) => ({ id: `c${index}`, label: label.trim() || gt("uiCoverage.table.column", { index: index + 1 }) }));
}

function withinBudget(table: DataTableData): boolean {
  return table.columns.length > 0 && table.columns.length <= MAX_COLUMNS && table.rows.length <= MAX_ROWS && table.columns.length * Math.max(table.rows.length, 1) <= MAX_CELLS;
}

// Quotes open only at the start of a field, with doubled quotes escaped inside;
// an unclosed quote retries the whole input with every quote treated literally.
// Model-written CSV often leaves thousands separators unquoted or puts prose
// containing commas in the last column. Only over-wide rows join digit-ending
// fields to a following three-digit group, from left to right until they fit.
// If all data rows are still equally wider than the header, add blank labels;
// otherwise join each row's overflow into its last column. Pad short rows with
// empty cells, and keep the multiline-header check and table budgets.
function parseCSV(source: string): DataTableResult {
  const input = source.replace(/^\uFEFF/, "");
  const splitRows = (parseQuotes: boolean) => {
    const rows: string[][] = [];
    let row: string[] = [];
    let field = "";
    let quoted = false;
    const finishRow = () => {
      row.push(field);
      if (row.some(value => value.trim() !== "")) rows.push(row);
      row = [];
      field = "";
    };
    for (let i = 0; i < input.length; i++) {
      const char = input[i];
      if (quoted) {
        if (char === '"') {
          if (input[i + 1] === '"') {
            field += '"';
            i++;
          } else {
            quoted = false;
          }
        } else {
          field += char;
        }
        continue;
      }
      if (parseQuotes && char === '"' && field === "") {
        quoted = true;
      } else if (char === ",") {
        row.push(field);
        field = "";
      } else if (char === "\n" || char === "\r") {
        if (char === "\r" && input[i + 1] === "\n") i++;
        finishRow();
      } else {
        field += char;
      }
    }
    if (field !== "" || row.length) finishRow();
    return { rows, quoted };
  };
  const parsed = splitRows(true);
  const rows = parsed.quoted ? splitRows(false).rows : parsed.rows;
  if (!rows.length) return { ok: false, reason: "empty" };
  const labels = rows[0];
  if (!labels.length || labels.some(label => label.includes("\n") || label.includes("\r"))) return { ok: false, reason: "invalid" };
  const dataRows = rows.slice(1);
  for (const values of dataRows) {
    for (let index = 0; values.length > labels.length && index < values.length - 1;) {
      if (/\d$/.test(values[index]) && /^\d{3}$/.test(values[index + 1])) {
        values.splice(index, 2, `${values[index]},${values[index + 1]}`);
      } else {
        index++;
      }
    }
  }
  const width = dataRows[0]?.length ?? labels.length;
  if (width > labels.length && dataRows.every(values => values.length === width)) {
    while (labels.length < width) labels.push("");
  }
  const table: DataTableData = { columns: columns(labels), rows: [] };
  for (const values of dataRows) {
    if (values.length > labels.length) {
      values.splice(labels.length - 1, values.length - labels.length + 1, values.slice(labels.length - 1).join(","));
    }
    table.rows.push(Array.from({ length: labels.length }, (_, index) => values[index] ?? ""));
  }
  if (!withinBudget(table)) return { ok: false, reason: "tooLarge" };
  return { ok: true, table };
}

function cellText(value: unknown): string {
  if (value === null || value === undefined) return "";
  if (typeof value === "string") return value;
  if (typeof value === "number" || typeof value === "boolean" || typeof value === "bigint") return String(value);
  return JSON.stringify(value) ?? "";
}

function parseJSON(source: string): DataTableResult {
  let parsed: unknown;
  try {
    parsed = JSON.parse(source);
  } catch {
    return { ok: false, reason: "invalid" };
  }
  let labels: string[] = [];
  let values: unknown[] = [];
  if (Array.isArray(parsed)) {
    values = parsed;
    const keys = new Set<string>();
    for (const row of values) {
      if (typeof row !== "object" || row === null || Array.isArray(row)) return { ok: false, reason: "invalid" };
      Object.keys(row).forEach(key => keys.add(key));
    }
    labels = [...keys];
  } else if (typeof parsed === "object" && parsed !== null) {
    const candidate = parsed as { columns?: unknown; rows?: unknown };
    if (!Array.isArray(candidate.columns) || !candidate.columns.every(column => typeof column === "string") || !Array.isArray(candidate.rows)) {
      return { ok: false, reason: "invalid" };
    }
    labels = candidate.columns;
    values = candidate.rows;
  } else {
    return { ok: false, reason: "invalid" };
  }
  if (!values.length) return { ok: false, reason: "empty" };
  const table: DataTableData = { columns: columns(labels), rows: [] };
  for (const row of values) {
    if (Array.isArray(row)) {
      if (row.length > labels.length) return { ok: false, reason: "invalid" };
      table.rows.push(Array.from({ length: labels.length }, (_, index) => cellText(row[index])));
    } else if (typeof row === "object" && row !== null) {
      table.rows.push(labels.map(label => cellText((row as Record<string, unknown>)[label])));
    } else {
      return { ok: false, reason: "invalid" };
    }
  }
  if (!withinBudget(table)) return { ok: false, reason: "tooLarge" };
  return { ok: true, table };
}

export function parseDataTable(source: string, format: DataTableFormat): DataTableResult {
  if (!source.trim()) return { ok: false, reason: "empty" };
  if (new TextEncoder().encode(source).byteLength > MAX_SOURCE_BYTES) return { ok: false, reason: "tooLarge" };
  return format === "csv" ? parseCSV(source) : parseJSON(source);
}

function csvCell(value: string): string {
  return /[",\r\n]/.test(value) ? `"${value.replace(/"/g, '""')}"` : value;
}

export function serializeCSV(table: DataTableData, rows = table.rows): string {
  return [table.columns.map(column => csvCell(column.label)).join(","), ...rows.map(row => row.map(csvCell).join(","))].join("\r\n");
}
