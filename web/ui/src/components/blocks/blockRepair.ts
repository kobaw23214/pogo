import { computed, defineComponent, onScopeDispose, provide, reactive, ref, shallowRef, watch, type InjectionKey } from "vue";
import { api } from "@/api/client";
import type { DiagramRepair, DiagramRepairKind, DiagramRepairRequest } from "@/api/types";

/**
 * A drawn block that does not draw — a chart, a diagram, a formula, a data
 * table a model wrote — and how it comes to be drawn after all. One mechanism
 * for every kind; the kinds differ only in their check and their fixes.
 *
 *  1. As written, when the block's own check accepts it.
 *  2. Mended here: the kind's safe fixes (tolerantJSON, mermaidFixes,
 *     mathFixes) are tried in order, and the first whole result the same
 *     check accepts is drawn. No model, no request. Not on a block with a
 *     line or a length past the fixes' own limits (mendable): they run on
 *     the page's thread, every time the block is drawn.
 *  3. Written again by a model on the server (web/diagram_repair.go): only
 *     for a block of a conversation's answer, only once that answer is
 *     complete, and never for one without its closing fence (cut) — the
 *     answer stopped inside it, or the model left it open, and either way
 *     it may be only a part, which a model would complete, not mend.
 *     Meanwhile the block keeps the look it had while it was being written
 *     and says what it waits for. What comes back is checked here as the
 *     block was; one that does not pass goes back once with the check's
 *     message, and when the second does not pass either the server is told,
 *     so it keeps the block as failed and a reload does not ask again. A
 *     request that does not get through — the server busy, the connection
 *     lost — is made again a little later, a few times; one the server has
 *     not answered in a little over its own time for a repair is given up.
 *     A request not yet made when every block waiting for it has left the
 *     screen is not made at all.
 *  4. Failed: why, and the source — and, when a model was asked or the
 *     server could not be reached, a way to ask once more. A block the
 *     server will not write again (not the conversation's, past a room's
 *     budget) is shown as any block that does not draw.
 *
 * Whatever else draws Markdown — a Skill's document, a shortcut, a file, a
 * shared answer — has no conversation to ask under and stops at 2; so does a
 * text the page shows otherwise than the conversation holds it, inside
 * NoRepairScope.
 */

export type BlockRepairKind = DiagramRepairKind;

/** Where a conversation's answers are drawn (AgentConversation.vue): the conversation their blocks may be written again under. */
export interface BlockRepairScope {
  /** The conversation whose answers are on screen, or null for none. */
  sessionId(): string | null;
}

export const blockRepairScopeKey: InjectionKey<BlockRepairScope | null> = Symbol("blockRepairScope");

/**
 * Draws what it holds with no conversation to ask under: a block in it that
 * does not draw is mended here only. For a text of the conversation that the
 * page shows otherwise than the conversation holds it — a work item's
 * summary, which its notice carries as a JSON string (TaskNotice.vue) — where
 * the server, which writes a block again only when it finds the block's text
 * in the conversation (web/diagram_repair.go diagramRepairSourceKnown), would
 * refuse it.
 */
export const NoRepairScope = defineComponent({
  name: "NoRepairScope",
  setup(_props, { slots }) {
    provide(blockRepairScopeKey, null);
    return () => slots.default?.();
  },
});

/** The caps the page and the server put on a block: past them nothing is asked (web/diagram_repair.go). */
export const REPAIR_MAX_BYTES = 64 * 1024;
export const REPAIR_MAX_LINES = 1_000;

export function withinRepairCaps(source: string): boolean {
  return source.split("\n").length <= REPAIR_MAX_LINES && new TextEncoder().encode(source).byteLength <= REPAIR_MAX_BYTES;
}

/**
 * The local fixes' own limits: past a line of LOCAL_FIX_MAX_LINE characters
 * or LOCAL_FIX_MAX_BYTES in all, a block goes straight to the next step. A
 * fix walks each line, and a block written to make that slow would stall the
 * page every time it is drawn; a real chart or diagram is well within both.
 */
export const LOCAL_FIX_MAX_LINE = 2_000;
export const LOCAL_FIX_MAX_BYTES = 16 * 1024;

export function mendable(text: string): boolean {
  // A UTF-16 unit is a byte at least: a longer text is past the bytes too.
  if (text.length > LOCAL_FIX_MAX_BYTES) return false;
  for (let from = 0; from <= text.length; ) {
    const end = text.indexOf("\n", from);
    const stop = end < 0 ? text.length : end;
    if (stop - from > LOCAL_FIX_MAX_LINE) return false;
    from = stop + 1;
  }
  return new TextEncoder().encode(text).byteLength <= LOCAL_FIX_MAX_BYTES;
}

