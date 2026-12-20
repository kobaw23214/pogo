// What a save would do to the services that run, as a preview answers it, sorted
// into what the page says about it.
import type { PreviewOverLimit, PreviewRestart, SettingsPreview, SettingsRestart } from "@/api/webServicesAdmin";

export interface SaveImpact {
  /** Restarted at once by the save. */
  restarts: PreviewRestart[];
  /** Meant to be restarted, but cannot be; they go on as they are. */
  kept: PreviewRestart[];
  /** Over a ceiling the save lowers. */
  overLimit: PreviewOverLimit[];
}

/** Null when the save touches no service. */
export function impactOf(preview: SettingsPreview): SaveImpact | null {
  const impact = {
    restarts: preview.restarts.filter((row) => !row.error),
    kept: preview.restarts.filter((row) => row.error),
    overLimit: preview.over_limit,
  };
  return impact.restarts.length || impact.kept.length || impact.overLimit.length ? impact : null;
}

const UNDER_WAY = ["accepted", "running"];
export const underWay = (row: SettingsRestart) => UNDER_WAY.includes(row.state);

/**
 * The restarts worth showing: those under way, and the outcome of those this
 * page has seen under way. The server keeps every outcome until the next save,
 * and one from last week is not news.
 */
export function restartsToShow(rows: readonly SettingsRestart[], seen: ReadonlySet<string>): SettingsRestart[] {
  return rows.filter((row) => underWay(row) || (!!row.operation_id && seen.has(row.operation_id)));
}
