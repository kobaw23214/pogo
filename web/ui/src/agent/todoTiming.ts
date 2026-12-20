import type { TaskTodoPlan, TimelineItem } from "./timeline";

// The two moments the task bar counts from (ui-details 03): "took 16 s" from
// the plan's question, "in progress · 8 s" from the write that started the
// step. Both are read off the same transcript the plan itself comes from, so
// a reload shows the same numbers. Vue-free and tested.

export interface TodoTiming {
  /** When the plan's question was sent (epoch ms). */
  startedAt?: number;
  /**
   * When the list was last written: the settle time of the turn holding that
   * write. Absent while that turn is still in flight.
   */
  writtenAt?: number;
}

export function todoTiming(items: readonly TimelineItem[], plan: TaskTodoPlan | undefined): TodoTiming {
  if (!plan) return {};
  const timing: TodoTiming = {};
  for (const item of items) {
    if (item.kind === "user" && item.id === plan.userId) timing.startedAt = item.ts;
    else if (item.kind === "turn" && item.calls.some((call) => call.callId === plan.callId)) timing.writtenAt = item.ts;
  }
  return timing;
}
