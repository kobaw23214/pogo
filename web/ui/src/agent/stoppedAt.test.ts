import { describe, expect, it } from "vitest";
import { stoppedAtStep } from "./stoppedAt";
import type { TimelineCall, TurnItem } from "./timeline";

const call = (id: string, extra: Partial<TimelineCall> = {}): TimelineCall => ({ callId: id, name: "read", args: {}, result: { call_id: id, text: "ok" }, running: false, orphaned: false, ...extra });
const turn = (calls: TimelineCall[]): TurnItem => ({ kind: "turn", id: "m" + calls.length, index: 1, thinking: "", text: "", calls, streaming: false });

describe("the step a stopped run was on", () => {
  it("has no number when the run never took a step", () => {
    expect(stoppedAtStep({ turns: [turn([])] })).toBeUndefined();
    expect(stoppedAtStep({ turns: [] })).toBeUndefined();
  });

  it("is the one after the steps that finished: the answer it had started writing", () => {
    expect(stoppedAtStep({ turns: [turn([call("a"), call("b")]), turn([call("c")])] })).toBe(4);
  });

  it("is the call that was in flight", () => {
    expect(stoppedAtStep({ turns: [turn([call("a"), call("b", { result: undefined, orphaned: true })])] })).toBe(2);
    expect(stoppedAtStep({ turns: [turn([call("a", { result: undefined, running: true })])] })).toBe(1);
  });
});
