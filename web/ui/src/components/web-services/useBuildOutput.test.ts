import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick, reactive } from "vue";
import type { WebServiceLog } from "@/api/webServices";
import { LOG_PAGE_BYTES, type LogTailAsk } from "@/api/webUnits";
vi.mock("@/i18n", async original => ({ ...await original<object>(), gt: (key: string) => key }));
import { OUTPUT_LIMIT, readWhole, TAIL_LINES, useOutput, type OutputRead, type OutputSource } from "./useBuildOutput";

const scopes: ReturnType<typeof effectScope>[] = [];
beforeEach(() => { vi.useFakeTimers(); });
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); vi.useRealTimers(); vi.unstubAllGlobals(); });
const flush = async () => { for (let i = 0; i < 30; i++) await Promise.resolve(); await nextTick(); };
const page = (text: string, next_cursor = "", more: Partial<WebServiceLog> = {}): WebServiceLog => ({ generation: 1, from_cursor: "", text, next_cursor, truncated: false, eof: false, ...more });
const full = (letter: string) => letter.repeat(LOG_PAGE_BYTES - 1) + "\n";
type Read = (cursor: string, signal: AbortSignal) => Promise<WebServiceLog>;
interface Source { key: string; read: Read; live: boolean; paused: boolean }
function mount(read: Read, start: Partial<Source> = {}) {
  const scope = effectScope(); scopes.push(scope);
  const state = reactive({ source: { key: "run", read, live: true, paused: false, ...start } as Source | null });
  const output = scope.run(() => useOutput(() => state.source))!;
  return { output, state, scope };
}

