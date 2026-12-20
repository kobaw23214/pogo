// A run nobody was in: the steps refused because nobody was there to confirm
// them (core-finish 5eb8698e, web/gate.go). Counted for the line above that
// run's answer — "有 N 步因为没有人确认被拒绝" — which a reload keeps, since
// the refused steps are in the transcript. How the step itself is labelled
// ("超时未确认") is toolPresentation's, from core-finish's 9ea4ad7b.
import type { ComputedRef, InjectionKey } from "vue";
import type { TimelineCall } from "./timeline";

/**
 * How many of the last run's steps were refused because nobody was there to
 * confirm them (run_end's unconfirmed): said above that run's answer. The
 * conversation page provides it; the answer's own steps say the same after a
 * reload (unattendedRefusals).
 */
export const runUnconfirmedKey: InjectionKey<ComputedRef<number>> = Symbol("runUnconfirmed");

/** What the host tells the model when a card expires in a run nobody is in. */
const UNATTENDED_REFUSAL = /^Nobody was there to confirm this call within [0-9a-z.µ]+ \(this run has no one to answer it\), so it was not run$/;

/** Whether a call was refused because nobody was there to confirm it. */
export function unattendedRefusal(call: TimelineCall): boolean {
  return !!call.result?.is_error && !call.inputInvalid && UNATTENDED_REFUSAL.test(call.result.text.trim());
}

/** How many of an exchange's steps nobody was there to confirm. */
export function unattendedRefusals(turns: readonly { calls: readonly TimelineCall[] }[]): number {
  return turns.reduce((n, turn) => n + turn.calls.filter(unattendedRefusal).length, 0);
}
