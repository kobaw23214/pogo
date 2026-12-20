import { afterEach, describe, expect, it, vi } from "vitest";
import { api, computerApi, setRoomContext } from "./client";

afterEach(() => {
  vi.unstubAllGlobals();
  setRoomContext(null);
});

describe("the initiating tab’s computer ticket", () => {
  it("passes the authenticated preview stream through without buffering it or arming a task", async () => {
    const body = new ReadableStream<Uint8Array>();
    const fetch = vi.fn().mockResolvedValueOnce(new Response(body, { headers: { "Content-Type": "application/octet-stream" } }))
      .mockResolvedValueOnce(new Response("login screen", { headers: { "Content-Type": "text/html" } }))
      .mockResolvedValueOnce(Response.json({ error: "unavailable" }, { status: 409 }));
    vi.stubGlobal("fetch", fetch);
    const signal = new AbortController().signal;
    const options = { agent: "current", quality: 2, fps: 5 } as const;
    expect(await computerApi.preview("pc/1", options, signal)).toBe(body);
    expect(fetch).toHaveBeenCalledOnce();
    expect(fetch).toHaveBeenCalledWith("/api/computers/pc%2F1/preview", expect.objectContaining({
      method: "POST", signal, redirect: "error", cache: "no-store",
      headers: expect.objectContaining({ "Content-Type": "application/json" }),
      body: JSON.stringify(options),
    }));
    await expect(computerApi.preview("pc", options, signal)).rejects.toThrow("Unexpected desktop stream");
    await expect(computerApi.preview("pc", options, signal)).rejects.toMatchObject({ status: 409 });
  });

  it("is a header on exactly one direct /messages request and never in user content", async () => {
    const fetch = vi.fn().mockImplementation(() => Promise.resolve(Response.json({ run_id: "r1" })));
    vi.stubGlobal("fetch", fetch);
    await api.send("s1", "task", [], "client1", [], "top", false, "opaque");
    await api.send("s1", "unrelated");
    const [path, options] = fetch.mock.calls[0];
    expect(path).toBe("/api/sessions/s1/messages");
    expect(options).toMatchObject({ method: "POST", redirect: "error", cache: "no-store", headers: { "X-Pogo-Computer": "opaque" } });
    expect(options.body).not.toContain("opaque");
    expect(fetch.mock.calls[1][1].headers).not.toHaveProperty("X-Pogo-Computer");
    expect(() => api.send("s1", "retry", [], "", [], "top", true, "opaque")).toThrow();
    setRoomContext("room");
    expect(() => api.send("s1", "chat", [], "", [], "top", false, "opaque")).toThrow();
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it("keeps application discovery device-scoped and sends names only in the selection body", async () => {
    const snapshot = { apps: [{ name: "Front", active: true }, { name: "Other", active: false }], truncated: false };
    const fetch = vi.fn().mockResolvedValueOnce(Response.json(snapshot)).mockResolvedValueOnce(Response.json({ ticket: "t" }));
    vi.stubGlobal("fetch", fetch);
    const signal = new AbortController().signal;
    expect(await computerApi.apps("pc/one", signal)).toEqual(snapshot);
    expect(fetch).toHaveBeenLastCalledWith("/api/computers/pc%2Fone/apps", expect.objectContaining({
      method: "GET", redirect: "error", cache: "no-store", signal, body: undefined,
    }));
    const consent = { device: "pc/one", control: true, visual: true, realtime: true, apps: ["Front", "Other"] };
    await computerApi.select("s1", consent);
    expect(fetch).toHaveBeenLastCalledWith("/api/sessions/s1/computer-selection", expect.objectContaining({
      method: "POST", redirect: "error", cache: "no-store", body: JSON.stringify(consent),
    }));
  });

  it("queries only the active session’s vision policy and scopes the override to the ticket", async () => {
    const policy = { current: "chat", models: [{ id: "fast", provider: "test" }] };
    const fetch = vi.fn().mockResolvedValueOnce(Response.json(policy)).mockResolvedValueOnce(Response.json({ ticket: "t" }));
    vi.stubGlobal("fetch", fetch);
    const signal = new AbortController().signal;
    expect(await computerApi.models("s/1", signal)).toEqual(policy);
    expect(fetch).toHaveBeenLastCalledWith("/api/sessions/s%2F1/computer-models", expect.objectContaining({
      method: "GET", redirect: "error", cache: "no-store", signal, body: undefined,
    }));
    const body = { device: "pc", control: false, visual: true, realtime: true, vision_model: "fast", continuous: true, desktop_fusion: true, desktop_overview: true };
    await computerApi.select("s/1", body);
    expect(fetch).toHaveBeenLastCalledWith("/api/sessions/s%2F1/computer-selection", expect.objectContaining({
      method: "POST", redirect: "error", cache: "no-store", body: JSON.stringify(body),
    }));
  });

  it("refreshes receipts without resending actions or requesting control", async () => {
    const fetch = vi.fn().mockResolvedValue(Response.json({ pending_actions: 1 }));
    vi.stubGlobal("fetch", fetch);
    expect(await computerApi.reconcile("pc_1")).toEqual({ pending_actions: 1 });
    expect(fetch).toHaveBeenCalledOnce();
    expect(fetch).toHaveBeenCalledWith("/api/computers/pc_1/reconcile", expect.objectContaining({
      method: "POST", redirect: "error", cache: "no-store", body: "{}",
    }));
  });

  it("binds live changes to the ticket and revision, outside the chat and URL", async () => {
    const fetch = vi.fn().mockImplementation(() => Promise.resolve(Response.json({ device: "pc", state: "paused", revision: 4 })));
    vi.stubGlobal("fetch", fetch);
    const signal = new AbortController().signal;
    for (const action of ["pause", "steer", "resume"] as const) {
      const change = action === "steer" ? { action, text: "先别保存" } : { action };
      await computerApi.control("new/task", "private-ticket", 3, change, signal);
      expect(fetch).toHaveBeenLastCalledWith("/api/sessions/new%2Ftask/computer-control", expect.objectContaining({
        method: "POST", redirect: "error", cache: "no-store", signal,
        body: JSON.stringify({ ticket: "private-ticket", revision: 3, ...change }),
      }));
    }
    expect(fetch).toHaveBeenCalledTimes(3);
  });

  it("keeps codes and tickets out of URLs and requests a stop during navigation", async () => {
    const fetch = vi.fn().mockImplementation(() => Promise.resolve(Response.json({ ok: true })));
    vi.stubGlobal("fetch", fetch);
    await computerApi.list();
    await computerApi.approve({ user_code: "A1B2C3D4", fingerprint: "123456789abc", alias: "PC" });
    await computerApi.select("s1", { device: "dev_a", control: true, visual: false });
    await computerApi.presence("s1", "ticket", new AbortController().signal);
    await computerApi.stop("s1", "ticket");
    await computerApi.forget("dev_a");
    expect(fetch.mock.calls.map(([path, o]) => [path, o.method])).toEqual([
      ["/api/computers", "GET"], ["/api/computers/pairings/approve", "POST"],
      ["/api/sessions/s1/computer-selection", "POST"], ["/api/sessions/s1/computer-presence", "POST"],
      ["/api/sessions/s1/computer-stop", "POST"], ["/api/computers/dev_a", "DELETE"],
    ]);
    for (const [, options] of fetch.mock.calls) expect(options).toMatchObject({ redirect: "error", cache: "no-store" });
    expect(fetch.mock.calls[4][1]).toMatchObject({ keepalive: true, body: JSON.stringify({ ticket: "ticket" }) });
  });
});
