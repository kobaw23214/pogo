import { computed, onBeforeUnmount, onMounted, ref, watch, type Ref } from "vue";
import {
  chapterAt,
  chapters,
  landingMotionPreference,
  landingMotionPreferenceKey,
  sceneProgress,
  type Chapter,
} from "./landingMotionConfig";

import { createLandingScenes } from "./landingScenes";

export function useLandingMotion(root: Ref<HTMLElement | null>, paused: Readonly<Ref<boolean>>) {
  const query = window.matchMedia("(prefers-reduced-motion: reduce)");
  const reduced = ref(query.matches);
  const preference = ref(true);
  try {
    preference.value = landingMotionPreference(localStorage.getItem(landingMotionPreferenceKey));
  } catch {
    /* Browser storage is optional. */
  }
  const moving = computed(() => preference.value && !reduced.value);
  const spreadOpen = ref(false);
  const chapter = ref<Chapter>("overview");
  let scenes: ReturnType<typeof createLandingScenes>;
  let observer: ResizeObserver | undefined;
  let frame = 0;
  let dirty = true;
  let offsets: number[] = [];
  let viewport = 0,
    max = 0;
  let rail: HTMLElement, header: HTMLElement;
  let sections: HTMLElement[] = [];

  function toggle() {
    preference.value = !preference.value;
    try {
      localStorage.setItem(landingMotionPreferenceKey, preference.value ? "on" : "off");
    } catch {
      /* Keep it for this visit. */
    }
  }
  function measure(el: HTMLElement, y: number) {
    const box = el.getBoundingClientRect();
    const bar = header.offsetHeight;
    viewport = el.clientHeight - bar;
    max = Math.max(0, el.scrollHeight - el.clientHeight);
    offsets = sections.map((section) => section.getBoundingClientRect().top - box.top + y - bar);
    if (!moving.value) scenes?.reset();
    if (moving.value || spreadOpen.value) scenes?.measure(viewport, max);
    if (!moving.value && spreadOpen.value) scenes?.openStill();
    dirty = false;
  }
  function paint() {
    frame = 0;
    const el = root.value;
    if (!el || paused.value) return;
    // Read layout only on resize or when content changes. The usual scroll
    // frame reads scrollTop once and only writes compositor properties.
    const top = Math.max(0, el.scrollTop);
    if (dirty) measure(el, top);
    if (moving.value) spreadOpen.value = top >= (offsets[1] - viewport) * 0.86;
    const next = chapterAt(offsets, top, viewport, max);
    if (next !== chapter.value) chapter.value = next;
    if (moving.value) {
      scenes?.arrive();
      scenes?.paint(top);
    }
    rail.style.transform = `scaleX(${sceneProgress(top, 0, max)})`;
  }
  function queue() {
    if (!frame && !paused.value) frame = requestAnimationFrame(paint);
  }
  function resize() {
    dirty = true;
    queue();
  }
  function systemChange() {
    reduced.value = query.matches;
  }
  function toggleSpread() {
    const el = root.value;
    if (!el) return;
    if (!moving.value) {
      spreadOpen.value = !spreadOpen.value;
      resize();
      return;
    }
    if (dirty) measure(el, el.scrollTop);
    // At release the next chapter starts exactly at the bottom of the stage.
    el.scrollTo({ top: spreadOpen.value ? 0 : offsets[1] - viewport, behavior: "smooth" });
  }
  function go(id: Chapter) {
    const el = root.value;
    if (!el) return;
    if (dirty) measure(el, el.scrollTop);
    el.scrollTo({ top: offsets[chapters.indexOf(id)], behavior: moving.value ? "smooth" : "instant" });
  }
  watch(
    paused,
    (stopped) => {
      if (stopped) {
        if (frame) cancelAnimationFrame(frame);
        frame = 0;
      } else resize();
    },
    { flush: "post" },
  );
  // Capture before Vue removes the pinned area. At the bottom the browser
  // will already have clamped scrollTop by the time the new layout is measured.
  let beforeToggle = 0;
  watch(
    moving,
    () => {
      beforeToggle = root.value?.scrollTop ?? 0;
    },
    { flush: "sync" },
  );
  watch(
    moving,
    () => {
      const el = root.value;
      if (el && offsets.length) {
        const previous = offsets[1];
        measure(el, el.scrollTop);
        const delta = offsets[1] - previous;
        const follow = spreadOpen.value || beforeToggle >= previous;
        el.scrollTop = Math.max(0, beforeToggle + (follow ? delta : Math.min(delta, 0)));
      }
      resize();
    },
    { flush: "post" },
  );
  onMounted(() => {
    const el = root.value!;
    const find = (selector: string) => el.querySelector<HTMLElement>(selector)!;
    sections = chapters.map((id) => find("#" + id));
    header = find(".site-header");
    rail = find(".reading-progress");
    scenes = createLandingScenes(el);
    observer = new ResizeObserver(resize);
    for (const item of [el, header, ...sections]) observer.observe(item);
    query.addEventListener("change", systemChange);
    el.addEventListener("scroll", queue, { passive: true });
    queue();
  });
  onBeforeUnmount(() => {
    if (frame) cancelAnimationFrame(frame);
    observer?.disconnect();
    scenes?.reset();
    query.removeEventListener("change", systemChange);
    root.value?.removeEventListener("scroll", queue);
  });
  return { chapter, moving, reduced, toggle, go, spreadOpen, toggleSpread };
}
