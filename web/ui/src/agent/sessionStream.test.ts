import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AgentEvent } from "@/api/types";

const host = vi.hoisted(() => ({ fetch: vi.fn() }));
vi.mock("@/api/client", () => ({ authHeaders: () => ({ Authorization: "Bearer test" }),
  streamURL: (id: string, from?: number, epoch?: string) => `/api/sessions/${id}/stream${from === undefined ? "" : `?from=${from}${epoch ? `&epoch=${epoch}` : ""}`}` }));
import { readSessionStream, STREAM_SILENT_MS, watchTabAway, type SessionStreamEnd } from "./sessionStream";

const flush = async () => { for (let i = 0; i < 20; i++) await Promise.resolve(); };
function wire(headers: Record<string, string> = {}) {
  let controller!: ReadableStreamDefaultController<Uint8Array>;
  const body = new ReadableStream<Uint8Array>({ start(value) { controller = value; } });
  return { response: new Response(body, { status: 200, headers: { "Content-Type": "text/event-stream", ...headers } }),
    raw(text: string) { controller.enqueue(new TextEncoder().encode(text)); },
    close() { controller.close(); } };
}
const frame = (seq: number, type: AgentEvent["type"]) => `id: ${seq}\nevent: ${type}\ndata: ${JSON.stringify({ seq, type, ts: seq })}\n\n`;

beforeEach(() => { vi.useFakeTimers(); vi.stubGlobal("fetch", host.fetch); host.fetch.mockReset(); });
afterEach(() => { vi.clearAllTimers(); vi.useRealTimers(); vi.unstubAllGlobals(); });

describe("one read of a session's stream", () => {
  it("asks for a snapshot or resumes, splits frames across reads and marks the replayed backlog", async () => {
    const stream = wire({ "X-Pogo-Stream-Backlog-Through": "11" }); host.fetch.mockResolvedValue(stream.response);
    const seen: [number, boolean][] = []; let opened = -1;
    const done = readSessionStream({ sessionId: "s1", from: 10, epoch: "instance-aaaaaaaaaaaa", signal: new AbortController().signal,
      opened(through) { opened = through; }, event(e, replay) { seen.push([e.seq, replay]); } });
    await flush();
    expect(host.fetch).toHaveBeenCalledWith("/api/sessions/s1/stream?from=10&epoch=instance-aaaaaaaaaaaa", expect.objectContaining({ headers: { Authorization: "Bearer test" } }));
    expect(opened).toBe(11);
    const text = frame(11, "token") + ":\n\n" + frame(12, "message");
    // Every split point, the boundary between two frames included.
    const cut = text.indexOf("\n\n") + 1;
    stream.raw(text.slice(0, 5)); stream.raw(text.slice(5, cut)); stream.raw(text.slice(cut, cut + 1)); stream.raw(text.slice(cut + 1)); await flush();
    expect(seen).toEqual([[11, true], [12, false]]);
    stream.close();
    await expect(done).resolves.toEqual({ kind: "ended" });
  });

  it("calls a stream that says nothing for 45s dead, and lets its connection go", async () => {
    const stream = wire(); host.fetch.mockResolvedValue(stream.response);
    let end: SessionStreamEnd | undefined;
    void readSessionStream({ sessionId: "s1", signal: new AbortController().signal, event() {} }).then(value => { end = value; });
    await flush();
    // Keepalives count as life.
    await vi.advanceTimersByTimeAsync(30_000); stream.raw(":\n\n"); await flush();
    await vi.advanceTimersByTimeAsync(30_000); expect(end).toBeUndefined();
    await vi.advanceTimersByTimeAsync(STREAM_SILENT_MS); await flush();
    expect(end).toEqual({ kind: "silent" });
    expect((host.fetch.mock.calls[0]![1].signal as AbortSignal).aborted).toBe(true);
  });

  it("reports a refusal, a failure and a close for what they are, and always releases the connection", async () => {
    host.fetch.mockResolvedValueOnce(new Response("no", { status: 404 }));
    await expect(readSessionStream({ sessionId: "s1", signal: new AbortController().signal, event() {} })).resolves.toEqual({ kind: "refused", status: 404 });

    // An event the caller cannot apply ends the read as failed, and its body is not left open.
    const bad = wire(); host.fetch.mockResolvedValueOnce(bad.response);
    const failing = readSessionStream({ sessionId: "s1", signal: new AbortController().signal, event() { throw new Error("cannot fold"); } });
    await flush(); bad.raw(frame(1, "snapshot"));
    await expect(failing).resolves.toEqual({ kind: "failed", message: "cannot fold" });
    expect((host.fetch.mock.calls[1]![1].signal as AbortSignal).aborted).toBe(true);

    const open = wire(); host.fetch.mockResolvedValueOnce(open.response);
    const caller = new AbortController();
    const closing = readSessionStream({ sessionId: "s1", signal: caller.signal, event() {} });
    await flush(); caller.abort();
    await expect(closing).resolves.toEqual({ kind: "closed" });
    expect((host.fetch.mock.calls[2]![1].signal as AbortSignal).aborted).toBe(true);

    host.fetch.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    await expect(readSessionStream({ sessionId: "s1", signal: new AbortController().signal, event() {} })).resolves.toEqual({ kind: "failed", message: "Failed to fetch" });
  });
});

describe("a tab out of sight", () => {
  const page = { visibilityState: "visible" as DocumentVisibilityState };
  const show = (state: DocumentVisibilityState) => { page.visibilityState = state; (globalThis.document as unknown as EventTarget).dispatchEvent(new Event("visibilitychange")); };
  beforeEach(() => {
    page.visibilityState = "visible";
    const doc = new EventTarget(); Object.defineProperty(doc, "visibilityState", { get: () => page.visibilityState }); vi.stubGlobal("document", doc);
  });

  it("lets go only after the grace period, and comes back when shown", async () => {
    const away = vi.fn(), back = vi.fn();
    const stop = watchTabAway({ away, back }, 10_000);
    show("hidden"); await vi.advanceTimersByTimeAsync(9_000); show("visible");
    expect(away).not.toHaveBeenCalled(); expect(back).not.toHaveBeenCalled();
    show("hidden"); await vi.advanceTimersByTimeAsync(10_000);
    expect(away).toHaveBeenCalledTimes(1);
    show("hidden"); await vi.advanceTimersByTimeAsync(30_000); expect(away).toHaveBeenCalledTimes(1);
    show("visible"); expect(back).toHaveBeenCalledTimes(1);
    stop(); show("hidden"); await vi.advanceTimersByTimeAsync(30_000); expect(away).toHaveBeenCalledTimes(1);
  });

  it("counts a tab opened in the background as out of sight", async () => {
    page.visibilityState = "hidden";
    const away = vi.fn();
    watchTabAway({ away, back() {} }, 10_000);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(away).toHaveBeenCalledTimes(1);
  });
});