/**
 * A check's verdict on a text: what it draws, or why it cannot. error is said
 * to the reader; detail, when there is one, is the parser's own message, for
 * the model. final: nothing can help, such as a block past the caps.
 */
export type BlockCheck<T> = { ok: true; value: T } | { ok: false; error: string; detail?: string; final?: boolean };

export type BlockVerdict<T> = { ok: true; text: string; value: T } | { ok: false; error: string; detail?: string; final?: boolean };

/**
 * firstAccepted is the first of text and its fixes that check accepts, or
 * the text's own failure. It stays synchronous for as long as check does, so
 * a chart or a table is decided before the block is first drawn. A text
 * past the fixes' limits (mendable) is checked as it is, and that is all.
 */
export function firstAccepted<T>(
  text: string,
  fixes: (text: string) => string[],
  check: (text: string) => BlockCheck<T> | Promise<BlockCheck<T>>,
): BlockVerdict<T> | Promise<BlockVerdict<T>> {
  let own: BlockCheck<T> | undefined;
  let candidates: string[] | undefined;
  const step = (index: number): BlockVerdict<T> | Promise<BlockVerdict<T>> => {
    const candidate = index === 0 ? text : candidates?.[index - 1];
    if (candidate === undefined) {
      const failed = own as Extract<BlockCheck<T>, { ok: false }>;
      return { ok: false, error: failed.error, detail: failed.detail, final: failed.final };
    }
    const next = (result: BlockCheck<T>): BlockVerdict<T> | Promise<BlockVerdict<T>> => {
      if (result.ok) return { ok: true, text: candidate, value: result.value };
      if (index === 0) {
        own = result;
        // Nothing mends a block past the caps.
        if (result.final) return step(Number.POSITIVE_INFINITY);
        candidates = mendable(text) ? fixes(text).filter((fixed) => fixed !== text) : [];
      }
      return step(index + 1);
    };
    const result = check(candidate);
    return result instanceof Promise ? result.then(next) : next(result);
  };
  return step(0);
}

// ── Asking the server ───────────────────────────────────────────────────────
// Once per block per page: the same block drawn again — an answer opened once
// more, a conversation switched back to, a second component showing it — is
// not asked about again, and neither is one whose repair failed until someone
// asks to retry; a retry in one view of a block is one in every view of it.
// The server keeps the results too (cached), so a reload asks and is answered
// at once.

/**
 * What came of asking: the text to draw, or why there is none — failed: the
 * model could not write it, which may be tried again; refused: the server
 * will not write this block again (it is not the conversation's, a room's
 * budget is spent, it is past the caps), which no retry changes;
 * unavailable: the request did not get through, which a later one may;
 * dropped: it was not made, every block waiting for it having left the
 * screen.
 */
type Outcome = { ok: true; text: string } | { ok: false; why: "failed" | "refused" | "unavailable" | "dropped" };

/** What this page has asked about each block, the one drawn least recently first. */
const outcomes = new Map<string, Promise<Outcome>>();
/**
 * How many blocks a page remembers: those of a long conversation and more,
 * so that switching back to one asks about none of them again. Past it the
 * block drawn least recently is forgotten first.
 */
export const REMEMBERED_BLOCKS = 500;
/** How many requests a page has with the server at a time; the server takes four blocks per conversation. */
const ASKING_AT_ONCE = 2;
/** When a request that did not get through is made again: three more times, the last some 40 seconds on. */
const LATER_MS = [3_000, 10_000, 30_000];
/**
 * How long a request is waited for: a little longer than the server takes
 * for a whole repair, both of its calls (web/diagram_repair.go
 * diagramRepairTimeout, three minutes). Past it no answer is coming — the
 * connection hangs — and the request is given up, its turn free.
 */
const REPAIR_WAIT_MS = 200_000;
let asking = 0;
/** The requests waiting for their turn, each with the block it asks about. */
const queue: { key: string; go: () => void; drop: () => void }[] = [];

/**
 * A block on screen that has asked about the block it shows (key): a
 * request about that block is wanted while one does, and each is told when
 * another view of the same block asks again (follow).
 */
interface Viewer {
  key: string | null;
  follow(): void;
}
/** The blocks on screen by the block they show: a page may show one block in two places. */
const viewers = new Map<string, Set<Viewer>>();

