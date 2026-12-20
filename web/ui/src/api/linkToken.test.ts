import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";

// The key in the address bar (ui-details 43): it is read once, kept for the
// tab, and leaves the address as soon as the server has accepted it. client.ts
// reads the address at import time, so every case loads a fresh copy after
// installing its own location, storage, history and fetch.

interface Reply { ok: boolean; status: number; body?: string }

async function boot(opts: { pathname?: string; search?: string; hash?: string; stored?: string | null; noted?: boolean; replies?: Record<string, Reply> } = {}) {
  vi.resetModules();
  const pathname = opts.pathname ?? "/manage";
  const location = { pathname, search: opts.search ?? "", hash: opts.hash ?? "", href: "" };
  const sync = () => { location.href = `https://pogo.example${location.pathname}${location.search}${location.hash}`; };
  sync();
  const stored = new Map<string, string>(opts.stored ? [["pogo-token", opts.stored]] : []);
  if (opts.noted) stored.set("pogo:signed-in", "1");
  const sessionStorage = {
    getItem: vi.fn((key: string) => stored.get(key) ?? null),
    setItem: vi.fn((key: string, value: string) => { stored.set(key, value); }),
    removeItem: vi.fn((key: string) => { stored.delete(key); }),
  };
  const history = {
    state: { kept: true } as unknown,
    replaceState: vi.fn((_state: unknown, _title: string, to: string) => {
      const url = new URL(to, location.href);
      location.pathname = url.pathname; location.search = url.search; location.hash = url.hash;
      sync();
    }),
  };
  // What the page was told, in order — and, apart from it, each time the
  // app's root heard whether this page is signed in.
  const events: string[] = [];
  const signals: boolean[] = [];
  const win = {
    addEventListener: vi.fn(), removeEventListener: vi.fn(),
    dispatchEvent: vi.fn((event: Event) => {
      if (event.type === "pogo:signed-in") signals.push((event as CustomEvent<{ signedIn: boolean }>).detail.signedIn);
      else events.push(event.type);
      return true;
    }),
  };
  const replies = opts.replies ?? {};
  const fetchMock = vi.fn(async (input: unknown, init?: { headers?: Record<string, string> }) => {
    const reply = replies[String(input).split("?")[0]!] ?? { ok: true, status: 200, body: "{}" };
    return { ok: reply.ok, status: reply.status, text: async () => reply.body ?? "", headers: init?.headers };
  });
  vi.stubGlobal("window", win);
  vi.stubGlobal("location", location);
  vi.stubGlobal("sessionStorage", sessionStorage);
  vi.stubGlobal("history", history);
  vi.stubGlobal("fetch", fetchMock);
  const client = await import("./client");
  return { client, location, sessionStorage, history, events, signals, fetchMock, stored };
}

// Every case loads a fresh copy of the modules under test. The first load also
// pays for transforming them, which on a loaded machine can take longer than a
// case is given; it is done once here, with room, and the cases get more time.
vi.setConfig({ testTimeout: 20_000 });
beforeAll(async () => {
  await import("./client");
  vi.resetModules();
}, 60_000);

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.resetModules();
});

describe("a link that carries the key", () => {
  it("keeps the key for the tab and leaves the address alone until the server has said yes", async () => {
    const h = await boot({ search: "?token=k-123&agent=a1" });
    expect(h.client.token).toBe("k-123");
    expect(h.client.tokenFromLink).toBe(true);
    expect(h.stored.get("pogo-token")).toBe("k-123");
    expect(h.client.wasSignedIn()).toBe(false);
    expect(h.history.replaceState).not.toHaveBeenCalled();
    expect(h.location.search).toBe("?token=k-123&agent=a1");
  });

  it("takes the key out of the address after the first gated call succeeds, and keeps everything else", async () => {
    const h = await boot({ search: "?token=k-123&agent=a1", hash: "#notes" });
    await h.client.api.models();
    expect(h.location.search).toBe("?agent=a1");
    expect(h.location.hash).toBe("#notes");
    expect(h.location.pathname).toBe("/manage");
    expect(h.client.wasSignedIn()).toBe(true);
    // In place: the entry is rewritten with its state, nothing is pushed.
    expect(h.history.replaceState).toHaveBeenCalledTimes(1);
    expect(h.history.replaceState.mock.calls[0]![0]).toEqual({ kept: true });
    // App.vue re-reads the address, or its next redirect would write the key back.
    expect(h.events).toEqual(["pogo:studio-navigation"]);
    // The request itself still carried the key, and so does the next one.
    expect(h.fetchMock.mock.calls[0]![1]!.headers).toMatchObject({ Authorization: "Bearer k-123" });
    await h.client.api.models();
    expect(h.history.replaceState).toHaveBeenCalledTimes(1);
    expect(h.client.authHeaders()).toEqual({ Authorization: "Bearer k-123" });
  });

  it("does not take a public answer for the server accepting the key", async () => {
    const h = await boot({ search: "?token=k-123" });
    await h.client.api.authStatus();
    expect(h.client.wasSignedIn()).toBe(false);
    expect(h.location.search).toBe("?token=k-123");
    expect(h.history.replaceState).not.toHaveBeenCalled();
  });

  it("leaves a refused key where it is, so the gate can say which key it was", async () => {
    const h = await boot({ search: "?token=old", replies: { "/api/models": { ok: false, status: 401, body: "unauthorized" } } });
    await expect(h.client.api.models()).rejects.toMatchObject({ status: 401 });
    expect(h.client.tokenFromLink).toBe(true);
    expect(h.client.wasSignedIn()).toBe(false);
    expect(h.location.search).toBe("?token=old");
  });
});

