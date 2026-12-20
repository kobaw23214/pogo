import { mermaidKind, type DiagramKind } from "./diagramKind";

/**
 * The safe fixes for a Mermaid source a small model wrote, before anyone asks
 * a model to write it again (blockRepair.ts). Each step is what such a model
 * gets wrong most often and mermaid itself refuses outright:
 *
 *   1. a code fence nested inside the block (```mermaid … ```);
 *   2. full-width punctuation where the syntax wants ASCII, and only there.
 *      In a flowchart: a semicolon that ends a statement, and between its
 *      nodes an arrow written with dashes or →, the bars around a link's
 *      text and 【】 or ［］ as a node's brackets. In the diagrams written
 *      "a: text", the colon a line cannot do without: a message's after the
 *      participant it goes to, a note's, a class's or an entity's relation's,
 *      a pie slice's after its quoted name, a journey task's — every one of
 *      them, on a line with no ASCII colon — and a gantt task's, with the
 *      commas between its fields. Front matter, a comment, an accessible
 *      title or description, the line that declares the diagram, a title, a
 *      section, a subgraph's line, an alias, a loop's label, a node's label, a
 *      link's text, anything in quotes, and a colon mermaid reads as it is
 *      written are the author's text, and kept as they are written;
 *   3. a flowchart label with brackets, parentheses, braces, a bar or a quote
 *      in it — A[处理(重试)] — which mermaid reads as the start of a shape:
 *      such a label is quoted inside the shape it is in, A["处理(重试)"] or
 *      A[/"输入(文件)"/], a quote inside it written as the entity mermaid
 *      reads it as, and a quote that opens it and never closes taken as its
 *      string's rather than shown.
 *
 * The steps build on each other and are offered in order; the caller keeps
 * the first whole result mermaid parses and draws, so no step stands unless
 * the diagram as a whole then draws, and a source that drew as written is
 * never touched. Nothing here renames a node, drops a line or guesses at a
 * shape; where which character is the syntax's cannot be told, the line is
 * left as it is, for the model.
 *
 * Every pattern here can be tried at each place of a long line, so none may
 * backtrack over what it has passed (blocks/localFixCost.test.ts): where two
 * runs of the same characters could share a stretch, the text is cut with
 * indexOf and trimEnd instead; and a run is tried once, from its start.
 */
export function mermaidCandidates(source: string): string[] {
  const steps = [unfence, punctuation, quoteLabels];
  const out: string[] = [];
  let text = source;
  for (const step of steps) {
    const next = step(text);
    if (next !== text) out.push(next);
    text = next;
  }
  return out;
}

function unfence(text: string): string {
  let out = text;
  const body = out.trimStart();
  const firstEnd = body.indexOf("\n");
  if (firstEnd >= 0 && /^(`{3,}|~{3,})[ \t]*(?:mermaid[ \t]*)?$/i.test(body.slice(0, firstEnd))) out = body.slice(firstEnd + 1);
  const trimmed = out.trimEnd();
  const lastStart = trimmed.lastIndexOf("\n");
  if (lastStart >= 0 && /^[ \t]*(`{3,}|~{3,})$/.test(trimmed.slice(lastStart + 1))) out = trimmed.slice(0, lastStart);
  return out;
}

// ── The lines a step reads ──────────────────────────────────────────────────

