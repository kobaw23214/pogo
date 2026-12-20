import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick, ref, type EffectScope } from "vue";
import type { DiagramRepair, DiagramRepairRequest } from "@/api/types";
import { i18n, SUPPORTED_LOCALES } from "@/i18n";

const mock = vi.hoisted(() => ({ repairDiagram: vi.fn() }));
vi.mock("@/api/client", () => ({ api: { repairDiagram: mock.repairDiagram } }));
import { forgetBlockRepairs, REMEMBERED_BLOCKS, useBlockRepair, type BlockCheck, type BlockRepair } from "./blockRepair";

// The mechanism every drawn block shares, with a check that stands for the
// block's own (a text draws when it starts with "ok"), a fix that stands for
// its safe fixes, and the server as a script of answers.
const check = (text: string): BlockCheck<string> => (text.startsWith("ok") ? { ok: true, value: `drawn:${text}` } : { ok: false, error: `bad: ${text}`, detail: `parser: ${text}` });
const asyncCheck = (text: string) => Promise.resolve(check(text));
const fixes = (text: string) => (text.startsWith("mendable") ? [`ok, mended from ${text}`] : []);

type Answer = Partial<DiagramRepair> | Error;
function serve(...answers: Answer[]) {
  mock.repairDiagram.mockImplementation(async () => {
    const answer = answers.length > 1 ? answers.shift()! : answers[0]!;
    if (answer instanceof Error) throw answer;
    return { kind: "mermaid", ...answer } as DiagramRepair;
  });
}
const asked = () => mock.repairDiagram.mock.calls.map((call) => ({ sid: call[0] as string, ...(call[1] as DiagramRepairRequest) }));
async function settle() {
  for (let i = 0; i < 20; i += 1) await Promise.resolve();
  await nextTick();
}
/** Settles until the server is asked nothing more: many blocks take their turns a few at a time. */
async function settleAll() {
  for (let still = 0, last = -1; still < 3; ) {
    await settle();
    if (mock.repairDiagram.mock.calls.length === last) still += 1;
    else [still, last] = [0, mock.repairDiagram.mock.calls.length];
  }
}
/** Requests the test answers by hand, in the order they were made. */
function hold() {
  const held: { sid: string; body: DiagramRepairRequest; answer(reply: Partial<DiagramRepair>): void }[] = [];
  mock.repairDiagram.mockImplementation((sid: string, body: DiagramRepairRequest) => new Promise((resolve) => {
    held.push({ sid, body, answer: (reply) => resolve({ kind: "mermaid", ...reply }) });
  }));
  return held;
}

let scopes: EffectScope[] = [];
function block(source: string, options: { settled?: boolean; conversation?: string | null; async?: boolean } = {}) {
  const settled = ref(options.settled ?? true);
  const text = ref(source);
  const conversation = ref("conversation" in options ? options.conversation : "s1");
  const scope = effectScope();
  scopes.push(scope);
  const repair = scope.run(() => useBlockRepair({
    kind: "mermaid",
    source: () => text.value,
    settled: () => settled.value,
    conversation: () => conversation.value,
    check: options.async ? asyncCheck : check,
    fixes,
  }))! as BlockRepair<string>;
  return { repair, settled, text, conversation, scope };
}

beforeEach(() => {
  forgetBlockRepairs();
  mock.repairDiagram.mockReset();
});
afterEach(() => {
  scopes.forEach((scope) => scope.stop());
  scopes = [];
});

