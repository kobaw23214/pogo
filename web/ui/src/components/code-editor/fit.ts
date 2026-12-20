// Which editor a file read in full opens in. The code editor handles the rest
// of what the panel can read (256 KB, 5,000 lines) without trouble, but
// highlighting a minified bundle's single long line is slow, and its own line
// handling cannot keep a file whose line endings are mixed: those open in the
// plain text box, as every file did before.

/** Above this many bytes a file opens in the plain text box. */
export const CODE_EDITOR_MAX_BYTES = 128 * 1024;
/** A line longer than this (minified code) sends the file to the plain text box. */
export const CODE_EDITOR_MAX_LINE = 10_000;

export type LineBreak = "\n" | "\r\n" | "\r";
export type PlainReason = "large" | "longLine" | "mixedLineBreaks";
export type EditorFit = { editor: "code"; lineBreak: LineBreak } | { editor: "plain"; reason: PlainReason };

/** The one kind of line break a text uses; null when it mixes them. A text without any is "\n". */
export function lineBreakOf(text: string): LineBreak | null {
  let crlf = false, cr = false, lf = false;
  for (let i = 0; i < text.length; i++) {
    const code = text.charCodeAt(i);
    if (code === 13) {
      if (text.charCodeAt(i + 1) === 10) { crlf = true; i++; } else cr = true;
    } else if (code === 10) lf = true;
    if (Number(crlf) + Number(cr) + Number(lf) > 1) return null;
  }
  return crlf ? "\r\n" : cr ? "\r" : "\n";
}

/** The length of a text's longest line, whatever its line breaks. */
export function longestLine(text: string): number {
  let longest = 0, start = 0;
  for (let i = 0; i <= text.length; i++) {
    const code = i < text.length ? text.charCodeAt(i) : -1;
    if (code === 10 || code === 13 || code === -1) {
      longest = Math.max(longest, i - start);
      if (code === 13 && text.charCodeAt(i + 1) === 10) i++;
      start = i + 1;
    }
  }
  return longest;
}

/** Where a file read in full is edited. `bytes` is its size on disk when known. */
export function editorFit(text: string, bytes?: number): EditorFit {
  const size = bytes ?? new TextEncoder().encode(text).length;
  if (size > CODE_EDITOR_MAX_BYTES) return { editor: "plain", reason: "large" };
  if (longestLine(text) > CODE_EDITOR_MAX_LINE) return { editor: "plain", reason: "longLine" };
  const lineBreak = lineBreakOf(text);
  if (!lineBreak) return { editor: "plain", reason: "mixedLineBreaks" };
  return { editor: "code", lineBreak };
}
