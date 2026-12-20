import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick, reactive } from "vue";
import type { WebServiceRecord } from "@/api/webServices";
import type { UnitList, WebUnit } from "@/api/webUnits";

const host = vi.hoisted(() => ({
  sites: vi.fn(), site: vi.fn(), siteAction: vi.fn(), openSite: vi.fn(),
  list: vi.fn(), get: vi.fn(), remove: vi.fn(), action: vi.fn(), open: vi.fn(), activate: vi.fn(), keep: vi.fn(), move: vi.fn(), workspaceOpen: vi.fn(), announce: vi.fn(),
}));
vi.mock("@/api/client", () => ({ api: { webServices: host.sites, webService: host.site, webServiceAction: host.siteAction, openWebService: host.openSite }, authHeaders: () => ({}), reportRefusal: () => {} }));
vi.mock("@/api/webUnits", async original => ({ ...await original<typeof import("@/api/webUnits")>(), webUnitsApi: { list: host.list, get: host.get, remove: host.remove, action: host.action, open: host.open, activate: host.activate, keep: host.keep, move: host.move, workspaceOpen: host.workspaceOpen } }));
vi.mock("@/agent/announcer", () => ({ announce: host.announce }));
import { setLocale } from "@/i18n";
import { publishActivityNudge } from "@/agent/activityNudges";
import type { PanelContext } from "./useWebServicesPanel";
import { useWebServicesPanel } from "./useWebServicesPanel";
import { aBuild, aSite, aUnit, at, DAY } from "./testing";

await setLocale("zh-CN");
const answer = (units: WebUnit[], extra: Partial<UnitList> = {}): UnitList => ({ units, quota: { current: units.length, limit: 20 }, platform: { ready: true, profiles: [], limits: {} }, ...extra });
const refused = (code: string, status = 409, details?: unknown) => Object.assign(new Error(`${code}: in English`), { status, ...(code ? { code } : {}), details: { details } });
function deferred<T>() { let resolve!: (value: T) => void, reject!: (reason: unknown) => void; const promise = new Promise<T>((r, j) => { resolve = r; reject = j; }); return { promise, resolve, reject }; }
async function flush() { for (let i = 0; i < 14; i++) { await Promise.resolve(); await nextTick(); } }
const scopes: ReturnType<typeof effectScope>[] = [];
function mount(extra: Partial<PanelContext> = {}) {
  const context = reactive<PanelContext>({ agentId: "ag_1", sessionId: "s1", displaySessionId: "s1", switching: false, connected: true, change: null, buildChange: null, open: false, room: false, me: "", admin: false, agentName: "代码讲解", ...extra });
  const events = { show: vi.fn(), showFiles: vi.fn(), openSite: vi.fn(), openUnit: vi.fn(), siteDeleted: vi.fn(), unitDeleted: vi.fn(), kept: vi.fn() };
  const scope = effectScope(); scopes.push(scope);
  const panel = scope.run(() => useWebServicesPanel(() => context, events))!;
  return { panel, context, events, scope };
}
beforeEach(() => {
  vi.useFakeTimers(); vi.setSystemTime(Date.parse(at()));
  for (const mock of Object.values(host)) mock.mockReset();
  host.sites.mockResolvedValue({ services: [aSite()], default_lease_seconds: 86400 });
  host.list.mockResolvedValue(answer([aUnit()]));
  vi.stubGlobal("location", { origin: "http://pogo.test" });
});
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); vi.useRealTimers(); vi.unstubAllGlobals(); });

