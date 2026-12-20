// The pacing of the one line that says what a run is doing (LiveWorkHeader,
// RollingLine). Vue-free, so the rules are tested without a component.

/** What the line is saying: a wait for the model, a wait for the person, or a step of the work. */
export type StatusLineKind = "wait" | "person" | "step";

export function statusLineKind(waitingForModel: boolean, waitingForPerson: boolean): StatusLineKind {
  return waitingForModel ? "wait" : waitingForPerson ? "person" : "step";
}

/**
 * Whether the line must change at once instead of waiting out its pace.
 *
 * The line changes at most every 800ms so a burst of quick steps does not
 * flicker. Two changes may not wait, because waiting leaves something untrue
 * on screen: the end of a wait ("等待模型响应" stayed up for most of a second
 * with thinking already arriving under it), and the moment the run starts
 * waiting for the person (the confirmation card was up while the line still
 * named the step before it). A step after a step is paced as before.
 */
export function showsAtOnce(before: StatusLineKind | undefined, now: StatusLineKind): boolean {
  return before === "wait" || now === "person";
}

/** How long a new line waits before it replaces the one on screen. */
export function rollDelay(sinceLastChangeMs: number, intervalMs: number, immediate: boolean): number {
  return immediate ? 0 : Math.max(0, intervalMs - sinceLastChangeMs);
}
