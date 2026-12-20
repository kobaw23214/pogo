import { computed, effectScope, nextTick, ref, shallowRef } from "vue";
import { afterEach, describe, expect, it, vi } from "vitest";
import { echoGate } from "./echo";
import { useDive } from "./useDive";
import { askSideQuestion } from "../sideQuestion";
vi.mock("../sideQuestion", async original => ({
  ...await original<typeof import("../sideQuestion")>(), askSideQuestion: vi.fn(),
}));
const ask = vi.mocked(askSideQuestion);
import type { DiveGrounding, DiveTiming, RunInfo } from "@/api/types";
import type { CaptureCallbacks } from "./segmentation";
import type { ComputerChoice, DiveScope } from "@/agent/page/useComputer";

const audio = vi.hoisted(() => ({
  say: vi.fn(), cancel: vi.fn(), speakerClose: vi.fn(),
  open: vi.fn(), model: vi.fn(), mute: vi.fn(), close: vi.fn(), release: vi.fn(),
}));
vi.mock("./display", () => ({ useDiveDisplay: vi.fn() }));
vi.mock("./playback", async original => ({
  ...await original<typeof import("./playback")>(),
  createPlayback(notify: (value: string) => void, _locale: string, chunk: (text: string) => void) {
    notify("ready");
    return {
      append(text: string) { audio.say(text); notify("talking"); chunk(text); },
      say(text: string) { audio.say(text); notify("talking"); chunk(text); },
      interrupt() { audio.cancel(); notify("ready"); },
      close: audio.speakerClose,
    };
  },
}));
vi.mock("./capture", () => ({ startCapture: audio.open }));
vi.mock("./recognizer", () => ({ createRecognizer: audio.model }));
vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), onBeforeUnmount: () => {} }));
const target: ComputerChoice = { device: "pc", name: "Desk", fingerprint: "fp", model: "vision", visual: true,
  control: true, realtime: true, continuous: true, full_desktop: true, desktop_fusion: true };
const cleanup: (() => void)[] = [];
afterEach(() => {
  cleanup.splice(0).forEach(fn => fn());
  vi.unstubAllGlobals();
  vi.clearAllMocks();
  ask.mockReset();
});
async function setup(secure = true, selected: ComputerChoice = target, studioAgentId = "") {
  const win = Object.assign(new EventTarget(), { isSecureContext: secure });
  vi.stubGlobal("window", win);
  vi.stubGlobal("navigator", { mediaDevices: { getUserMedia: vi.fn() } });
  const state = ref<string | null>(null);
  const choice = shallowRef<ComputerChoice|null>(null);
  const computer = {
    inspecting: vi.fn(() => false),
    bindDesktopView: vi.fn((selected: ComputerChoice) => (sid: string) => selected === target && sid === "s1" && state.value === "active" ? "grant" : undefined),
    enabled: ref(true), state, choice, progress: ref({ last_action: "verified" }),
    paused: computed(() => state.value === "paused"), canPause: computed(() => state.value === "active"),
    pause: vi.fn(async () => { state.value = "pausing"; return true; }),
    steer: vi.fn(async (_text: string) => true), resume: vi.fn(async () => true),
    stop: vi.fn(async () => { choice.value = null; state.value = null; }),
    stopPaused: vi.fn((_selected: ComputerChoice): (() => boolean) | undefined => {
      state.value = "stopping";
      return () => true;
    }),
  };
  const host = { computer, studioAgentId, exchanges: shallowRef<unknown[]>([]), t: (key: string, args?: { cause?: string }) => args?.cause ?? key, stream: {
    endedRunId: ref<string>(), run: ref<RunInfo>({ active: false }), switching: ref(false), displaySessionId: ref("s1"), messages: ref<unknown[]>([]), liveVersion: ref(0), live: ref({active: false}) }, current: ref("s1"), modelInEffect: ref("vision"), busy: ref(false), sending: ref(false),
    studioCapabilities: ref({ tools: ["computer"] }), studioCapabilitiesError: ref(""), sendDive: vi.fn(async (_text: string, _device: ComputerChoice, _signal: AbortSignal, accept: (run: string) => void, _refusal?: (key: string) => void, _scope?: DiveScope, _grounding?: DiveGrounding) => { accept("run"); return true; }) };
  audio.model.mockResolvedValue({ close: audio.release });
  audio.open.mockResolvedValue({ mute: audio.mute, close: audio.close, playback: vi.fn() });
  const scope = effectScope();
  const dive = scope.run(() => useDive(host as never))!;
  cleanup.push(() => { dive.exit(); scope.stop(); });
  await dive.start(selected);
  const original = audio.open.mock.calls[0]?.[1] as CaptureCallbacks;
  const gate = echoGate(audio.open.mock.calls[0]?.[2], id => original.onSpeech(id));
  const cb = {
    onSpeech(id: number) { gate.begin(id); gate.near(id); },
    echo: gate.begin,
    onPartial(raw: string, id: number) {
      const text = gate.text(raw, id, false);
      if (text !== undefined) original.onPartial(text, id);
    },
    onFinal(raw: string, id: number) {
      const text = gate.text(raw, id, true);
      if (text !== undefined) original.onFinal(text, id);
    },
  };
  return { host, computer, state, choice, dive, cb, win };
}
const flush = async () => { await nextTick(); await Promise.resolve(); await nextTick(); };

describe("voice and real-time controls share one desktop grant", () => {
  it("snapshots only the displayed session on entry and never speaks, submits or duplicates history", async () => {
    const { host, dive } = await setup();
    dive.exit();
    const previous = { user: { id: "u1", text: "Earlier" }, finished: true,
      answer: { id: "a1", text: "**Answer**", calls: [] } };
    host.exchanges.value = [previous];
    await dive.start(target);
    expect(dive.history.value.map(row => row.text)).toEqual(["Earlier", "**Answer**"]);
    expect(audio.say).not.toHaveBeenCalled();
    expect(host.sendDive).not.toHaveBeenCalled();
    await dive.typeTask("New");
    host.exchanges.value = [previous, { user: { id: "u2", text: "New" } }];
    await flush();
    expect(dive.history.value).toHaveLength(2);
    expect(dive.lines.value.map(row => row.text)).toEqual(["New"]);
    host.current.value = "another";
    expect(dive.history.value).toEqual([]);
    expect(dive.lines.value).toEqual([]);
  });
  it("never imports a previous session during a switch and waits for the selected snapshot", async () => {
    const { host, dive } = await setup();
    dive.exit();
    host.current.value = "s2";
    host.stream.switching.value = true;
    host.exchanges.value = [{ user: { id: "u1", text: "wrong session" } }];
    await dive.start(target);
    expect(dive.history.value).toEqual([]);
    host.exchanges.value = [{ user: { id: "u2", text: "correct session" } }];
    host.stream.displaySessionId.value = "s2";
    host.stream.switching.value = false;
    await flush();
    expect(dive.history.value.map(row => row.text)).toEqual(["correct session"]);
    expect(audio.say).not.toHaveBeenCalled();
  });
  it("binds a typed task to Dive and keeps corrections in the same history", async () => {
    const { host, dive, state } = await setup();
    dive.mute();
    expect(await dive.typeTask("/compact")).toBe(false);
    expect(await dive.typeTask("  Open an app  ")).toBe(true);
    expect(host.sendDive).toHaveBeenCalledExactlyOnceWith("Open an app", target, expect.any(AbortSignal), expect.any(Function), expect.any(Function), false);
    state.value = "active";
    expect(await dive.typeTask("Open another app")).toBe(false);
    state.value = "paused";
    dive.recordEdit("Change the goal");
    state.value = null;
    expect(dive.lines.value.map(line => line.text)).toEqual(["Open an app", "Change the goal"]);
    dive.exit();
    expect(dive.lines.value).toEqual([]);
  });

  it("keeps partial text local and submits each final only once", async () => {
    const { host, cb, dive } = await setup();
    cb.onSpeech(1);
    cb.onPartial("打开", 1);
    expect(dive.subtitle.value).toBe("打开");
    expect(dive.lines.value).toMatchObject([{ role: "user", text: "打开", partial: true }]);
    expect(host.sendDive).not.toHaveBeenCalled();
    cb.onFinal("打开文档。", 1);
    cb.onFinal("打开文档。", 1);
    expect(host.sendDive).toHaveBeenCalledExactlyOnceWith("打开文档", target, expect.any(AbortSignal), expect.any(Function), expect.any(Function), false);
    expect(dive.lines.value).toMatchObject([{ role: "user", text: "打开文档。" }]);
    cb.onSpeech(2); cb.onFinal("/compact", 2);
    expect(host.sendDive).toHaveBeenCalledTimes(1);
  });
  it("waits for a complete correction, then pauses and waits for the acknowledgement", async () => {
    const { cb, computer, state } = await setup();
    state.value = "active";
    cb.onSpeech(1);
    expect(computer.pause).not.toHaveBeenCalled();
    cb.onFinal("改成搜索纪录片。", 1);
    expect(computer.pause).toHaveBeenCalledOnce();
    await flush();
    expect(computer.steer).not.toHaveBeenCalled();
    state.value = "paused";
    await flush();
    expect(computer.steer).toHaveBeenCalledExactlyOnceWith("改成搜索纪录片");
    expect(computer.resume).not.toHaveBeenCalled();
    cb.onSpeech(2); cb.onFinal("继续。", 2);
    await flush();
    expect(computer.resume).toHaveBeenCalledOnce();
  });
  it("drops a delayed resume after a new utterance, a mute or a pending action", async () => {
    const { cb, dive, computer, state } = await setup();
    state.value = "active";
    cb.onSpeech(1); cb.onFinal("继续", 1);
    cb.onSpeech(2); cb.onFinal("不要继续", 2);
    state.value = "paused";
    await flush();
    cb.onSpeech(3); dive.mute(); cb.onFinal("继续", 3); dive.mute();
    computer.progress.value.last_action = "unknown";
    cb.onSpeech(4); cb.onFinal("改为蓝色，然后继续", 4);
    await flush();
    expect(computer.resume).not.toHaveBeenCalled();
    expect(computer.steer).not.toHaveBeenCalled();
  });
  it("cannot apply stale text to another task and keeps listening after stopping a task", async () => {
    const { cb, computer, state, choice, dive, host } = await setup();
    state.value = "active";
    cb.onSpeech(1); cb.onFinal("停止任务", 1);
    await flush();
    expect(computer.stop).toHaveBeenCalledOnce();
    expect(dive.listening.value).toBe(true);
    expect(choice.value).toBe(target);
    cb.onSpeech(2); cb.onFinal("查看下一个项目", 2);
    expect(host.sendDive).toHaveBeenCalledOnce();
    state.value = "active"; cb.onSpeech(3);
    state.value = null; state.value = "paused"; cb.onFinal("继续", 3);
    await flush();
    expect(computer.resume).not.toHaveBeenCalled();
    expect(host.sendDive).toHaveBeenCalledOnce();
  });
  it("won't resume after a rejected edit", async () => {
    const { cb, computer, state } = await setup();
    state.value = "paused";
    computer.steer.mockResolvedValueOnce(false);
    cb.onSpeech(1); cb.onFinal("改为蓝色，然后继续", 1);
    await flush();
    expect(computer.steer).toHaveBeenCalledOnce();
    expect(computer.resume).not.toHaveBeenCalled();
  });
  it.each(["navigate", "offline", "session", "auth"])("closes audio and drops late text on %s", async cause => {
    const { cb, host, win } = await setup();
    cb.onSpeech(1);
    if (cause === "session") host.current.value = "s2";
    else win.dispatchEvent(new Event(cause === "auth" ? "pogo:auth-changed" : cause === "navigate" ? "pagehide" : cause));
    cb.onFinal("打开文件", 1);
    expect(host.sendDive).not.toHaveBeenCalled();
    expect(audio.close).toHaveBeenCalledOnce();
    expect(audio.release).toHaveBeenCalledOnce();
  });
  it("does not request the mic or the model on insecure origins", async () => {
    const { dive } = await setup(false);
    expect(dive.sessionError.value).toBe("dive.insecure");
    expect(audio.model).not.toHaveBeenCalled();
    expect(audio.open).not.toHaveBeenCalled();
  });
});

