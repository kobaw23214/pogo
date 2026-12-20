import { afterEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick } from "vue";
import { useAgentStream } from "@/agent/useAgentStream";
import type { AgentEvent } from "@/api/types";
import { useDiveDialogue } from "./dialogue";

const close: (() => void)[] = [];
afterEach(() => {
  close.splice(0).forEach(stop => stop());
  vi.useRealTimers();
});

function mount() {
  vi.useFakeTimers();
  const scope = effectScope();
  const stream = useAgentStream({ attachments: false });
  const log = scope.run(() => useDiveDialogue(stream, undefined, undefined, run => run.end_reason === "computer_decision" ? "Cannot send this step" : ""))!;
  close.push(() => { scope.stop(); stream.disconnect(); });
  function emit(event: Partial<AgentEvent> & Pick<AgentEvent, "type">) {
    stream.apply({ seq: 0, ts: Date.now(), ...event });
  }
  function start(run_id: string) {
    emit({ type: "run_start", run_id });
    emit({ type: "turn_start", run_id, message_id: "reply-" + run_id });
  }
  return { log, start, emit, texts: () => log.lines.value.map(row => row.text) };
}

describe("Dive conversation", () => {
  it("replaces interim words and tokens in place, then keeps both sides after the run ends", async () => {
    const { log, start, emit, texts } = mount();
    log.preview("搜");
    const key = log.lines.value[0].id;
    log.preview("搜索电影");
    expect(texts()).toEqual(["搜索电影"]);
    const prompt = log.say("搜索电影解说。");
    expect(prompt).toBe(key);
    log.accept(prompt, "r1");
    start("r1");
    emit({ type: "thinking", text: "reasoning" });
    emit({ type: "token", text: "已经找到" });
    await vi.advanceTimersByTimeAsync(200);
    expect(texts()).toEqual(["搜索电影解说。", "已经找到"]);
    const reply = log.lines.value[1].id;
    emit({ type: "token", text: "第一条" });
    await vi.advanceTimersByTimeAsync(200);
    expect(texts()).toEqual(["搜索电影解说。", "已经找到第一条"]);
    emit({ type: "message", run_id: "r1", content: [
      { type: "thinking", text: "private" }, { type: "text", text: "第一条视频正在播放。" },
    ] });
    emit({ type: "run_end", run_id: "r1" });
    await nextTick();
    expect(log.lines.value[1]).toMatchObject({ id: reply, role: "assistant", partial: false });
    expect(texts()).toEqual(["搜索电影解说。", "第一条视频正在播放。"]);
    log.preview("下一步");
    log.preview("");
    expect(texts()).toEqual(["搜索电影解说。", "第一条视频正在播放。"]);
  });

  it("never picks up another run's reply, a tool, instructions, or raw thought text", async () => {
    const { log, start, emit, texts } = mount();
    start("other");
    emit({ type: "message", run_id: "other", text: "old session" });
    emit({ type: "run_end", run_id: "other" });
    log.accept(log.say("打开窗口"), "new");
    start("new");
    emit({ type: "thinking", text: "sensitive" });
    emit({ type: "token", text: "working" });
    emit({ type: "tool_args", call_id: "cu_t", name: "computer", text: "secret" });
    await vi.advanceTimersByTimeAsync(300);
    expect(texts()).toEqual(["打开窗口"]);
    emit({ type: "message", run_id: "new", content: [
      { type: "text", text: "tool preamble" }, { type: "tool_use", id: "cu_t", name: "computer" },
    ] });
    emit({ type: "message", run_id: "new", content: [{ type: "tool_result", tool_use_id: "cu_t", text: "result" }] });
    emit({ type: "message", run_id: "other", text: "another task" });
    await nextTick();
    expect(texts()).toEqual(["打开窗口"]);
    log.say("改成切换窗口");
    emit({ type: "message", run_id: "new", text: "已经切换。" });
    await nextTick();
    expect(texts()).toEqual(["打开窗口", "改成切换窗口", "已经切换。"]);
  });

  it("keeps the correct run ID on stream end, including late HTTP acceptance", async () => {
    const { log, start, emit, texts } = mount();
    const prompt = log.say("Open");
    start("run-a");
    emit({ type: "run_end", run_id: "run-a", end_reason: "computer_decision", error: "computer_decision/key_unavailable" });
    await nextTick();
    expect(texts()).toEqual(["Open"]);
    log.accept(prompt, "run-a");
    emit({ type: "run_end", run_id: "run-a", end_reason: "computer_decision" });
    await nextTick();
    expect(texts()).toEqual(["Open", "Cannot send this step"]);
    expect(log.lines.value[1].failed).toBe(true);
  });

  it("retains earlier dialogue beyond the old 48-line display limit until exit", () => {
    const { log, texts } = mount();
    for (let i = 0; i < 75; i++) log.say("turn " + i);
    expect(texts()).toHaveLength(75);
    expect(texts()[0]).toBe("turn 0");
    log.clear();
    expect(texts()).toEqual([]);
  });

  it("accepts a response delivered ahead of the HTTP receipt, retains multiple turns and drops late replies on exit", async () => {
    const { log, emit, texts } = mount();
    const prompt = log.say("first");
    emit({ type: "message", run_id: "one", text: "done" });
    await nextTick();
    log.accept(prompt, "one");
    expect(texts()).toEqual(["first", "done"]);
    log.accept(log.say("second"), "two");
    emit({ type: "message", run_id: "two", text: "again" });
    await nextTick();
    expect(texts()).toEqual(["first", "done", "second", "again"]);
    const stale = log.say("cancelled");
    log.clear();
    log.say("next session");
    log.accept(stale, "late");
    emit({ type: "message", run_id: "late", text: "ignore me" });
    await nextTick();
    expect(texts()).toEqual(["next session"]);
  });
});
