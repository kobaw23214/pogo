import { computed } from "vue";

/**
 * Output drawn the way an IDE's console draws it (ui-details 51, 52): a build's
 * and a running service's. The colours a program asks for with escape codes
 * are drawn in the skin's sixteen (--pg-ansi-*); a line that asks for none is
 * coloured by what it says: its time and level, its thread and logger, an
 * exception and the frames of its stack, a build's or a test run's result, a
 * file and line.
 *
 * Everything stays text. A line becomes spans of text with class names, which
 * the page prints with {{ }} (LogLines.vue), never as markup: whatever a
 * program prints is shown as the characters it is.
 *
 * A long output is read as it grows (createLog): what was read is kept, a page
 * that adds lines reads only those, and a line is coloured when it is drawn.
 * Every pattern is anchored or bounded, so a line costs its length.
 */

/** Where a line points: a file, its line and column. */
export interface LogPlace { readonly file: string; readonly line: number; readonly column?: number }
/** A run of a line in one style. `cls` is the class names, "" for none. */
export interface LogSpan { readonly text: string; readonly cls: string; readonly masked?: true; readonly place?: LogPlace }
/** A line as drawn: `text` is what is copied and searched; `id` stays with the line while the output grows. */
export interface LogLine { readonly id: number; readonly text: string; readonly spans: readonly LogSpan[] }

// ── escape codes ──────────────────────────────────────────────────────────────
// What the codes have set is one number: the foreground and background (0-15, 16
// for none) and the flags above them.
const NONE = 16;
const BOLD = 1, FAINT = 2, ITALIC = 4, UNDERLINE = 8, INVERSE = 16, STRIKE = 32;
const pack = (fg: number, bg: number, flags: number) => fg | (bg << 5) | (flags << 10);
const PLAIN = pack(NONE, NONE, 0);

/**
 * Which of the sixteen a colour is nearest to in kind: grey, or its hue, and
 * the light one when it is light. A 256-colour or a 24-bit colour is drawn in
 * the skin's sixteen, not as given: an exact colour is unreadable on one skin
 * or another, and the sixteen are made to read on all of them.
 */
export function nearestAnsi(r: number, g: number, b: number): number {
  const max = Math.max(r, g, b), min = Math.min(r, g, b), light = (max + min) / 510;
  if (max - min < 48) return light >= 0.85 ? 15 : light >= 0.55 ? 7 : 8;
  const d = max - min;
  const sixth = max === r ? ((g - b) / d + 6) % 6 : max === g ? (b - r) / d + 2 : (r - g) / d + 4;
  const hue = sixth * 60;
  const base = hue < 25 || hue >= 345 ? 1 : hue < 90 ? 3 : hue < 150 ? 2 : hue < 210 ? 6 : hue < 270 ? 4 : 5;
  return light > 0.45 ? base + 8 : base;
}

function from256(n: number): number {
  if (!Number.isInteger(n) || n < 0 || n > 255) return -1;
  if (n < 16) return n;
  if (n >= 232) { const v = 8 + (n - 232) * 10; return nearestAnsi(v, v, v); }
  const i = n - 16, level = (k: number) => (k ? 55 + k * 40 : 0);
  return nearestAnsi(level(Math.floor(i / 36)), level(Math.floor(i / 6) % 6), level(i % 6));
}

const number = (part: string | undefined) => (part ? (/^\d{1,6}$/.test(part) ? Number(part) : -1) : 0);
const channel = (part: string | undefined) => { const n = number(part); return n >= 0 && n <= 255 ? n : -1; };

/** A colour after 38, 48 or 58: which of the sixteen, and how many parameters it took. */
function extended(list: readonly string[], at: number): [color: number, used: number] {
  const mode = number(list[at]);
  if (mode === 5) return [from256(number(list[at + 1])), 2];
  if (mode === 2) {
    const r = channel(list[at + 1]), g = channel(list[at + 2]), b = channel(list[at + 3]);
    return [r < 0 || g < 0 || b < 0 ? -1 : nearestAnsi(r, g, b), 4];
  }
  return [-1, list.length - at];
}

/** What a "CSI … m" does to what is set. */
function applySgr(state: number, params: string): number {
  let fg = state & 31, bg = (state >> 5) & 31, flags = state >> 10;
  const list = params.split(";");
  for (let i = 0; i < list.length; i++) {
    const part = list[i];
    const sub = part.includes(":") ? part.split(":") : undefined;
    const code = number(sub ? sub[0] : part);
    if (code === 38 || code === 48 || code === 58) {
      let color: number;
      if (sub) {
        // 38:2:<colour space>:r:g:b, or without the colour space; 38:5:n.
        const args = sub.slice(1);
        if (number(args[0]) === 2 && args.length >= 5) args.splice(1, 1);
        color = extended(args, 0)[0];
      } else {
        const [found, used] = extended(list, i + 1);
        color = found; i += used;
      }
      if (color >= 0 && code === 38) fg = color;
      else if (color >= 0 && code === 48) bg = color;
      continue;
    }
    if (code === 0) { fg = NONE; bg = NONE; flags = 0; }
    else if (code === 1) flags |= BOLD;
    else if (code === 2) flags |= FAINT;
    else if (code === 3) flags |= ITALIC;
    else if (code === 4) flags = sub && number(sub[1]) === 0 ? flags & ~UNDERLINE : flags | UNDERLINE;
    else if (code === 7) flags |= INVERSE;
    else if (code === 9) flags |= STRIKE;
    else if (code === 21) flags |= UNDERLINE;
    else if (code === 22) flags &= ~(BOLD | FAINT);
    else if (code === 23) flags &= ~ITALIC;
    else if (code === 24) flags &= ~UNDERLINE;
    else if (code === 27) flags &= ~INVERSE;
    else if (code === 29) flags &= ~STRIKE;
    else if (code >= 30 && code <= 37) fg = code - 30;
    else if (code === 39) fg = NONE;
    else if (code >= 40 && code <= 47) bg = code - 40;
    else if (code === 49) bg = NONE;
    else if (code >= 90 && code <= 97) fg = code - 82;
    else if (code >= 100 && code <= 107) bg = code - 92;
    // Blinking, hiding, fonts, overlines: not drawn.
  }
  return pack(fg, bg, flags);
}