describe("reading an output", () => {
  it("reads to the end there is for now, and looks again while more may come", async () => {
    const read = vi.fn<Read>().mockResolvedValueOnce(page(full("a"), "c1")).mockResolvedValueOnce(page("b\n", "c2")).mockResolvedValueOnce(page("", "c2")).mockResolvedValueOnce(page("c\n", "c3"));
    const { output } = mount(read); await flush();
    // A full page is followed at once, the one that is not full is the end for now.
    expect(read.mock.calls.map(call => call[0])).toEqual(["", "c1"]); expect(output.text.value).toBe(`${full("a")}b\n`); expect(output.loading.value).toBe(false);
    await vi.advanceTimersByTimeAsync(3000); await flush(); expect(read.mock.calls.map(call => call[0])).toEqual(["", "c1", "c2"]);
    await vi.advanceTimersByTimeAsync(3000); await flush(); expect(output.text.value.endsWith("b\nc\n")).toBe(true);
  });
  it("stops at the end, and once nothing more can come", async () => {
    const ended = vi.fn<Read>().mockResolvedValue(page("done\n", "c1", { eof: true }));
    const { output } = mount(ended, { live: false }); await flush();
    expect(output.ended.value).toBe(true); await vi.advanceTimersByTimeAsync(60_000); expect(ended).toHaveBeenCalledOnce();
    const stopped = vi.fn<Read>().mockResolvedValue(page("last\n", "c1"));
    mount(stopped, { live: false }); await flush(); await vi.advanceTimersByTimeAsync(60_000); expect(stopped).toHaveBeenCalledOnce();
  });
  it("goes on past an end while the service is said to run: it is about to print", async () => {
    const read = vi.fn<Read>().mockResolvedValueOnce(page("", "c1", { eof: true })).mockResolvedValueOnce(page("up\n", "c2"));
    const { output, state } = mount(read); await flush();
    expect(output.ended.value).toBe(false); await vi.advanceTimersByTimeAsync(3000); await flush(); expect(output.text.value).toBe("up\n");
    // Once it does not run any more, the end is the end.
    read.mockResolvedValue(page("bye\n", "c3", { eof: true })); state.source!.live = false; await flush(); output.more(); await flush();
    expect(output.text.value).toBe("up\nbye\n"); expect(output.ended.value).toBe(true);
  });
  it("waits a while for a service that has nowhere to print to yet, and then says so", async () => {
    const none = Object.assign(new Error("x"), { status: 409, code: "LOG_UNAVAILABLE" });
    const read = vi.fn<Read>().mockRejectedValueOnce(none).mockRejectedValueOnce(none).mockResolvedValueOnce(page("up\n", "c1")).mockResolvedValue(page("", "c1"));
    const { output } = mount(read); await flush(); expect(output.error.value).toBe(""); expect(output.loading.value).toBe(false);
    await vi.advanceTimersByTimeAsync(1500); await flush(); expect(output.error.value).toBe("");
    await vi.advanceTimersByTimeAsync(1500); await flush(); expect(output.text.value).toBe("up\n");
    const never = vi.fn<Read>().mockRejectedValue(none), gone = mount(never).output; await flush();
    for (let i = 0; i < 8; i++) { expect(gone.error.value).toBe(""); await vi.advanceTimersByTimeAsync(1500); await flush(); }
    expect(gone.error.value).not.toBe("");
    // One that does not run is not waited for.
    const over = mount(vi.fn<Read>().mockRejectedValue(none), { live: false }).output; await flush(); expect(over.error.value).not.toBe("");
  });
  it("waits while it is put aside, and looks at once when it is not any more", async () => {
    const read = vi.fn<Read>().mockResolvedValue(page("x\n", "c1"));
    const { state } = mount(read, { paused: true }); await flush();
    expect(read).toHaveBeenCalledOnce(); await vi.advanceTimersByTimeAsync(60_000); expect(read).toHaveBeenCalledOnce();
    state.source!.paused = false; await flush(); expect(read).toHaveBeenCalledTimes(2);
  });
  it("does not look while the page cannot be seen", async () => {
    const page_ = { visibilityState: "hidden" }; vi.stubGlobal("document", page_);
    const read = vi.fn<Read>().mockResolvedValue(page("x\n", "c1"));
    mount(read); await flush(); expect(read).toHaveBeenCalledOnce();
    await vi.advanceTimersByTimeAsync(9000); expect(read).toHaveBeenCalledOnce();
    page_.visibilityState = "visible"; await vi.advanceTimersByTimeAsync(3000); await flush(); expect(read).toHaveBeenCalledTimes(2);
  });
  it("says what went wrong, keeps what was read, and tries again", async () => {
    const read = vi.fn<Read>().mockResolvedValueOnce(page("one\n", "c1")).mockRejectedValueOnce(Object.assign(new Error("boom"), { status: 500 })).mockResolvedValueOnce(page("two\n", "c2"));
    const { output } = mount(read); await flush();
    await vi.advanceTimersByTimeAsync(3000); await flush(); expect(output.error.value).not.toBe(""); expect(output.text.value).toBe("one\n");
    await vi.advanceTimersByTimeAsync(6000); await flush(); expect(output.error.value).toBe(""); expect(output.text.value).toBe("one\ntwo\n");
  });
  it("starts over when the server no longer knows where it was", async () => {
    const read = vi.fn<Read>().mockResolvedValueOnce(page("old\n", "c1")).mockRejectedValueOnce(Object.assign(new Error("x"), { status: 400, code: "INVALID_LOG_CURSOR" })).mockResolvedValueOnce(page("new\n", "d1"));
    const { output } = mount(read); await flush(); await vi.advanceTimersByTimeAsync(3000); await flush();
    expect(read.mock.calls.map(call => call[0])).toEqual(["", "c1", ""]); expect(output.text.value).toBe("new\n"); expect(output.error.value).toBe("");
  });
  it("says what the last page said of itself, and forgets it with its output", async () => {
    const read = vi.fn<Read>().mockResolvedValue(page("now\n", "c1", { eof: true, run: "current", has_previous: true, started_at: "2026-12-04T09:00:00Z" }));
    const { output, state } = mount(read, { live: false }); await flush();
    expect(output.last.value).toEqual({ generation: 1, from_cursor: "", next_cursor: "c1", truncated: false, eof: true, run: "current", has_previous: true, started_at: "2026-12-04T09:00:00Z" });
    state.source = null; await flush(); expect(output.last.value).toBeNull();
  });
  it("gives up a page that does not come", async () => {
    const read = vi.fn<Read>().mockImplementation((_cursor: string, signal: AbortSignal) => new Promise((_, reject) => signal.addEventListener("abort", () => reject(signal.reason), { once: true })));
    const { output } = mount(read); await flush(); expect(output.loading.value).toBe(true);
    await vi.advanceTimersByTimeAsync(30_000); await flush(); expect(output.loading.value).toBe(false); expect(output.error.value).toBe("");
  });
  it("reads the next output afresh, and drops what comes of the one before", async () => {
    let late!: (value: WebServiceLog) => void;
    const first = vi.fn<Read>().mockReturnValue(new Promise<WebServiceLog>(resolve => { late = resolve; })), second = vi.fn<Read>().mockResolvedValue(page("second\n", "x", { eof: true }));
    const { output, state } = mount(first); await flush();
    state.source = { key: "other", read: second, live: true, paused: false }; await flush(); expect(output.text.value).toBe("second\n");
    late(page("late\n", "c1")); await flush(); expect(output.text.value).toBe("second\n"); expect((first.mock.calls[0]![1] as AbortSignal).aborted).toBe(true);
    state.source = null; await flush(); expect(output.text.value).toBe(""); expect(output.loading.value).toBe(false);
  });
  it("keeps the end of a very long one, from the beginning of a line, and says so", async () => {
    const long = `${"x".repeat(99)}\n`.repeat(OUTPUT_LIMIT / 100 + 10) + "the end\n";
    const { output } = mount(vi.fn<Read>().mockResolvedValue(page(long, "c1", { eof: true }))); await flush();
    expect(output.text.value.length).toBeLessThanOrEqual(OUTPUT_LIMIT); expect(output.text.value.startsWith("x".repeat(99))).toBe(true); expect(output.cut.value).toBe(true);
  });
  it("says when the server kept only the end", async () => {
    const { output } = mount(vi.fn<Read>().mockResolvedValue(page("tail\n", "c1", { eof: true, truncated: true }))); await flush();
    expect(output.cut.value).toBe(true);
  });
  it("looks no more once it is gone", async () => {
    const read = vi.fn<Read>().mockResolvedValue(page("x\n", "c1"));
    const { scope } = mount(read); await flush(); scope.stop(); await vi.advanceTimersByTimeAsync(60_000); expect(read).toHaveBeenCalledOnce();
  });
});

