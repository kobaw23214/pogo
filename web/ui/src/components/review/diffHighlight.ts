import type { DiffLine } from "@/agent/displayDiff";
import { detectLanguage, tokenize, type Language, type Token } from "../highlight";

export type TextRange = readonly [start: number, end: number];
export interface DiffToken extends Token { changed?: boolean }

const MAX_LINE = 4096;

export function fileLanguage(path = ""): Language {
  const name = path.slice(path.lastIndexOf("/") + 1);
  return detectLanguage(name.slice(name.lastIndexOf(".") + 1));
}

// Emphasize the interval between a shared prefix and suffix. Work in code points
// so a replacement between two emoji never marks half a UTF-16 surrogate pair.
export function replacement(oldText: string, newText: string): { old: TextRange; next: TextRange } | null {
  if (!oldText || !newText || oldText === newText || Math.max(oldText.length, newText.length) > MAX_LINE) return null;
  const left = Array.from(oldText), right = Array.from(newText);
  const shortest = Math.min(left.length, right.length);
  let prefix = 0, suffix = 0;
  while (prefix < shortest && left[prefix] === right[prefix]) prefix++;
  while (suffix < shortest - prefix && left[left.length - suffix - 1] === right[right.length - suffix - 1]) suffix++;
  const sharedStart = left.slice(0, prefix).join("");
  const sharedEnd = left.slice(left.length - suffix).join("");
  if ((sharedStart + sharedEnd).trim().length < 2 || (prefix + suffix) / Math.max(left.length, right.length) < 0.25) return null;
  return {
    old: [sharedStart.length, oldText.length - sharedEnd.length],
    next: [sharedStart.length, newText.length - sharedEnd.length],
  };
}

export function changedRanges(lines: DiffLine[]): Map<number, TextRange> {
  const ranges = new Map<number, TextRange>();
  for (let i = 0; i < lines.length;) {
    if (lines[i].kind !== "del") { i++; continue; }
    const oldStart = i;
    while (i < lines.length && lines[i].kind === "del") i++;
    const newStart = i;
    while (i < lines.length && lines[i].kind === "add") i++;
    const pairs = Math.min(newStart - oldStart, i - newStart);
    for (let k = 0; k < pairs; k++) {
      const match = replacement(lines[oldStart + k].text, lines[newStart + k].text);
      if (!match) continue;
      ranges.set(oldStart + k, match.old);
      ranges.set(newStart + k, match.next);
    }
  }
  return ranges;
}

export function diffTokens(text: string, language: Language, range?: TextRange): DiffToken[] {
  if (text.length > MAX_LINE) return [{ kind: "plain", text }];
  const tokens = tokenize(text, language);
  if (!range || range[0] === range[1]) return tokens;
  let offset = 0;
  const result: DiffToken[] = [];
  for (const token of tokens) {
    const start = offset;
    offset += token.text.length;
    const from = Math.max(start, range[0]), to = Math.min(offset, range[1]);
    if (from >= to) { result.push(token); continue; }
    if (start < from) result.push({ kind: token.kind, text: text.slice(start, from) });
    result.push({ kind: token.kind, changed: true, text: text.slice(from, to) });
    if (to < offset) result.push({ kind: token.kind, text: text.slice(to, offset) });
  }
  return result;
}
