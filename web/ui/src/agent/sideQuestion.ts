import { authHeaders } from "@/api/client";
import { diveContextText, type DiveContextEntry } from "@/api/types";
import { getLocale } from "@/i18n";

// The side question (parity 4; the server's half is core-context's
// web/side_question.go, written up in docs/side-question.md): a question
// about the conversation, answered beside it. The run is not stopped or
// told, and neither the question nor the answer goes into the transcript.
// The page keeps the side thread; the server keeps nothing of it, so each
// question brings the earlier ones along. Closing the thread drops it.
//
// Vue-free, so the stream and the thread's rules are tested without a page.

/** How many earlier exchanges a question brings along (the server takes the last six). */
export const SIDE_EARLIER_MAX = 6;
/** The longest question the server takes, in characters. */
export const SIDE_QUESTION_MAX = 2000;
/** The slash command that asks on the side: Claude Code's name for it. */
export const SIDE_QUESTION_COMMAND = "/btw";

/**
 * Where a side question can be asked: the owner's own conversation, on a page
 * of its own. The server answers no one else (a group conversation has no
 * single owner), and an embedded page's host makes the conversation, not its
 * reader.
 */
export function sideQuestionPossible(where: { conversation: string | null | undefined; room: boolean; embedded: boolean }): boolean {
  return !where.embedded && !!where.conversation && !where.room;
}

/** The slash commands to offer: /btw only where a side question can be asked. */
export function commandsHere<T extends { name: string }>(commands: readonly T[], sideQuestion: boolean): T[] {
  return commands.filter((command) => sideQuestion || command.name !== SIDE_QUESTION_COMMAND);
}

export interface SideExchange {
  question: string;
  answer: string;
}

/** What a side question returns once it is answered. */
export interface SideAnswer {
  answer: string;
  model?: string;
  /** A run was in flight when the question was read: the answer is about that moment. */
  running?: boolean;
  duration_ms?: number;
  /** Tool calls the reply tried to make and the server threw away. */
  dropped_calls?: number;
}

/** A refusal or a failure, with the code the page words it by (docs/side-question.md). */
export class SideQuestionError extends Error {
  constructor(message: string, readonly status: number, readonly code: string) {
    super(message);
    this.name = "SideQuestionError";
  }
}

/** One question of the side thread and what became of it. */
export interface SideTurn {
  question: string;
  /** The answer so far: it grows while it is written. */
  answer: string;
  state: "answering" | "done" | "failed" | "stopped";
  /** done: asked while a run was in flight. */
  running?: boolean;
  /** failed: the refusal's code, or "" when the server gave none. */
  code?: string;
  /** failed: the server's own words, for a code the page has none for. */
  message?: string;
}

/** The earlier exchanges a new question brings: the answered ones, the last six, oldest first. */
export function earlierExchanges(turns: readonly SideTurn[]): SideExchange[] {
  return turns
    .filter((turn) => turn.state === "done" && turn.answer.trim() !== "")
    .slice(-SIDE_EARLIER_MAX)
    .map(({ question, answer }) => ({ question, answer }));
}

/** The codes the page has its own words for; anything else says what the server said. */
export const SIDE_ERROR_CODES = [
  "busy", "compacting", "starting", "empty", "too_long", "no_answer", "model_error", "timeout",
  "question_too_long", "not_found", "ended",
] as const;
export type SideErrorCode = (typeof SIDE_ERROR_CODES)[number];
export function knownSideError(code: string | undefined): SideErrorCode | null {
  return (SIDE_ERROR_CODES as readonly string[]).includes(code ?? "") ? (code as SideErrorCode) : null;
}

/** One frame of the answer's stream: its event and its data, or null for a keepalive or a broken frame. */
export function parseSideFrame(frame: string): { event: string; data: Record<string, unknown> } | null {
  let event = "message";
  let data = "";
  for (const raw of frame.split("\n")) {
    const line = raw.replace(/\r$/, "");
    if (!line || line.startsWith(":")) continue;
    if (line.startsWith("event:")) event = line.slice(6).trim();
    else if (line.startsWith("data:")) data += line.slice(5).trimStart();
  }
  if (!data) return null;
  try {
    const parsed: unknown = JSON.parse(data);
    return parsed && typeof parsed === "object" ? { event, data: parsed as Record<string, unknown> } : null;
  } catch {
    return null;
  }
}