/**
 * A server that reads a log as the runner does (webservice/docker_runner_runs.go): a cursor is "@" and where it is; from
 * the end, whole lines and at most a page; what follows a cursor where it fits on a page, else the end.
 */
function logServer(text: string, { fromEnd = true, kept = true } = {}) {
  const server = { text, reads: [] as { cursor: string; tail?: LogTailAsk }[] };
  const at = (cursor: string) => Number(cursor.slice(1));
  const startOf = (end: number, lines: number) => {
    let start = end;
    for (let n = 0; n < lines && start > 0; n++) start = start > 1 ? server.text.lastIndexOf("\n", start - 2) + 1 : 0;
    if (end - start <= LOG_PAGE_BYTES) return start;
    // What fits on a page, from the first line that begins in it.
    const line = server.text.indexOf("\n", end - LOG_PAGE_BYTES) + 1;
    return line > 0 && line < end ? line : end - LOG_PAGE_BYTES;
  };
  const endPage = (start: number, end: number): WebServiceLog => page(server.text.slice(start, end), `@${end}`, { tail: true, from_cursor: `@${start}`, ...(start ? { before_cursor: `@${start}` } : {}), truncated: !kept });
  const read = vi.fn<OutputRead>(async (cursor, _signal, tail) => {
    server.reads.push({ cursor, ...(tail ? { tail } : {}) });
    if (!tail || !fromEnd) {
      const from = cursor ? at(cursor) : 0, end = Math.min(server.text.length, from + LOG_PAGE_BYTES);
      return page(server.text.slice(from, end), `@${end}`, { from_cursor: cursor });
    }
    if (tail.before) return endPage(startOf(at(tail.before), tail.lines), at(tail.before));
    if (cursor && server.text.length - at(cursor) <= LOG_PAGE_BYTES) {
      return page(server.text.slice(at(cursor)), `@${server.text.length}`, { tail: true, from_cursor: cursor, ...(at(cursor) ? { before_cursor: cursor } : {}) });
    }
    return endPage(startOf(server.text.length, tail.lines), server.text.length);
  });
  return Object.assign(server, { read });
}
const numbered = (from: number, to: number) => Array.from({ length: to - from + 1 }, (_, i) => `line ${from + i}\n`).join("");
function mountFromEnd(read: OutputRead, start: Partial<OutputSource> = {}) {
  const scope = effectScope(); scopes.push(scope);
  const state = reactive({ source: { key: "run", read, live: true, paused: false, tail: TAIL_LINES, ...start } as OutputSource | null });
  const output = scope.run(() => useOutput(() => state.source))!;
  return { output, state, scope };
}

