import { describe, expect, it } from "vitest";
import { emptyLive, type AgentEvent, type Message } from "@/api/types";
import { buildTimeline, type UserItem } from "./timeline";
import { useAgentStream } from "./useAgentStream";

const said = (id: string, text: string, extra: Partial<Message> = {}): Message =>
  ({ id, role: "user", content: [{ type: "text", text }], ...extra });
const answer = (id: string): Message => ({ id, role: "assistant", content: [{ type: "text", text: "done" }] });
function snapshot(messages: Message[]): AgentEvent {
  return {
    type: "snapshot", seq: 1, ts: 1,
    snapshot: {
      seq: 1, messages, results: {}, live: emptyLive(), run: { active: false },
      policy: { mode: "standard" }, usage: { input: 0, output: 0 }, context_tokens: 0,
    },
  };
}
const marks = (messages: Message[]) => messages.filter(m => m.role === "user")
  .map(m => (m.restorable ? "R" : m.undone ? "U" : ".")).join("");

// Walkthrough 19: a turn's changes taken back stay so, and only the latest can
// be put back, until a turn starts.
describe("a turn's changes taken back, in the stream", () => {
  it("projects the live and saved review count, including zero, without inferring it from tool calls", () => {
    const stream = useAgentStream();
    stream.apply(snapshot([said("u1", "first", { turn_change_count: 1 }), answer("a1"), said("u2", "second")]));
    const counts = () => buildTimeline(stream.messages.value, {}, emptyLive()).filter((m): m is UserItem => m.kind === "user").map(m => m.turnChangeCount);
    expect(counts()).toEqual([1, undefined]);
    stream.apply({ type: "turn_changes", seq: 2, ts: 2, message_id: "u2", turn_change_count: 0 });
    expect(counts()).toEqual([1, 0]);
    stream.disconnect();
  });

  it("keeps a zero-length partial record distinct across a reload and a count-preserving update", () => {
    const stream = useAgentStream();
    stream.apply(snapshot([said("u1", "first", { turn_change_count: 0, turn_change_partial: true })]));
    const partial = () => (buildTimeline(stream.messages.value, {}, emptyLive())[0] as UserItem).turnChangePartial;
    expect(partial()).toBe(true);
    stream.apply({ type: "turn_changes", seq: 2, ts: 2, message_id: "u1", turn_change_count: 0 });
    expect(partial()).toBeUndefined();
    stream.apply({ type: "turn_changes", seq: 3, ts: 3, message_id: "u1", turn_change_count: 0, turn_change_partial: true });
    expect(partial()).toBe(true);
    stream.disconnect();
  });

  it("reads the record from a snapshot, as after a reload", () => {
    const stream = useAgentStream();
    stream.apply(snapshot([said("u1", "one", { undone: true }), answer("m2"), said("u3", "two", { undone: true, restorable: true }), answer("m4")]));
    expect(marks(stream.messages.value)).toBe("UR");
    const users = buildTimeline(stream.messages.value, {}, emptyLive()).filter((item): item is UserItem => item.kind === "user");
    expect(users.map(u => [u.id, !!u.undone, !!u.restorable])).toEqual([["u1", true, false], ["u3", true, true]]);
    stream.disconnect();
  });

  it("follows turn_files and forgets what can be put back when a run starts", () => {
    const stream = useAgentStream();
    stream.apply(snapshot([said("u1", "one"), answer("m2"), said("u3", "two"), answer("m4")]));
    stream.apply({ type: "turn_files", seq: 2, ts: 2, message_id: "u3", undone: true, restorable: true });
    expect(marks(stream.messages.value)).toBe(".R");
    // Another undo: only the latest can be put back.
    stream.apply({ type: "turn_files", seq: 3, ts: 3, message_id: "u1", undone: true, restorable: true });
    expect(marks(stream.messages.value)).toBe("RU");
    // Put back.
    stream.apply({ type: "turn_files", seq: 4, ts: 4, message_id: "u1" });
    expect(marks(stream.messages.value)).toBe(".U");
    stream.apply({ type: "turn_files", seq: 5, ts: 5, message_id: "u1", undone: true, restorable: true });
    stream.apply({ type: "run_start", seq: 6, ts: 6, run_id: "r2" });
    expect(marks(stream.messages.value)).toBe("UU");
    stream.disconnect();
  });
});
