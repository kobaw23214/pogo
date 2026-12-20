import { describe, expect, it } from "vitest";
import { SIDE_EARLIER_MAX, SideQuestionError, askSideQuestion, commandsHere, earlierExchanges, knownSideError, parseSideFrame, sideQuestionPossible, type SideTurn } from "./sideQuestion";

// The side question's page half (parity 4): the stream the server writes
// (docs/side-question.md) and the thread the page keeps.

function streamed(chunks: string[], status = 200): Response {
  const encoder = new TextEncoder();
  const body = new ReadableStream<Uint8Array>({
    start(controller) {
      for (const chunk of chunks) controller.enqueue(encoder.encode(chunk));
      controller.close();
    },
  });
  return new Response(body, { status, headers: { "Content-Type": "text/event-stream" } });
}

function jsonResponse(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

function recording(response: Response) {
  const calls: { url: string; init: RequestInit }[] = [];
  const fetchImpl = (async (url: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(url), init: init ?? {} });
    return response;
  }) as typeof fetch;
  return { calls, fetchImpl };
}

describe("where a side question can be asked", () => {
  it("in the owner's own conversation, on a page of its own", () => {
    expect(sideQuestionPossible({ conversation: "s1", room: false, embedded: false })).toBe(true);
    expect(sideQuestionPossible({ conversation: "s1", room: true, embedded: false })).toBe(false);
    expect(sideQuestionPossible({ conversation: "s1", room: false, embedded: true })).toBe(false);
    expect(sideQuestionPossible({ conversation: null, room: false, embedded: false })).toBe(false);
  });
  it("offers /btw under \"/\" only there", () => {
    const commands = [{ name: "/compact" }, { name: "/btw" }];
    expect(commandsHere(commands, true).map((c) => c.name)).toEqual(["/compact", "/btw"]);
    expect(commandsHere(commands, false).map((c) => c.name)).toEqual(["/compact"]);
  });
});

describe("a frame of the answer's stream", () => {
  it("reads the event and its data", () => {
    expect(parseSideFrame('event: delta\ndata: {"text":"还在"}')).toEqual({ event: "delta", data: { text: "还在" } });
    expect(parseSideFrame('event: done\r\ndata: {"answer":"好了","running":true}\r')).toEqual({ event: "done", data: { answer: "好了", running: true } });
  });
  it("passes over a keepalive and a broken frame", () => {
    expect(parseSideFrame(": keepalive")).toBeNull();
    expect(parseSideFrame("event: delta\ndata: {not json")).toBeNull();
  });
});

describe("the thread a question brings along", () => {
  const turn = (question: string, state: SideTurn["state"] = "done", answer = `${question} 的回答`): SideTurn => ({ question, answer, state });
  it("brings the answered exchanges only, oldest first", () => {
    expect(earlierExchanges([turn("一"), turn("二", "failed", ""), turn("三", "stopped", "半句"), turn("四")])).toEqual([
      { question: "一", answer: "一 的回答" },
      { question: "四", answer: "四 的回答" },
    ]);
  });
  it("brings the last six, as the server takes no more", () => {
    const turns = Array.from({ length: 9 }, (_, i) => turn(`问${i + 1}`));
    const earlier = earlierExchanges(turns);
    expect(earlier).toHaveLength(SIDE_EARLIER_MAX);
    expect(earlier[0].question).toBe("问4");
    expect(earlier[earlier.length - 1].question).toBe("问9");
  });
});

describe("asking", () => {
  it("posts the question and hands on the answer as it is written", async () => {
    const { calls, fetchImpl } = recording(streamed([
      'event: delta\ndata: {"text":"**还在',
      '跑。**"}\n\nevent: delta\ndata: {"text":" 正在改测试。"}\n\n',
      ': keepalive\n\nevent: done\ndata: {"answer":"**还在跑。** 正在改测试。","model":"demo-model","running":true,"duration_ms":1200}\n\n',
    ]));
    const pieces: string[] = [];
    const answer = await askSideQuestion("s 1", "现在做到哪了？", [{ question: "测试过了吗？", answer: "过了。" }], { fetchImpl, onText: (text) => pieces.push(text) });
    expect(pieces).toEqual(["**还在跑。**", " 正在改测试。"]);
    expect(answer).toMatchObject({ answer: "**还在跑。** 正在改测试。", running: true, model: "demo-model" });
    expect(calls).toHaveLength(1);
    expect(calls[0].url).toBe("/api/sessions/s%201/side-question");
    expect(calls[0].init.method).toBe("POST");
    expect((calls[0].init.headers as Record<string, string>).Accept).toBe("text/event-stream");
    expect(JSON.parse(String(calls[0].init.body))).toEqual({ question: "现在做到哪了？", earlier: [{ question: "测试过了吗？", answer: "过了。" }] });
  });

  it("sends no earlier list for the first question", async () => {
    const { calls, fetchImpl } = recording(streamed(['event: done\ndata: {"answer":"好了"}\n\n']));
    await askSideQuestion("s1", "刚才做了什么？", [], { fetchImpl });
    expect(JSON.parse(String(calls[0].init.body))).toEqual({ question: "刚才做了什么？" });
  });

  it("takes an answer that comes in one piece", async () => {
    const { fetchImpl } = recording(jsonResponse(200, { answer: "已经停下来了。", running: false }));
    const pieces: string[] = [];
    await expect(askSideQuestion("s1", "停了吗？", [], { fetchImpl, onText: (text) => pieces.push(text) })).resolves.toMatchObject({ answer: "已经停下来了。" });
    expect(pieces).toEqual(["已经停下来了。"]);
  });

  it("says why it was refused, by the server's code", async () => {
    const refusal = async (response: Response) => askSideQuestion("s1", "现在呢？", [], { fetchImpl: recording(response).fetchImpl }).catch((err: unknown) => err);
    const busy = await refusal(jsonResponse(409, { error: "a side question is already being answered", code: "busy" }));
    expect(busy).toBeInstanceOf(SideQuestionError);
    expect(busy).toMatchObject({ status: 409, code: "busy" });
    expect(await refusal(jsonResponse(422, { error: "the model did not answer in words", code: "no_answer" }))).toMatchObject({ status: 422, code: "no_answer" });
    expect(await refusal(new Response("404 page not found", { status: 404 }))).toMatchObject({ status: 404, code: "not_found", message: "404 page not found" });
  });

  it("fails when the stream says so, or ends before the answer is done", async () => {
    const failed = await askSideQuestion("s1", "现在呢？", [], {
      fetchImpl: recording(streamed(['event: delta\ndata: {"text":"正在"}\n\nevent: error\ndata: {"error":"no answer within 2m0s","code":"timeout"}\n\n'])).fetchImpl,
    }).catch((err: unknown) => err);
    expect(failed).toMatchObject({ code: "timeout", message: "no answer within 2m0s" });
    const cut = await askSideQuestion("s1", "现在呢？", [], { fetchImpl: recording(streamed(['event: delta\ndata: {"text":"正在"}\n\n'])).fetchImpl }).catch((err: unknown) => err);
    expect(cut).toMatchObject({ code: "ended" });
  });

  it("has words for the codes it knows, and leaves the rest to the server's", () => {
    expect(knownSideError("no_answer")).toBe("no_answer");
    expect(knownSideError("cancelled")).toBeNull();
    expect(knownSideError(undefined)).toBeNull();
  });
});

