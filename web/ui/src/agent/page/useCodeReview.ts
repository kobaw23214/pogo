import { computed, provide, ref, watch } from "vue";
import { codeReviewKey, reviewPanelRequest } from "@/agent/codeReview";
import { isDelegatedEmbed } from "@/api/delegated";
import { api } from "@/api/client";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi, "current" | "stream" | "showFlash" | "t" | "canUse"> &
  Pick<RoomApi, "currentRoomBrief" | "roomViewer">;

// "评审这次改动" (core-permissions, web/code_review.go): the page's half of
// a review of the conversation's changes. The changes panel shows it and
// walks through it (codeReviewKey); the command palette starts one.
//
// Only a conversation of one's own: the server answers no one else, a group
// conversation has no single owner, and an embedded page's host makes the
// conversation, not its reader.
export function useCodeReview(page: Needs) {
  const { current, stream, showFlash, t, canUse, currentRoomBrief, roomViewer } = page;

  const available = computed(() => !isDelegatedEmbed && !!current.value && !currentRoomBrief.value && !roomViewer.value && canUse("conversation"));
  const review = computed(() => stream.codeReview.value);
  const refusal = ref("");
  /** The conversation a review was asked for in, until that can be answered. */
  let asked: string | null = null;
  watch(current, (sid) => {
    refusal.value = "";
    reviewPanelRequest.value = null;
    if (asked !== sid) asked = null;
  });

  const reasonOf = (error: unknown) => (error instanceof Error ? error.message : String(error));

  async function start(): Promise<boolean> {
    const sid = current.value;
    if (!sid || !available.value) return false;
    refusal.value = "";
    try {
      const res = await api.startCodeReview(sid);
      if (current.value === sid) stream.codeReview.value = res.code_review;
      return true;
    } catch (error) {
      if (current.value !== sid) return false;
      const code = (error as { code?: string } | null)?.code;
      refusal.value = code === "no_changes" ? t("codeReview.noChanges") : code === "busy" ? t("codeReview.busy") : t("codeReview.startFailed", { reason: reasonOf(error) });
      return false;
    }
  }

  async function cancel() {
    const sid = current.value;
    if (!sid) return;
    try {
      const res = await api.cancelCodeReview(sid);
      if (current.value === sid) stream.codeReview.value = res.code_review;
    } catch (error) {
      // Nothing left to stop: it ended meanwhile, and the stream says how.
      if ((error as { status?: number } | null)?.status !== 404) showFlash(t("codeReview.saveFailed", { reason: reasonOf(error) }), "error");
    }
  }

  // In the conversation the caller read at the click, not the one open now
  // (codeReview.ts, CodeReviewContext.setFinding).
  async function setFinding(sid: string, id: string, state: "dismissed" | "sent" | "open"): Promise<boolean> {
    if (!sid) return false;
    try {
      const res = await api.setCodeReviewFinding(sid, id, state);
      if (current.value === sid) stream.codeReview.value = res.code_review;
      return true;
    } catch (error) {
      showFlash(t("codeReview.saveFailed", { reason: reasonOf(error) }), "error");
      return false;
    }
  }

  provide(codeReviewKey, { available, review, sessionId: computed(() => current.value ?? null), refusal, start, cancel, setFinding });

  // Whether a conversation has a review is known once it is on the page: until
  // then the stream has the one before, and a start would replace what it has.
  function startWhereNone() {
    if (!asked || asked !== stream.displaySessionId.value) return;
    asked = null;
    if (!review.value) void start();
  }
  watch(stream.displaySessionId, startWhereNone);

  /** Reopening a review preserves its findings. The result panel offers an explicit rerun. */
  function reviewChanges() {
    if (!available.value || !current.value) return;
    reviewPanelRequest.value = asked = current.value;
    startWhereNone();
  }

  return { codeReviewAvailable: available, reviewChanges };
}
