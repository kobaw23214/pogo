import { onBeforeUnmount, watch, type Ref } from "vue";
import { activityContainsSelection } from "./activityReading";
import { followEnd } from "./followEnd";

/**
 * The conversation follows new output while the reader is at its bottom, but
 * it follows data — a new event, a new item — not height. A content block
 * that grows on its own after the answer has finished arriving (a diagram or
 * a chart drawn once the stream settles, a table or a formula whose code is
 * fetched when it is first needed) would otherwise push the end of the answer
 * and its actions below the fold, with the page no longer following.
 *
 * So an answer watches its own height. When it grows and the reader was at
 * the bottom just before — within the page's own 80px — it keeps them there.
 * A reader who had scrolled up, or is selecting text, is left alone.
 */
export const AT_BOTTOM_PX = 80;

/** Whether a growth of `grew` pixels took a reader who was at the bottom away from it. */
export function keepAtBottom(gapNow: number, grew: number): boolean {
  return grew > 0 && gapNow > 0 && gapNow - grew < AT_BOTTOM_PX;
}

export function useStayAtBottom(target: Ref<HTMLElement | null>): void {
  let observer: ResizeObserver | undefined;
  let height = 0;
  watch(target, element => {
    observer?.disconnect();
    observer = undefined;
    if (!element || typeof ResizeObserver === "undefined") return;
    height = element.getBoundingClientRect().height;
    observer = new ResizeObserver(() => {
      const next = element.getBoundingClientRect().height;
      const grew = next - height;
      height = next;
      // Only the conversation's own scroller; a preview or a side panel has no such rule.
      const scroller = element.closest<HTMLElement>(".conversation");
      if (!scroller || activityContainsSelection(scroller) || scroller.querySelector("[data-reading-output='true']")) return;
      if (keepAtBottom(scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight, grew)) followEnd(scroller);
    });
    observer.observe(element);
  }, { immediate: true, flush: "post" });
  onBeforeUnmount(() => observer?.disconnect());
}
