import { shallowRef } from "vue";
import type MarkdownIt from "markdown-it";
import type { StateBlock, StateInline } from "markdown-it";
import { isStaleChunkError, reloadOnceForStaleChunk } from "@/staleChunk";

type MarkdownEngine = InstanceType<typeof MarkdownIt>;
type Katex = (typeof import("katex"))["default"];
/** The longest formula typeset at all; a longer one is refused as a source. */
export const MAX_MATH_SOURCE_LENGTH = 16 * 1024;

// KaTeX is 250 KB of script plus its stylesheet and fonts, and most answers
// have no formula in them. It is fetched the first time one is rendered.
//
// The engine sits in a ref so that whoever rendered a formula before it
// arrived — a computed in MarkdownView or MathBlock — runs again when it does:
// renderMath reads the ref, which is all the subscription there is.
const engine = shallowRef<Katex | null>(null);
let loading: Promise<void> | null = null;

/** Fetches KaTeX. Resolves when formulas can be typeset; a failed fetch resolves too, and the next formula tries again. */
export function loadMath(): Promise<void> {
  loading ??= Promise.all([import("katex"), import("katex/dist/katex.min.css")]).then(([module]) => {
    engine.value = module.default;
  }, cause => {
    loading = null;
    // A tab left open across a redeploy asks for a chunk that is gone.
    if (isStaleChunkError(cause)) reloadOnceForStaleChunk();
  });
  return loading;
}

/**
 * Typesets a formula. Returns null while KaTeX is still on its way — the
 * caller shows the source meanwhile and is run again when it arrives — and
 * throws when the source is not a formula KaTeX accepts.
 */
export function renderMath(source: string, displayMode: boolean): string | null {
  if (!source.trim() || source.length > MAX_MATH_SOURCE_LENGTH) throw new Error("invalid math source");
  const katex = engine.value;
  if (!katex) {
    void loadMath();
    return null;
  }
  return katex.renderToString(source, {
    displayMode,
    throwOnError: true,
    strict: "warn",
    trust: false,
    maxSize: 100,
    maxExpand: 100,
  });
}

/** The delimiter and currency rules shared by answer and shortcut Markdown. */
export function inlineMathAt(text: string, start: number, end = text.length): { source: string; end: number; markup: string } | null {
  const pair = text.slice(start, start + 2);
  const markup = pair === "$$" || pair === "\\(" || pair === "\\[" ? pair : text[start] === "$" ? "$" : "";
  if (!markup) return null;
  const close = markup === "\\(" ? "\\)" : markup === "\\[" ? "\\]" : markup;
  let cursor = start + markup.length;
  let closing = -1;
  while (cursor < end) {
    const code = text.charCodeAt(cursor);
    if (code === 0x0a) return null;
    if (cursor + close.length <= end && text.startsWith(close, cursor)) {
      closing = cursor;
      break;
    }
    if (code === 0x5c) cursor++;
    cursor++;
  }
  if (closing < 0) return null;
  const source = text.slice(start + markup.length, closing);
  if (!source.trim() || source.length > MAX_MATH_SOURCE_LENGTH) return null;
  if (markup === "$" && (/^\s|\s$/.test(source) || /\d/.test(text[closing + 1] ?? ""))) return null;
  return { source, end: closing + close.length, markup };
}

function inlineMath(state: StateInline, silent: boolean): boolean {
  const match = inlineMathAt(state.src, state.pos, state.posMax);
  if (!match) return false;
  if (!silent) {
    const token = state.push("math_inline", "", 0);
    token.content = match.source;
    token.markup = match.markup;
  }
  state.pos = match.end;
  return true;
}

function blockMath(state: StateBlock, startLine: number, endLine: number, silent: boolean): boolean {
  const start = state.bMarks[startLine] + state.tShift[startLine];
  const first = state.src.slice(start, state.eMarks[startLine]).trim();
  const markup = first.startsWith("$$") ? "$$" : first.startsWith("\\[") ? "\\[" : "";
  if (!markup) return false;
  const close = markup === "$$" ? "$$" : "\\]";
  if (silent) return true;

  let content = "";
  let nextLine = startLine + 1;
  if (first.length > 2) {
    const match = inlineMathAt(first, 0);
    // A line with several formulas is inline prose, not one greedy block
    // whose TeX accidentally includes the delimiters between them.
    if (!match || match.end !== first.length) return false;
    content = match.source.trim();
  } else {
    let closed = false;
    for (; nextLine < endLine; nextLine++) {
      const lineStart = state.bMarks[nextLine] + state.tShift[nextLine];
      const line = state.src.slice(lineStart, state.eMarks[nextLine]).trim();
      if (line === close) {
        closed = true;
        break;
      }
    }
    if (!closed) return false;
    content = state.getLines(startLine + 1, nextLine, state.blkIndent, false).trim();
    nextLine++;
  }
  if (!content) return false;
  const token = state.push("math_block", "", 0);
  token.block = true;
  token.content = content;
  token.map = [startLine, nextLine];
  state.line = nextLine;
  return true;
}

export function installMarkdownMath(md: MarkdownEngine): void {
  const esc = md.utils.escapeHtml;
  md.inline.ruler.before("escape", "math_inline", inlineMath);
  md.block.ruler.before("fence", "math_block", blockMath, { alt: ["paragraph", "reference", "blockquote", "list"] });
  // Until KaTeX is in, a formula shows as its source — what the reader would
  // see if the answer were plain text — and is typeset in place when it arrives.
  md.renderer.rules.math_inline = (tokens, idx) => {
    const source = tokens[idx].content;
    try {
      return renderMath(source, false) ?? `<code class="math-inline-pending">$${esc(source)}$</code>`;
    } catch {
      return `<code class="math-inline-error">$${esc(source)}$</code>`;
    }
  };
  md.renderer.rules.math_block = (tokens, idx) => {
    const source = tokens[idx].content;
    try {
      const html = renderMath(source, true);
      return html === null
        ? `<div class="math-block math-block-pending"><code>${esc(source)}</code></div>`
        : `<div class="math-block">${html}</div>`;
    } catch {
      return `<div class="math-block math-block-error"><code>${esc(source)}</code></div>`;
    }
  };
}
