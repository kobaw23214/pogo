import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { COPIED_MS, createCopyFeedback, writeClipboard } from "./copyFeedback";

describe("the copied state of a copy button", () => {
  beforeEach(() => { vi.useFakeTimers(); });
  afterEach(() => { vi.useRealTimers(); });

  it("lasts a second and a half", () => {
    expect(COPIED_MS).toBe(1500);
    const feedback = createCopyFeedback();
    expect(feedback.copied.value).toBe(false);
    feedback.flash();
    expect(feedback.copied.value).toBe(true);
    vi.advanceTimersByTime(1499);
    expect(feedback.copied.value).toBe(true);
    vi.advanceTimersByTime(1);
    expect(feedback.copied.value).toBe(false);
  });

  it("starts the wait again when copied a second time", () => {
    const feedback = createCopyFeedback();
    feedback.flash();
    vi.advanceTimersByTime(1000);
    feedback.flash();
    vi.advanceTimersByTime(1000);
    expect(feedback.copied.value).toBe(true);
    vi.advanceTimersByTime(500);
    expect(feedback.copied.value).toBe(false);
  });

  it("stops its clock when its owner goes away", () => {
    const feedback = createCopyFeedback();
    feedback.flash();
    feedback.dispose();
    expect(feedback.copied.value).toBe(false);
    expect(vi.getTimerCount()).toBe(0);
  });
});

describe("writing to the clipboard", () => {
  afterEach(() => { vi.unstubAllGlobals(); });

  it("writes plain text through the async API", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    expect(await writeClipboard({ text: "a\tb" })).toBe(true);
    expect(writeText).toHaveBeenCalledWith("a\tb");
  });

  it("offers both flavours when it has markup and the browser can take it", async () => {
    const write = vi.fn().mockResolvedValue(undefined);
    const writeText = vi.fn();
    class Item { constructor(public parts: Record<string, Blob>) {} }
    vi.stubGlobal("ClipboardItem", Item);
    vi.stubGlobal("navigator", { clipboard: { write, writeText } });
    expect(await writeClipboard({ text: "a\tb", html: "<table></table>" })).toBe(true);
    const item = write.mock.calls[0]![0][0] as Item;
    expect(Object.keys(item.parts).sort()).toEqual(["text/html", "text/plain"]);
    expect(writeText).not.toHaveBeenCalled();
  });

  it("falls back to plain text when the rich write is refused", async () => {
    const write = vi.fn().mockRejectedValue(new Error("denied"));
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("ClipboardItem", class { constructor(public parts: unknown) {} });
    vi.stubGlobal("navigator", { clipboard: { write, writeText } });
    expect(await writeClipboard({ text: "plain", html: "<b>plain</b>" })).toBe(true);
    expect(writeText).toHaveBeenCalledWith("plain");
  });

  it("reports failure instead of throwing when nothing works", async () => {
    vi.stubGlobal("navigator", { clipboard: { writeText: vi.fn().mockRejectedValue(new Error("denied")) } });
    expect(await writeClipboard({ text: "x" })).toBe(false);
  });
});
