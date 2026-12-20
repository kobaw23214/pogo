import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, h, nextTick, ref } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import type { BackupList, UnitBackup } from "@/api/webUnits";

const host = vi.hoisted(() => ({ backups: vi.fn(), backUp: vi.fn(), restoreData: vi.fn(), deleteBackup: vi.fn(), downloadBackup: vi.fn(), uploadBackup: vi.fn(), confirm: vi.fn(), toast: vi.fn() }));
vi.mock("@/api/webUnits", async original => ({
  ...await original<object>(),
  webUnitsApi: { backups: host.backups, backUp: host.backUp, restoreData: host.restoreData, deleteBackup: host.deleteBackup },
  downloadBackup: host.downloadBackup, uploadBackup: host.uploadBackup,
}));
vi.mock("@/components/base", async original => ({ ...await original<object>(), confirmAction: host.confirm, toast: host.toast }));
import { railMarks, serviceStatus, unitItem, type ServiceItem } from "./model";
import { webServicesPanelKey } from "./panelKey";
import { useUnitBackups } from "./useUnitBackups";
import { aUnit, at, HOUR, NOW } from "./testing";

beforeEach(async () => {
  vi.useFakeTimers(); vi.setSystemTime(NOW);
  for (const mock of Object.values(host)) mock.mockReset();
  host.confirm.mockResolvedValue(true);
  await setLocale("zh-CN");
});
afterEach(() => vi.useRealTimers());
const flush = async () => { for (let i = 0; i < 20; i++) await Promise.resolve(); await nextTick(); };
const backup = (id: string, extra: Partial<UnitBackup> = {}): UnitBackup => ({ id, kind: "made", generation: 3, files: 12, bytes: 3456, digest: "d", created_at: at(3 * HOUR), ...extra });
const listing = (backups: UnitBackup[], extra: Partial<BackupList> = {}): BackupList => ({ backups, limit: 5, ...extra });
const refused = (code: string, status = 409, details: Record<string, unknown> = {}) => Object.assign(new Error(`${code}: in English`), { status, ...(code ? { code } : {}), details: { details } });

async function mount(start: ServiceItem, shown = true) {
  const adopt = vi.fn(), loadSoon = vi.fn(), unitBusy = ref<Record<string, string>>({});
  let backups!: ReturnType<typeof useUnitBackups>;
  const app = createSSRApp({ render: () => h({ setup() { backups = useUnitBackups(() => start, () => shown); return () => null; } }) }).use(i18n);
  app.provide(webServicesPanelKey, { unitBusy, adopt, loadSoon } as never);
  await renderToString(app); await flush();
  return { backups, adopt, unitBusy, loadSoon };
}

describe("a standing service's backups", () => {
  it("are read when it is shown, newest first, with how many may be kept", async () => {
    host.backups.mockResolvedValue(listing([backup("bak_2"), backup("bak_1", { kind: "uploaded" })]));
    const { backups } = await mount(unitItem(aUnit()));
    expect(host.backups).toHaveBeenCalledExactlyOnceWith("unit-1", expect.any(AbortSignal));
    expect(backups.backups.value.map(one => one.id)).toEqual(["bak_2", "bak_1"]);
    expect(backups.limit.value).toBe(5); expect(backups.full.value).toBe(false); expect(backups.empty.value).toBe(false);
    host.backups.mockResolvedValue(listing(Array.from({ length: 5 }, (_, n) => backup(`bak_${n}`))));
    await backups.load(); expect(backups.full.value).toBe(true);
    // The server writes an empty list as null.
    host.backups.mockResolvedValue({ backups: null, limit: 5 }); await backups.load(); expect(backups.backups.value).toEqual([]);
  });
  it("are not asked for where the panel is not shown", async () => {
    await mount(unitItem(aUnit()), false);
    expect(host.backups).not.toHaveBeenCalled();
  });
  it("are nothing on a platform that cannot keep them, and say why they could not be read", async () => {
    for (const cause of [refused("FEATURE_UNAVAILABLE"), refused("", 404)]) {
      host.backups.mockRejectedValueOnce(cause);
      const { backups } = await mount(unitItem(aUnit()));
      expect(backups.unsupported.value).toBe(true); expect(backups.failure.value).toBe("");
    }
    host.backups.mockRejectedValueOnce(refused("RUNNER_UNAVAILABLE", 503));
    const { backups } = await mount(unitItem(aUnit()));
    expect(backups.unsupported.value).toBe(false); expect(backups.failure.value).toBe("连不上运行服务的那一部分");
  });
});