/** A request not made: every block waiting for it has left the screen. */
class Dropped extends Error {}
/** A request given up: the server did not answer it in time (REPAIR_WAIT_MS). */
class TimedOut extends Error {}

/**
 * A request that did not get through, which a later one may: the server
 * busy with this conversation's other blocks (429), the request withdrawn or
 * the server failing (5xx), no answer at all (a lost connection, which has
 * no status). Anything else the server said is its answer.
 */
function notThrough(cause: unknown): boolean {
  const status = (cause as { status?: unknown } | null)?.status;
  return typeof status !== "number" || status === 429 || status >= 500;
}

/**
 * Moves a block on screen to the block it asks about now, or off the screen
 * (null). When the last view of a block leaves it, a request about it not yet
 * made leaves the queue, so that the blocks on screen go first; the block is
 * asked about again when it is shown again. A request already made goes on,
 * and what comes of it is remembered.
 */
function showing(viewer: Viewer, key: string | null): void {
  const before = viewer.key;
  if (before === key) return;
  viewer.key = key;
  if (key !== null) {
    let shown = viewers.get(key);
    if (!shown) viewers.set(key, (shown = new Set()));
    shown.add(viewer);
  }
  if (before === null) return;
  const shown = viewers.get(before);
  if (!shown?.delete(viewer) || shown.size > 0) return;
  viewers.delete(before);
  for (let index = queue.length - 1; index >= 0; index -= 1) {
    if (queue[index]!.key === before) queue.splice(index, 1)[0]!.drop();
  }
}

/** Why a request about key is not made: what it would have answered is not known, so not this page's answer. */
function dropped(key: string): Dropped {
  outcomes.delete(key);
  return new Dropped("no block on screen waits for this request");
}

/**
 * Runs a request about the block key when it is its turn: a page with many
 * broken blocks asks about a few at a time, and not about one no longer on
 * screen.
 */
async function inTurn<T>(key: string, request: () => Promise<T>): Promise<T> {
  if (!viewers.has(key)) throw dropped(key);
  if (asking < ASKING_AT_ONCE) asking += 1;
  // The turn is handed over by the request that ends, so none is taken twice;
  // one waiting for it leaves the queue when its blocks leave the screen
  // (showing).
  else await new Promise<void>((go, drop) => queue.push({ key, go, drop: () => drop(dropped(key)) }));
  try {
    return await request();
  } finally {
    const next = queue.shift();
    if (next) next.go();
    else asking -= 1;
  }
}

/** Makes a request, and gives it up when the server has not answered it in time. */
async function inTime<T>(request: (signal: AbortSignal) => Promise<T>): Promise<T> {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), REPAIR_WAIT_MS);
  try {
    return await request(controller.signal);
  } catch (cause) {
    throw controller.signal.aborted ? new TimedOut("the server did not answer in time") : cause;
  } finally {
    clearTimeout(timer);
  }
}

/**
 * Asks in turn, and again a little later when the request did not get
 * through. Not one given up, which waited longer than the server takes for
 * a whole repair: the server goes on with the repair and keeps what comes of
 * it, which is what a retry then finds.
 */
async function ask(key: string, sessionId: string, body: DiagramRepairRequest): Promise<DiagramRepair> {
  for (let tried = 0; ; tried += 1) {
    try {
      return await inTurn(key, () => inTime((signal) => api.repairDiagram(sessionId, body, signal)));
    } catch (cause) {
      if (cause instanceof Dropped || cause instanceof TimedOut || !notThrough(cause) || tried >= LATER_MS.length) throw cause;
      // Waited out of turn: the page's other blocks ask meanwhile.
      await new Promise((resolve) => setTimeout(resolve, LATER_MS[tried]));
    }
  }
}

async function chain(key: string, sessionId: string, kind: BlockRepairKind, source: string, accept: (text: string) => Promise<BlockVerdict<unknown>>, retry: boolean): Promise<Outcome> {
  let answer = await ask(key, sessionId, { kind, source, ...(retry ? { retry: true } : {}) });
  // The server makes two calls for a block at most and keeps count; this loop
  // only follows it, bounded all the same.
  for (let round = 0; round < 3; round += 1) {
    if (answer.state !== "repaired" || typeof answer.text !== "string" || !answer.attempt) return { ok: false, why: "failed" };
    const verdict = await accept(answer.text);
    if (verdict.ok) return { ok: true, text: verdict.text };
    // The verdict names the answer it is about as the server named it: the
    // server takes it only on the answer it gave.
    answer = await ask(key, sessionId, { kind, source, rejected: { attempt: answer.attempt, sha256: answer.sha256 ?? "", error: verdict.detail || verdict.error } });
  }
  return { ok: false, why: "failed" };
}

