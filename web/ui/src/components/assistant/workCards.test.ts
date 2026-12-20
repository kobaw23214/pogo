import { afterEach, describe, expect, it } from "vitest";
import type { AssistantWorkItem, AssistantWorkflowAction } from "@/api/platform";
import { noticeOnCard, resetCards, showCards, workflowActionsOfCard } from "./workCards";

// A session's run ended: the host's notice to the assistant (web/assistant.go).
const workNotice = (id: string, status = "done") =>
  `<task-notification>\nWork item: ${id}\nTitle: "评估工作区"\nStatus: ${status}\nSummary: "结构清晰"\n</task-notification>`;

afterEach(() => resetCards());

describe("a session's completion notice in the assistant's conversation", () => {
  it("is left out once the work's card is on screen, whatever the run's end", () => {
    expect(noticeOnCard("ag_a", workNotice("w1"))).toBe(false);
    showCards("ag_a", "ex-1", [{ workId: "w1", start: 1_000 }]);
    expect(noticeOnCard("ag_a", workNotice("w1"))).toBe(true);
    expect(noticeOnCard("ag_a", workNotice("w1", "needs_user"))).toBe(true);
    expect(noticeOnCard("ag_a", workNotice("w1", "blocked"))).toBe(true);
  });

  it("still shows a notice about work without a card here, another Agent's, or not about work", () => {
    showCards("ag_a", "ex-1", [{ workId: "w1", start: 1_000 }]);
    expect(noticeOnCard("ag_a", workNotice("w2"))).toBe(false);
    expect(noticeOnCard("ag_b", workNotice("w1"))).toBe(false);
    expect(noticeOnCard("ag_a", "<task-notification>\nTask: t1 — 写报告\nStatus: completed\n</task-notification>")).toBe(false);
    // Two notices in one message: shown unless every one is on a card.
    expect(noticeOnCard("ag_a", workNotice("w1") + "\n" + workNotice("w2"))).toBe(false);
    showCards("ag_a", "ex-2", [{ workId: "w2", start: 2_000 }]);
    expect(noticeOnCard("ag_a", workNotice("w1") + "\n" + workNotice("w2"))).toBe(true);
  });
});


it("ties each workflow action to the handoff containing its worker turn, including concurrent workflows", () => {
  const action = (turn: string, kind: AssistantWorkflowAction["kind"]): AssistantWorkflowAction => ({
    kind, turn_id: turn, name: turn, workflow_id: "flow", run_id: turn + "-trial", step_id: kind === "confirm_step" ? "review" : undefined,
  });
  const earlier = action("r1", "confirm_step"), earlierTrial = action("r2", "review_trial"), later = action("r3", "review_trial");
  const current = action("r4", "confirm_step");
  const reports = [1100, 1600, 2200].map((at, i) => ({ status: "done" as const, summary: "", run_id: "r" + (i + 1), at: new Date(at).toISOString() }));
  const item: AssistantWorkItem = { id: "w1", title: "", state: "running", worker_session_id: "worker", pending_gates: 0,
    reports, created_at: "", updated_at: "", workflow_actions: [earlier, earlierTrial, later, current, action("stale", "review_trial")] };
  expect(workflowActionsOfCard(item, 1000, 2000)).toEqual([earlier, earlierTrial]);
  expect(workflowActionsOfCard(item, 2000, null)).toEqual([later, current]);
});
