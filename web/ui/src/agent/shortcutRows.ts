import type { ShortcutFolder, ShortcutSnapshot } from "@/api/shortcuts";
import type { MessageInputPart } from "@/api/types";
import MarkdownIt from "markdown-it";
import { installMarkdownMath } from "@/components/markdownMath";
import { shortcutFolderChildren, shortcutFolderPath, shortcutParent } from "./shortcutFolderTree";
import { inputPartsText } from "./shortcutStructure";
import { shortcutSearchSegments, shortcutTextMatches, type SearchSegment } from "@/components/shortcutPresentation";

/**
 * The rows of the shortcuts panel (ui-details 47), worked out without a DOM:
 * one tree where folders open in place, or, while searching, every match in
 * every folder laid flat with the folder it is in. The panel draws these and
 * the arrow keys walk them in this order.
 */

/** A piece of the second line: words, a match in them, or the name of something the shortcut holds. */
export interface ShortcutPreviewPiece { text: string; match?: boolean; ref?: boolean; math?: boolean }

interface RowBase {
  /** "f:" + folder id or "s:" + shortcut id: unique within a panel. */
  key: string;
  /** 1 at the root, one more a folder down (aria-level). While searching every row is 1. */
  level: number;
  /** Position among the rows that share its parent (aria-setsize, aria-posinset). */
  setsize: number;
  posinset: number;
  /** The folders it is in, root first. */
  path: ShortcutFolder[];
}
export interface ShortcutFolderRow extends RowBase { kind: "folder"; folder: ShortcutFolder; count: number; open: boolean; segments: SearchSegment[] }
export interface ShortcutItemRow extends RowBase { kind: "item"; item: ShortcutSnapshot; titleSegments: SearchSegment[]; preview: ShortcutPreviewPiece[] }
export type ShortcutRow = ShortcutFolderRow | ShortcutItemRow;

export const folderRowKey = (id: string) => `f:${id}`;
export const itemRowKey = (id: string) => `s:${id}`;

const collapse = (value: string) => value.replace(/\s+/gu, " ").trim();
const PREVIEW_CHARS = 200;
const PROSE = new Set(["", "text", "markdown"]);
const previewMarkdown = new MarkdownIt({ html: false, linkify: true, breaks: true });
// Parse the same tokens as an answer. Rendering is left to the panel, so this
// never loads KaTeX and Markdown inside code spans cannot become a formula.
installMarkdownMath(previewMarkdown);
type PreviewToken = ReturnType<typeof previewMarkdown.parse>[number];

function prosePieces(source: string): ShortcutPreviewPiece[] {
  const pieces: ShortcutPreviewPiece[] = [];
  function text(value: string) {
    const last = pieces[pieces.length - 1];
    if (last && !last.math) last.text += value;
    else pieces.push({ text: value });
  }
  function visit(tokens: PreviewToken[]) {
    for (const token of tokens) {
      if (token.type === "math_inline" || token.type === "math_block") pieces.push({ text: token.content, math: true });
      else if (token.children) visit(token.children);
      else if (["text", "code_inline", "code_block", "fence"].includes(token.type)) text(token.content);
      else if (token.type === "softbreak" || token.type === "hardbreak") text(" ");
      if (token.block && token.nesting !== 1) text(" ");
    }
  }
  visit(previewMarkdown.parse(source, {}));
  return pieces.map(piece => piece.math ? piece : { text: collapse(piece.text) }).filter(piece => piece.text.trim());
}

/** Slice source characters, never KaTeX HTML or its much longer accessible text. */
function previewSlice(pieces: ShortcutPreviewPiece[], start = 0, length = PREVIEW_CHARS): ShortcutPreviewPiece[] {
  const result: ShortcutPreviewPiece[] = [];
  let offset = 0;
  for (const piece of pieces) {
    const chars = [...piece.text];
    const from = Math.max(0, start - offset), to = Math.min(chars.length, start + length - offset);
    if (from < to) result.push({ ...piece, text: chars.slice(from, to).join("") });
    offset += chars.length;
    if (offset >= start + length) break;
  }
  return result;
}