/**
 * repairOnce is what came of a block of a conversation, for a view of it on
 * screen: this page's earlier answer when it has one, else the server's.
 * retry asks the server again about a block whose repair failed, and the
 * block's other views wait for that answer too. A request that did not get
 * through, or was not made, is not kept as this page's answer: the block
 * drawn again asks again.
 */
function repairOnce(viewer: Viewer, sessionId: string, kind: BlockRepairKind, source: string, accept: (text: string) => Promise<BlockVerdict<unknown>>, retry = false): Promise<Outcome> {
  const key = `${sessionId}\u0000${kind}\u0000${source}`;
  showing(viewer, key);
  const known = outcomes.get(key);
  // Drawn again, or asked about again: the last to be forgotten.
  outcomes.delete(key);
  if (known && !retry) {
    outcomes.set(key, known);
    return known;
  }
  const outcome = chain(key, sessionId, kind, source, accept, retry).catch((cause): Outcome => ({
    ok: false,
    why: cause instanceof Dropped ? "dropped" : notThrough(cause) ? "unavailable" : "refused",
  }));
  outcomes.set(key, outcome);
  while (outcomes.size > REMEMBERED_BLOCKS) outcomes.delete(outcomes.keys().next().value!);
  void outcome.then((settled) => {
    if (!settled.ok && (settled.why === "unavailable" || settled.why === "dropped") && outcomes.get(key) === outcome) outcomes.delete(key);
  });
  if (retry) [...viewers.get(key)!].forEach((other) => other !== viewer && other.follow());
  return outcome;
}

/**
 * Forgets what this page has asked, the blocks it shows and the requests it
 * is waiting on: for tests, which each start from a page that has asked
 * nothing.
 */
export function forgetBlockRepairs(): void {
  outcomes.clear();
  viewers.clear();
  asking = 0;
  queue.splice(0);
}

// ── The block's side ────────────────────────────────────────────────────────

/**
 * checking: the block's check is still running (mermaid or KaTeX loading).
 * drawn: text is drawn — as written, mended here, or written again (how).
 * waiting: a model will write it again once the answer is complete
 *   (waitsForAnswer), or is.
 * failed: it cannot be drawn.
 */
export type BlockRepairPhase = "checking" | "drawn" | "waiting" | "failed";
export type BlockRepairHow = "source" | "local" | "model";

export interface BlockRepairOptions<T> {
  kind: BlockRepairKind;
  source: () => string;
  /** The answer is complete: nothing more will be written into it. */
  settled: () => boolean;
  /** The conversation to ask under; absent for a block that only mends itself. */
  conversation: () => string | null | undefined;
  check: (text: string) => BlockCheck<T> | Promise<BlockCheck<T>>;
  /** The kind's safe fixes for a text, each a whole candidate, in the order they are tried. */
  fixes?: (text: string) => string[];
  /** False for a block that never goes to a model, such as a CSV table. */
  repairable?: () => boolean;
  /**
   * The block has no closing fence: the answer stopped inside it, or the
   * model left it open. It may be only a part, which is not sent to be
   * written again.
   */
  cut?: () => boolean;
}

export interface BlockRepair<T> {
  readonly phase: BlockRepairPhase;
  readonly how: BlockRepairHow;
  /** What is drawn, when drawn; the source otherwise. */
  readonly text: string;
  /** What the check made of text: the sanitized option, the typeset formula, the table. */
  readonly result: T | null;
  /** Why the source does not draw, in the reader's words. */
  readonly error: string;
  /** The parser's own message about the source, when there is one. */
  readonly detail: string;
  /** A model was asked about this block. */
  readonly attempted: boolean;
  /** Failed after a model was asked, or after the server could not be reached: the person may ask again. */
  readonly canRetry: boolean;
  /** Failed because the server could not be reached, not because the model could not mend it. */
  readonly unavailable: boolean;
  /** Waiting for the answer to be complete: nothing is asked before. */
  readonly waitsForAnswer: boolean;
  /** The original source is shown beside the drawing, or in the waiting frame. */
  sourceOpen: boolean;
  retry(): void;
}

const noFixes = () => [];

