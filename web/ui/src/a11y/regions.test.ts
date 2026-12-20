import { describe, expect, it, vi } from "vitest";
import { PLACED_ATTR, focusOnItsWay, focusWhenReady, isRegionKey, nextRegionIndex, remember } from "./regions";

describe("F6 between the page's areas", () => {
  it("goes to the next area, and from the last back to the first", () => {
    expect(nextRegionIndex(4, 0, false)).toBe(1);
    expect(nextRegionIndex(4, 3, false)).toBe(0);
  });

  it("goes back with Shift, and from the first to the last", () => {
    expect(nextRegionIndex(4, 2, true)).toBe(1);
    expect(nextRegionIndex(4, 0, true)).toBe(3);
  });

  it("starts at the first area from outside every area, or at the last going back", () => {
    expect(nextRegionIndex(4, -1, false)).toBe(0);
    expect(nextRegionIndex(4, -1, true)).toBe(3);
  });

  it("has nowhere to go on a page without areas", () => {
    expect(nextRegionIndex(0, -1, false)).toBe(-1);
  });

  it("is F6 alone, with or without Shift", () => {
    const key = (over: Partial<KeyboardEvent>) => ({ key: "F6", altKey: false, ctrlKey: false, metaKey: false, ...over });
    expect(isRegionKey(key({}))).toBe(true);
    expect(isRegionKey(key({ ctrlKey: true }))).toBe(false);
    expect(isRegionKey(key({ altKey: true }))).toBe(false);
    expect(isRegionKey(key({ key: "F5" }))).toBe(false);
  });
});

describe("what an area remembers of where focus was", () => {
  it("keeps the latest first, each control once, and only a few", () => {
    expect(remember(["row"], "more")).toEqual(["more", "row"]);
    expect(remember(["more", "row"], "row")).toEqual(["row", "more"]);
    expect(remember(["a", "b", "c", "d"], "e", 4)).toEqual(["e", "a", "b", "c"]);
  });

  it("so the control before the last is there when the last is gone", () => {
    // A row, then its "更多": when the button goes away with the row's focus,
    // the row is the next place to come back to.
    const memory = remember(remember([], "row"), "more");
    expect(memory.find((item) => item !== "more")).toBe("row");
  });
});

describe("focus the page puts somewhere by itself", () => {
  // A stand-in for the few things focusWhenReady asks of a page.
  function fakePage(tag: "h1" | "textarea") {
    const attrs = new Map<string, string>();
    const listeners = new Map<string, () => void>();
    const doc = { activeElement: null as unknown, querySelectorAll: () => [el], body: {} };
    const el = {
      tagName: tag.toUpperCase(),
      get tabIndex() { return attrs.has("tabindex") ? Number(attrs.get("tabindex")) : tag === "textarea" ? 0 : -1; },
      matches: (selector: string) => tag === "textarea" && selector.includes("textarea"),
      setAttribute: (name: string, value: string) => void attrs.set(name, value),
      removeAttribute: (name: string) => void attrs.delete(name),
      hasAttribute: (name: string) => attrs.has(name),
      getBoundingClientRect: () => ({ width: 100, height: 20 }),
      closest: () => null,
      focus: () => { doc.activeElement = el; },
      addEventListener: (type: string, fn: () => void) => void listeners.set(type, fn),
      isConnected: true,
    };
    return { doc: doc as unknown as Document, el, attrs, blur: () => { doc.activeElement = doc.body; listeners.get("blur")?.(); } };
  }

  it("marks a heading it focuses, so no ring is drawn on it, until focus leaves", async () => {
    vi.stubGlobal("getComputedStyle", () => ({ visibility: "visible", display: "block" }));
    try {
      const { doc, el, attrs, blur } = fakePage("h1");
      focusWhenReady("h1", 1000, doc);
      await new Promise((resolve) => setTimeout(resolve, 10));
      expect((doc as unknown as { activeElement: unknown }).activeElement).toBe(el);
      expect(attrs.get("tabindex")).toBe("-1");
      expect(attrs.has(PLACED_ATTR)).toBe(true);
      blur();
      expect(attrs.has(PLACED_ATTR)).toBe(false);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  // The phone's drawer leaves focus to a step waiting for its place (N7).
  it("says focus is on its way until its place is drawn, or it gives up", async () => {
    vi.stubGlobal("getComputedStyle", () => ({ visibility: "visible", display: "block" }));
    try {
      const { doc } = fakePage("textarea");
      focusWhenReady("textarea", 1000, doc);
      expect(focusOnItsWay()).toBe(true);
      await new Promise((resolve) => setTimeout(resolve, 10));
      expect(focusOnItsWay()).toBe(false);
      const nothingDrawn = { activeElement: null, querySelectorAll: () => [], body: {} } as unknown as Document;
      focusWhenReady("textarea", 150, nothingDrawn);
      await new Promise((resolve) => setTimeout(resolve, 50));
      expect(focusOnItsWay()).toBe(true);
      await new Promise((resolve) => setTimeout(resolve, 350));
      expect(focusOnItsWay()).toBe(false);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("leaves a field it focuses as it is: its caret and edge show where typing goes", async () => {
    vi.stubGlobal("getComputedStyle", () => ({ visibility: "visible", display: "block" }));
    try {
      const { doc, attrs } = fakePage("textarea");
      focusWhenReady("textarea", 1000, doc);
      await new Promise((resolve) => setTimeout(resolve, 10));
      expect(attrs.has(PLACED_ATTR)).toBe(false);
      expect(attrs.has("tabindex")).toBe(false);
    } finally {
      vi.unstubAllGlobals();
    }
  });
});
