import { computed, provide } from "vue";
import { reviewActionsKey } from "@/agent/reviewComments";
import { api } from "@/api/client";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";
import type { SessionsApi } from "./useSessions";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi, "current" | "stream" | "showFlash" | "t" | "canUse" | "inboxDrafts" | "stickToBottom"> &
  Pick<RoomApi, "currentRoomBrief"> &
  Pick<SessionsApi, "loadSessions">;

// Comments on the changes (parity list #5): the right panel's differences
// take comments line by line, and "提交 N 条评论" sends them here as one
// message of the user's. It goes the way typed words go when there is nothing
// attached: into the conversation's inbox, which starts a run when none is going
// and queues behind the one that is — never steering into it.
//
// Only a conversation of one's own takes them: not a room (its messages have
// their own ways to the room and to each Agent), not a page that cannot hold a
// conversation.
export function useReview(page: Needs) {
  const { current, stream, showFlash, t, canUse, inboxDrafts, stickToBottom, currentRoomBrief, loadSessions } = page;

  async function submit(sessionId: string, text: string): Promise<boolean> {
    // The same words sent again after a failure reuse their id, so a request
    // that did arrive is not delivered twice.
    const signature = JSON.stringify({ review: text });
    const id = inboxDrafts.submission(sessionId, signature);
    // In the conversation the moment they are sent, as typed words are
    // (useSend): drawn under the inbox id, which the server's copy says and
    // takes the bubble's place by. Only in the conversation on screen, idle:
    // with a run going they wait in the queue, which shows them once the
    // server has them.
    const drawn = current.value === sessionId && !stream.busy.value && !stream.switching.value;
    if (drawn) {
      stream.sendOptimistic({ id, role: "user", content: [{ type: "text", text }], ts: Date.now(), inbox_id: id });
      stickToBottom.value = true;
    }
    try {
      const receipt = await api.inboxSend(sessionId, id, text, "queued");
      inboxDrafts.acknowledge(sessionId, signature, id);
      if (current.value === sessionId) {
        stream.acceptInboxSend(receipt.item, id);
        stickToBottom.value = true;
        void loadSessions();
      }
      return true;
    } catch (error) {
      if (drawn) stream.dropOptimistic(id);
      showFlash(t("review.sendFailed", { reason: error instanceof Error ? error.message : String(error) }), "error");
      return false;
    }
  }

  provide(reviewActionsKey, {
    canComment: computed(() => !!current.value && !currentRoomBrief.value && canUse("conversation")),
    submit,
  });
  return {};
}
