import { computed, ref, watch } from "vue";
import type { WebServiceLog } from "@/api/webServices";

export type LogRun = "current" | "previous";

/**
 * Which run of a service's log is on show (12-04). A run lasts from a start to the stop or the next start, one the service's
 * supervisor makes after a crash included, and only the current run and the one before are kept: the one before is offered
 * once the current run's pages say it is there. A server that does not tell runs apart never says so, and the page stays as
 * it was (11-28: the log is the one the service is writing now). Another service, or another start of this one, shows its
 * current run again.
 */
export function useLogRun(item: () => { key: string; generation: number }) {
  const which = ref<LogRun>("current"), hasPrevious = ref(false);
  watch(() => item().key, () => { which.value = "current"; hasPrevious.value = false; });
  watch(() => item().generation, () => { which.value = "current"; });
  /** What a page said of itself, without its text. */
  function seen(page: Omit<WebServiceLog, "text"> | null) {
    if (page?.run === "current") hasPrevious.value = !!page.has_previous;
  }
  const offered = computed(() => hasPrevious.value || which.value === "previous");
  return { which, offered, seen };
}

/** When the run on show began, as a number, where its page says. */
export function runStart(page: Pick<WebServiceLog, "started_at"> | null): number | undefined {
  const at = Date.parse(page?.started_at ?? "");
  return Number.isFinite(at) ? at : undefined;
}

/** The file a run's log is saved as: the service's name, the start it belongs to, and whether it is the one before. */
export function runFileName(name: string, generation: number, which: LogRun): string {
  return `${name.replace(/[\\/:*?"<>|\u0000-\u001f]+/g, "-")}-${generation}${which === "previous" ? "-previous" : ""}.log`;
}
