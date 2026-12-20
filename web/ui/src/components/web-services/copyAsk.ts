import type { WorkspaceVersionResult } from "@/api/webUnits";
import type { ConfirmOptions } from "@/components/base";
import { versionName } from "./versionLabel";

type Words = (key: string, params?: Record<string, unknown>) => string;

/**
 * A version stored from a working copy, to be put in use, whose build or tests did not pass: what it is
 * asked once more (ui-details 57, as 54). The way back is the safe answer — focus starts on 先不换, so
 * Enter keeps what runs — and on a phone the box rises from the bottom (66).
 */
export function failedChecksAsk(result: WorkspaceVersionResult, basedOn: string, words: Words, separator: string): ConfirmOptions {
  // Versions by what they are called (versionLabel.ts); `basedOn` is the label of the one the copy was made from.
  const n = versionName(result.version_label, result.version), checks = result.failed_checks ?? [];
  const said = words("failedBody", { n, current: result.current_version ? versionName(result.current_version_label, result.current_version) : basedOn });
  const which = checks.length ? words("failedChecks", { list: checks.join(separator) }) : "";
  // After a full stop of Chinese or Japanese the next sentence follows at once; after a Latin one, a space.
  const body = !which ? said : /[。！？]$/.test(said) ? said + which : `${said} ${which}`;
  return { title: words("failedTitle", { n }), body, confirm: words("confirmAnyway", { n }), cancel: words("notNow"), danger: true, sheet: true };
}
