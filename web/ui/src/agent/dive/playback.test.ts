import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createPlayback } from "./playback";

class Utterance {
  voice?: typeof mandarin;
  lang = "";
  rate = 0;
  onstart?: () => void;
  onend?: () => void;
  onerror?: () => void;
  constructor(readonly text: string) {}
}

const mandarin = { lang: "zh-CN", name: "Tingting", localService: true, default: false };
const cloud = { ...mandarin, name: "online", localService: false, default: true };
const english = { ...mandarin, lang: "en-US", name: "English", default: true };
class Synth extends EventTarget {
  voices = [cloud, english, { ...mandarin, name: "Eddy" }, mandarin];
  getVoices() { return this.voices; }
  utterances: Utterance[] = [];
  speak(u: Utterance) { this.utterances.push(u); }
  cancel = vi.fn();
  update(voices: typeof this.voices) {
    this.voices = voices;
    this.dispatchEvent(new Event("voiceschanged"));
  }
}

let synth: Synth;
const state = vi.fn();
beforeEach(() => {
  state.mockClear();
  vi.useFakeTimers();
  synth = new Synth();
  vi.stubGlobal("speechSynthesis", synth);
  vi.stubGlobal("SpeechSynthesisUtterance", Utterance);
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("Dive local speech playback", () => {
  it("keeps the selected local voice when the browser changes its default, and stops if that voice disappears", () => {
    const p = createPlayback(state, "zh-CN", undefined, 1.2);
    p.say("第一句。第二句。第三句。");
    const first = synth.utterances[0];
    first.onstart!();
    const replacement = { ...mandarin, default: true, name: "other" };
    const same = { ...mandarin };
    synth.update([replacement, same]);
    first.onend!();
    expect(synth.utterances.map(u => [u.voice?.name, u.rate])).toEqual([["Tingting", 1.2], ["Tingting", 1.2]]);
    expect(synth.utterances[1].voice).toBe(same);
    synth.update([replacement]);
    expect(state).toHaveBeenLastCalledWith("unavailable");
    expect(synth.cancel).toHaveBeenCalledOnce();
    synth.update([same]);
    expect(synth.utterances).toHaveLength(2);
    p.close();
  });

  it("queues readable sentences with an explicit local voice, skipping links, images and source", () => {
    const onChunk = vi.fn();
    const p = createPlayback(state, "zh-CN", onChunk);
    p.say("# 已打开 **项目**。\n\n[详情](https://example.org/docs)请按 `F11`！\n\n![screen](data:x)\n\n```ts\nalert('secret')\n```");
    p.say("完成了。 https://example.org");
    expect(synth.utterances).toHaveLength(1);
    const first = synth.utterances[0];
    expect(first.voice).toBe(mandarin);
    expect(first.lang).toBe("zh-CN");
    expect(onChunk).not.toHaveBeenCalled();
    first.onstart!();
    expect(onChunk.mock.calls.flat()).toEqual(["已打开 项目。"]);
    first.onend!();
    synth.utterances[1].onstart!();
    expect(onChunk.mock.calls.flat()).toEqual(["已打开 项目。", "详情请按 F11！"]);
    synth.utterances[1].onend!();
    synth.utterances[2].onend!();
    expect(synth.utterances.map(u => u.text)).toEqual(["已打开 项目。", "详情请按 F11！", "完成了。"]);
    expect(state.mock.calls.flat()).toEqual(["loading", "ready", "talking", "ready"]);
    expect(vi.getTimerCount()).toBe(0);
    p.close();
  });

  it("never invokes an unspecified, remote or wrong-language voice, even after a voice list change", () => {
    synth.voices = [english, cloud];
    const p = createPlayback(state);
    p.say("不支持时只显示字幕");
    expect(state).toHaveBeenLastCalledWith("unavailable");
    synth.update([mandarin]);
    expect(synth.utterances).toHaveLength(0);
    p.say("新消息。下一句。");
    synth.update([cloud]);
    expect(synth.cancel).toHaveBeenCalledOnce();
    expect(state).toHaveBeenLastCalledWith("unavailable");
    expect(synth.utterances.map(u => u.voice)).toEqual([mandarin]);
    p.close();
  });

  it("can select another local language explicitly", () => {
    const p = createPlayback(state, "en");
    p.say("Done.");
    expect(synth.utterances[0].voice).toBe(english);
    p.close();
  });

  it("bounds long utterances without splitting surrogate pairs, including when canceled before audio starts", () => {
    const onChunk = vi.fn();
    const p = createPlayback(state, undefined, onChunk);
    const text = "长".repeat(111) + "𠀀" + "尾".repeat(52);
    p.say(text);
    const first = synth.utterances[0];
    expect(first.text).toBe("长".repeat(111) + "𠀀");
    const start = first.onstart!;
    p.interrupt();
    start();
    expect(synth.cancel).toHaveBeenCalledOnce();
    expect(synth.utterances).toHaveLength(1);
    expect(onChunk).not.toHaveBeenCalled();
    expect(state).toHaveBeenLastCalledWith("ready");
    p.close();
  });

  it("degrades to captions if the browser does not expose speech synthesis", () => {
    vi.stubGlobal("speechSynthesis", undefined);
    const p = createPlayback(state);
    p.say("正在执行。");
    expect(state.mock.calls.flat()).toEqual(["unavailable"]);
    p.close();
  });

  it("handles delayed discovery and discards interrupted or timed out messages", () => {
    synth.voices = [];
    const p = createPlayback(state);
    p.say("旧任务。");
    p.interrupt();
    p.say("新任务。");
    synth.update([mandarin]);
    expect(synth.utterances.map(u => u.text)).toEqual(["新任务。"]);
    p.close();
    synth.voices = [];
    const next = createPlayback(state);
    next.say("迟到的任务。");
    vi.advanceTimersByTime(3000);
    expect(state).toHaveBeenLastCalledWith("unavailable");
    synth.update([mandarin]);
    expect(synth.utterances).toHaveLength(1);
    next.close();
  });

  it("cancels synchronously, discards the entire queue and ignores late events during a new turn", () => {
    const onChunk = vi.fn();
    const p = createPlayback(state, undefined, onChunk);
    p.say("正在打开。第二句。");
    p.say("第三句。");
    const { onstart, onend, onerror } = synth.utterances[0];
    onstart!();
    synth.cancel.mockImplementationOnce(() => onerror!());
    p.interrupt();
    expect(synth.cancel).toHaveBeenCalledOnce();
    expect(state).toHaveBeenLastCalledWith("ready");
    p.say("改为查看。");
    synth.utterances[1].onstart!();
    onerror!();
    onstart!();
    onend!();
    expect(onChunk.mock.calls.flat()).toEqual(["正在打开。", "改为查看。"]);
    expect(state).toHaveBeenLastCalledWith("talking");
    expect(synth.utterances.map(u => u.text)).toEqual(["正在打开。", "改为查看。"]);
    const end = synth.utterances[1].onend!;
    p.close();
    p.close();
    const count = state.mock.calls.length;
    end();
    p.say("已退出。");
    synth.update([]);
    expect(state).toHaveBeenCalledTimes(count);
    expect(synth.cancel).toHaveBeenCalledTimes(2);
    expect(vi.getTimerCount()).toBe(0);
  });

  it("recovers from an engine error or missing start event without replaying stale sentences", () => {
    const p = createPlayback(state);
    p.say("第一句。第二句。");
    synth.utterances[0].onerror!();
    expect(state).toHaveBeenLastCalledWith("error");
    p.say("引擎卡住。");
    vi.advanceTimersByTime(5100);
    expect(synth.cancel).toHaveBeenCalledTimes(2);
    p.say("恢复了。");
    expect(synth.utterances.map(u => u.text)).toEqual(["第一句。", "引擎卡住。", "恢复了。"]);
    synth.utterances[2].onstart!();
    expect(state).toHaveBeenLastCalledWith("talking");
    p.close();
  });
});
