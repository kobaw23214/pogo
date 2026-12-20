import { computed, type ComputedRef } from "vue";
import { useI18n } from "vue-i18n";
import type { WorkspacePreview } from "@/api/webUnits";
import { serviceReason } from "@/api/webServiceErrors";
import { formatDuration } from "@/agent/timeText";
import { PREVIEW_DOT, previewPhase, previewUntil, type PreviewPhase } from "./previewModel";

/** What a failed build of a preview printed, where it says. */
export function previewExcerpt(preview: WorkspacePreview | undefined): string {
  const text = preview?.error?.details?.excerpt;
  return typeof text === "string" ? text.trim() : "";
}

/** The last few lines of what a build printed, for a message to the Agent: enough to see where. */
export function excerptTail(text: string, lines = 8): string {
  return text.split("\n").filter(line => line.trim()).slice(-lines).join("\n");
}

/**
 * How a working copy's preview is, in the words of the service bar's last row and its tab (ui-details 57):
 * running, updating (with the old one still there or not), its newest change did not start, it did not
 * start, or stopped.
 */
export function usePreviewWords(preview: () => WorkspacePreview | undefined, since: () => number, now: () => number) {
  const { t, locale } = useI18n();
  const say = (key: string, params: Record<string, unknown> = {}) => t(`webServicePanel.previewTab.${key}`, params);
  const phase: ComputedRef<PreviewPhase> = computed(() => { const p = preview(); return p ? previewPhase(p) : "stopped"; });
  const dot = computed(() => PREVIEW_DOT[phase.value]);
  const until = computed(() => previewUntil(preview()?.expires_at, locale.value));
  const reason = computed(() => { const p = preview(); return p?.error ? serviceReason(p.error) : ""; });
  const excerpt = computed(() => previewExcerpt(preview()));
  /** How long it has been building, "4 秒". */
  const took = computed(() => { const from = since(); return from > 0 ? formatDuration(Math.max(1000, now() - from), locale.value) : ""; });
  /** The service bar's last row. */
  const row = computed(() => {
    switch (phase.value) {
      case "running": return say("running");
      case "building": return say("updatingRow");
      case "stale": return say("stale");
      case "failed": return reason.value ? say("failed", { reason: reason.value }) : say("failedPlain");
    }
    return say("stopped");
  });
  /** What follows the row's words in the secondary colour. */
  const rowNote = computed(() => phase.value === "running" && until.value ? say("until", { time: until.value }) : phase.value === "building" ? took.value : "");
  return { say, phase, dot, until, reason, excerpt, took, row, rowNote };
}
