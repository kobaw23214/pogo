// What the file panel's rows show (ui-details 41): which entries are listed,
// how many at a time, which ones the Agent touched in this conversation, and
// how big a file is in words.
import type { FileEntry } from "@/api/types";
import type { TimelineItem } from "./timeline";
import { collectChanges, collectIncomingWrites } from "./changes";

/** A name that starts with a dot: kept out of the list until asked for. */
export const isHidden = (name: string) => name.startsWith(".");

/** The entries a folder lists, and how many it keeps back. */
export function listedEntries(entries: readonly FileEntry[], showHidden: boolean): { shown: FileEntry[]; hidden: number; hiddenFolders: number } {
  if (showHidden) return { shown: [...entries], hidden: 0, hiddenFolders: 0 };
  const shown: FileEntry[] = [];
  let hidden = 0, hiddenFolders = 0;
  for (const entry of entries) {
    if (!entry.hidden && !isHidden(entry.name)) shown.push(entry);
    else { hidden++; if (entry.dir) hiddenFolders++; }
  }
  return { shown, hidden, hiddenFolders };
}

/** A big folder lists this many at a time. */
export const PAGE = 100;

/**
 * How many a folder's row says it holds: only an open folder that holds more
 * than one page lists says so (in place of its time — board 41 writes
 * "314 项" on a folder of 314); for any other the answer is 0, and the row
 * keeps its time.
 */
export function bigFolderCount(open: boolean, listed: number | undefined, page = PAGE): number {
  return open && listed !== undefined && listed > page ? listed : 0;
}

/** What the Agent did to a file in this conversation. */
export type FileMark = "new" | "changed" | "writing";

/** Removes "./" and a trailing slash, so the tree and the tools name a file the same way. */
export function normalPath(path: string): string {
  return path.replace(/^(\.\/)+/, "").replace(/\/+$/, "");
}

/**
 * A path a tool reported, in the tree's terms. The tools name a file from the
 * conversation's own folder ("report.md"); the tree names it from the
 * server's root ("agents/ag_1/report.md"). An absolute path says nothing the
 * tree can place, so it is left out.
 */
export function treePath(toolPath: string, workspace = ""): string {
  const p = normalPath(toolPath), ws = normalPath(workspace);
  if (!p || p.startsWith("/") || p === "." ) return "";
  if (!ws || p === ws || p.startsWith(ws + "/")) return p;
  return `${ws}/${p}`;
}

/**
 * The marks of this conversation's files: a file being written right now, a
 * file this conversation created, a file it changed. A file both created and
 * later edited stays "new" — it did not exist before this conversation.
 * `workspace` is the conversation's folder, where the tools' paths start.
 */
export function fileMarks(items: readonly TimelineItem[], workspace = ""): Map<string, FileMark> {
  const marks = new Map<string, FileMark>();
  for (const group of collectChanges(items as TimelineItem[])) {
    for (const file of group.files) {
      const path = treePath(file.path, workspace);
      if (!path) continue;
      if (file.status === "added" || marks.get(path) === "new") marks.set(path, "new");
      else marks.set(path, "changed");
    }
  }
  const writing = (path: string | null | undefined) => { const p = treePath(path ?? "", workspace); if (p) marks.set(p, "writing"); };
  for (const incoming of collectIncomingWrites(items as TimelineItem[])) writing(incoming.path);
  for (const item of items) {
    if (item.kind !== "turn") continue;
    for (const call of item.calls) {
      if (!call.running || (call.name !== "write" && call.name !== "edit")) continue;
      const path = (call.args as { path?: unknown } | undefined)?.path;
      if (typeof path === "string") writing(path);
    }
  }
  return marks;
}

/** A folder holds a mark when anything inside it does — collapsed folders still say "something in here changed". */
export function folderMarked(folder: string, marks: ReadonlyMap<string, FileMark>): boolean {
  const prefix = normalPath(folder) + "/";
  for (const path of marks.keys()) if (path.startsWith(prefix)) return true;
  return false;
}

/** A file's size, short: 150 B, 2 KB, 4.2 MB. One decimal below ten, none above. */
export function formatSize(bytes: number, locale?: string): string {
  if (!Number.isFinite(bytes) || bytes < 0) return "";
  const units = ["B", "KB", "MB", "GB"];
  let value = bytes, unit = 0;
  while (value >= 1024 && unit < units.length - 1) { value /= 1024; unit++; }
  const digits = unit === 0 || value >= 10 ? 0 : 1;
  const number = new Intl.NumberFormat(locale, { maximumFractionDigits: digits, minimumFractionDigits: 0 }).format(unit === 0 ? value : Math.round(value * 10 ** digits) / 10 ** digits);
  return `${number} ${units[unit]}`;
}

/** The folder a dropped or uploaded file lands in: the folder itself, or a file's folder. */
export function dropFolder(target: { path: string; dir: boolean }): string {
  if (target.dir) return normalPath(target.path);
  const path = normalPath(target.path);
  const slash = path.lastIndexOf("/");
  return slash < 0 ? "" : path.slice(0, slash);
}

/**
 * A folder name that is an internal id — an Agent's ("ag_2192ca39…") or an
 * account's ("d8be83240529275f") — and so means nothing to a person. The top
 * bar goes by the same rule for the workspace's name (board 08).
 */
export function isInternalName(name: string): boolean {
  return /^ag_[0-9a-f]{8,}$/i.test(name) || /^[0-9a-f]{12,}$/i.test(name);
}

/** A workspace path from the workspace's own folder: what a tool, or a person telling the Agent, would write. */
export function workspaceRelative(path: string, workspace = ""): string {
  const p = normalPath(path), ws = normalPath(workspace);
  if (!ws) return p;
  if (p === ws) return "";
  return p.startsWith(ws + "/") ? p.slice(ws.length + 1) : p;
}

/**
 * A workspace path shown to a person: from the workspace's own name, never
 * the server's root — and never an internal id: a workspace whose folder is
 * one is called by `rootName` ("工作区") instead.
 */
export function displayPath(path: string, workspace = "", rootName = ""): string {
  const p = normalPath(path), ws = normalPath(workspace);
  if (!ws) return p;
  const folder = ws.split("/").pop() ?? ws;
  const name = rootName && isInternalName(folder) ? rootName : folder;
  if (p === ws) return name;
  return p.startsWith(ws + "/") ? `${name}/${p.slice(ws.length + 1)}` : p;
}

/**
 * What a workspace's own folder is called in a path on an Agent's page
 * (first-use list #20 of 11-15). The Agent's folder is named after its
 * internal id — "agents / ag_18a5… / report.md" — so there it goes by the
 * Agent's name. Any other folder gets `fallback` (the preview's "工作区" for an
 * internal one, its own name otherwise).
 */
export function workspaceRootName(workspace: string, agentId = "", agentName = "", fallback = ""): string {
  const folder = normalPath(workspace).split("/").pop() ?? "";
  const name = agentName.trim();
  return name && agentId && folder === agentId ? name : fallback;
}
