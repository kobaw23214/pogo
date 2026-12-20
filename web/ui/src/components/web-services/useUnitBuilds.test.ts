import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, effectScope, nextTick, ref, shallowRef } from "vue";
import type { BuildRun } from "@/api/webUnits";

const host = vi.hoisted(() => ({ builds: vi.fn() }));
vi.mock("@/api/webUnits", async original => ({ ...await original<object>(), webUnitsApi: { builds: host.builds } }));
import { unitItem, type ServiceItem } from "./model";
import { webServicesPanelKey } from "./panelKey";
import { useUnitBuilds } from "./useUnitBuilds";
import { aBuild, aUnit, at, NOW } from "./testing";

beforeEach(() => { vi.useFakeTimers(); vi.setSystemTime(NOW); host.builds.mockReset(); });
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); vi.useRealTimers(); });
const flush = async () => { for (let i = 0; i < 20; i++) await Promise.resolve(); await nextTick(); };
const scopes: ReturnType<typeof effectScope>[] = [];
async function mount(start: ServiceItem = unitItem(aUnit())) {
  const item = shallowRef(start), on = ref(true), unitBuilds = ref<"unknown" | "on" | "absent">("unknown");
  const app = createSSRApp({}), scope = effectScope(true); scopes.push(scope);
  app.provide(webServicesPanelKey, { unitBuilds } as never);
  const builds = scope.run(() => app.runWithContext(() => useUnitBuilds(() => item.value, () => on.value)))!;
  await flush();
  return { builds, item, on, unitBuilds };
}
const list = (...ids: string[]) => ({ builds: ids.map((id, index) => aBuild(3, { build_id: id, state: "succeeded", service_version: index, created_at: at(index * 1000), updated_at: at(index * 1000) } as Partial<BuildRun>)) });

describe("a standing service's builds", () => {
  it("are read where they are looked at, and found by their ID", async () => {
    host.builds.mockResolvedValue(list("b2", "b1"));
    const { builds, unitBuilds } = await mount();
    expect(host.builds).toHaveBeenCalledExactlyOnceWith("unit-1", expect.any(AbortSignal)); expect(unitBuilds.value).toBe("on"); expect(builds.known.value).toBe(true);
    expect(builds.runs.value.map(run => run.build_id)).toEqual(["b2", "b1"]); expect(builds.runOf("b1")?.build_id).toBe("b1"); expect(builds.runOf("b9")).toBeUndefined(); expect(builds.runOf(undefined)).toBeUndefined();
  });
  it("are not asked for while nobody looks at them", async () => {
    host.builds.mockResolvedValue(list("b1"));
    const { on } = await mount(); host.builds.mockClear();
    on.value = false; await flush(); expect(host.builds).not.toHaveBeenCalled();
    on.value = true; await flush(); expect(host.builds).toHaveBeenCalledOnce();
  });
  it("are not there on a server without them, and not asked for again", async () => {
    host.builds.mockRejectedValue(Object.assign(new Error("404"), { status: 404 }));
    const { builds, item, unitBuilds } = await mount();
    expect(unitBuilds.value).toBe("absent"); expect(builds.known.value).toBe(false); expect(builds.loaded.value).toBe(true); expect(builds.error.value).toBe("");
    item.value = unitItem(aUnit({ latest_version: 9 })); await flush(); expect(host.builds).toHaveBeenCalledOnce();
  });
  it("say why they cannot be read, without giving up on them", async () => {
    host.builds.mockRejectedValueOnce(Object.assign(new Error("x"), { status: 404, code: "NOT_FOUND" })).mockResolvedValue(list("b1"));
    const { builds, item, unitBuilds } = await mount();
    expect(unitBuilds.value).toBe("unknown"); expect(builds.error.value).not.toBe("");
    item.value = unitItem(aUnit({ latest_version: 9 })); await flush(); expect(builds.error.value).toBe(""); expect(builds.known.value).toBe(true);
  });
  it("follow what is pushed, and are read again when there may be another or one is over", async () => {
    host.builds.mockResolvedValue(list("b1"));
    const { builds, item } = await mount();
    const running = aBuild(1, { build_id: "b2", created_at: at(-1000), updated_at: at(-1000) });
    item.value = unitItem(aUnit(), running); await flush();
    expect(builds.runs.value.map(run => run.build_id)).toEqual(["b2", "b1"]); expect(host.builds).toHaveBeenCalledTimes(2);
    item.value = unitItem(aUnit(), { ...running, state: "testing", updated_at: at(-2000) }); await flush();
    expect(builds.runOf("b2")?.state).toBe("testing"); expect(host.builds).toHaveBeenCalledTimes(2);
    item.value = unitItem(aUnit(), { ...running, state: "failed", updated_at: at(-3000) }); await flush(); expect(host.builds).toHaveBeenCalledTimes(3);
    item.value = unitItem(aUnit({ generation: 10 })); await flush(); expect(host.builds).toHaveBeenCalledTimes(4);
  });
  it("follow what a look at the service says of it, where nothing is pushed", async () => {
    const running = aBuild(1, { build_id: "b2", created_at: at(-1000), updated_at: at(-1000) }), swap = (build: BuildRun) => unitItem(aUnit({ activation: { version: 8, state: "building", at: at(-1000), build } }));
    host.builds.mockResolvedValue({ builds: [{ ...running, service_version: 8 }] });
    const { builds, item } = await mount(swap(running));
    expect(host.builds).toHaveBeenCalledOnce();
    item.value = swap({ ...running, state: "testing", updated_at: at(-2000) }); await flush();
    expect(builds.runOf("b2")).toMatchObject({ state: "testing", service_version: 8 }); expect(host.builds).toHaveBeenCalledOnce();
    host.builds.mockResolvedValue({ builds: [{ ...running, state: "succeeded", updated_at: at(-9000), service_version: 8 }] });
    item.value = unitItem(aUnit({ generation: 9 })); await flush();
    expect(builds.runOf("b2")).toMatchObject({ state: "succeeded" }); expect(host.builds).toHaveBeenCalledTimes(2);
  });
  it("can be read where one is kept and something of it printed", async () => {
    const quiet = aBuild(0, { build_id: "b3", state: "failed" }), gone = aBuild(3, { build_id: "b9" });
    host.builds.mockResolvedValue({ builds: [...list("b1").builds, quiet] });
    const { builds, unitBuilds } = await mount();
    expect(builds.prints(builds.runOf("b1"))).toBe(true); expect(builds.prints(quiet)).toBe(false); expect(builds.prints(gone)).toBe(false); expect(builds.prints(undefined)).toBe(false);
    unitBuilds.value = "absent"; expect(builds.prints(builds.runOf("b1"))).toBe(false);
  });
  it("of another service are not shown as this one's, and an answer that comes late changes nothing", async () => {
    let late!: (value: unknown) => void;
    host.builds.mockResolvedValueOnce(list("b1")).mockReturnValueOnce(new Promise(resolve => { late = resolve; })).mockResolvedValueOnce(list("c1"));
    const { builds, item } = await mount();
    item.value = unitItem(aUnit({ id: "unit-2", service_id: "ws_2" })); await flush();
    expect(builds.runs.value).toEqual([]); expect(builds.loaded.value).toBe(false);
    item.value = unitItem(aUnit({ id: "unit-3", service_id: "ws_3" })); await flush(); late(list("x")); await flush();
    expect(builds.runs.value.map(run => run.build_id)).toEqual(["c1"]);
  });
});
