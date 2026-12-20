import type { ComputedRef, InjectionKey } from "vue";
import type { PendingUserInput, PlanDecisionDetails, PolicyMode, PolicyState } from "@/api/types";

/**
 * A plan the model submitted, decided on a card of its own (core-finish
 * "一之二"). The decision travels on the question machinery: questions[0]
 * is the host's "plan_decision", answered with one of
 *
 *   approve:standard | approve:auto | approve:strict   approve, then use that level
 *   approve                                            approve, back to the level before plan mode
 *   <text>                                             not approved; the text goes back to the model
 *
 * In a room or a background run the level cannot be chosen: the host offers
 * two options there, and approving is plain "approve".
 */
export const PLAN_QUESTION = "plan_decision";

/**
 * What the server tells the model when plan mode stops a call (web/policy.go
 * PlanRefusal). The call was not run, so it is not a failure and changed
 * nothing: the page says "计划档：没有执行", and counts it neither as a failed
 * step nor as a changed file.
 */
export const PLAN_REFUSAL_PREFIX = "Plan mode is on:";
export function planRefused(result: { is_error?: boolean; text: string } | undefined): boolean {
  return !!result?.is_error && result.text.trimStart().startsWith(PLAN_REFUSAL_PREFIX);
}
export const PLAN_LEVELS: readonly PolicyMode[] = ["strict", "standard", "auto"];

/** The session's level, for the card's default. Provided by the conversation page. */
export const planPolicyKey: InjectionKey<ComputedRef<PolicyState>> = Symbol("planPolicy");

export function isPlanRequest(request: PendingUserInput | undefined): request is PendingUserInput & { plan: { plan: string; title?: string } } {
  return !!request?.plan && typeof request.plan.plan === "string";
}

/** Whether approving can choose the level to continue in. */
export function planLevelsOffered(request: PendingUserInput): boolean {
  return (request.questions[0]?.options.length ?? 0) > 2;
}

/** The level approving defaults to: where the session was before plan mode, else where it is. */
export function defaultPlanLevel(policy: PolicyState | null | undefined): PolicyMode {
  const back = policy?.plan_return;
  if (back && PLAN_LEVELS.includes(back)) return back;
  const now = policy?.mode;
  // While the session is in plan mode its own mode is "plan", which is not a level to go back to.
  return now && now !== "plan" && PLAN_LEVELS.includes(now) ? now : "standard";
}

export function approveAnswer(level: PolicyMode | null, edited?: string): Record<string, string[]> {
  return { [PLAN_QUESTION]: [level ? `approve:${level}` : "approve"], ...(edited?.trim() ? { [PLAN_TEXT]: [edited.trim()] } : {}) };
}

/**
 * The plan's text as the person edited it on the card, beside the approval
 * (parity 2.1, web/plan.go planTextID): their version is what is approved.
 * Sent only when it differs from the plan as submitted.
 */
export const PLAN_TEXT = "plan_text";
/** The longest plan the host takes (tools.MaxPlanLength), in characters. */
export const MAX_PLAN_LENGTH = 20000;

/** Not approved, with what to change. Approving is only ever the button. */
export function reviseAnswer(feedback: string): Record<string, string[]> {
  return { [PLAN_QUESTION]: [feedback.trim().slice(0, 2000)] };
}

/** A decided plan from its submit_plan result; undefined while it is undecided. */
export function planDecision(details: unknown): PlanDecisionDetails | undefined {
  if (!details || typeof details !== "object") return undefined;
  const value = details as Partial<PlanDecisionDetails>;
  if (typeof value.plan !== "string" || (value.status !== "approved" && value.status !== "rejected")) return undefined;
  return value as PlanDecisionDetails;
}

/**
 * What the host tells the model when a plan card is put aside ("先不决定"):
 * web/plan.go wraps the reason a question put aside gives (web/user_input.go
 * Cancel). The person's own choice, and so not a step that failed.
 */
export const PLAN_PUT_ASIDE_PREFIX = "The plan was not decided: The user chose not to answer these questions.";
export function planPutAside(result: { is_error?: boolean; text: string } | undefined): boolean {
  return !!result?.is_error && result.text.trimStart().startsWith(PLAN_PUT_ASIDE_PREFIX);
}

/**
 * The plan of a submit_plan call as its line in the work shows it: decided
 * (the result's own record), or put aside, which the host records only as
 * that sentence to the model — the plan is then the one that was submitted,
 * so it can still be read, and decided on by asking again. Undefined while
 * it waits and for any other ending (nobody to show it to, out of time).
 */
export function planLine(call: { args: unknown; result?: { is_error?: boolean; text: string; details?: unknown } }): PlanDecisionDetails | undefined {
  const decided = planDecision(call.result?.details);
  if (decided) return decided;
  if (!planPutAside(call.result)) return undefined;
  const args = call.args && typeof call.args === "object" ? call.args as { plan?: unknown; title?: unknown } : {};
  if (typeof args.plan !== "string" || !args.plan.trim()) return undefined;
  return { plan: args.plan, ...(typeof args.title === "string" && args.title.trim() ? { title: args.title } : {}), status: "undecided" };
}