describe("what there is", () => {
  it("is the Agent's standing services and the conversation's own", async () => {
    const { panel } = mount(); await flush();
    expect(host.list).toHaveBeenCalledExactlyOnceWith(expect.any(AbortSignal));
    expect(panel.items.value.map(item => item.key)).toEqual(["unit:unit-1", "site:ws_site"]);
    expect(panel.support.value).toBe("on"); expect(panel.canCreate.value).toBe(true); expect(panel.canKeep.value).toBe(true);
    expect(panel.marks.value).toEqual({ running: 2, busy: 0, confirm: 0, failed: 0 });
  });
  it("is nothing on a page without an Agent, and asks nobody", async () => {
    const { panel } = mount({ agentId: "" }); await flush();
    expect(panel.support.value).toBe("off"); expect(host.list).not.toHaveBeenCalled(); expect(host.sites).not.toHaveBeenCalled();
  });
  it("is nothing on a deployment without Web services", async () => {
    host.list.mockRejectedValue(refused("FEATURE_DISABLED", 503)); host.sites.mockRejectedValue(refused("FEATURE_DISABLED", 503));
    const { panel } = mount(); await flush();
    expect(panel.support.value).toBe("off");
    await vi.advanceTimersByTimeAsync(120_000); expect(host.list).toHaveBeenCalledOnce();
  });
  it("is the conversation's own on a server that has no such route", async () => {
    host.list.mockRejectedValue(refused("", 404));
    const { panel } = mount(); await flush();
    expect(panel.unitSupport.value).toBe("absent"); expect(panel.support.value).toBe("on"); expect(panel.canCreate.value).toBe(false); expect(panel.olderPlatform.value).toBe(false);
    expect(panel.items.value.map(item => item.key)).toEqual(["site:ws_site"]);
    // One that has it and cannot find something says what.
    host.list.mockRejectedValue(refused("NOT_FOUND", 404));
    const other = mount().panel; await flush(); expect(other.unitSupport.value).toBe("on"); expect(other.unitsFailure.value).not.toBeNull();
  });
  it("is full at the limit", async () => {
    const full = async (current: number) => { host.list.mockResolvedValue(answer([aUnit()], { quota: { current, limit: 3 } })); const { panel } = mount(); await flush(); return panel.quotaFull.value; };
    expect(await full(2)).toBe(false); expect(await full(3)).toBe(true);
  });
  it("takes in a service somebody made here, and none of another Agent", async () => {
    const { panel } = mount(); await flush();
    const late = deferred<UnitList>(); host.list.mockReturnValue(late.promise);
    panel.adopt(aUnit({ id: "unit-9", service_id: "ws_9", agent: "ag_2" })); expect(panel.units.value.map(unit => unit.id)).toEqual(["unit-1"]);
    panel.adopt(aUnit({ id: "unit-8", service_id: "ws_8" })); expect(panel.units.value.map(unit => unit.id)).toEqual(["unit-1", "unit-8"]);
  });
  it("shows the first imported service while its list is refreshing", async () => {
    host.list.mockResolvedValue(answer([]));
    const { panel } = mount(); await flush();
    const refresh = deferred<UnitList>();
    host.list.mockReturnValueOnce(refresh.promise);
    const unit = aUnit({ id: "unit-8", service_id: "ws_8" });
    panel.imported({ ...unit, version: 1, created: true, unchanged: false });
    expect(panel.unitItems.value.map(item => item.id)).toEqual([unit.id]);
    refresh.resolve(answer([unit])); await flush();
    expect(panel.unitItems.value.map(item => item.id)).toEqual([unit.id]);
    expect(panel.sessionId.value).toBe("s1");
  });
  it("picks up a first service made elsewhere and switches lists with the Agent", async () => {
    host.list.mockResolvedValue(answer([]));
    const { panel, context } = mount(); await flush();
    const mine = aUnit({ id: "unit-8" }), other = aUnit({ id: "unit-9", agent: "ag_2" });
    host.list.mockResolvedValue(answer([mine, other]));
    await panel.load();
    expect(panel.units.value.map(unit => unit.id)).toEqual([mine.id]);
    context.agentId = other.agent; await flush();
    expect(panel.units.value.map(unit => unit.id)).toEqual([other.id]);
  });
  it("cannot make, import or keep on an older platform", async () => {
    host.list.mockResolvedValue(answer([], { platform: { ready: false, reason: "FEATURE_UNAVAILABLE", profiles: [], limits: {} } }));
    const { panel } = mount(); await flush();
    expect(panel.olderPlatform.value).toBe(true); expect(panel.canCreate.value).toBe(false); expect(panel.canKeep.value).toBe(false); expect(panel.support.value).toBe("on");
  });
  it("keeps nothing of a group's", async () => {
    const { panel } = mount({ room: true }); await flush();
    expect(panel.canCreate.value).toBe(true); expect(panel.canKeep.value).toBe(false);
  });
  it("shows what it last knew while a look for it fails, and says so", async () => {
    const { panel } = mount(); await flush();
    host.list.mockRejectedValueOnce(refused("RUNNER_UNAVAILABLE", 503)); await panel.load(); await flush();
    expect(panel.units.value).toHaveLength(1); expect(panel.unitsFailure.value).toBeTruthy();
    await panel.load(); expect(panel.unitsFailure.value).toBeNull();
  });
  it("does not list a service twice that was just kept", async () => {
    host.list.mockResolvedValue(answer([aUnit({ service_id: "ws_site" })]));
    const { panel } = mount(); await flush();
    expect(panel.items.value.map(item => item.key)).toEqual(["unit:unit-1"]);
  });
});

