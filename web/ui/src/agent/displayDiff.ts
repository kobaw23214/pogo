// A diff as lines to draw (ui-details 25): the number, the sign, the text —
// the way the confirmation card draws a change, so a change reads the same
// before it is allowed and after it was made.
//
// Two forms arrive. The Go side's display form (diff/format.go Display), which
// tool results carry: "<sign><right-aligned number> <text>" per line, and
// "… N unchanged line(s)" for a folded run. And a unified patch's body, which
// the workspace's cumulative diff carries: hunk headers give the numbers.
// Neither is re-diffed here; both are only taken apart.

export interface DiffLine {
  kind: "add" | "del" | "ctx" | "gap";
  /** The line's number: in the new file, or in the old one for a removed line. */
  no?: number;
  text: string;
  /** For a gap: how many unchanged lines it stands for, when that is known. */
  skipped?: number;
  noNewline?: boolean;
  /** The preview budget excluded additional changed lines. */
  omitted?: boolean;
}

const DISPLAY_LINE = /^([+\- ])\s*(\d+)(?: (.*))?$/s;
const DISPLAY_GAP = /^\s*… (\d+) unchanged line\(s\)\s*$/;

/**
 * The display form, line by line. A line that fits neither shape is kept as
 * context. The form numbers an unchanged line by the old file; here it gets
 * its number in the new one — every added and removed line before it is in
 * the diff, so the shift is known — and the column then reads straight down:
 * 4, +5, +6, 7 rather than 4, +5, +6, 5.
 */
export function parseDisplayDiff(diff: string): DiffLine[] {
  if (!diff) return [];
  let shift = 0;
  return diff.replace(/\n$/, "").split("\n").map((raw): DiffLine => {
    const gap = DISPLAY_GAP.exec(raw);
    if (gap) return { kind: "gap", text: "", skipped: Number(gap[1]) };
    const line = DISPLAY_LINE.exec(raw);
    if (!line) return { kind: "ctx", text: raw };
    const no = Number(line[2]), text = line[3] ?? "";
    if (line[1] === "+") { shift++; return { kind: "add", no, text }; }
    if (line[1] === "-") { shift--; return { kind: "del", no, text }; }
    return { kind: "ctx", no: no + shift, text };
  });
}

const HUNK = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/;

/**
 * A unified patch, with or without its ---/+++ header. Each hunk after the
 * first starts with a gap: the lines between two hunks are not in the patch.
 */
export function parseUnifiedPatch(patch: string): DiffLine[] {
  const out: DiffLine[] = [];
  let oldNo = 0, newNo = 0, inHunk = false;
  for (const raw of patch.replace(/\n$/, "").split("\n")) {
    const hunk = HUNK.exec(raw);
    if (hunk) {
      const nextOld = Number(hunk[1]), nextNew = Number(hunk[2]);
      const skipped = inHunk ? Math.max(0, nextNew - newNo) : Math.max(0, Math.min(nextOld, nextNew) - 1);
      if (inHunk || skipped) out.push({ kind: "gap", text: "", skipped: skipped || undefined });
      oldNo = nextOld;
      newNo = nextNew;
      inHunk = true;
      continue;
    }
    if (!inHunk) continue;
    if (raw.startsWith("\\")) {
      const previous = out[out.length - 1];
      if (previous && previous.kind !== "gap" && raw === "\\ No newline at end of file") previous.noNewline = true;
      continue;
    }
    if (raw.startsWith("+")) out.push({ kind: "add", no: newNo++, text: raw.slice(1) });
    else if (raw.startsWith("-")) out.push({ kind: "del", no: oldNo++, text: raw.slice(1) });
    else { out.push({ kind: "ctx", no: newNo, text: raw.slice(1) }); oldNo++; newNo++; }
  }
  return out;
}

type FileReceipt = { added?: unknown; removed?: unknown; diff?: unknown; patch?: unknown };

/** Current receipts contain Go's display text. Some older ones only have a
 * unified patch. Do not colour its file names or count them as changes. */
export function receiptDiff(receipt: FileReceipt): string {
  const text = typeof receipt.diff === "string" ? receipt.diff : "";
  if (text && !/^(?:--- |@@ -|diff --git )/.test(text)) return text;
  const patch = text || (typeof receipt.patch === "string" ? receipt.patch : "");
  if (!patch) return "";
  let shift = 0;
  return parseUnifiedPatch(patch).map(line => {
    if (line.kind === "gap") return line.skipped ? `… ${line.skipped} unchanged line(s)` : "⋯";
    // Display numbers context by the old file, parseDisplayDiff shifts it.
    const no = line.kind === "ctx" ? (line.no ?? 0) - shift : line.no;
    const sign = line.kind === "add" ? "+" : line.kind === "del" ? "-" : " ";
    shift += line.kind === "add" ? 1 : line.kind === "del" ? -1 : 0;
    return `${sign}${no} ${line.text}`;
  }).join("\n");
}

/** A receipt's total is for the entire file, even if the body was omitted.
 * Write receipts omit a zero side. Only reconstruct missing historical
 * totals when a real diff is available, never from replacement arguments. */
export function receiptCounts(receipt: FileReceipt): { added: number; removed: number } | undefined {
  const count = (value: unknown) => typeof value === "number" && Number.isSafeInteger(value) && value >= 0 ? value : undefined;
  const added = count(receipt.added), removed = count(receipt.removed);
  if (added !== undefined || removed !== undefined) return { added: added ?? 0, removed: removed ?? 0 };
  const text = receiptDiff(receipt);
  if (!text) return undefined;
  // A plain, unnumbered excerpt may only be a preview from an old session.
  // The numbered display form and actual patch hunks are identifiable.
  const totals = { added: 0, removed: 0 };
  for (const line of parseDisplayDiff(text)) {
    if (line.kind === "add") totals.added++;
    else if (line.kind === "del") totals.removed++;
  }
  return totals.added || totals.removed ? totals : undefined;
}

/** A new file is all additions: its own lines, numbered, as the confirmation card shows one. */
export const NEW_FILE_LINES = 2000;
export function newFileLines(content: string, cap = NEW_FILE_LINES): DiffLine[] {
  if (!content) return [];
  const all = content.replace(/\n$/, "").split("\n");
  const lines: DiffLine[] = all.slice(0, cap).map((text, index) => ({ kind: "add", no: index + 1, text }));
  if (all.length > cap) lines.push({ kind: "gap", text: "", skipped: all.length - cap, omitted: true });
  return lines;
}