const classes = new Map<number, string>();
/** The class names for what the codes have set. */
function classOf(state: number): string {
  if (state === PLAIN) return "";
  const known = classes.get(state);
  if (known !== undefined) return known;
  const fg = state & 31, bg = (state >> 5) & 31, flags = state >> 10;
  const parts: string[] = [];
  if (bg !== NONE) {
    // A word on a colour of its own (a badge): black, white or none is the skin's strongest text there.
    parts.push(`a-b${bg}`, fg === NONE || fg === 0 || fg === 7 || fg === 8 || fg === 15 ? "a-on" : `a-f${fg}`);
  } else if (fg !== NONE) parts.push(`a-f${fg}`);
  if (flags & BOLD) parts.push("b");
  if (flags & FAINT && fg === NONE && bg === NONE) parts.push("a-dim");
  if (flags & ITALIC) parts.push("a-i");
  if (flags & UNDERLINE) parts.push(flags & STRIKE ? "a-us" : "a-u");
  else if (flags & STRIKE) parts.push("a-s");
  if (flags & INVERSE) parts.push("a-inv");
  const cls = parts.join(" ");
  classes.set(state, cls);
  return cls;
}

// Anything but text: the escape character, the 8-bit CSI, and the controls but the tab.
// eslint-disable-next-line no-control-regex
const CONTROL = /[\u0000-\u0008\u000b-\u001f\u007f\u009b]/;
// eslint-disable-next-line no-control-regex
const CONTROLS = /[\u0000-\u0008\u000b-\u001f\u007f\u009b]/g;
const SGR = /^[\d;:]*$/;

/** A line that has more in it than text, a CRLF's carriage return aside. */
function needsReading(raw: string): boolean {
  if (!CONTROL.test(raw)) return false;
  const last = raw.length - 1;
  return raw.charCodeAt(last) !== 13 || CONTROL.test(raw.slice(0, last));
}

// What escapeAt found: where reading goes on, and an SGR's parameters or an erase.
let escNext = 0, escSgr: string | undefined, escErase = false;
/** The escape sequence at `at`: CSI, a string (OSC, DCS, …) up to BEL or ST, or a short one. */
function escapeAt(raw: string, at: number): void {
  escSgr = undefined; escErase = false;
  const n = raw.length;
  let p: number;
  if (raw.charCodeAt(at) === 0x9b) p = at + 1;
  else {
    const kind = raw.charCodeAt(at + 1);
    if (kind === 0x5b) p = at + 2;
    else if (kind === 0x5d || kind === 0x50 || kind === 0x58 || kind === 0x5e || kind === 0x5f) {
      // A title, a link's address (OSC 8: its words stay), a device string: nothing to draw.
      for (p = at + 2; p < n; p++) {
        const c = raw.charCodeAt(p);
        if (c === 0x07) { escNext = p + 1; return; }
        if (c === 0x1b && raw.charCodeAt(p + 1) === 0x5c) { escNext = p + 2; return; }
      }
      escNext = n;
      return;
    } else if (kind >= 0x20 && kind <= 0x2f) {
      // A character set and the like: ESC ( B.
      p = at + 2;
      while (p < n && raw.charCodeAt(p) >= 0x20 && raw.charCodeAt(p) <= 0x2f) p++;
      escNext = Math.min(n, p + 1);
      return;
    } else {
      escNext = Math.min(n, at + 2);
      return;
    }
  }
  const from = p;
  while (p < n) { const c = raw.charCodeAt(p); if (c < 0x30 || c > 0x3f) break; p++; }
  const params = raw.slice(from, p);
  while (p < n) { const c = raw.charCodeAt(p); if (c < 0x20 || c > 0x2f) break; p++; }
  if (p >= n) { escNext = n; return; }
  const final = raw.charCodeAt(p);
  if (final < 0x40 || final > 0x7e) { escNext = p; return; }
  escNext = p + 1;
  if (final === 0x6d && SGR.test(params)) escSgr = params;
  else if (final === 0x4b && (params === "" || params === "0" || params === "2")) escErase = true;
}

interface Read { plain: string; spans: LogSpan[]; styled: boolean; end: number }
/**
 * A line as a terminal leaves it: its codes applied and taken out, a carriage
 * return before the end writing what follows over the line, controls dropped.
 */
function readLine(raw: string, start: number): Read {
  const spans: LogSpan[] = [];
  const n = raw.length;
  let state = start, text = "", i = 0, over = false;
  const flush = () => {
    if (!text) return;
    const cls = classOf(state), last = spans[spans.length - 1];
    if (last && last.cls === cls) spans[spans.length - 1] = { text: last.text + text, cls };
    else spans.push({ text, cls });
    text = "";
  };
  const write = (more: string) => {
    if (over) { spans.length = 0; text = ""; over = false; }
    text += more;
  };
  while (i < n) {
    CONTROLS.lastIndex = i;
    const found = CONTROLS.exec(raw);
    const at = found ? found.index : n;
    if (at > i) write(raw.slice(i, at));
    if (at >= n) break;
    const code = raw.charCodeAt(at);
    if (code === 0x1b || code === 0x9b) {
      escapeAt(raw, at);
      i = escNext;
      if (escSgr !== undefined) {
        const next = applySgr(state, escSgr);
        if (next !== state) { flush(); state = next; }
      } else if (escErase && (over || at === 0)) { spans.length = 0; text = ""; }
    } else if (code === 0x0d) {
      if (at + 1 < n) { flush(); over = true; }
      i = at + 1;
    } else {
      if (code === 0x08 && text) text = text.slice(0, -1);
      i = at + 1;
    }
  }
  flush();
  let plain = "", styled = false;
  for (const span of spans) { plain += span.text; if (span.cls) styled = true; }
  return { plain, spans, styled, end: state };
}

/** A whole output as plain text, for copying and keeping: no codes, carriage returns done. */
export function plainLog(text: string): string {
  if (!CONTROL.test(text)) return text;
  const lines = text.split("\n");
  let state = PLAIN;
  for (let i = 0; i < lines.length; i++) {
    const raw = lines[i];
    if (needsReading(raw)) { const read = readLine(raw, state); lines[i] = read.plain; state = read.end; }
    else if (raw.endsWith("\r")) lines[i] = raw.slice(0, -1);
  }
  return lines.join("\n");
}

// ── what a line says ──────────────────────────────────────────────────────────
// The class names a line's words are given; LogLines.vue colours them.
const ERR = "c-err", ERR_B = "c-err b", WARN = "c-warn", WARN_B = "c-warn b", OK_B = "c-ok b", DIM = "c-dim", META = "c-meta", TIME = "c-time", PATH = "c-path", HEAD_B = "b";
type Mark = [from: number, to: number, cls: string, place?: LogPlace];
type Level = "error" | "warn" | "info" | "debug";
const LEVEL_CLASS: Record<Level, string> = { error: ERR_B, warn: WARN_B, info: "", debug: DIM };
const TONE: Record<Level, string> = { error: ERR, warn: WARN, info: "", debug: DIM };