describe("duplex Dive", () => {
  it.each(["speaking", "recognizing", "reporting", "sending"])("keeps Dive open and refreshes only the image for an interruption while %s", async timing => {
    const { host, dive, state, computer, cb } = await setup();
    cb.onSpeech(1);
    cb.onFinal("呃，看下桌面上有什么。", 1);
    await flush();
    state.value = "active";
    const text = "当前显示的是 Windows 桌面，可以看到文件夹和文件。";
    if (timing === "reporting") Object.assign(computer.progress.value, { dive_reply: { run: "run", text } });
    else host.stream.messages.value = [{ role: "assistant", run_id: "run", content: [{ type: "text", text }] }];
    if (timing === "speaking" || timing === "sending") state.value = null;
    await flush();
    expect(dive.speakingNow.value).toBe(true);
    cb.onSpeech(2);
    expect(dive.speakingNow.value).toBe(false);
    if (timing === "recognizing") state.value = null;
    if (timing === "sending") host.sending.value = true;
    const q = "现在是不是打开了很多文件夹？";
    cb.onFinal(q, 2);
    if (timing === "reporting" || timing === "sending") {
      await flush();
      expect(host.sendDive).toHaveBeenCalledOnce();
      state.value = null;
      host.sending.value = false;
    }
    await flush();
    expect(ask).not.toHaveBeenCalled();
    expect(host.sendDive).toHaveBeenCalledTimes(2);
    expect(host.sendDive).toHaveBeenLastCalledWith(q, target, expect.any(AbortSignal), expect.any(Function), expect.any(Function), true);
    expect(computer.stop).not.toHaveBeenCalled();
    expect(computer.pause).not.toHaveBeenCalled();
    expect(dive.active.value && dive.listening.value).toBe(true);
    expect(audio.close).not.toHaveBeenCalled();
  });
  it.each(["exit", "session", "another turn", "new task"])("drops the waiting readback after %s", async change => {
    const { host, dive, state, cb } = await setup();
    await dive.typeTask("查看桌面");
    state.value = "active";
    state.value = null;
    host.sending.value = true;
    cb.onSpeech(1); cb.onFinal("现在是不是打开了很多文件夹？", 1);
    await flush();
    if (change === "exit") dive.exit();
    if (change === "session") host.current.value = "another";
    if (change === "another turn") cb.onSpeech(2);
    if (change === "new task") { state.value = "active"; state.value = null; }
    host.sending.value = false;
    await flush();
    expect(ask).not.toHaveBeenCalled();
    expect(host.sendDive).toHaveBeenCalledOnce();
  });
  it("borrows a live view for the folder question without interrupting work", async () => {
    const { host, dive, cb, state, computer } = await setup();
    await dive.typeTask("查看当前桌面");
    state.value = "active";
    ask.mockResolvedValueOnce({ answer: "当前只看到图标。" });
    cb.onSpeech(1); cb.onFinal("现在是不是打开了很多文件夹？", 1);
    await flush();
    expect(ask.mock.calls[0][3]?.desktopView?.("s1")).toBe("grant");
    expect(host.sendDive).toHaveBeenCalledOnce();
    expect(computer.stop).not.toHaveBeenCalled();
    expect(computer.pause).not.toHaveBeenCalled();
    expect(computer.steer).not.toHaveBeenCalled();
  });
  const answer = { role: "assistant", run_id: "run", content: [{ type: "text", text: "收到，正在查看第一份文件。" }] };
  it("speaks only the matching settled reply once, then accepts a fresh correction during playback", async () => {
    const { cb, dive, host } = await setup();
    await dive.typeTask("查看文件");
    host.stream.messages.value = [{...answer, run_id: "unrelated"}, {...answer, content: [...answer.content, {type: "tool_use"}]}];
    await flush();
    expect(audio.say).not.toHaveBeenCalled();
    host.stream.messages.value = [answer];
    await flush();
    host.stream.messages.value = [answer];
    await flush();
    expect(audio.say).toHaveBeenCalledExactlyOnceWith(answer.content[0].text);
    expect(dive.listening.value && dive.speakingNow.value).toBe(true);
    cb.onSpeech(1);
    expect(dive.speakingNow.value).toBe(false);
    expect(dive.interrupted.value).toBe(true);
    cb.onFinal("不对，换成第二份文件。", 1);
    await flush();
    expect(host.sendDive).toHaveBeenLastCalledWith("不对,换成第二份文件", target, expect.any(AbortSignal), expect.any(Function), expect.any(Function), false);
  });
  it("streams a ticket-bound draft into one bubble and flushes only the unread tail", async () => {
    const { dive, computer, host } = await setup();
    await dive.typeTask("Read");
    const update = (text: string) => Object.assign(computer.progress.value, { dive_reply: { run: "run", text } });
    update("**First**。Sec");
    await flush();
    expect(dive.lines.value[1]?.partial).toBe(true);
    expect(audio.say).toHaveBeenCalledExactlyOnceWith("First。");
    update("**First**。Second。Tail");
    await flush();
    host.stream.messages.value = [{ ...answer, content: [{ type: "text", text: "**First**。Second。Tail" }] }];
    await flush();
    expect(audio.say.mock.calls.flat()).toEqual(["First。", "Second。", "Tail"]);
    expect(dive.lines.value).toHaveLength(2);
  });
  it("silences future tokens of an interrupted draft including the final message", async () => {
    const { dive, computer, host } = await setup();
    await dive.typeTask("Read");
    Object.assign(computer.progress.value, { dive_reply: { run: "run", text: "First。" } });
    await flush();
    dive.interrupt();
    host.stream.messages.value = [{ ...answer, content: [{ type: "text", text: "First。Second。" }] }];
    await flush();
    expect(audio.say).toHaveBeenCalledExactlyOnceWith("First。");
  });
  it("keeps the same desktop run active through a voice question, streamed answer, and typed follow-up", async () => {
    const { dive, computer, host, cb, state } = await setup();
    await dive.typeTask("打开文件");
    state.value = "active";
    host.busy.value = true;
    let done!: (reply: { answer: string }) => void;
    ask.mockImplementationOnce((_sid, _q, _earlier, opts) => {
      opts?.onText?.("还在执行。");
      return new Promise(resolve => { done = resolve; });
    });
    cb.onSpeech(1);
    cb.onPartial("暂停", 1);
    cb.onFinal("暂停是什么意思？", 1);
    await flush();
    expect(ask).toHaveBeenCalledWith("s1", "暂停是什么意思？", [], expect.objectContaining({ dive: true }));
    expect(computer.pause).not.toHaveBeenCalled();
    expect(dive.answering.value).toBe(true);
    expect(dive.lines.value[2]).toMatchObject({ discussion: true, text: "还在执行。", partial: true });
    expect(audio.say).toHaveBeenCalledWith("还在执行。");
    done({ answer: "还在执行。" });
    await flush();
    ask.mockResolvedValueOnce({ answer: "下一句。" });
    expect(await dive.typeTask("那接下来呢？")).toBe(true);
    await flush();
    expect(ask.mock.calls[1][2]).toEqual([{ question: "暂停是什么意思？", answer: "还在执行。" }]);
    expect(state.value).toBe("active");
    expect(computer.steer).not.toHaveBeenCalled();
    expect(computer.resume).not.toHaveBeenCalled();
    expect(computer.stop).not.toHaveBeenCalled();
    expect(host.sendDive).toHaveBeenCalledOnce();
  });

  it("keeps chat alive across the last heartbeat and queues the desktop result after speech", async () => {
    const { dive, host, cb, state } = await setup();
    await dive.typeTask("打开文件");
    state.value = "active";
    let done!: (reply: { answer: string }) => void;
    ask.mockImplementationOnce(() => new Promise(resolve => { done = resolve; }));
    cb.onSpeech(1);
    cb.onFinal("三加五等于几？", 1);
    await flush();
    state.value = null;
    host.stream.messages.value = [answer];
    await flush();
    expect(audio.say).not.toHaveBeenCalled();
    done({ answer: "八。" });
    await flush();
    expect(audio.say.mock.calls.flat()).toEqual(["八。", answer.content[0].text]);
    expect(dive.lines.value.map(r => r.text)).toEqual(["打开文件", "三加五等于几？", "八。", answer.content[0].text]);
  });

  it("does not cancel a paused task on questions, and ignores stale answers after an interrupt or exit", async () => {
    const { dive, computer, state, cb } = await setup();
    state.value = "paused";
    let done!: (reply: { answer: string }) => void;
    ask.mockImplementationOnce(() => new Promise(resolve => { done = resolve; }));
    await dive.typeTask("你在做什么？");
    await flush();
    const opts = ask.mock.calls[0][3]!;
    cb.onSpeech(1); cb.onFinal("别说了", 1);
    expect(opts.signal?.aborted).toBe(true);
    opts.onText?.("late");
    done({ answer: "stale" });
    await flush();
    expect(dive.lines.value.map(r => r.text).join("")).not.toMatch(/late|stale/);
    expect(audio.say).not.toHaveBeenCalled();
    expect(computer.pause).not.toHaveBeenCalled();
    expect(computer.stop).not.toHaveBeenCalled();
    expect(computer.resume).not.toHaveBeenCalled();
    ask.mockImplementationOnce(() => new Promise(resolve => { done = resolve; }));
    await dive.typeTask("你觉得呢？");
    await flush();
    dive.exit();
    done({ answer: "too late" });
    await flush();
    expect(ask.mock.calls[1][3]?.signal?.aborted).toBe(true);
    expect(dive.lines.value).toEqual([]);
  });
  it("routes a question to conversation even if the desktop finishes during recognition", async () => {
    const { host, cb, state } = await setup();
    state.value = "active";
    cb.onSpeech(1);
    state.value = null;
    ask.mockResolvedValueOnce({ answer: "已结束。" });
    cb.onFinal("你在做什么？", 1);
    await flush();
    expect(ask).toHaveBeenCalledOnce();
    expect(host.sendDive).not.toHaveBeenCalled();
  });

  it("interrupts speech immediately but pauses the task only on explicit pause", async () => {
    const { cb, dive, host, computer, state } = await setup();
    host.sendDive.mockImplementationOnce(async (_t, _d, _s, accept) => { state.value = "active"; accept("run"); return true; });
    await dive.typeTask("看桌面");
    expect(audio.say).not.toHaveBeenCalled();
    expect(dive.speakingNow.value).toBe(false);
    cb.onSpeech(1);
    expect(dive.speakingNow.value).toBe(false);
    expect(computer.pause).not.toHaveBeenCalled();
    cb.onFinal("暂停", 1);
    expect(computer.pause).toHaveBeenCalledOnce();
    await flush();
    expect(audio.say).not.toHaveBeenCalled();
    state.value = "paused"; await flush();
    expect(audio.say).toHaveBeenLastCalledWith("dive.sayPaused");
    cb.onSpeech(2); cb.onFinal("改为输入蓝天", 2);
    await flush();
    expect(audio.say).toHaveBeenLastCalledWith("dive.sayEdited");
    expect(computer.resume).not.toHaveBeenCalled();
    cb.onSpeech(3); cb.onFinal("继续", 3);
    await flush();
    expect(audio.say).toHaveBeenLastCalledWith("dive.sayResumed");
    expect(computer.resume).toHaveBeenCalledOnce();
    expect(audio.mute).not.toHaveBeenCalled();
    expect(host.sendDive).toHaveBeenCalledOnce();
  });
  it("prevents a fragment of speaker echo from becoming a task, even after recognition delay", async () => {
    const { cb, dive, host } = await setup();
    await dive.typeTask("看看文件");
    host.stream.messages.value = [answer];
    await flush();
    cb.echo(1); cb.onPartial("正在查看", 1);
    cb.onFinal("正在查找第一份文件", 1);
    await flush();
    expect(host.sendDive).toHaveBeenCalledOnce();
    expect(dive.lines.value).toHaveLength(2);
    expect(dive.speakingNow.value).toBe(true);
  });
  it("keeps a user correction that starts just before the last control heartbeat", async () => {
    const { cb, dive, host, state } = await setup();
    await dive.typeTask("看桌面");
    state.value = "active";
    host.stream.messages.value = [answer];
    await flush();
    dive.interrupt();
    cb.onSpeech(1);
    state.value = null;
    cb.onFinal("改成打开第二份", 1);
    await flush();
    expect(host.sendDive).toHaveBeenCalledTimes(2);
  });
  it("doesn't speak an older run or restart after toggling output and leaving", async () => {
    const { host, dive } = await setup();
    await dive.typeTask("任务一");
    host.sendDive.mockImplementationOnce(async (_t, _d, _s, accept) => { accept("new"); return true; });
    await dive.typeTask("任务二");
    host.stream.messages.value = [answer]; await flush();
    expect(audio.say).not.toHaveBeenCalled();
    dive.toggleVoice();
    host.stream.messages.value = [answer, {...answer, run_id: "new"}]; await flush();
    dive.toggleVoice();
    expect(dive.listening.value).toBe(true);
    expect(audio.say).not.toHaveBeenCalled();
    dive.exit();
    expect(audio.speakerClose).toHaveBeenCalledOnce();
  });
});