/** Lines that are text in any diagram: a comment, an accessible title or description. */
const TEXT_LINE = /^\s*(?:%%|accTitle\b|accDescr\b)/;
/** An accessible description over several lines: accDescr { … }. */
const DESCRIPTION_OPEN = /^\s*accDescr\s*\{/;

/**
 * text with edit applied to each of its statements, first telling the one
 * that declares the diagram. Front matter, a comment and an accessible title
 * or description are the author's text in any diagram, and kept as written.
 */
function eachStatement(text: string, edit: (line: string, first: boolean) => string): string {
  let started = false;
  let frontMatter = false;
  let description = false;
  let declared = false;
  return text
    .split("\n")
    .map((line) => {
      const trimmed = line.trim();
      if (!trimmed) return line;
      // Front matter can only open the document (diagramKind.ts).
      if (trimmed === "---" && (!started || frontMatter)) {
        frontMatter = !frontMatter;
        started = true;
        return line;
      }
      started = true;
      if (frontMatter) return line;
      if (description) {
        if (trimmed.includes("}")) description = false;
        return line;
      }
      if (DESCRIPTION_OPEN.test(line)) {
        description = !trimmed.includes("}");
        return line;
      }
      if (TEXT_LINE.test(line)) return line;
      const first = !declared;
      declared = true;
      return edit(line, first);
    })
    .join("\n");
}

// ── Step 2: full-width punctuation ──────────────────────────────────────────

// Written as escapes: several of these look just like the ASCII they stand in for.
const FULL_SEMICOLON = "\uFF1B";
const FULL_COLON = "\uFF1A";
const FULL_COMMA = "\uFF0C";
const FULL_BAR = "\uFF5C";

function punctuation(text: string): string {
  const kind = mermaidKind(text);
  if (kind === "flowchart") return eachStatement(text, flowchartPunctuation);
  const colon = COLONS[kind];
  // The line that declares the diagram may name it too: "pie title 占比：2024".
  return colon ? eachStatement(text, (line, first) => (first ? line : colon(line))) : text;
}

/** ——> —> －－> －> –> → ⟶ */
const FULL_ARROW = /(?:[\u2014\u2013\uFF0D]{1,2}>|[\u2192\u27F6])/g;
/**
 * ID【text】 and ID［text］: a node in full-width square brackets. The id is
 * tried from where its run starts only: from inside a run, the same run
 * would be read again for every letter of it.
 */
const FULL_SQUARE = /(?<![\p{L}\p{N}_])([\p{L}\p{N}_]+)[\u3010\uFF3B]([^\u3010\u3011\uFF3B\uFF3D\n]*)[\u3011\uFF3D]/gu;
/** What a node ends with, before a link: its id, its shape's last bracket. */
const NODE_END = /[\p{L}\p{N}_\])}\u3011\uFF3D]/u;
/** What follows a link: a node's id, or the link's text between bars. */
const NODE_START = /[\p{L}\p{N}_|\uFF5C]/u;
/** A subgraph's line: its title is the author's text, whatever it holds. */
const SUBGRAPH = /^\s*subgraph\b/;

function flowchartPunctuation(line: string): string {
  if (SUBGRAPH.test(line)) return line;
  // A statement may end in a semicolon; elsewhere a full-width one is text.
  const trimmed = line.trimEnd();
  const out = trimmed.endsWith(FULL_SEMICOLON) ? trimmed.slice(0, -1) : line;
  if (NOT_A_PATH.test(out)) return out;
  // Only between the nodes and links: in a label, a link's text or a string,
  // an arrow, a bar or a bracket is the author's.
  let written = "";
  // The stretch between nodes just written, mended: whether a link ends it.
  let between = "";
  for (const piece of pieces(out)) {
    if (piece.kind === "between") {
      between = betweenNodes(out, piece.from, piece.to);
      written += between;
      continue;
    }
    // A link's text between full-width bars: the bars are mended where they
    // follow a link, which is where mermaid's own stand, and what is between
    // them is the author's text, kept as it is written.
    const mended = piece.kind === "fullBar" && between !== "" && endsInLink(between);
    written += mended ? `|${out.slice(piece.from + 1, piece.to - 1)}|` : out.slice(piece.from, piece.to);
    between = "";
  }
  return written;
}

/** The stretch of line from from to to, its full-width arrows and brackets written as mermaid's. */
function betweenNodes(line: string, from: number, to: number): string {
  return line
    .slice(from, to)
    .replace(FULL_ARROW, (arrow: string, offset: number) => (linksNodes(line, from + offset, from + offset + arrow.length) ? "-->" : arrow))
    .replace(FULL_SQUARE, (_, id: string, label: string) => `${id}[${quote(label)}]`);
}

/**
 * Whether text ends in a link and blanks — --> --- ==> === -.-> -.- — as a
 * link's text between bars follows one. Read back from the end, a character
 * at a time: a pattern anchored there would be tried from every place of a
 * long run of dashes.
 */