describe("open a shared service in this conversation", () => {
  const shared = { id: "shared-orders", name: "Orders", profile: "go-web", current_version: 2, latest_version: 3, role: "editor" as const };
  const copy = { found: true, service_id: shared.id, project_root: "web/orders", panel_path: "workspace/web/orders" };
  it("shows a granted service without counting it as the Agent's own, and removes it on revocation", async () => {
    host.list.mockResolvedValue(answer([], { shared_units: [shared] }));
    host.workspaceOpen.mockResolvedValue(copy);
    const { panel, events } = mount({ open: true }); await flush();
    expect(panel.itemOf("unit:" + shared.id)).toMatchObject({ name: "Orders", shared: true });
    expect(panel.unitItems.value).toHaveLength(0);
    await panel.openWorkspace(shared.id, "op", "web/orders");
    expect(host.workspaceOpen).toHaveBeenCalledExactlyOnceWith(shared.id, "s1", "op", "web/orders");
    expect(panel.workspaceRequest.value).toEqual({ sid: "s1", copy }); expect(events.showFiles).toHaveBeenCalledOnce();
    host.list.mockResolvedValue(answer([])); await panel.load();
    expect(panel.itemOf("unit:" + shared.id)).toBeUndefined();
  });
  it("never jumps to another conversation when an open reply arrives late", async () => {
    const { panel, context, events } = mount({ open: true }); await flush();
    const reply = deferred<typeof copy>(); host.workspaceOpen.mockReturnValue(reply.promise);
    const opening = panel.openWorkspace(shared.id, "op");
    context.sessionId = "s2"; context.displaySessionId = "s2"; await flush();
    reply.resolve(copy); await opening;
    expect(events.showFiles).not.toHaveBeenCalled(); expect(panel.workspaceRequest.value).toBeNull();
    context.room = true; await panel.openWorkspace(shared.id, "room");
    expect(host.workspaceOpen).toHaveBeenCalledTimes(1);
  });
});