describe("a drawn block that does not draw as written", () => {
  it("draws a block that checks as written, before it is first drawn, and asks nothing", () => {
    const { repair } = block("ok as written");
    expect(repair.phase).toBe("drawn");
    expect(repair.how).toBe("source");
    expect(repair.result).toBe("drawn:ok as written");
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });

  it("draws the first fix the check accepts, and asks nothing", async () => {
    const { repair } = block("mendable source", { async: true });
    expect(repair.phase).toBe("checking");
    await settle();
    expect(repair.phase).toBe("drawn");
    expect(repair.how).toBe("local");
    expect(repair.text).toBe("ok, mended from mendable source");
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });

  it("holds a broken block while its answer is written, and asks once the answer is complete", async () => {
    serve({ state: "repaired", text: "ok from the model", attempt: 1 });
    const { repair, settled } = block("broken", { settled: false });
    await settle();
    expect(repair.phase).toBe("waiting");
    expect(repair.waitsForAnswer).toBe(true);
    expect(repair.error).toBe("bad: broken");
    expect(mock.repairDiagram).not.toHaveBeenCalled();
    settled.value = true;
    await settle();
    expect(asked()).toEqual([{ sid: "s1", kind: "mermaid", source: "broken" }]);
    expect(repair.phase).toBe("drawn");
    expect(repair.how).toBe("model");
    expect(repair.text).toBe("ok from the model");
    expect(repair.result).toBe("drawn:ok from the model");
  });

  it("fails at once, with nothing to retry, where there is no conversation to ask under", async () => {
    for (const conversation of [undefined, null]) {
      const { repair } = block("broken", { conversation });
      await settle();
      expect(repair.phase).toBe("failed");
      expect(repair.canRetry).toBe(false);
    }
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });

  it("asks nothing about a block no fix can help", async () => {
    const { repair } = block("x".repeat(64 * 1024 + 1));
    await settle();
    expect(repair.phase).toBe("failed");
    expect(repair.canRetry).toBe(false);
    expect(mock.repairDiagram).not.toHaveBeenCalled();
  });

  it("mends what the model wrote too", async () => {
    serve({ state: "repaired", text: "mendable answer", attempt: 1 });
    const { repair } = block("broken");
    await settle();
    expect(repair.phase).toBe("drawn");
    expect(repair.text).toBe("ok, mended from mendable answer");
    expect(asked()).toHaveLength(1);
  });

  it("sends an answer that does not pass back with the check's message, and reports the second", async () => {
    serve(
      { state: "repaired", text: "still broken", attempt: 1, sha256: "s1" },
      { state: "repaired", text: "broken again", attempt: 2, sha256: "s2" },
      { state: "failed", code: "invalid", attempt: 2 },
    );
    const { repair } = block("broken");
    await settle();
    // Each verdict names the answer it is about, as the server named it.
    expect(asked()).toEqual([
      { sid: "s1", kind: "mermaid", source: "broken" },
      { sid: "s1", kind: "mermaid", source: "broken", rejected: { attempt: 1, sha256: "s1", error: "parser: still broken" } },
      { sid: "s1", kind: "mermaid", source: "broken", rejected: { attempt: 2, sha256: "s2", error: "parser: broken again" } },
    ]);
    expect(repair.phase).toBe("failed");
    // The source's own reason, which is what the block shows with the source.
    expect(repair.error).toBe("bad: broken");
    expect(repair.canRetry).toBe(true);
  });

  it("asks again only when retried, saying so", async () => {
    serve({ state: "failed", code: "unparsable", attempt: 2 }, { state: "repaired", text: "ok at last", attempt: 1 });
    const { repair } = block("broken");
    await settle();
    expect(repair.phase).toBe("failed");
    expect(asked()).toHaveLength(1);
    repair.retry();
    expect(repair.phase).toBe("waiting");
    await settle();
    expect(asked()[1]).toEqual({ sid: "s1", kind: "mermaid", source: "broken", retry: true });
    expect(repair.phase).toBe("drawn");
    expect(repair.text).toBe("ok at last");
  });

  it("fails a block the server will not write again, with nothing to retry", async () => {
    for (const code of ["not_in_conversation", "budget", "too_large"]) {
      forgetBlockRepairs();
      serve(Object.assign(new Error(code), { status: code === "budget" ? 403 : 422, code }));
      const { repair } = block(`broken for ${code}`);
      await settle();
      expect(repair.phase, code).toBe("failed");
      expect(repair.attempted, code).toBe(false);
      expect(repair.canRetry, code).toBe(false);
      expect(repair.unavailable, code).toBe(false);
    }
  });

  it("asks again later about a block whose request did not get through, a few times, and then offers to retry", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      serve(new TypeError("Failed to fetch"));
      const { repair } = block("broken");
      await settle();
      expect(repair.phase).toBe("waiting");
      await vi.advanceTimersByTimeAsync(10 * 60_000);
      await settle();
      const tries = mock.repairDiagram.mock.calls.length;
      expect(tries).toBeGreaterThan(1);
      expect(repair.phase).toBe("failed");
      expect(repair.unavailable).toBe(true);
      expect(repair.canRetry).toBe(true);
      await vi.advanceTimersByTimeAsync(60 * 60_000);
      expect(mock.repairDiagram.mock.calls.length).toBe(tries);
      // Not kept as this page's answer: the block drawn again asks again.
      serve({ state: "repaired", text: "ok at last", attempt: 1 });
      const again = block("broken").repair;
      await settle();
      expect(again.text).toBe("ok at last");
    } finally {
      vi.useRealTimers();
    }
  });

  it("asks once for a block a page shows twice", async () => {
    serve({ state: "repaired", text: "ok from the model", attempt: 1 });
    const first = block("broken").repair;
    const second = block("broken").repair;
    await settle();
    expect(first.text).toBe("ok from the model");
    expect(second.text).toBe("ok from the model");
    expect(asked()).toHaveLength(1);
    // Nor when the block is drawn again later.
    const third = block("broken").repair;
    await settle();
    expect(third.how).toBe("model");
    expect(asked()).toHaveLength(1);
  });

  it("asks a few at a time and queues the rest", async () => {
    const releases: (() => void)[] = [];
    mock.repairDiagram.mockImplementation(() => new Promise((resolve) => releases.push(() => resolve({ kind: "mermaid", state: "repaired", text: "ok", attempt: 1 }))));
    const blocks = ["broken 1", "broken 2", "broken 3"].map((source) => block(source).repair);
    await settle();
    expect(mock.repairDiagram).toHaveBeenCalledTimes(2);
    releases.shift()!();
    await settle();
    expect(mock.repairDiagram).toHaveBeenCalledTimes(3);
    releases.splice(0).forEach((release) => release());
    await settle();
    expect(blocks.map((repair) => repair.phase)).toEqual(["drawn", "drawn", "drawn"]);
  });

  it("drops an answer for a source that has changed since", async () => {
    let release!: () => void;
    mock.repairDiagram.mockImplementation(() => new Promise((resolve) => { release = () => resolve({ kind: "mermaid", state: "repaired", text: "ok for the old one", attempt: 1 }); }));
    const { repair, text } = block("broken");
    await settle();
    text.value = "ok, the new one";
    await settle();
    release();
    await settle();
    expect(repair.text).toBe("ok, the new one");
    expect(repair.how).toBe("source");
  });
});