function searchPreviewPieces(source: string, language: string, query: string): ShortcutPreviewPiece[] {
  const parsed = PROSE.has(language) ? prosePieces(source) : [{ text: collapse(source) }];
  const pieces = parsed.flatMap((piece, index) => index ? [{ text: " " }, piece] : [piece]);
  const text = pieces.map(piece => piece.text).join("");
  const segments = shortcutSearchSegments(text, query);
  let hitStart = 0, hitLength = 0;
  for (const segment of segments) {
    if (segment.match) { hitLength = [...segment.text].length; break; }
    hitStart += [...segment.text].length;
  }
  const size = [...text].length, length = Math.max(PREVIEW_CHARS, hitLength);
  const start = size <= length || !hitLength ? 0 : Math.max(0, hitStart - 12);
  const excerpt = previewSlice(pieces, start, length);
  if (start > 0) excerpt.unshift({ text: "…" });
  if (start + length < size) excerpt.push({ text: "…" });
  return excerpt.flatMap(piece => piece.math || piece.ref ? [piece] : shortcutSearchSegments(piece.text, query).map(segment => segment.match ? { text: segment.text, match: true } : { text: segment.text }));
}

/**
 * A summary is one line tall, with no room for a built-up fraction or a
 * stretched bracket: there \frac{a}{b} is written on the line, a/b (an operand
 * with an operator in it in parentheses), and \left( \right) are plain
 * brackets. 查看 shows the formula as written.
 */
export function oneLineTex(tex: string): string {
  const group = (at: number): [string, number] | null => {
    if (tex[at] !== "{") return null;
    let depth = 0;
    for (let i = at; i < tex.length; i++) {
      if (tex[i] === "\\") { i++; continue; }
      if (tex[i] === "{") depth++;
      else if (tex[i] === "}" && --depth === 0) return [tex.slice(at + 1, i), i + 1];
    }
    return null;
  };
  const operand = (value: string) => { const flat = oneLineTex(value).trim(); return /[+\-=,\s]|\\(?:cdot|times|pm|mp|div)(?![A-Za-z])/.test(flat) ? `(${flat})` : `{${flat}}`; };
  let out = "";
  for (let i = 0; i < tex.length;) {
    const name = /^\\[dt]?frac(?![A-Za-z])\s*/.exec(tex.slice(i));
    const top = name && group(i + name[0].length);
    const bottom = top && group(top[1]);
    if (!name || !top || !bottom) { out += tex[i] === "\\" ? tex.slice(i, i + 2) : tex[i]; i += tex[i] === "\\" ? 2 : 1; continue; }
    out += `${operand(top[0])}/${operand(bottom[0])}`;
    i = bottom[1];
  }
  return out.replace(/\\(?:left|right)\s*\.|\\(?:left|right|middle|[bB]igg?[lr]?)(?![A-Za-z])\s*/g, "");
}

/** What a reference inside a shortcut is called on the second line. */
function partName(part: MessageInputPart): string {
  if (part.type === "shortcut") return part.title;
  if (part.type === "text") return part.text;
  if (part.type === "file") return part.path.split("/").pop() || part.path;
  if (part.type === "office") return part.office.title || part.office.path.split("/").pop() || "";
  return inputPartsText([part]);
}

/**
 * The second line of a shortcut row: the content's first words. Prose loses
 * its Markdown marks and a first line that only repeats the title; code is
 * shown as written. Structured content names what it holds (child cards,
 * files, skills) as such, so the row can show them in the accent colour.
 */