describe("services whose Agent is gone", () => {
  const lost = (extra: Partial<WebUnit> = {}) => aUnit({ id: "unit-9", name: "Left over", agent: "ag_gone", service_id: "ws_9", detached: true, ...extra });
  it("are listed apart, and nothing of them is counted or marked", async () => {
    host.list.mockResolvedValue(answer([aUnit(), aUnit({ id: "unit-2", agent: "ag_2", service_id: "ws_2", detached: false }), lost({ state: "failed", running: false })]));
    const { panel } = mount(); await flush();
    expect(panel.unitItems.value.map(item => item.id)).toEqual(["unit-1"]); expect(panel.detachedItems.value.map(item => item.id)).toEqual(["unit-9"]);
    expect(panel.items.value.map(item => item.key)).toEqual(["unit:unit-1", "site:ws_site"]); expect(panel.marks.value).toEqual({ running: 2, busy: 0, confirm: 0, failed: 0 });
    // Their pages are there all the same.
    expect(panel.itemOf("unit:unit-9")).toMatchObject({ detached: true, name: "Left over" }); expect(panel.itemOf("unit:unit-2")).toBeUndefined();
  });
  it("are not guessed at on a server that does not say which they are", async () => {
    host.list.mockResolvedValue(answer([aUnit(), aUnit({ id: "unit-9", agent: "ag_gone", service_id: "ws_9" })]));
    const { panel } = mount(); await flush();
    expect(panel.detachedItems.value).toEqual([]); expect(panel.unitItems.value.map(item => item.id)).toEqual(["unit-1"]);
  });
  it("are this Agent's once one is moved here", async () => {
    host.list.mockResolvedValue(answer([aUnit(), lost()]));
    const { panel, events } = mount(); await flush();
    const moved = lost({ agent: "ag_1", detached: false }); host.move.mockResolvedValue(moved); host.list.mockResolvedValue(answer([aUnit(), moved]));
    const late = deferred<UnitList>(); host.list.mockReturnValueOnce(late.promise);
    expect(await panel.moveHere("unit-9")).toBe(true);
    expect(host.move).toHaveBeenCalledExactlyOnceWith("unit-9", "ag_1");
    // At once, without waiting for the next look.
    expect(panel.unitItems.value.map(item => item.id)).toEqual(["unit-9", "unit-1"].sort((a, b) => panel.itemOf(`unit:${a}`)!.name.localeCompare(panel.itemOf(`unit:${b}`)!.name))); expect(panel.detachedItems.value).toEqual([]);
    late.resolve(answer([aUnit(), moved])); await flush();
    expect(panel.detachedItems.value).toEqual([]); expect(events.unitDeleted).not.toHaveBeenCalled();
  });
  it("are not offered in a group conversation, and not carried over to another Agent's page", async () => {
    host.list.mockResolvedValue(answer([aUnit(), lost()]));
    const { panel, context } = mount({ room: true }); await flush();
    expect(panel.detachedItems.value).toEqual([]); context.room = false; await flush(); expect(panel.detachedItems.value).toHaveLength(1);
    panel.unitBuilds.value = "absent"; host.list.mockReturnValue(deferred<UnitList>().promise); context.agentId = "ag_2"; await flush();
    expect(panel.detachedItems.value).toEqual([]); expect(panel.unitBuilds.value).toBe("unknown");
  });
  it("are not a conversation's own as well, when they were kept from one", async () => {
    host.sites.mockResolvedValue({ services: [aSite(), { ...aSite(), service_id: "ws_9" }], default_lease_seconds: 86400 });
    host.list.mockResolvedValue(answer([lost()]));
    const { panel } = mount(); await flush();
    expect(panel.siteItems.value.map(item => item.id)).toEqual(["ws_site"]);
  });
  it("say why one could not be moved", async () => {
    host.list.mockResolvedValue(answer([lost()]));
    const { panel } = mount(); await flush();
    host.move.mockRejectedValue(refused("UNIT_DELETING"));
    expect(await panel.moveHere("unit-9")).toBe(false); expect(panel.unitProblems.value["unit-9"]).not.toBe(""); expect(panel.detachedItems.value).toHaveLength(1);
  });
  it("are dropped with everything that showed them when they are deleted", async () => {
    host.list.mockResolvedValue(answer([aUnit(), lost()]));
    const { panel, events } = mount(); await flush(); panel.go({ kind: "unit", id: "unit-9", tab: "overview" });
    host.remove.mockResolvedValue(undefined); host.list.mockResolvedValue(answer([aUnit()]));
    expect(await panel.removeUnit("unit-9")).toBe(true);
    expect(panel.detachedItems.value).toEqual([]); expect(panel.place.value).toEqual({ kind: "list" }); expect(events.unitDeleted).toHaveBeenCalledExactlyOnceWith("unit-9");
  });
});