describe("the page's requests", () => {
  it("gives up a request the server has not answered a little after its own time for a repair, frees its turn, and offers to retry", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      // As fetch does: a request nothing answers waits until it is aborted.
      mock.repairDiagram.mockImplementation((_sid: string, _body: DiagramRepairRequest, signal?: AbortSignal) => new Promise((_resolve, reject) => {
        signal?.addEventListener("abort", () => reject(new DOMException("The operation was aborted.", "AbortError")));
      }));
      const blocks = ["broken 1", "broken 2", "broken 3"].map((source) => block(source).repair);
      await settle();
      expect(asked().map((call) => call.source)).toEqual(["broken 1", "broken 2"]);
      await vi.advanceTimersByTimeAsync(199_000);
      expect(blocks.map((repair) => repair.phase)).toEqual(["waiting", "waiting", "waiting"]);
      await vi.advanceTimersByTimeAsync(2_000);
      await settle();
      expect(blocks.slice(0, 2).map((repair) => [repair.phase, repair.unavailable, repair.canRetry])).toEqual([["failed", true, true], ["failed", true, true]]);
      // Its turn goes to the block that was waiting for one.
      expect(asked().map((call) => call.source)).toEqual(["broken 1", "broken 2", "broken 3"]);
      // It waited longer than the server takes for a repair: not made again on its own.
      await vi.advanceTimersByTimeAsync(30 * 60_000);
      expect(asked()).toHaveLength(3);
      expect(blocks[2]!.unavailable).toBe(true);
      serve({ state: "repaired", text: "ok at last", attempt: 1 });
      blocks[0]!.retry();
      await settle();
      expect(asked()).toHaveLength(4);
      expect(blocks[0]!.phase).toBe("drawn");
    } finally {
      vi.useRealTimers();
    }
  });

  it("drops a request not yet made when every block waiting for it is gone, so the blocks on screen go first; one made is answered and remembered", async () => {
    const held = hold();
    // A conversation's answer with four blocks that do not draw; then another
    // conversation is shown instead, and its blocks with it.
    const gone = ["broken a1", "broken a2", "broken a3", "broken a4"].map((source) => block(source, { conversation: "a" }));
    await settle();
    expect(asked().map((call) => call.source)).toEqual(["broken a1", "broken a2"]);
    gone.forEach(({ scope }) => scope.stop());
    const shown = block("broken b1", { conversation: "b" }).repair;
    await settle();
    held.shift()!.answer({ state: "repaired", text: "ok from the model", attempt: 1 });
    await settle();
    expect(asked().map((call) => `${call.sid} ${call.source}`)).toEqual(["a broken a1", "a broken a2", "b broken b1"]);
    held.shift()!.answer({ state: "failed", code: "unparsable", attempt: 2 });
    held.shift()!.answer({ state: "repaired", text: "ok for b1", attempt: 1 });
    await settle();
    expect(shown.text).toBe("ok for b1");
    expect(asked()).toHaveLength(3);
    // Shown again: what was answered is drawn at once, what was not made is asked now.
    const again = ["broken a1", "broken a2", "broken a3"].map((source) => block(source, { conversation: "a" }).repair);
    await settle();
    expect(again.map((repair) => repair.phase)).toEqual(["drawn", "failed", "waiting"]);
    expect(again[0]!.how).toBe("model");
    expect(asked().map((call) => call.source)).toEqual(["broken a1", "broken a2", "broken b1", "broken a3"]);
  });

  it("writes nothing once its block is gone, and makes no request for it; what was already asked still comes into the page's memory", async () => {
    const held = hold();
    // Gone while its own check runs: never asked about.
    const checking = block("broken while checked", { async: true });
    checking.scope.stop();
    await settle();
    expect(checking.repair.phase).toBe("checking");
    expect(asked()).toHaveLength(0);
    // Gone while it was asked about: the answer that does not pass is not sent back.
    const first = block("broken");
    await settle();
    first.scope.stop();
    held.shift()!.answer({ state: "repaired", text: "still broken", attempt: 1, sha256: "s1" });
    await settle();
    expect(asked()).toHaveLength(1);
    expect(first.repair.phase).toBe("waiting");
    // An answer that passes is kept, and the block is drawn from it when shown again.
    const second = block("broken 2");
    await settle();
    second.scope.stop();
    held.shift()!.answer({ state: "repaired", text: "ok from the model", attempt: 1 });
    await settle();
    expect(second.repair.phase).toBe("waiting");
    const shownAgain = block("broken 2").repair;
    await settle();
    expect([shownAgain.phase, shownAgain.how, shownAgain.text]).toEqual(["drawn", "model", "ok from the model"]);
    expect(asked()).toHaveLength(2);
  });

  it("remembers the blocks of a long conversation when they are drawn again", async () => {
    serve({ state: "failed", code: "unparsable", attempt: 2 });
    const sources = Array.from({ length: 120 }, (_, index) => `broken ${index}`);
    const shown = sources.map((source) => block(source));
    await settleAll();
    expect(asked()).toHaveLength(120);
    shown.forEach(({ scope }) => scope.stop());
    const again = sources.map((source) => block(source).repair);
    await settleAll();
    expect(asked()).toHaveLength(120);
    expect(again.every((repair) => repair.phase === "failed" && repair.canRetry)).toBe(true);
  });

  it("forgets first the block drawn least recently", async () => {
    const remembered = REMEMBERED_BLOCKS;
    expect(remembered).toBeGreaterThanOrEqual(500);
    serve({ state: "failed", code: "unparsable", attempt: 2 });
    const sources = Array.from({ length: remembered }, (_, index) => `broken ${index}`);
    const shown = sources.map((source) => block(source));
    await settleAll();
    expect(asked()).toHaveLength(remembered);
    shown.forEach(({ scope }) => scope.stop());
    // The first is drawn again, and then a block the page has not asked about.
    block(sources[0]!);
    await settleAll();
    block("broken, one more");
    await settleAll();
    expect(asked()).toHaveLength(remembered + 1);
    block(sources[0]!);
    await settleAll();
    expect(asked()).toHaveLength(remembered + 1);
    block(sources[1]!);
    await settleAll();
    expect(asked().slice(remembered + 1).map((call) => call.source)).toEqual([sources[1]]);
  });

  it("draws a block again in every view of it when one of them is retried", async () => {
    serve({ state: "failed", code: "unparsable", attempt: 2 }, { state: "repaired", text: "ok at last", attempt: 1 });
    const first = block("broken").repair;
    const second = block("broken").repair;
    await settle();
    expect([first.phase, second.phase]).toEqual(["failed", "failed"]);
    first.retry();
    expect(second.phase).toBe("waiting");
    await settle();
    expect(asked()).toEqual([{ sid: "s1", kind: "mermaid", source: "broken" }, { sid: "s1", kind: "mermaid", source: "broken", retry: true }]);
    expect([first.phase, first.how, second.phase, second.how, second.text]).toEqual(["drawn", "model", "drawn", "model", "ok at last"]);
  });
});

