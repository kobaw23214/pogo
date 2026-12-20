import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { createSSRApp, ref } from "vue";
import { renderToString } from "vue/server-renderer";
import type { StudioEntryApi } from "./useStudioEntry";

// The chat page's gate (ui-details 43). The page asks who is signed in before
// anything else — the one question anyone may ask — and when the answer is
// "nobody" it stops at its gate, having asked for nothing the server would
// refuse. client.ts reads the tab's key at import time, so every case loads a
// fresh copy over its own location and storage.

async function entry(opts: { key?: string; noted?: boolean; studio?: boolean } = {}) {
  vi.resetModules();
  const stored = new Map<string, string>(opts.key ? [["pogo-token", opts.key]] : []);
  if (opts.noted) stored.set("pogo:signed-in", "1");
  const signals: boolean[] = [];
  vi.stubGlobal("location", { pathname: "/manage/agents/a1/chat", search: "", hash: "", href: "https://pogo.example/manage/agents/a1/chat" });
  vi.stubGlobal("sessionStorage", {
    getItem: (key: string) => stored.get(key) ?? null,
    setItem: (key: string, value: string) => { stored.set(key, value); },
    removeItem: (key: string) => { stored.delete(key); },
  });
  const listeners = new Map<string, (event: Event) => void>();
  vi.stubGlobal("window", {
    addEventListener: vi.fn((type: string, fn: (event: Event) => void) => { listeners.set(type, fn); }),
    removeEventListener: vi.fn(),
    dispatchEvent: vi.fn((event: Event) => {
      if (event.type === "pogo:signed-in") signals.push((event as CustomEvent<{ signedIn: boolean }>).detail.signedIn);
      return true;
    }),
  });
  const fetchMock = vi.fn();
  vi.stubGlobal("fetch", fetchMock);
  const { useStudioEntry } = await import("./useStudioEntry");
  const client = await import("@/api/client");
  const page = {
    isStudio: opts.studio ?? true,
    current: ref<string | null>(null),
    stream: { displaySessionId: ref<string | null>(null), switching: ref(false) },
    studioAgent: ref(null),
    delegatedUiError: ref(null),
    studioAgentId: "a1",
    viewClosed: ref(false),
    studioError: ref(""),
    t: (key: string) => key,
    managedChat: true,
    currentRoomBrief: ref(null),
  };
  let api!: StudioEntryApi;
  // Inside a component, as on the page: the composable registers an unmount hook.
  await renderToString(createSSRApp({ setup() { api = useStudioEntry(page as never); return () => null; } }));
  /** Any call found the sign-in gone, and a second request confirmed it (api/client.ts). */
  const lapse = () => listeners.get("pogo:auth-expired")!(new Event("pogo:auth-expired"));
  return { api, client, stored, signals, fetchMock, lapse };
}

// Every case loads a fresh copy of the modules under test. The first load also
// pays for transforming them, which on a loaded machine can take longer than a
// case is given; it is done once here, with room, and the cases get more time.
vi.setConfig({ testTimeout: 20_000 });
beforeAll(async () => {
  await import("./useStudioEntry");
  vi.resetModules();
}, 60_000);

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.resetModules();
});

const nobody = { user: "", admin: false };

describe("the chat page, once the server has said who is signed in", () => {
  it("shows no gate while the answer is on its way", async () => {
    const { api } = await entry();
    expect(api.authMode.value).toBeNull();
    expect(api.gated.value).toBe(false);
  });

  it("stops at the gate when accounts exist and nobody is signed in, without asking for anything else", async () => {
    const { api, fetchMock } = await entry();
    api.adoptAuthStatus({ mode: "password", password: true, ...nobody });
    expect(api.authMode.value).toBe("password");
    expect(api.authPassword.value).toBe(true);
    expect(api.gated.value).toBe(true);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("goes on when an account is signed in", async () => {
    const { api } = await entry();
    api.adoptAuthStatus({ mode: "password", password: true, user: "alice", admin: false });
    expect(api.gated.value).toBe(false);
    expect(api.tokenRejected.value).toBe(false);
    expect(api.isAdmin.value).toBe(false);
  });

  it("goes on when the page holds the operator's key", async () => {
    const { api, client } = await entry({ key: "k" });
    expect(client.token).toBe("k");
    api.adoptAuthStatus({ mode: "token", password: false, user: "", admin: true });
    expect(api.gated.value).toBe(false);
    expect(api.tokenRejected.value).toBe(false);
    expect(api.isAdmin.value).toBe(true);
  });

  it("stops at the gate when the key it holds is not taken, and the gate can say a key was refused", async () => {
    const { api, client, fetchMock } = await entry({ key: "a-key-that-stopped-working" });
    api.adoptAuthStatus({ mode: "token", password: false, ...nobody });
    expect(api.gated.value).toBe(true);
    // AgentView hands the gate "rejected" when a refusal met a key.
    expect(api.tokenRejected.value && !!client.token).toBe(true);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("stops at the gate without a key, and has no key to call refused", async () => {
    const { api, client } = await entry();
    api.adoptAuthStatus({ mode: "token", password: false, ...nobody });
    expect(api.gated.value).toBe(true);
    expect(client.token).toBe("");
  });

  it("takes back the tab's note that it was signed in, so the app's root stops asking on its own", async () => {
    const { api, client, stored, signals } = await entry({ key: "k", noted: true });
    expect(client.signedInBefore()).toBe(true);
    api.adoptAuthStatus({ mode: "token", password: false, ...nobody });
    expect(stored.has("pogo:signed-in")).toBe(false);
    expect(client.signedInBefore()).toBe(false);
    expect(signals).toEqual([false]);
  });

  // What the page asks for on its own — its activity poll, the refresh when
  // the window comes back into view — waits on this.
  it("counts as entered only once the server has answered and the page was let in", async () => {
    const waiting = await entry({ key: "k" });
    expect(waiting.api.entered.value).toBe(false);
    waiting.api.adoptAuthStatus({ mode: "token", password: false, user: "", admin: true });
    expect(waiting.api.entered.value).toBe(true);

    const visitor = await entry();
    visitor.api.adoptAuthStatus({ mode: "password", password: true, ...nobody });
    expect(visitor.api.entered.value).toBe(false);

    const refused = await entry({ key: "old" });
    refused.api.adoptAuthStatus({ mode: "token", password: false, ...nobody });
    expect(refused.api.entered.value).toBe(false);
  });

  it("is no longer entered while a lapsed sign-in is being asked for again", async () => {
    const { api, lapse } = await entry({ key: "k" });
    api.adoptAuthStatus({ mode: "token", password: false, user: "", admin: true });
    expect(api.entered.value).toBe(true);
    lapse();
    expect(api.gated.value).toBe(true);
    expect(api.entered.value).toBe(false);
  });

  it("leaves the note alone on a page that is signed in", async () => {
    const { api, stored, signals } = await entry({ key: "k", noted: true });
    api.adoptAuthStatus({ mode: "token", password: false, user: "", admin: true });
    expect(stored.get("pogo:signed-in")).toBe("1");
    expect(signals).toEqual([]);
  });
});
