// A run stopped at a provider's limit (core-finish 9ea4ad7b, web/resume_later.go),
// as the conversation page says it: "额度用完，15:45 自动继续" with 取消 on the
// run's card, and, when the Agent's owner chose a backup model, a note on the
// line of the run that goes on with it.
import type { ComputedRef, InjectionKey } from "vue";

/**
 * The backup model the conversation switched to at a provider's limit, for
 * the progress line of the run that goes on with it; null otherwise. The
 * conversation page provides it.
 */
export const runFallbackKey: InjectionKey<ComputedRef<{ model: string; kind: string } | null>> = Symbol("runFallback");

/** The note for that line, as runNotice words it: a used-up allowance, or any other limit. */
export function fallbackNoteKey(kind: string): "runNotice.fellBack" | "runNotice.fellBackOther" {
  return kind === "usage" ? "runNotice.fellBack" : "runNotice.fellBackOther";
}

/** The line about "到点继续", as runNotice words it: a used-up allowance, or any other wait. */
export function resumeLineKey(kind: string): "runNotice.resumeAt" | "runNotice.resumeAtOther" {
  return kind === "usage" ? "runNotice.resumeAt" : "runNotice.resumeAtOther";
}