/** How much of a line the patterns look at; the rest is drawn in the line's colour. */
const HEAD = 4000;

const LEVELS: Record<string, Level> = {
  TRACE: "debug", DEBUG: "debug", FINE: "debug", FINER: "debug", FINEST: "debug", VERBOSE: "debug",
  INFO: "info", NOTICE: "info", CONFIG: "info",
  WARN: "warn", WARNING: "warn", DEPRECATION: "warn",
  ERROR: "error", ERR: "error", FATAL: "error", SEVERE: "error", CRITICAL: "error", CRIT: "error", ALERT: "error", EMERG: "error", PANIC: "error",
};
const LEVEL_WORD = /\b(TRACE|DEBUG|FINEST|FINER|FINE|VERBOSE|INFO|NOTICE|CONFIG|WARNING|WARN|DEPRECATION|ERROR|ERR|FATAL|SEVERE|CRITICAL|CRIT|ALERT|EMERG|PANIC)\b/g;
const BEFORE_LEVEL = " \t[|(<\"'{";
const AFTER_LEVEL = " \t]|):,>\"'}";

/** The level word nearest the start, standing as a word of its own (with its brackets and a colon). */
function levelIn(t: string, from: number, limit: number): [from: number, to: number, level: Level] | null {
  // Only the start of a long line is looked at.
  const s0 = t.length > limit + 16 ? t.slice(0, limit + 16) : t;
  LEVEL_WORD.lastIndex = from;
  for (let m = LEVEL_WORD.exec(s0); m && m.index < limit; m = LEVEL_WORD.exec(s0)) {
    const s = m.index, e = s + m[0].length;
    if ((s > 0 && !BEFORE_LEVEL.includes(t[s - 1])) || (e < t.length && !AFTER_LEVEL.includes(t[e]))) continue;
    let a = s, b = e;
    if (t[s - 1] === "[" && t[e] === "]") { a--; b++; }
    if (t[b] === ":") b++;
    return [a, b, LEVELS[m[1]]];
  }
  return null;
}