function endsInLink(text: string): boolean {
  let end = text.length;
  while (end > 0 && (text[end - 1] === " " || text[end - 1] === "\t")) end -= 1;
  if (text[end - 1] === ">") end -= 1;
  const last = text[end - 1];
  if (last === "=") return text[end - 2] === "=";
  if (last !== "-") return false;
  if (text[end - 2] === "-") return true;
  let dot = end - 2;
  while (dot >= 0 && text[dot] === ".") dot -= 1;
  return dot < end - 2 && text[dot] === "-";
}

/** Whether what lies from start to end stands where a link would: after a node, before a node or a link's text. */
function linksNodes(line: string, start: number, end: number): boolean {
  let before = start - 1;
  while (before >= 0 && (line[before] === " " || line[before] === "\t")) before -= 1;
  let after = end;
  while (after < line.length && (line[after] === " " || line[after] === "\t")) after += 1;
  return before >= 0 && after < line.length && NODE_END.test(line[before]!) && NODE_START.test(line[after]!);
}

/**
 * For each diagram written "a: text", its line with the full-width colon
 * the syntax cannot do without written as ASCII — or the line as it is, when
 * it has no such colon or which one it is cannot be told.
 */
const COLONS: Partial<Record<DiagramKind, (line: string) => string>> = {
  sequence: sequenceColon,
  class: relationColon(/(?:<\||\*|o|<|\(\))?(?:--|\.\.)(?:\|>|\*|o|>|\(\))?/),
  er: relationColon(/(?:\|o|\|\||\}o|\}\|)(?:--|\.\.)(?:o\||\|\||o\{|\|\{)/),
  state: stateColon,
  gantt: ganttSeparators,
  pie: pieColon,
  journey: journeyColons,
};

/** line with its full-width colon at index written as the ASCII one, a blank after it. */
function asciiColonAt(line: string, index: number): string {
  return `${line.slice(0, index).trimEnd()}: ${line.slice(index + 1).trimStart()}`;
}

/** The parts of a line cut at a separator, joined by the ASCII one: the blanks around each cut as one after it. */
function joinCut(parts: string[], separator: string): string {
  return parts.map((part, i) => (i === 0 ? part.trimEnd() : i === parts.length - 1 ? part.trimStart() : part.trim())).join(separator);
}

/** Where a line's first colon outside quotes is, ASCII or full-width; -1 for none. */
function firstColon(line: string): number {
  let quoted = false;
  for (let i = 0; i < line.length; i += 1) {
    const char = line[i];
    if (char === '"') quoted = !quoted;
    else if (!quoted && (char === ":" || char === FULL_COLON)) return i;
  }
  return -1;
}

