import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// The routes of what a standing service may reach outside (web/web_egress.go): a service's own log for its owner,
// and the administrator's switch, list, decisions and logs.
const fetchResponse = vi.fn();
let egress: typeof import("./webEgress");
const answer = (body: unknown, status = 200) => async () => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
beforeEach(async () => {
  vi.resetModules(); fetchResponse.mockReset().mockImplementation(answer({}));
  vi.stubGlobal("location", { origin: "http://pogo.test", href: "http://pogo.test/", search: "", pathname: "/" });
  vi.stubGlobal("sessionStorage", { getItem: () => "test-host-token", setItem() {} });
  vi.stubGlobal("fetch", fetchResponse); egress = await import("./webEgress");
});
afterEach(() => vi.unstubAllGlobals());
const asked = (n = 0) => ({ path: fetchResponse.mock.calls[n]![0] as string, method: fetchResponse.mock.calls[n]![1].method as string, body: fetchResponse.mock.calls[n]![1].body as string | undefined });
const summary = { since: "2026-11-24T02:00:00Z", allowed: 0, denied: 0, bytes_out: 0, bytes_in: 0 };

describe("what a service may reach outside, over the wire", () => {
  it("reads a service's last two hundred lines, by its unit for its owner and by its service for an administrator", async () => {
    fetchResponse.mockImplementation(answer({ available: true, entries: null, summary }));
    expect((await egress.webEgressApi.unitLog("unit/1")).entries).toEqual([]);
    expect(asked()).toEqual({ path: "/api/web-units/unit%2F1/egress/log?limit=200", method: "GET", body: undefined });
    await egress.webEgressApi.serviceLog("ws_1");
    expect(asked(1)).toEqual({ path: "/api/web-services/egress/services/ws_1/log?limit=200", method: "GET", body: undefined });
  });

  it("reads and turns the main switch, with every list there", async () => {
    fetchResponse.mockImplementation(answer({ available: true, gateway: "ok", enabled: false, services: [{ service_id: "ws_1", name: "Orders", requested: null, unreadable: null, pending: null, approved: null, running: null }] }));
    const state = await egress.webEgressApi.admin();
    expect(asked()).toEqual({ path: "/api/web-services/egress", method: "GET", body: undefined });
    expect([state.services[0]!.requested, state.services[0]!.unreadable, state.services[0]!.pending]).toEqual([[], [], []]);
    fetchResponse.mockImplementation(answer({ enabled: true, restarted: 2, failed: null }));
    expect(await egress.webEgressApi.setEnabled(true)).toEqual({ enabled: true, restarted: 2, failed: [] });
    expect(asked(1)).toEqual({ path: "/api/web-services/egress", method: "PUT", body: JSON.stringify({ enabled: true }) });
  });

  it("decides for one service, the ports of this machine with it, and hands on the lines a list or the ports were refused for", async () => {
    await egress.webEgressApi.setService("ws/1", { mode: "list", entries: ["api.example.com:443"], host_ports: ["9100"], restart: true });
    expect(asked()).toEqual({ path: "/api/web-services/egress/services/ws%2F1", method: "PUT", body: JSON.stringify({ mode: "list", entries: ["api.example.com:443"], host_ports: ["9100"], restart: true }) });
    const problems = [
      { line: 1, text: "https://api.example.com", code: "ENTRY_SCHEME", message: "write the name and the port", suggestion: "api.example.com:443" },
      { line: 1, text: "19770", code: "HOST_PORT_PLATFORM", message: "19770 is a port of the platform", field: "host_ports" },
    ];
    fetchResponse.mockImplementation(answer({ error: "EGRESS_INVALID: write the name and the port", code: "EGRESS_INVALID", details: { problems } }, 422));
    const refused = await egress.webEgressApi.setService("ws_1", { mode: "list", entries: ["https://api.example.com"], host_ports: ["19770"], restart: false }).catch((cause: unknown) => cause);
    expect(egress.egressProblems(refused)).toEqual(problems);
    fetchResponse.mockImplementation(answer({ error: "no", code: "FEATURE_UNAVAILABLE" }, 409));
    expect(egress.egressProblems(await egress.webEgressApi.setService("ws_1", { mode: "open", entries: [], host_ports: [], restart: false }).catch((cause: unknown) => cause))).toBeNull();
  });

  it("fills in what a service's page leaves out", () => {
    const view = egress.listedView({ service_id: "ws_1", available: true, enabled: true, approved: null, running: null, restart_required: false, can_approve: false } as unknown as import("./webEgress").EgressView);
    expect([view.requested, view.unreadable, view.pending]).toEqual([[], [], []]);
  });
});
