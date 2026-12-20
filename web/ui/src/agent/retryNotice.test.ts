import { describe, expect, it } from "vitest";
import type { AgentEvent } from "@/api/types";
import { retryNoticeOf } from "./useAgentStream";

const frame = (extra: Partial<AgentEvent>): AgentEvent => ({ seq: 1, type: "retry", ts: 1000, ...extra }) as AgentEvent;

describe("a retry frame as the retry line reads it", () => {
  it("carries the wait: which attempt, how long, why, and whether the provider asked for it", () => {
    expect(retryNoticeOf(frame({ retry_kind: "status", http_status: 429, attempt: 1, max: 7, delay_ms: 30000, server_delay: true, reason: "429 slow down" }))).toEqual({
      attempt: 1, max: 7, delayMs: 30000, reason: "429 slow down", kind: "status", status: 429, serverDelay: true, at: 1000,
    });
  });

  it("says when someone ended the wait early (立即重试): the same wait, no delay, skipped by the user", () => {
    const notice = retryNoticeOf(frame({ retry_kind: "status", http_status: 429, attempt: 1, max: 7, server_delay: true, skipped_by: "user", reason: "429 slow down" }));
    expect(notice.skippedBy).toBe("user");
    expect(notice.delayMs).toBe(0);
    expect(notice).toMatchObject({ attempt: 1, max: 7, serverDelay: true, status: 429 });
    // Only the one value the server sends counts; anything else is an ordinary wait.
    expect(retryNoticeOf(frame({ delay_ms: 4000, skipped_by: "someone" })).skippedBy).toBeUndefined();
    expect("skippedBy" in retryNoticeOf(frame({ delay_ms: 4000 }))).toBe(false);
  });
});
