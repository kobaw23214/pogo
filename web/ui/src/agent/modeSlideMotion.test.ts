import { readFileSync } from "node:fs";
import { afterEach, describe, expect, it, vi } from "vitest";
import { createModeSlide, modeSlideFrames, MODE_SLIDE_IN_MS, MODE_SLIDE_OFFSET_PX, MODE_SLIDE_OUT_MS } from "./modeSlideMotion";

interface FakeAnimation { frames: Keyframe[]; options: KeyframeAnimationOptions; finished: Promise<void>; cancel: () => void; cancelled: boolean; finish: () => void }
function element() {
  const animations: FakeAnimation[] = [];
  return {
    animations,
    animate(frames: Keyframe[], options: KeyframeAnimationOptions) {
      let finish!: () => void, fail!: (reason: unknown) => void;
      const finished = new Promise<void>((resolve, reject) => { finish = resolve; fail = reject; });
      finished.catch(() => {});
      const animation: FakeAnimation = { frames, options, finished, cancelled: false, finish, cancel() { if (!animation.cancelled) { animation.cancelled = true; fail(new Error("cancelled")); } } };
      animations.push(animation);
      return animation;
    },
  };
}
const flush = async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); };
const frame = () => new Promise(resolve => setTimeout(resolve, 60));
function log() {
  const events: string[] = [];
  return { events, hooks: (el: unknown) => ({ target: () => el as HTMLElement, moving: (value: boolean) => events.push(`moving:${value}`), swapping: (direction: string) => events.push(`swapping:${direction}`) }) };
}
afterEach(() => vi.unstubAllGlobals());

