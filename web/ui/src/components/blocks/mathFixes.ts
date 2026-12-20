/**
 * The safe fixes for a displayed formula, before anyone asks a model to write
 * it again (blockRepair.ts). A ```math block is the formula alone, so all
 * there is to take off is what a model wraps a formula in out of habit: the
 * delimiters of a formula in Markdown — $$ … $$, \[ … \], \( … \) or $ … $ —
 * around the whole of it, or a stray $$ on one side. The caller keeps the
 * first result KaTeX accepts; nothing inside the formula is touched. (A code
 * fence needs no fix: KaTeX sets its backticks as text.)
 */
export function mathCandidates(source: string): string[] {
  const out: string[] = [];
  const offer = (text: string) => {
    const trimmed = text.trim();
    if (trimmed && trimmed !== source.trim() && !out.includes(trimmed)) out.push(trimmed);
  };
  let text = source.trim();
  for (const [open, close] of DELIMITERS) {
    if (text.length > open.length + close.length && text.startsWith(open) && closedBy(text, close)) {
      text = text.slice(open.length, text.length - close.length).trim();
      offer(text);
      break;
    }
  }
  // A stray $$ on either side. Cut with trimEnd and endsWith: a pattern for
  // "blanks, then $$, at the end" is tried from every blank of a long run
  // (blocks/localFixCost.test.ts).
  let bare = text.startsWith("$$") ? text.slice(2).trimStart() : text;
  const end = bare.trimEnd();
  if (closedBy(end, "$$")) bare = end.slice(0, -2).trimEnd();
  offer(bare);
  return out;
}

const DELIMITERS: readonly [string, string][] = [["$$", "$$"], ["\\[", "\\]"], ["\\(", "\\)"], ["$", "$"]];

/**
 * Whether text ends in the delimiter close, and not in a character the
 * formula escaped: in 5\$ the dollar sign is the formula's own, and in \\]
 * the bracket follows a line break. A backslash before the delimiter escapes
 * it when it is not itself escaped, so the backslashes there are counted.
 */
function closedBy(text: string, close: string): boolean {
  if (!text.endsWith(close)) return false;
  let backslashes = 0;
  for (let i = text.length - close.length - 1; i >= 0 && text[i] === "\\"; i -= 1) backslashes += 1;
  return backslashes % 2 === 0;
}
