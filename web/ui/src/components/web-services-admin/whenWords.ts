// When something is to happen, as the dependency settings say it in a
// sentence (ui-details 62, 63): "tomorrow at 14:52", else the day and the time.
import { formatClock, formatMoment } from "@/agent/timeText";
import type { Words } from "./amounts";

function midnight(ts: number): number {
  const day = new Date(ts);
  day.setHours(0, 0, 0, 0);
  return day.getTime();
}

/** A moment from now on, the way a sentence has it in the middle. */
export function sayWhen(t: Words, ts: number, now = Date.now()): string {
  const days = Math.round((midnight(ts) - midnight(now)) / 86_400_000);
  const time = formatClock(ts);
  if (days === 0) return t("tasks.todayAt", { time }, 1);
  if (days === 1) return t("tasks.tomorrowAt", { time }, 1);
  return formatMoment(ts);
}