describe("a key typed at the gate", () => {
  it("is stored for the tab and never written into the address", async () => {
    const h = await boot({ pathname: "/a/ag_1", search: "?session=s1" });
    expect(h.client.token).toBe("");
    expect(h.client.tokenFromLink).toBe(false);
    h.client.setToken("typed-key");
    expect(h.stored.get("pogo-token")).toBe("typed-key");
    expect(h.location.search).toBe("?session=s1");
    expect(h.history.replaceState).not.toHaveBeenCalled();
  });

  it("replaces a refused link key and takes that one out of the address", async () => {
    const h = await boot({ search: "?token=old&session=s1" });
    h.client.setToken("new-key");
    expect(h.stored.get("pogo-token")).toBe("new-key");
    expect(h.location.search).toBe("?session=s1");
  });

  it("is read back from the tab's storage on the next load", async () => {
    const h = await boot({ stored: "typed-key" });
    expect(h.client.token).toBe("typed-key");
    expect(h.client.tokenFromLink).toBe(false);
    expect(h.client.authHeaders()).toEqual({ Authorization: "Bearer typed-key" });
  });

  it("signing out empties the stored key and the address", async () => {
    const h = await boot({ search: "?token=k-123" });
    h.client.setToken("");
    expect(h.stored.get("pogo-token")).toBe("");
    expect(h.location.search).toBe("");
  });
});

// The tab's own note that the server took its sign-in (ui-details 43): what a
// reload reads to paint its frame at once, and what the app's root waits for
// before it asks for anything only a signed-in page may have.
describe("the tab's note that it is signed in", () => {
  it("is written, and the app's root told, the first time the server takes the sign-in", async () => {
    const h = await boot({ stored: "k" });
    expect(h.client.signedInBefore()).toBe(false);
    expect(h.signals).toEqual([]);
    await h.client.api.models();
    expect(h.stored.get("pogo:signed-in")).toBe("1");
    expect(h.client.signedInBefore()).toBe(true);
    expect(h.signals).toEqual([true]);
    // Once: every later call is not news.
    await h.client.api.models();
    await h.client.api.skills();
    expect(h.signals).toEqual([true]);
  });

  it("is not written for an answer anyone may have, nor for a refusal", async () => {
    const h = await boot({ stored: "old", replies: { "/api/models": { ok: false, status: 401, body: "unauthorized" } } });
    await h.client.api.authStatus();
    await expect(h.client.api.models()).rejects.toMatchObject({ status: 401 });
    expect(h.stored.has("pogo:signed-in")).toBe(false);
    expect(h.client.signedInBefore()).toBe(false);
    expect(h.signals).toEqual([]);
  });

  it("is what the next load of the tab reads, before the server has said anything", async () => {
    const h = await boot({ stored: "k", noted: true });
    expect(h.client.signedInBefore()).toBe(true);
    expect(h.fetchMock).not.toHaveBeenCalled();
    // The server is still asked; its yes is told to the root like any first one.
    await h.client.api.models();
    expect(h.signals).toEqual([true]);
  });

  it("goes when the sign-in is found gone, and the root hears that too", async () => {
    const h = await boot({ stored: "k", noted: true });
    h.client.forgetSignedIn();
    expect(h.stored.has("pogo:signed-in")).toBe(false);
    expect(h.client.signedInBefore()).toBe(false);
    expect(h.signals).toEqual([false]);
  });

  it("comes back when the page signs in again without a reload", async () => {
    // The account form on the landing page signs in in place.
    const h = await boot();
    await h.client.api.models();
    h.client.forgetSignedIn();
    expect(h.signals).toEqual([true, false]);
    await h.client.api.models();
    expect(h.stored.get("pogo:signed-in")).toBe("1");
    expect(h.signals).toEqual([true, false, true]);
    // The key left the address once; signing in again does not rewrite it.
    expect(h.client.wasSignedIn()).toBe(true);
  });

  it("goes with the key on sign-out", async () => {
    const h = await boot({ stored: "k" });
    await h.client.api.models();
    h.client.setToken("");
    expect(h.stored.has("pogo:signed-in")).toBe(false);
    expect(h.signals).toEqual([true, false]);
  });

  it("stays when a new key is typed: the reload that follows asks the server", async () => {
    const h = await boot({ stored: "k", noted: true });
    h.client.setToken("another-key");
    expect(h.client.signedInBefore()).toBe(true);
    expect(h.signals).toEqual([]);
  });

  it("does without storage that cannot be written", async () => {
    const h = await boot({ stored: "k" });
    h.sessionStorage.setItem.mockImplementation((key: string) => { if (key === "pogo:signed-in") throw new Error("quota"); });
    await h.client.api.models();
    expect(h.client.signedInBefore()).toBe(false);
    // The root is told all the same: this load is signed in.
    expect(h.signals).toEqual([true]);
  });
});