// Times at the start of a line, bracketed or not: ISO and its neighbours, Go's, a clock, Java's util logging, syslog, an access log.
const TIME_AT = /\[?(?:\d{4}-\d{2}-\d{2}(?:[T ]\d{2}:\d{2}(?::\d{2}(?:[.,]\d{1,9})?)?)?(?:Z|[+-]\d{2}:?\d{2}| [+-]\d{4})?|\d{4}\/\d{2}\/\d{2} \d{2}:\d{2}:\d{2}(?:\.\d{1,9})?|\d{2}:\d{2}:\d{2}(?:[.,]\d{1,9})?|[A-Z][a-z]{2} \d{1,2}, \d{4},? \d{1,2}:\d{2}:\d{2}(?: [AP]M)?|[A-Z][a-z]{2} [ \d]\d \d{2}:\d{2}:\d{2}|\d{2}\/[A-Z][a-z]{2}\/\d{4}[: ]\d{2}:\d{2}:\d{2}(?: [+-]\d{4})?)\]?(?=[\s,|:\]]|$)/y;
// What may stand between a line's start and its level when there is no time: brackets, numbers, dashes ([main] ERROR, [Nest] 1  - 12/4/2026, 10:21:37 AM   ERROR).
const PREFIX = /^(?:\[[^\]]{0,80}\]|[\d\s\-:.,/|#]|AM|PM)*$/;
const SPRING_PID = /[ \t]+\d+[ \t]+---[ \t]+/y;
const BRACKET = /[ \t]*\[[^\]\n]{0,100}\]/y;
const LOGGER = /[ \t]*(\S{1,160})[ \t]+[:-][ \t]/y;
const PY_LOGGER = /[\w.-]{1,100}:/y;
const LOGFMT_TIME = /(?:time|ts|timestamp)=(?:"[^"]{1,60}"|\S{1,60})/y;
const LOGFMT_LEVEL = /\b(?:level|lvl|severity)=("?)([A-Za-z]{3,8})\1(?=\s|$)/g;
const JSON_LEVEL = /"(?:level|severity|lvl)"\s?:\s?(?:"([A-Za-z]{3,8})"|(\d{2})\b)/g;
const NUMERIC_LEVEL: Record<string, Level> = { "10": "debug", "20": "debug", "30": "info", "40": "warn", "50": "error", "60": "error" };

/** After a level: a Spring pid and "---", threads in brackets, a logger and its separator, all set back. */
function metaAfter(t: string, at: number): number {
  if (t[at - 1] === ":") { PY_LOGGER.lastIndex = at; if (PY_LOGGER.exec(t)) return PY_LOGGER.lastIndex; }
  let p = at, framed = false;
  SPRING_PID.lastIndex = p;
  if (SPRING_PID.exec(t)) { p = SPRING_PID.lastIndex; framed = true; }
  for (let k = 0; k < 4; k++) {
    BRACKET.lastIndex = p;
    if (!BRACKET.exec(t)) break;
    p = BRACKET.lastIndex; framed = true;
  }
  LOGGER.lastIndex = p;
  const logger = LOGGER.exec(t);
  if (logger && (framed || /[./]/.test(logger[1]))) p = LOGGER.lastIndex;
  return p;
}

/** A log line's start: its time, its level, the thread and logger around it. The line's colour, from its level. */
function logLine(t: string, marks: Mark[]): string {
  let p = 0, timed = false;
  TIME_AT.lastIndex = 0;
  const time = TIME_AT.exec(t);
  if (time) { marks.push([0, time[0].length, TIME]); p = time[0].length; timed = true; }
  else {
    LOGFMT_TIME.lastIndex = 0;
    if (LOGFMT_TIME.exec(t)) { marks.push([0, LOGFMT_TIME.lastIndex, TIME]); p = LOGFMT_TIME.lastIndex; timed = true; }
  }
  const limit = Math.min(t.length, p + 120);
  const level = levelIn(t, p, limit);
  if (level) {
    const [s, e, kind] = level;
    const before = t.slice(p, s);
    if (timed ? before.length <= 80 : PREFIX.test(before)) {
      if (before.trim()) marks.push([p, s, META]);
      marks.push([s, e, LEVEL_CLASS[kind]]);
      const end = metaAfter(t, e);
      if (end > e) marks.push([e, end, META]);
      return TONE[kind];
    }
  }
  // key=value (Go's slog, logrus) and JSON lines (zap, pino, logstash) say their level as a field.
  LOGFMT_LEVEL.lastIndex = p;
  const field = LOGFMT_LEVEL.exec(t);
  if (field && field.index < limit) {
    const kind = LEVELS[field[2].toUpperCase()];
    if (kind) { marks.push([field.index, field.index + field[0].length, LEVEL_CLASS[kind]]); return TONE[kind]; }
  }
  if (t[p] === "{") {
    JSON_LEVEL.lastIndex = p;
    const json = JSON_LEVEL.exec(t);
    if (json && json.index < p + 200) {
      const kind = json[1] ? LEVELS[json[1].toUpperCase()] : NUMERIC_LEVEL[json[2]];
      if (kind) { marks.push([json.index, json.index + json[0].length, LEVEL_CLASS[kind]]); return TONE[kind]; }
    }
  }
  return "";
}

// An exception's name where a line starts with it: dotted or not, ending as names of exceptions end, with ": " or nothing after it.
const EXCEPTION = /(?:[A-Za-z_$][\w$]*\.)*[A-Z][\w$]*(?:Error|Exception|Throwable|Failure|Fault|Warning|Interrupt|Exit)(?:\$[\w$]+)?(?: \[[\w-]{1,60}\])?(?=: |:$|$)|(?:Error|Exception)(?: \[[\w-]{1,60}\])?(?=: |:$)/y;
/** An exception's name at `at`: set apart, red, or yellow for a warning. Its message takes the same colour. */
function exceptionAt(t: string, at: number, marks: Mark[]): string | null {
  EXCEPTION.lastIndex = at;
  const m = EXCEPTION.exec(t);
  if (!m) return null;
  const warning = /Warning(?:\$[\w$]+)?(?: \[|$)/.test(m[0]);
  marks.push([at, at + m[0].length, warning ? WARN_B : ERR_B]);
  return warning ? WARN : ERR;
}

// Frames that are not the program's own: the JDK, the usual libraries, Node's own, Python's and Go's.
const JAVA_LIBRARY = /^(?:java|javax|jdk|sun|com\.sun|jakarta|kotlin|kotlinx|scala|groovy|org\.springframework|org\.apache|org\.hibernate|org\.junit|org\.eclipse|org\.jboss|org\.glassfish|org\.slf4j|org\.aspectj|org\.mybatis|org\.postgresql|org\.h2|org\.mockito|org\.gradle|org\.thymeleaf|org\.yaml|io\.netty|io\.undertow|io\.micrometer|io\.grpc|io\.reactivex|reactor|ch\.qos|com\.fasterxml|com\.zaxxer|com\.mysql|com\.google|com\.alibaba|net\.bytebuddy|okhttp3|retrofit2|feign|freemarker)\.|^\$Proxy|^<generated>/;
const OTHER_LIBRARY = /^node:|^internal\/|node_modules\/|site-packages\/|dist-packages\/|\/lib\/python\d|^<frozen |\/usr\/local\/go\/src\/|\/go\/pkg\/mod\/|^<anonymous>$|^index \d+$|^native$/;

/** "file:line:column", "file:line", as one place. */
function placeOf(where: string): LogPlace | undefined {
  const m = /^(.*?):(\d{1,7})(?::(\d{1,6}))?$/.exec(where);
  if (!m || !m[1]) return undefined;
  return m[3] ? { file: m[1].replace(/^file:\/\//, ""), line: Number(m[2]), column: Number(m[3]) } : { file: m[1].replace(/^file:\/\//, ""), line: Number(m[2]) };
}

/** A frame of a Java or a JavaScript stack, `at` past "at ": set back; where it is in the program's own code, its place stands out. */
function frame(t: string, at: number, marks: Mark[]): string {
  const open = t.indexOf("(", at);
  const name = open > at ? t.slice(at, open) : "";
  if (name && !name.includes(" ")) {
    // at com.example.Shop.pay(Shop.java:42) ~[classes/:na], at java.base/java.lang.Thread.run(Thread.java:1583)
    const close = t.indexOf(")", open);
    if (close < 0) return DIM;
    const where = t.slice(open + 1, close), qualified = name.slice(name.lastIndexOf("/") + 1);
    const place = placeOf(where);
    const own = !!place && !JAVA_LIBRARY.test(qualified);
    // The file a Java frame names lies in its class's package: com.example.Shop.pay → com/example/Shop.java.
    const pkg = qualified.split(".").slice(0, -2).join("/");
    if (close > open + 1) marks.push([open + 1, close, own ? PATH : DIM, own && place ? { ...place, file: pkg ? `${pkg}/${place.file}` : place.file } : undefined]);
    return DIM;
  }
  // at fn (/app/server.js:12:11), at /app/server.js:12:11, at async Promise.all (index 0)
  let end = t.length;
  while (end > at && t[end - 1] === " ") end--;
  let from = at;
  if (t[end - 1] === ")") {
    const paren = t.lastIndexOf(" (", end);
    if (paren < at) return DIM;
    from = paren + 2; end--;
  } else if (t.startsWith("async ", from)) from += 6;
  const where = t.slice(from, end), place = placeOf(where);
  const own = !!place && !OTHER_LIBRARY.test(where);
  if (end > from) marks.push([from, end, own ? PATH : DIM, own ? place : undefined]);
  return DIM;
}

const OMITTED = /^\s+\.\.\. \d+ (?:more|common frames omitted)\s*$/;
const PY_FRAME = /^\s+File "([^"]{1,500})", line (\d{1,7})/;
const GO_PLACE = /^\t(\S{1,500}\.go):(\d{1,7})(?: \+0x[0-9a-f]+)?\s*$/;
const GOROUTINE = /^goroutine \d+ \[[^\]]{1,80}\]:$/;
const CARET = /^\s*[\^~]+\s*$/;
const MAVEN = /^\[(INFO|WARNING|WARN|ERROR|DEBUG|FATAL)\]( |$)/;
const JAVAC = /^(\S.{0,500}?\.(?:java|kt|scala|groovy)):(\d{1,7}): (error|warning|错误|警告|note|注): /;
const KOTLIN = /^([ew]): (?:file:\/\/)?(\S{1,500}?\.kts?):(\d{1,7}):(\d{1,6}) /;
const TSC = /^(\S{1,500}?\.(?:ts|tsx|mts|cts|js|jsx|mjs|cjs|vue))(?:\((\d{1,7}),(\d{1,6})\)|:(\d{1,7}):(\d{1,6})) ?(?::|-) (error|warning) (TS\d+)?/;
const LEAD_PATH = /^(\.{0,2}\/?[\w.\-/@+~]{0,500}?\.(?:go|py|java|kt|js|mjs|cjs|ts|tsx|rb|rs|c|cc|cpp|h|cs|php|swift)):(\d{1,7})(?::(\d{1,6}))?:(?= |$)/;
const LEVEL_AFTER_PATH = /^ ?(error|warning|note|fatal error|错误|警告)(?=:)/;
const GRADLE_TASK = /^> Task (\S+)(?: (FAILED|UP-TO-DATE|NO-SOURCE|SKIPPED|FROM-CACHE))?\s*$/;
const BUILD_RESULT = /\bBUILD (SUCCESS(?:FUL)?|FAILURE|FAILED)\b/;
const EXIT_CODE = /\bexit (?:code|status) ([1-9]\d{0,3})\b/;
const COUNTS = /\b(\d+) (failed|passed|errors?|failures?)\b/g;
const HTTP_STATUS = /"(?:GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS|CONNECT|TRACE) [^"]{0,2000}" ([1-5]\d\d)\b/;
const ACCESS = /^(\S{1,60}) - (\S{1,60}) (\[[^\]]{10,40}\])/;

