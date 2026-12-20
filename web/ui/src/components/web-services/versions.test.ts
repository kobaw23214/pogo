import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, effectScope, h, nextTick, ref, shallowRef } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import type { UnitVersion } from "@/api/webUnits";

const host = vi.hoisted(() => ({ versions: vi.fn(), copy: vi.fn(), confirm: vi.fn(), toast: vi.fn() }));
vi.mock("@/api/webUnits", async original => ({ ...await original<object>(), webUnitsApi: { versions: host.versions, copy: host.copy } }));
vi.mock("@/components/base", async original => ({ ...await original<object>(), confirmAction: host.confirm, toast: host.toast }));
import { keepsFiles, unitItem, versionAction, versionTrouble, type ServiceItem } from "./model";
import { webServicesPanelKey } from "./panelKey";
import { serviceDialogsKey } from "./useServiceActions";
import { useVersionActions } from "./useVersionActions";
import { useVersions } from "./useVersions";
import type { WebServicesPanel } from "./useWebServicesPanel";
import { aBuild, at, aUnit, aVersion, NOW } from "./testing";

const scopes: ReturnType<typeof effectScope>[] = [];
beforeEach(async () => { vi.useFakeTimers(); vi.setSystemTime(NOW); host.versions.mockReset(); host.copy.mockReset(); host.confirm.mockReset().mockResolvedValue(true); host.toast.mockReset(); await setLocale("zh-CN"); });
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); vi.useRealTimers(); });
const flush = async () => { for (let i = 0; i < 20; i++) await Promise.resolve(); await nextTick(); };
const answer = (...numbers: number[]) => ({ current_version: 7, latest_version: 7, versions: numbers.map(number => aVersion(number)) });

describe("a service's versions", () => {
  function mount(start: ServiceItem) {
    const scope = effectScope(); scopes.push(scope);
    const item = shallowRef(start);
    return { item, list: scope.run(() => useVersions(() => item.value))! };
  }
  it("are read newest first, and again whenever there may be another or one's fate is known", async () => {
    host.versions.mockResolvedValue(answer(5, 7, 6));
    const { item, list } = mount(unitItem(aUnit())); await flush();
    expect(list.versions.value.map(version => version.number)).toEqual([7, 6, 5]); expect(list.loaded.value).toBe(true);
    // The same service, with nothing new about it.
    item.value = unitItem(aUnit()); await flush(); expect(host.versions).toHaveBeenCalledOnce();
    item.value = unitItem(aUnit({ latest_version: 8 })); await flush(); expect(host.versions).toHaveBeenCalledTimes(2);
    item.value = unitItem(aUnit({ latest_version: 8, activation: { version: 8, state: "building", at: at() } })); await flush(); expect(host.versions).toHaveBeenCalledTimes(3);
    item.value = unitItem(aUnit({ latest_version: 8, activation: { version: 8, state: "activating", at: at() } })); await flush(); expect(host.versions).toHaveBeenCalledTimes(4);
    item.value = unitItem(aUnit({ latest_version: 8, current_version: 8 })); await flush(); expect(host.versions).toHaveBeenCalledTimes(5);
  });
  it("of another service are not shown as this one's while they are read", async () => {
    host.versions.mockResolvedValueOnce(answer(7)).mockReturnValueOnce(new Promise(() => {}));
    const { item, list } = mount(unitItem(aUnit())); await flush(); expect(list.versions.value).toHaveLength(1);
    item.value = unitItem(aUnit({ id: "unit-2" })); await flush();
    expect(list.versions.value).toEqual([]); expect(list.loaded.value).toBe(false); expect(list.loading.value).toBe(true);
    expect((host.versions.mock.calls[0]![1] as AbortSignal).aborted).toBe(true);
  });
  it("stay when they could not be read again, with the reason", async () => {
    host.versions.mockResolvedValueOnce(answer(7)).mockRejectedValueOnce(Object.assign(new Error("x"), { status: 503, code: "RUNNER_UNAVAILABLE" }));
    const { list } = mount(unitItem(aUnit())); await flush(); await list.load(); await flush();
    expect(list.versions.value).toHaveLength(1); expect(list.error.value).toBe("连不上运行服务的那一部分"); expect(list.loading.value).toBe(false);
  });
  it("that arrive late do not replace newer ones", async () => {
    let late!: (value: unknown) => void;
    host.versions.mockReturnValueOnce(new Promise(resolve => { late = resolve; })).mockResolvedValueOnce(answer(7, 8));
    const { list } = mount(unitItem(aUnit())); await flush(); await list.load(); await flush();
    late(answer(7)); await flush(); expect(list.versions.value.map(version => version.number)).toEqual([8, 7]);
  });
});