describe("a sign-in that stops working halfway", () => {
  const flush = async () => { for (let i = 0; i < 20; i++) await Promise.resolve(); };

  it("is told apart from one that never worked", async () => {
    const h = await boot({ stored: "k" });
    expect(h.client.wasSignedIn()).toBe(false);
    await h.client.api.models();
    expect(h.client.wasSignedIn()).toBe(true);
  });

  it("is announced once the call every signed-in caller may make is refused too", async () => {
    const replies: Record<string, Reply> = {};
    const h = await boot({ stored: "k", replies });
    await h.client.api.models();
    replies["/api/models"] = { ok: false, status: 401, body: "unauthorized" };
    replies["/api/skills"] = { ok: false, status: 401, body: "unauthorized" };
    await expect(h.client.api.skills()).rejects.toMatchObject({ status: 401 });
    await flush();
    expect(h.events).toEqual(["pogo:auth-expired"]);
    // And the tab stops vouching for itself: a reload asks before it paints,
    // and the app's root stops asking on its own.
    expect(h.stored.has("pogo:signed-in")).toBe(false);
    expect(h.signals).toEqual([true, false]);
  });

  it("is not announced for an endpoint that says 401 for a reason of its own", async () => {
    const replies: Record<string, Reply> = {};
    const h = await boot({ stored: "k", replies });
    await h.client.api.models();
    // A wrong current password: the sign-in itself is fine.
    replies["/api/auth/password"] = { ok: false, status: 401, body: "invalid credentials" };
    await expect(h.client.api.changePassword({ current: "x", next: "y" })).rejects.toMatchObject({ status: 401 });
    await flush();
    expect(h.events).toEqual([]);
    expect(h.stored.get("pogo:signed-in")).toBe("1");
    expect(h.signals).toEqual([true]);
    expect(h.fetchMock.mock.calls.map((call) => String(call[0]))).toEqual(["/api/models", "/api/auth/password", "/api/models"]);
  });

  it("is not announced on a page that was never signed in: that is the gate's first look", async () => {
    const h = await boot({ stored: "old", replies: { "/api/models": { ok: false, status: 401, body: "unauthorized" } } });
    await expect(h.client.api.models()).rejects.toMatchObject({ status: 401 });
    await flush();
    expect(h.events).toEqual([]);
    expect(h.fetchMock).toHaveBeenCalledTimes(1);
  });

  it("asks once while an answer is on its way, however many calls were refused", async () => {
    const replies: Record<string, Reply> = {};
    const h = await boot({ stored: "k", replies });
    await h.client.api.models();
    replies["/api/models"] = { ok: false, status: 401, body: "unauthorized" };
    replies["/api/skills"] = { ok: false, status: 401, body: "unauthorized" };
    await Promise.allSettled([h.client.api.skills(), h.client.api.skills(), h.client.api.skills()]);
    await flush();
    expect(h.events).toEqual(["pogo:auth-expired"]);
    expect(h.fetchMock.mock.calls.filter((call) => String(call[0]) === "/api/models")).toHaveLength(2);
  });
});
