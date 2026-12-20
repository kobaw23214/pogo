// Goal mode, the page's half (parity 8; core-finish 05167be8, web/goal.go).
//
// A person gives a conversation a goal — one sentence saying when the work
// is done — and a budget. The sentence is the first message; each round is a
// run; after each round a judge says whether the goal is met, and when it is
// not the host starts the next round with a note to the model ("[pogo] Goal
// not met yet…"). The page draws that note as the line where a round begins,
// not as anyone's words, and keeps the goal's state in a bar above the
// message box: which round, what was spent, what the judge said, and pause,
// go on, change, stop.
import type { Goal } from "@/api/types";
import { gt } from "@/i18n";
import { formatTokens } from "./usageSummary";

/** The host's note that starts each round after the first (web/goal.go goalContinuation). */
export const GOAL_NOTE_PREFIX = "[pogo] Goal not met yet";

/** The limits the server keeps a goal within (web/goal.go). */
export const GOAL_LIMITS = { condition: 2000, rounds: 100, tokens: 50_000_000 } as const;

export function isGoalNote(text: string): boolean {
  return text.startsWith(GOAL_NOTE_PREFIX);
}

/** What the judge said the evidence does not show yet, as the note carries it; "" when it said nothing. */
export function goalNoteMissing(text: string): string {
  const m = text.match(/\n\nWhat the evidence so far does not show yet: ([\s\S]*?)\n\nKeep the whole goal:/);
  return m ? m[1].trim() : "";
}

/** A continuation note as one line, where rounds are not counted: the share
 * page, the plain work list. "目标还没达成，接着做 · 还差：…" */
export function goalNoteLine(text: string): string {
  const missing = goalNoteMissing(text);
  return missing ? `${gt("goal.carryOn")} · ${gt("goal.missing", { text: missing })}` : gt("goal.carryOn");
}

/**
 * The rounds of a goal in one exchange: the round each continuation note
 * starts (the first round is the goal's own message, so the first note starts
 * round 2), and the round each answer before a note ended.
 */
export function goalRounds(notices: readonly { id: string; text: string; afterTurnId?: string }[]): { starts: Map<string, number>; ended: Map<string, number> } {
  const starts = new Map<string, number>();
  const ended = new Map<string, number>();
  let round = 1;
  for (const notice of notices) {
    if (!isGoalNote(notice.text)) continue;
    if (notice.afterTurnId) ended.set(notice.afterTurnId, round);
    starts.set(notice.id, ++round);
  }
  return { starts, ended };
}

/** A budget field's whole number; NaN for anything else, 0 for nothing. */
export function wholeNumber(text: string): number {
  return /^\s*\d*\s*$/.test(text) ? Number(text.trim() || "0") : NaN;
}

/**
 * What is wrong with a goal before it is sent, by field, as the server would
 * refuse it (web/goal.go validGoal): no condition, one too long, no budget,
 * a budget out of range. Empty strings when nothing is.
 */
export function goalFormErrors(condition: string, rounds: string, tokens: string, t: Translate, format: (n: number) => string): { condition: string; budget: string } {
  const text = condition.trim();
  const r = wholeNumber(rounds), k = wholeNumber(tokens);
  return {
    condition: !text ? t("goal.emptyCondition")
      : [...text].length > GOAL_LIMITS.condition ? t("goal.tooLong", { n: format(GOAL_LIMITS.condition) }) : "",
    budget: Number.isNaN(r) || Number.isNaN(k) || r > GOAL_LIMITS.rounds || k > GOAL_LIMITS.tokens
      ? t("goal.overLimit", { rounds: format(GOAL_LIMITS.rounds), tokens: format(GOAL_LIMITS.tokens) })
      : r > 0 || k > 0 ? "" : t("goal.noBudget"),
  };
}

/** Why a goal waits (web/goal.go Goal.Reason), as goal.paused words it. */
const PAUSED = new Set(["by_user", "budget", "limit", "stopped", "failed", "no_progress", "judge_failed", "restart"]);

export interface GoalView {
  state: "active" | "paused" | "met";
  /** The i18n key of what the goal is doing or why it waits. */
  stateKey: string;
  /** "第 3/10 轮" */
  rounds: string;
  /** "12.3万 / 50万 token" */
  tokens: string;
  /** The judge's word: what is still missing, or why it is met. */
  judged?: { key: "goal.missing" | "goal.why"; text: string };
  canPause: boolean;
  canResume: boolean;
  /** Going on needs more budget first: 继续 gives way to 修改. */
  needsBudget: boolean;
}

type Translate = (key: string, params?: Record<string, unknown>) => string;

export function goalView(goal: Goal, t: Translate, locale: string): GoalView {
  const state = goal.state === "met" ? "met" : goal.state === "paused" ? "paused" : "active";
  const reason = goal.reason && PAUSED.has(goal.reason) ? goal.reason : "by_user";
  const used = goal.used ?? { rounds: 0, tokens: 0 };
  const rounds = goal.budget.rounds
    ? t("goal.roundsOf", { n: used.rounds, max: goal.budget.rounds })
    : t("goal.rounds", { n: used.rounds });
  const tokens = goal.budget.tokens
    ? t("goal.tokensOf", { used: formatTokens(used.tokens, locale), max: formatTokens(goal.budget.tokens, locale) })
    : t("goal.tokens", { used: formatTokens(used.tokens, locale) });
  const verdict = goal.verdict;
  const judged = !verdict ? undefined
    : verdict.met ? (verdict.reason?.trim() ? { key: "goal.why" as const, text: verdict.reason.trim() } : undefined)
    : (verdict.missing?.trim() || verdict.reason?.trim()) ? { key: "goal.missing" as const, text: (verdict.missing?.trim() || verdict.reason?.trim())! } : undefined;
  const spent = (!!goal.budget.rounds && used.rounds >= goal.budget.rounds) || (!!goal.budget.tokens && used.tokens >= goal.budget.tokens);
  return {
    state,
    stateKey: state === "met" ? "goal.met" : state === "active" ? "goal.active" : `goal.paused.${reason}`,
    rounds,
    tokens,
    ...(judged ? { judged } : {}),
    canPause: state === "active",
    canResume: state === "paused" && !spent,
    needsBudget: state === "paused" && spent,
  };
}
