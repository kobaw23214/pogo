import MarkdownIt from "markdown-it";

export type PlaybackState = "loading" | "ready" | "talking" | "unavailable" | "error";

// Only extract prose. Never render HTML, follow links or read code blocks aloud.
const markdown = new MarkdownIt({ html: true });
export function sentences(source: string) {
  const parts: string[] = [];
  for (const block of markdown.parse(source, {})) {
    if (block.type !== "inline") continue;
    let text = "";
    for (const token of block.children ?? []) {
      if (token.type === "text") text += token.content;
      if (token.type === "softbreak" || token.type === "hardbreak") text += "\n";
      // Preserve short key names such as F11, but skip inline commands and paths.
      if (token.type === "code_inline" && /^[\p{L}\p{N}+-]{1,32}$/u.test(token.content)) text += token.content;
    }
    text = text.replace(/!\[[^\]]*]\([^)]*\)/g, " ")
      .replace(/(?:\w+:\/\/|www\.|data:)[^\s，。！？；、）]+/gi, " ")
      .replace(/[ \t]+/g, " ").trim();
    for (const sentence of text.split(/\n+|(?<=[。！？；])|(?<=[.!?;])\s+/)) {
      // Some engines stall on long utterances. Avoid breaking a surrogate pair.
      let chunk = "";
      const flush = () => {
        if (/[\p{L}\p{N}]/u.test(chunk)) parts.push(chunk.trim());
        chunk = "";
      };
      for (const char of sentence) {
        chunk += char;
        if (chunk.length >= 112 || (chunk.length >= 64 && /[\s,，、]/.test(char))) flush();
      }
      flush();
    }
  }
  return parts;
}

function localVoice(voices: SpeechSynthesisVoice[], language: string) {
  const lang = language.toLowerCase().replace(/_/g, "-");
  const primary = lang.split("-")[0];
  const matches = voices.filter(v => v.localService === true && v.lang.toLowerCase().split(/[-_]/)[0] === primary);
  const exact = matches.filter(v => v.lang.toLowerCase().replace(/_/g, "-") === lang);
  const choices = exact.length ? exact : matches;
  // macOS lists character voices ahead of its ordinary Mandarin voices.
  return choices.find(v => v.default) ?? choices.find(v => /^(Tingting|Meijia)\b/i.test(v.name)) ?? choices[0];
}

/** A single Dive session owns at most one browser utterance, including during barge-in. */
export function createPlayback(
  onState: (state: PlaybackState) => void,
  language = "zh-CN",
  onChunk?: (text: string) => void,
  rate = 1,
) {
  let state: PlaybackState | undefined;
  const queue: string[] = [];
  let closed = false;
  let generation = 0;
  let current: SpeechSynthesisUtterance | undefined;
  // voiceschanged can reorder local voices or change the system default
  // between two sentences. Only bind a voice once it is actually used.
  let pinned: Pick<SpeechSynthesisVoice, "voiceURI" | "name" | "lang"> | undefined;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const synth = globalThis.speechSynthesis;

  function report(next: PlaybackState) {
    if (closed || state === next) return;
    state = next;
    onState(next);
  }

  function release() {
    clearTimeout(timer);
    if (current) {
      current.onstart = current.onend = current.onerror = null;
      current = undefined;
    }
  }

  function stop(next: PlaybackState) {
    generation++;
    queue.length = 0;
    const issued = !!current;
    release();
    // Some engines emit an error synchronously inside cancel, others much later.
    if (issued) {
      try { synth.cancel(); } catch { next = "error"; }
    }
    report(next);
  }

  function pump() {
    if (closed) return;
    try {
      const voices = synth.getVoices();
      const selected = pinned;
      const voice = selected
        ? voices.find(v => v.localService && v.voiceURI === selected.voiceURI && v.name === selected.name && v.lang === selected.lang)
        : localVoice(voices, language);
      if (!voice) {
        // Chromium can initially expose an empty list until voiceschanged.
        if (voices.length || state !== "loading") stop("unavailable");
        return;
      }
      if (current) return;
      clearTimeout(timer);
      const text = queue.shift();
      if (!text) return report("ready");
      pinned ??= { voiceURI: voice.voiceURI, name: voice.name, lang: voice.lang };
      const utterance = new SpeechSynthesisUtterance(text);
      utterance.voice = voice;
      utterance.lang = voice.lang;
      utterance.rate = rate;
      const epoch = generation;
      current = utterance;
      const valid = () => !closed && generation === epoch && current === utterance;
      const fail = () => { if (valid()) stop("error"); };
      utterance.onerror = fail;
      utterance.onstart = () => {
        if (!valid()) return;
        clearTimeout(timer);
        timer = setTimeout(fail, 10_000 + text.length * 600);
        report("talking");
        if (valid()) onChunk?.(text);
      };
      utterance.onend = () => {
        if (!valid()) return;
        release();
        pump();
      };
      timer = setTimeout(fail, 5000);
      synth.speak(utterance);
    } catch {
      stop("error");
    }
  }

  if (!synth || typeof SpeechSynthesisUtterance === "undefined") {
    report("unavailable");
  } else {
    report("loading");
    timer = setTimeout(() => stop("unavailable"), 2500);
    synth.addEventListener("voiceschanged", pump);
    pump();
  }

  return {
    say(text: string) {
      if (closed || state === "unavailable") return;
      for (const part of sentences(text)) queue.push(part);
      if (queue.length && !current) pump();
    },
    append(text: string) { this.say(text); },
    interrupt() {
      if (closed) return;
      if (state === "loading") queue.length = 0;
      else if (current || queue.length) stop("ready");
    },
    close() {
      if (closed) return;
      closed = true;
      synth?.removeEventListener("voiceschanged", pump);
      stop("ready");
    },
  };
}
