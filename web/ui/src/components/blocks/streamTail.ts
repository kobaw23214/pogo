/**
 * The end of an answer that is still being written (ui-details 14): what
 * arrived in the last 120 ms fades from light to full ink, and a dot after the
 * last word says the answer goes on. There is no blinking caret.
 *
 * Every streamed batch replaces the HTML of the text it lands in, so a piece
 * that is still fading would start over with the next batch, 16 ms later.
 * Each recent piece therefore carries how long it has already been fading,
 * which the page turns into a negative animation delay.
 */
export interface FreshPiece {
  /** Characters, counted from the end of what came before it. */
  len: number;
  /** Milliseconds since it arrived. */
  age: number;
}

export const FRESH_MS = 120;

export function createArrivals(initialLength: number) {
  let seen = initialLength;
  let arrivals: { len: number; at: number }[] = [];
  return {
    /** Record the text's length now; the pieces still fading, newest first. */
    update(length: number, now: number): FreshPiece[] {
      const grown = length - seen;
      seen = length;
      if (grown > 0) arrivals.push({ len: grown, at: now });
      arrivals = arrivals.filter(piece => now - piece.at < FRESH_MS);
      return [...arrivals].reverse().map(piece => ({ len: piece.len, age: now - piece.at }));
    },
    /** The answer settled, or was replaced: nothing is fading. */
    reset(length: number) {
      seen = length;
      arrivals = [];
    },
  };
}

/** A text's HTML with its newest characters in fading spans. The pieces are
 * laid from the end of the text backwards; Markdown punctuation in the source
 * makes that a close approximation, never more than a few characters off. */
export function freshText(content: string, pieces: FreshPiece[], escape: (text: string) => string): string {
  let end = content.length;
  let tail = "";
  for (const piece of pieces) {
    if (end <= 0) break;
    let start = Math.max(0, end - piece.len);
    // Never split a surrogate pair between two spans.
    if (start > 0 && /[\uDC00-\uDFFF]/.test(content[start]!)) start -= 1;
    tail = `<span class="pg-fresh" style="animation-delay:-${Math.round(piece.age)}ms">${escape(content.slice(start, end))}</span>` + tail;
    end = start;
  }
  return escape(content.slice(0, end)) + tail;
}

export const STREAM_DOT = '<span class="pg-stream-dot" aria-hidden="true"></span>';
