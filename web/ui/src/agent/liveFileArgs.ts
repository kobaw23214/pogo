import { reactive } from "vue";
import type { IncomingArgs } from "@/api/types";
import { incomingPath, unescapeForDisplay } from "./argsPreview";
import { replacementLines } from "./editPreview";

/**
 * The calls whose lines are still typing in (LiveFileBody adds and removes
 * them). Folded work shows only what is going on; a write that has finished
 * on the server but not yet on screen is still going on there, so it stays
 * in view until its lines catch up (activityItemNeedsAttention).
 */
export const typingFileCalls = reactive(new Set<string>());

// A write or an edit whose arguments are still arriving, read for drawing:
// the file's text as far as it has come, or each replacement's old and new
// text. The arguments are unfinished JSON, and the page keeps only their head
// and tail (useAgentStream's maxIncomingHead/Tail), so this reads leniently
// and never parses: a string runs until its closing quote or the end of what
// is there, and a tail that starts part way into the text says so.

export type LiveFileTool = "write" | "edit";

export function isLiveFileTool(name: string | undefined): name is LiveFileTool {
  return name === "write" || name === "edit";
}

export interface LiveEdit {
  old: string;
  oldDone: boolean;
  next: string;
  nextDone: boolean;
}

export interface LiveFile {
  path: string | null;
  /** write: the text so far — its end, when the arguments outgrew what is kept. */
  content: string;
  /** write: the text above starts part way into the file. */
  clipped: boolean;
  /** write: the text's closing quote has arrived. */
  done: boolean;
  /** edit: the replacements, in order. */
  edits: LiveEdit[];
}

export interface LiveRow {
  kind: "add" | "del" | "ctx" | "meta";
  text: string;
  /** Who the row is from one frame to the next (a typed line's number), so a sliding window moves rows instead of redrawing each. */
  key?: string | number;
  /** A run of unchanged lines folded into this row: how many (the page says it in its own language). */
  skip?: number;
}

/** The server's row for a run of unchanged lines (diff.Display): "    … 12 unchanged line(s)". */
const SKIP_ROW = /^(\s*)… (\d+) unchanged line\(s\)$/;

/** How many unchanged lines a server-rendered row stands for, and the indent it keeps; undefined for any other row. */
export function skippedLines(text: string): { n: number; indent: string } | undefined {
  const match = SKIP_ROW.exec(text);
  return match ? { n: Number(match[2]), indent: match[1] } : undefined;
}

/** Rows of a diff the server rendered (diff.Display's format), coloured by their sign as DiffView colours them. */
export function diffRows(text: string): LiveRow[] {
  if (!text) return [];
  return text.replace(/\n$/, "").split("\n").map((line, i) => {
    const skipped = skippedLines(line);
    if (skipped) return { kind: "meta", text: skipped.indent, key: `s${i}`, skip: skipped.n };
    const sign = line.trimStart()[0];
    // Keyed by sign and line number: as newer rows push older ones out, the rows move rather than each being redrawn.
    const numbered = /^([+-]?)\s*(\d+)\s/.exec(line);
    return { kind: sign === "+" ? "add" : sign === "-" ? "del" : "ctx", text: line, key: numbered ? `${numbered[1] || "="}${numbered[2]}` : `r${i}` };
  });
}

/** A JSON string from just past its opening quote: as far as it goes, and whether it closed. */
function readString(raw: string, start: number): { text: string; done: boolean; end: number } {
  for (let i = start; i < raw.length; i++) {
    if (raw[i] === "\\") {
      i++;
      continue;
    }
    if (raw[i] === '"') return { text: unescapeForDisplay(raw.slice(start, i)), done: true, end: i + 1 };
  }
  return { text: unescapeForDisplay(raw.slice(start)), done: false, end: raw.length };
}

/** The text fields a write or an edit carries, in the order they come. A value's own quotes are escaped, so a key never matches inside one. */
function fields(raw: string): { key: string; text: string; done: boolean }[] {
  const out: { key: string; text: string; done: boolean }[] = [];
  const key = /"(content|oldText|newText)"\s*:\s*"/g;
  for (;;) {
    const match = key.exec(raw);
    if (!match) break;
    const value = readString(raw, match.index + match[0].length);
    out.push({ key: match[1], text: value.text, done: value.done });
    if (!value.done) break;
    key.lastIndex = value.end;
  }
  return out;
}

function pairEdits(list: { key: string; text: string; done: boolean }[]): LiveEdit[] {
  const edits: LiveEdit[] = [];
  for (const field of list) {
    const last = edits[edits.length - 1];
    if (field.key === "oldText") edits.push({ old: field.text, oldDone: field.done, next: "", nextDone: false });
    else if (field.key === "newText") {
      // newText belongs to the replacement whose oldText came first; one that
      // comes on its own (the order flipped, or its oldText was let go) still shows.
      if (last && !last.nextDone && !last.next) {
        last.next = field.text;
        last.nextDone = field.done;
      } else edits.push({ old: "", oldDone: true, next: field.text, nextDone: field.done });
    }
  }
  return edits;
}

function fromRaw(name: string, raw: string, path: string | null, clipped: boolean): LiveFile {
  const list = fields(raw);
  if (name === "write") {
    const content = list.find(field => field.key === "content");
    if (content) return { path, content: content.text, clipped: false, done: content.done, edits: [] };
    // The tail started inside the text: it runs to the first closing quote.
    if (clipped) {
      const value = readString(raw, 0);
      return { path, content: value.text, clipped: true, done: value.done, edits: [] };
    }
    return { path, content: "", clipped: false, done: false, edits: [] };
  }
  const edits = pairEdits(list);
  // A long replacement outgrows the tail inside its new text, as a long write
  // does inside its content: the tail runs on as that text.
  if (!edits.length && clipped) {
    const value = readString(raw, 0);
    return { path, content: "", clipped: true, done: false, edits: [{ old: "", oldDone: true, next: value.text, nextDone: value.done }] };
  }
  return { path, content: "", clipped, done: false, edits };
}

