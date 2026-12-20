import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick, reactive, ref } from "vue";
import type { WebServiceChange, WebServiceRecord } from "@/api/webServices";
const host = vi.hoisted(() => ({ list: vi.fn(), open: vi.fn() }));
vi.mock("@/api/client", () => ({ api: { webServices: host.list, openWebService: host.open } }));
vi.mock("@/i18n", () => ({ gt: (key: string) => key }));
import { useWebServices } from "./useWebServices";
import { useWebServiceLinkReveal, type WebServiceRevealHandle } from "./useWebServiceLinkReveal";

const record = (): WebServiceRecord => ({ service_id: "ws_one", name: "counter", generation: 1, revision: 1, state: "ready", profile: "python-web", project_root: "app", lease_expires_at: new Date(Date.now() + 7200000).toISOString() });
const link = { present: true, sessionId: "target", serviceId: "ws_one" };
const scopes: ReturnType<typeof effectScope>[] = [];
function deferred<T>() { let resolve!: (value: T) => void; const promise = new Promise<T>(r => { resolve = r; }); return { promise, resolve }; }
async function flush() { for (let i = 0; i < 18; i++) { await Promise.resolve(); await nextTick(); } }
function mount(panelInitiallyReady = false) {
  const scope = effectScope(); scopes.push(scope);
  const panel = reactive({ sessionId: panelInitiallyReady ? "target" : null as string | null, enabled: panelInitiallyReady, connected: true, change: null as WebServiceChange | null });
  // Match the real panel's context builder: reading one context field also
  // tracks change/connected, which must not reset the owner scope.
  const state = scope.run(() => useWebServices(() => ({ sessionId: panel.sessionId, enabled: panel.enabled, connected: panel.connected, change: panel.change })))!;
  /** What the panel showed: the service, or "" when it is not there. */
  const shown = ref<string | null>(null);
  const widget: WebServiceRevealHandle = { readyFor: state.readyFor, reveal: vi.fn(async (id: string, sid?: string) => { const found = await state.find(id, sid); if (sid === panel.sessionId) shown.value = found?.service_id ?? ""; return found; }) };
  const parent = reactive({ sessionId: "target", displaySessionId: "target", switching: false, widget: null as WebServiceRevealHandle | null });
  const revealed = scope.run(() => useWebServiceLinkReveal(link, () => parent))!;
  return { panel, state, parent, widget, revealed, shown };
}
beforeEach(() => { vi.useFakeTimers(); host.list.mockReset().mockResolvedValue({ services: [record()] }); host.open.mockReset(); });
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); vi.useRealTimers(); });
describe("a link to a service, across a late stream and list", () => {
  it("waits for the panel's context and the owner's list before the link is used up", async () => {
    const list = deferred<{ services: WebServiceRecord[] }>(); host.list.mockReturnValueOnce(list.promise);
    const { panel, parent, widget, revealed, shown } = mount();
    parent.widget = widget; await flush();
    expect(widget.reveal).not.toHaveBeenCalled(); expect(revealed.value).toBe(false);
    // The conversation was on the page first; the panel learns of it later.
    panel.sessionId = "target"; panel.enabled = true; await flush();
    expect(widget.reveal).toHaveBeenCalledOnce(); expect(revealed.value).toBe(false); expect(shown.value).toBeNull();
    panel.change = { sessionId: "target", record: { ...record(), revision: 2 } }; await flush();
    expect(widget.reveal).toHaveBeenCalledOnce(); expect(revealed.value).toBe(false);
    list.resolve({ services: [record()] }); await flush();
    expect(shown.value).toBe("ws_one"); expect(revealed.value).toBe(true);
    expect(host.list).toHaveBeenCalledExactlyOnceWith("target", expect.any(AbortSignal)); expect(host.open).not.toHaveBeenCalled();
  });
  it("shows it once, whatever the stream brings afterwards", async () => {
    const { panel, state, parent, widget, revealed, shown } = mount(true); parent.widget = widget; await flush();
    expect(revealed.value).toBe(true); expect(shown.value).toBe("ws_one");
    panel.change = { sessionId: "target", record: { ...record(), revision: 2 } }; await flush();
    panel.connected = false; await flush(); panel.connected = true; await flush();
    expect(revealed.value).toBe(true); expect(state.records.value[0]?.revision).toBe(2);
    expect(widget.reveal).toHaveBeenCalledOnce(); expect(host.open).not.toHaveBeenCalled();
  });
  it("does not use the link up when the same panel's context resets while it is being shown", async () => {
    const first = deferred<{ services: WebServiceRecord[] }>(), restored = deferred<{ services: WebServiceRecord[] }>();
    host.list.mockReturnValueOnce(first.promise).mockReturnValueOnce(restored.promise);
    const { panel, parent, widget, revealed } = mount(true); parent.widget = widget; await flush();
    expect(widget.reveal).toHaveBeenCalledOnce();
    parent.switching = true; panel.enabled = false; await flush();
    parent.switching = false; panel.enabled = true; await flush();
    first.resolve({ services: [record()] }); await flush();
    expect(revealed.value).toBe(false);
    restored.resolve({ services: [record()] }); await flush();
    expect(widget.reveal).toHaveBeenCalledTimes(2); expect(revealed.value).toBe(true);
    expect(host.open).not.toHaveBeenCalled();
  });
  it("does not show anything in another conversation when a late answer arrives", async () => {
    const first = deferred<{ services: WebServiceRecord[] }>(); host.list.mockReturnValueOnce(first.promise).mockResolvedValue({ services: [] });
    const { panel, state, parent, widget, revealed, shown } = mount(true); parent.widget = widget; await flush();
    parent.sessionId = "other"; parent.displaySessionId = "other"; panel.sessionId = "other"; await flush();
    first.resolve({ services: [record()] }); await flush();
    expect(revealed.value).toBe(false); expect(shown.value).toBeNull(); expect(state.records.value).toEqual([]); expect(host.open).not.toHaveBeenCalled();
  });
  it("is used up, too, by a service that is not there", async () => {
    host.list.mockResolvedValue({ services: [] });
    const { parent, widget, revealed, shown } = mount(true); await flush(); parent.widget = widget; await flush();
    expect(revealed.value).toBe(true); expect(shown.value).toBe(""); expect(host.open).not.toHaveBeenCalled();
  });
});
