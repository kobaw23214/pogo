import type { InjectionKey } from "vue";
import type { Exchange } from "./exchanges";
import { newFileLines, parseDisplayDiff, parseUnifiedPatch, receiptCounts, type DiffLine } from "./displayDiff";
import { workspaceFilePath } from "./officeFiles";
import { isEditDetails, isWriteDetails, type TimelineCall } from "./timeline";
import type { EditDetails, WriteDetails } from "@/api/types";

/**
 * What a turn left behind in the workspace (ui-details 18): the files it
 * wrote and the files it changed, for the card at the end of its answer.
 *
 * Read off the settled write and edit results of the exchange — a call that
 * failed, or is still running, changed nothing yet. The facts are the ones
 * the tools recorded (created or not, lines added and removed); nothing is
 * read from the answer's prose.
 */
export interface ResultFile {
  /** As the tool was given it, which is what opening it in the panel expects. */
  path: string;
  name: string;
  /** added: some write created it this turn; modified: it was there before. */
  status: "added" | "modified";
  /** Totals across the tool calls in this turn, not a net snapshot diff. */
  added: number;
  removed: number;
  /** False if any contributing result omitted the counts. */
  statsKnown: boolean;
  /** A page that opens in the preview rather than as text. */
  page: boolean;
}

const baseName = (path: string) => path.split(/[\\/]/).filter(Boolean).pop() || path;

/** A patch that changes something has a hunk; one written for identical text is its two header lines and nothing else. */
const hasHunk = (patch?: string) => !!patch && /^@@/m.test(patch);

/**
 * Whether a write or an edit left its file different: it ran, it did not
 * fail, and what the tool recorded is a change. The tool records a change's
 * size, and its diff, only when there was one (zero counts are left out of
 * the record): a file written again with what it already said changed
 * nothing. A settled result with no record at all — an older transcript — is
 * taken at its word.
 */
export function writeChangedFile(call: Pick<TimelineCall, "name" | "result" | "running">): boolean {
  if (call.name !== "write" && call.name !== "edit") return false;
  const result = call.result;
  if (!result || result.is_error || call.running) return false;
  const details = result.details;
  if (isWriteDetails(details)) {
    return details.created || (details.added ?? 0) + (details.removed ?? 0) > 0 || !!details.diff || hasHunk(details.patch) || !!(details as { too_big?: boolean }).too_big;
  }
  if (isEditDetails(details)) return details.added + details.removed > 0 || !!details.diff || hasHunk(details.patch);
  return true;
}

function* fileReceipts(exchange: Exchange) {
  for (const turn of exchange.turns) {
    for (const call of turn.calls) {
      if (!writeChangedFile(call)) continue;
      const details = call.result?.details;
      if (!(isWriteDetails(details) || isEditDetails(details))) continue;
      const args = call.args as { path?: unknown; content?: unknown } | null;
      const path = typeof args?.path === "string" && args.path.trim() ? args.path : details.path;
      if (path) yield { details, path, key: workspaceFilePath(details.path || path), content: args?.content };
    }
  }
}

function turnFileCounts(details: WriteDetails | EditDetails, content: unknown) {
  const counts = receiptCounts(details);
  if (counts) return counts;
  if (!isWriteDetails(details) || !details.created || details.added !== undefined || details.removed !== undefined) return null;
  if (details.bytes === 0) return { added: 0, removed: 0 };
  if (typeof content !== "string" || new TextEncoder().encode(content).length !== details.bytes) return null;
  return { added: content.split("\n").length - Number(content.endsWith("\n")), removed: 0 };
}

export function turnResultFiles(exchange: Exchange): ResultFile[] {
  const byPath = new Map<string, ResultFile>();
  for (const { details, path, key, content } of fileReceipts(exchange)) {
    const entry = byPath.get(key) ?? { path, name: baseName(path), status: "modified", added: 0, removed: 0, statsKnown: true, page: /\.html?$/i.test(path) };
    if (isWriteDetails(details) && details.created) entry.status = "added";
    const counts = turnFileCounts(details, content);
    if (counts) {
      entry.added += counts.added;
      entry.removed += counts.removed;
    } else {
      entry.statsKnown = false;
    }
    byPath.set(key, entry);
  }
  return [...byPath.values()];
}

