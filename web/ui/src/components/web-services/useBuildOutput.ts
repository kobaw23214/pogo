import { computed, onScopeDispose, ref, shallowRef, watch } from "vue";
import { failureCode, failureText } from "@/api/webServiceErrors";
import type { WebServiceLog } from "@/api/webServices";
import { LOG_PAGE_BYTES, type LogTailAsk } from "@/api/webUnits";

/** A service that is being started has nowhere to print to yet, for as many looks as these. */
const NOT_YET = 8;
/** The most of one output the page holds: past it the beginning gives way. */
export const OUTPUT_LIMIT = 1_500_000;
/** How many lines of a log are read from its end at a time (12-05): on opening it, and each time the reader comes up to the first of them. */
export const TAIL_LINES = 200;
/** As many at a time when all of it is asked for: to look for something in all of it. */
const ALL_LINES = 2000;

export type OutputRead = (cursor: string, signal: AbortSignal, tail?: LogTailAsk) => Promise<WebServiceLog>;
/** What is read: `tail` lines at a time from the end, where the server reads so (a page says `tail`); else from the beginning, as an output always was. */
export interface OutputSource { key: string; read: OutputRead; live: boolean; paused: boolean; tail?: number }
/**
 * What is above the first line read of an output read from its end: more of it ("more", being read: "loading", that failed:
 * "failed"), more than the page holds ("full"), the beginning of the run ("start"), or of what was kept of it ("gone").
 * Read from the beginning there is nothing to say ("").
 */
export type OutputHead = "" | "more" | "loading" | "failed" | "full" | "start" | "gone";

const linesIn = (text: string) => { let n = 0; for (let at = text.indexOf("\n"); at >= 0; at = text.indexOf("\n", at + 1)) n++; return n; };

/**
 * Reads an output and goes on reading while more may come. Read from the beginning (a build's step, or a log of a server
 * that reads no other way), it is read to its end a page at a time; read from its end (a service's log), the last lines
 * first, the newer ones as they come, and the earlier ones when `earlier` asks for them. What was read is kept; a cursor
 * the server no longer knows starts over.
 */
