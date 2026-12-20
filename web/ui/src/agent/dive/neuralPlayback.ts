import { authHeaders } from "@/api/client";
import { sentences, type PlaybackState } from "./playback";

export const voices = ["serena", "vivian", "uncle_fu", "dylan", "eric", "system"] as const;
export const styles = ["natural", "warm", "bright", "calm"] as const;
export type Preset = { voice: typeof voices[number]; style: typeof styles[number]; rate: number };
const endpoint = "/api/computers/dive-speech";
const sampleRate = 24000;

// A standalone number or Latin label loses the language cues present in
// adjacent prose. Keep it with the words around it if they are already queued.
// Never delay a live first sentence or exceed the renderer's text budget.
function nextSentence(queue: string[]) {
  let text = queue.shift()!;
  const fragment = (s: string) => s.length <= 48 && /^[\p{Script=Latin}\d\p{P}\p{S}\s]+$/u.test(s);
  while (queue.length && text.length + queue[0].length + 1 <= 112) {
    const next = queue[0];
    if (!(fragment(text) && /\p{Script=Han}/u.test(next) || fragment(next) && /\p{Script=Han}/u.test(text))) break;
    text += " " + queue.shift();
  }
  return text;
}

export async function neuralAvailable() {
  const response = await fetch(endpoint, { headers: authHeaders(), cache: "no-store", redirect: "error", signal: AbortSignal.timeout(4000) });
  return response.ok && (await response.json()).enabled === true;
}

async function synthesize(text: string, preset: Preset, signal: AbortSignal) {
  const result = await fetch(endpoint, {
    method: "POST", cache: "no-store", redirect: "error", signal,
    headers: { ...authHeaders(), "Content-Type": "application/json" },
    // Omit non-printing markdown controls and emoji joiners before synthesis.
    body: JSON.stringify({ ...preset, text: text.replace(/[\p{C}\p{Z}]+/gu, " ").trim() }),
  });
  if (!result.ok || !result.body || result.headers.get("X-Pogo-Sample-Rate") !== String(sampleRate)) {
    throw new Error("speech-renderer");
  }
  return result.body;
}

// Network packets can split a PCM sample. Coalesce small reads without
// waiting for a full sentence. The source is mono signed 16-bit LE.
export async function* pcmFrames(body: ReadableStream<Uint8Array>, signal: AbortSignal) {
  const reader = body.getReader();
  const abort = () => { void reader.cancel().catch(() => {}); };
  signal.addEventListener("abort", abort, { once: true });
  let pending = new Uint8Array(0);
  let received = false;
  try {
    for (;;) {
      signal.throwIfAborted();
      const { value, done } = await reader.read();
      signal.throwIfAborted();
      if (value?.length) {
        const joined = new Uint8Array(pending.byteLength + value.byteLength);
        joined.set(pending);
        joined.set(value, pending.length);
        pending = joined;
      }
      if (done && (pending.length % 2 || (!received && !pending.length))) throw new Error("incomplete-speech");
      if (pending.length >= (done ? 2 : 3840)) {
        const n = Math.floor(pending.length / 2);
        const buf = new DataView(pending.buffer);
        const samples = new Float32Array(n);
        for (let i = 0; i < n; i++) samples[i] = buf.getInt16(i * 2, true) / 32768;
        pending = pending.slice(n * 2);
        received = true;
        yield samples;
      }
      if (done) return;
    }
  } finally {
    signal.removeEventListener("abort", abort);
    abort();
    reader.releaseLock();
  }
}

