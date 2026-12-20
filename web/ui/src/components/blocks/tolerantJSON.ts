/**
 * A chart's option or a table's rows as a small model writes them: in the
 * JavaScript it has seen options written in, rather than the JSON the block
 * contract asks for (web-drawing's skill). The block is still read as JSON and
 * nothing else — sanitizeEChartsOption and dataTable parse the text this
 * returns — so this only turns the common slips into that JSON:
 *
 *   - noise around the value: a byte order mark, a code fence the model
 *     nested inside the block, `option = ` or `const option = ` before it, and
 *     a semicolon after it (with the `myChart.setOption(option)` that often
 *     follows);
 *   - comments outside strings, commas after the last item, single-quoted
 *     strings, keys without quotes;
 *   - undefined, NaN and Infinity, which JSON has no word for, as null;
 *   - in a chart's option, a property whose value is code that can only
 *     have said how something looks, dropped with its property, as the
 *     sanitizer would drop it if JSON could carry it at all: a function, an
 *     arrow function or a method — a formatter, a colour worked out per
 *     point — and a gradient made with `new` where ECharts takes one, a
 *     colour, a background's or a border's.
 *
 * Code anywhere else is the author's data, and dropping it would draw the
 * block as if something else had been written: a `new` value elsewhere — a
 * date made with `new Date(…)` as a point's value or an axis's bound — loses
 * that value; an item of an array moves every item after it, so a point of a
 * series would be drawn at another's place; a cell of a table's rows, where
 * nothing is a look, loses its column. Such a block, like anything else that
 * is not JSON — a missing bracket, a variable, an expression, text after the
 * value — is not guessed at: the result is null, and the block goes on to the
 * next step (blockRepair.ts).
 *
 * No dependency: a hand-written reader, bounded in depth, over a block the
 * caller has already bounded in size.
 */

/** Marks a value that is a function: a function, an arrow function, a method. */
const FUNCTION = Symbol("function");
/** Marks a value made with new: a gradient, a date. */
const CONSTRUCTED = Symbol("new");
type Code = typeof FUNCTION | typeof CONSTRUCTED;
type Read = unknown;

function isCode(value: Read): value is Code {
  return value === FUNCTION || value === CONSTRUCTED;
}

/** Where ECharts takes a gradient, which a model writes with new: a colour, a background's, a border's. */
const GRADIENT_KEYS = new Set(["color", "backgroundColor", "borderColor"]);

/**
 * What a block holds: a chart's option, where code may have said how
 * something looks, or a table's rows, where every value is a cell.
 */
export type TolerantRead = "option" | "rows";

/** Deep enough for any chart; a hostile block stops here instead of at the stack's end. */
const MAX_DEPTH = 128;

class Unreadable extends Error {}

const IDENTIFIER_START = /[A-Za-z_$]/;
const IDENTIFIER_PART = /[\w$]/;

class Reader {
  pos = 0;
  constructor(readonly text: string, readonly read: TolerantRead) {}

  fail(): never {
    throw new Unreadable();
  }

  peek(offset = 0): string {
    return this.text[this.pos + offset] ?? "";
  }

  /** Skips blanks and comments. */
  blank(): void {
    for (;;) {
      const char = this.peek();
      if (char === "\uFEFF" || /\s/.test(char)) {
        this.pos += 1;
      } else if (char === "/" && this.peek(1) === "/") {
        const end = this.text.indexOf("\n", this.pos);
        this.pos = end < 0 ? this.text.length : end + 1;
      } else if (char === "/" && this.peek(1) === "*") {
        const end = this.text.indexOf("*/", this.pos + 2);
        if (end < 0) this.fail();
        this.pos = end + 2;
      } else {
        return;
      }
    }
  }

  value(depth: number): Read {
    if (depth > MAX_DEPTH) this.fail();
    this.blank();
    const char = this.peek();
    if (char === "{") return this.object(depth);
    if (char === "[") return this.array(depth);
    if (char === '"' || char === "'" || char === "`") return this.string(char);
    if (char === "(") return this.arrowFunction();
    if (/[-+.\d]/.test(char)) return this.number();
    if (IDENTIFIER_START.test(char)) return this.word();
    return this.fail();
  }

  object(depth: number): Record<string, unknown> {
    this.pos += 1;
    // Own properties, a "__proto__" key included, as JSON.parse makes them.
    const out: Record<string, unknown> = {};
    for (;;) {
      this.blank();
      if (this.peek() === "}") {
        this.pos += 1;
        return out;
      }
      const key = this.key();
      this.blank();
      let item: Read;
      if (this.peek() === "(") {
        // A method: formatter(params) { … }.
        this.balanced("(", ")");
        this.blank();
        if (this.peek() !== "{") this.fail();
        this.balanced("{", "}");
        item = FUNCTION;
      } else {
        if (this.peek() !== ":") this.fail();
        this.pos += 1;
        item = this.value(depth + 1);
      }
      if (!isCode(item)) Object.defineProperty(out, key, { value: item, enumerable: true, writable: true, configurable: true });
      // Dropped only where it can have said no more than how something looks
      // (see the top of the file); anywhere else it is a value of the block's.
      else if (!this.drops(key, item)) this.fail();
      this.blank();
      if (this.peek() === ",") {
        this.pos += 1;
        continue;
      }
      if (this.peek() !== "}") this.fail();
    }
  }