describe("the request a block is asked about with", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("carries the signal it is given up by", async () => {
    const fetch = vi.fn(async () => new Response(JSON.stringify({ kind: "mermaid", state: "failed", attempt: 2 }), { status: 200 }));
    vi.stubGlobal("location", { origin: "http://pogo.test", href: "http://pogo.test/", search: "", pathname: "/" });
    vi.stubGlobal("sessionStorage", { getItem: () => "test-host-token", setItem() {} });
    vi.stubGlobal("fetch", fetch);
    const { api } = await vi.importActual<typeof import("@/api/client")>("@/api/client");
    const signal = new AbortController().signal;
    await api.repairDiagram("s/1", { kind: "mermaid", source: "x" }, signal);
    expect(fetch).toHaveBeenCalledExactlyOnceWith("/api/sessions/s%2F1/diagram-repair", expect.objectContaining({ method: "POST", signal }));
  });
});

describe("what a block without its closing fence says", () => {
  it("says only what is known in every language: it has no closing fence and may be incomplete; a finished answer's block the model did not close is one too", () => {
    const cut = (locale: string) => (i18n.global.getLocaleMessage(locale) as unknown as { blockRepair: { cut: string } }).blockRepair.cut;
    expect(Object.fromEntries(SUPPORTED_LOCALES.map((locale) => [locale, cut(locale)]))).toEqual({
      "zh-CN": "这一块缺少结束标记，内容可能不完整。",
      "zh-TW": "這一塊缺少結束標記，內容可能不完整。",
      en: "This block has no closing fence, so it may be incomplete.",
      ja: "このブロックには終わりを示す記号がないため、内容が不完全な可能性があります。",
      ko: "이 블록에는 닫는 표시가 없어 내용이 완전하지 않을 수 있습니다.",
      de: "Diesem Block fehlt die abschließende Markierung, daher ist er möglicherweise unvollständig.",
      fr: "Ce bloc n’a pas de marque de fermeture : il est peut-être incomplet.",
      es: "A este bloque le falta la marca de cierre, así que puede estar incompleto.",
    });
  });
});