describe("keeping up", () => {
  it("shows a pushed record at once, and asks for the rest of it once", async () => {
    const { panel, context } = mount(); await flush();
    context.change = { sessionId: "s1", record: { ...aSite(), service_id: "ws_1", unit: "unit-1", generation: 9, state: "stopped" } as WebServiceRecord };
    context.change = { sessionId: "s1", record: { ...aSite(), service_id: "ws_1", unit: "unit-1", generation: 9, state: "stopped", revision: 2 } as WebServiceRecord };
    expect(panel.units.value[0]).toMatchObject({ state: "stopped", running: false });
    await vi.advanceTimersByTimeAsync(300); await flush();
    expect(host.list).toHaveBeenCalledTimes(2);
  });
  it("takes no record of an earlier generation, and nothing of another account's unit", async () => {
    const { panel, context } = mount(); await flush();
    context.change = { sessionId: "s1", record: { ...aSite(), unit: "unit-1", generation: 8, state: "failed" } as WebServiceRecord };
    expect(panel.units.value[0].state).toBe("ready");
    context.change = { sessionId: "s1", record: { ...aSite(), unit: "unit-x", generation: 8 } as WebServiceRecord };
    expect(panel.units.value).toHaveLength(1);
  });
  it("follows a build by what is pushed of it, and looks again when it is over", async () => {
    host.list.mockResolvedValue(answer([aUnit({ activation: { version: 8, state: "building", at: at(), build: aBuild(1) } })]));
    const { panel, context } = mount(); await flush();
    expect(panel.mark.value).toBe("busy");
    context.buildChange = { sessionId: "s1", serviceId: "ws_1", build: aBuild(2, { updated_at: at(-1000) }) };
    expect(panel.unitItems.value[0].build?.state).toBe("testing");
    // While it goes on, what is pushed is all there is to know.
    await vi.advanceTimersByTimeAsync(300); await flush(); expect(host.list).toHaveBeenCalledOnce();
    host.list.mockResolvedValue(answer([aUnit({ current_version: 8, latest_version: 8 })]));
    context.buildChange = { sessionId: "s1", serviceId: "ws_1", build: aBuild(3, { state: "succeeded", updated_at: at(-2000) }) };
    await vi.advanceTimersByTimeAsync(300); await flush();
    expect(panel.units.value[0].current_version).toBe(8); expect(panel.mark.value).toBe("");
  });
  it("looks when the account is told that something changed", async () => {
    const { } = mount(); await flush();
    publishActivityNudge({ kind: "session", what: "x" } as never); publishActivityNudge({ kind: "web_unit", what: "changed" } as never); publishActivityNudge({ kind: "web_unit", what: "changed" } as never);
    await vi.advanceTimersByTimeAsync(300); await flush();
    expect(host.list).toHaveBeenCalledTimes(2);
  });
  it("reads again when the stream comes back, and when the panel is opened", async () => {
    const { context } = mount(); await flush();
    context.connected = false; await flush(); context.connected = true; await flush(); await vi.advanceTimersByTimeAsync(300); await flush();
    expect(host.list).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(3000); context.open = true; await flush();
    expect(host.list.mock.calls.length).toBeGreaterThanOrEqual(3);
  });
  it("does not go on saying that a build is under way whose end was told while the stream was down", async () => {
    const { panel, context } = mount(); await flush();
    context.buildChange = { sessionId: "s1", serviceId: "ws_1", build: aBuild(1) }; await flush();
    context.buildChange = { sessionId: "s1", serviceId: "ws_2", build: aBuild(3, { build_id: "b9", state: "failed" }) }; await flush();
    expect(panel.unitItems.value[0].build?.state).toBe("building");
    context.connected = false; await flush(); expect(panel.unitItems.value[0].build?.state).toBe("building");
    context.connected = true; await flush();
    expect(panel.unitItems.value[0].build).toBeUndefined(); expect(panel.builds.value.ws_2?.state).toBe("failed");
  });
  it("looks often while something is under way and the panel is open, seldom otherwise", async () => {
    mount(); await flush();
    await vi.advanceTimersByTimeAsync(50_000); expect(host.list).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(11_000); expect(host.list).toHaveBeenCalledTimes(2);
    for (const scope of scopes.splice(0)) scope.stop();
    host.list.mockClear(); host.list.mockResolvedValue(answer([aUnit({ activation: { version: 8, state: "building", at: at(), build: aBuild(1) } })]));
    mount({ open: true }); await flush(); await vi.advanceTimersByTimeAsync(6500); await flush();
    expect(host.list.mock.calls.length).toBeGreaterThanOrEqual(3);
  });
  it("drops an answer that was on its way while something was done, and asks once more", async () => {
    const { panel } = mount(); await flush();
    const late = deferred<UnitList>(); host.list.mockReturnValueOnce(late.promise); void panel.load(); await flush();
    host.action.mockResolvedValue(aUnit({ state: "stopped", running: false })); host.list.mockResolvedValue(answer([aUnit({ state: "stopped", running: false })]));
    await panel.stop("unit-1");
    const next = deferred<UnitList>(); host.list.mockReturnValueOnce(next.promise);
    late.resolve(answer([aUnit()])); await flush();
    expect(panel.units.value[0].state).toBe("stopped");
    expect(panel.unitBusy.value).toEqual({});
    next.resolve(answer([aUnit({ state: "stopped", running: false })])); await flush();
    expect(panel.units.value[0].state).toBe("stopped");
  });
  it("takes nothing late from the Agent that was left", async () => {
    const late = deferred<UnitList>(); host.list.mockReturnValueOnce(late.promise);
    const { panel, context } = mount(); await flush();
    host.list.mockResolvedValue(answer([])); context.agentId = "ag_2"; await flush();
    late.resolve(answer([aUnit()])); await flush();
    expect(panel.units.value).toEqual([]); expect(host.list).toHaveBeenLastCalledWith(expect.any(AbortSignal));
  });
  it("says once what changed, to someone who is looking", async () => {
    const { panel, context } = mount({ open: true }); await flush();
    host.list.mockResolvedValue(answer([aUnit({ state: "stopped", running: false })])); await panel.load(); await flush();
    expect(host.announce).toHaveBeenCalledExactlyOnceWith("Orders已停止");
    host.announce.mockClear(); context.open = false;
    host.list.mockResolvedValue(answer([aUnit()])); await panel.load(); await flush();
    expect(host.announce).not.toHaveBeenCalled();
  });
  it("says which version was put into use, and which was not", async () => {
    host.list.mockResolvedValue(answer([aUnit({ latest_version: 8, activation: { version: 8, state: "activating", at: at() } })]));
    const { panel } = mount({ open: true }); await flush();
    host.list.mockResolvedValue(answer([aUnit({ current_version: 8, latest_version: 8 })])); await panel.load(); await flush();
    expect(host.announce).toHaveBeenLastCalledWith("Orders，v8.0.0 已换上");
    host.list.mockResolvedValue(answer([aUnit({ current_version: 8, latest_version: 9, activation: { version: 9, state: "activating", at: at() } })])); await panel.load(); await flush();
    host.list.mockResolvedValue(answer([aUnit({ current_version: 8, latest_version: 9 })])); await panel.load(); await flush();
    expect(host.announce).toHaveBeenLastCalledWith("Orders，v9.0.0 没有换上");
  });
});