describe("what a version can become", () => {
  it("is put into use when it is newer, gone back to when it once ran, and nothing when it never did", () => {
    expect(versionAction(aVersion(7), 7)).toBe(""); expect(versionAction(aVersion(8, { outcome: undefined, ready_at: undefined }), 7)).toBe("activate"); expect(versionAction(aVersion(5), 7)).toBe("back");
    expect(versionAction(aVersion(5, { outcome: { state: "failed", at: at(), error: { code: "BUILD_FAILED", message: "" } }, ready_at: undefined }), 7)).toBe("");
    // It failed the last time but ran before.
    expect(versionAction(aVersion(5, { outcome: { state: "failed", at: at(), error: { code: "START_FAILED", message: "" } } }), 7)).toBe("back");
  });
  it("is nothing of one that keeps only its record, or only its name; one that says nothing of it is whole", () => {
    for (const keeps of ["record", "name"] as const) {
      expect(versionAction(aVersion(5, { keeps }), 7)).toBe(""); expect(versionAction(aVersion(8, { keeps, outcome: undefined, ready_at: undefined }), 7)).toBe("");
      expect(keepsFiles(aVersion(5, { keeps }))).toBe(false);
    }
    expect(keepsFiles(aVersion(5))).toBe(true); expect(keepsFiles(aVersion(5, { keeps: "files" }))).toBe(true);
  });
  it("is told only where it went wrong", () => {
    const told = (outcome: UnitVersion["outcome"]) => versionTrouble(aVersion(8, { outcome }));
    expect(told(undefined)).toBe(""); expect(told({ state: "ready", at: at() })).toBe(""); expect(told({ state: "rolled-back", at: at(), restored: 7 })).toBe("rolledBack");
    expect(told({ state: "failed", at: at(), error: { code: "BUILD_FAILED", message: "" } })).toBe("notBuilt"); expect(told({ state: "failed", at: at(), error: { code: "START_FAILED", message: "" } })).toBe("failed");
  });
});