describe("Dive startup failures", () => {
  it.each([
    ["ASR_WORKER", "dive.components"],
    ["ASR_LOAD_TIMEOUT", "dive.model"],
    ["ASR_INTEGRITY", "dive.model"],
  ])("classifies %s before requesting the microphone", async (reason, key) => {
    audio.model.mockRejectedValueOnce(new Error(reason));
    const { dive, host } = await setup();
    expect(dive.sessionError.value).toBe(key);
    expect(audio.open).not.toHaveBeenCalled();
    expect(host.sendDive).not.toHaveBeenCalled();
  });

  it.each([
    [new Error("vad-failed"), "dive.components"],
    [new Error("worklet-load"), "dive.components"],
    [new DOMException("denied", "NotAllowedError"), "dive.denied"],
  ])("distinguishes capture startup errors from microphone denial (%s)", async (error, key) => {
    audio.open.mockRejectedValueOnce(error);
    const { dive } = await setup();
    expect(dive.sessionError.value).toBe(key);
    expect(audio.release).toHaveBeenCalledOnce();
  });
});

describe("conversation pause and exit", () => {
  it("ignores room speech in standby, including partial text, then wakes locally", async () => {
    const { dive, cb, host } = await setup();
    const fetcher = vi.fn();
    vi.stubGlobal("fetch", fetcher);
    cb.onSpeech(1); cb.onPartial("暂停对话", 1);
    expect(dive.standby.value).toBe(false);
    cb.onFinal("我们先暂停一下对话吧。", 1);
    expect(dive.standby.value).toBe(true);
    expect(dive.listening.value).toBe(false);
    cb.onSpeech(2); cb.onPartial("打开文件", 2); cb.onFinal("打开文件", 2);
    cb.onSpeech(3); cb.onFinal("我得出门了，回头再聊", 3);
    cb.onSpeech(4); cb.onFinal("我说的是恢复对话", 4);
    expect(dive.standby.value).toBe(true);
    expect(dive.lines.value).toEqual([]);
    expect(ask).not.toHaveBeenCalled();
    expect(fetcher).not.toHaveBeenCalled();
    expect(host.sendDive).not.toHaveBeenCalled();
    cb.onSpeech(5); cb.onFinal("我们接着聊吧。", 5);
    expect(dive.listening.value).toBe(true);
    cb.onSpeech(6); cb.onFinal("今天就聊到这儿吧。", 6);
    expect(dive.active.value).toBe(false);
    expect(audio.close).toHaveBeenCalledOnce();
  });
  it("holds the PC too, but waking the conversation never resumes a desktop action", async () => {
    const { dive, cb, computer, state, host } = await setup();
    await dive.typeTask("打开文件");
    state.value = "active";
    const holding = dive.typeTask("暂停对话");
    expect(computer.pause).toHaveBeenCalledOnce();
    state.value = "paused";
    await holding;
    expect(dive.standby.value).toBe(true);
    cb.onSpeech(1); cb.onFinal("恢复对话", 1);
    expect(dive.standby.value).toBe(false);
    expect(computer.resume).not.toHaveBeenCalled();
    host.stream.messages.value = [{ role: "assistant", run_id: "run", content: [{ type: "text", text: "late" }] }];
    await flush();
    expect(audio.say).not.toHaveBeenCalled();
    cb.onSpeech(2); cb.onFinal("继续任务", 2);
    await flush();
    expect(computer.resume).toHaveBeenCalledOnce();
    cb.onSpeech(3); cb.onFinal("结束对话", 3);
    expect(computer.stop).toHaveBeenCalledOnce();
    expect(dive.active.value).toBe(false);
  });
  it("doesn't allow a late wake transcript to reopen a manually muted or exited session", async () => {
    const { dive, cb } = await setup();
    await dive.typeTask("先暂停一下");
    cb.onSpeech(1);
    dive.mute();
    cb.onFinal("继续对话", 1);
    expect(dive.standby.value).toBe(true);
    dive.wake();
    expect(dive.phase.value).toBe("muted");
    await dive.typeTask("结束对话");
    cb.onSpeech(2); cb.onFinal("恢复对话", 2);
    expect(dive.active.value).toBe(false);
  });
  it("doesn't apply late model decisions, and never delegates ambiguous cues as PC tasks", async () => {
    const { dive, cb, host } = await setup();
    let resolve!: (r: Response) => void;
    const request = vi.fn(() => new Promise<Response>(done => { resolve = done; }));
    vi.stubGlobal("fetch", request);
    const pending = dive.typeTask("我得出门了，咱们回头再聊");
    expect(request).toHaveBeenCalledOnce();
    cb.onSpeech(1);
    resolve(Response.json({ intent: "exit" }));
    await pending;
    expect(dive.active.value).toBe(true);
    cb.onFinal("暂停对话", 1);
    dive.wake();
    const next = dive.typeTask("我得出门了，咱们回头再聊");
    resolve(Response.json({ intent: "none" }));
    await next;
    expect(host.sendDive).not.toHaveBeenCalled();
    expect(dive.notice.value).toBe("dive.clarify");
  });
});

describe("follow-up routing after a conversation", () => {
  it.each(["不是不是，你直接退出吧。", "不是你直接退出代务吧。", "结束当天对话吧。", "退出吧。", "结束今天的对话", "那就退出吧", "退出当前的会话"])(
    "really closes on %s without asking a model to say goodbye", async phrase => {
      const { host, cb, dive, computer, state } = await setup();
      ask.mockResolvedValueOnce({ answer: "你好。" });
      await dive.typeTask("你好");
      await flush();
      state.value = "active";
      cb.onSpeech(1); cb.onFinal(phrase, 1);
      expect(dive.active.value).toBe(false);
      expect(audio.close).toHaveBeenCalledOnce();
      expect(audio.speakerClose).toHaveBeenCalledOnce();
      expect(computer.stop).toHaveBeenCalledOnce();
      expect(ask).toHaveBeenCalledOnce();
      expect(host.sendDive).not.toHaveBeenCalled();
    });
  it("routes a corrected target after a split utterance, without inspecting the unrecognized name", async () => {
    const { host, cb, dive } = await setup();
    ask.mockResolvedValueOnce({ answer: "你好。" });
    await dive.typeTask("你好");
    await flush();
    cb.onSpeech(1); cb.onFinal("可以帮我看一下。", 1);
    cb.onSpeech(2); cb.onFinal("回头站回购站里有什么？", 2);
    expect(dive.notice.value).toBe("dive.targetPrompt");
    expect(host.sendDive).not.toHaveBeenCalled();
    cb.onSpeech(3); cb.onFinal("是回收站里源有什么？", 3);
    expect(host.sendDive).toHaveBeenCalledExactlyOnceWith("是回收站里源有什么", target, expect.any(AbortSignal), expect.any(Function), expect.any(Function), false);
    expect(ask).toHaveBeenCalledOnce();
  });
});