/** What the page has of an incoming write or edit. */
export function liveFileFromIncoming(incoming: Pick<IncomingArgs, "name" | "head" | "tail" | "bytes">): LiveFile {
  const tail = incoming.tail ?? "";
  const path = incomingPath(incoming);
  // Until the arguments outgrow the tail, the tail is all of them.
  if (tail.length >= incoming.bytes || (incoming.head && tail.startsWith(incoming.head))) {
    return fromRaw(incoming.name, tail, path, false);
  }
  return fromRaw(incoming.name, tail, path, true);
}

/** The same, from the complete arguments a started call carries. */
export function liveFileFromArgs(name: string, args: unknown): LiveFile | null {
  if (!args || typeof args !== "object") return null;
  const value = args as Record<string, unknown>;
  const path = typeof value.path === "string" ? value.path : typeof value.file_path === "string" ? value.file_path : null;
  if (name === "write") {
    return typeof value.content === "string" ? { path, content: value.content, clipped: false, done: true, edits: [] } : null;
  }
  const list = Array.isArray(value.edits) ? value.edits : [value];
  const edits: LiveEdit[] = [];
  for (const item of list) {
    if (!item || typeof item !== "object") continue;
    const edit = item as Record<string, unknown>;
    if (typeof edit.oldText !== "string" && typeof edit.newText !== "string") continue;
    edits.push({ old: String(edit.oldText ?? ""), oldDone: true, next: String(edit.newText ?? ""), nextDone: true });
  }
  return edits.length ? { path, content: "", clipped: false, done: true, edits } : null;
}

/** How many characters type in: a write's text, every replacement's new text. */
export function typedLength(file: LiveFile, name: LiveFileTool): number {
  return name === "write" ? file.content.length : file.edits.reduce((sum, edit) => sum + edit.next.length, 0);
}

function countNewlines(text: string): number {
  let n = 0;
  for (let i = text.indexOf("\n"); i !== -1; i = text.indexOf("\n", i + 1)) n++;
  return n;
}

/**
 * A write's rows, as the finished card draws an added line ("+12 text", the
 * number as wide as the widest): the last `maxRows` of them. `newlines` is
 * how many line breaks the whole file has up to the end of `content` — the
 * numbers' anchor when `content` starts part way in; without it a clipped
 * text has no numbers. A clipped first line is half a line and is left out;
 * so is the empty line after a final break, where nothing is typed yet.
 */
export function writeRows(content: string, options: { clipped: boolean; newlines?: number; maxRows: number }): { rows: LiveRow[]; earlier: number } {
  // Nothing typed yet is no line yet, not an empty one.
  if (!content) return { rows: [], earlier: 0 };
  const lines = content.split("\n");
  const total = options.newlines ?? (options.clipped ? undefined : countNewlines(content));
  // The number of lines[k], counted from the end, where the anchor is.
  const numberOf = (k: number) => (total === undefined ? undefined : total + 1 - (lines.length - 1 - k));
  let from = options.clipped && lines.length > 1 ? 1 : 0;
  let to = lines.length;
  if (to - from > 1 && lines[to - 1] === "") to--;
  if (to - from > options.maxRows) from = to - options.maxRows;
  const width = String(numberOf(to - 1) ?? 0).length;
  const rows: LiveRow[] = [];
  for (let k = from; k < to; k++) {
    const n = numberOf(k);
    // Keyed by line: as the window slides, the rows move rather than each being redrawn with its neighbour's text.
    rows.push({ kind: "add", text: n === undefined ? `+ ${lines[k]}` : `+${String(n).padStart(width)} ${lines[k]}`, key: n ?? `k${k}` });
  }
  const first = numberOf(from);
  return { rows, earlier: first !== undefined ? Math.max(0, first - 1) : 0 };
}

/** Keep a single alignment for both the preview and its counters. Count
 * before clipping so earlier replacements remain in the running totals. */
export function editRows(edits: LiveEdit[], typed: number, maxRows: number) {
  const rows: LiveRow[] = [];
  let added = 0, removed = 0;
  let left = typed;
  for (const [index, edit] of edits.entries()) {
    if (!edit.oldDone) break;
    if (index > 0) rows.push({ kind: "meta", text: "⋯" });
    const visible = edit.next.slice(0, Math.max(0, left));
    left -= visible.length;
    for (const { sign, text } of replacementLines(edit.old, visible)) {
      if (sign === "+") added++;
      if (sign === "-") removed++;
      rows.push({ kind: sign === "+" ? "add" : sign === "-" ? "del" : "ctx", text: `${sign} ${text}` });
    }
    if (visible.length < edit.next.length || !edit.nextDone) break;
  }
  const earlier = Math.max(0, rows.length - maxRows);
  return { rows: earlier ? rows.slice(earlier) : rows, earlier, added, removed };
}

/** The live +N −M of a write or edit, from what is shown. */
export function liveChange(file: LiveFile, name: LiveFileTool, newlines?: number): { added: number; removed: number } {
  if (name === "write") {
    const lines = newlines !== undefined ? newlines + (file.content.endsWith("\n") || !file.content ? 0 : 1) : file.content ? countNewlines(file.content) + (file.content.endsWith("\n") ? 0 : 1) : 0;
    return { added: lines, removed: 0 };
  }
  const { added, removed } = editRows(file.edits, typedLength(file, name), 0);
  return { added, removed };
}
