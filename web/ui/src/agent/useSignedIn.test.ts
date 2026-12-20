import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { effectScope } from "vue";

// What the app's root asks for on its own waits for this (ui-details 43,
// e2e's landing-401): a page nobody is signed in on asks for nothing behind
// the gate. client.ts reads the tab's storage, so each case loads a fresh copy.

async function root(opts: { noted?: boolean } = {}) {
  vi.resetModules();
  const stored = new Map<string, string>(opts.noted ? [["pogo:signed-in", "1"]] : []);
  const listeners = new Map<string, Set<(event: Event) => void>>();
  const win = {
    addEventListener: vi.fn((type: string, fn: (event: Event) => void) => { (listeners.get(type) ?? listeners.set(type, new Set()).get(type)!).add(fn); }),
    removeEventListener: vi.fn((type: string, fn: (event: Event) => void) => { listeners.get(type)?.delete(fn); }),
    dispatchEvent: vi.fn((event: Event) => { for (const fn of [...(listeners.get(event.type) ?? [])]) fn(event); return true; }),
  };
  vi.stubGlobal("window", win);
  vi.stubGlobal("location", { pathname: "/manage", search: "", hash: "", href: "https://pogo.example/manage" });
  vi.stubGlobal("history", { state: null, replaceState: vi.fn() });
  vi.stubGlobal("sessionStorage", {
    getItem: (key: string) => stored.get(key) ?? null,
    setItem: (key: string, value: string) => { stored.set(key, value); },
    removeItem: (key: string) => { stored.delete(key); },
  });
  const replies: Record<string, number> = {};
  vi.stubGlobal("fetch", vi.fn(async (input: unknown) => {
    const status = replies[String(input).split("?")[0]!] ?? 200;
    return { ok: status < 400, status, text: async () => (status < 400 ? "{}" : "unauthorized") };
  }));
  const { useSignedIn } = await import("./useSignedIn");
  const client = await import("@/api/client");
  const onSignIn = vi.fn();
  const scope = effectScope();
  const signedIn = scope.run(() => useSignedIn(onSignIn))!;
  return { signedIn, onSignIn, client, scope, listeners, replies, stored };
}

// Every case loads a fresh copy of the modules under test. The first load also
// pays for transforming them, which on a loaded machine can take longer than a
// case is given; it is done once here, with room, and the cases get more time.
vi.setConfig({ testTimeout: 20_000 });
beforeAll(async () => {
  await import("./useSignedIn");
  vi.resetModules();
}, 60_000);

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.resetModules();
});

describe("whether the page is signed in, for what the app's root asks on its own", () => {
  it("is no for a visitor, and stays no while only what anyone may ask is asked", async () => {
    const h = await root();
    expect(h.signedIn.value).toBe(false);
    await h.client.api.authStatus();
    expect(h.signedIn.value).toBe(false);
    expect(h.onSignIn).not.toHaveBeenCalled();
  });

  it("stays no when the server refuses the page", async () => {
    const h = await root();
    h.replies["/api/models"] = 401;
    await expect(h.client.api.models()).rejects.toMatchObject({ status: 401 });
    expect(h.signedIn.value).toBe(false);
    expect(h.onSignIn).not.toHaveBeenCalled();
  });

  it("turns yes the moment the server takes the sign-in, and says so once", async () => {
    const h = await root();
    await h.client.api.models();
    expect(h.signedIn.value).toBe(true);
    expect(h.onSignIn).toHaveBeenCalledTimes(1);
    await h.client.api.models();
    expect(h.onSignIn).toHaveBeenCalledTimes(1);
  });

  it("is yes from the start on a tab whose sign-in was taken before, without announcing it again", async () => {
    const h = await root({ noted: true });
    expect(h.signedIn.value).toBe(true);
    // The root asks on mount in that case; the server's yes is not a change.
    await h.client.api.models();
    expect(h.signedIn.value).toBe(true);
    expect(h.onSignIn).not.toHaveBeenCalled();
  });

  it("turns no when the sign-in is found gone, and yes again after signing in in place", async () => {
    const h = await root({ noted: true });
    h.client.forgetSignedIn();
    expect(h.signedIn.value).toBe(false);
    expect(h.onSignIn).not.toHaveBeenCalled();
    await h.client.api.models();
    expect(h.signedIn.value).toBe(true);
    expect(h.onSignIn).toHaveBeenCalledTimes(1);
  });

  it("turns no on sign-out", async () => {
    const h = await root();
    await h.client.api.models();
    h.client.setToken("");
    expect(h.signedIn.value).toBe(false);
  });

  it("stops listening with the component that asked", async () => {
    const h = await root();
    expect(h.listeners.get("pogo:signed-in")?.size).toBe(1);
    h.scope.stop();
    expect(h.listeners.get("pogo:signed-in")?.size).toBe(0);
    await h.client.api.models();
    expect(h.signedIn.value).toBe(false);
  });
});
