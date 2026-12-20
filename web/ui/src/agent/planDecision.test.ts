import { describe, expect, it } from "vitest";
import type { PendingUserInput } from "@/api/types";
import { approveAnswer, defaultPlanLevel, isPlanRequest, planDecision, planLevelsOffered, planLine, planPutAside, reviseAnswer } from "./planDecision";

const option = (label: string) => ({ label, description: "" });
const request = (options = 3, plan = true): PendingUserInput => ({
  request_id: "r1", call_id: "c1", revision: 1, deadline: 0,
  questions: [{ id: "plan_decision", header: "计划", question: "同意这份计划吗？", multi_select: false, options: Array.from({ length: options }, (_, i) => option(`o${i}`)) }],
  ...(plan ? { plan: { title: "补测试入口", plan: "## 步骤\n\n1. 读 Makefile" } } : {}),
});

describe("a decision on a plan", () => {
  it("is a request that carries the plan", () => {
    expect(isPlanRequest(request())).toBe(true);
    expect(isPlanRequest(request(3, false))).toBe(false);
    expect(isPlanRequest(undefined)).toBe(false);
  });

  it("offers the level to continue in unless the host gave only yes and no", () => {
    expect(planLevelsOffered(request(3))).toBe(true);
    expect(planLevelsOffered(request(2))).toBe(false);
  });

  it("defaults to the level the session was in before plan mode", () => {
    expect(defaultPlanLevel({ mode: "plan" as never, plan_return: "strict" })).toBe("strict");
    expect(defaultPlanLevel({ mode: "auto" })).toBe("auto");
    expect(defaultPlanLevel({ mode: "plan" as never })).toBe("standard");
    expect(defaultPlanLevel(null)).toBe("standard");
  });

  it("answers with the host's values: approving is a button, anything written is a request to change", () => {
    expect(approveAnswer("auto")).toEqual({ plan_decision: ["approve:auto"] });
    expect(approveAnswer(null)).toEqual({ plan_decision: ["approve"] });
    expect(reviseAnswer("  先别动 README  ")).toEqual({ plan_decision: ["先别动 README"] });
    expect(reviseAnswer("x".repeat(3000)).plan_decision![0]).toHaveLength(2000);
  });

  it("reads a decided plan from its result, and nothing from an undecided one", () => {
    expect(planDecision({ plan: "p", status: "approved", mode: "standard" })).toMatchObject({ status: "approved", mode: "standard" });
    expect(planDecision({ plan: "p", status: "rejected", feedback: "改一下" })).toMatchObject({ feedback: "改一下" });
    expect(planDecision({ plan: "p", status: "pending" })).toBeUndefined();
    expect(planDecision(undefined)).toBeUndefined();
  });

  it("keeps a plan that was put aside readable: its line is made from what was submitted", () => {
    const aside = { is_error: true, text: "The plan was not decided: The user chose not to answer these questions. Do not infer a preference or treat this as approval for another tool.. Do not treat it as approved." };
    expect(planPutAside(aside)).toBe(true);
    const args = { title: "补测试入口", plan: "## 步骤\n\n1. 读 Makefile" };
    expect(planLine({ args, result: aside })).toEqual({ status: "undecided", title: "补测试入口", plan: args.plan });
    expect(planLine({ args: { plan: args.plan }, result: aside })).toEqual({ status: "undecided", plan: args.plan });
    // A decided plan is the result's own record, whatever was submitted.
    expect(planLine({ args, result: { text: "ok", details: { plan: "as decided", status: "approved", mode: "auto" } } })).toMatchObject({ status: "approved", plan: "as decided" });
    // Still waiting, out of time, nobody to show it to, or no plan in what was submitted: no line.
    expect(planLine({ args })).toBeUndefined();
    const late = { is_error: true, text: "The plan was not decided: the user did not answer within 5m0s; do not infer a preference. Do not treat it as approved." };
    expect(planPutAside(late)).toBe(false);
    expect(planLine({ args, result: late })).toBeUndefined();
    expect(planLine({ args: {}, result: aside })).toBeUndefined();
    // The same words as ordinary output are not the host's sentence.
    expect(planPutAside({ text: aside.text })).toBe(false);
  });
});