describe("doing things", () => {
  it("says why one was refused, and keeps the list as it is", async () => {
    const { panel } = mount(); await flush();
    host.action.mockRejectedValue(refused("UNIT_BUSY")); expect(await panel.restart("unit-1")).toBe(false);
    expect(panel.unitProblems.value["unit-1"]).toBe("上一件事还没做完，等一会儿重试"); expect(panel.unitBusy.value).toEqual({});
    host.action.mockResolvedValue(aUnit({ generation: 10 })); host.list.mockResolvedValue(answer([aUnit({ generation: 10 })])); expect(await panel.restart("unit-1")).toBe(true);
    expect(panel.unitProblems.value["unit-1"]).toBeUndefined(); expect(panel.units.value[0].generation).toBe(10);
  });
  it("does one thing to a service at a time", async () => {
    const { panel } = mount(); await flush();
    const first = deferred<WebUnit>(); host.action.mockReturnValueOnce(first.promise);
    const stopping = panel.stop("unit-1"); expect(panel.unitBusy.value).toEqual({ "unit-1": "stop" });
    expect(await panel.restart("unit-1")).toBe(false); expect(host.action).toHaveBeenCalledOnce();
    first.resolve(aUnit({ state: "stopped" })); expect(await stopping).toBe(true);
  });
  it("lets go of a deleted service with everything that showed it", async () => {
    const { panel, events } = mount(); await flush();
    panel.go({ kind: "unit", id: "unit-1", tab: "config" }); panel.drafts.value = { "unit-1": { base: 7, files: { a: "b" } } };
    host.remove.mockResolvedValue(undefined); host.list.mockResolvedValue(answer([])); expect(await panel.removeUnit("unit-1")).toBe(true);
    expect(panel.units.value).toEqual([]); expect(panel.place.value).toEqual({ kind: "list" }); expect(panel.drafts.value).toEqual({}); expect(events.unitDeleted).toHaveBeenCalledWith("unit-1");
  });
  it("shows one whose deletion takes a while as being deleted", async () => {
    const { panel } = mount(); await flush();
    panel.go({ kind: "unit", id: "unit-1", tab: "config" });
    host.remove.mockResolvedValue({ id: "unit-1", state: "deleting" }); host.list.mockResolvedValue(answer([aUnit({ state: "deleting", running: false })]));
    expect(await panel.removeUnit("unit-1")).toBe(true); await flush();
    expect(panel.units.value[0].state).toBe("deleting"); expect(panel.place.value).toEqual({ kind: "list" });
  });
  it("makes a conversation's service a standing one where it is shown", async () => {
    const { panel, events } = mount(); await flush();
    panel.go({ kind: "site", id: "ws_site", tab: "overview" });
    const kept = { ...aUnit({ id: "unit-2", name: "Preview", service_id: "ws_site" }), warnings: [], skipped: [] };
    host.keep.mockResolvedValue(kept); host.list.mockResolvedValue(answer([aUnit(), kept]));
    const result = await panel.keep(aSite()); await flush();
    expect(host.keep).toHaveBeenCalledExactlyOnceWith("s1", "ws_site"); expect(result.unit.id).toBe("unit-2");
    expect(panel.items.value.map(item => item.key).sort()).toEqual(["unit:unit-1", "unit:unit-2"]); expect(panel.sites.records.value).toEqual([]);
    expect(panel.place.value).toEqual({ kind: "unit", id: "unit-2", tab: "overview" });
    expect(events.kept).toHaveBeenCalledExactlyOnceWith({ sessionId: "s1", serviceId: "ws_site", unitId: "unit-2", label: "Preview" });
    expect(events.siteDeleted).not.toHaveBeenCalled(); expect(panel.unitOfService("ws_site")?.id).toBe("unit-2");
  });
  it("is where its page was, also when what is pushed takes that away before the answer", async () => {
    const { panel } = mount(); await flush();
    const kept = { ...aUnit({ id: "unit-2", service_id: "ws_site", name: "Preview" }), warnings: [] };
    host.list.mockResolvedValue(answer([aUnit(), kept]));
    let late!: (value: unknown) => void; host.keep.mockReturnValueOnce(new Promise(resolve => { late = resolve; }));
    panel.go({ kind: "site", id: "ws_site", tab: "overview" });
    const keeping = panel.keep(aSite()); await flush(); panel.go({ kind: "list" }); late(kept); await keeping;
    expect(panel.place.value).toEqual({ kind: "unit", id: "unit-2", tab: "overview" });
    // From the list it stays in the list.
    panel.go({ kind: "list" }); host.keep.mockResolvedValueOnce(kept); await panel.keep(aSite());
    expect(panel.place.value).toEqual({ kind: "list" });
    // And somebody who went on to something else is not taken from there.
    panel.go({ kind: "site", id: "ws_site", tab: "overview" }); host.keep.mockReturnValueOnce(new Promise(resolve => { late = resolve; }));
    const again = panel.keep(aSite()); await flush(); panel.go({ kind: "unit", id: "unit-1", tab: "logs" }); late(kept); await again;
    expect(panel.place.value).toEqual({ kind: "unit", id: "unit-1", tab: "logs" });
  });
  it("shows the panel at a place the conversation names, and the list for a service it does not have", async () => {
    const { panel, events } = mount(); await flush();
    expect(panel.reveal({ kind: "unit", id: "unit-1", tab: "versions", version: 7 })).toBe(true);
    expect(events.show).toHaveBeenCalledOnce(); expect(panel.place.value).toEqual({ kind: "unit", id: "unit-1", tab: "versions", version: 7 });
    expect(panel.reveal({ kind: "unit", id: "wu_another", tab: "overview" })).toBe(false);
    expect(events.show).toHaveBeenCalledTimes(2); expect(panel.place.value).toEqual({ kind: "list" });
  });
  it("opens either kind where pages are shown", async () => {
    const { panel, events } = mount(); await flush();
    panel.open(panel.unitItems.value[0]); expect(events.openUnit).toHaveBeenCalledExactlyOnceWith({ unitId: "unit-1", label: "Orders" });
    panel.open(panel.siteItems.value[0]); expect(events.openSite).toHaveBeenCalledExactlyOnceWith({ sessionId: "s1", serviceId: "ws_site", label: "Preview", open: true });
  });
});

