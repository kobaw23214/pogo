import { afterEach, describe, expect, it, vi } from "vitest";
import type { DirectiveBinding } from "vue";
import { FOLD_COLLAPSE_MS, FOLD_EASING, FOLD_EXPAND_MS, vFold } from "./foldMotion";

interface FakeAnimation { keyframes: Keyframe[]; options: KeyframeAnimationOptions; onfinish: (() => void) | null; oncancel: (() => void) | null; cancel(): void; cancelled: boolean }
function element(height = 120, display = "") {
  const animations: FakeAnimation[] = [];
  const el = {
    style: { display } as Record<string, string>,
    isConnected: true,
    height,
    getBoundingClientRect() { return { height: el.style.display === "none" ? 0 : el.height }; },
    animate(keyframes: Keyframe[], options: KeyframeAnimationOptions) {
      const animation: FakeAnimation = { keyframes, options, onfinish: null, oncancel: null, cancelled: false, cancel() { animation.cancelled = true; animation.oncancel?.(); } };
      animations.push(animation);
      return animation;
    },
  };
  return { el: el as unknown as HTMLElement, raw: el, animations };
}
const binding = (value: boolean, oldValue?: boolean) => ({ value, oldValue }) as DirectiveBinding<boolean>;
const hooks = vFold as Required<Pick<typeof vFold, "beforeMount" | "updated" | "beforeUnmount" | "getSSRProps">>;
function browser(reduced = false) {
  vi.stubGlobal("window", {
    matchMedia: (query: string) => ({ matches: reduced && query.includes("reduce") }),
    getComputedStyle: () => ({ marginTop: "6px", marginBottom: "6px", paddingTop: "0px", paddingBottom: "0px" }),
  });
}
afterEach(() => vi.unstubAllGlobals());

describe("v-fold at rest is v-show", () => {
  it("hides a folded element completely and keeps an unfolded one's own display", () => {
    const hidden = element(); hooks.beforeMount(hidden.el, binding(false), null as never, null as never);
    expect(hidden.raw.style.display).toBe("none");
    const flex = element(120, "flex"); hooks.beforeMount(flex.el, binding(true), null as never, null as never);
    expect(flex.raw.style.display).toBe("flex");
    browser();
    hooks.updated(flex.el, binding(false, true), null as never, null as never);
    flex.animations[0].onfinish?.();
    expect(flex.raw.style.display).toBe("none");
    hooks.updated(flex.el, binding(true, false), null as never, null as never);
    expect(flex.raw.style.display).toBe("flex");
  });

  it("does nothing when the value did not really change", () => {
    browser();
    const { el, animations } = element(); hooks.beforeMount(el, binding(true), null as never, null as never);
    hooks.updated(el, binding(true, true), null as never, null as never);
    expect(animations).toHaveLength(0);
  });

  it("renders folded on the server too", () => {
    expect(hooks.getSSRProps(binding(false), null as never)).toEqual({ style: { display: "none" } });
    expect(hooks.getSSRProps(binding(true), null as never)).toEqual({});
  });
});

describe("the fold is drawn", () => {
  it("closes in 180ms to no height, no margins and no ink, then leaves the layout", () => {
    browser();
    const { el, raw, animations } = element(96); hooks.beforeMount(el, binding(true), null as never, null as never);
    hooks.updated(el, binding(false, true), null as never, null as never);
    expect(animations).toHaveLength(1);
    expect(animations[0].options).toEqual({ duration: FOLD_COLLAPSE_MS, easing: FOLD_EASING });
    expect(FOLD_COLLAPSE_MS).toBe(180);
    expect(animations[0].keyframes[0]).toMatchObject({ height: "96px", marginTop: "6px", opacity: 1, overflow: "hidden" });
    expect(animations[0].keyframes[1]).toMatchObject({ height: "0px", marginTop: "0px", marginBottom: "0px", opacity: 0, overflow: "hidden" });
    // Still laid out while it moves; gone once it has.
    expect(raw.style.display).toBe("");
    animations[0].onfinish?.();
    expect(raw.style.display).toBe("none");
  });

  it("opens in 240ms from nothing to its own height", () => {
    browser();
    const { el, raw, animations } = element(150); hooks.beforeMount(el, binding(false), null as never, null as never);
    hooks.updated(el, binding(true, false), null as never, null as never);
    expect(raw.style.display).toBe("");
    expect(animations[0].options).toEqual({ duration: FOLD_EXPAND_MS, easing: FOLD_EASING });
    expect(FOLD_EXPAND_MS).toBe(240);
    expect(animations[0].keyframes[0]).toMatchObject({ height: "0px", opacity: 0 });
    expect(animations[0].keyframes[1]).toMatchObject({ height: "150px", marginBottom: "6px", opacity: 1 });
  });

  it("can be turned around mid-way without the earlier fold hiding it afterwards", () => {
    browser();
    const { el, raw, animations } = element(100); hooks.beforeMount(el, binding(true), null as never, null as never);
    hooks.updated(el, binding(false, true), null as never, null as never);
    raw.height = 40; // where the closing had got to
    hooks.updated(el, binding(true, false), null as never, null as never);
    expect(animations[0].cancelled).toBe(true);
    raw.height = 100;
    // The cancelled closing must not hide the element when its callbacks fire late.
    animations[0].onfinish?.();
    expect(raw.style.display).toBe("");
    expect(animations).toHaveLength(2);
  });

  it("stops drawing when the element goes away", () => {
    browser();
    const { el, animations } = element(); hooks.beforeMount(el, binding(true), null as never, null as never);
    hooks.updated(el, binding(false, true), null as never, null as never);
    hooks.beforeUnmount(el, binding(false), null as never, null as never);
    expect(animations[0].cancelled).toBe(true);
  });
});

describe("where there is nothing to draw", () => {
  it("is immediate under reduce-motion", () => {
    browser(true);
    const { el, raw, animations } = element(); hooks.beforeMount(el, binding(true), null as never, null as never);
    hooks.updated(el, binding(false, true), null as never, null as never);
    expect(animations).toHaveLength(0); expect(raw.style.display).toBe("none");
    hooks.updated(el, binding(true, false), null as never, null as never);
    expect(animations).toHaveLength(0); expect(raw.style.display).toBe("");
  });

  it("is immediate without Web Animations, without a window, and off screen", () => {
    browser();
    const plain = { style: {} as Record<string, string> } as unknown as HTMLElement;
    hooks.beforeMount(plain, binding(true), null as never, null as never);
    hooks.updated(plain, binding(false, true), null as never, null as never);
    expect(plain.style.display).toBe("none");
    const detached = element(); detached.raw.isConnected = false;
    hooks.beforeMount(detached.el, binding(true), null as never, null as never);
    hooks.updated(detached.el, binding(false, true), null as never, null as never);
    expect(detached.animations).toHaveLength(0); expect(detached.raw.style.display).toBe("none");
    // Nothing on screen to shrink: it simply goes.
    const empty = element(0); hooks.beforeMount(empty.el, binding(true), null as never, null as never);
    hooks.updated(empty.el, binding(false, true), null as never, null as never);
    expect(empty.animations).toHaveLength(0); expect(empty.raw.style.display).toBe("none");
    vi.unstubAllGlobals();
    const serverSide = element(); hooks.beforeMount(serverSide.el, binding(true), null as never, null as never);
    hooks.updated(serverSide.el, binding(false, true), null as never, null as never);
    expect(serverSide.animations).toHaveLength(0); expect(serverSide.raw.style.display).toBe("none");
  });
});
