import type { Composer } from "vue-i18n";
import { formatClock, formatMoment } from "./timeText";
import type { FailureReason } from "./runOutcome";

export const sameDay = (ts: number) => new Date(ts).toDateString() === new Date().toDateString();

// Use the same fixed vocabulary for the run card and spoken Dive failures.
// The model/provider's raw error and any rejected operation stay out of it.
export function runFailureSentence(t: Composer["t"], reason: FailureReason) {
  const params = { ...reason.params };
  if (reason.key === "limit" && typeof params.limit === "string") params.limit = t(`activityRun.end.${params.limit}`);
  // When a provider's limit lifts: the clock today, the date and clock after.
  if (typeof params.at === "number") params.time = sameDay(params.at) ? formatClock(params.at) : formatMoment(params.at);
  const cause = t(`runNotice.reason.${reason.key}`, params);
  if (reason.key.startsWith("computerModel")) return t("runNotice.computerModelStep", { cause });
  return reason.attempts ? t("runNotice.afterRetries", { cause, n: reason.attempts }) : t("runNotice.sentence", { cause });
}
