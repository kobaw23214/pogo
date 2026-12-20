import { authHeaders, streamURL } from "@/api/client";
import type { AgentEvent } from "@/api/types";
import { browserStreamBacklogThrough } from "./browserView";
import { parseFrame } from "./sse";

// One read of a session's live stream (GET /api/sessions/{id}/stream), shared
// by the session page (useAgentStream) and every read-only view of a session
// (useTaskSessionStream: the assistant window's peek, task and workflow
// results). Both load, resume and notice a dead link the same way:
//
//  - No `from` asks for a snapshot, which arrives as the stream's first event.
//    There is no separate request for the transcript.
//  - `from` plus the snapshot's stream instance (`epoch`) resumes after a
//    break: the server replays only what was missed, or sends a snapshot when
//    it cannot (another process, a trimmed log, a rewind).
//  - A request still waiting for a connection is left to wait: the browser
//    queues it when its connections to this host are all in use, and giving up
//    on it only queues the retry behind the same streams.

/** The server comments on the stream every 20s (keepalive in web/server.go),
 * so a stream that delivers nothing for twice that is dead, whether or not the
 * socket admits it: a silently dropped proxy link never errors and never ends. */
export const STREAM_SILENT_MS = 45_000;
const STREAM_TICK_MS = 15_000;

/** How a read ended. */
export type SessionStreamEnd =
  /** Its signal was aborted: the caller closed it or moved on. */
  | { kind: "closed" }
  /** The server answered without a stream. */
  | { kind: "refused"; status: number }
  /** The response finished: the server went away or dropped a slow reader. */
  | { kind: "ended" }
  /** Nothing arrived for STREAM_SILENT_MS. */
  | { kind: "silent" }
  /** The request or the read failed, or an event could not be applied. */
  | { kind: "failed"; message?: string };

export interface SessionStreamRead {
  sessionId: string;
  /** The last sequence number seen, to resume; omitted for a snapshot. */
  from?: number;
  /** The stream instance of the snapshot `from` belongs to. */
  epoch?: string;
  /** lite: a snapshot with the older exchanges' long parts shortened
   * (agent/fullContent.ts brings them back on demand). */
  view?: "lite";
  signal: AbortSignal;
  /** The server answered with a stream. Events up to replayThrough are the
   * backlog it replays, not new. */
  opened?(replayThrough: number): void;
  /** One event, in order. Throwing ends the read as failed. */
  event(e: AgentEvent, replay: boolean): void;
}

/** readSessionStream reads one stream until it ends and says how. It never
 * retries: what to do after a break is the caller's (see nextBackoff). */