export function useBlockRepair<T>(options: BlockRepairOptions<T>): BlockRepair<T> {
  const phase = ref<BlockRepairPhase>("checking");
  const how = ref<BlockRepairHow>("source");
  const text = ref("");
  const result = shallowRef<T | null>(null);
  const error = ref("");
  const detail = ref("");
  const attempted = ref(false);
  const sourceOpen = ref(false);
  // Why asking came to nothing, when it did (Outcome).
  const why = ref<"" | "failed" | "refused" | "unavailable">("");
  const canRetry = computed(() => phase.value === "failed" && attempted.value && why.value !== "refused");
  const unavailable = computed(() => phase.value === "failed" && why.value === "unavailable");
  const waitsForAnswer = computed(() => phase.value === "waiting" && !options.settled());
  const fixes = options.fixes ?? noFixes;
  // A newer source, or a retry, makes every answer still on its way for an
  // older one stale; so does the block leaving the screen (disposed), after
  // which it writes and asks nothing.
  let generation = 0;
  let askedFor = 0;
  let disposed = false;
  // The block on screen, as the page's requests know it (repairOnce).
  const viewer = { key: null as string | null, follow };

  const accept = (candidate: string) => Promise.resolve(firstAccepted(candidate, fixes, options.check));

  function draw(current: number, verdict: Extract<BlockVerdict<T>, { ok: true }>, drawnBy: BlockRepairHow) {
    if (current !== generation) return;
    text.value = verdict.text;
    result.value = verdict.value;
    how.value = drawnBy;
    phase.value = "drawn";
  }

  function mayAsk(source: string): boolean {
    return options.repairable?.() !== false && !options.cut?.() && !!options.conversation() && withinRepairCaps(source);
  }

  function settle(current: number, source: string, verdict: BlockVerdict<T>) {
    if (current !== generation) return;
    if (verdict.ok) {
      draw(current, verdict, verdict.text === source ? "source" : "local");
      return;
    }
    text.value = source;
    result.value = null;
    error.value = verdict.error;
    detail.value = verdict.detail ?? "";
    phase.value = !verdict.final && mayAsk(source) ? "waiting" : "failed";
    askServer(current);
  }

  function evaluate() {
    const current = ++generation;
    // What it asked about before is not what it shows now.
    showing(viewer, null);
    const source = options.source();
    attempted.value = false;
    why.value = "";
    sourceOpen.value = false;
    const verdict = firstAccepted(source, fixes, options.check);
    if (verdict instanceof Promise) {
      phase.value = "checking";
      text.value = source;
      void verdict.then((settled) => settle(current, source, settled));
    } else {
      settle(current, source, verdict);
    }
  }

  function askServer(current: number, retry = false) {
    if (disposed || current !== generation || phase.value !== "waiting" || !options.settled()) return;
    const sessionId = options.conversation();
    if (!sessionId || (askedFor === current && !retry)) return;
    askedFor = current;
    attempted.value = true;
    why.value = "";
    void repairOnce(viewer, sessionId, options.kind, options.source(), accept, retry).then(async (outcome) => {
      if (current !== generation) return;
      if (!outcome.ok) {
        // A request not made reaches only a block that has left the screen;
        // were one still here, the request did not get through for it.
        why.value = outcome.why === "dropped" ? "unavailable" : outcome.why;
        // Refused before any model: shown as a block that does not draw.
        if (outcome.why === "refused") attempted.value = false;
        phase.value = "failed";
        return;
      }
      // The page's answer was accepted by the chain; it is checked once more
      // here only for what the check makes of it.
      const verdict = await accept(outcome.text);
      if (verdict.ok) draw(current, verdict, "model");
      else if (current === generation) phase.value = "failed";
    });
  }

  function retry() {
    if (disposed || !canRetry.value) return;
    const current = ++generation;
    phase.value = "waiting";
    askServer(current, true);
  }

  /** Another view of the same block was retried: this one waits for that answer too. */
  function follow() {
    if (disposed || !canRetry.value) return;
    const current = ++generation;
    phase.value = "waiting";
    askServer(current);
  }

  watch([() => options.source(), () => !!options.conversation(), () => !!options.cut?.()], evaluate, { immediate: true });
  // The answer finishing, or the conversation coming on screen, is what a
  // waiting block waits for.
  watch([() => options.settled(), () => options.conversation()], () => askServer(generation));
  // Gone from the screen: nothing more is written or asked. A request already
  // made goes on, and what comes of it is remembered for the page; one not
  // yet made is not made unless another view of the block waits for it.
  onScopeDispose(() => {
    disposed = true;
    generation += 1;
    showing(viewer, null);
  });

  return reactive({ phase, how, text, result, error, detail, attempted, canRetry, unavailable, waitsForAnswer, sourceOpen, retry }) as BlockRepair<T>;
}
