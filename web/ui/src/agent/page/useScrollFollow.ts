import { nextTick, watch } from "vue";
import { useResizeObserver } from "@vueuse/core";
import { followEnd } from "@/agent/followEnd";
import type { PageStateApi } from "./usePageState";
import type { RailApi } from "./useRail";
import type { HubApi } from "./useHub";
import type { RoomApi } from "./useRoom";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "timeline" | "compaction" | "stream" | "stickToBottom" | "scrollIntentUntil" | "scroller"> &
  Pick<RailApi,
    "activityReadingProtected" | "scheduleRailCompute" | "convInner"> &
  Pick<HubApi,
    "floatingConversationActive" | "chatMinimized"> &
  Pick<RoomApi,
    "roomTimelineEntries">;

// Following the conversation to its end: keep the transcript at the bottom while new turns
// arrive, unless the reader scrolled away or the floating conversation is minimised. Every
// such scroll goes through followEnd, so the scroll event it causes is not mistaken for the
// reader leaving (agent/followEnd.ts, useRail's onScroll).
export function useScrollFollow(page: Needs) {
  const {
    timeline, compaction, stream, stickToBottom, scrollIntentUntil, scroller, activityReadingProtected, scheduleRailCompute,
    floatingConversationActive, chatMinimized, roomTimelineEntries, convInner
  } = page;

  // A retry line coming and going at the end of the turn changes the page too (board 17).
  // So does what the other Agents of a group conversation do: their turns
  // reach this page through their own conversations (agent/roomPeers.ts), not
  // through this page's stream, and with only that stream watched the page
  // followed its own Agent to the end and let everyone else's answer run off
  // below the fold.
  watch([timeline, compaction, () => stream.liveVersion.value, () => stream.roomLog.value, roomTimelineEntries, () => stream.retry.value, () => stream.compactRun.value], async () => {
    if (activityReadingProtected()) { stickToBottom.value = false; return; }
    if (!stickToBottom.value || (floatingConversationActive.value && chatMinimized.value)) return;
    await nextTick();
    // The follow-scroll must not win against whoever claimed the position while
    // this waited out the render: a search-hit locate jumps in the same tick the
    // new session's snapshot triggers this watcher, and the check above ran
    // before doLocate cleared the flag. Re-check after the await or the jump is
    // scrolled back to the bottom before the reader ever sees it.
    if (!stickToBottom.value || (floatingConversationActive.value && chatMinimized.value)) return;
    const el = scroller.value;
    if (activityReadingProtected()) { stickToBottom.value = false; return; }
    if (el) followEnd(el);
  });
  // The column itself gets shorter too — the composer grows a line as it is
  // typed in (board 05), a card rises above it — and nothing in the transcript
  // changed, so nothing above runs: the last lines would slide out of sight
  // under what grew. Following the end means following it then as well.
  let columnHeight = 0;
  useResizeObserver(scroller, (entries) => {
    const height = Math.round(entries[0]?.contentRect.height ?? 0);
    const shorter = height < columnHeight;
    columnHeight = height;
    const el = scroller.value;
    if (!shorter || !el || !stickToBottom.value || activityReadingProtected()) return;
    if (floatingConversationActive.value && chatMinimized.value) return;
    followEnd(el);
  });
  // And the conversation itself changes height without anything in it
  // changing: a turn off screen is drawn at a guessed height until it comes
  // near (content-visibility), so opening a long conversation at its end, the
  // last turns take their real height a frame later. Following the end means
  // following it then too.
  let innerHeight = 0;
  useResizeObserver(convInner, (entries) => {
    const height = Math.round(entries[0]?.contentRect.height ?? 0);
    const changed = height !== innerHeight;
    innerHeight = height;
    const el = scroller.value;
    if (!changed || !el || !stickToBottom.value || activityReadingProtected()) return;
    if (floatingConversationActive.value && chatMinimized.value) return;
    followEnd(el);
  });
  // Following turned back on by the page itself — a message sent, a
  // conversation opened, a compaction started — means going to the end now,
  // not at the next change. Until then the page sat wherever the reader had
  // left it, and a scroll event of the browser's own in between (an anchoring
  // step as the line being sent leaves the composer) read that as the reader
  // still being away, and turned it off again (walkthrough 29). Turned on by
  // the reader's own scrolling back down, it is left to their scroll. While
  // another conversation is on its way the old one stays on screen, faded,
  // and is not moved: the new one is followed when it lands, by the watch
  // above.
  watch(stickToBottom, async (on) => {
    if (!on || Date.now() <= scrollIntentUntil.value) return;
    await nextTick();
    const el = scroller.value;
    if (!el || !stickToBottom.value || stream.switching.value || activityReadingProtected()) return;
    if (floatingConversationActive.value && chatMinimized.value) return;
    followEnd(el);
  });
  watch([floatingConversationActive, chatMinimized], async () => {
    await nextTick();
    if (floatingConversationActive.value && chatMinimized.value) return;
    if (stickToBottom.value && scroller.value) followEnd(scroller.value);
    scheduleRailCompute();
  });

  return {};
}

export type ScrollFollowApi = ReturnType<typeof useScrollFollow>;