  /** Whether code under key is dropped with its property, rather than leave the block unread. */
  drops(key: string, code: Code): boolean {
    if (this.read === "rows") return false;
    return code === FUNCTION || GRADIENT_KEYS.has(key);
  }

  key(): string {
    const char = this.peek();
    if (char === '"' || char === "'") return this.string(char);
    if (IDENTIFIER_START.test(char)) return this.identifier();
    if (/\d/.test(char)) return String(this.number());
    return this.fail();
  }

  array(depth: number): unknown[] {
    this.pos += 1;
    const out: unknown[] = [];
    for (;;) {
      this.blank();
      if (this.peek() === "]") {
        this.pos += 1;
        return out;
      }
      const item = this.value(depth + 1);
      // Dropped, it would move the items after it (see the top of the file).
      if (isCode(item)) this.fail();
      out.push(item);
      this.blank();
      if (this.peek() === ",") {
        this.pos += 1;
        continue;
      }
      if (this.peek() !== "]") this.fail();
    }
  }

  string(quote: string): string {
    this.pos += 1;
    let out = "";
    for (;;) {
      const char = this.peek();
      if (!char) this.fail();
      this.pos += 1;
      if (char === quote) return out;
      // A template literal with a placeholder is an expression.
      if (quote === "`" && char === "$" && this.peek() === "{") this.fail();
      if (char !== "\\") {
        out += char;
        continue;
      }
      const escaped = this.peek();
      this.pos += 1;
      switch (escaped) {
        case "n": out += "\n"; break;
        case "t": out += "\t"; break;
        case "r": out += "\r"; break;
        case "b": out += "\b"; break;
        case "f": out += "\f"; break;
        case "v": out += "\v"; break;
        case "0": out += "\0"; break;
        case "\n": break;
        case "u": {
          const hex = this.text.slice(this.pos, this.pos + 4);
          if (!/^[\da-fA-F]{4}$/.test(hex)) this.fail();
          out += String.fromCharCode(parseInt(hex, 16));
          this.pos += 4;
          break;
        }
        case "x": {
          const hex = this.text.slice(this.pos, this.pos + 2);
          if (!/^[\da-fA-F]{2}$/.test(hex)) this.fail();
          out += String.fromCharCode(parseInt(hex, 16));
          this.pos += 2;
          break;
        }
        case "": this.fail();
        // \" \' \\ \/ and any other character stand for themselves, as in JavaScript.
        default: out += escaped;
      }
    }
  }

  number(): number {
    const match = /^[-+]?(?:0[xX][\da-fA-F]+|(?:\d+\.?\d*|\.\d+)(?:[eE][-+]?\d+)?|Infinity)/.exec(this.text.slice(this.pos));
    if (!match) return this.fail();
    this.pos += match[0].length;
    const written = match[0].replace(/^\+/, "");
    const value = /0[xX]/.test(written) ? (written.startsWith("-") ? -1 : 1) * parseInt(written.replace(/^-/, ""), 16) : Number(written);
    // JSON has no Infinity; null, as undefined and NaN are.
    return Number.isFinite(value) ? value : (null as unknown as number);
  }

  identifier(): string {
    const start = this.pos;
    while (IDENTIFIER_PART.test(this.peek())) this.pos += 1;
    return this.text.slice(start, this.pos);
  }

  word(): Read {
    const start = this.pos;
    const word = this.identifier();
    switch (word) {
      case "true": return true;
      case "false": return false;
      case "null": case "undefined": case "NaN": case "Infinity": return null;
      case "function": return this.functionRest();
      case "async": return this.value(0) === FUNCTION ? FUNCTION : this.fail();
      case "new": return this.newRest();
    }
    this.blank();
    if (this.text.startsWith("=>", this.pos)) {
      this.pos = start;
      return this.arrowFunction();
    }
    // A variable or an expression: what it stands for is not in the block.
    return this.fail();
  }

  /** function name?(params) { body } */
  functionRest(): typeof FUNCTION {
    this.blank();
    if (IDENTIFIER_START.test(this.peek())) this.identifier();
    this.blank();
    if (this.peek() !== "(") this.fail();
    this.balanced("(", ")");
    this.blank();
    if (this.peek() !== "{") this.fail();
    this.balanced("{", "}");
    return FUNCTION;
  }

  /** new a.b.C(args) */
  newRest(): typeof CONSTRUCTED {
    this.blank();
    if (!IDENTIFIER_START.test(this.peek())) this.fail();
    while (IDENTIFIER_PART.test(this.peek()) || this.peek() === ".") this.pos += 1;
    this.blank();
    if (this.peek() === "(") this.balanced("(", ")");
    return CONSTRUCTED;
  }