describe("putting a version into use", () => {
  async function actionsFor(start: ServiceItem, extra: Record<string, unknown> = {}) {
    const go = vi.fn(), activate = vi.fn().mockResolvedValue(true), exportUnit = vi.fn(), copyVersion = vi.fn(), loadSoon = vi.fn();
    const panel = { unitBusy: ref({}), unitProblems: ref({}), activate, go, loadSoon, ...extra } as unknown as WebServicesPanel;
    let actions!: ReturnType<typeof useVersionActions>;
    const app = createSSRApp({ render: () => h({ setup() { actions = useVersionActions(() => start); return () => null; } }) }).use(i18n);
    app.provide(webServicesPanelKey, panel); app.provide(serviceDialogsKey, { exportUnit, copyVersion } as never);
    await renderToString(app);
    return { actions, activate, go, exportUnit, copyVersion, loadSoon };
  }
  it("asks first, in words that are true of this version now", async () => {
    const { actions } = await actionsFor(unitItem(aUnit()));
    expect(actions.consequence(aVersion(8, { result: undefined }))).toBe("会先构建 v8.0.0，过了才停止 v7.0.0 换上，中间会断几秒；没过的话 v7.0.0 照常跑。运行数据不动。");
    expect(actions.consequence(aVersion(5, { result: { build_id: "build-1", digest: "sha256:cd" } }))).toBe("会停止 v7.0.0，直接启动 v5.0.0 已有的构建结果，不重新构建，中间会断几秒。运行数据不退回，还是现在的。");
    expect(actions.consequence(aVersion(8, { builds: false }))).toBe("会停止 v7.0.0，启动 v8.0.0，中间会断几秒。没启动起来的话，可以再退回 v7.0.0。运行数据不动。");
    expect(actions.consequence(aVersion(5, { builds: false }))).toBe("会停止 v7.0.0，启动 v5.0.0，中间会断几秒。运行数据不退回，还是现在的。");
    const stopped = await actionsFor(unitItem(aUnit({ state: "stopped", running: false })));
    expect(stopped.actions.consequence(aVersion(8))).toBe("服务现在没有在跑，会先构建 v8.0.0，过了就启动。运行数据不动。");
    expect(stopped.actions.consequence(aVersion(8, { builds: false }))).toBe("服务现在没有在跑，会直接启动 v8.0.0。运行数据不动。");
  });
  it("happens on a yes only", async () => {
    const { actions, activate } = await actionsFor(unitItem(aUnit()));
    host.confirm.mockResolvedValueOnce(false);
    expect(await actions.activate(aVersion(5))).toBe(false); expect(activate).not.toHaveBeenCalled();
    expect(host.confirm).toHaveBeenLastCalledWith({ title: "退回 v5.0.0？", body: expect.stringContaining("v5.0.0"), confirm: "退回 v5.0.0", cancel: "取消", sheet: true });
    expect(await actions.activate(aVersion(8))).toBe(true); expect(activate).toHaveBeenCalledExactlyOnceWith("unit-1", 8);
    expect(host.confirm.mock.lastCall![0]).toMatchObject({ title: "换上 v8.0.0？", confirm: "换上 v8.0.0" });
  });
  it("says why it was refused", async () => {
    const { actions } = await actionsFor(unitItem(aUnit()), { activate: vi.fn().mockResolvedValue(false), unitProblems: ref({ "unit-1": "正在换别的一版，等它完成再来。" }) });
    expect(await actions.activate(aVersion(8))).toBe(false); expect(host.toast).toHaveBeenCalledExactlyOnceWith("Orders：正在换别的一版，等它完成再来。", { tone: "error" });
  });
  it("cannot be asked for while something else is under way, nor of the version in use", async () => {
    for (const start of [unitItem(aUnit({ activation: { version: 8, state: "building", at: at(), build: aBuild(1) } })), unitItem(aUnit({ state: "deleting" }))]) {
      const { actions, activate } = await actionsFor(start);
      expect(actions.free()).toBe(false); expect(await actions.activate(aVersion(5))).toBe(false); expect(activate).not.toHaveBeenCalled();
      expect(actions.menu(aVersion(5)).find(entry => "key" in entry && entry.key === "activate")).toMatchObject({ disabled: true });
    }
    const { actions } = await actionsFor(unitItem(aUnit()));
    expect(await actions.activate(aVersion(7))).toBe(false); expect(host.confirm).not.toHaveBeenCalled();
    expect(actions.menu(aVersion(7)).some(entry => "key" in entry && entry.key === "activate")).toBe(false);
  });
  it("offers of one that keeps only its record, or its name, nothing but to look at it", async () => {
    const { actions, activate, copyVersion } = await actionsFor(unitItem(aUnit()));
    for (const keeps of ["record", "name"] as const) {
      const version = aVersion(5, { keeps });
      expect(actions.menu(version).map(entry => "key" in entry ? entry.key : "|")).toEqual(["view"]);
      expect(actions.more(version)).toEqual([]); expect(actions.action(version)).toBe(""); expect(actions.copyable(version)).toBe(false);
      expect(await actions.activate(version)).toBe(false); expect(actions.copy(version)).toBe(false);
    }
    expect(activate).not.toHaveBeenCalled(); expect(copyVersion).not.toHaveBeenCalled(); expect(host.confirm).not.toHaveBeenCalled();
  });
  it("has the rest of what a version offers beside it", async () => {
    const { actions, go, exportUnit, activate } = await actionsFor(unitItem(aUnit())), version = aVersion(5);
    expect(actions.menu(version).map(entry => "key" in entry ? entry.key : "|")).toEqual(["view", "files", "activate", "|", "copy", "export"]);
    actions.choose(version, "view"); expect(go).toHaveBeenLastCalledWith({ kind: "unit", id: "unit-1", tab: "versions", version: 5 });
    actions.choose(version, "files"); expect(go).toHaveBeenLastCalledWith({ kind: "unit", id: "unit-1", tab: "files", version: 5 });
    actions.choose(version, "export"); expect(exportUnit).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: "unit-1" }), 5);
    actions.choose(version, "activate"); await flush(); expect(activate).toHaveBeenCalledExactlyOnceWith("unit-1", 5);
  });

  // Storing it again as the newest version (the unit line's 10.1): nothing is put into use.
  const refused = (code: string, status = 409, details: Record<string, unknown> = {}) => Object.assign(new Error(`${code}: in English`), { status, ...(code ? { code } : {}), details: { details } });
  it("stores any but the newest again as the newest, from the row's menu and the version's own \"更多\"", async () => {
    const { actions } = await actionsFor(unitItem(aUnit()));
    expect(actions.more(aVersion(5))).toMatchObject([{ key: "copy", label: "以这一版为准再存一版" }]);
    expect(actions.more(aVersion(7))).toEqual([]);
    expect(actions.more(aVersion(8))).toEqual([]); // just made, before the list says so
    expect(actions.menu(aVersion(7)).some(entry => "key" in entry && entry.key === "copy")).toBe(false);
    expect((await actionsFor(unitItem(aUnit({ state: "deleting" })))).actions.more(aVersion(5))).toEqual([]);
  });
  it("asks first what the new version is called, on a dialog of its own", async () => {
    const { actions, copyVersion } = await actionsFor(unitItem(aUnit()));
    actions.choose(aVersion(5), "copy");
    expect(copyVersion).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: "unit-1" }), expect.objectContaining({ number: 5 }));
    expect(host.copy).not.toHaveBeenCalled();
    expect(actions.copy(aVersion(7))).toBe(false); expect(copyVersion).toHaveBeenCalledOnce();
  });
  it("stores it with a note in the person's own words, called as asked, says that it is not in use, and shows the new one", async () => {
    host.copy.mockResolvedValue(aVersion(8, { source: "copy", note: "以 v5.0.0 为准", base: 7, label: "v7.0.1" }));
    const { actions, go, loadSoon, activate } = await actionsFor(unitItem(aUnit()));
    expect(await actions.copyAs(aVersion(5, { label: "v4.1.0" }), "v7.0.1")).toBe(true);
    expect(host.copy).toHaveBeenCalledExactlyOnceWith("unit-1", 5, 7, "以 v4.1.0 为准", "v7.0.1");
    expect(host.toast).toHaveBeenCalledExactlyOnceWith("已存成 v7.0.1，还没有换上。");
    expect(loadSoon).toHaveBeenCalledOnce(); expect(go).toHaveBeenLastCalledWith({ kind: "unit", id: "unit-1", tab: "versions", version: 8 });
    expect(activate).not.toHaveBeenCalled(); expect(host.confirm).not.toHaveBeenCalled();
  });
  it("stores one at a time", async () => {
    let answer!: (value: unknown) => void;
    host.copy.mockReturnValue(new Promise(resolve => { answer = resolve; }));
    const { actions } = await actionsFor(unitItem(aUnit()));
    const first = actions.copyAs(aVersion(5));
    expect(await actions.copyAs(aVersion(4))).toBe(""); expect(actions.copy(aVersion(4))).toBe(false); expect(host.copy).toHaveBeenCalledOnce();
    answer(aVersion(8)); expect(await first).toBe(true);
  });
  it("says why it was not stored, and looks again when there is a newer version; a label that will not do is the dialog's to say", async () => {
    const { actions, go, loadSoon } = await actionsFor(unitItem(aUnit()));
    for (const [cause, said] of [[refused("NO_CHANGES"), "v5.0.0 和最新的一版一样，不用再存。"], [refused("", 404), "这里的服务端还不能这样存一版。"], [refused("VERSION_STALE", 409, { latest: 9 }), "已经有 v9.0.0 了"]] as const) {
      host.copy.mockRejectedValueOnce(cause); host.toast.mockReset();
      expect(await actions.copyAs(aVersion(5))).toBe("");
      expect(host.toast).toHaveBeenCalledExactlyOnceWith(expect.stringContaining(said), { tone: "error" });
    }
    host.copy.mockRejectedValueOnce(refused("VERSION_LABEL_TAKEN", 409, { label: "v7.0.0", latest: "v7.0.0" })); host.toast.mockReset();
    expect(await actions.copyAs(aVersion(5), "v7.0.0")).toBe("已经有 v7.0.0 了"); expect(host.toast).not.toHaveBeenCalled();
    expect(go).not.toHaveBeenCalled(); expect(loadSoon).toHaveBeenCalledOnce();
  });
});
