import { readFileSync } from "node:fs";
import { afterEach, describe, expect, it } from "vitest";
import { emptyLive, type AgentEvent, type Message } from "@/api/types";
import { buildConversationExchanges } from "./exchanges";
import { buildTimeline } from "./timeline";
import { useAgentStream } from "./useAgentStream";

/**
 * A run opens with two events: run_start, then the user_message it answers
 * (web/runner.go publishes them one after the other). The page reads them one
 * network read at a time, and draws between reads. When the two came apart,
 * the page had a run going and no new question yet, took the answer before for
 * the work in progress, and unmounted what stood under it: a card of changes
 * someone had opened, written comments on and just sent them from was folded
 * shut when it came back (the end-to-end case changes-review, about one run in
 * six). `working` is busy from the message on, and is what the page divides
 * the conversation by.
 */
const said = (id: string, text: string, extra: Partial<Message> = {}): Message =>
  ({ id, role: "user", content: [{ type: "text", text }], ...extra });
const answered = (id: string, text: string): Message => ({ id, role: "assistant", content: [{ type: "text", text }] });
function snapshot(messages: Message[], run: { active: boolean; run_id?: string } = { active: false }): AgentEvent {
  return {
    type: "snapshot", seq: 1, ts: 1,
    snapshot: {
      seq: 1, messages, results: {}, live: { ...emptyLive(), active: run.active, run_id: run.run_id }, run,
      policy: { mode: "standard" }, usage: { input: 0, output: 0 }, context_tokens: 0,
    },
  };
}

describe("a run that is only opening", () => {
  const streams: ReturnType<typeof useAgentStream>[] = [];
  afterEach(() => { for (const stream of streams.splice(0)) stream.disconnect(); });
  function open(messages: Message[], run?: { active: boolean; run_id?: string }) {
    const stream = useAgentStream({ attachments: false });
    streams.push(stream);
    stream.apply(snapshot(messages, run));
    return stream;
  }
  /** The conversation as the page divides it (agent/page/usePageState.ts). */
  const exchanges = (stream: ReturnType<typeof useAgentStream>) => buildConversationExchanges(
    buildTimeline([...stream.messages.value, ...stream.pendingUser.value], stream.results.value, stream.live.value, stream.bgTasks.value, stream.answerReview.value, stream.shellTasks.value),
    stream.compactions.value, stream.working.value);
  const shape = (stream: ReturnType<typeof useAgentStream>) => exchanges(stream).map((exchange) => `${exchange.id}:${exchange.finished ? "finished" : "running"}`);
  const first = [said("u1", "改一下 README", { run_id: "r1", turn_change_count: 2 }), answered("a1", "改好了")];

  it("is busy from run_start, and working from the message the run answers", () => {
    const stream = open(first);
    expect([stream.busy.value, stream.working.value]).toEqual([false, false]);
    stream.apply({ type: "run_start", seq: 2, ts: 2, run_id: "r2" });
    expect([stream.busy.value, stream.working.value]).toEqual([true, false]);
    stream.apply({ type: "user_message", seq: 3, ts: 3, message_id: "u2", text: "请按这两条评论修改", run_id: "r2", inbox_id: "i1" });
    expect([stream.busy.value, stream.working.value]).toEqual([true, true]);
    stream.apply({ type: "run_end", seq: 4, ts: 4 });
    expect([stream.busy.value, stream.working.value]).toEqual([false, false]);
  });

  it("leaves the exchange before it finished until its own question is there", () => {
    const stream = open(first);
    expect(shape(stream)).toEqual(["u1:finished"]);
    // The run has started and its question has not arrived: nothing on the page is being worked on yet.
    stream.apply({ type: "run_start", seq: 2, ts: 2, run_id: "r2" });
    expect(shape(stream)).toEqual(["u1:finished"]);
    stream.apply({ type: "user_message", seq: 3, ts: 3, message_id: "u2", text: "请按这两条评论修改", run_id: "r2", inbox_id: "i1" });
    expect(shape(stream)).toEqual(["u1:finished", "u2:running"]);
    stream.apply({ type: "run_end", seq: 4, ts: 4 });
    expect(shape(stream)).toEqual(["u1:finished", "u2:finished"]);
  });

  it("is working at once when the message rides in the exchange it follows", () => {
    // A follow-up sent into a run stays in that run's exchange: the run was working before and still is.
    const stream = open([said("u1", "慢慢做", { run_id: "r1" })], { active: true, run_id: "r1" });
    expect(shape(stream)).toEqual(["u1:running"]);
    stream.apply({ type: "user_message", seq: 2, ts: 2, message_id: "u2", text: "顺便把测试也跑了", run_id: "r1", steering: true });
    expect(shape(stream)).toEqual(["u1:running"]);
  });

  it("takes a conversation opened in the middle of a run as working", () => {
    const stream = open([...first, said("u2", "再改一处", { run_id: "r2" })], { active: true, run_id: "r2" });
    expect([stream.busy.value, stream.working.value]).toEqual([true, true]);
    expect(shape(stream)).toEqual(["u1:finished", "u2:running"]);
  });

  it("does not stay opening: a turn that starts, a run that ends and a fresh snapshot each settle it", () => {
    const started = open(first);
    started.apply({ type: "run_start", seq: 2, ts: 2, run_id: "r2" });
    started.apply({ type: "turn_start", seq: 3, ts: 3, turn: 1, message_id: "a2" });
    expect(started.working.value).toBe(true);

    const ended = open(first);
    ended.apply({ type: "run_start", seq: 2, ts: 2, run_id: "r2" });
    ended.apply({ type: "run_end", seq: 3, ts: 3 });
    expect([ended.busy.value, ended.working.value]).toEqual([false, false]);
    // The next run opens as any other does.
    ended.apply({ type: "run_start", seq: 4, ts: 4, run_id: "r3" });
    expect([ended.busy.value, ended.working.value]).toEqual([true, false]);

    const reloaded = open(first);
    reloaded.apply({ type: "run_start", seq: 2, ts: 2, run_id: "r2" });
    reloaded.apply({ ...snapshot([...first, said("u2", "再改一处", { run_id: "r2" })], { active: true, run_id: "r2" }), seq: 3 });
    expect(reloaded.working.value).toBe(true);
  });

  it("is what the page divides the conversation by, and names its live exchange by", () => {
    const page = readFileSync(new URL("./page/usePageState.ts", import.meta.url), "utf8");
    expect(page).toContain("buildConversationExchanges(timeline.value, stream.compactions.value, working.value)");
    expect(page).toMatch(/const liveExchangeId = computed\(\(\) =>\s*working\.value \? /);
    expect(page).not.toMatch(/buildConversationExchanges\([^)]*busy\.value\)/);
  });
});