describe("inspection after a desktop task", () => {
  it.each(["speech", "text"])("checks the screen without retrying a failed close request via %s", async mode => {
    const { host, dive, state, cb, computer } = await setup();
    const close = "帮我关闭桌面上的所有窗口";
    const question = "啊，你关完了吗？";
    await dive.typeTask(close);
    state.value = "active";
    state.value = null;
    host.stream.run.value = { active: false, end_reason: "computer_decision", error: "computer_decision/key_unavailable" };
    host.stream.endedRunId.value = "run";
    await flush();
    expect(dive.lines.value[1]).toMatchObject({ failed: true, text: "runNotice.reason.computerKey" });
    host.sendDive.mockImplementationOnce(async (_, __, ___, accept) => { accept("readback"); return true; });
    if (mode === "speech") {
      cb.onSpeech(1);
      cb.onFinal(question, 1);
    } else await dive.typeTask(question);
    await flush();
    expect(dive.lines.value[0].text).toBe(close);
    expect(host.sendDive.mock.calls.map(call => [call[0], call[5]])).toEqual([["关闭所有窗口", false], [question, true]]);
    expect(ask).not.toHaveBeenCalled();
    expect(computer.steer).not.toHaveBeenCalled();
    expect(computer.resume).not.toHaveBeenCalled();
    expect(dive.active.value).toBe(true);
  });

  it("uses a new read-only turn after a split request and failed operation, never reissuing the action", async () => {
    const { host, dive, state, cb } = await setup();
    ask.mockResolvedValueOnce({ answer: "你好。" });
    await dive.typeTask("你好。"); await flush();
    cb.onSpeech(1); cb.onFinal("看一下。", 1);
    expect(host.sendDive).not.toHaveBeenCalled();
    cb.onSpeech(2); cb.onFinal("C盘有什么？", 2);
    await flush();
    expect(host.sendDive.mock.calls[0][5]).toBe(false);
    state.value = "active";
    state.value = null;
    host.busy.value = true;
    const q = "你打开了一个文件管理器是吗？";
    cb.onSpeech(3); cb.onFinal(q, 3);
    expect(host.sendDive).toHaveBeenCalledOnce();
    host.busy.value = false; await flush();
    expect(host.sendDive).toHaveBeenLastCalledWith(q, target, expect.any(AbortSignal), expect.any(Function), expect.any(Function), true);
    expect(ask).toHaveBeenCalledOnce();
    expect(target.control).toBe(true);
  });
  it("confirms from the current image during work and refreshes only across a normal release", async () => {
    const { host, dive, state, cb, computer } = await setup();
    await dive.typeTask("打开窗口");
    state.value = "active";
    const q = "你刚才打开了一个窗口，对吧？";
    ask.mockResolvedValueOnce({ answer: "当前可见。" });
    await dive.typeTask(q); await flush();
    expect(ask.mock.calls[0][3]?.desktopView?.("s1")).toBe("grant");
    expect(host.sendDive).toHaveBeenCalledOnce();
    expect(computer.pause).not.toHaveBeenCalled();
    cb.onSpeech(1); state.value = null;
    cb.onFinal(q, 1); await flush();
    expect(host.sendDive.mock.calls[1][0]).toBe(q);
    expect(host.sendDive.mock.calls[1][5]).toBe(true);
    expect(ask).toHaveBeenCalledOnce();
  });
  it("does not start a stale confirmation on exit while the prior run is ending", async () => {
    const { host, dive, state, computer } = await setup();
    await dive.typeTask("查看当前桌面");
    state.value = "active";
    Object.assign(computer.progress.value, { realtime: { reporting: true } });
    const pending = dive.typeTask("你打开了一个文件管理器是吗？");
    dive.exit(); state.value = null;
    expect(await pending).toBe(false);
    expect(host.sendDive).toHaveBeenCalledOnce();
    expect(ask).not.toHaveBeenCalled();
  });

  it("binds speech and typing to a fresh request without replaying the previous goal", async () => {
    const { host, dive, state, cb } = await setup();
    ask.mockResolvedValue({ answer: "你好。" });
    await dive.typeTask("你好");
    await flush();
    await dive.typeTask("哦，看一下回收站里有什么。");
    state.value = "active";
    state.value = null;
    await dive.typeTask("不，对你应该全屏看一下。");
    state.value = "active";
    cb.onSpeech(1);
    state.value = null;
    cb.onFinal("里面有几项？", 1);
    await flush();
    expect(host.sendDive.mock.calls.map(c => c[0])).toEqual(["哦，看一下回收站里有什么。", "不，对你应该全屏看一下。", "里面有几项"]);
    expect(ask).toHaveBeenCalledOnce();
    dive.exit();
    await dive.start(target);
    await dive.typeTask("里面有几项？");
    expect(host.sendDive).toHaveBeenCalledTimes(3);
    expect(ask).toHaveBeenCalledTimes(2);
  });
  it("waits for the last heartbeat when the answer is already streaming", async () => {
    const { host, dive, state, computer } = await setup();
    await dive.typeTask("查看当前窗口");
    state.value = "active";
    Object.assign(computer.progress.value, { dive_reply: { run: "run", text: "已打开" } });
    const followup = dive.typeTask("里面有几项？");
    expect(host.sendDive).toHaveBeenCalledOnce();
    state.value = null;
    expect(await followup).toBe(true);
    expect(host.sendDive.mock.calls[1][0]).toBe("里面有几项？");
    expect(ask).not.toHaveBeenCalled();
  });
  it("discards a wait for a fresh view on exit", async () => {
    const { host, dive, state, computer } = await setup();
    await dive.typeTask("查看当前窗口");
    state.value = "active";
    Object.assign(computer.progress.value, { realtime: { reporting: true } });
    const pending = dive.typeTask("全屏看一下");
    dive.exit();
    state.value = null;
    expect(await pending).toBe(false);
    expect(host.sendDive).toHaveBeenCalledOnce();
  });
  it("does not acquire a second lease or pause during a running task", async () => {
    const { host, dive, state, computer } = await setup();
    await dive.typeTask("查看当前窗口");
    state.value = "active";
    ask.mockResolvedValue({ answer: "稍等。" });
    await dive.typeTask("你现在看到什么？");
    expect(host.sendDive).toHaveBeenCalledOnce();
    expect(ask).toHaveBeenCalledOnce();
    expect(computer.pause).not.toHaveBeenCalled();
    expect(computer.stop).not.toHaveBeenCalled();
  });
});

describe("desktop-backed side questions", () => {
  it("shares only a live inspection, keeping its answer out of the normal thread", async () => {
    const { host, dive, state, cb, computer } = await setup();
    await dive.typeTask("查看当前窗口");
    state.value = "active";
    ask.mockResolvedValueOnce({ answer: "普通聊天" }).mockResolvedValueOnce({ answer: "共48项" }).mockResolvedValueOnce({ answer: "任务仍在运行" });
    await dive.typeTask("你觉得呢？");
    await flush();
    expect(ask.mock.calls[0][3]?.desktopView).toBeUndefined();
    cb.onSpeech(1);
    cb.onFinal("状态栏上有几项？", 1);
    await flush();
    expect(ask.mock.calls[1][2]).toEqual([]);
    expect(ask.mock.calls[1][3]?.desktopView?.("s1")).toBe("grant");
    expect(dive.lines.value[dive.lines.value.length-1]?.text).toBe("共48项");
    await dive.typeTask("你做到哪一步了？");
    await flush();
    expect(ask.mock.calls[2][2]).toEqual([{ question: "你觉得呢？", answer: "普通聊天" }]);
    expect(ask.mock.calls[2][3]?.desktopView).toBeUndefined();
    expect(computer.bindDesktopView).toHaveBeenCalledOnce();
    expect(host.sendDive).toHaveBeenCalledOnce();
    expect(computer.pause).not.toHaveBeenCalled();
    expect(computer.steer).not.toHaveBeenCalled();
  });
  it("drops a late visual answer and never replays or sends it to text chat", async () => {
    const { host, dive, state } = await setup();
    await dive.typeTask("看看当前窗口");
    state.value = "active";
    let finish!: (reply: { answer: string }) => void;
    ask.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    await dive.typeTask("这个报错写什么？");
    await flush();
    state.value = null;
    finish({ answer: "stale picture" });
    await flush();
    expect(dive.lines.value[dive.lines.value.length-1]).toMatchObject({ failed: true, text: "dive.viewUnavailable" });
    expect(audio.say).not.toHaveBeenCalledWith("stale picture");
    expect(ask).toHaveBeenCalledOnce();
    expect(host.sendDive).toHaveBeenCalledOnce();
  });
});

