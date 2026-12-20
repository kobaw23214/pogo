import { describe, expect, it, vi } from "vitest";
import { createToastStore, TOAST_DURATION, type ToastClock } from "./toastStore";

function fakeClock() {
  let now = 0;
  let next = 1;
  const timers = new Map<number, { at: number; run: () => void }>();
  const clock: ToastClock = {
    set(run, ms) {
      timers.set(next, { at: now + ms, run });
      return next++;
    },
    clear: (handle) => void timers.delete(handle as number),
    now: () => now,
  };
  const advance = (ms: number) => {
    now += ms;
    for (const [id, timer] of [...timers]) {
      if (timer.at > now) continue;
      timers.delete(id);
      timer.run();
    }
  };
  return { clock, advance, pending: () => timers.size };
}

function harness() {
  const time = fakeClock();
  return { ...time, store: createToastStore(time.clock) };
}

describe("a toast", () => {
  it("stays four seconds and then goes", () => {
    const { store, advance } = harness();
    store.show("已复制");
    expect(store.current.value?.message).toBe("已复制");
    advance(TOAST_DURATION - 1);
    expect(store.current.value).not.toBeNull();
    advance(1);
    expect(store.current.value).toBeNull();
    expect(TOAST_DURATION).toBe(4000);
  });

  it("is plain unless told otherwise, and carries its tone", () => {
    const { store } = harness();
    store.show("已复制");
    expect(store.current.value?.tone).toBe("plain");
    store.show("没有保存成功", { tone: "error" });
    expect(store.current.value?.tone).toBe("error");
  });

  it("honours its own duration", () => {
    const { store, advance } = harness();
    store.show("已保存", { duration: 1500 });
    advance(1500);
    expect(store.current.value).toBeNull();
  });
});

describe("one at a time", () => {
  it("replaces the one on screen instead of queueing behind it", () => {
    const { store, advance, pending } = harness();
    const first = store.show("已复制");
    advance(3000);
    const second = store.show("会话已删除");
    expect(second).not.toBe(first);
    expect(store.current.value?.message).toBe("会话已删除");
    expect(pending()).toBe(1);
    // The new one gets its own full four seconds, not the old one's last one.
    advance(1000);
    expect(store.current.value?.message).toBe("会话已删除");
    advance(3000);
    expect(store.current.value).toBeNull();
  });

  it("only closes the toast a caller still owns", () => {
    const { store } = harness();
    const first = store.show("已复制");
    store.show("会话已删除");
    store.dismiss(first);
    expect(store.current.value?.message).toBe("会话已删除");
    store.dismiss();
    expect(store.current.value).toBeNull();
    expect(() => store.dismiss()).not.toThrow();
  });
});

describe("the one action", () => {
  it("runs once and closes the toast", () => {
    const { store, advance, pending } = harness();
    const undo = vi.fn();
    store.show("会话已删除", { action: { label: "撤销", run: undo } });
    expect(store.current.value?.action?.label).toBe("撤销");
    store.act();
    expect(undo).toHaveBeenCalledTimes(1);
    expect(store.current.value).toBeNull();
    expect(pending()).toBe(0);
    store.act();
    advance(10000);
    expect(undo).toHaveBeenCalledTimes(1);
  });

  it("can raise the next toast from inside the action", () => {
    const { store } = harness();
    store.show("没有保存成功", { tone: "error", action: { label: "重试", run: () => store.show("已保存", { tone: "success" }) } });
    store.act();
    expect(store.current.value?.message).toBe("已保存");
  });
});

describe("the clock stops while the toast is under the pointer", () => {
  it("pauses and then runs out the time that was left", () => {
    const { store, advance } = harness();
    store.show("会话已删除");
    advance(3000);
    store.pause();
    advance(60000);
    expect(store.current.value).not.toBeNull();
    store.resume();
    advance(999);
    expect(store.current.value).not.toBeNull();
    advance(1);
    expect(store.current.value).toBeNull();
  });

  it("holds a replacement that arrives while paused until the pointer leaves", () => {
    const { store, advance } = harness();
    store.show("已复制");
    store.pause();
    store.show("会话已删除");
    advance(60000);
    expect(store.current.value?.message).toBe("会话已删除");
    store.resume();
    advance(TOAST_DURATION);
    expect(store.current.value).toBeNull();
  });

  it("ignores a second pause and a resume with nothing paused", () => {
    const { store, advance } = harness();
    store.show("已复制");
    advance(1000);
    store.pause();
    advance(500);
    store.pause();
    store.resume();
    store.resume();
    advance(2999);
    expect(store.current.value).not.toBeNull();
    advance(1);
    expect(store.current.value).toBeNull();
  });

  it("does not bring a dismissed toast back on resume", () => {
    const { store, advance, pending } = harness();
    store.show("已复制");
    store.pause();
    store.dismiss();
    store.resume();
    advance(10000);
    expect(store.current.value).toBeNull();
    expect(pending()).toBe(0);
  });
});