/** Marks of words that say how something went, wherever they stand (builds, test runs, exit codes, access logs). */
function results(t: string, marks: Mark[]) {
  const build = t.includes("BUILD ") ? BUILD_RESULT.exec(t) : null;
  if (build) add(marks, [build.index, build.index + build[0].length, build[1].startsWith("SUCCESS") ? OK_B : ERR_B]);
  const exit = t.includes("exit ") ? EXIT_CODE.exec(t) : null;
  if (exit) add(marks, [exit.index, exit.index + exit[0].length, ERR_B]);
  if (/^(?:Tests?|Test Suites|Test Files|=+ )/.test(t)) {
    COUNTS.lastIndex = 0;
    for (let m = COUNTS.exec(t); m; m = COUNTS.exec(t)) {
      if (m[1] === "0") continue;
      add(marks, [m.index, m.index + m[0].length, m[2] === "passed" ? OK_B : ERR_B]);
    }
  }
  if (t.includes("\" ")) {
    const status = HTTP_STATUS.exec(t);
    if (status) {
      const code = status[1], from = status.index + status[0].length - 3;
      if (code[0] === "5" || code[0] === "4") add(marks, [from, from + 3, code[0] === "5" ? ERR_B : WARN_B]);
    }
  }
}

/** Adds a mark unless it overlaps one already there: the first word on a stretch of text wins. */
function add(marks: Mark[], mark: Mark): boolean {
  if (mark[1] <= mark[0] || marks.length >= 200) return false;
  for (const other of marks) if (mark[0] < other[1] && other[0] < mark[1]) return false;
  marks.push(mark);
  return true;
}

// A file with its line, anywhere in a line: Foo.java:42, main.go:15:9, index.ts(12,5), Foo.java:[15,9].
const PATH_TAIL = /\.(?:java|kts|kt|scala|groovy|go|pyx|py|mjs|cjs|jsx|js|mts|cts|tsx|ts|vue|svelte|rb|rs|cpp|cxx|cc|c|hpp|h|cs|php|swift|xml|yaml|yml|json|properties|toml|gradle|sql|html|htm|css|scss|sass|less|sh|bash|proto|tf)(?::(\d{1,7})(?::(\d{1,6}))?|\((\d{1,7})(?:,(\d{1,6}))?\)|:\[(\d{1,7})(?:,(\d{1,6}))?\])/g;
const PATH_STOP = " \t\"'`()[]{}<>,;:=|*?";

