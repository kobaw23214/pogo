import { readFileSync } from "node:fs";
import { afterEach, describe, expect, it, vi } from "vitest";
import { createRenderer, nextTick, ref, shallowRef } from "vue";
import { chapterAt, chapters, landingMotionPreferenceKey } from "../../components/studio/landingMotionConfig";
import { useLandingMotion } from "../../components/studio/useLandingMotion";

const offsets = [0, 800, 1600, 2400, 3200];

describe("chapter tracking without scroll stops", () => {
  it("tracks the five sections in document order", () => {
    const source = readFileSync(new URL("../../components/studio/StudioLanding.vue", import.meta.url), "utf8");
    const ids = Array.from(source.matchAll(/<section\b[^>]*\bid="([^"]+)"/g), match => match[1]);
    expect(ids).toEqual(["overview", "capabilities", "workspace", "possibilities", "begin"]);
    expect(chapters).toEqual(ids);
    expect(source).not.toMatch(/@(wheel|touchmove|touchstart|pointermove)\b/);
  });

  it("crosses the reading line in both directions at the same position", () => {
    const at = (top: number) => chapterAt(offsets, top, 800, 3200);
    const scroll = [0, 511, 512, 1312, 2112, 2912];
    const expected = ["overview", "overview", "capabilities", "workspace", "possibilities", "begin"];
    expect(scroll.map(at)).toEqual(expected);
    expect([...scroll].reverse().map(at)).toEqual([...expected].reverse());
  });

  it("reaches even a short final chapter at the bottom, but does not mistake an unmeasured page for the end", () => {
    expect(chapterAt(offsets, 2797, 800, 2800)).toBe("possibilities");
    expect(chapterAt(offsets, 2798, 800, 2800)).toBe("begin");
    expect(chapterAt(offsets, 0, 0, 0)).toBe("overview");
  });
});

// Use Vue's actual lifecycle and a native EventTarget with a deterministic
// frame clock. Rectangles move with the browser's scroll, including a fixed
// header and an origin away from the top-left corner of the window.
const renderer = createRenderer<object, object>({
  createElement: () => ({}), createText: () => ({}), createComment: () => ({}),
  patchProp() {}, insert() {}, remove() {}, setText() {}, setElementText() {},
  parentNode: () => null, nextSibling: () => null,
});
let dispose: (() => void) | undefined;
afterEach(() => {
  dispose?.();
  dispose = undefined;
  vi.unstubAllGlobals();
});

function mount(saved: string | null = null) {
  const media = Object.assign(new EventTarget(), { matches: false });
  const win = Object.assign(new EventTarget(), { matchMedia: () => media });
  const storage = { getItem: vi.fn(() => saved), setItem: vi.fn() };
  vi.stubGlobal("window", win);
  vi.stubGlobal("localStorage", storage);
  const frames = new Map<number, FrameRequestCallback>();
  let id = 0;
  vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => {
    frames.set(++id, callback);
    return id;
  });
  vi.stubGlobal("cancelAnimationFrame", (key: number) => frames.delete(key));
  const tick = () => {
    const batch = [...frames.values()];
    frames.clear();
    batch.forEach(callback => callback(16));
  };
  let resize!: () => void;
  const disconnect = vi.fn();
  vi.stubGlobal("ResizeObserver", class {
    constructor(callback: () => void) { resize = callback; }
    observe() {}
    disconnect = disconnect;
  });
  const root = Object.assign(new EventTarget(), {
    clientWidth: 1440, clientHeight: 880, scrollHeight: 4080, scrollTop: 0,
    getBoundingClientRect: vi.fn(() => ({ top: 30, left: 15 })),
    querySelector: (selector: string) => elements.get(selector),
    scrollTo: vi.fn(),
  });
  const element = (top = 0, left = 0, width = 1440) => ({
    style: { transform: "", opacity: "" }, offsetHeight: 800,
    getBoundingClientRect: () => ({ top: 30 + 80 + top - root.scrollTop, left: 15 + left, width }),
  });
  const elements = new Map<string, ReturnType<typeof element>>();
  chapters.forEach((chapter, i) => elements.set("#" + chapter, element(offsets[i])));
  elements.set(".site-header", { ...element(), offsetHeight: 80 });
  elements.set(".reading-progress", element());
  const listen = vi.spyOn(root, "addEventListener");
  const paused = ref(false);
  let motion!: ReturnType<typeof useLandingMotion>;
  const app = renderer.createApp({
    setup() {
      motion = useLandingMotion(shallowRef(root as unknown as HTMLElement), paused);
      return () => null;
    },
  });
  app.mount({});
  dispose = () => app.unmount();
  function scroll(top: number) {
    root.scrollTop = top;
    root.dispatchEvent(new Event("scroll"));
  }
  return { ...motion, paused, root, win, listen, storage, media, frames, tick, scroll, resize, disconnect, elements };
}