export async function readSessionStream(read: SessionStreamRead): Promise<SessionStreamEnd> {
  if (read.signal.aborted) return { kind: "closed" };
  // A local controller, so the watchdog and every way out below release the
  // connection without touching the caller's signal.
  const local = new AbortController();
  const relay = () => local.abort();
  read.signal.addEventListener("abort", relay);
  let silent = false;
  let lastBytesAt = Date.now();
  let watchdog: ReturnType<typeof setInterval> | undefined;
  try {
    // fetch + ReadableStream rather than EventSource: the stream needs an
    // Authorization header, and EventSource cannot set one.
    const res = await fetch(streamURL(read.sessionId, read.from, read.epoch, read.view), { headers: authHeaders(), signal: local.signal });
    if (read.signal.aborted) return { kind: "closed" };
    if (!res.ok || !res.body) return { kind: "refused", status: res.status };
    const replayThrough = browserStreamBacklogThrough(res.headers?.get("X-Pogo-Stream-Backlog-Through") ?? null);
    read.opened?.(replayThrough);
    if (read.signal.aborted) return { kind: "closed" };
    lastBytesAt = Date.now();
    watchdog = setInterval(() => {
      if (Date.now() - lastBytesAt > STREAM_SILENT_MS) {
        silent = true;
        local.abort();
      }
    }, STREAM_TICK_MS);
    const reader = res.body.getReader();
    const decoder = new TextDecoder("utf-8");
    let buffer = "";
    // Where the next search for a frame boundary starts: a snapshot can be
    // megabytes long, and rescanning it from the top on every read is slow.
    let scanFrom = 0;
    for (;;) {
      const { done, value } = await readUnlessAborted(reader, local.signal);
      if (silent) return { kind: "silent" };
      if (read.signal.aborted) return { kind: "closed" };
      if (done) return { kind: "ended" };
      // Keepalives count: the watchdog watches bytes, not events.
      lastBytesAt = Date.now();
      buffer += decoder.decode(value, { stream: true });
      let sep: number;
      while ((sep = buffer.indexOf("\n\n", scanFrom)) !== -1) {
        const frame = buffer.slice(0, sep);
        buffer = buffer.slice(sep + 2);
        scanFrom = 0;
        const e = parseFrame(frame);
        if (e) read.event(e, e.seq <= replayThrough);
        if (read.signal.aborted) return { kind: "closed" };
      }
      scanFrom = Math.max(0, buffer.length - 1);
    }
  } catch (err) {
    if (silent) return { kind: "silent" };
    if (read.signal.aborted) return { kind: "closed" };
    return { kind: "failed", message: (err as Error)?.message };
  } finally {
    clearInterval(watchdog);
    read.signal.removeEventListener("abort", relay);
    // Whatever ended the read, the connection goes back to the browser now:
    // it allows only a few per host, and a forgotten body would hold one.
    local.abort();
  }
}

/** One read that settles as soon as the signal aborts. Browsers end a pending
 * read when its request is aborted; this makes every way out (the watchdog, a
 * close) independent of that, without cancelling a body someone may hold. */
function readUnlessAborted(reader: ReadableStreamDefaultReader<Uint8Array>, signal: AbortSignal): Promise<ReadableStreamReadResult<Uint8Array>> {
  return new Promise((resolve, reject) => {
    const aborted = () => reject(new DOMException("The stream was closed.", "AbortError"));
    if (signal.aborted) { aborted(); return; }
    signal.addEventListener("abort", aborted, { once: true });
    reader.read().then(
      (result) => { signal.removeEventListener("abort", aborted); resolve(result); },
      (err) => { signal.removeEventListener("abort", aborted); reject(err); },
    );
  });
}

/** The retry schedule after a break: 0.5s, doubling, at most 5s. */
export function nextBackoff(current: number): number {
  return Math.min(current * 2, 5000);
}
export const FIRST_BACKOFF_MS = 500;

/** How long a tab may be out of sight before its live streams let go. */
export const AWAY_GRACE_MS = 10_000;

/**
 * watchTabAway calls away() once the tab has been hidden for AWAY_GRACE_MS,
 * and back() when it is shown again after that.
 *
 * Over plain HTTP a browser keeps at most six connections to one host, for
 * all its tabs together, and every live stream holds one for as long as it is
 * open. Tabs left open in the background would otherwise keep theirs, and the
 * tab in front would wait for a free connection before it could open anything
 * (a session, a peek, a page of the list). A stream that lets go resumes from
 * its last event when the tab comes back.
 */
export function watchTabAway(handlers: { away(): void; back(): void }, graceMs = AWAY_GRACE_MS): () => void {
  if (typeof document === "undefined" || typeof document.addEventListener !== "function") return () => {};
  let timer: ReturnType<typeof setTimeout> | undefined;
  let gone = false;
  const changed = () => {
    if (document.visibilityState === "hidden") {
      if (gone || timer !== undefined) return;
      timer = setTimeout(() => {
        timer = undefined;
        gone = true;
        handlers.away();
      }, graceMs);
      return;
    }
    clearTimeout(timer);
    timer = undefined;
    if (gone) {
      gone = false;
      handlers.back();
    }
  };
  document.addEventListener("visibilitychange", changed);
  // A tab opened in the background starts hidden.
  changed();
  return () => {
    clearTimeout(timer);
    document.removeEventListener("visibilitychange", changed);
  };
}