describe("an address", () => {
  const grant = (extra = {}) => ({ service_id: "ws_1", generation: 9, grant_id: "g", preview_url: `http://pogo.test/_pogo/web/${"a".repeat(48)}/`, grant_expires_at: at(-DAY), lease_expires_at: at(-2 * DAY), browser_url: null, limitations: [], ...extra });
  it("stays what it is from one start to the next", async () => {
    const { panel } = mount(); await flush();
    host.open.mockResolvedValue(grant()); const item = panel.unitItems.value[0];
    expect(await panel.address(item)).toContain("/_pogo/web/"); expect(panel.addressOf(item)).toContain("/_pogo/web/");
    expect(panel.addressFresh(item)).toBe(true);
    // A standing service has the one address, however often it is started; it is asked for again all the same.
    expect(panel.addressOf({ ...item, generation: 10 })).toContain("/_pogo/web/"); expect(panel.addressFresh({ ...item, generation: 10 })).toBe(false);
  });
  it("of a conversation's own is another once it was started afresh", async () => {
    const { panel } = mount(); await flush();
    host.openSite.mockResolvedValue(grant({ service_id: "ws_site", generation: 1 })); const item = panel.siteItems.value[0];
    await panel.address(item);
    expect(panel.addressOf({ ...item, generation: 2 })).toContain("/_pogo/web/");
    expect(panel.addressOf({ ...item, generation: 2, site: { ...item.site!, lease_id: "lease_2" } })).toBe("");
  });
  it("is asked for under one name a day for a conversation's own, so asking often is one operation", async () => {
    const { panel } = mount(); await flush();
    host.openSite.mockResolvedValue(grant({ service_id: "ws_site", generation: 1 })); const item = panel.siteItems.value[0];
    await panel.address(item); await panel.address(item);
    expect(host.openSite.mock.calls.map(call => call[2])).toEqual(["open-lease_1-1-20261125", "open-lease_1-1-20261125"]);
    host.openSite.mockReset().mockRejectedValueOnce(refused("GRANT_EXPIRED")).mockResolvedValueOnce(grant({ service_id: "ws_site", generation: 1 }));
    await panel.address(item);
    expect(host.openSite.mock.calls[1][2]).not.toBe("open-lease_1-1-20261125");
  });
  it("is waited for while the service is getting ready, and refused when it is another's", async () => {
    const { panel } = mount(); await flush(); const item = panel.unitItems.value[0];
    host.open.mockResolvedValueOnce({ operation_id: "o", accepted: true }).mockResolvedValueOnce(grant());
    const asking = panel.address(item); await flush(); await vi.advanceTimersByTimeAsync(900);
    expect(await asking).toContain("/_pogo/web/");
    host.open.mockResolvedValue(grant({ preview_url: "https://elsewhere.example/" })); await expect(panel.address(item)).rejects.toThrow();
  });
});

describe("a link to a service", () => {
  it("opens its page, wherever it is now", async () => {
    const { panel, events } = mount(); await flush();
    expect((await panel.handle.reveal("ws_site", "s1"))?.service_id).toBe("ws_site");
    expect(events.show).toHaveBeenCalledOnce(); expect(panel.place.value).toEqual({ kind: "site", id: "ws_site", tab: "overview" });
    expect((await panel.handle.reveal("ws_1", "s1"))?.service_id).toBe("ws_1");
    expect(panel.place.value).toEqual({ kind: "unit", id: "unit-1", tab: "overview" });
  });
  it("says that it is gone, above what there is", async () => {
    const { panel } = mount(); await flush();
    expect(await panel.handle.reveal("ws_none", "s1")).toBeNull();
    expect(panel.place.value).toEqual({ kind: "list" }); expect(panel.notice.value).toBe("链接里的那个服务已经不在了。"); expect(panel.linked.value).toBe(true);
    panel.go({ kind: "list" }); expect(panel.notice.value).toBe("");
  });
});