describe("private Dive observation requests", () => {
  const earlier = [{ question: "unrelated", answer: "previous session" }];
  const turn = { kind: "view" as const, question: "Which?", answer: "Example window" };
  it.each([false, true])("sends only bounded current Dive text, visual=%s", async visual => {
    const { calls, fetchImpl } = recording(jsonResponse(200, { answer: "ok" }));
    const rich = { ...turn, frame: "stale-frame" };
    await askSideQuestion("s1", "This one?", earlier, {
      fetchImpl, dive: true, diveContext: [rich], desktopView: visual ? () => "ticket" : undefined,
    });
    const { init } = calls[0];
    expect(JSON.parse(String(init.body))).toEqual({
      question: "This one?", dive: true, dive_context: [turn], ...(visual ? { desktop_view: true } : {}),
    });
    expect(init.redirect).toBe("error");
    expect(init.cache).toBe("no-store");
    expect(new Headers(init.headers).has("X-Pogo-Computer")).toBe(visual);
  });
  it("never crosses the ordinary side conversation and Dive histories", async () => {
    const ordinary = recording(jsonResponse(200, { answer: "ok" }));
    await askSideQuestion("s1", "Now?", earlier, { fetchImpl: ordinary.fetchImpl, diveContext: [turn] });
    expect(JSON.parse(String(ordinary.calls[0].init.body))).toEqual({ question: "Now?", earlier });
    const fresh = recording(jsonResponse(200, { answer: "ok" }));
    await askSideQuestion("s1", "Now?", earlier, { fetchImpl: fresh.fetchImpl, dive: true, diveContext: [] });
    expect(JSON.parse(String(fresh.calls[0].init.body))).toEqual({ question: "Now?", dive: true, dive_context: [] });
  });
  it("sends only the header and the current question, with redirects disabled", async () => {
    const { calls, fetchImpl } = recording(jsonResponse(200, { answer: "48" }));
    const desktopView = (sid: string) => sid === "s1" ? "ephemeral-grant" : undefined;
    await askSideQuestion("s1", "How many?", [{ question: "private", answer: "earlier" }], { dive: true, desktopView, fetchImpl });
    const { url, init } = calls[0];
    expect(url).toBe("/api/sessions/s1/side-question");
    expect(init.redirect).toBe("error");
    expect(init.cache).toBe("no-store");
    expect(new Headers(init.headers).get("X-Pogo-Computer")).toBe("ephemeral-grant");
    expect(JSON.parse(String(init.body))).toEqual({ question: "How many?", dive: true, desktop_view: true });
  });
  it("never upgrades /btw or normal Dive chat to vision", async () => {
    for (const opts of [{ dive: true }, { desktopView: () => "grant" }]) {
      const { calls, fetchImpl } = recording(jsonResponse(200, { answer: "ok" }));
      await askSideQuestion("s1", "status", [], { ...opts, fetchImpl });
      expect(new Headers(calls[0].init.headers).has("X-Pogo-Computer")).toBe(false);
      expect(JSON.parse(String(calls[0].init.body))).not.toHaveProperty("desktop_view");
    }
  });
  it("does not convert a stale view or invalid sid into a different request", async () => {
    const { calls, fetchImpl } = recording(jsonResponse(200, { answer: "ok" }));
    for (const sid of ["s1", "..", "a/b", "s#id"]) {
      await expect(askSideQuestion(sid, "question", [], { dive: true, desktopView: s => s === "s1" ? undefined : "grant", fetchImpl }))
        .rejects.toMatchObject({ code: "desktop_view_unavailable" });
    }
    expect(calls).toEqual([]);
  });
});
