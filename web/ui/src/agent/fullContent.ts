import { inject, provide, type InjectionKey } from "vue";
import type { Message, ToolResult } from "@/api/types";

// Lite snapshots (web/snapshot_lite.go, docs/session-storage.md §3.1): a
// conversation opens with its older exchanges' long thinking and long
// display-only tool output shortened, listed in the snapshot's `clipped`.
// Whatever shows such a part in full asks for it here first; the loader
// fetches it from /api/sessions/{id}/full and puts it in place in the stream's
// own state, so every view of that state sees the whole text from then on.

/** What a lite snapshot shortened, with each part's full size in bytes. */
export interface ClippedParts {
  results?: Record<string, number>;
  thinking?: Record<string, number>;
}

export interface FullContentRequest {
  calls?: string[];
  messages?: string[];
}

export interface FullContentResponse {
  results: Record<string, ToolResult>;
  messages: Message[];
}

export interface FullContent {
  /** Whether this call's result text is still the shortened one. */
  resultClipped(callId: string): boolean;
  /** Whether this message's thinking is still the shortened one. */
  thinkingClipped(messageId: string): boolean;
  /** Fetch the full parts and put them in place; rejects when the fetch fails. */
  complete(request: FullContentRequest): Promise<void>;
}

export const fullContentKey: InjectionKey<FullContent> = Symbol("fullContent");

export function provideFullContent(value: FullContent) {
  provide(fullContentKey, value);
}

export function useFullContent(): FullContent | undefined {
  return inject(fullContentKey, undefined);
}

/** clippedWithout drops the parts a response brought in full. */
export function clippedWithout(clipped: ClippedParts | null | undefined, response: FullContentResponse): ClippedParts | null {
  if (!clipped) return null;
  const results = { ...clipped.results };
  const thinking = { ...clipped.thinking };
  for (const id of Object.keys(response.results)) delete results[id];
  for (const message of response.messages) delete thinking[message.id];
  const next: ClippedParts = {};
  if (Object.keys(results).length) next.results = results;
  if (Object.keys(thinking).length) next.thinking = thinking;
  return next.results || next.thinking ? next : null;
}

/**
 * createFullContentLoader serves complete() for one stream's state. Parts
 * asked for in the same tick go out as one request (an exchange opening its
 * work log mounts several calls at once), and a part already on its way is
 * not asked for again.
 */
export function createFullContentLoader(options: {
  /** The conversation whose state this is, or null between conversations. */
  session(): string | null;
  clipped(): ClippedParts | null | undefined;
  fetch(sessionId: string, request: Required<FullContentRequest>): Promise<FullContentResponse>;
  /** Put a response in place, when the conversation is still the same one. */
  apply(sessionId: string, response: FullContentResponse): void;
}): FullContent {
  const inFlight = new Map<string, Promise<void>>();
  let batch: { sessionId: string; calls: Set<string>; messages: Set<string>; done: Promise<void> } | null = null;

  function resultClipped(callId: string) {
    return options.clipped()?.results?.[callId] !== undefined;
  }
  function thinkingClipped(messageId: string) {
    return options.clipped()?.thinking?.[messageId] !== undefined;
  }
  function complete(request: FullContentRequest): Promise<void> {
    const sessionId = options.session();
    if (!sessionId) return Promise.resolve();
    const wanted: Promise<void>[] = [];
    const keys: Array<[string, "calls" | "messages", string]> = [
      ...(request.calls ?? []).filter(resultClipped).map((id): [string, "calls", string] => [`${sessionId}:c:${id}`, "calls", id]),
      ...(request.messages ?? []).filter(thinkingClipped).map((id): [string, "messages", string] => [`${sessionId}:m:${id}`, "messages", id]),
    ];
    for (const [key, kind, id] of keys) {
      const pending = inFlight.get(key);
      if (pending) {
        wanted.push(pending);
        continue;
      }
      if (!batch || batch.sessionId !== sessionId) {
        const current = { sessionId, calls: new Set<string>(), messages: new Set<string>(), done: Promise.resolve() };
        current.done = Promise.resolve().then(async () => {
          if (batch === current) batch = null;
          try {
            const response = await options.fetch(sessionId, { calls: [...current.calls], messages: [...current.messages] });
            if (options.session() === sessionId) options.apply(sessionId, response);
          } finally {
            for (const callId of current.calls) inFlight.delete(`${sessionId}:c:${callId}`);
            for (const messageId of current.messages) inFlight.delete(`${sessionId}:m:${messageId}`);
          }
        });
        batch = current;
      }
      batch[kind].add(id);
      inFlight.set(key, batch.done);
      wanted.push(batch.done);
    }
    return Promise.all([...new Set(wanted)]).then(() => undefined);
  }
  return { resultClipped, thinkingClipped, complete };
}