/** How the card lays a turn's files out (board 18). */
export interface ResultLayout {
  /** New pages, each its own card with a preview. */
  pages: ResultFile[];
  /** "one": a single card; "list": a list card; "changes": one line for changed files; "none". */
  kind: "one" | "list" | "changes" | "none";
  files: ResultFile[];
}

export function resultLayout(files: readonly ResultFile[]): ResultLayout {
  const pages = files.filter(file => file.page && file.status === "added");
  const rest = files.filter(file => !(file.page && file.status === "added"));
  if (!rest.length) return { pages, kind: "none", files: [] };
  if (rest.every(file => file.status === "modified")) return { pages, kind: "changes", files: rest };
  return { pages, kind: rest.length === 1 ? "one" : "list", files: rest };
}

/**
 * Undo this turn's changes to the workspace: the files the card lists go back
 * to how they were before the turn's message — those, and nothing else — and
 * the conversation stays. It asks first (the number of files is what it asks
 * about) and resolves true once the files are back. The conversation view
 * provides it; where it is not provided (a shared page, a transcript in a side
 * panel) the card offers no undo.
 *
 * The files and only them (a "turn" rewind, web/turn_undo.go): a
 * conversation's checkpoints cover its whole workspace, so restoring all of it
 * would take back what other conversations wrote since.
 */
export const rewindTurnFilesKey: InjectionKey<(userMessageId: string, paths: string[], options: { sessionId: string; singleFile?: boolean }) => Promise<boolean>> = Symbol("rewindTurnFiles");

/**
 * Put back the changes an undo took (walkthrough 19): the files as they were
 * just before it. Offered once, on the latest undo, until the next turn
 * starts; resolves true once the files are back. Provided with the undo.
 */
export const redoTurnFilesKey: InjectionKey<(userMessageId: string, sessionId: string) => Promise<boolean>> = Symbol("redoTurnFiles");

/** Only use what that tool call actually recorded. A later workspace read
 * would silently substitute a different version into the historical review. */
export function legacyChangeLines(exchange: Exchange, path: string): DiffLine[][] {
  const chunks: DiffLine[][] = [];
  const receipts = [...fileReceipts(exchange)];
  const key = receipts.find(receipt => receipt.path === path)?.key ?? workspaceFilePath(path);
  for (const { key: fileKey, details, content } of receipts) {
    if (fileKey !== key) continue;
    const lines = details.patch ? parseUnifiedPatch(details.patch) : details.diff ? parseDisplayDiff(details.diff)
      : isWriteDetails(details) && details.created && typeof content === "string" ? newFileLines(content) : [];
    if (lines.length) chunks.push(lines);
  }
  return chunks;
}

// What kind of file it is, for the line under its name: a language or format
// by its own name, everything else by what it is to a reader.
const NAMED: Record<string, string> = {
  md: "Markdown", markdown: "Markdown", py: "Python", go: "Go", ts: "TypeScript", tsx: "TypeScript", js: "JavaScript", jsx: "JavaScript",
  mjs: "JavaScript", cjs: "JavaScript", vue: "Vue", json: "JSON", yaml: "YAML", yml: "YAML", toml: "TOML", csv: "CSV", css: "CSS",
  scss: "SCSS", sh: "Shell", bash: "Shell", zsh: "Shell", sql: "SQL", rs: "Rust", java: "Java", kt: "Kotlin", swift: "Swift",
  c: "C", h: "C", cpp: "C++", cc: "C++", hpp: "C++", rb: "Ruby", php: "PHP", pdf: "PDF", xml: "XML",
};
const BY_NAME: Record<string, string> = { makefile: "Makefile", dockerfile: "Dockerfile" };
const GENERIC: Record<string, string> = {
  html: "page", htm: "page", txt: "text", log: "text", png: "image", jpg: "image", jpeg: "image", gif: "image", webp: "image",
  svg: "image", doc: "document", docx: "document", xls: "sheet", xlsx: "sheet", ppt: "slides", pptx: "slides",
};

export function fileKindLabel(name: string, translate: (key: string) => string): string {
  const lower = name.toLowerCase();
  if (BY_NAME[lower]) return BY_NAME[lower];
  const extension = lower.includes(".") ? lower.slice(lower.lastIndexOf(".") + 1) : "";
  if (NAMED[extension]) return NAMED[extension];
  if (GENERIC[extension]) return translate(`turnResults.kind.${GENERIC[extension]}`);
  return extension && extension.length <= 5 ? extension.toUpperCase() : translate("turnResults.kind.file");
}