export function useOutput(source: () => OutputSource | null) {
  const text = ref(""), loading = ref(false), error = ref(""), cut = ref(false), ended = ref(false);
  /** What the last page said of itself, without its text. */
  const last = shallowRef<Omit<WebServiceLog, "text"> | null>(null);
  // Read from its end: whether it is; the cursor that reads what is above; whether that is the beginning of what was kept;
  // the earlier lines being read and how that went; how many lines were put above.
  const tailed = ref(false), before = ref(""), gone = ref(false), reading = ref(false), earlierError = ref(""), above = ref(0);
  /** Where in `text` each page read from the end began, with its cursor: what gives way of the beginning goes up to one of them. */
  let starts: { at: number; cursor: string }[] = [];
  let cursor = "", ticket = 0, notYet = 0, disposed = false, timer: ReturnType<typeof setTimeout> | undefined, controller: AbortController | undefined, earlierController: AbortController | undefined;

  function forgetTail() { tailed.value = false; before.value = ""; gone.value = false; reading.value = false; earlierError.value = ""; above.value = 0; starts = []; }
  /** Read from its end, the beginning gives way past the limit up to where a page began: it can be read from there again. */
  function letGo() {
    if (text.value.length <= OUTPUT_LIMIT) return;
    const keep = starts.findIndex(start => start.at >= text.value.length - OUTPUT_LIMIT);
    if (keep <= 0) return;
    const at = starts[keep].at;
    text.value = text.value.slice(at);
    before.value = starts[keep].cursor; gone.value = false;
    starts = starts.slice(keep).map(start => ({ at: start.at - at, cursor: start.cursor }));
  }

  async function run(mine: number) {
    const current = () => !disposed && mine === ticket;
    for (let pages = 0; pages < 400; pages++) {
      const from = source();
      if (!current() || !from) return;
      const abort = new AbortController(); controller = abort;
      const deadline = setTimeout(() => abort.abort(), 30_000);
      // From the end where the source would have it: the first page says whether the server reads so.
      const asked = cursor, lines = from.tail && (tailed.value || !asked) ? from.tail : 0;
      let page: WebServiceLog;
      try { page = await from.read(asked, abort.signal, lines ? { lines } : undefined); }
      catch (cause) {
        clearTimeout(deadline);
        if (!current()) return;
        // Read from its end, what is on show stays until the end read again replaces it.
        if (failureCode(cause) === "INVALID_LOG_CURSOR" && cursor) { cursor = ""; if (!tailed.value) { text.value = ""; cut.value = false; } continue; }
        loading.value = false;
        if (failureCode(cause) === "LOG_UNAVAILABLE" && from.live && ++notYet <= NOT_YET) { later(mine, 1500); return; }
        if (!abort.signal.aborted) error.value = failureText(cause);
        later(mine, 6000);
        return;
      }
      clearTimeout(deadline);
      if (!current()) return;
      error.value = ""; notYet = 0;
      const { text: _text, ...meta } = page;
      last.value = meta;
      const got = typeof page.text === "string" ? page.text : "";
      if (lines && page.tail) {
        if (!asked || page.from_cursor !== asked) {
          // The end, from where it begins: what was on show does not go on into it.
          text.value = got; above.value = 0; starts = [{ at: 0, cursor: page.from_cursor }];
          before.value = page.before_cursor ?? ""; gone.value = !before.value && page.truncated; earlierError.value = "";
          tailed.value = true;
        } else if (got) {
          starts.push({ at: text.value.length, cursor: asked });
          text.value += got;
          letGo();
        }
      } else if (asked && tailed.value) {
        // The server reads it from the beginning now (another runner): so does the page, from the start.
        forgetTail(); cursor = ""; continue;
      } else {
        if (tailed.value) forgetTail();
        let next = (asked ? text.value : "") + got;
        if (next.length > OUTPUT_LIMIT) { next = next.slice(next.indexOf("\n", next.length - OUTPUT_LIMIT) + 1); cut.value = true; }
        text.value = next;
        if (page.truncated) cut.value = true;
      }
      const same = !page.next_cursor || page.next_cursor === cursor;
      if (page.next_cursor) cursor = page.next_cursor;
      // Nothing prints any more; while it is said to run, something may again: it is about to start.
      if (page.eof && !source()?.live) { ended.value = true; loading.value = false; return; }
      // A page that is not full is the end of what there is for now.
      if (same || page.eof || new Blob([got]).size < LOG_PAGE_BYTES - 8) break;
    }
    loading.value = false;
    later(mine, 3000);
  }
  function later(mine: number, wait: number) {
    clearTimeout(timer);
    const from = source();
    if (!disposed && mine === ticket && from?.live && !from.paused) timer = setTimeout(() => {
      if (typeof document !== "undefined" && document.visibilityState === "hidden") later(mine, wait);
      else void run(mine);
    }, wait);
  }
  function restart() {
    clearTimeout(timer); controller?.abort(); earlierController?.abort();
    const mine = ++ticket;
    cursor = ""; text.value = ""; error.value = ""; cut.value = false; ended.value = false; notYet = 0; last.value = null;
    forgetTail();
    if (!source()) { loading.value = false; return; }
    loading.value = true;
    void run(mine);
  }
  /** Reads the end again; what is on show stays until it comes. */
  function reread() {
    clearTimeout(timer); controller?.abort(); earlierController?.abort();
    const mine = ++ticket;
    cursor = ""; reading.value = false; ended.value = false;
    loading.value = true;
    void run(mine);
  }
  /** Looks once more, now. */
  function more() { if (!source() || loading.value) return; clearTimeout(timer); void run(ticket); }

  /**
   * Of an output read from its end, the lines before the first one read: as many as are read at a time, or (`all`) all
   * that are kept, as far as the page holds them. Another run, or a beginning that was let go, reads the end again.
   */
  async function earlier(all = false) {
    const from = source();
    if (!from?.tail || !tailed.value || !before.value || reading.value || text.value.length >= OUTPUT_LIMIT) return;
    const mine = ticket, abort = new AbortController();
    earlierController = abort;
    reading.value = true; earlierError.value = "";
    try {
      do {
        const asked = before.value;
        const deadline = setTimeout(() => abort.abort(), 30_000);
        let page: WebServiceLog;
        try { page = await from.read("", abort.signal, { lines: all ? ALL_LINES : from.tail, before: asked }); }
        finally { clearTimeout(deadline); }
        if (disposed || mine !== ticket || asked !== before.value) return;
        if (!page.tail) { reread(); return; }
        const got = typeof page.text === "string" ? page.text : "";
        if (got) {
          starts = [{ at: 0, cursor: page.from_cursor }, ...starts.map(start => ({ at: start.at + got.length, cursor: start.cursor }))];
          text.value = got + text.value;
          above.value += linesIn(got);
        }
        before.value = page.before_cursor ?? "";
        gone.value = !before.value && page.truncated;
      } while (all && before.value && text.value.length < OUTPUT_LIMIT);
    } catch (cause) {
      if (disposed || mine !== ticket) return;
      if (failureCode(cause) === "INVALID_LOG_CURSOR") { reread(); return; }
      // No answer in time is no answer: said as a request that got none is.
      earlierError.value = failureText(abort.signal.aborted ? new TypeError("no answer in time") : cause);
    } finally {
      if (mine === ticket) reading.value = false;
    }
  }
  const head = computed<OutputHead>(() => {
    if (!tailed.value) return "";
    if (reading.value) return "loading";
    if (earlierError.value) return "failed";
    if (before.value) return text.value.length >= OUTPUT_LIMIT ? "full" : "more";
    return gone.value ? "gone" : "start";
  });

  watch(() => source()?.key ?? "", restart, { immediate: true });
  watch(() => { const from = source(); return !!from?.live && !from.paused; }, on => { if (on && !loading.value && !ended.value) more(); else if (!on) clearTimeout(timer); });
  onScopeDispose(() => { disposed = true; ticket++; clearTimeout(timer); controller?.abort(); earlierController?.abort(); });
  return { text, loading, error, cut, ended, last, restart, more, head, above, earlier, earlierError };
}

/** An output from its first page to its last, for keeping as a file. At most as much as the server holds of one. */
export async function readWhole(read: OutputRead, signal: AbortSignal): Promise<string> {
  let cursor = "", text = "";
  for (let pages = 0; pages < 400; pages++) {
    const page = await read(cursor, signal);
    text += page.text ?? "";
    if (page.eof || !page.next_cursor || page.next_cursor === cursor || !page.text) break;
    cursor = page.next_cursor;
  }
  return text;
}