describe("reporting the specific failure of a Dive turn", () => {
  it.each([
    ["computer_decision", "computer_decision/key_unavailable", "computerKey"],
    ["computer_control", "TARGET_CHANGED", "computerWindowChanged"],
    ["computer_decision", "computer_decision/model_vision", "computerModelVision"],
    ["computer_decision", "provider SECRET", "computerDecision"],
    ["empty_reply", "provider SECRET", "emptyReply"],
    ["transport_error", "provider SECRET", "transport"],
  ])("announces %s %s once, after the control row has disappeared", async (end_reason, error, key) => {
    const { host, dive, state } = await setup();
    await dive.typeTask("打开那个窗口");
    state.value = "active";
    state.value = null;
    host.stream.run.value = { active: false, end_reason, error };
    host.stream.endedRunId.value = "run";
    await flush();
    host.stream.messages.value = [];
    await flush();
    expect(dive.lines.value).toHaveLength(2);
    expect(dive.lines.value[1]).toMatchObject({ role: "assistant", text: "runNotice.reason." + key, failed: true });
    expect(audio.say).toHaveBeenCalledExactlyOnceWith("runNotice.reason." + key);
  });

  it("matches a failure received before acceptance and replaces a draft without reading obsolete content", async () => {
    const { host, dive, computer } = await setup();
    host.stream.run.value = { active: false, end_reason: "computer_decision", error: "computer_decision/key_unavailable" };
    host.stream.endedRunId.value = "unrelated";
    await dive.typeTask("打开应用");
    Object.assign(computer.progress.value, { dive_reply: { run: "run", text: "Draft。" } });
    await flush();
    expect(dive.lines.value[1]).toMatchObject({ partial: true });
    host.stream.endedRunId.value = "run";
    await flush();
    expect(dive.lines.value).toHaveLength(2);
    expect(dive.lines.value[1]).toMatchObject({ text: "runNotice.reason.computerKey", failed: true });
    expect(audio.say).toHaveBeenLastCalledWith("runNotice.reason.computerKey");
    host.sendDive.mockImplementationOnce(async (_, __, ___, accept) => {
      host.stream.endedRunId.value = "early";
      await flush();
      accept("early");
      return true;
    });
    await dive.typeTask("打开第二个窗口");
    expect(dive.lines.value).toHaveLength(4);
    expect(dive.lines.value[3]).toMatchObject({ text: "runNotice.reason.computerKey", failed: true });
    expect(audio.say).toHaveBeenCalledTimes(3);
  });

  it.each(["muted","interrupted","exit"])("respects %s while receiving a failure", async mode => {
    const { host, dive, computer } = await setup();
    await dive.typeTask("查看窗口");
    if (mode === "interrupted") {
      Object.assign(computer.progress.value, { dive_reply: { run: "run", text: "Draft。" } });
      await flush();
      dive.interrupt();
    } else if (mode === "exit") dive.exit();
    else dive.toggleVoice();
    audio.say.mockClear();
    host.stream.run.value = { active: false, end_reason: "computer_control", error: "LOCKED" };
    host.stream.endedRunId.value = "run";
    await flush();
    expect(audio.say).not.toHaveBeenCalled();
    if (mode === "exit") expect(dive.lines.value).toHaveLength(0);
    else expect(dive.lines.value[1]).toMatchObject({ text: "runNotice.reason.computerLocked", failed: true });
  });

  it("keeps selection rejection and missing HTTP receipt distinct from model errors", async () => {
    const { host, dive, state } = await setup();
    host.sendDive.mockImplementationOnce(async (_, __, ___, ____, refused) => {
      state.value = "pending";
      state.value = null;
      refused?.("runNotice.reason.computerOffline");
      return false;
    });
    await dive.typeTask("打开目标");
    expect(dive.lines.value[1]).toMatchObject({ text: "runNotice.reason.computerOffline", failed: true });
    host.sendDive.mockResolvedValueOnce(true); // missing run ID
    await dive.typeTask("检查屏幕");
    expect(dive.lines.value[3]).toMatchObject({ text: "dive.receiptUnknown", failed: true });
    expect(audio.say).toHaveBeenLastCalledWith("dive.receiptUnknown");
  });
});

describe("local exit independent of desktop and conversation state", () => {
  it.each(["不是不是，你直接退出吧。", "不是你直接退出代务吧。"])("exits on final speech during a streamed conversation: %s", async phrase => {
    const { host, cb, dive, computer } = await setup();
    const fetcher = vi.fn();
    vi.stubGlobal("fetch", fetcher);
    let finish!: (reply: { answer: string }) => void;
    ask.mockImplementationOnce((_sid, _q, _earlier, opts) => {
      opts?.onText?.("准备关闭两个窗口。");
      return new Promise(resolve => { finish = resolve; });
    });
    await dive.typeTask("你觉得这两个该关吗？");
    await flush();
    expect(dive.answering.value).toBe(true);
    cb.onSpeech(1); cb.onPartial(phrase, 1);
    expect(dive.active.value).toBe(true);
    cb.onFinal(phrase, 1);
    expect(dive.active.value).toBe(false);
    expect(dive.phase.value).toBe("off");
    expect(computer.choice.value).toBeNull();
    expect(audio.close).toHaveBeenCalledOnce();
    expect(audio.release).toHaveBeenCalledOnce();
    expect(audio.speakerClose).toHaveBeenCalledOnce();
    expect(ask.mock.calls[0][3]?.signal?.aborted).toBe(true);
    audio.say.mockClear();
    finish({ answer: "晚到的对话。" });
    cb.onSpeech(2); cb.onFinal("打开浏览器", 2);
    await flush();
    expect(dive.lines.value).toEqual([]);
    expect(dive.answering.value).toBe(false);
    expect(audio.say).not.toHaveBeenCalled();
    expect(fetcher).not.toHaveBeenCalled();
    expect(ask).toHaveBeenCalledOnce();
    expect(host.sendDive).not.toHaveBeenCalled();
  });

  it.each(["pending", "active", "pausing", "paused", "stopping"])("typed exit works during %s and a partial utterance", async phase => {
    const { host, cb, dive, state, computer } = await setup();
    state.value = phase;
    host.busy.value = true;
    host.sending.value = true;
    cb.onSpeech(1); cb.onPartial("打开一个窗口", 1);
    expect(dive.phase.value).toBe("speaking");
    expect(await dive.typeTask("不是你直接退出代务吧。")).toBe(true);
    cb.onFinal("打开一个窗口", 1);
    await flush();
    expect(dive.phase.value).toBe("off");
    expect(dive.active.value).toBe(false);
    expect(audio.close).toHaveBeenCalledOnce();
    expect(computer.stop).toHaveBeenCalledOnce();
    expect(host.sendDive).not.toHaveBeenCalled();
    expect(ask).not.toHaveBeenCalled();
  });

  it("keeps the session closed when a delayed submission is accepted", async () => {
    const { dive, host, state, computer, cb } = await setup();
    let done!: () => void;
    host.sendDive.mockImplementationOnce(async (_text, _device, _signal, accept) => {
      state.value = "pending";
      await new Promise<void>(resolve => { done = resolve; });
      accept("late");
      return true;
    });
    const pending = dive.typeTask("打开一个窗口");
    cb.onSpeech(1); cb.onFinal("不是不是，你直接退出吧。", 1);
    done();
    await pending;
    host.stream.messages.value = [{ role: "assistant", run_id: "late", content: [{ type: "text", text: "晚到" }] }];
    await flush();
    expect(dive.phase.value).toBe("off");
    expect(dive.lines.value).toEqual([]);
    expect(audio.say).not.toHaveBeenCalled();
    expect(computer.stop).toHaveBeenCalledOnce();
    expect(host.sendDive).toHaveBeenCalledOnce();
  });

  it("keeps a window closure separate and exits from standby locally", async () => {
    const { dive, host, cb } = await setup();
    await dive.typeTask("关闭两个窗口");
    await dive.typeTask("关闭吧");
    expect(dive.active.value).toBe(true);
    await dive.typeTask("暂停对话");
    expect(dive.standby.value).toBe(true);
    cb.onSpeech(2); cb.onFinal("不是你直接退出代务吧。", 2);
    expect(dive.active.value).toBe(false);
    expect(host.sendDive).toHaveBeenCalledTimes(2);
    expect(ask).not.toHaveBeenCalled();
  });
});

describe("switching window operations", () => {
  const closing = "呃，帮我把打开的文件夹都给关闭吧。";
  const ambiguous = "呃，帮我把所有的文件都最小化吧。";

  it("recognizes both spoken requests after chat and keeps their original captions", async () => {
    const { host, cb, dive } = await setup();
    ask.mockResolvedValueOnce({ answer: "好的。" });
    await dive.typeTask("聊聊任务。");
    await flush();
    cb.onSpeech(1); cb.onFinal(closing, 1);
    await flush();
    expect(host.sendDive.mock.calls.map(c => c[0])).toEqual(["关闭所有文件夹窗口"]);
    cb.onSpeech(2); cb.onFinal(ambiguous, 2);
    await flush();
    expect(dive.lines.value.slice(-2).map(r => r.text)).toEqual([closing, ambiguous]);
    expect(ask).toHaveBeenCalledOnce();
    expect(dive.windowChange.value).toMatchObject({ stage: "choose", options: ["minimizeFolders", "minimizeAll"] });
    expect(host.sendDive).toHaveBeenCalledOnce();
    expect(await dive.confirmWindowChange("closeAll")).toBe(false);
    expect(await dive.confirmWindowChange("minimizeFolders")).toBe(true);
    expect(host.sendDive.mock.calls.map(c => c[0])).toEqual(["关闭所有文件夹窗口", "最小化所有文件夹窗口"]);
  });

  it("pauses before offering choices and waits for both stop and the old run to end, without steering", async () => {
    const { host, cb, computer, state, dive, choice } = await setup();
    await dive.typeTask(closing);
    state.value = "active";
    host.busy.value = true;
    cb.onSpeech(1); cb.onFinal(ambiguous, 1);
    expect(computer.pause).toHaveBeenCalledOnce();
    expect(dive.windowChange.value?.stage).toBe("pausing");
    expect(await dive.confirmWindowChange("minimizeAll")).toBe(false);
    state.value = "paused";
    await flush();
    expect(dive.windowChange.value).toMatchObject({ stage: "paused", options: ["minimizeFolders", "minimizeAll"] });
    expect(await dive.typeTask("继续")).toBe(false);
    expect(computer.resume).not.toHaveBeenCalled();
    expect(computer.stopPaused).not.toHaveBeenCalled();
    const applying = dive.confirmWindowChange("minimizeAll");
    expect(dive.windowChange.value?.stage).toBe("releasing");
    expect(computer.stopPaused).toHaveBeenCalledExactlyOnceWith(target);
    expect(await dive.confirmWindowChange("minimizeAll")).toBe(false);
    expect(host.sendDive).toHaveBeenCalledOnce();
    choice.value = null;
    state.value = null;
    await flush();
    expect(host.sendDive).toHaveBeenCalledOnce();
    host.busy.value = false;
    expect(await applying).toBe(true);
    expect(host.sendDive.mock.calls.map(c => [c[0], c[5]])).toEqual([["关闭所有文件夹窗口", false], ["最小化所有窗口", false]]);
    expect(ask).not.toHaveBeenCalled();
    expect(computer.resume).not.toHaveBeenCalled();
    expect(computer.steer).not.toHaveBeenCalled();
  });

  it.each(["呃，改为把所有窗口最小化吧。", "不关了，最小化所有窗口。", "不对，改成最小化所有窗口，然后继续。", "不关了。"])(
    "keeps the paused task paused on cancel until explicit resume after %s", async q => {
      const { host, dive, state, computer } = await setup();
      state.value = "active";
      const paused = dive.typeTask(q);
      expect(computer.pause).toHaveBeenCalledOnce();
      state.value = "paused";
      expect(await paused).toBe(true);
      expect(dive.windowChange.value).toMatchObject({ stage: "paused", options: q === "不关了。" ? [] : ["minimizeAll"] });
      dive.cancelWindowChange();
      expect(computer.steer).not.toHaveBeenCalled();
      expect(computer.stopPaused).not.toHaveBeenCalled();
      expect(computer.resume).not.toHaveBeenCalled();
      expect(host.sendDive).not.toHaveBeenCalled();
      await dive.typeTask("继续任务。");
      expect(computer.resume).toHaveBeenCalledOnce();
    });

  it.each(["reject", "timeout", "unknown", "end", "exit", "released-asr"])("sends no action on a pause boundary %s", async mode => {
    const { host, dive, state, computer, cb } = await setup();
    vi.useFakeTimers();
    try {
      state.value = "active";
      if (mode === "reject") computer.pause.mockResolvedValueOnce(false);
      if (mode === "unknown") computer.progress.value.last_action = "unknown";
      cb.onSpeech(1);
      if (mode === "released-asr") state.value = null;
      cb.onFinal(ambiguous, 1);
      if (mode === "exit") dive.exit();
      if (mode === "end") state.value = null;
      if (mode === "unknown") state.value = "paused";
      await vi.advanceTimersByTimeAsync(8000);
      if (mode === "reject" || mode === "timeout") expect(dive.windowChange.value?.stage).toBe("pauseFailed");
      if (mode === "unknown") expect(dive.windowChange.value?.stage).toBe("uncertain");
      if (mode === "released-asr" || mode === "end") expect(dive.notice.value).toBe("diveWindows.ended");
      expect(await dive.confirmWindowChange("minimizeFolders")).toBe(false);
      expect(host.sendDive).not.toHaveBeenCalled();
      expect(computer.resume).not.toHaveBeenCalled();
      expect(computer.stopPaused).not.toHaveBeenCalled();
    } finally { vi.useRealTimers(); }
  });

  it.each(["no-ack", "still-busy", "stop-timeout", "exit", "cancel", "barge"])("never runs a stale choice on %s", async mode => {
    const { host, dive, state, computer, cb } = await setup();
    vi.useFakeTimers();
    try {
      state.value = "paused";
      await dive.typeTask(ambiguous);
      if (mode === "no-ack") computer.stopPaused.mockReturnValueOnce(() => false);
      if (mode === "still-busy") host.busy.value = true;
      const applying = dive.confirmWindowChange("minimizeFolders");
      if (mode === "exit") dive.exit();
      if (mode === "cancel") dive.cancelWindowChange();
      if (mode === "barge") cb.onSpeech(1);
      if (mode !== "stop-timeout") state.value = null;
      await vi.advanceTimersByTimeAsync(12_000);
      expect(await applying).toBe(false);
      state.value = null;
      host.busy.value = false;
      await flush();
      expect(host.sendDive).not.toHaveBeenCalled();
      expect(computer.steer).not.toHaveBeenCalled();
      expect(computer.resume).not.toHaveBeenCalled();
    } finally { vi.useRealTimers(); }
  });

  it.each(["啊，你关完了吗？", "你觉得应该把所有窗口都最小化吗？", "为什么要关闭所有文件夹窗口？"])(
    "does not pause for a discussion or result question: %s", async q => {
      const { state, dive, computer } = await setup();
      state.value = "active";
      ask.mockResolvedValueOnce({ answer: "回答。" });
      await dive.typeTask(q);
      await flush();
      expect(ask).toHaveBeenCalledOnce();
      expect(dive.windowChange.value).toBeUndefined();
      expect(computer.pause).not.toHaveBeenCalled();
    });
});

