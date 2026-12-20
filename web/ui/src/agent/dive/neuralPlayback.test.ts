import { describe, expect, it, afterEach, vi } from "vitest";
import { createNeuralPlayback, pcmFrames, type Preset } from "./neuralPlayback";
import { useDiveOutput } from "./output";

vi.mock("@/api/client", () => ({ authHeaders: () => ({}) }));
const emitted: Array<{ stop: ReturnType<typeof vi.fn>; onended?: () => void }> = [];
const settings = { voice: "serena", style: "natural", rate: 1 } as const;
class Context {
  currentTime = 0;
  state = "running";
  close = async () => {};
  createBuffer(_ch: number, n: number) {
    return { getChannelData: () => new Float32Array(n), duration: n / 24000 };
  }
  createBufferSource() {
    const node = { start: vi.fn(), stop: vi.fn(), connect: vi.fn(), disconnect: vi.fn() };
    emitted.push(node);
    return node;
  }
}
function body(...packets: number[][]) {
  return new ReadableStream<Uint8Array<ArrayBuffer>>({ start(c) {
    for (const packet of packets) c.enqueue(Uint8Array.from(packet));
    c.close();
  } });
}
async function read(...packets: number[][]) {
  const result: number[] = [];
  for await (const frame of pcmFrames(body(...packets), new AbortController().signal)) result.push(...frame);
  return result;
}
afterEach(() => {
  emitted.length = 0;
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("Dive PCM", () => {
  it("retains split samples and refuses empty or truncated streams", async () => {
    expect(await read([0], [128, 255], [127])).toEqual([-1, 32767 / 32768]);
    await expect(read()).rejects.toThrow();
    await expect(read([0, 1, 2])).rejects.toThrow();
  });
  it("cuts queued sound, the active stream and pending sentence marks together", async () => {
    vi.stubGlobal("AudioContext", Context);
    const report = vi.fn(), chunk = vi.fn(), cancel = vi.fn();
    const stream = new ReadableStream<Uint8Array<ArrayBuffer>>({
      start(c) { c.enqueue(new Uint8Array(4800)); c.enqueue(new Uint8Array(4800)); }, cancel,
    });
    const render = vi.fn(async (_text: string, _p: unknown, _signal: AbortSignal) => stream);
    const output = createNeuralPlayback(report, chunk, settings, render);
    output.say("One. Two.");
    await vi.waitFor(() => expect(report).toHaveBeenLastCalledWith("talking"));
    output.interrupt();
    expect(emitted).toHaveLength(2);
    expect(emitted.every(n => n.stop.mock.calls.length === 1)).toBe(true);
    expect(render.mock.calls[0][2].aborted).toBe(true);
    expect(cancel).toHaveBeenCalledOnce();
    expect(chunk).toHaveBeenCalledExactlyOnceWith("One.");
    expect(render).toHaveBeenCalledOnce();
    expect(report).toHaveBeenLastCalledWith("ready");
    output.close();
  });
  it("discards a late first packet when replaced before the first sound", async () => {
    vi.stubGlobal("AudioContext", Context);
    const report = vi.fn(), chunk = vi.fn();
    const output = createNeuralPlayback(report, chunk, settings, async () => body([0, 1]));
    output.say("Old.");
    output.say("New.");
    await vi.waitFor(() => expect(chunk).toHaveBeenCalledExactlyOnceWith("New."));
    expect(emitted).toHaveLength(1);
    emitted[0].onended?.();
    expect(report).toHaveBeenLastCalledWith("ready");
    output.close();
  });
  it("allows a failed availability probe to be retried without restarting Dive", async () => {
    vi.stubGlobal("AudioContext", Context);
    const fetcher = vi.fn().mockResolvedValueOnce(new Response("", { status: 503 }))
      .mockResolvedValueOnce(Response.json({ enabled: true }));
    vi.stubGlobal("fetch", fetcher);
    const output = useDiveOutput();
    await Promise.all([output.speech.load(), output.speech.load()]);
    expect(fetcher).toHaveBeenCalledOnce();
    expect(output.speech.enabled.value).toBe(false);
    expect(output.speech.checking.value).toBe(false);
    output.open("zh-CN");
    await output.speech.load();
    expect(output.speech.enabled.value).toBe(true);
    expect(output.playbackState.value).toBe("ready");
    output.close();
  });
  it("previews offline, remembers the preset, and keeps the running task when changing voice", async () => {
    vi.stubGlobal("AudioContext", Context);
    const data = new Map<string, string>();
    vi.stubGlobal("localStorage", { getItem: (k: string) => data.get(k), setItem: (k: string, v: string) => data.set(k, v) });
    const requests: unknown[] = [];
    vi.stubGlobal("fetch", async (_: string, opts: RequestInit) => {
      if (!opts.body) return Response.json({ enabled: true });
      requests.push(JSON.parse(String(opts.body)));
      return new Response(body([0, 1]), { headers: { "X-Pogo-Sample-Rate": "24000" } });
    });
    const output = useDiveOutput();
    const speech = output.speech;
    await speech.load();
    const previewText = "好，我们稍等一下。";
    speech.preview("zh-CN", previewText);
    await vi.waitFor(() => expect(output.speakingNow.value).toBe(true));
    expect(requests).toEqual([{ ...settings, text: previewText }]);
    speech.voice.value = "vivian";
    expect(speech.previewing.value).toBe(false);
    expect(emitted[0].stop).toHaveBeenCalledOnce();
    output.open("zh-CN");
    output.expect(7);
    speech.rate.value = 1.15;
    speech.style.value = "warm";
    output.settled(7, "Hello.", true);
    await vi.waitFor(() => expect(output.references()).toContain("Hello."));
    expect(requests[1]).toEqual({ text: "Hello.", voice: "vivian", style: "warm", rate: 1.15 });
    expect(output.barge().duringReply).toBe(true);
    expect(output.speakingNow.value).toBe(false);
    expect(useDiveOutput().speech.rate.value).toBe(1.15);
    output.close();
  });
});

function voiceLab() {
  vi.stubGlobal("AudioContext", Context);
  const speak = vi.fn(), cancel = vi.fn();
  vi.stubGlobal("speechSynthesis", Object.assign(new EventTarget(), {
    speak, cancel, getVoices: () => [{ lang: "zh-CN", localService: true, default: true, name: "local", voiceURI: "local" }],
  }));
  vi.stubGlobal("SpeechSynthesisUtterance", class { constructor(readonly text: string) {} });
  const requests: Array<{ text: string } & Preset> = [];
  let answer!: (r: Response) => void;
  const fetcher = vi.fn(async (_: string, opts: RequestInit) => {
    if (!opts.body) return new Promise<Response>(done => { answer = done; });
    requests.push(JSON.parse(String(opts.body)));
    return new Response(body([0, 1]), { headers: { "X-Pogo-Sample-Rate": "24000" } });
  });
  vi.stubGlobal("fetch", fetcher);
  const output = useDiveOutput();
  output.speech.rate.value = 1.2;
  return { output, speak, cancel, requests, fetcher, available: (enabled: boolean) => answer(Response.json({ enabled })) };
}

describe("one voice per response", () => {
  it("disposes a late stream even if the server returns headers after replacement or exit", async () => {
    vi.stubGlobal("AudioContext", Context);
    const cancelled = vi.fn();
    let deliver!: (s: ReadableStream<Uint8Array<ArrayBuffer>>) => void;
    const render = vi.fn(() => new Promise<ReadableStream<Uint8Array<ArrayBuffer>>>(done => { deliver = done; }));
    const report = vi.fn(), chunk = vi.fn();
    const playback = createNeuralPlayback(report, chunk, settings, render);
    playback.say("较早的请求。");
    await Promise.resolve();
    const stale = deliver;
    playback.say("新消息。");
    await Promise.resolve();
    stale(new ReadableStream({ cancel: cancelled }));
    await vi.waitFor(() => expect(cancelled).toHaveBeenCalledOnce());
    expect(report).toHaveBeenLastCalledWith("loading");
    playback.close();
    deliver(new ReadableStream({ cancel: cancelled }));
    await vi.waitFor(() => expect(cancelled).toHaveBeenCalledTimes(2));
    expect(emitted).toHaveLength(0);
    expect(chunk).not.toHaveBeenCalled();
  });
  it("does not let a running sample absorb a delayed desktop result", async () => {
    const { output, available, requests } = voiceLab();
    const pending = output.speech.load();
    available(true);
    await pending;
    output.open("zh-CN");
    output.expect(1);
    output.expect(2, true);
    output.settled(2, "聊天。", true);
    await vi.waitFor(() => expect(output.speakingNow.value).toBe(true));
    emitted[0].onended?.();
    output.speech.preview("zh-CN", "试听。");
    await vi.waitFor(() => expect(output.speakingNow.value).toBe(true));
    output.settled(1, "操作完毕。", true);
    expect(output.speech.previewing.value).toBe(false);
    expect(emitted[1].stop).toHaveBeenCalledOnce();
    output.speech.stopPreview();
    await vi.waitFor(() => expect(output.references()).toContain("操作完毕。"));
    expect(requests.map(q => q.text)).toEqual(["聊天。", "试听。", "操作完毕。"]);
    output.close();
  });
  it("waits for a pending probe without speaking the first sentence in the system voice", async () => {
    const { output, requests, speak, available } = voiceLab();
    const pending = output.speech.load();
    output.open("zh-CN");
    output.expect(1);
    output.draft(1, "我看到了。");
    output.settled(1, "我看到了。接下来读出数字。", true);
    expect(speak).not.toHaveBeenCalled();
    expect(requests).toEqual([]);
    available(true);
    await pending;
    await vi.waitFor(() => expect(requests).toHaveLength(2));
    expect(requests.map(q => [q.voice, q.rate, q.text])).toEqual([
      ["serena", 1.2, "我看到了。"], ["serena", 1.2, "接下来读出数字。"],
    ]);
    expect(speak).not.toHaveBeenCalled();
    output.close();
  });

  it.each(["barge", "mute", "close", "preview"])("discards pending speech after %s even if discovery succeeds late", async action => {
    const { output, requests, speak, available } = voiceLab();
    const pending = output.speech.load();
    if (action === "preview") {
      output.speech.preview("zh-CN", "试听。");
      expect(output.speech.previewing.value).toBe(true);
      output.speech.stopPreview();
    } else {
      output.open("zh-CN");
      output.expect(1);
      output.draft(1, "之前的内容。");
      if (action === "mute") output.toggleVoice();
      if (action === "barge") expect(output.barge().duringReply).toBe(true);
      if (action === "close") output.close();
    }
    available(true);
    await pending;
    await Promise.resolve();
    await Promise.resolve();
    expect(speak).not.toHaveBeenCalled();
    expect(requests).toEqual([]);
    expect(output.speech.previewing.value).toBe(false);
    output.close();
  });

  it("keeps the fallback through a probe retry and adopts the new engine only on the next response", async () => {
    const { output, speak, cancel, available, requests } = voiceLab();
    const pending = output.speech.load();
    available(false);
    await pending;
    output.open("zh-CN");
    output.expect(1);
    output.draft(1, "第一句。");
    const first = speak.mock.calls[0][0];
    first.onstart();
    const retry = output.speech.load();
    available(true);
    await retry;
    expect(cancel).not.toHaveBeenCalled();
    first.onend();
    output.settled(1, "第一句。第二句。", true);
    expect(speak.mock.calls.map(([u]) => [u.text, u.rate])).toEqual([["第一句。", 1.2], ["第二句。", 1.2]]);
    expect(requests).toEqual([]);
    output.expect(2);
    output.settled(2, "新的回复。", true);
    await vi.waitFor(() => expect(requests[0]).toMatchObject({ text: "新的回复。", voice: "serena", rate: 1.2 }));
    output.close();
  });

  it("locks voice, speed and mood through pauses in streamed text and a queued desktop reply", async () => {
    const { output, speak, available, requests } = voiceLab();
    const pending = output.speech.load();
    available(true);
    await pending;
    output.open("zh-CN");
    output.expect(1);
    output.expect(2, true);
    output.draft(2, "收到。");
    await vi.waitFor(() => expect(output.speakingNow.value).toBe(true));
    output.speech.voice.value = "vivian";
    output.speech.rate.value = .9;
    output.speech.style.value = "warm";
    expect(emitted[0].stop).not.toHaveBeenCalled();
    emitted[0].onended?.();
    output.settled(1, "操作结束。", true);
    output.settled(2, "收到。继续听。", true);
    await vi.waitFor(() => expect(requests).toHaveLength(3));
    expect(requests.map(q => [q.text, q.voice, q.rate, q.style])).toEqual([
      ["收到。", "serena", 1.2, "natural"], ["继续听。", "serena", 1.2, "natural"], ["操作结束。", "serena", 1.2, "natural"],
    ]);
    output.barge();
    output.expect(3);
    output.settled(3, "下一轮。", true);
    await vi.waitFor(() => expect(requests[3]).toMatchObject({ voice: "vivian", rate: .9, style: "warm" }));
    expect(speak).not.toHaveBeenCalled();
    output.close();
  });

  it("keeps short mixed labels in context, preserves a snapshot and never waits for another delta", async () => {
    vi.stubGlobal("AudioContext", Context);
    const preset = { ...settings, rate: 1.2 };
    const render = vi.fn(async (_text: string, _settings: unknown) => body([0, 1]));
    const playback = createNeuralPlayback(vi.fn(), vi.fn(), preset, render);
    playback.append("当前项目。");
    playback.append("48。");
    playback.append("ABC。");
    preset.rate = .85;
    await vi.waitFor(() => expect(render).toHaveBeenCalledOnce());
    expect(render.mock.calls[0].slice(0, 2)).toEqual(["当前项目。 48。 ABC。", { ...settings, rate: 1.2 }]);
    playback.append("下一条。");
    await vi.waitFor(() => expect(render).toHaveBeenCalledTimes(2));
    expect(render.mock.calls[1][1]).toMatchObject({ rate: 1.2 });
    playback.close();
  });

  it("does not retry the tail of a broken stream or switch to the browser synthesizer", async () => {
    const { output, speak, fetcher, available, requests } = voiceLab();
    const pending = output.speech.load();
    available(true);
    await pending;
    output.open("zh-CN");
    fetcher.mockResolvedValueOnce(new Response("", { status: 503 }));
    output.expect(1);
    output.draft(1, "第一句。");
    await vi.waitFor(() => expect(output.playbackState.value).toBe("error"));
    output.settled(1, "第一句。后续内容。", true);
    await Promise.resolve();
    expect(fetcher).toHaveBeenCalledTimes(2);
    expect(speak).not.toHaveBeenCalled();
    output.expect(2);
    output.settled(2, "新回复。", true);
    await vi.waitFor(() => expect(requests[0]).toMatchObject({ text: "新回复。", voice: "serena", rate: 1.2 }));
    output.close();
  });
});
