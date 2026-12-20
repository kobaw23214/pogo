import { nextTick, onBeforeUnmount, watch, type Ref } from "vue";

// One line that grows with what is typed (ui-details 05): the box takes the
// height of its text. Its own CSS says how short and how tall it may be
// (min-height, max-height); past the cap it scrolls like any textarea.

/** Give the box the height of its text. */
export function fitTextarea(el: Pick<HTMLTextAreaElement, "style" | "scrollHeight">) {
  // "auto" first: scrollHeight never reports less than the height the box has
  // now, so without it the box could grow and never come back down.
  el.style.height = "auto";
  el.style.height = `${el.scrollHeight}px`;
}

/**
 * Keep a textarea fitted: when it appears, when anything `watched` returns
 * changes (the text; a mode that changes what is in the box), and when its
 * width changes, since that re-wraps the lines.
 */
export function useTextareaAutosize(box: Ref<HTMLTextAreaElement | null | undefined>, watched: () => unknown) {
  let width = -1;
  const fit = () => { if (box.value) fitTextarea(box.value); };
  const observer = typeof ResizeObserver === "undefined" ? null : new ResizeObserver((entries) => {
    // Only the width: fitting changes the height, which must not fit again.
    const next = Math.round(entries[0]?.contentRect.width ?? 0);
    if (next === width) return;
    width = next;
    fit();
  });
  watch(box, (el, old) => {
    if (old) observer?.unobserve(old);
    if (!el) return;
    width = -1;
    observer?.observe(el);
    fit();
  }, { immediate: true, flush: "post" });
  watch(watched, () => { void nextTick(fit); }, { flush: "post" });
  onBeforeUnmount(() => observer?.disconnect());
  return { fit };
}