/** Every file and line in the stretches no other mark took. */
function places(t: string, marks: Mark[]) {
  if (!t.includes(".")) return;
  PATH_TAIL.lastIndex = 0;
  for (let m = PATH_TAIL.exec(t); m; m = PATH_TAIL.exec(t)) {
    let start = m.index;
    while (start > 0 && m.index - start < 400 && !PATH_STOP.includes(t[start - 1]) && t.charCodeAt(start - 1) > 32) start--;
    if (start === m.index) continue;
    const dot = m[0].search(/[:(]/);
    const line = Number(m[1] ?? m[3] ?? m[5]), column = m[2] ?? m[4] ?? m[6];
    const file = t.slice(start, m.index + dot);
    add(marks, [start, m.index + m[0].length, PATH, column ? { file, line, column: Number(column) } : { file, line }]);
  }
}

/** The colour of a line that has no colours of its own, and the marks of its words. */
function classify(t: string, prev: string, marks: Mark[]): string {
  if (!t) return "";
  let lead = 0;
  while (t[lead] === " " || t[lead] === "\t") lead++;

  // ── stacks ──
  if (lead > 0) {
    if (t.startsWith("at ", lead)) return frame(t, lead + 3, marks);
    if (t.startsWith("... ", lead) && OMITTED.test(t)) return DIM;
    if (t.startsWith("File \"", lead)) {
      // File "/app/main.py", line 10, in main: the file and "line 10" are its place.
      const m = PY_FRAME.exec(t);
      if (m) {
        const from = lead + 6, line = from + m[1].length + 3;
        const own = !OTHER_LIBRARY.test(m[1]), place = own ? { file: m[1], line: Number(m[2]) } : undefined;
        marks.push([from, from + m[1].length, own ? PATH : DIM, place], [line, line + 5 + m[2].length, own ? PATH : DIM, place]);
        return DIM;
      }
    }
    if (t.startsWith("Suppressed: ", lead)) { marks.push([lead, lead + 11, ERR]); return exceptionAt(t, lead + 12, marks) ?? ERR; }
    if (t[0] === "\t") {
      const m = GO_PLACE.exec(t);
      if (m) {
        const own = !OTHER_LIBRARY.test(m[1]);
        marks.push([1, 1 + m[1].length + 1 + m[2].length, own ? PATH : DIM, own ? { file: m[1], line: Number(m[2]) } : undefined]);
        return DIM;
      }
    }
    // pytest's "E   assert 1 == 2" stands at the start; "^^^^" under a line points at what failed.
  }
  if (CARET.test(t)) return ERR;
  // A Go stack: after "goroutine 1 [running]:" a function and its place, a line each.
  if (lead === 0 && (GOROUTINE.test(prev) || GO_PLACE.test(prev)) && (/\)$/.test(t) || t.startsWith("created by "))) return DIM;

  // ── exceptions ──
  if (t.startsWith("Caused by: ")) { marks.push([0, 10, ERR]); return exceptionAt(t, 11, marks) ?? ERR; }
  if (t.startsWith("Exception in thread \"")) {
    const close = t.indexOf("\" ", 21);
    if (close > 0) { marks.push([0, close + 1, ERR]); return exceptionAt(t, close + 2, marks) ?? ERR; }
  }
  if (t.startsWith("Traceback (most recent call last):")) return ERR_B;
  if (t.startsWith("During handling of the above exception") || t.startsWith("The above exception was the direct cause")) return ERR;
  if (t.startsWith("panic: ") || t.startsWith("fatal error: ")) { marks.push([0, t.indexOf(":") + 1, ERR_B]); return ERR; }
  if (GOROUTINE.test(t)) return DIM;
  if (lead === 0) {
    const exception = exceptionAt(t, 0, marks);
    if (exception) return exception;
  }

  // ── a build's and a test run's lines ──
  const maven = MAVEN.exec(t);
  if (maven) return mavenLine(t, maven, marks);
  const javac = JAVAC.exec(t);
  if (javac) {
    const kind = /error|错误/.test(javac[3]) ? "error" : /warning|警告/.test(javac[3]) ? "warn" : "info";
    marks.push([0, javac[1].length + 1 + javac[2].length, PATH, { file: javac[1], line: Number(javac[2]) }]);
    const at = javac[1].length + javac[2].length + 3;
    marks.push([at, at + javac[3].length, LEVEL_CLASS[kind]]);
    return TONE[kind];
  }
  const kotlin = KOTLIN.exec(t);
  if (kotlin) {
    const kind = kotlin[1] === "e" ? "error" : "warn";
    marks.push([0, 2, LEVEL_CLASS[kind]]);
    const from = t.indexOf(kotlin[2]);
    marks.push([from, from + kotlin[2].length + kotlin[3].length + kotlin[4].length + 2, PATH, { file: kotlin[2], line: Number(kotlin[3]), column: Number(kotlin[4]) }]);
    return TONE[kind];
  }
  const tsc = TSC.exec(t);
  if (tsc) {
    const kind = tsc[6] === "error" ? "error" : "warn";
    const placeEnd = t.indexOf(tsc[6], tsc[1].length) - 1;
    const line = Number(tsc[2] ?? tsc[4]), column = Number(tsc[3] ?? tsc[5]);
    marks.push([0, t.slice(0, placeEnd).replace(/[ :-]+$/, "").length, PATH, { file: tsc[1], line, column }]);
    const at = t.indexOf(tsc[6], placeEnd);
    marks.push([at, at + tsc[6].length + (tsc[7] ? tsc[7].length + 1 : 0), LEVEL_CLASS[kind]]);
    return TONE[kind];
  }
  const lead2 = LEAD_PATH.exec(t);
  if (lead2) {
    // file:line: what — Go's compiler and vet, pytest, Python's warnings, gcc.
    const end = lead2[0].length;
    marks.push([0, end - 1, PATH, lead2[3] ? { file: lead2[1], line: Number(lead2[2]), column: Number(lead2[3]) } : { file: lead2[1], line: Number(lead2[2]) }]);
    const rest = t.slice(end);
    const level = LEVEL_AFTER_PATH.exec(rest);
    if (level) {
      const kind = /error|错误/.test(level[1]) ? "error" : /warning|警告/.test(level[1]) ? "warn" : "info";
      const at = end + rest.indexOf(level[1]);
      marks.push([at, at + level[1].length, LEVEL_CLASS[kind]]);
      return TONE[kind];
    }
    const exception = exceptionAt(t, end + 1, marks);
    if (exception) return exception;
    // Go's compiler says nothing but where and what.
    return lead2[1].endsWith(".go") && lead2[3] ? ERR : "";
  }
  if (/^# [\w.\-/@]{1,300}$/.test(t)) return HEAD_B;
  if (t.startsWith("--- FAIL: ")) { marks.push([0, 9, ERR_B]); return ""; }
  if (t.startsWith("--- PASS: ")) { marks.push([0, 9, OK_B]); return ""; }
  if (t.startsWith("--- SKIP: ")) { marks.push([0, 9, WARN_B]); return ""; }
  if (/^=== (?:RUN|PAUSE|CONT|NAME) /.test(t)) return DIM;
  if (t === "FAIL" || t === "PASS") return t === "FAIL" ? ERR_B : OK_B;
  if (/^FAIL[\t ]+\S/.test(t)) { marks.push([0, 4, ERR_B]); return ""; }
  if (/^ok[\t ]+\S/.test(t)) { marks.push([0, 2, OK_B]); return DIM; }
  if (/^\?[\t ]+\S+[\t ]+\[no test files\]$/.test(t)) return DIM;
  if (/^exit status \d+$/.test(t)) return ERR;
  const task = GRADLE_TASK.exec(t);
  if (task) {
    marks.push([0, 6, DIM], [7, 7 + task[1].length, HEAD_B]);
    if (task[2]) marks.push([8 + task[1].length, 8 + task[1].length + task[2].length, task[2] === "FAILED" ? ERR_B : DIM]);
    return "";
  }
  if (t.startsWith("FAILURE: ")) { marks.push([0, 8, ERR_B]); return ERR; }
  if (/^\* (?:What went wrong|Try|Exception is|Where|Get more help at)/.test(t)) return HEAD_B;
  if (/^\d+ actionable tasks?: /.test(t)) return DIM;
  if (/^[^ ]+ > .+ (FAILED|PASSED|SKIPPED)$/.test(t)) {
    const word = /(FAILED|PASSED|SKIPPED)$/.exec(t)!;
    marks.push([word.index, t.length, word[1] === "FAILED" ? ERR_B : word[1] === "PASSED" ? OK_B : WARN_B]);
    return "";
  }
  // pytest
  if (/^E(?: |$)/.test(t)) return ERR;
  if (/^={3,} .* ={3,}$/.test(t)) return /\b(?:failed|errors?|FAILURES|ERRORS)\b/.test(t) ? ERR_B : /\bpassed\b/.test(t) ? OK_B : HEAD_B;
  if (/^_{3,} .* _{3,}$/.test(t)) return ERR_B;
  if (/^(?:FAILED|ERROR) \S/.test(t)) { marks.push([0, t.indexOf(" "), ERR_B]); return ""; }
  const verdict = / (PASSED|FAILED|ERROR|SKIPPED|XFAIL|XPASS)(?: +\[ *\d{1,3}%\])?$/.exec(t);
  if (verdict && t.includes("::")) { marks.push([verdict.index + 1, verdict.index + 1 + verdict[1].length, verdict[1] === "PASSED" ? OK_B : verdict[1] === "FAILED" || verdict[1] === "ERROR" ? ERR_B : WARN_B]); return ""; }
  // Jest
  const jest = /^ ?(PASS|FAIL) +\S/.exec(t);
  if (jest) { const at = t.indexOf(jest[1]); marks.push([at, at + 4, jest[1] === "PASS" ? OK_B : ERR_B]); return ""; }
  // npm, pnpm, yarn, pip, ESLint, and what tools print a mark for
  const npm = /^npm (ERR!|error|WARN|warn|notice)(?= |$)/.exec(t);
  if (npm) {
    const kind = /^(?:ERR!|error)$/.test(npm[1]) ? "error" : /^(?:WARN|warn)$/.test(npm[1]) ? "warn" : "debug";
    marks.push([0, npm[0].length, LEVEL_CLASS[kind]]);
    return TONE[kind];
  }
  const pnpm = /^\s*(ERR_PNPM_[A-Z0-9_]{1,80})/.exec(t);
  if (pnpm) { const at = t.indexOf(pnpm[1]); marks.push([at, at + pnpm[1].length, ERR_B]); return ERR; }
  const word = /^(error|warning|success|info)(?= |:)/.exec(t);
  if (word) {
    const kind = word[1] === "error" ? "error" : word[1] === "warning" ? "warn" : "info";
    marks.push([0, word[1].length, word[1] === "success" ? OK_B : LEVEL_CLASS[kind]]);
    return TONE[kind];
  }
  const symbol = /^\s*(✓|✔|√|✗|✘|×|⨯|✖|⚠)/.exec(t);
  if (symbol) {
    const at = t.indexOf(symbol[1]), good = "✓✔√".includes(symbol[1]), warn = symbol[1] === "⚠";
    marks.push([at, at + symbol[1].length, good ? OK_B : warn ? WARN_B : ERR_B]);
    return good ? "" : warn ? WARN : ERR;
  }
  if (/^Successfully (?:installed|built|uninstalled|tagged) /.test(t)) { marks.push([0, t.indexOf(" ", 13), OK_B]); return ""; }
  if (t.startsWith("Requirement already satisfied: ")) return DIM;
  const eslint = /^\s+\d+:\d+\s+(error|warning)\s/.exec(t);
  if (eslint) { const at = t.indexOf(eslint[1]); marks.push([at, at + eslint[1].length, eslint[1] === "error" ? ERR_B : WARN_B]); return ""; }
  const access = ACCESS.exec(t);
  if (access && /^[\d.:a-f]+$/i.test(access[1])) { marks.push([0, access[0].length, META]); return ""; }

  // ── a log line ──
  return logLine(t, marks);
}

/** A Maven line: its level in brackets, then a build's headings, its result and what it downloads. */
function mavenLine(t: string, m: RegExpExecArray, marks: Mark[]): string {
  const kind = LEVELS[m[1]];
  const at = m[1].length + 2;
  marks.push([0, at, LEVEL_CLASS[kind]]);
  const rest = t.slice(at + 1);
  const from = at + 1;
  if (/^-{3} .+ -{3}$/.test(rest) || /^-+< .+ >-+$/.test(rest) || /^Building .+/.test(rest) || /^Reactor Summary/.test(rest)) { marks.push([from, t.length, HEAD_B]); return TONE[kind]; }
  if (/^-+(?:\[ [\w-]+ \]-+)?$/.test(rest)) return DIM;
  if (/^Download(?:ing|ed) from /.test(rest)) return DIM;
  const reactor = / (SUCCESS|FAILURE|SKIPPED) \[ *[\d.:]+ (?:s|ms|min|h)\]$/.exec(t);
  if (reactor) marks.push([reactor.index + 1, reactor.index + 1 + reactor[1].length, reactor[1] === "SUCCESS" ? OK_B : reactor[1] === "FAILURE" ? ERR_B : DIM]);
  const failed = /<<< (?:FAILURE|ERROR)!/.exec(t);
  if (failed) marks.push([failed.index, failed.index + failed[0].length, ERR_B]);
  const counts = /\b(Failures|Errors): ([1-9]\d*)/g;
  for (let c = counts.exec(t); c; c = counts.exec(t)) marks.push([c.index, c.index + c[0].length, ERR_B]);
  return TONE[kind];
}

/** The spans of a line with no colours of its own. */
function describe(text: string, prev: string): LogSpan[] {
  if (!text) return [];
  const t = text.length > HEAD ? text.slice(0, HEAD) : text;
  const marks: Mark[] = [];
  const base = classify(t, prev, marks);
  results(t, marks);
  places(t, marks);
  if (!marks.length) return [{ text, cls: base }];
  marks.sort((a, b) => a[0] - b[0]);
  const spans: LogSpan[] = [];
  let at = 0;
  const push = (to: number, cls: string, place?: LogPlace) => {
    if (to <= at) return;
    const piece = text.slice(at, to), last = spans[spans.length - 1];
    if (!place && last && !last.place && last.cls === cls) spans[spans.length - 1] = { text: last.text + piece, cls };
    else spans.push(place ? { text: piece, cls, place } : { text: piece, cls });
    at = to;
  };
  for (const [from, to, cls, place] of marks) {
    if (from < at) continue;
    push(from, base);
    push(to, cls, place);
  }
  push(text.length, base);
  return spans;
}

/** Where the platform hid a secret's value: said, and not passed off as the value. */
const MASK = /•{6,}/g;
function withMasks(spans: readonly LogSpan[], text: string): readonly LogSpan[] {
  if (!text.includes("••••••")) return spans;
  const out: LogSpan[] = [];
  for (const span of spans) {
    if (!span.text.includes("••••••")) { out.push(span); continue; }
    let at = 0;
    MASK.lastIndex = 0;
    for (let m = MASK.exec(span.text); m; m = MASK.exec(span.text)) {
      if (m.index > at) out.push({ text: span.text.slice(at, m.index), cls: span.cls });
      out.push({ text: m[0], cls: "masked", masked: true });
      at = m.index + m[0].length;
    }
    if (at < span.text.length) out.push({ text: span.text.slice(at), cls: span.cls });
  }
  return out;
}

// ── an output as it grows ─────────────────────────────────────────────────────
/** What a page draws of an output: how many lines, each as drawn, and as plain text. */
export interface LogView {
  readonly count: number;
  /** The id of the first line; a line's id is this and its index. */
  readonly firstId: number;
  line(index: number): LogLine;
  plain(index: number): string;
  lines(from: number, to?: number): LogLine[];
  /** The plain text of the lines from `from`, for copying. */
  text(from?: number, to?: number): string;
}

/**
 * An output read as it grows. `update` is given the whole text each time: when
 * it goes on from what was read, only what was added is read; when its head
 * was let go (the page keeps at most so much), the lines that are left are kept;
 * when lines were put above it (a log read from its end, read further back),
 * only those are read, and the others keep their ids; anything else is read
 * anew. Lines are coloured when they are asked for.
 */
export function createLog() {
  let fed = "", whole = 0;
  let raws: string[] = [], begins: number[] = [], reads: (Read | undefined)[] = [], cache: (LogLine | undefined)[] = [];
  let endState = PLAIN, firstId = 1;
  let tail = "", tailRead: Read | undefined, tailLine: LogLine | undefined, tailState = PLAIN;

  function clear() {
    firstId += raws.length + 1;
    raws = []; begins = []; reads = []; cache = [];
    endState = PLAIN; whole = 0; tail = ""; tailRead = undefined; tailLine = undefined;
  }
  function push(raw: string) {
    raws.push(raw); begins.push(endState); cache.push(undefined);
    if (needsReading(raw)) { const read = readLine(raw, endState); reads.push(read); endState = read.end; }
    else reads.push(undefined);
  }
  function take(text: string, from: number) {
    let p = from;
    for (let nl = text.indexOf("\n", p); nl >= 0; nl = text.indexOf("\n", p)) { push(text.slice(p, nl)); p = nl + 1; }
    whole = p;
    const rest = text.slice(p);
    if (rest !== tail || tailState !== endState) { tail = rest; tailState = endState; tailRead = needsReading(rest) ? readLine(rest, endState) : undefined; tailLine = undefined; }
  }
  /** Where the text goes on from a line already read: the index of that line and how much of the old text is kept. */
  function aligned(text: string): [index: number, kept: number] | null {
    const nl = text.indexOf("\n");
    if (nl < 0) return null;
    const first = text.slice(0, nl);
    let off = 0, tries = 0;
    for (let k = 0; k < raws.length; k++) {
      if (k > 0 && raws[k] === first) {
        const kept = fed.slice(off, whole);
        if (text.startsWith(kept)) return [k, kept.length];
        if (++tries >= 64) return null;
      }
      off += raws[k].length + 1;
    }
    return null;
  }
  /** Whole lines put above what was read. A colour they leave set would go on into the lines below: those are read anew. */
  function putAbove(head: string): boolean {
    if (!head.endsWith("\n")) return false;
    const added = head.slice(0, -1).split("\n"), addedBegins: number[] = [], addedReads: (Read | undefined)[] = [];
    let state = PLAIN;
    for (const raw of added) {
      addedBegins.push(state);
      if (needsReading(raw)) { const read = readLine(raw, state); addedReads.push(read); state = read.end; }
      else addedReads.push(undefined);
    }
    if (state !== (raws.length ? begins[0] : tailState)) return false;
    // The line that was first has one before it now, which may say how it reads.
    if (raws.length) cache[0] = undefined; else tailLine = undefined;
    raws = added.concat(raws); begins = addedBegins.concat(begins); reads = addedReads.concat(reads);
    cache = new Array<LogLine | undefined>(added.length).fill(undefined).concat(cache);
    firstId -= added.length; whole += head.length;
    return true;
  }
  function update(text: string): boolean {
    if (text === fed) return false;
    if (text.length >= whole && text.startsWith(whole === fed.length ? fed : fed.slice(0, whole))) take(text, whole);
    else if (fed && text.length > fed.length && text.endsWith(fed) && putAbove(text.slice(0, text.length - fed.length))) { /* read above */ }
    else {
      const found = whole ? aligned(text) : null;
      if (found) {
        const [k, kept] = found;
        raws.splice(0, k); begins.splice(0, k); reads.splice(0, k); cache.splice(0, k);
        firstId += k;
        whole = kept;
        tailLine = undefined;
        take(text, kept);
      } else { clear(); take(text, 0); }
    }
    fed = text;
    return true;
  }

  const count = () => raws.length + (tail ? 1 : 0);
  const unreturned = (raw: string) => (raw.endsWith("\r") ? raw.slice(0, -1) : raw);
  function plain(index: number): string {
    if (index === raws.length) return tailRead ? tailRead.plain : unreturned(tail);
    return reads[index]?.plain ?? unreturned(raws[index]);
  }
  function make(index: number, raw: string, read: Read | undefined, begin: number): LogLine {
    const id = firstId + index, prev = index > 0 ? plain(index - 1) : "";
    if (read) return { id, text: read.plain, spans: withMasks(read.styled ? read.spans : describe(read.plain, prev), read.plain) };
    const text = unreturned(raw);
    // A colour set on a line before goes on until it is reset.
    const carried = classOf(begin);
    return { id, text, spans: withMasks(carried ? (text ? [{ text, cls: carried }] : []) : describe(text, prev), text) };
  }
  function line(index: number): LogLine {
    if (index === raws.length) return (tailLine ??= make(index, tail, tailRead, tailState));
    return (cache[index] ??= make(index, raws[index], reads[index], begins[index]));
  }
  function view(): LogView {
    const n = count();
    const lines = (from: number, to = n) => { const out: LogLine[] = []; for (let i = Math.max(0, from); i < Math.min(to, n); i++) out.push(line(i)); return out; };
    const text = (from = 0, to = n) => { const out: string[] = []; for (let i = Math.max(0, from); i < Math.min(to, n); i++) out.push(plain(i)); return out.join("\n"); };
    return { count: n, firstId, line, plain, lines, text };
  }
  return { update, view };
}

/** An output for a page: read as `source` grows, a new view each time it does. */
export function useLog(source: () => string) {
  const log = createLog();
  return computed(() => { log.update(source()); return log.view(); });
}

/** Lines of text as drawn, at once: an excerpt, a test. */
export function highlightLines(text: string): LogLine[] {
  const log = createLog();
  log.update(text);
  return log.view().lines(0);
}

/** The ids of the lines that hold what is looked for, whatever the case. */
export function findIn(view: LogView, query: string): number[] {
  const wanted = query.trim().toLocaleLowerCase();
  if (!wanted) return [];
  const found: number[] = [];
  for (let i = 0; i < view.count; i++) if (view.plain(i).toLocaleLowerCase().includes(wanted)) found.push(view.firstId + i);
  return found;
}
