import { readFileSync } from "node:fs";
import { describe, expect, it, vi } from "vitest";

// public/sw.js (parity list #2): it handles no requests, and a click on a
// notification it showed brings a page of the app back with the conversation
// to open — or, with no page left, opens that conversation's address, never
// an address elsewhere.

type Listener = (event: Record<string, unknown>) => void;
function loadWorker(pages: { id: string; focused?: boolean; postMessage: ReturnType<typeof vi.fn>; focus: ReturnType<typeof vi.fn> }[]) {
  const listeners = new Map<string, Listener>();
  const openWindow = vi.fn(async () => null);
  const self = {
    location: { origin: "https://pogo.example.test" },
    addEventListener: (type: string, fn: Listener) => listeners.set(type, fn),
    skipWaiting: vi.fn(),
    clients: { matchAll: vi.fn(async () => pages), openWindow, claim: vi.fn(async () => {}) },
  };
  const source = readFileSync(new URL("../../public/sw.js", import.meta.url), "utf8");
  new Function("self", source)(self);
  return { listeners, openWindow };
}
async function click(listeners: Map<string, Listener>, data: unknown) {
  let done: Promise<unknown> = Promise.resolve();
  const close = vi.fn();
  listeners.get("notificationclick")!({ notification: { data, close }, waitUntil: (p: Promise<unknown>) => { done = p; } });
  await done;
  return close;
}

describe("the app's service worker", () => {
  it("handles no requests: there is no fetch listener", () => {
    const { listeners } = loadWorker([]);
    expect([...listeners.keys()].sort()).toEqual(["activate", "install", "notificationclick"]);
  });

  it("brings a page forward and tells it which conversation to open", async () => {
    const page = { id: "a", postMessage: vi.fn(), focus: vi.fn(async () => {}) };
    const { listeners, openWindow } = loadWorker([page]);
    const close = await click(listeners, { sessionId: "s1", url: "https://pogo.example.test/manage?c=s1" });
    expect(close).toHaveBeenCalled();
    expect(page.focus).toHaveBeenCalled();
    expect(page.postMessage).toHaveBeenCalledWith({ type: "pogo:notification-open", sessionId: "s1", service: "" });
    expect(openWindow).not.toHaveBeenCalled();
  });

  it("tells the page which Web service to open, for a notice that names no conversation", async () => {
    const page = { id: "a", postMessage: vi.fn(), focus: vi.fn(async () => {}) };
    const { listeners } = loadWorker([page]);
    await click(listeners, { sessionId: "", service: "wu_1", url: "https://pogo.example.test/manage" });
    expect(page.postMessage).toHaveBeenCalledWith({ type: "pogo:notification-open", sessionId: "", service: "wu_1" });
  });

  it("with no page left, opens the conversation's own address — only on this site", async () => {
    const own = loadWorker([]);
    await click(own.listeners, { sessionId: "s1", url: "/manage/agents/ag_1/chat?c=s1" });
    expect(own.openWindow).toHaveBeenCalledWith("https://pogo.example.test/manage/agents/ag_1/chat?c=s1");
    const elsewhere = loadWorker([]);
    await click(elsewhere.listeners, { sessionId: "s1", url: "https://evil.example/phish" });
    await click(elsewhere.listeners, { sessionId: "s1", url: "javascript:alert(1)" });
    expect(elsewhere.openWindow).not.toHaveBeenCalled();
  });
});
