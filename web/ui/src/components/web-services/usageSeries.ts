import type { UsagePoint } from "@/api/webUnits";

/**
 * The arithmetic of a service's usage curves, apart from the components that
 * draw them: which readings are kept, where a line breaks, and the scale.
 */

/** How far back the curves go; the main process keeps as much. */
export const KEEP_MS = 60 * 60 * 1000;

/** The windows a reader can look at, in minutes. */
export const RANGES = [5, 15, 60] as const;
export type Range = (typeof RANGES)[number];

export interface Sample { t: number; v: number }

/** Both lists by time, each reading once, none older than keep before the newest. */
export function mergePoints(old: UsagePoint[], fresh: readonly UsagePoint[], keepMs = KEEP_MS): UsagePoint[] {
  let last = old.length ? old[old.length - 1].at : -Infinity;
  const added = [...fresh].sort((a, b) => a.at - b.at).filter(point => point.at > last && (last = point.at, true));
  // Nothing new: the same list, so that nothing is drawn again.
  if (!added.length) return old;
  const merged = old.concat(added);
  const cut = merged[merged.length - 1].at - keepMs;
  const first = merged.findIndex(point => point.at >= cut);
  return first > 0 ? merged.slice(first) : merged;
}

/**
 * The line of one measure in [from, to], broken where the readings stopped
 * (more than three intervals apart) or the service was started again (another
 * generation): a gap is drawn as a gap, not as a slope across it.
 */
export function segments(points: readonly UsagePoint[], value: (point: UsagePoint) => number, intervalMs: number, from: number, to = Infinity): Sample[][] {
  const out: Sample[][] = [];
  let current: Sample[] = [];
  let previous: UsagePoint | undefined;
  for (const point of points) {
    if (point.at < from || point.at > to) { previous = point; continue; }
    if (previous && current.length && (point.at - previous.at > 3 * intervalMs || point.generation !== previous.generation)) {
      out.push(current);
      current = [];
    }
    current.push({ t: point.at, v: value(point) });
    previous = point;
  }
  if (current.length) out.push(current);
  return out;
}

/** 1, 2, 2.5 or 5 times a power of ten, at least raw. */
export function niceStep(raw: number): number {
  if (!(raw > 0) || !Number.isFinite(raw)) return 1;
  const power = Math.pow(10, Math.floor(Math.log10(raw)));
  const fraction = raw / power;
  const nice = fraction <= 1 ? 1 : fraction <= 2 ? 2 : fraction <= 2.5 ? 2.5 : fraction <= 5 ? 5 : 10;
  return nice * power;
}

/** The limit is drawn, dashed, once the readings in view come to half of it: further off, it is not news (ui-details 58). */
export const LIMIT_SHOWN = 0.5;
/** From four fifths of the limit a reading is near it: that part of the chart, its reading and a sentence turn amber. */
export const LIMIT_NEAR = 0.8;

/**
 * The top of a chart's scale. Far from the limit, a quarter above the peak
 * at a round value (and never below floor, so an idle service is not drawn as
 * a wild line), but not above the limit; from half the limit, the limit
 * itself, drawn at the top, so that how far below it the line runs is what
 * the chart says.
 */
export function scale(peak: number, limit: number | undefined, floor: number): { top: number; limit?: number } {
  const bounded = limit !== undefined && limit > 0;
  // A service cannot use more than its limit; a reading over it for a moment (CPU) still fits.
  if (bounded && peak >= limit * LIMIT_SHOWN) return { top: Math.max(limit, peak), limit };
  const top = niceStep(Math.max(peak * 1.25, floor));
  return { top: bounded ? Math.min(top, limit) : top };
}

/** The one hairline under a chart's top, at the roundest value (1, 2, 2.5 or 5 times a power of ten) at most half of it. */
export function gridline(top: number): number {
  const half = top / 2;
  if (!(half > 0) || !Number.isFinite(half)) return 0;
  const power = Math.pow(10, Math.floor(Math.log10(half)));
  // A hair over, so that 0.025 / 0.01 is the 2.5 it is meant to be.
  const fraction = half / power + 1e-9;
  const nice = fraction >= 5 ? 5 : fraction >= 2.5 ? 2.5 : fraction >= 2 ? 2 : 1;
  return Number((nice * power).toPrecision(12));
}

/** Whether a measure went up by a fiftieth of its limit or more over the last window: "还在涨". */
export function rising(points: readonly UsagePoint[], value: (point: UsagePoint) => number, limit: number, windowMs = 5 * 60_000): boolean {
  const last = points[points.length - 1];
  if (!last || !(limit > 0)) return false;
  const first = points.find(point => point.at >= last.at - windowMs && point.generation === last.generation);
  return !!first && first !== last && value(last) - value(first) >= limit / 50;
}

/** The index of the reading nearest to t, or -1 when there is none. */
export function nearest(points: readonly { at: number }[], t: number): number {
  if (!points.length) return -1;
  let low = 0, high = points.length - 1;
  while (low < high) {
    const middle = (low + high) >> 1;
    if (points[middle].at < t) low = middle + 1; else high = middle;
  }
  return low > 0 && t - points[low - 1].at <= points[low].at - t ? low - 1 : low;
}

/** The highest value of a measure in [from, to]. */
export function peak(points: readonly UsagePoint[], value: (point: UsagePoint) => number, from: number, to = Infinity): number {
  let found = 0;
  for (const point of points) if (point.at >= from && point.at <= to) found = Math.max(found, value(point));
  return found;
}
