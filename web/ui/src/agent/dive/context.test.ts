import { afterEach, describe, expect, it, vi } from "vitest";
import { createDiveContext, resolveDive } from "./context";
import type { ComputerChoice } from "../page/useComputer";

const device: ComputerChoice = { device: "1", fingerprint: "2", name: "PC", control: true, visual: true, model: "selected" };

describe("shared Dive context", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("matches the desktop answer to its own goal, preserves it through asides, and never reuses it across exits", () => {
    const thread = createDiveContext();
    thread.record(1, "desktop", "look around");
    for (let i = 2; i < 20; i++) thread.record(i, "chat", String(i), "discussion");
    const old = thread.snapshot(device, true);
    thread.finish(1, "Editor");
    expect(old[0].answer).toBe("");
    expect(thread.snapshot(device, true)).toHaveLength(10);
    expect(thread.grounding(device, "Editor")?.dive_focus).toBe("Editor");
    expect(thread.grounding(device, "unseen")?.dive_focus).toBeUndefined();
    thread.clear();
    thread.finish(1, "too late");
    expect(thread.snapshot(device, false)).toEqual([]);
  });

  it("prevents provider changes from forwarding private answers and bounds Unicode text", () => {
    const thread = createDiveContext();
    const split = { ...device, vision_model: "other" };
    thread.record(1, "desktop", "read", "Editor");
    thread.record(2, "view", "what else?", "Folder");
    thread.record(3, "chat", "explain", "Meaning");
    expect(thread.snapshot(split, false).map(t => t.answer)).toEqual(["", "", "Meaning"]);
    expect(thread.snapshot(split, true).map(t => t.answer)).toEqual(["Editor", "Folder", ""]);
    expect(thread.grounding(split, "Meaning")?.dive_focus).toBeUndefined();
    thread.record(4, "desktop", "a".repeat(600), "🐼".repeat(501));
    expect(thread.snapshot(device, true)[3]).toMatchObject({ question: "a".repeat(512), answer: "🐼".repeat(500) });
  });

  it("keeps the corrected goal, latest visual evidence and failure distinct across long asides", () => {
    const thread = createDiveContext();
    thread.record(1, "desktop", "use the window", "", "act");
    thread.record(2, "edit", "the other tab", "", "replace");
    thread.record(3, "edit", "also show me its title", "", "append");
    thread.receipt(1, "unknown");
    thread.finish(1, "could not verify", true);
    thread.record(4, "desktop", "is it open?", "", "inspect");
    thread.finish(4, "The foreground is Example");
    for (let n = 5; n < 25; ++n) thread.record(n, "chat", String(n), "ok");
    expect(thread.snapshot(device, true)).toHaveLength(10);
    expect(thread.snapshot(device, true).slice(0, 4)).toEqual([
      { kind: "desktop", question: "use the window", answer: "could not verify", operation: "act", receipt: "unknown", failed: true },
      { kind: "edit", question: "the other tab", answer: "", operation: "replace" },
      { kind: "edit", question: "also show me its title", answer: "", operation: "append" },
      { kind: "desktop", question: "is it open?", answer: "The foreground is Example", operation: "inspect" },
    ]);
    const split = { ...device, vision_model: "other" };
    expect(thread.snapshot(split, false).slice(0, 4).every(t => !t.answer)).toBe(true);
    thread.clear();
    thread.receipt(1, "verified");
    expect(thread.snapshot(device, true)).toEqual([]);
  });

  it("retries a busy classifier once without retrying a desktop task", async () => {
    const relay = vi.fn().mockResolvedValueOnce(Response.json({ code: "busy" }, { status: 409 }))
      .mockResolvedValueOnce(Response.json({ intent: "chat", focus: "" }));
    vi.stubGlobal("fetch", relay);
    const response = await resolveDive("sid", "question", "idle", [], new AbortController().signal);
    expect(relay).toHaveBeenCalledTimes(2);
    expect(response?.intent).toBe("chat");
  });
});