describe("one Dive across desktop grants", () => {
  const first = "帮我看一下打开的文件夹有哪些。";
  const goal = "就是左下角的那个文件夹，它被折叠起来了，你帮我点一下，然后看一下打开了哪几个文件夹。";
  const follow = "不是不是，是左下角的搜索框的右右边的一个文件夹。";
  const locate = "你能确认一下点中的是哪个文件夹，或把展开后的画面发我吗？";

  async function scenario() {
    const pc = { ...target, displayID: "same-dive" };
    const ctx = await setup(true, pc);
    const { host, state } = ctx;
    let seq = 0;
    host.sendDive.mockImplementation(async (_, __, ___, accept) => { accept("run-" + ++seq); return true; });
    const answer = async (text: string, release = true, outcome: DiveTiming["outcome"] = "needs_target") => {
      state.value = "active";
      host.stream.messages.value = [...host.stream.messages.value, {
        run_id: "run-" + seq, role: "assistant", content: [{ type: "text", text }],
      }];
      if (release) finish({ outcome });
      await flush();
    };
    const finish = (patch: Partial<DiveTiming> = {}, result: Partial<RunInfo> = {}) => {
      const id = "run-" + seq;
      host.stream.endedRunId.value = id;
      host.stream.messages.value = [...host.stream.messages.value, {
        role: "user", id: "m" + seq, run_id: id, origin: "person", content: [],
        dive_timing: { run_id: id, total_ms: 900, steps: [], outcome: "needs_target", ...patch },
      }];
      host.stream.run.value = { active: false, end_reason: "completed", ...result };
      state.value = null;
    };
    return { ...ctx, pc, answer, finish };
  }

  it.each(["帮我看一下打开的文件夹有哪些。", "当前打开的窗口和标签页有哪些", "现在打开了多少文件夹", "Please list all open windows and tabs."])(
    "uses a snapshot even after chat for %s", async q => {
      const { host, dive, cb } = await scenario();
      ask.mockResolvedValueOnce({answer:"你好。"});
      await dive.typeTask("你好。");
      await flush();
      cb.onSpeech(1); cb.onFinal(q, 1);
      await flush();
      expect(host.sendDive.mock.calls.map(c=>[c[0], c[5]])).toEqual([[q, true]]);
      expect(ask).toHaveBeenCalledOnce();
    });

  it.each(["needs_target", "completed"] as const)("preserves the four spoken turns with a %s outcome", async outcome => {
    const { host, dive, cb, state, computer, answer } = await scenario();
    cb.onSpeech(1); cb.onFinal(first, 1);
    await flush();
    await answer("看到几个窗口。", true, "completed");
    cb.onSpeech(2); cb.onFinal(goal, 2);
    await flush();
    state.value = "active";
    ask.mockResolvedValueOnce({answer:"八。"});
    cb.onSpeech(3); cb.onFinal("3加5等于几？", 3);
    await flush();
    expect(ask).toHaveBeenCalledOnce();
    expect(ask.mock.calls[0][3]?.desktopView).toBeUndefined();
    expect(computer.pause).not.toHaveBeenCalled();
    expect(computer.stop).not.toHaveBeenCalled();
    expect(computer.steer).not.toHaveBeenCalled();
    await answer("看到任务栏图标。", true, outcome);
    cb.onSpeech(4); cb.onFinal(follow, 4);
    await flush();
    expect(host.sendDive.mock.calls.map(c=>c[5])).toEqual([true,"single_click",{
      referenceRun:"run-2", action:outcome === "completed" ? "inspect" : "click",
    }]);
    expect(dive.active.value).toBe(true);
  });

  it.each(["after speech", "while speaking", "before release", "while recognizing"])("resolves a correction from fresh pixels %s", async timing => {
    const { host, cb, dive, state, computer, answer, finish, pc } = await scenario();
    cb.onSpeech(1); cb.onFinal(first, 1); await flush();
    await answer("目前可见图标。");
    cb.onSpeech(2); cb.onFinal(goal, 2); await flush();
    await answer(locate, timing === "after speech" || timing === "while speaking");
    if (timing === "after speech") dive.interrupt();
    cb.onSpeech(3);
    if (timing === "while recognizing") finish();
    cb.onFinal(follow, 3);
    if (timing === "before release") {
      await flush();
      expect(host.sendDive).toHaveBeenCalledTimes(2);
      finish();
    }
    await flush();
    expect(state.value).toBeNull();
    expect(ask).not.toHaveBeenCalled();
    expect(dive.active.value && dive.listening.value).toBe(true);
    expect(computer.stop).not.toHaveBeenCalled();
    expect(host.sendDive.mock.calls.map(c => c[5])).toEqual([true, "single_click", {referenceRun: "run-2", action:"click"}]);
    expect(host.sendDive.mock.calls[2].slice(0,2)).toEqual([follow, pc]);
    expect(dive.lines.value[dive.lines.value.length-1]?.text).toBe(follow);
  });

  it("keeps the target across unrelated chat and a second clarification, without replay after success", async () => {
    const { host, dive, answer, computer } = await scenario();
    await dive.typeTask(goal);
    await answer(locate);
    expect(dive.notice.value).toBe("dive.targetLocation");
    ask.mockResolvedValue({answer:"八。"});
    await dive.typeTask("三加五等于几？");
    await flush();
    expect(ask).toHaveBeenCalledOnce();
    expect(host.sendDive).toHaveBeenCalledOnce();
    await dive.typeTask(follow);
    await answer("请告诉我具体位置。");
    await dive.typeTask("右边第二个");
    await answer("已经选中目标，当前画面里有两个窗口。", true, "completed");
    await dive.typeTask("右边那个");
    expect(host.sendDive.mock.calls.map(c=>c[5])).toEqual(["single_click", {referenceRun:"run-1",action:"click"},
      {referenceRun:"run-2",action:"click"}, {referenceRun:"run-3",action:"inspect"}]);
    expect(computer.pause).not.toHaveBeenCalled();
    expect(computer.steer).not.toHaveBeenCalled();
  });
  it.each([first, "删除所有文件", "点击发送按钮", "双击左边的图标"])("does not convert %s into a new click", async text => {
    const { host, dive, answer } = await scenario();
    await dive.typeTask(text);
    await answer("请告诉我它的位置。然后点一下右上角的图标。");
    await dive.typeTask(follow);
    expect(host.sendDive.mock.calls[host.sendDive.mock.calls.length-1]?.[5]).toEqual({referenceRun:"run-1",action:"inspect"});
    expect(host.sendDive.mock.calls[host.sendDive.mock.calls.length-1]?.[0]).toBe(follow);
  });
  it.each(["他", "它"])("uses the same single-click grant for ASR spelling %s, preserving the transcript", async pronoun => {
    const { host, cb } = await scenario();
    const speech = goal.replace("帮我点一下", "帮我看一下，" + pronoun + "点一下");
    cb.onSpeech(1); cb.onFinal(speech, 1);
    await flush();
    expect(host.sendDive.mock.calls[0][0]).toBe(speech);
    expect(host.sendDive.mock.calls[0][5]).toBe("single_click");
  });

  it("caps a named target without treating it as permission for a different click", async () => {
    const { host, dive, answer } = await scenario();
    await dive.typeTask("帮我点一下右侧的蓝色编辑图标");
    expect(host.sendDive.mock.calls[0][5]).toBe("single_click");
    await answer("请指明目标。");
    await dive.typeTask(follow);
    expect(host.sendDive.mock.calls[1][5]).toEqual({ referenceRun:"run-1", action:"inspect" });
  });

  it("preserves a read-only reference for an ordinary question without click metadata", async () => {
    const { host, dive, state, finish } = await scenario();
    await dive.typeTask(first);
    state.value = "active";
    finish({ outcome:undefined });
    await dive.typeTask(follow);
    expect(host.sendDive.mock.calls[1][5]).toEqual({ referenceRun:"run-1", action:"inspect" });
  });

  it.each(["completed", "computer_decision"])("retains a safe failure through an interjection, without reply text, end=%s", async end => {
    const { host, dive, state, computer, cb, finish } = await scenario();
    await dive.typeTask(goal);
    state.value = "active";
    ask.mockResolvedValueOnce({ answer: "八。" });
    cb.onSpeech(1); cb.onFinal("3加5等于几？", 1);
    await flush();
    expect(ask).toHaveBeenCalledOnce();
    expect(host.sendDive).toHaveBeenCalledOnce();
    expect(computer.pause).not.toHaveBeenCalled();
    expect(computer.stop).not.toHaveBeenCalled();
    expect(computer.steer).not.toHaveBeenCalled();
    finish({ outcome: "failed" }, { end_reason: end, error: end === "computer_decision" ? "computer_decision/action" : "" });
    await flush();
    expect(dive.notice.value).toBe("dive.targetLocation");
    cb.onSpeech(2); cb.onFinal(follow, 2);
    await flush();
    expect(host.sendDive.mock.calls.map(c => c[5])).toEqual(["single_click", { referenceRun: "run-1", action: "click" }]);
    expect(ask).toHaveBeenCalledOnce();
  });

  it("treats an explicit success as inspect only even if the text sounds like a question", async () => {
    const { host, dive, answer } = await scenario();
    await dive.typeTask(goal);
    await answer("请告诉我它在哪？", true, "completed");
    await dive.typeTask(follow);
    expect(host.sendDive.mock.calls[1][5]).toEqual({ referenceRun:"run-1", action:"inspect" });
  });

  it("awaits run_end after a final draft, and allows a correction without matching any words", async () => {
    const { host, dive, state, finish } = await scenario();
    await dive.typeTask(goal);
    state.value = "active";
    host.stream.run.value = { active:true, run_id:"run-1" };
    const pending = dive.typeTask(follow);
    state.value = null;
    await flush();
    expect(host.sendDive).toHaveBeenCalledOnce();
    finish({ outcome: "needs_target" });
    expect(await pending).toBe(true);
    expect(host.sendDive.mock.calls[1][5]).toEqual({ referenceRun:"run-1", action:"click" });
  });

  it.each(["missing","legacy","partial","wrong run","uncertain","stop","timeout"])("does not replay a click for %s", async reason => {
    const { host, dive, state, finish } = await scenario();
    await dive.typeTask(goal);
    state.value = "active";
    finish(reason === "missing" ? {outcome:undefined} : reason === "uncertain" ? {outcome:"uncertain"} :
      reason === "wrong run" ? { run_id:"other" } : { legacy:reason === "legacy", partial:reason === "partial" },
      reason === "timeout" ? { end_reason:"aborted", abort_reason:"idle" } : {});
    await flush();
    if (reason === "stop") await dive.typeTask("取消任务");
    await dive.typeTask(follow);
    expect(host.sendDive).toHaveBeenCalledOnce();
    if (reason === "uncertain") expect(dive.notice.value).toBe("computer.uncertain");
  });

  it.each(["exit", "new speech", "different session", "different display", "unconfirmed", "failed"])("drops a clarification after %s", async cause => {
    const { host, dive, cb, pc, answer, finish } = await scenario();
    await dive.typeTask(goal);
    await answer(locate, false);
    const pending = dive.typeTask(follow);
    if (cause === "exit") dive.exit();
    if (cause === "new speech") cb.onSpeech(3);
    if (cause === "different session") host.current.value = "s2";
    if (cause === "different display") pc.displayID = "other";
    finish();
    if (cause === "unconfirmed") host.stream.run.value.unconfirmed = 1;
    if (cause === "failed") host.stream.run.value.end_reason = "aborted";
    expect(await pending).toBe(false);
    expect(host.sendDive).toHaveBeenCalledOnce();
    expect(ask).not.toHaveBeenCalled();
  });
});

