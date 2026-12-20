/**
 * Line quotas past the warning line, for the places outside the usage page
 * that point at it (parity item 7): the account row in the Studio's rail, and
 * a toast on the conversation page when the account's activity stream says
 * "usage" (web/usage_api.go usageAlert: only administrators get that nudge,
 * and it carries nothing — the page asks GET /api/usage/lines, which decides
 * what the caller may see).
 *
 * One list per page, filled by whoever asked last: the usage page when it
 * loads, the rail when the Studio opens, a nudge when one comes.
 */
import { computed, ref } from "vue";
import { usageApi, type UsageLines, type UsageWindow } from "@/api/usage";
import { navigateStudio } from "@/api/platform";
import { toast } from "@/components/base/toast";
import { getLocale, gt, i18n } from "@/i18n";
import { USAGE_PATH } from "./studioPresentation";
import { alertWindows, formatPercentOf, windowSpan } from "./usageSummary";

/** A message with a count, in the language's own plural form. */
const counted = (key: string, n: number) => i18n.global.t(key, { n }, { plural: n });

const windows = ref<UsageWindow[]>([]);

/** The windows past the warning line, fullest first. */
export const usageAlerts = computed(() => alertWindows(windows.value));

export function setUsageLines(lines: UsageLines): void {
  windows.value = (lines.lines ?? []).flatMap((line) => line.windows ?? []);
}

let asking: Promise<UsageLines | null> | null = null;

/** Asks for the lines once (a second caller shares the answer); null when it cannot. */
export function checkUsageLines(): Promise<UsageLines | null> {
  asking ??= usageApi.lines().then(
    (lines) => {
      setUsageLines(lines);
      return lines;
    },
    () => null,
  ).finally(() => {
    asking = null;
  });
  return asking;
}

/** A window as a few words: "aliyun · 5 hours · calls". */
export function windowName(w: Pick<UsageWindow, "line" | "hours" | "metric">): string {
  const span = windowSpan(w.hours);
  const length = counted(span.unit === "days" ? "usage.days" : "usage.hours", span.n);
  return gt("usage.windowName", { line: w.line, span: length, metric: gt(`usage.metric.${w.metric}`) });
}

// What this page has already told: a window is told again only once it has
// fallen back and gone past the line again (a new `since`), or gone over.
const told = new Set<string>();
const toldKey = (w: UsageWindow) => `${w.id}|${w.since ?? ""}|${w.state}`;

/**
 * A nudge said "usage": ask for the lines, and say the windows that are newly
 * past the line in one toast, with the way to the usage page.
 */
export async function tellUsageAlerts(): Promise<void> {
  const lines = await checkUsageLines();
  if (!lines) return;
  const fresh = usageAlerts.value.filter((w) => !told.has(toldKey(w)));
  for (const w of usageAlerts.value) told.add(toldKey(w));
  const first = fresh[0];
  if (!first) return;
  const message = fresh.length === 1
    ? gt(first.state === "over" ? "usage.toastOver" : "usage.toastWarn", { window: windowName(first), percent: formatPercentOf(first.percent, getLocale()) })
    : counted("usage.toastMany", fresh.length);
  toast(message, { tone: "error", duration: 10_000, action: { label: gt("usage.toastAction"), run: () => void navigateStudio(USAGE_PATH) } });
}

/** For tests: forget what was told and what was seen. */
export function resetUsageAlerts(): void {
  told.clear();
  windows.value = [];
}
