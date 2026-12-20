import { describe, expect, it } from "vitest";
import { emptyLive, type AgentEvent } from "@/api/types";
import { useAgentStream } from "./useAgentStream";

const snapshot = (run: Record<string, unknown> = { active: false }): AgentEvent => ({
  type: "snapshot", seq: 1, ts: 1,
  snapshot: { seq: 1, messages: [], results: {}, live: emptyLive(), run: run as never, policy: { mode: "standard" }, usage: { input: 0, output: 0 }, context_tokens: 0 },
});

// core-finish 9ea4ad7b, the page half: a run stopped at a provider's limit,
// the conversation's "到点继续", and the backup model, as the stream keeps them.
describe("a provider's limit, in the stream", () => {
  it("keeps the limit from run_end, follows the plan, and clears both when a run starts", () => {
    const stream = useAgentStream();
    stream.apply(snapshot());
    stream.apply({ type: "run_start", seq: 2, ts: 2, run_id: "r1" });
    stream.apply({ type: "run_end", seq: 3, ts: 3, end_reason: "transport_error", http_status: 429, limit: { kind: "usage", resume_at: 9_000 } });
    expect(stream.run.value.limit).toEqual({ kind: "usage", resume_at: 9_000 });
    stream.apply({ type: "resume_changed", seq: 4, ts: 4, resume: { at: 9_000, kind: "usage" }, resume_reason: "scheduled" });
    expect(stream.run.value.resume).toEqual({ at: 9_000, kind: "usage" });
    expect(stream.resumeFailure.value).toBeNull();
    // Cancelled: no plan, nothing failed.
    stream.apply({ type: "resume_changed", seq: 5, ts: 5, resume_reason: "cancelled" });
    expect(stream.run.value.resume).toBeUndefined();
    // Due and could not start: why.
    stream.apply({ type: "resume_changed", seq: 6, ts: 6, resume: { at: 9_000, kind: "usage" }, resume_reason: "scheduled" });
    stream.apply({ type: "resume_changed", seq: 7, ts: 7, resume_reason: "failed", error: "the conversation is busy" });
    expect(stream.run.value.resume).toBeUndefined();
    expect(stream.resumeFailure.value).toBe("the conversation is busy");
    // A run starting takes the limit, the plan and the failure away.
    stream.apply({ type: "run_start", seq: 8, ts: 8, run_id: "r2" });
    expect(stream.run.value.limit).toBeUndefined();
    expect(stream.resumeFailure.value).toBeNull();
    stream.disconnect();
  });

  it("keeps the backup model for the run that goes on with it, and drops it when that run ends", () => {
    const stream = useAgentStream();
    stream.apply(snapshot());
    stream.apply({ type: "run_start", seq: 2, ts: 2, run_id: "r1" });
    stream.apply({ type: "run_end", seq: 3, ts: 3, end_reason: "transport_error", limit: { kind: "usage", fallback: "demo-fast" } });
    expect(stream.fallback.value).toEqual({ model: "demo-fast", kind: "usage" });
    stream.apply({ type: "run_start", seq: 4, ts: 4, run_id: "r2", model: "demo-fast" });
    expect(stream.fallback.value).toEqual({ model: "demo-fast", kind: "usage" });
    stream.apply({ type: "run_end", seq: 5, ts: 5, end_reason: "completed" });
    expect(stream.fallback.value).toBeNull();
    stream.disconnect();
  });

  it("takes the plan from a snapshot, as after a reload", () => {
    const stream = useAgentStream();
    stream.apply(snapshot({ active: false, end_reason: "transport_error", limit: { kind: "usage", resume_at: 9_000 }, resume: { at: 9_000, kind: "usage" } }));
    expect(stream.run.value.resume).toEqual({ at: 9_000, kind: "usage" });
    expect(stream.fallback.value).toBeNull();
    stream.disconnect();
  });
});