describe("waiting for the object of an open command", () => {
  const name = "那个grome浏览器，然后打开B站。";
  const feedback = "呃，你打开了吗？我没看到。";
  const retry = "在Cme me打开B站。";
  it("handles all four utterances after normal chat without guessing or repeating an action", async () => {
    const pc = { ...target, displayID: "this-dive" };
    const {cb, host, dive, computer, state} = await setup(true, pc);
    ask.mockResolvedValue({answer: "你好。"});
    await dive.typeTask("你好"); await flush();
    cb.onSpeech(1); cb.onFinal("帮我打开一下。", 1); await flush();
    expect(host.sendDive).not.toHaveBeenCalled();
    expect(audio.say).toHaveBeenLastCalledWith("dive.openTarget");
    expect(dive.lines.value.map(x => x.text).slice(-2)).toEqual(["帮我打开一下。", "dive.openTarget"]);
    cb.onSpeech(2); cb.onFinal(name, 2); await flush();
    expect(host.sendDive.mock.calls.map(c => [c[0],c[5]])).toEqual([[name,false]]);
    state.value="active";
    host.stream.messages.value=[{role:"user", origin:"person", run_id:"run", dive_timing:{run_id:"run",steps:[
        {kind:"observe",status:"ok"}, {kind:"act",status:"verified"}, {kind:"observe",status:"ok"},
      ],total_ms:1}, content:[{type:"text",text:name}]},
      {role:"assistant",run_id:"run",content:[{type:"text",text:"请核对当前页面。"}]}];
    host.stream.run.value={active:false,end_reason:"completed"};
    host.stream.endedRunId.value="run";
    state.value=null;
    await flush();
    cb.onSpeech(3); cb.onFinal(feedback, 3); await flush();
    expect(host.sendDive.mock.calls[1][0]).toBe(feedback);
    expect(host.sendDive.mock.calls[1][5]).toEqual({action:"inspect",referenceRun:"run"});
    cb.onSpeech(4); cb.onFinal(retry, 4); await flush();
    expect(host.sendDive.mock.calls[2][0]).toBe(retry);
    expect(host.sendDive.mock.calls[2][5]).toBe(false);
    expect(ask).toHaveBeenCalledOnce();
    expect(computer.pause).not.toHaveBeenCalled();
    expect(computer.stop).not.toHaveBeenCalled();
  });

  it("takes the next short name once, but does not pretend to have opened anything", async () => {
    const {host,dive} = await setup();
    await dive.typeTask("帮我打开一下。");
    await dive.typeTask(feedback);
    expect(host.sendDive).not.toHaveBeenCalled();
    expect(ask).not.toHaveBeenCalled();
    await dive.typeTask("那个示例浏览器");
    expect(host.sendDive.mock.calls.map(c=>c[0])).toEqual(["打开那个示例浏览器"]);
  });

  it.each(["取消任务", "取消", "算了", "不要打开", "退出 Dive", "现在几点了？", "解释这个应用", "我不想用这个浏览器", "这是什么软件", "我喜欢这个浏览器"])("does not attach an old verb after %s",async cancel=>{
    const {host,dive} = await setup();
    ask.mockResolvedValue({answer:"好。"});
    await dive.typeTask("你好");await flush();
    await dive.typeTask("帮我打开一下");
    await dive.typeTask(cancel);await flush();
    if (!dive.active.value) await dive.start(target);
    expect(host.sendDive).not.toHaveBeenCalled();
    await dive.typeTask("那个示例浏览器");
    expect(host.sendDive.mock.calls.some(c=>c[0].startsWith("打开"))).toBe(false);
  });
  it.each([
    { steps: [] },
    { steps: [{ kind: "observe" }, { kind: "act" }] },
    { steps: [{ kind: "act", status: "failed" }, { kind: "observe" }] },
    { steps: [{ kind: "pause" }, { kind: "observe" }] },
  ])("still checks read-only without an eligible reference for $steps", async ({ steps }) => {
    const { host, dive } = await setup(true, { ...target, displayID: "this-dive" });
    await dive.typeTask(name);
    host.stream.messages.value = [
      { role: "user", run_id: "run", dive_timing: { run_id: "run", steps, total_ms: 1 }, content: [{ type:"text", text: name }] },
    ];
    host.stream.run.value = { active: false, end_reason: "completed" };
    host.stream.endedRunId.value = "run";
    await dive.typeTask(feedback);
    expect(host.sendDive.mock.calls[1][5]).toBe(true);
    expect(ask).not.toHaveBeenCalled();
  });
  it("never opens a new control channel or promises execution during another task",async ()=>{
    const {host,dive,computer,state} = await setup();
    state.value="active";
    expect(await dive.typeTask(name)).toBe(false);
    expect(dive.notice.value).toBe("dive.editHint");
    expect(ask).not.toHaveBeenCalled();
    ask.mockResolvedValueOnce({answer:"当前画面里没有显示该页面。"});
    await dive.typeTask(feedback);await flush();
    expect(ask.mock.calls[0][3]?.desktopView?.("s1")).toBe("grant");
    expect(host.sendDive).not.toHaveBeenCalled();
    expect(computer.pause).not.toHaveBeenCalled();
  });
});

