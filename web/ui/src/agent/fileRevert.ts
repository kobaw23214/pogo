import { api } from "@/api/client";
import { confirmAction, toast } from "@/components/base";
import { bumpWorkspaceChanges } from "@/components/changesStore";
import { invalidateIndex, invalidateTree } from "@/components/fileTreeStore";
type Translate = (key: string, named?: Record<string, unknown>, plural?: number) => string;

export interface RevertRequest {
  sessionId: string;
  /** The user message that began the round: the checkpoint taken when it was sent is what the file returns to. */
  userId: string;
  /** Exact session-relative path from this turn. */
  path: string;
  ask: string;
}

function baseName(path: string): string {
  const clean = path.replace(/\/+$/, "");
  return clean.slice(clean.lastIndexOf("/") + 1) || clean;
}

/** The round's words in a sentence: the start of them, on one line. */
function shortAsk(ask: string): string {
  const line = ask.replace(/\s+/g, " ").trim();
  return line.length > 30 ? `${line.slice(0, 30)}…` : line;
}

/** Asks, then restores the one file. True when it was restored. */
export async function revertFile(req: RevertRequest, t: Translate): Promise<boolean> {
  const name = baseName(req.path);
  let preview: Awaited<ReturnType<typeof api.turnChanges>>;
  try {
    preview = await api.turnChanges(req.sessionId, req.userId);
  } catch (error) {
    toast(failure(error, t), { tone: "error" });
    return false;
  }
  if (!preview.available) {
    toast(t("review.revertUnavailable"), { tone: "error" });
    return false;
  }
  const change = preview.files.find(file => file.path === req.path);
  if (!change?.canUndo || change.source !== "tool") {
    toast(t("turnResults.changedLater"), { tone: "error" });
    return false;
  }
  // Absent from the checkpoint: the file came after it, and putting things
  // back is removing it. Said as what it is.
  const created = change.status === "A";
  const ask = shortAsk(req.ask);
  const body = created ? t("review.revertCreatedBody", { name })
    : !ask ? t("review.revertBodyLatest", { name })
    : t("review.revertBodyEarlier", { name, ask });
  const sure = await confirmAction({
    title: t(created ? "review.revertCreatedTitle" : "review.revertTitle", { name }),
    body,
    confirm: t(created ? "review.revertCreatedConfirm" : "review.revertConfirm"),
    cancel: t("common.cancel"),
    danger: true,
  });
  if (!sure) return false;
  try {
    await api.rewind(req.sessionId, req.userId, "turn-file", [change.path]);
  } catch (error) {
    toast(failure(error, t), { tone: "error" });
    return false;
  }
  // The tree, quick open and every open preview of it read the workspace again.
  invalidateTree();
  invalidateIndex();
  bumpWorkspaceChanges();
  toast(t(created ? "review.removedFile" : "review.reverted", { name }));
  return true;
}

function failure(error: unknown, t: Translate): string {
  // 409: a run (or a background command) is in flight. 422: no checkpoint was kept for that point.
  const status = (error as { status?: number } | null)?.status ?? 0;
  if ((error as { code?: string } | null)?.code === "turn_file_changed") return t("turnResults.changedLater");
  if (status === 409) return t("review.revertBusy");
  if (status === 422) return t("review.revertUnavailable");
  return t("review.revertFailed", { reason: error instanceof Error ? error.message : String(error) });
}