describe("backing up now", () => {
  it("waits on a long one by asking again with the same operation, and reads the list again", async () => {
    host.backups.mockResolvedValue(listing([]));
    host.backUp.mockResolvedValueOnce({ state: "running", operation_id: "x" }).mockResolvedValueOnce({ state: "done", operation_id: "x", backup: backup("bak_1") });
    const { backups } = await mount(unitItem(aUnit()));
    expect(await backups.backUp()).toBe(true);
    expect(host.backUp).toHaveBeenCalledTimes(2);
    const [first, second] = host.backUp.mock.calls;
    expect(first![0]).toBe("unit-1"); expect(second![1]).toBe(first![1]); expect(first![1]).toMatch(/^backup-/);
    expect(host.toast).toHaveBeenCalledExactlyOnceWith("已备份。");
    expect(host.backups).toHaveBeenCalledTimes(2);
  });
  it("says why one was refused, in the words of a service's data", async () => {
    host.backups.mockResolvedValue(listing([]));
    const { backups } = await mount(unitItem(aUnit()));
    for (const [cause, said] of [[refused("RUNNER_CAPACITY", 429), "同时在备份或恢复的太多了，过一会儿再来。"], [refused("QUOTA_EXCEEDED", 409, { oldest: "bak_1" }), "备份已经留满了，先删一份"], [refused("NO_DATA"), "服务还没启动过，没有运行数据"], [refused("DATA_BUSY"), "正在备份或恢复，等它做完"]] as const) {
      host.backUp.mockRejectedValueOnce(cause); host.toast.mockReset();
      expect(await backups.backUp()).toBe(false);
      expect(host.toast).toHaveBeenCalledExactlyOnceWith(said, { tone: "error" });
    }
  });
  it("is held while a version is put into use, data is put back, or something else is done to it", async () => {
    host.backups.mockResolvedValue(listing([backup("bak_1")]));
    for (const start of [unitItem(aUnit({ activation: { version: 8, state: "building", at: at() } })), unitItem(aUnit({ state: "stopping", phase: "restoring" }))]) {
      const { backups } = await mount(start);
      expect(backups.held.value).toBe(true);
      expect(await backups.backUp()).toBe(false); expect(await backups.restore(backup("bak_1"))).toBe(false);
    }
    const { backups, unitBusy } = await mount(unitItem(aUnit()));
    unitBusy.value = { "unit-1": "restart" }; expect(backups.held.value).toBe(true);
    expect(host.backUp).not.toHaveBeenCalled(); expect(host.restoreData).not.toHaveBeenCalled();
  });
});

describe("a tar brought in", () => {
  it("is a tar only, and says how far it has gone", async () => {
    host.backups.mockResolvedValue(listing([]));
    const { backups } = await mount(unitItem(aUnit()));
    expect(await backups.upload(new File(["x"], "data.tar.gz"))).toBe(false);
    expect(host.uploadBackup).not.toHaveBeenCalled(); expect(host.toast).toHaveBeenCalledExactlyOnceWith("只收 .tar 文件（不收 .tar.gz）。", { tone: "error" });
    let finish!: (value: unknown) => void;
    host.uploadBackup.mockImplementation((_id: string, _file: File, options: { onProgress: (loaded: number, total: number) => void }) => { options.onProgress(30, 120); return new Promise(resolve => { finish = resolve; }); });
    const going = backups.upload(new File(["x"], "data.tar"));
    expect(backups.uploading.value).toBe(25);
    expect(host.uploadBackup).toHaveBeenCalledExactlyOnceWith("unit-1", expect.any(File), expect.objectContaining({ operationId: expect.stringMatching(/^upload-/) }));
    finish(backup("bak_9", { kind: "uploaded" })); expect(await going).toBe(true);
    expect(backups.uploading.value).toBeNull(); expect(host.toast).toHaveBeenLastCalledWith("已上传这份备份。");
  });
});

