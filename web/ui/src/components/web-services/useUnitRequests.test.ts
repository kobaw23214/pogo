import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, effectScope, nextTick, ref, shallowRef } from "vue";
import { setLocale } from "@/i18n";
import type { UnitRequest } from "@/api/webUnits";

const host = vi.hoisted(() => ({ requests: vi.fn(), toast: vi.fn() }));
vi.mock("@/api/webUnits", async original => ({ ...await original<object>(), webUnitsApi: { requests: host.requests } }));
vi.mock("@/components/base", async original => ({ ...await original<object>(), toast: host.toast }));
import { unitItem, type ServiceItem } from "./model";
import { webServicesPanelKey } from "./panelKey";
import { useUnitRequests } from "./useUnitRequests";
import { aUnit, at, NOW } from "./testing";

beforeEach(async () => { vi.useFakeTimers(); vi.setSystemTime(NOW); host.requests.mockReset(); host.toast.mockReset(); await setLocale("zh-CN"); });
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); vi.useRealTimers(); });
const flush = async () => { for (let i = 0; i < 20; i++) await Promise.resolve(); await nextTick(); };
const scopes: ReturnType<typeof effectScope>[] = [];
const request = (id: string, version: number, extra: Partial<UnitRequest> = {}): UnitRequest => ({ id, state: "pending", service_version: version, based_on: 7, current_version: 7, files: { added: 0, modified: 1, deleted: 0 }, changes: [], message: "", agent: "ag_1", session: "s1", created_at: at(), created_by: "", ...extra });
async function mount(start: ServiceItem, shown = true) {
  const item = shallowRef(start), open = ref(shown), unitBusy = ref<Record<string, string>>({}), unitProblems = ref<Record<string, string>>({});
  const decide = vi.fn(async () => true);
  const app = createSSRApp({}), scope = effectScope(true); scopes.push(scope);
  app.provide(webServicesPanelKey, { shown: open, unitBusy, unitProblems, decide } as never);
  const requests = scope.run(() => app.runWithContext(() => useUnitRequests(() => item.value)))!;
  await flush();
  return { requests, item, open, decide, unitProblems };
}
const waiting = (n = 1, extra = {}) => unitItem(aUnit({ pending_requests: n, ...extra }));

describe("the versions that wait for a service's owner", () => {
  it("are read while there are any and the panel is looked at, newest first and only those that wait", async () => {
    host.requests.mockResolvedValue({ requests: [request("wr_2", 9), request("wr_1", 8, { state: "superseded" })] });
    const { requests, item, open } = await mount(waiting());
    expect(host.requests).toHaveBeenCalledExactlyOnceWith("unit-1", expect.any(AbortSignal), "pending"); expect(requests.requests.value.map(one => one.id)).toEqual(["wr_2"]);
    expect(requests.requestOf(9)?.id).toBe("wr_2"); expect(requests.requestOf(8)).toBeUndefined();
    item.value = waiting(2); await flush(); expect(host.requests).toHaveBeenCalledTimes(2);
    open.value = false; await flush(); item.value = waiting(3); await flush(); expect(host.requests).toHaveBeenCalledTimes(2);
    item.value = unitItem(aUnit()); await flush(); expect(requests.requests.value).toEqual([]);
  });
  it("are not asked for where none wait", async () => {
    await mount(unitItem(aUnit()));
    expect(host.requests).not.toHaveBeenCalled();
  });
  it("go when one is decided, and are read again when that did not work", async () => {
    host.requests.mockResolvedValue({ requests: [request("wr_2", 9)] });
    const { requests, decide, unitProblems } = await mount(waiting());
    expect(await requests.decide(requests.requests.value[0], false)).toBe(true);
    expect(decide).toHaveBeenCalledExactlyOnceWith("unit-1", "wr_2", false); expect(requests.requests.value).toEqual([]); expect(host.toast).toHaveBeenCalledWith("v9.0.0 先不换，留在“版本”里");
    requests.requests.value = [request("wr_3", 10)]; decide.mockResolvedValueOnce(false); unitProblems.value = { "unit-1": "这一版已经定过了" };
    expect(await requests.decide(requests.requests.value[0], true)).toBe(false);
    await flush(); expect(host.toast).toHaveBeenLastCalledWith("这一版已经定过了", { tone: "error" }); expect(host.requests).toHaveBeenCalledTimes(2);
  });
});
