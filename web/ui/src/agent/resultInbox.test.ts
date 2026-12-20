import { describe, expect, it } from "vitest";
import type { BackgroundTaskRun, TaskInbox } from "@/api/taskCenterApi";
import { isUnread, runFound, withOpened } from "./resultInbox";

const run = (over: Partial<BackgroundTaskRun>): BackgroundTaskRun => ({
  id: "r", task_id: "schedule:j", source: "schedule", source_id: "j", title: "t", agent_id: "a", trigger: "time", status: "completed",
  revision: 1, attempt: 1, cancel_requested: false, created_at: 1500, finished_at: 2000, can_cancel: false, can_retry: false, waiting_human: false, ...over,
});

describe("the results not looked at yet", () => {
  const inbox: TaskInbox = { created: 1000, seen: { b: 3000 }, opened: ["opened"] };

  it("follow the server's rule", () => {
    expect(isUnread(run({}), inbox)).toBe(true);
    expect(isUnread(run({ finished_at: 900, created_at: 800 }), inbox)).toBe(false);
    expect(isUnread(run({ status: "running", finished_at: undefined }), inbox)).toBe(false);
    expect(isUnread(run({ status: "interrupted", finished_at: undefined, created_at: 2500 }), inbox)).toBe(true);
    expect(isUnread(run({ agent_id: "b" }), inbox)).toBe(false);
    expect(isUnread(run({ agent_id: "b", finished_at: 4000 }), inbox)).toBe(true);
    expect(isUnread(run({ id: "opened" }), inbox)).toBe(false);
    expect(isUnread(run({}), null)).toBe(false);
  });

  it("are no longer news once opened", () => {
    const next = withOpened(inbox, "r");
    expect(isUnread(run({}), next)).toBe(false);
    expect(withOpened(next, "r")).toBe(next);
  });

  it("say a watch's finished run found something, and a schedule's not", () => {
    expect(runFound(run({ source: "sentinel" }))).toBe(true);
    expect(runFound(run({ source: "sentinel", status: "failed" }))).toBe(false);
    expect(runFound(run({}))).toBe(false);
  });
});