/** A message's arrow: ->> -->> -> --> -x --x -) --) <<->> <<-->>, and the half arrows. */
const SEQUENCE_ARROW = /<<--?>>|--?(?:>>|>|x|\)|\|\\|\|\/|\\\\|\/\/)|(?:\/\||\\\||\/\/|\\\\)--?/;
/** A participant's name in a message: nothing mermaid reads as syntax. */
const PARTICIPANT = /^[^\s<>;,#"][^<>;,#"]*$/;
/** Note right of A, note over A,B: a note's colon follows them. */
const SEQUENCE_NOTE = /^\s*note\s+(?:left\s+of|right\s+of|over)\s/i;

/** A message's colon, after the participant it goes to — A->>B：text — and a note's. Not an alias's, a loop's or anything else's. */
function sequenceColon(line: string): string {
  const at = firstColon(line);
  if (at < 0 || line[at] !== FULL_COLON) return line;
  const head = line.slice(0, at);
  if (SEQUENCE_NOTE.test(head)) return asciiColonAt(line, at);
  const arrow = SEQUENCE_ARROW.exec(head);
  if (!arrow) return line;
  const from = head.slice(0, arrow.index).trim();
  // A participant may be activated or deactivated as the message reaches it: ->>+B.
  const to = head.slice(arrow.index + arrow[0].length).trim().replace(/^[+-]/, "").trimStart();
  return PARTICIPANT.test(from) && PARTICIPANT.test(to) ? asciiColonAt(line, at) : line;
}

/** The colon of a relation's label: a relation, with something on either side of it, and then the colon. */
function relationColon(relation: RegExp): (line: string) => string {
  return (line) => {
    const at = firstColon(line);
    if (at < 0 || line[at] !== FULL_COLON) return line;
    // A cardinality is written in quotes, "1" --> "*": what is in them is text.
    const head = line.slice(0, at).replace(/"[^"]*"/g, '""');
    const link = relation.exec(head);
    if (!link || !head.slice(0, link.index).trim() || !head.slice(link.index + link[0].length).trim()) return line;
    return asciiColonAt(line, at);
  };
}

/** A state's note: note right of S1：text. A transition mermaid reads as written, colon and all. */
const STATE_NOTE = /^\s*note\s+(?:left\s+of|right\s+of)\s/i;

function stateColon(line: string): string {
  const at = firstColon(line);
  return at >= 0 && line[at] === FULL_COLON && STATE_NOTE.test(line.slice(0, at)) ? asciiColonAt(line, at) : line;
}

/** A gantt chart's lines that are not tasks. */
const GANTT_SETTING = /^\s*(?:gantt|title|section|dateFormat|axisFormat|tickInterval|includes|excludes|todayMarker|weekday|weekend|inclusiveEndDates|topAxis|accDescription|click)\b/i;

/**
 * A gantt task: its name, a colon, then its fields with commas between —
 * mended together, for with only its colon mended mermaid reads the task and
 * cannot draw it. Its name may hold a full-width colon and its fields never
 * do: the separator is the line's ASCII colon when it has one, else its
 * full-width colon when it has just the one.
 */
function ganttSeparators(line: string): string {
  if (GANTT_SETTING.test(line)) return line;
  let at = line.indexOf(":");
  if (at < 0) {
    at = line.indexOf(FULL_COLON);
    if (at < 0 || line.indexOf(FULL_COLON, at + 1) >= 0) return line;
  }
  const fields = line.slice(at + 1);
  const mended = fields.includes(FULL_COMMA) ? joinCut(fields.split(FULL_COMMA), ", ") : fields;
  if (line[at] === FULL_COLON) return `${line.slice(0, at).trimEnd()}: ${mended.trimStart()}`;
  return mended === fields ? line : line.slice(0, at + 1) + mended;
}

/** A pie slice: "name" ： value — the colon right after the name's closing quote, never one inside it. */
function pieColon(line: string): string {
  const open = line.indexOf('"');
  if (open < 0 || line.slice(0, open).trim()) return line;
  const close = line.indexOf('"', open + 1);
  if (close < 0) return line;
  let at = close + 1;
  while (line[at] === " " || line[at] === "\t") at += 1;
  return line[at] === FULL_COLON ? asciiColonAt(line, at) : line;
}

/** A journey's title and its sections: text. */
const JOURNEY_HEADING = /^\s*(?:title|section)\b/i;
const SCORE = /^\s*\d+(?:\.\d+)?\s*$/;

/**
 * A journey task, "task: score: actors", every colon the syntax's — only on
 * a line with no ASCII colon (one with it has its own, and a full-width one
 * is then the task's name), and only when the full-width ones cut it into a
 * name, a score and its actors.
 */
function journeyColons(line: string): string {
  if (JOURNEY_HEADING.test(line) || line.includes(":")) return line;
  const parts = line.split(FULL_COLON);
  if ((parts.length !== 2 && parts.length !== 3) || !SCORE.test(parts[1]!)) return line;
  return joinCut(parts, ": ");
}

// ── Step 3: labels mermaid reads as syntax ──────────────────────────────────

/** The shapes of a flowchart node, longest opening first, with how each may close. */
const SHAPES: readonly (readonly [string, readonly string[]])[] = [
  ["(((", [")))"]],
  ["[[", ["]]"]], ["[(", [")]"]], ["([", ["])"]], ["((", ["))"]], ["{{", ["}}"]],
  // A slanted shape opens one way and closes either: [/ /] [/ \] [\ \] [\ /].
  ["[/", ["/]", "\\]"]], ["[\\", ["\\]", "/]"]],
  ["[", ["]"]], ["(", [")"]], ["{", ["}"]],
];
/** An asymmetric node, A>flag]: its label is read as written. */
const FLAG = [">", ["]"]] as const;
const ID_CHAR = /[\p{L}\p{N}_]/u;
/** What mermaid reads inside an unquoted label as syntax. */
const NEEDS_QUOTES = /[()[\]{}|"]/;
/** Lines that are not nodes and links: left as they are. */
const NOT_A_PATH = /^\s*(?:%%|classDef\b|class\b|style\b|linkStyle\b|click\b|direction\b|end\s*$|(?:flowchart|graph)\b)/;

function quote(label: string): string {
  return `"${label.replace(/"/g, "#quot;")}"`;
}

function alreadyQuoted(label: string): boolean {
  const inner = label.trim();
  return inner.length >= 2 && inner.startsWith('"') && inner.endsWith('"') && !inner.slice(1, -1).includes('"');
}

/** A label as it is written inside its shape: quoted when mermaid would read it as syntax. */
function labelText(label: string): string {
  if (!NEEDS_QUOTES.test(label) || alreadyQuoted(label)) return label;
  // A quote that opens the label and never closes is its string's: shown, it
  // would be a quote the author never meant as one.
  const inner = label.trim();
  const rest = inner.slice(1);
  if (inner.startsWith('"') && !rest.includes('"') && rest.trim()) return quote(rest);
  return quote(label);
}

function quoteLabels(text: string): string {
  if (mermaidKind(text) !== "flowchart") return text;
  return eachStatement(text, quoteLine);
}

function quoteLine(line: string): string {
  if (NOT_A_PATH.test(line)) return line;
  const subgraph = /^\s*subgraph\s+/.exec(line);
  if (subgraph) {
    const head = subgraph[0];
    const title = line.slice(head.length).trimEnd();
    // subgraph id[title] is a node's label; a bare title with brackets in it is quoted whole.
    if (/^[\p{L}\p{N}_-]+\s*\[/u.test(title)) return head + quotePath(title);
    return NEEDS_QUOTES.test(title) && !alreadyQuoted(title) ? head + quote(title) : line;
  }
  return quotePath(line);
}

function quotePath(line: string): string {
  return pieces(line)
    .map((piece) => {
      if (piece.kind === "shape") {
        const { open, close } = piece;
        return open + labelText(line.slice(piece.from + open.length, piece.to - close.length)) + close;
      }
      if (piece.kind === "bar") return `|${labelText(line.slice(piece.from + 1, piece.to - 1))}|`;
      return line.slice(piece.from, piece.to);
    })
    .join("");
}

// ── A flowchart's line, read as mermaid reads it ────────────────────────────

/**
 * A stretch of a flowchart's line, from from to to. between: nodes' ids and
 * the links between them, where step 2 writes full-width punctuation as
 * mermaid's. shape: a node's label in its shape, right after its id, which
 * step 3 may quote. bar: a link's text between bars, which it may quote too.
 * fullBar: a link's text between full-width bars, whose bars step 2 mends
 * when they follow a link, and nothing else. text: the author's text and
 * nothing else — a link's text written between its dashes, a flag's label, a
 * string, a shape or a link that never closes.
 */
type Piece =
  | { kind: "between" | "bar" | "fullBar" | "text"; from: number; to: number }
  | { kind: "shape"; from: number; to: number; open: string; close: string };

/** Characters a link starts with. */
const LINK_CHARS = "-=.<~";
/** A whole link: --> --- --x --o ==> === -.-> -.- .-> ~~~, either way round. */
const LINK = /<?(?:-{2,}[-xo>]|={2,}[=xo>]|-?\.+-[xo>]?|~{3,})/y;
/** A link whose text follows it, up to its other end: A -- text --> B, A == text ==> B, A -. text .-> B. */
const LINK_OPENING = /<?(?:--|==|-\.)/y;

function pieces(line: string): Piece[] {
  const out: Piece[] = [];
  const quotes = quoteFinder(line);
  // Where the stretch between the last piece and the next begins.
  let start = 0;
  const cut = (piece: Piece) => {
    if (piece.from > start) out.push({ kind: "between", from: start, to: piece.from });
    out.push(piece);
    start = piece.to;
  };
  let i = 0;
  while (i < line.length) {
    const char = line[i]!;
    const afterId = i > 0 && ID_CHAR.test(line[i - 1]!);
    if (char === '"') {
      const end = quotes.next(i + 1);
      cut({ kind: "text", from: i, to: end < 0 ? line.length : end + 1 });
      i = start;
    } else if (char === "|" || char === FULL_BAR) {
      const end = line.indexOf(char, i + 1);
      // A bar that never closes: the rest of the line is its text.
      cut({ kind: end < 0 ? "text" : char === "|" ? "bar" : "fullBar", from: i, to: end < 0 ? line.length : end + 1 });
      i = start;
    } else if (char === "[" || char === "(" || char === "{" || (char === ">" && afterId)) {
      const [open, closes] = char === ">" ? FLAG : SHAPES.find(([opening]) => line.startsWith(opening, i))!;
      const closing = closingAt(line, i + open.length, closes, quotes);
      if (!closing) {
        // A shape that never closes: the rest of the line is its label.
        cut({ kind: "text", from: i, to: line.length });
        break;
      }
      const to = closing.at + closing.close.length;
      cut(afterId && char !== ">" ? { kind: "shape", from: i, to, open, close: closing.close } : { kind: "text", from: i, to });
      i = start;
    } else if (LINK_CHARS.includes(char) && line[i - 1] !== char) {
      // Tried where a run of one character starts, not again inside it.
      const link = linkAt(line, i);
      if (link && "textFrom" in link) {
        cut({ kind: "text", from: link.textFrom, to: link.textTo });
        i = start;
      } else {
        i = link ? link.end : i + 1;
      }
    } else {
      i += 1;
    }
  }
  if (start < line.length) out.push({ kind: "between", from: start, to: line.length });
  return out;
}

/** The link that starts at at: where it ends, or where the text it opens runs; null when none starts there. */
function linkAt(line: string, at: number): { end: number } | { textFrom: number; textTo: number } | null {
  LINK.lastIndex = at;
  const link = LINK.exec(line);
  if (link) return { end: at + link[0].length };
  LINK_OPENING.lastIndex = at;
  const opening = LINK_OPENING.exec(line);
  if (!opening) return null;
  const textFrom = at + opening[0].length;
  return { textFrom, textTo: linkTextEnd(line, textFrom, opening[0][opening[0].length - 1]!) };
}

/** Where the link whose text starts at from has its other end — --> --- ==> === .-> — or the line's end. */
function linkTextEnd(line: string, from: number, kind: string): number {
  if (kind === ".") {
    const at = line.indexOf(".-", from);
    if (at < 0) return line.length;
    let start = at;
    while (start > from && line[start - 1] === ".") start -= 1;
    return start;
  }
  for (let at = line.indexOf(kind + kind, from); at >= 0; ) {
    let end = at;
    while (line[end] === kind) end += 1;
    if (end - at >= 3 || (end < line.length && "xo>".includes(line[end]!))) return at;
    at = line.indexOf(kind + kind, end);
  }
  return line.length;
}

/**
 * The next quote at or after a place on the line. A label opened with a
 * quote looks ahead for its closing one; one that never closes would send
 * each such label to the line's end, so what was found is kept and the line
 * is read once.
 */
function quoteFinder(line: string): { next(from: number): number } {
  let searchedFrom = Number.POSITIVE_INFINITY;
  let found = -1;
  return {
    next(from) {
      if (from >= searchedFrom && (found < 0 || found >= from)) return found;
      searchedFrom = from;
      found = line.indexOf('"', from);
      return found;
    },
  };
}

/**
 * Where a label that opens at start closes: at the first of closes outside
 * any bracket the label opens itself. A label that is a string — a quote
 * right at its start, the shape's close right after the closing one — is
 * passed over whole, brackets in it and all; a quote that does not close
 * the label's string is a character of the label.
 */
function closingAt(line: string, start: number, closes: readonly string[], quotes: { next(from: number): number }): { at: number; close: string } | null {
  if (line[start] === '"') {
    const end = quotes.next(start + 1);
    const close = end < 0 ? undefined : closes.find((token) => line.startsWith(token, end + 1));
    if (close) return { at: end + 1, close };
  }
  const stack: string[] = [];
  for (let i = start; i < line.length; i += 1) {
    const char = line[i]!;
    if (stack.length === 0) {
      const close = closes.find((token) => line.startsWith(token, i));
      if (close) return { at: i, close };
    }
    if (char === "(" || char === "[" || char === "{") stack.push(char);
    else if ((char === ")" || char === "]" || char === "}") && stack.length && "([{".indexOf(stack[stack.length - 1]!) === ")]}".indexOf(char)) stack.pop();
  }
  return null;
}
