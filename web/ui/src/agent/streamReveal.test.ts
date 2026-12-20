import { describe, expect, it } from "vitest";
import { createReveal, type RevealScheduler } from "./streamReveal";

/** Frames on demand: each `frame(ms)` moves the clock and runs what asked for a frame. */
function frames() {
  let now = 0;
  let id = 0;
  const queue = new Map<number, () => void>();
  const scheduler: RevealScheduler = {
    now: () => now,
    request: callback => { queue.set(++id, callback); return id; },
    cancel: handle => { queue.delete(handle); },
  };
  return {
    scheduler,
    frame(ms = 16) {
      now += ms;
      const due = [...queue.values()];
      queue.clear();
      for (const callback of due) callback();
    },
    run(ms: number, step = 16) {
      for (let t = 0; t < ms; t += step) this.frame(step);
    },
    waiting: () => queue.size,
  };
}

function reveal(options: Parameters<typeof createReveal>[1] = {}) {
  const clock = frames();
  const seen: number[] = [];
  const engine = createReveal(value => seen.push(value), { scheduler: clock.scheduler, ...options });
  return { clock, seen, engine };
}

describe("typing in text that arrives in pieces", () => {
  it("follows a steady stream closely, a little every frame, never backwards", () => {
    const { clock, seen, engine } = reveal();
    let total = 0;
    // About what the Aliyun line delivered: ~340 characters a second, in small pieces.
    for (let i = 0; i < 120; i++) {
      total += 6;
      engine.setTarget(total);
      clock.frame(16);
      expect(engine.target - engine.shown).toBeLessThanOrEqual(120);
    }
    expect(seen.every((value, i) => i === 0 || value >= seen[i - 1])).toBe(true);
    // More than a handful of steps: it types rather than jumps.
    expect(new Set(seen).size).toBeGreaterThan(60);
    clock.run(600);
    expect(engine.shown).toBe(total);
  });

  it("catches up when a large piece lands, drawing most of it at once and the rest soon after", () => {
    const { clock, engine } = reveal();
    engine.setTarget(5000);
    clock.frame(16);
    expect(engine.shown).toBeGreaterThan(0);
    expect(engine.shown).toBeLessThan(5000);
    clock.run(300);
    expect(5000 - engine.shown).toBeLessThan(2500);
    clock.run(1700);
    expect(engine.shown).toBe(5000);
  });

  it("once complete, draws whatever is left within finishMs — and still as an unfolding, not a jump", () => {
    const { clock, seen, engine } = reveal();
    engine.setTarget(3000);
    engine.finish();
    clock.run(96);
    expect(engine.shown).toBeGreaterThan(0);
    expect(engine.shown).toBeLessThan(3000);
    clock.run(520);
    expect(engine.shown).toBe(3000);
    expect(seen.length).toBeGreaterThan(5);
    expect(clock.waiting()).toBe(0);
  });

  it("shows everything at once when less motion is asked for, or there are no frames to draw in", () => {
    const calm = reveal({ reducedMotion: () => true });
    calm.engine.setTarget(800);
    expect(calm.engine.shown).toBe(800);
    expect(calm.clock.waiting()).toBe(0);

    const seen: number[] = [];
    const server = createReveal(value => seen.push(value), { scheduler: null });
    server.setTarget(42);
    expect(server.shown).toBe(42);
    expect(seen).toEqual([42]);
  });

  it("keeps what is still hidden when the same text is measured anew, so nothing jumps either way", () => {
    const { clock, engine } = reveal();
    engine.setTarget(1000);
    clock.run(48);
    const hidden = engine.target - engine.shown;
    expect(hidden).toBeGreaterThan(0);
    engine.rebase(940);
    expect(engine.target).toBe(940);
    expect(engine.target - engine.shown).toBe(hidden);
    engine.rebase(10);
    expect(engine.shown).toBe(0);
  });

  it("types in what a new count has that the old one never saw — nothing yet, then everything at once", () => {
    const { clock, engine } = reveal();
    engine.setTarget(0);
    engine.rebase(3252);
    expect(engine.shown).toBe(0);
    engine.finish();
    clock.run(96);
    expect(engine.shown).toBeGreaterThan(0);
    expect(engine.shown).toBeLessThan(3252);
    clock.run(520);
    expect(engine.shown).toBe(3252);
  });

  it("starts over from a smaller count, and stops drawing when stopped", () => {
    const { clock, engine } = reveal();
    engine.setTarget(200);
    clock.run(160);
    engine.setTarget(20);
    expect(engine.shown).toBeLessThanOrEqual(20);
    engine.setTarget(400);
    engine.stop();
    clock.run(200);
    const after = engine.shown;
    engine.setTarget(900);
    clock.run(200);
    expect(engine.shown).toBe(after);
    expect(clock.waiting()).toBe(0);
  });

  it("does not pay a background tab's missed frames in one giant step", () => {
    const { clock, engine } = reveal();
    engine.setTarget(10_000);
    clock.frame(5000);
    // At most 100 ms worth of catching up, not five seconds of it.
    expect(engine.shown).toBeLessThan(10_000 * (100 / 280) + 1);
  });
});