describe("putting a backup back", () => {
  it("asks first, in words that are true of the service now, and takes in what the server says of it", async () => {
    host.backups.mockResolvedValue(listing([backup("bak_1")]));
    host.restoreData.mockResolvedValue(aUnit({ state: "stopping", phase: "restoring" }));
    const { backups, adopt } = await mount(unitItem(aUnit()));
    host.confirm.mockResolvedValueOnce(false);
    expect(await backups.restore(backup("bak_1"))).toBe(false); expect(host.restoreData).not.toHaveBeenCalled();
    expect(host.confirm).toHaveBeenLastCalledWith({ title: "恢复这份备份？", body: "这份备份（今天 07:00）会换掉现在的运行数据：先停止服务，把现在的数据自动留一份，换好以后再启动 v7.0.0。中间会断一会儿；版本不跟着变。", confirm: "恢复", cancel: "取消", sheet: true });
    expect(await backups.restore(backup("bak_1"))).toBe(true);
    expect(host.restoreData).toHaveBeenCalledExactlyOnceWith("unit-1", "bak_1", expect.stringMatching(/^restore-/));
    expect(adopt).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ phase: "restoring" }));
    const stopped = await mount(unitItem(aUnit({ state: "stopped", running: false })));
    expect(stopped.backups.consequence(backup("bak_1"))).toBe("这份备份（今天 07:00）会换掉现在的运行数据，现在的数据会先自动留一份。服务现在没有在跑，换好以后照样停着。");
  });
  it("says how the last one went while it runs, and for a day after", async () => {
    const restore = (extra: Record<string, unknown>) => listing([backup("bak_1")], { restore: { operation_id: "o", backup_id: "bak_1", state: "restored", created_at: at(HOUR), finished_at: at(HOUR), ...extra } });
    host.backups.mockResolvedValue(restore({ state: "restoring", finished_at: undefined }));
    const { backups, loadSoon } = await mount(unitItem(aUnit({ state: "stopping", phase: "restoring" })));
    expect(backups.restoreLine.value).toEqual({ text: "正在恢复备份（今天 07:00）…", tone: "busy" }); expect(loadSoon).not.toHaveBeenCalled();
    // Asked again while it runs.
    host.backups.mockResolvedValue(restore({ previous_id: "pre_1" }));
    await vi.advanceTimersByTimeAsync(2000); await flush();
    expect(host.backups).toHaveBeenCalledTimes(2); expect(loadSoon).toHaveBeenCalledOnce(); // the service's record changed with it
    expect(backups.restoreLine.value).toEqual({ text: "已恢复备份（今天 07:00）。恢复前的数据自动留了一份。", tone: "good" });
    host.backups.mockResolvedValue(restore({ state: "failed", error: { code: "DATA_TIMEOUT", message: "" } })); await backups.load();
    expect(backups.restoreLine.value).toEqual({ text: "恢复没成：花的时间太长，停下了", tone: "bad" });
    host.backups.mockResolvedValue(restore({ created_at: at(30 * HOUR), finished_at: at(30 * HOUR) })); await backups.load();
    expect(backups.restoreLine.value).toBeNull();
    await vi.advanceTimersByTimeAsync(10_000); expect(host.backups).toHaveBeenCalledTimes(4);
  });
});

describe("a backup taken out or deleted", () => {
  it("is deleted on a yes only", async () => {
    host.backups.mockResolvedValue(listing([backup("bak_1")]));
    const { backups } = await mount(unitItem(aUnit()));
    host.confirm.mockResolvedValueOnce(false);
    expect(await backups.remove(backup("bak_1"))).toBe(false); expect(host.deleteBackup).not.toHaveBeenCalled();
    expect(host.confirm).toHaveBeenLastCalledWith({ title: "删除这份备份？", body: "这份备份（今天 07:00）删了就找不回来。", confirm: "删除", cancel: "取消", danger: true, sheet: true });
    expect(await backups.remove(backup("bak_1"))).toBe(true);
    expect(host.deleteBackup).toHaveBeenCalledExactlyOnceWith("unit-1", "bak_1"); expect(host.toast).toHaveBeenLastCalledWith("已删除这份备份。");
  });
  it("is taken out under the name the server gives, and one that is gone is read again", async () => {
    host.backups.mockResolvedValue(listing([backup("bak_1")]));
    const { backups } = await mount(unitItem(aUnit()));
    host.downloadBackup.mockResolvedValueOnce("Orders-data-20261126.tar");
    expect(await backups.save(backup("bak_1"))).toBe(true); expect(host.toast).toHaveBeenLastCalledWith("已下载 Orders-data-20261126.tar");
    host.downloadBackup.mockRejectedValueOnce(refused("BACKUP_NOT_FOUND", 404));
    expect(await backups.save(backup("bak_1"))).toBe(false); expect(host.toast).toHaveBeenLastCalledWith("这份备份已经没有了", { tone: "error" });
    await flush(); expect(host.backups).toHaveBeenCalledTimes(2);
  });
});

describe("a service whose data is put back", () => {
  it("says so, instead of that it stops, and counts as busy", () => {
    const item = unitItem(aUnit({ state: "stopping", phase: "restoring" }));
    expect(serviceStatus(item)).toMatchObject({ key: "restoring", dot: "starting" });
    expect(railMarks([item]).busy).toBe(1);
    expect(serviceStatus(unitItem(aUnit({ state: "stopped", running: false, phase: "restoring" }))).key).toBe("stopped");
  });
});