describe("continuous Studio Dive with the real routing and voice adapters", () => {
  const pc = { ...target, displayID: "dive-test" };
  async function activeDive() {
    const fixture = await setup(true, pc, "studio");
    const server = vi.fn((_url: string, _options: RequestInit) => Promise.resolve(Response.json({ intent: "chat", focus: "" })));
    vi.stubGlobal("fetch", server);
    ask.mockResolvedValue({ answer: "能听到，你说。" });
    function decide(intent: string, focus = "") {
      server.mockResolvedValueOnce(Response.json({ intent, focus }));
    }
    function payload(index: number) {
      const [url, init] = server.mock.calls[index];
      expect(url).toBe("/api/sessions/s1/side-question");
      expect(init.headers).not.toHaveProperty("X-Pogo-Computer");
      return JSON.parse(String(init.body));
    }
    function hold() {
      let release!: (r: Response) => void;
      server.mockImplementationOnce(() => new Promise<Response>(resolve => { release = resolve; }));
      return (intent: string) => release(Response.json({ intent, focus: "" }));
    }
    return { ...fixture, server, payload, decide, hold };
  }
  it("carries a verified reply through a conversation aside, polite close and a follow-up pronoun", async () => {
    const { host, dive, cb, decide, payload } = await activeDive();
    const app = "Sample Editor";
    const answer = "前台软件是 " + app;
    decide("inspect");
    await dive.typeTask("看一下桌面");
    expect(host.sendDive.mock.calls[0][5]).toBe(true);
    host.stream.messages.value = [{ role: "assistant", run_id: "run", content: [{ type: "text", text: answer }] }];
    host.stream.endedRunId.value = "run";
    await flush();

    decide("chat");
    await dive.typeTask("哎，能听到吗？");
    await flush();
    const desktop = { kind: "desktop", operation: "inspect", question: "看一下桌面", answer };
    expect(ask.mock.calls[0][3]?.diveContext).toEqual([desktop]);
    expect(ask.mock.calls[0][2]).toEqual([]);
    const history = [desktop, { kind: "chat", question: "哎，能听到吗？", answer: "能听到，你说。" }];
    const raw = "哎，能把st的那个软件给关了吗？";
    decide("act", app);
    cb.onSpeech(11);
    cb.onFinal(raw, 11);
    await vi.waitFor(() => expect(host.sendDive).toHaveBeenCalledTimes(2));
    expect(payload(2)).toEqual({ dive: true, resolve_dive: true, task_state: "idle", question: raw, dive_context: history });
    expect(host.sendDive.mock.calls[1][0]).toBe(raw);
    expect(host.sendDive.mock.calls[1][5]).toBe(false);
    expect(host.sendDive.mock.calls[1][6]).toEqual({ dive_focus: app, dive_context: history });

    decide("act", app);
    await dive.typeTask("把这个软件给关了。");
    expect(host.sendDive.mock.calls[2][0]).toBe("把这个软件给关了。");
    expect(host.sendDive.mock.calls[2][6]?.dive_focus).toBe(app);
    decide("inspect", app);
    await dive.typeTask("你关了吗？");
    expect(host.sendDive.mock.calls[3][5]).toBe(true);
    expect(ask).toHaveBeenCalledOnce();
  });

  it("carries the failed input and foreground across an aside without resubmitting either", async () => {
    const { host, computer, dive, state, decide, payload } = await activeDive();
    decide("inspect");
    await dive.typeTask("你再看一下，已经打开了。");
    host.stream.messages.value = [{ role:"assistant", run_id:"run", content:[{type:"text",text:"前台是 Example 工具的新页面。"}] }];
    host.stream.endedRunId.value = "run";
    await flush();
    host.sendDive.mockImplementationOnce(async (_, __, ___, accept) => { accept("failed"); return true; });
    decide("act", "Example");
    await dive.typeTask("然后打开示例站。");
    state.value = "active";
    computer.progress.value = { ...computer.progress.value, device: pc.device, last_action:"unknown" } as typeof computer.progress.value;
    state.value = null;
    host.stream.run.value = { active:false, end_reason:"computer_decision", error:"computer_decision/key_unavailable" };
    host.stream.endedRunId.value = "failed";
    await flush();
    decide("chat");
    await dive.typeTask("为什么？");
    await flush();
    expect(payload(2).dive_context).toEqual([
      { kind:"desktop", operation:"inspect", question:"你再看一下，已经打开了。", answer:"前台是 Example 工具的新页面。" },
      { kind:"desktop", operation:"act", receipt:"unknown", failed:true, question:"然后打开示例站。", answer:"runNotice.reason.computerKey" },
    ]);
    expect(host.sendDive).toHaveBeenCalledTimes(2);
    expect(computer.steer).not.toHaveBeenCalled();
    expect(computer.pause).not.toHaveBeenCalled();
    expect(dive.active.value).toBe(true);
  });

  it("keeps work active for ordinary questions; sends only an explicit amendment after the pause receipt", async () => {
    const { computer, dive, state, decide, host, payload } = await activeDive();
    decide("act");
    await dive.typeTask("找一下测试窗口");
    state.value = "active";
    decide("chat");
    await dive.typeTask("这样做有什么好处？");
    await flush();
    expect(computer.pause).not.toHaveBeenCalled();
    expect(computer.steer).not.toHaveBeenCalled();
    expect(computer.stop).not.toHaveBeenCalled();
    expect(ask.mock.calls[0][3]?.desktopView).toBeUndefined();
    expect(ask.mock.calls[0][3]?.diveContext?.[0].question).toBe("找一下测试窗口");
    decide("append");
    const more = dive.typeTask("顺带再读下标题");
    await vi.waitFor(() => expect(computer.pause).toHaveBeenCalledOnce());
    expect(computer.steer).not.toHaveBeenCalled();
    state.value = "paused";
    await more;
    expect(payload(2).task_state).toBe("active");
    expect(computer.steer).toHaveBeenCalledWith("顺带再读下标题", "append", expect.any(Object));
    expect(computer.resume).toHaveBeenCalledOnce();
    decide("replace");
    await dive.typeTask("我说的是旁边那个，不用读标题了");
    expect(payload(3).dive_context.at(-1)).toMatchObject({ kind: "edit", question: "顺带再读下标题" });
    expect(payload(3).task_state).toBe("paused");
    expect(computer.steer).toHaveBeenLastCalledWith("我说的是旁边那个，不用读标题了", "replace", expect.any(Object));
    expect(computer.resume).toHaveBeenCalledOnce();
    expect(host.sendDive).toHaveBeenCalledOnce();
  });

  it("uses the running grant for a visual follow-up without pausing or editing it", async () => {
    const { dive, state, decide, host, computer } = await activeDive();
    state.value = "active";
    decide("inspect");
    await dive.typeTask("那一栏现在显示什么？");
    await flush();
    expect(ask.mock.calls[0][3]?.desktopView).toBeTypeOf("function");
    expect(computer.pause).not.toHaveBeenCalled();
    expect(computer.steer).not.toHaveBeenCalled();
    expect(host.sendDive).not.toHaveBeenCalled();
  });

  it.each(["replace", "append", "chat", "inspect"])("handles %s crossing the final heartbeat", async role => {
    const { dive, state, hold, computer, host } = await activeDive();
    state.value = "active";
    const finish = hold();
    const deciding = dive.typeTask("就刚才说的那个");
    state.value = null;
    finish(role);
    await deciding;
    await flush();
    expect(computer.pause).not.toHaveBeenCalled();
    expect(computer.steer).not.toHaveBeenCalled();
    expect(ask).toHaveBeenCalledTimes(role === "chat" ? 1 : 0);
    expect(host.sendDive).toHaveBeenCalledTimes(role === "inspect" ? 1 : 0);
    if (role === "inspect") expect(host.sendDive.mock.calls[0][5]).toBe(true);
  });

  it("waits for the read-only result to settle and submits a new action with fresh context", async () => {
    const { host, computer, dive, state, server, decide, payload } = await activeDive();
    decide("inspect");
    await dive.typeTask("看眼屏幕");
    state.value = "active";
    computer.inspecting.mockReturnValue(true);
    decide("act", "Editor");
    const follow = dive.typeTask("顺手关一下这个程序吧");
    expect(server).toHaveBeenCalledOnce();
    host.stream.messages.value = [{ role: "assistant", run_id: "run", content: [{ type: "text", text: "Editor" }] }];
    host.stream.endedRunId.value = "run";
    computer.inspecting.mockReturnValue(false);
    state.value = null;
    await follow;
    expect(payload(1)).toMatchObject({ task_state: "idle", dive_context: [{ answer: "Editor" }] });
    expect(host.sendDive.mock.calls[1][5]).toBe(false);
    expect(computer.steer).not.toHaveBeenCalled();
    expect(computer.pause).not.toHaveBeenCalled();
  });

  it("keeps the interrupted words as context without sending the stale instruction", async () => {
    const { dive, hold, host, decide, payload } = await activeDive();
    const finish = hold();
    const first = dive.typeTask("看一下 Sample Editor");
    decide("act", "Sample Editor");
    await dive.typeTask("对，就是把那个应用最小化");
    finish("act");
    await first;
    expect(payload(1).dive_context).toEqual([{ kind: "local", question: "看一下 Sample Editor", answer: "" }]);
    expect(host.sendDive).toHaveBeenCalledOnce();
    expect(host.sendDive.mock.calls[0][0]).toBe("对，就是把那个应用最小化");
    expect(host.sendDive.mock.calls[0][6]?.dive_focus).toBe("Sample Editor");
  });

  it.each(["speech", "exit", "new session", "new task"])("rejects a stale act decision after %s", async how => {
    const { dive, cb, state, hold, host, server } = await activeDive();
    const finish = hold();
    const deciding = dive.typeTask("把这个软件给关了");
    if (how === "speech") cb.onSpeech(5);
    if (how === "exit") await dive.typeTask("退出 Dive");
    if (how === "new session") host.current.value = "s2";
    if (how === "new task") state.value = "active";
    finish("act");
    await deciding;
    expect(server).toHaveBeenCalledOnce();
    expect(host.sendDive).not.toHaveBeenCalled();
    expect(ask).not.toHaveBeenCalled();
  });

  it("keeps a pending open through a clarification and clears all memory on exit", async () => {
    const { dive, host, decide, payload, server } = await activeDive();
    await dive.typeTask("帮我打开一下。");
    expect(server).not.toHaveBeenCalled();
    expect(host.sendDive).not.toHaveBeenCalled();
    decide("act");
    await dive.typeTask("那个阅读应用");
    expect(payload(0).dive_context).toEqual([{ kind: "local", question: "帮我打开一下。", answer: "dive.openTarget" }]);
    expect(host.sendDive).toHaveBeenCalledOnce();
    dive.exit();
    await dive.start(pc);
    decide("clarify");
    await dive.typeTask("刚才的那个");
    expect(payload(1).dive_context).toEqual([]);
    expect(host.sendDive).toHaveBeenCalledOnce();
  });

  it.each(["clarify", "malformed", "unavailable", "wrong-state"])("does not issue input on %s", async mode => {
    const { dive, server, decide, computer, host } = await activeDive();
    if (mode === "unavailable") server.mockResolvedValueOnce(new Response("", { status: 504 }));
    else decide(mode === "wrong-state" ? "replace" : mode);
    await dive.typeTask("请关闭测试窗口");
    expect(host.sendDive).not.toHaveBeenCalled();
    expect(computer.steer).not.toHaveBeenCalled();
    expect(computer.pause).not.toHaveBeenCalled();
  });
});