describe("native landing scroll", () => {
  it("leaves wheel, touch and keyboard gestures to the browser and never snaps after scrolling", () => {
    const s = mount();
    expect(s.listen).toHaveBeenCalledWith("scroll", expect.any(Function), { passive: true });
    for (const event of ["wheel", "touchstart", "touchmove", "touchend", "keydown"]) {
      for (const target of [s.root, s.win]) {
        expect(target.dispatchEvent(new Event(event, { cancelable: true }))).toBe(true);
      }
    }
    s.scroll(637);
    s.tick();
    expect(s.root.scrollTop).toBe(637);
    expect(s.chapter.value).toBe("capabilities");
    expect(s.root.scrollTo).not.toHaveBeenCalled();
    expect(s.frames.size).toBe(0);
  });

  it("batches scroll reads, caches section positions and updates the progress rail", () => {
    const s = mount();
    expect(s.moving.value).toBe(true);
    const rail = s.elements.get(".reading-progress")!.style;
    s.scroll(326);
    s.scroll(800);
    expect(s.frames.size).toBe(1);
    s.tick();
    expect(s.root.getBoundingClientRect).toHaveBeenCalledTimes(1);
    expect(rail.transform).toBe("scaleX(0.25)");
    s.resize();
    s.tick();
    expect(s.root.getBoundingClientRect).toHaveBeenCalledTimes(2);
    expect(rail.transform).toBe("scaleX(0.25)");
    s.scroll(0);
    s.tick();
    expect(rail.transform).toBe("scaleX(0)");
  });

  it("uses explicit chapter navigation and follows saved and system preferences", async () => {
    const s = mount("off");
    expect(s.storage.getItem).toHaveBeenCalledWith(landingMotionPreferenceKey);
    expect(s.moving.value).toBe(false);
    s.go("possibilities");
    expect(s.root.scrollTo).toHaveBeenLastCalledWith({ top: 2400, behavior: "instant" });
    s.toggle();
    await nextTick();
    s.tick();
    expect(s.storage.setItem).toHaveBeenCalledWith(landingMotionPreferenceKey, "on");
    expect(s.moving.value).toBe(true);
    s.go("capabilities");
    expect(s.root.scrollTo).toHaveBeenLastCalledWith({ top: 800, behavior: "smooth" });
    s.media.matches = true;
    s.media.dispatchEvent(new Event("change"));
    await nextTick();
    s.tick();
    expect(s.moving.value).toBe(false);
    expect(s.storage.setItem).toHaveBeenCalledTimes(1);
    s.go("overview");
    expect(s.root.scrollTo).toHaveBeenLastCalledWith({ top: 0, behavior: "instant" });
  });

  it("opens the atlas instantly without scrolling when motion is disabled", () => {
    const s = mount("off");
    s.tick();
    s.toggleSpread();
    s.tick();
    expect(s.spreadOpen.value).toBe(true);
    s.toggleSpread();
    s.tick();
    expect(s.spreadOpen.value).toBe(false);
    expect(s.root.scrollTo).not.toHaveBeenCalled();
  });

  it("keeps the spread enabled on mobile and ultra-wide screens", () => {
    const s = mount();
    for (const width of [375,820,2560]) {
      s.root.clientWidth = width;
      s.resize();
      s.tick();
      expect(s.moving.value).toBe(true);
    }
  });

  it("pauses for login, catches up on resume and releases listeners and scheduled work on unmount", async () => {
    const s = mount();
    s.paused.value = true;
    await nextTick();
    s.scroll(1600);
    expect(s.frames.size).toBe(0);
    expect(s.chapter.value).toBe("overview");
    s.paused.value = false;
    await nextTick();
    s.tick();
    expect(s.chapter.value).toBe("workspace");
    s.scroll(2400);
    expect(s.frames.size).toBe(1);
    dispose!();
    dispose = undefined;
    expect(s.disconnect).toHaveBeenCalledOnce();
    s.scroll(3000);
    expect(s.frames.size).toBe(0);
  });
});
