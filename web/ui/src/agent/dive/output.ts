import { computed, ref, watch } from "vue";
import { createPlayback, sentences, type PlaybackState } from "./playback";
import { createNeuralPlayback, neuralAvailable, styles, voices, type Preset } from "./neuralPlayback";

const key = "pogo.dive.speech.v1";
function savedPreset(): Preset {
  try {
    const value = JSON.parse(localStorage.getItem(key) || "null");
    if (voices.includes(value?.voice) && styles.includes(value.style) &&
        typeof value.rate === "number" && value.rate >= .75 && value.rate <= 1.35) return value;
  } catch { /* Private browsing may block storage. */ }
  return { voice: "serena", rate: 1, style: "natural" };
}

export function useDiveOutput() {
  const playbackState = ref<PlaybackState>("loading");
  const speakingNow = computed(() => playbackState.value === "talking");
  const voiceEnabled = ref(true);
  const interrupted = ref(false);
  let playback: ReturnType<typeof createNeuralPlayback> | undefined;
  let playerSettings: Preset | undefined;
  // Own one engine and preset until the next explicit playback boundary,
  // including quiet intervals between streaming deltas of the same answer.
  type Batch = { preview: boolean; waiting?: Promise<void>; failed?: boolean };
  let batch: Batch | undefined;
  let recent: string[] = [];
  let tailUntil = 0;
  let answer = false;
  let pending: number | undefined;
  // Desktop and chat can finish concurrently. Only one voice owns playback.
  // A chat turn takes priority; an unspoken desktop result can follow it.
  let desktop: { prompt: number; result?: string } | undefined;
  let chatting = false;
  let spoken: string[] = [];
  let suppressed = false;

  const saved = savedPreset();
  const voice = ref(saved.voice);
  const style = ref(saved.style);
  const rate = ref(saved.rate);
  const enabled = ref(false);
  const previewing = ref(false);
  let language: string | undefined;
  const checking = ref(false);
  let probe: Promise<void> | undefined;
  function load() {
    if (enabled.value) return Promise.resolve();
    if (probe) return probe;
    checking.value = true;
    probe = neuralAvailable().then(ok => { enabled.value = ok; })
      .catch(() => { enabled.value = false; })
      .finally(() => { checking.value = false; probe = undefined; });
    return probe;
  }
  function close() {
    language = undefined;
    batch = undefined;
    playerSettings = undefined;
    playback?.close();
    playback = undefined;
    previewing.value = false;
    playbackState.value = "loading";
    interrupted.value = answer = false;
    recent = [];
    tailUntil = 0;
    forgetReply();
  }
  function forgetReply() {
    pending = undefined;
    desktop = undefined;
    chatting = false;
    spoken = [];
  }
  function report(next: PlaybackState) {
    if (batch && (next === "error" || next === "unavailable")) batch.failed = true;
    if (next === "talking" && performance.now() > tailUntil) recent = [];
    if (speakingNow.value && next !== "talking") tailUntil = performance.now() + 750;
    if (next !== "talking" && next !== "loading") previewing.value = false;
    playbackState.value = next;
  }
  function chunk(text: string) {
    recent = [...recent.slice(-1), text];
  }
  function preset() {
    return { voice: voice.value, style: style.value, rate: rate.value };
  }
  function setup(locale: string, settings: Preset = preset()) {
    const effective: Preset = enabled.value ? settings : { ...settings, voice: "system" };
    if (playback && playbackState.value !== "error" && playbackState.value !== "unavailable" && playerSettings?.voice === effective.voice &&
        playerSettings.style === effective.style && playerSettings.rate === effective.rate) return;
    playback?.close();
    report("loading");
    playerSettings = effective;
    playback = effective.voice !== "system"
      ? createNeuralPlayback(report, chunk, effective)
      : createPlayback(report, locale, chunk, effective.rate);
  }
  function enqueue(text: string, mode: "append" | "say" | "preview", locale = language) {
    if (!locale) return;
    // A queued desktop result can arrive after chat finished and the user
    // started a sample. Do not append it to (or cancel it with) that sample.
    if (mode !== "preview" && batch?.preview) silence();
    if (!batch) {
      const settings = preset();
      const owner: Batch = { preview: mode === "preview" };
      batch = owner;
      if (probe && !enabled.value && settings.voice !== "system") {
        // A capability request in flight is not an instruction to start
        // speaking with a different voice. Do not delay the text stream.
        owner.waiting = probe.then(() => {
          if (batch === owner) {
            owner.waiting = undefined;
            setup(locale, settings);
          }
        });
      } else setup(locale, settings);
    }
    const owner = batch;
    const play = () => {
      if (batch !== owner) return;
      if (owner.failed || !playback || playbackState.value === "unavailable") {
        previewing.value = false;
        return;
      }
      if (mode === "append") playback.append(text);
      else {
        previewing.value = mode === "preview";
        playback.say(text, mode === "preview");
      }
    };
    if (owner.waiting) void owner.waiting.then(play);
    else play();
  }
  function open(locale: string) {
    close();
    language = locale;
    setup(locale);
  }
  function silence() {
    if (pending !== undefined && spoken.length) suppressed = true;
    batch = undefined;
    previewing.value = false;
    playback?.interrupt();
  }
  function stopPreview() {
    if (batch?.preview) silence();
    if (!language) close();
  }
  function preview(locale: string, sample: string) {
    if (previewing.value) return stopPreview();
    if (language && (!voiceEnabled.value || speakingNow.value || playbackState.value === "loading")) return;
    silence();
    interrupted.value = answer = false;
    enqueue(sample, "preview", language || locale);
    if (batch?.waiting) previewing.value = true;
  }
  watch(enabled, () => { if (language && (!batch || batch.failed)) setup(language); }, { flush: "sync" });
  watch([voice, style, rate], () => {
    try { localStorage.setItem(key, JSON.stringify(preset())); } catch { /* Memory only. */ }
    // A sample belongs to the old settings. A real reply keeps its snapshot
    // until the user interrupts or the next response begins.
    if (previewing.value) stopPreview();
    if (language && !batch) setup(language);
  }, { flush: "sync" });
  const speech = { enabled, checking, voice, style, rate, load, preview, stopPreview, previewing };
  function references() {
    return speakingNow.value || performance.now() < tailUntil ? recent.slice() : [];
  }
  function barge() {
    const audible = speakingNow.value;
    const duringReply = (audible || !!batch?.waiting || playbackState.value === "loading" || interrupted.value) && answer;
    if (audible) interrupted.value = true;
    if (chatting) suppressed = true;
    if (desktop?.result) desktop = undefined;
    silence();
    return { duringReply };
  }
  function say(text: string, reply = false) {
    if (!voiceEnabled.value || !playback) return;
    silence();
    interrupted.value = false;
    answer = reply;
    enqueue(text, "say");
  }
  function expect(prompt: number, chat = false) {
    if (!chat) desktop = undefined;
    else if (!chatting && pending !== undefined && !spoken.length && !suppressed) desktop = { prompt: pending };
    chatting = chat;
    silence();
    interrupted.value = false;
    pending = prompt;
    answer = chat;
    spoken = [];
    suppressed = false;
  }

  function streamReply(text: string, final: boolean) {
    if (suppressed || !voiceEnabled.value || !playback) return;
    const parts = sentences(text);
    // A trailing fragment can still acquire Markdown or more words. Only
    // commit a sentence at a strong boundary, or flush it on the final event.
    if (!final && parts.length && !/[。！？；]$/.test(parts[parts.length - 1]) && !/[.!?;]\s+$/u.test(text)) parts.pop();
    if (spoken.some((part, i) => parts[i] !== part)) {
      silence();
      // A corrected final message replaces the provisional answer visually.
      // Do not replay a prefix or continue an obsolete spoken instruction.
      return;
    }
    const fresh = parts.slice(spoken.length);
    if (!fresh.length) return;
    if (!spoken.length) {
      silence();
      answer = true;
      interrupted.value = false;
    }
    spoken = parts;
    for (const part of fresh) enqueue(part, "append");
  }
  function draft(prompt: number, text: string) {
    if (pending === prompt) streamReply(text, false);
  }
  function settled(prompt: number, text: string, canRead: boolean, failed = false) {
    if (desktop?.prompt === prompt) {
      if (chatting && pending !== undefined && canRead) desktop.result = text;
      else {
        if (canRead && voiceEnabled.value && !suppressed) enqueue(text, "append");
        desktop = undefined;
      }
      return;
    }
    if (pending !== prompt) return;
    pending = undefined;
    if (canRead && !suppressed) {
      if (spoken.length && !failed) streamReply(text, true);
      else say(text, true);
    }
    if (desktop?.result) {
      if (canRead && voiceEnabled.value && !suppressed) enqueue(desktop.result, "append");
      desktop = undefined;
    }
    chatting = false;
    spoken = [];
  }
  function toggleVoice() {
    voiceEnabled.value = !voiceEnabled.value;
    if (!voiceEnabled.value) silence();
  }
  return { speech, open, close, forgetReply, references, barge, silence, say, expect, draft, settled, playbackState, voiceEnabled, speakingNow, interrupted, toggleVoice };
}
