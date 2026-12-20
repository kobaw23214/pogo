import type { WorkspacePreview } from "@/api/webUnits";
import type { DotTone } from "./model";

/**
 * A preview of a working copy, as the conversation's card and the service's
 * page say it: it runs, it is being built, its newest change did not start
 * while the one before still runs, it did not start, or it is stopped.
 */
export type PreviewPhase = "running" | "building" | "stale" | "failed" | "stopped";

export function previewPhase(p: Pick<WorkspacePreview, "state" | "ready">): PreviewPhase {
  switch (p.state) {
    case "ready": return "running";
    case "queued":
    case "building": return "building";
    case "failed": return p.ready ? "stale" : "failed";
  }
  return "stopped";
}

export const PREVIEW_DOT: Record<PreviewPhase, DotTone> = { running: "running", building: "starting", stale: "attention", failed: "failed", stopped: "stopped" };

const PREVIEW_ID = /^wp_[a-f0-9]{32}$/;
/** Where a preview is viewed, on this page's own origin; "" for anything that is not a preview's ID. */
export const previewPath = (id: string | undefined): string => id && PREVIEW_ID.test(id) ? `/_pogo/workspace/${id}/` : "";

/** The clock time a preview stops at, unless it is used meanwhile: "18:05". */
export function previewUntil(expiresAt: string | undefined, locale: string): string {
  const at = Date.parse(expiresAt ?? "");
  return Number.isFinite(at) ? new Intl.DateTimeFormat(locale, { hour: "2-digit", minute: "2-digit" }).format(at) : "";
}