export function shortcutPreviewPieces(item: ShortcutSnapshot): ShortcutPreviewPiece[] {
  const prose = PROSE.has(item.language || "");
  if (item.parts?.length) {
    const pieces: ShortcutPreviewPiece[] = [];
    for (const part of item.parts) {
      if (part.type === "text" && prose) { pieces.push(...prosePieces(part.text)); continue; }
      const text = collapse(partName(part));
      if (!text) continue;
      pieces.push(part.type === "text" ? { text } : { text, ref: true });
    }
    return previewSlice(pieces);
  }
  const lines = item.content.split(/\r?\n/u);
  const first = lines.findIndex(line => line.trim());
  const firstText = first < 0 ? "" : collapse(lines[first].replace(/^\s*(?:#{1,6}\s+|[-*+]\s+|\d+[.)]\s+|>\s?)/u, ""));
  if (prose && first >= 0 && firstText === collapse(item.title) && lines.slice(first + 1).some(line => line.trim())) lines.splice(first, 1);
  const text = collapse(lines.join(" "));
  // A home page card is often only its prompt: a second line saying the title again says nothing.
  if (!text || text === collapse(item.title)) return [];
  const pieces = prose ? prosePieces(lines.join("\n")) : [{ text }];
  if (prose && pieces.every(piece => !piece.math) && collapse(pieces.map(piece => piece.text).join(" ")) === collapse(item.title)) return [];
  return previewSlice(pieces);
}

/** The text a search looks at in a shortcut: its title and every word it holds. */
export function shortcutSearchText(item: ShortcutSnapshot): string {
  return `${item.title}\n${item.parts?.length ? inputPartsText(item.parts) : item.content}`;
}

const plain = (text: string): SearchSegment[] => [{ text, match: false }];

/** The tree as it is open: folders first, then the shortcuts, each in the order they are kept. */
export function shortcutTreeRows(folders: readonly ShortcutFolder[], items: readonly ShortcutSnapshot[], expanded: ReadonlySet<string>): ShortcutRow[] {
  const rows: ShortcutRow[] = [];
  const seen = new Set<string>();
  const known = new Set(folders.map(folder => folder.id));
  // A shortcut whose folder is not in the view (the view checks this, so only
  // defensively) is shown at the root rather than lost.
  const childItems = (parent: string) => items.filter(item => {
    const at = shortcutParent(item);
    return at === parent || (!parent && !!at && !known.has(at));
  });
  const walk = (parent: string, level: number, path: ShortcutFolder[]) => {
    if (level > 17) return;
    const subfolders = shortcutFolderChildren(folders, parent).filter(folder => !seen.has(folder.id));
    const leaves = childItems(parent);
    const setsize = subfolders.length + leaves.length;
    let posinset = 0;
    for (const folder of subfolders) {
      seen.add(folder.id);
      const open = expanded.has(folder.id);
      const count = shortcutFolderChildren(folders, folder.id).length + items.filter(item => shortcutParent(item) === folder.id).length;
      rows.push({ kind: "folder", key: folderRowKey(folder.id), level, setsize, posinset: ++posinset, path, folder, count, open, segments: plain(folder.name) });
      if (open) walk(folder.id, level + 1, [...path, folder]);
    }
    for (const item of leaves) rows.push({ kind: "item", key: itemRowKey(item.id), level, setsize, posinset: ++posinset, path, item, titleSegments: plain(item.title), preview: shortcutPreviewPieces(item) });
  };
  walk("", 1, []);
  return rows;
}

/** Every folder and shortcut that matches, in every folder, flat. */
export function shortcutSearchRows(folders: readonly ShortcutFolder[], items: readonly ShortcutSnapshot[], query: string): ShortcutRow[] {
  const matchedFolders = folders.filter(folder => shortcutTextMatches(folder.name, query));
  const matchedItems = items.filter(item => shortcutTextMatches(shortcutSearchText(item), query));
  const setsize = matchedFolders.length + matchedItems.length;
  let posinset = 0;
  const rows: ShortcutRow[] = [];
  for (const folder of matchedFolders) {
    const count = shortcutFolderChildren(folders, folder.id).length + items.filter(item => shortcutParent(item) === folder.id).length;
    rows.push({ kind: "folder", key: folderRowKey(folder.id), level: 1, setsize, posinset: ++posinset, path: shortcutFolderPath(folders, shortcutParent(folder)), folder, count, open: false, segments: shortcutSearchSegments(folder.name, query) });
  }
  for (const item of matchedItems) {
    const body = item.parts?.length ? inputPartsText(item.parts) : item.content;
    const preview = searchPreviewPieces(body, item.language || "", query);
    rows.push({ kind: "item", key: itemRowKey(item.id), level: 1, setsize, posinset: ++posinset, path: shortcutFolderPath(folders, shortcutParent(item)), item, titleSegments: shortcutSearchSegments(item.title, query), preview });
  }
  return rows;
}

/** The row a key press moves to: the next or previous row, the first or the last. */
export function shortcutRowAfter(rows: readonly ShortcutRow[], key: string, move: "next" | "prev" | "first" | "last"): string {
  if (!rows.length) return "";
  if (move === "first") return rows[0].key;
  if (move === "last") return rows[rows.length - 1].key;
  const at = rows.findIndex(row => row.key === key);
  if (at < 0) return rows[0].key;
  const next = Math.min(rows.length - 1, Math.max(0, at + (move === "next" ? 1 : -1)));
  return rows[next].key;
}

/** The folder row a row sits in, for ← on a row that is not an open folder. "" at the root. */
export function shortcutRowParentKey(row: ShortcutRow): string {
  const parent = row.path[row.path.length - 1];
  return parent ? folderRowKey(parent.id) : "";
}