describe("reading a log from its end", () => {
  it("reads its last lines first, and the ones before them when asked, a page at a time, up to where the run began", async () => {
    const server = logServer(numbered(1, 500));
    const { output } = mountFromEnd(server.read); await flush();
    expect(server.reads).toEqual([{ cursor: "", tail: { lines: 200 } }]);
    expect(output.text.value).toBe(numbered(301, 500)); expect(output.head.value).toBe("more"); expect(output.above.value).toBe(0);
    void output.earlier(); expect(output.head.value).toBe("loading"); await flush();
    expect(server.reads[1]).toEqual({ cursor: "", tail: { lines: 200, before: `@${numbered(1, 300).length}` } });
    expect(output.text.value).toBe(numbered(101, 500)); expect([output.head.value, output.above.value]).toEqual(["more", 200]);
    await output.earlier(); expect(output.text.value).toBe(numbered(1, 500)); expect([output.head.value, output.above.value]).toEqual(["start", 300]);
    // At the beginning there is nothing more to ask for.
    await output.earlier(); expect(server.reads).toHaveLength(3);
  });
  it("says when the beginning of the run was not kept", async () => {
    const { output } = mountFromEnd(logServer(numbered(1, 50), { kept: false }).read); await flush();
    expect(output.head.value).toBe("gone"); expect(output.cut.value).toBe(false);
  });
  it("follows the end as it grows, and goes to the end when more came than a page holds", async () => {
    const server = logServer(numbered(1, 10));
    const { output } = mountFromEnd(server.read); await flush();
    expect(output.head.value).toBe("start");
    server.text += "line 11\n";
    await vi.advanceTimersByTimeAsync(3000); await flush();
    expect(server.reads[1]).toEqual({ cursor: `@${numbered(1, 10).length}`, tail: { lines: 200 } });
    expect(output.text.value).toBe(numbered(1, 11)); expect(output.head.value).toBe("start");
    server.text += numbered(12, 9000);
    await vi.advanceTimersByTimeAsync(3000); await flush();
    expect(output.text.value).toBe(numbered(8801, 9000)); expect(output.head.value).toBe("more");
  });
  it("reads from the beginning, all of it, where the server reads no other way", async () => {
    const server = logServer(numbered(1, 20000), { fromEnd: false });
    const { output } = mountFromEnd(server.read); await flush();
    expect(output.text.value).toBe(numbered(1, 20000)); expect(output.head.value).toBe("");
    expect(server.reads.slice(1).every(read => !read.tail)).toBe(true);
    await output.earlier(); expect(server.reads.every(read => !read.tail?.before)).toBe(true);
  });
  it("reads from the beginning again where the server stops reading from the end", async () => {
    const server = logServer(numbered(1, 10));
    const { output } = mountFromEnd(server.read); await flush();
    expect(output.head.value).toBe("start");
    const plain = logServer(numbered(1, 12), { fromEnd: false });
    server.read.mockImplementation(plain.read);
    await vi.advanceTimersByTimeAsync(3000); await flush();
    expect(output.text.value).toBe(numbered(1, 12)); expect(output.head.value).toBe("");
  });
  it("keeps what is on show while the end is read again: another run began", async () => {
    const server = logServer(numbered(1, 10));
    const { output } = mountFromEnd(server.read); await flush();
    let answer!: (value: WebServiceLog) => void;
    server.read.mockRejectedValueOnce(Object.assign(new Error("x"), { status: 409, code: "INVALID_LOG_CURSOR" })).mockReturnValueOnce(new Promise<WebServiceLog>(resolve => { answer = resolve; }));
    await vi.advanceTimersByTimeAsync(3000); await flush();
    expect(output.text.value).toBe(numbered(1, 10));
    answer(page("new run\n", "@8", { tail: true, from_cursor: "@0" })); await flush();
    expect(output.text.value).toBe("new run\n"); expect(output.head.value).toBe("start");
  });
  it("reads the end again when what was above is gone, and says when reading it failed", async () => {
    const server = logServer(numbered(1, 500));
    const { output } = mountFromEnd(server.read); await flush();
    server.read.mockRejectedValueOnce(Object.assign(new Error("x"), { status: 409, code: "INVALID_LOG_CURSOR" }));
    server.text = numbered(1000, 1300);
    await output.earlier(); await flush();
    expect(output.text.value).toBe(numbered(1101, 1300)); expect(output.head.value).toBe("more");
    server.read.mockRejectedValueOnce(Object.assign(new Error("boom"), { status: 500 }));
    await output.earlier(); expect(output.head.value).toBe("failed"); expect(output.earlierError.value).not.toBe("");
    await output.earlier(); expect(output.head.value).toBe("start"); expect(output.text.value).toBe(numbered(1000, 1300));
  });
  it("lets the beginning go past what the page holds, up to where a page began, and reads it from there again", async () => {
    // A thousand bytes a line: a page holds 65 of them.
    const line = (n: number) => `${String(n).padStart(8, "0")} ${"x".repeat(990)}\n`, lines = (from: number, count: number) => Array.from({ length: count }, (_, i) => line(from + i)).join("");
    const server = logServer(lines(0, 300));
    const { output } = mountFromEnd(server.read); await flush();
    expect(output.text.value).toBe(lines(235, 65));
    let next = 300;
    for (; next < 2000; next += 47) { server.text += lines(next, 47); await vi.advanceTimersByTimeAsync(3000); await flush(); }
    const first = Number(output.text.value.slice(0, 8));
    expect(output.text.value).toBe(lines(first, next - first)); expect(output.text.value.length).toBeLessThanOrEqual(OUTPUT_LIMIT);
    expect(first).toBeGreaterThan(235); expect(output.head.value).toBe("more");
    // Read back, it goes on into what is on show.
    await output.earlier();
    expect(output.text.value).toBe(lines(first - 65, next - first + 65));
  });
  it("reads all of it to look through, as far as the page holds it", async () => {
    const server = logServer(numbered(1, 30000));
    const { output } = mountFromEnd(server.read); await flush();
    await output.earlier(true);
    expect(server.reads.slice(1).every(read => read.tail?.lines === 2000)).toBe(true);
    expect(output.text.value).toBe(numbered(1, 30000)); expect(output.head.value).toBe("start");
  });
  it("drops lines from before that come after another run was asked for", async () => {
    const server = logServer(numbered(1, 500));
    const { output, state } = mountFromEnd(server.read); await flush();
    let answer!: (value: WebServiceLog) => void;
    server.read.mockReturnValueOnce(new Promise<WebServiceLog>(resolve => { answer = resolve; }));
    const asked = output.earlier(); await flush();
    state.source = { key: "previous", read: logServer("before\n").read, live: false, paused: false, tail: TAIL_LINES }; await flush();
    answer(page("late\n", "@1", { tail: true, from_cursor: "@0" })); await asked; await flush();
    expect(output.text.value).toBe("before\n"); expect(output.head.value).toBe("start");
  });
});

describe("an output for keeping", () => {
  it("is every page of it", async () => {
    const read = vi.fn<Read>().mockResolvedValueOnce(page("a\n", "c1")).mockResolvedValueOnce(page("b\n", "c2")).mockResolvedValueOnce(page("", "c2"));
    expect(await readWhole(read, new AbortController().signal)).toBe("a\nb\n"); expect(read.mock.calls.map(call => call[0])).toEqual(["", "c1", "c2"]);
  });
  it("ends where the server says it does", async () => {
    const read = vi.fn<Read>().mockResolvedValue(page("a\n", "c1", { eof: true }));
    expect(await readWhole(read, new AbortController().signal)).toBe("a\n"); expect(read).toHaveBeenCalledOnce();
  });
});
