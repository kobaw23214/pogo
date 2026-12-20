import { describe, expect, it } from "vitest";
import type { TaskTodoPlan, TimelineItem } from "./timeline";
import { todoTiming } from "./todoTiming";

const user = (id: string, ts?: number) => ({ kind: "user", id, ts }) as unknown as TimelineItem;
const turn = (callIds: string[], ts?: number) => ({ kind: "turn", id: `t-${callIds.join("-")}`, ts, calls: callIds.map((callId) => ({ callId })) }) as unknown as TimelineItem;
const plan = (userId: string, callId: string): TaskTodoPlan => ({ userId, callId, todos: [] });

describe("todoTiming", () => {
  it("reads the question's send time and the settle time of the turn that wrote the list", () => {
    const items = [user("u1", 1000), turn(["c1"], 2000), turn(["c2", "c3"], 5000), turn(["c4"], 9000)];
    expect(todoTiming(items, plan("u1", "c3"))).toEqual({ startedAt: 1000, writtenAt: 5000 });
  });

  it("has no write time while the turn that wrote the list is in flight", () => {
    const items = [user("u1", 1000), turn(["c1"], 2000), turn(["c2"])];
    expect(todoTiming(items, plan("u1", "c2"))).toEqual({ startedAt: 1000, writtenAt: undefined });
  });

  it("counts from the plan's own question, not an earlier one", () => {
    const items = [user("u1", 1000), turn(["c1"], 2000), user("u2", 7000), turn(["c2"], 8000)];
    expect(todoTiming(items, plan("u2", "c2"))).toEqual({ startedAt: 7000, writtenAt: 8000 });
  });

  it("is empty without a plan, and without the times an old transcript lacks", () => {
    expect(todoTiming([user("u1", 1000)], undefined)).toEqual({});
    expect(todoTiming([user("u1"), turn(["c1"])], plan("u1", "c1"))).toEqual({ startedAt: undefined, writtenAt: undefined });
  });
});