export function createNeuralPlayback(
  onState: (value: PlaybackState) => void, onChunk: (text: string) => void,
  preset: Preset, render = synthesize,
) {
  // A reply can schedule multiple POSTs. Never let a later settings edit
  // affect the next packet of the same reply. The server owns time stretch.
  const settings = Object.freeze({ ...preset });
  let context: AudioContext | undefined;
  let closed = false;
  let active: AbortController | undefined;
  const sources = new Set<AudioBufferSourceNode>();
  const marks = new Set<ReturnType<typeof setTimeout>>();
  let state: PlaybackState = "ready";
  function report(value: PlaybackState) {
    state = value;
    if (!closed) onState(value);
  }
  let queue: string[] = [];
  let pumping = false;
  let next = 0;
  function cancel() {
    queue = [];
    pumping = false;
    next = 0;
    const request = active;
    active = undefined;
    request?.abort();
    for (const timer of marks) clearTimeout(timer);
    marks.clear();
    for (const source of sources) {
      source.onended = null;
      try { source.stop(); } catch { /* already ended */ }
      source.disconnect();
    }
    sources.clear();
  }
  function interrupt() {
    cancel();
    if (state === "talking" || state === "loading") report("ready");
  }
  function ensureContext() {
    context ??= new AudioContext({ latencyHint: "interactive" });
    return context;
  }
  async function play(request: AbortController) {
    const ctx = ensureContext();
    const { signal } = request;

    const complete = () => {
      if (!pumping && !sources.size && active === request) {
        active = undefined;
        report("ready");
      }
    };
    if (ctx.state !== "running") {
      let timer: ReturnType<typeof setTimeout> | undefined;
      try {
        await Promise.race([ctx.resume(), new Promise((_, reject) => {
          timer = setTimeout(() => reject(new Error("audio-locked")), 4000);
        })]);
      } finally { clearTimeout(timer); }
    }
    // Synchronous appends from one text delta share one microtask.
    await Promise.resolve();
    signal.throwIfAborted();
    while (queue.length) {
      const text = nextSentence(queue);
      signal.throwIfAborted();
      const body = await render(text, settings, signal);
      let first = true;
      for await (const samples of pcmFrames(body, signal)) {
        signal.throwIfAborted();
        const buffer = ctx.createBuffer(1, samples.length, sampleRate);
        buffer.getChannelData(0).set(samples);
        const source = ctx.createBufferSource();
        source.buffer = buffer;
        source.connect(ctx.destination);
        source.onended = () => {
          source.disconnect();
          sources.delete(source);
          complete();
        };
        sources.add(source);
        const now = ctx.currentTime;
        next = Math.max(next, now + 0.012);
        source.start(next);
        if (first) {
          // Associate echo suppression with the audible sentence, not the
          // next one being generated in parallel with playback.
          const timer = setTimeout(() => {
            marks.delete(timer);
            if (active !== request) return;
            if (state !== "talking") report("talking");
            if (active === request) onChunk(text);
          }, Math.max(0, (next - now) * 1000));
          marks.add(timer);
          first = false;
        }
        next += buffer.duration;
      }
      signal.throwIfAborted();
      // Bound scheduled audio even on very long replies. Do not issue a
      // chain of requests for text the user may never want to hear.
      if (next - ctx.currentTime > 1.5) {
        await new Promise<void>(resolve => {
          const done = () => {
            clearTimeout(timer);
            signal.removeEventListener("abort", done);
            resolve();
          };
          const timer = setTimeout(done, (next - ctx.currentTime - 1.5) * 1000);
          signal.addEventListener("abort", done, { once: true });
        });
      }
    }
    signal.throwIfAborted();
    pumping = false;
    complete();
  }
  function append(text: string, preview = false) {
    if (closed || state === "unavailable") return;
    queue.push(...(preview ? [text] : sentences(text)));
    if (pumping || !queue.length) return;
    const request = active ??= new AbortController();
    pumping = true;
    if (state !== "talking") report("loading");
    if (active !== request || closed) return;
    void play(request).catch(() => {
      if (active !== request) return;
      cancel();
      report("error");
    });
  }
  report(typeof AudioContext === "function" ? "ready" : "unavailable");
  return {
    append,
    say(text: string, preview = false) {
      cancel();
      append(text, preview);
    },
    interrupt,
    close() {
      closed = true;
      cancel();
      void context?.close().catch(() => {});
      context = undefined;
    },
  };
}