export interface AskSideOptions {
  dive?: boolean;
  diveContext?: DiveContextEntry[];
  /** A one-question capability. Resolve only when sending from the owning page. */
  desktopView?: (sessionId: string) => string | undefined;
  signal?: AbortSignal;
  /** Each piece of the answer's text as it is written. */
  onText?(text: string): void;
  /** For tests. */
  fetchImpl?: typeof fetch;
}

/**
 * Asks a side question and resolves with the answer once it is written,
 * handing each piece of its text to onText on the way. A refusal decided
 * before the model is asked comes back as an ordinary error status; one
 * after it started writing comes as an "error" event. Either way the promise
 * rejects with a SideQuestionError. Aborting the signal cancels the question,
 * and the model call with it.
 */
export async function askSideQuestion(sessionId: string, question: string, earlier: readonly SideExchange[], opts: AskSideOptions = {}): Promise<SideAnswer> {
  const doFetch = opts.fetchImpl ?? fetch;
  // No text-only retry on a missing or superseded grant. Never include
  // the grant or an unrelated side thread in a Dive observation.
  const desktop = opts.dive && opts.desktopView;
  const context = opts.dive ? opts.diveContext : undefined;
  let ticket: string | undefined;
  if (desktop) {
    if (/^[A-Za-z0-9._-]{1,128}$/.test(sessionId) && sessionId !== "." && !sessionId.includes("..")) ticket = desktop(sessionId);
    if (!ticket) throw new SideQuestionError("Desktop view unavailable", 409, "desktop_view_unavailable");
  }
  const res = await doFetch(`/api/sessions/${encodeURIComponent(sessionId)}/side-question`, {
    method: "POST",
    signal: opts.signal,
    ...(ticket || context ? { redirect: "error" as const, cache: "no-store" as const } : {}),
    headers: { ...authHeaders(), "Accept-Language": getLocale(), Accept: "text/event-stream", "Content-Type": "application/json",
      ...(ticket ? { "X-Pogo-Computer": ticket } : {}) },
    body: JSON.stringify({ question, ...(!ticket && !context && earlier.length ? { earlier } : {}), ...(opts.dive ? { dive: true } : {}),
      ...(context ? { dive_context: diveContextText(context) } : {}),
      ...(ticket ? { desktop_view: true } : {}) }),
  });
  if (!res.ok) throw await refusalOf(res);
  if (!(res.headers.get("Content-Type") ?? "").includes("text/event-stream") || !res.body) {
    // Answered in one piece (a proxy in between that cannot stream).
    const answer = (await res.json()) as SideAnswer;
    opts.onText?.(answer.answer ?? "");
    return answer;
  }
  const reader = res.body.getReader();
  const decoder = new TextDecoder("utf-8");
  let buffer = "";
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });
      let sep: number;
      while ((sep = buffer.indexOf("\n\n")) !== -1) {
        const frame = parseSideFrame(buffer.slice(0, sep));
        buffer = buffer.slice(sep + 2);
        if (!frame) continue;
        if (frame.event === "delta" && typeof frame.data.text === "string") opts.onText?.(frame.data.text);
        else if (frame.event === "done") return frame.data as unknown as SideAnswer;
        else if (frame.event === "error") throw new SideQuestionError(String(frame.data.error ?? ""), res.status, String(frame.data.code ?? "model_error"));
      }
    }
  } finally {
    // The answer is in, or the read failed: either way the connection goes
    // back to the browser now (it allows only a few per host).
    void reader.cancel().catch(() => {});
  }
  throw new SideQuestionError("the answer ended before it was finished", 0, "ended");
}

async function refusalOf(res: Response): Promise<SideQuestionError> {
  let message = `HTTP ${res.status}`;
  let code = "";
  try {
    const text = await res.text();
    try {
      const data = JSON.parse(text) as { error?: unknown; code?: unknown };
      if (typeof data.error === "string" && data.error) message = data.error;
      if (typeof data.code === "string") code = data.code;
    } catch {
      if (text.trim()) message = text.trim();
    }
  } catch {
    // The body could not be read: the status says enough.
  }
  return new SideQuestionError(message, res.status, code || (res.status === 404 ? "not_found" : ""));
}