describe("the slide between assistant and session mode", () => {
  it("keeps board 32's timings, in the script and in the view transition alike", () => {
    // A change of layout: 240ms in, a step quicker out, a panel's 24px of travel.
    expect([MODE_SLIDE_IN_MS, MODE_SLIDE_OUT_MS, MODE_SLIDE_OFFSET_PX]).toEqual([240, 180, 24]);
    const css = readFileSync(new URL("./modeSlideMotion.css", import.meta.url), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
    // The view transition takes its durations and curve from the tokens, and travels as far as the script.
    expect(css.match(/\d+ms|cubic-bezier/g)).toBeNull();
    expect([...new Set(css.match(/-?\d+px/g))].sort()).toEqual(["-24px", "24px"]);
  });

  it("moves toward the destination and comes in from the far side", () => {
    const left = `translate3d(${-MODE_SLIDE_OFFSET_PX}px, 0, 0)`, right = `translate3d(${MODE_SLIDE_OFFSET_PX}px, 0, 0)`;
    expect(modeSlideFrames("to-session", "out")[1]).toMatchObject({ transform: left, opacity: 0 });
    expect(modeSlideFrames("to-session", "in")[0]).toMatchObject({ transform: right, opacity: 0 });
    expect(modeSlideFrames("to-assistant", "out")[1]).toMatchObject({ transform: right, opacity: 0 });
    expect(modeSlideFrames("to-assistant", "in")[0]).toMatchObject({ transform: left, opacity: 0 });
  });

  it("with view transitions, switches inside one transition: the old picture moves out while the new one comes in", async () => {
    let update: (() => Promise<void>) | undefined, finish!: () => void;
    const dataset: Record<string, string> = {};
    const seen: string[] = [];
    vi.stubGlobal("document", {
      documentElement: { dataset },
      startViewTransition: (callback: () => Promise<void>) => {
        update = callback;
        seen.push(`direction:${dataset.modeSlide}`);
        return { finished: new Promise<void>(resolve => { finish = resolve; }), skipTransition() {} };
      },
    });
    const { events, hooks } = log();
    const change = vi.fn(() => { events.push("change"); });
    const done = createModeSlide(hooks(element())).run("to-assistant", change);
    await flush();
    expect(seen).toEqual(["direction:to-assistant"]);
    expect(events).toEqual(["moving:true"]); // named before the old picture is taken
    await update!();
    expect(events).toEqual(["moving:true", "swapping:to-assistant", "change"]); // the switch happens inside the transition
    finish();
    await done;
    expect(events).toEqual(["moving:true", "swapping:to-assistant", "change", "moving:false"]);
    expect(dataset.modeSlide).toBeUndefined();
  });

  it("leaves nothing unhandled when the browser aborts the motion (the window changed size)", async () => {
    // Chrome rejects "ready" with InvalidStateError when the viewport changes
    // mid-transition, and resolves "finished" once the update has run.
    const unhandled: unknown[] = [];
    const onUnhandled = (reason: unknown) => unhandled.push(reason);
    process.on("unhandledRejection", onUnhandled);
    let update: (() => Promise<void>) | undefined;
    const dataset: Record<string, string> = {};
    vi.stubGlobal("document", {
      documentElement: { dataset },
      startViewTransition: (callback: () => Promise<void>) => {
        update = callback;
        const aborted = new Error("Transition was aborted because of invalid state. Viewport size changed");
        aborted.name = "InvalidStateError";
        return { ready: Promise.reject(aborted), finished: Promise.resolve().then(() => update?.()), skipTransition() {} };
      },
    });
    try {
      const { events, hooks } = log();
      const change = vi.fn(() => { events.push("change"); });
      await createModeSlide(hooks(element())).run("to-session", change);
      await new Promise(resolve => setTimeout(resolve, 20));
      expect(change).toHaveBeenCalledTimes(1); // the switch happened all the same
      expect(events[events.length - 1]).toBe("moving:false");
      expect(unhandled).toEqual([]);
    } finally {
      process.off("unhandledRejection", onUnhandled);
    }
  });

  it("skips the transition, never the switch, when the page does not render", async () => {
    vi.useFakeTimers();
    try {
      let update: (() => Promise<void>) | undefined, finish!: () => void, skipped = 0;
      const dataset: Record<string, string> = {};
      vi.stubGlobal("document", {
        documentElement: { dataset },
        startViewTransition: (callback: () => Promise<void>) => {
          update = callback;
          return { finished: new Promise<void>(resolve => { finish = resolve; }), skipTransition() { skipped++; void update!().then(finish); } };
        },
      });
      const { events, hooks } = log();
      const change = vi.fn(() => { events.push("change"); });
      const done = createModeSlide(hooks(element())).run("to-session", change);
      await vi.advanceTimersByTimeAsync(299);
      expect(change).not.toHaveBeenCalled(); // waiting for the first frame
      await vi.advanceTimersByTimeAsync(300);
      await done;
      expect(skipped).toBe(1);
      expect(change).toHaveBeenCalledTimes(1);
      expect(events).toEqual(["moving:true", "swapping:to-session", "change", "moving:false"]);
      expect(dataset.modeSlide).toBeUndefined();
    } finally {
      vi.useRealTimers();
    }
  });

  it("without them, moves the live element out and in, and changes the content only in between", async () => {
    const el = element(), { events, hooks } = log();
    const change = vi.fn(() => { events.push("change"); });
    const done = createModeSlide(hooks(el)).run("to-session", change);
    await flush();
    expect(change).not.toHaveBeenCalled(); // the motion gets its first frame first
    await frame();
    expect(events).toEqual(["moving:true", "change"]); // loading overlaps the motion
    expect(el.animations).toHaveLength(1);
    el.animations[0].finish();
    await flush();
    expect(events).toEqual(["moving:true", "change", "swapping:to-session"]);
    expect(el.animations).toHaveLength(2);
    expect(el.animations[1].frames[0]).toMatchObject({ opacity: 0 });
    el.animations[1].finish();
    await done;
    expect(events[events.length - 1]).toBe("moving:false");
  });

  it("lets a newer switch take over without the older one flipping the state back", async () => {
    const el = element(), { events, hooks } = log();
    const slide = createModeSlide(hooks(el));
    const first = slide.run("to-session", () => {});
    await flush();
    const second = slide.run("to-assistant", () => {});
    await flush();
    expect(el.animations[0].cancelled).toBe(true);
    await first;
    expect(events.filter(event => event.startsWith("moving"))).toEqual(["moving:true", "moving:true"]);
    el.animations[1].finish(); await flush();
    el.animations[2].finish(); await second;
    expect(events[events.length - 1]).toBe("moving:false");
  });

  it("does not hold the switch when the page draws no frames", async () => {
    vi.useFakeTimers();
    try {
      const el = element(), { events, hooks } = log();
      const change = vi.fn();
      const done = createModeSlide(hooks(el)).run("to-session", change);
      await vi.advanceTimersByTimeAsync(60);
      expect(change).toHaveBeenCalledTimes(1);
      await vi.advanceTimersByTimeAsync(1000); // the motion never advanced
      await done;
      expect(el.animations).toHaveLength(1);
      expect(el.animations[0].cancelled).toBe(true);
      expect(events).toEqual(["moving:true", "swapping:to-session", "moving:false"]);
    } finally {
      vi.useRealTimers();
    }
  });

  it("just switches when motion is reduced or unavailable", async () => {
    vi.stubGlobal("matchMedia", (query: string) => ({ matches: query.includes("reduce") }));
    const el = element(), { events, hooks } = log();
    const change = vi.fn();
    await createModeSlide(hooks(el)).run("to-assistant", change);
    expect(change).toHaveBeenCalledTimes(1);
    expect(el.animations).toHaveLength(0);
    expect(events).toEqual([]);
    vi.unstubAllGlobals();
    await createModeSlide(hooks(null)).run("to-session", change);
    expect(change).toHaveBeenCalledTimes(2);
  });
});
