// A time of day as the task editor takes it (ui-details 40): 24-hour, typed
// or picked. Typing is forgiving — "9", "930", "9:5", "21.30", "9点半" all
// mean something — and whatever is typed ends up as HH:MM or is refused.

/** "HH:MM" for a typed time, or null when it is not one. */
export function parseClock(typed: string): string | null {
  const text = typed.trim().replace(/[：.．点時时]/g, ":").replace(/分$/, "").replace(/半$/, "30").replace(/\s+/g, "");
  let hour: number, minute: number;
  const colon = /^(\d{1,2}):(\d{1,2})?$/.exec(text);
  if (colon) {
    hour = Number(colon[1]);
    minute = colon[2] === undefined ? 0 : Number(colon[2]);
  } else if (/^\d{1,4}$/.test(text)) {
    // "9" is nine o'clock, "930" half past nine, "0930" too, "21" nine at night.
    if (text.length <= 2) { hour = Number(text); minute = 0; }
    else { hour = Number(text.slice(0, text.length - 2)); minute = Number(text.slice(-2)); }
  } else return null;
  if (!Number.isInteger(hour) || !Number.isInteger(minute) || hour > 23 || minute > 59) return null;
  return `${String(hour).padStart(2, "0")}:${String(minute).padStart(2, "0")}`;
}

/** The times the list offers: every half hour of the day. */
export const CLOCK_CHOICES: readonly string[] = Array.from({ length: 48 }, (_, i) => `${String(Math.floor(i / 2)).padStart(2, "0")}:${i % 2 ? "30" : "00"}`);

/** The choice to start the list at for a value: itself, or the half hour before it. */
export function nearestChoice(value: string): number {
  const parsed = parseClock(value);
  if (!parsed) return CLOCK_CHOICES.indexOf("09:00");
  const [h, m] = parsed.split(":").map(Number);
  return h! * 2 + (m! >= 30 ? 1 : 0);
}