  /** (params) => body, or param => body */
  arrowFunction(): typeof FUNCTION {
    if (this.peek() === "(") this.balanced("(", ")");
    else this.identifier();
    this.blank();
    if (!this.text.startsWith("=>", this.pos)) this.fail();
    this.pos += 2;
    this.blank();
    if (this.peek() === "{") {
      this.balanced("{", "}");
      return FUNCTION;
    }
    // An expression body ends where its container's next item begins.
    this.expressionEnd();
    return FUNCTION;
  }

  /** Steps over a bracketed stretch of code, from its opening bracket past its closing one. */
  balanced(open: string, close: string): void {
    if (this.peek() !== open) this.fail();
    const stack: string[] = [];
    while (this.pos < this.text.length) {
      const char = this.peek();
      if (char === '"' || char === "'" || char === "`") {
        this.skipQuoted(char);
        continue;
      }
      if (char === "/" && (this.peek(1) === "/" || this.peek(1) === "*")) {
        this.blank();
        continue;
      }
      this.pos += 1;
      if (char === "(" || char === "[" || char === "{") stack.push(char);
      else if (char === ")" || char === "]" || char === "}") {
        const opened = stack.pop();
        if (opened === undefined || "([{".indexOf(opened) !== ")]}".indexOf(char)) this.fail();
        if (stack.length === 0) {
          if (char !== close) this.fail();
          return;
        }
      }
    }
    this.fail();
  }

  /**
   * Steps over an expression up to the comma or closing bracket that ends it.
   * Strings and comments are passed over whole, as blank() and balanced() do:
   * a comma in `p => p.value // , "b": 2` is the comment's, and the property
   * after the arrow function is the one on the next line.
   */
  expressionEnd(): void {
    const stack: string[] = [];
    while (this.pos < this.text.length) {
      const char = this.peek();
      if (char === '"' || char === "'" || char === "`") {
        this.skipQuoted(char);
        continue;
      }
      if (char === "/" && (this.peek(1) === "/" || this.peek(1) === "*")) {
        this.blank();
        continue;
      }
      if ((char === "," || char === "}" || char === "]" || char === ")") && stack.length === 0) return;
      this.pos += 1;
      if (char === "(" || char === "[" || char === "{") stack.push(char);
      else if (char === ")" || char === "]" || char === "}") stack.pop();
    }
  }

  skipQuoted(quote: string): void {
    this.pos += 1;
    while (this.pos < this.text.length) {
      const char = this.peek();
      this.pos += 1;
      if (char === "\\") this.pos += 1;
      else if (char === quote) return;
    }
    this.fail();
  }
}

/** The noise a block's value may be wrapped in: a nested fence, a BOM, an assignment before it. */
function unwrap(source: string): string {
  let text = source.replace(/^\uFEFF/, "").trim();
  // A code fence the model put inside the block: ```json … ```. Found by
  // looking at the first and the last line rather than by a pattern over the
  // whole text: a pattern that can end anywhere backtracks over a long run of
  // backticks once for every place it could start (blocks/localFixCost.test.ts).
  if (/^(`{3,}|~{3,})/.test(text)) {
    const lineEnd = text.indexOf("\n");
    if (lineEnd >= 0) text = text.slice(lineEnd + 1);
  }
  text = withoutClosingFence(text).trim();
  // option = { … }, const option = { … }, export default { … }.
  text = text.replace(/^(?:export\s+default\s+|(?:(?:const|let|var)\s+)?[A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)*\s*=(?!=)\s*)/, "");
  return text;
}

/** text without a fence of three or more backticks or tildes at its end, and the line break before it. */
function withoutClosingFence(text: string): string {
  const trimmed = text.trimEnd();
  const mark = trimmed[trimmed.length - 1];
  if (mark !== "`" && mark !== "~") return text;
  let start = trimmed.length - 1;
  while (start > 0 && trimmed[start - 1] === mark) start -= 1;
  if (trimmed.length - start < 3) return text;
  return trimmed.slice(0, trimmed[start - 1] === "\n" ? start - 1 : start);
}

/**
 * tolerantJSON reads a block written as JavaScript-flavoured JSON and returns
 * it as JSON text, or null when it cannot be read without guessing. Valid
 * JSON comes back as it was parsed: the caller tries the block as written
 * first, and only asks here when that failed. read says what the block holds:
 * a chart's option, or a table's rows, in which no code is ever dropped.
 */
export function tolerantJSON(source: string, read: TolerantRead = "option"): string | null {
  const reader = new Reader(unwrap(source), read);
  try {
    const value = reader.value(0);
    if (isCode(value)) return null;
    reader.blank();
    if (reader.peek() === ";") {
      reader.pos += 1;
      reader.blank();
      // The call that usually follows an option in an example: myChart.setOption(option);
      const rest = /^[A-Za-z_$][\w$.]*\.setOption\(\s*[A-Za-z_$][\w$]*\s*\)\s*(?:;\s*)?$/.exec(reader.text.slice(reader.pos));
      if (rest) reader.pos += rest[0].length;
    }
    reader.blank();
    if (reader.peek() !== "") return null;
    return JSON.stringify(value);
  } catch (cause) {
    if (cause instanceof Unreadable || cause instanceof RangeError) return null;
    throw cause;
  }
}
