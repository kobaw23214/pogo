import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, ref, type EffectScope } from "vue";
import { setLocale } from "@/i18n";
import type { SettingsPreview, WebServicePolicy } from "@/api/webServicesAdmin";
import { toastStore } from "@/components/base/toastStore";
import { fakeApi, oldView, policy, preview, restart, state, view } from "./testing";
import { PREVIEW_DELAY_MS, RESTART_POLL_MS, useWebServicesAdmin } from "./useWebServicesAdmin";

let scopes: EffectScope[] = [];
beforeEach(() => { vi.useFakeTimers(); setLocale("zh-CN"); });
afterEach(() => {
  for (const scope of scopes.splice(0)) scope.stop();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

const settle = () => vi.advanceTimersByTimeAsync(0);
const rest = () => vi.advanceTimersByTimeAsync(PREVIEW_DELAY_MS);

async function open(fake = fakeApi()) {
  const active = ref(true);
  const scope = effectScope();
  scopes.push(scope);
  const store = scope.run(() => useWebServicesAdmin({ active: () => active.value, api: fake.api }))!;
  await settle();
  return { store, active, scope, ...fake };
}

function deferred<T>() {
  let resolve!: (value: T) => void, reject!: (cause: unknown) => void;
  const promise = new Promise<T>((done, fail) => { resolve = done; reject = fail; });
  return { promise, resolve, reject };
}
const refusal = (status: number, code: string, message: string) => Object.assign(new Error(message), { status, code });

describe("reading the page", () => {
  it("reads the settings and the types once it is on screen, and again when it comes back", async () => {
    const fake = fakeApi();
    const active = ref(false);
    const scope = effectScope();
    scopes.push(scope);
    const store = scope.run(() => useWebServicesAdmin({ active: () => active.value, api: fake.api }))!;
    await settle();
    expect(fake.api.settings).not.toHaveBeenCalled();
    active.value = true;
    await settle();
    expect(store.state.value?.settings).toEqual(policy());
    expect(store.types.value).toEqual(view());
    active.value = false;
    await settle();
    active.value = true;
    await settle();
    expect([fake.api.settings.mock.calls.length, fake.api.capabilities.mock.calls.length]).toEqual([2, 2]);
  });

  it("says in the page's words why there is nothing to show", async () => {
    const fake = fakeApi();
    fake.api.settings.mockRejectedValueOnce(refusal(403, "", "forbidden"));
    const { store } = await open(fake);
    expect([store.state.value, store.loadMessage.value]).toEqual([null, "只有平台管理员能看这一页。"]);
    fake.api.settings.mockRejectedValueOnce(refusal(503, "FEATURE_DISABLED", "managed websites are not configured on this deployment"));
    const again = store.load();
    // Trying again shows that it is trying.
    expect(store.loadMessage.value).toBe("");
    await again;
    expect(store.loadMessage.value).toMatch(/还没有开 Web 服务/);
    fake.api.settings.mockRejectedValueOnce(new Error("network"));
    await store.load();
    expect(store.loadMessage.value).toBe("network");
    await store.load();
    expect([store.loadMessage.value, store.state.value?.settings]).toEqual(["", policy()]);
  });

  it("shows the settings when only the types cannot be read", async () => {
    const fake = fakeApi();
    fake.api.capabilities.mockRejectedValueOnce(new Error("no answer"));
    const { store } = await open(fake);
    expect([store.loadMessage.value, store.types.value, store.typesProblem.value?.message]).toEqual(["", null, "no answer"]);
    await store.readTypes();
    expect([store.types.value, store.typesProblem.value]).toEqual([view(), null]);
  });

  it("works against a runner and a gateway from before Web services", async () => {
    const { store } = await open(fakeApi({ state: state({ build_limits: undefined }), view: oldView() }));
    expect(store.types.value?.negotiated).toBe(false);
    expect(store.valueOf("max_cpus")).toBe(2);
    store.set("max_total", 32);
    expect(store.changeCount.value).toBe(1);
  });
});

describe("saying what a save would do", () => {
  it("asks once the draft has rested, for exactly what would be saved", async () => {
    const { store, api } = await open();
    store.set("memory_mib", 1024);
    await vi.advanceTimersByTimeAsync(PREVIEW_DELAY_MS - 1);
    expect(api.preview).not.toHaveBeenCalled();
    store.set("cpus", 2);
    await rest();
    expect(api.preview).toHaveBeenCalledOnce();
    expect(api.preview.mock.calls[0]![0]).toEqual(policy({ memory_mib: 1024, cpus: 2 }));
    expect(store.changeCount.value).toBe(2);
  });

  it("says nothing when no service is touched", async () => {
    const { store } = await open();
    store.set("max_total", 32);
    await rest();
    expect([store.impact.value, store.previewProblem.value]).toEqual([null, null]);
  });

  it("sorts what a save would do into restarted, left as it is, and over a ceiling", async () => {
    const { store, api } = await open();
    const over = { ...restart("报表"), excess: [{ field: "cpus", own: 2, running: 2, limit: 1 }], restarted: false };
    api.preview.mockImplementation(async (next) => preview(next, {
      restarts: [restart("工作台"), restart("旧的", { error: { code: "WORKSPACE_UNAVAILABLE", message: "gone" } })], over_limit: [over],
    }));
    store.set("memory_mib", 1024);
    await rest();
    const { restarts, kept, overLimit } = store.impact.value!;
    expect([restarts, kept, overLimit].map((rows) => rows.map((row) => row.name))).toEqual([["工作台"], ["旧的"], ["报表"]]);
  });

  it("drops an answer about an earlier draft, and one on its way", async () => {
    const { store, api } = await open();
    const slow = deferred<SettingsPreview>();
    api.preview.mockImplementationOnce(() => slow.promise);
    store.set("memory_mib", 1024);
    await rest();
    store.set("memory_mib", 2048);
    await settle();
    expect(api.preview.mock.calls[0]![1]!.aborted).toBe(true);
    slow.resolve(preview(policy(), { restarts: [restart("工作台")] }));
    await settle();
    expect(store.impact.value).toBeNull();
    await rest();
    expect(api.preview.mock.calls[1]![0]).toEqual(policy({ memory_mib: 2048 }));
  });

  it("forgets it when the edits are taken back or given up", async () => {
    const { store, api } = await open();
    api.preview.mockImplementation(async (next) => preview(next, { restarts: [restart("工作台")] }));
    store.set("memory_mib", 1024);
    await rest();
    expect(store.impact.value).not.toBeNull();
    store.set("memory_mib", 512);
    await settle();
    expect([store.changeCount.value, store.impact.value]).toEqual([0, null]);
    store.set("cpus", 2);
    await rest();
    store.discard();
    await settle();
    expect([store.changeCount.value, store.impact.value, store.valueOf("cpus")]).toEqual([0, null, 1]);
  });

  it("says when it could not be worked out, and asks again", async () => {
    const { store, api } = await open();
    api.preview.mockRejectedValueOnce(refusal(503, "", "busy"));
    store.set("memory_mib", 1024);
    await rest();
    expect(store.previewProblem.value).toMatchObject({ status: 503, message: "busy" });
    store.askAgain();
    await settle();
    expect([store.previewProblem.value, api.preview.mock.calls.length]).toEqual([null, 2]);
  });
});

describe("saving", () => {
  it("sends the whole policy, as it is and not with zeroes, and is done", async () => {
    const { store, api, held } = await open(fakeApi({ state: state({ settings: policy({ max_cpus: 4, build_seconds: 1200 }) }) }));
    const shown = vi.spyOn(toastStore, "show");
    store.set("max_total", 32);
    store.set("build_seconds", 600);
    await rest();
    await store.save();
    expect(api.save).toHaveBeenCalledExactlyOnceWith(policy({ max_cpus: 4, max_total: 32 }));
    expect([store.changeCount.value, store.saving.value, held.state.settings.max_total]).toEqual([0, false, 32]);
    expect(shown.mock.calls[0]![0]).toBe("Web 服务的设置已保存");
  });

  it("sends numbers beyond where the lists stop as they are saved", async () => {
    const beyond = { build_cpus: 64, build_memory_mib: 262144, build_seconds: 86400, build_disk_mib: 1048576, max_cpus: 32, max_memory_mib: 65536, max_total: 9999 };
    const { store, api } = await open(fakeApi({ state: state({ settings: policy(beyond) }) }));
    store.set("max_per_session", 8);
    await rest();
    await store.save();
    expect(api.preview.mock.calls[0]![0]).toEqual(policy({ ...beyond, max_per_session: 8 }));
    expect(api.save).toHaveBeenCalledExactlyOnceWith(policy({ ...beyond, max_per_session: 8 }));
    expect([store.changeCount.value, store.valueOf("build_cpus")]).toEqual([0, 64]);
  });

  it("saves at once when what it would do has been said", async () => {
    const { store, api, restarted } = await open();
    const shown = vi.spyOn(toastStore, "show");
    api.preview.mockImplementation(async (next) => preview(next, { restarts: [restart("工作台")] }));
    restarted.push({ service_id: "ws_1", name: "工作台", state: "accepted", operation_id: "op_1" });
    store.set("memory_mib", 1024);
    await rest();
    await store.save();
    expect(api.save).toHaveBeenCalledOnce();
    expect(shown.mock.calls[0]![0]).toBe("设置已保存，正在重启 1 个服务");
    expect(store.restarts.value.map((row) => [row.name, row.state])).toEqual([["工作台", "accepted"]]);
  });

  it("waits for the answer when Save is pressed first, and saves when there is nothing to say", async () => {
    const { store, api } = await open();
    store.set("max_total", 32);
    const saving = store.save();
    expect(store.saving.value).toBe(true);
    await settle();
    await saving;
    expect([api.preview.mock.calls.length, api.save.mock.calls.length, store.held.value]).toEqual([1, 1, false]);
  });

  it("stops to say it when Save is pressed before it was known; the next press saves", async () => {
    const { store, api } = await open();
    api.preview.mockImplementation(async (next) => preview(next, { restarts: [restart("工作台")] }));
    store.set("memory_mib", 1024);
    await store.save();
    expect(api.save).not.toHaveBeenCalled();
    expect([store.held.value, store.saving.value, store.changeCount.value, store.impact.value?.restarts.length]).toEqual([true, false, 1, 1]);
    await store.save();
    expect(api.save).toHaveBeenCalledOnce();
    await settle();
    expect(store.held.value).toBe(false);
  });

  it("does the same when it could not be worked out", async () => {
    const { store, api } = await open();
    api.preview.mockRejectedValue(new Error("busy"));
    store.set("memory_mib", 1024);
    await store.save();
    expect([api.save.mock.calls.length, store.held.value]).toEqual([0, true]);
    await store.save();
    expect(api.save).toHaveBeenCalledOnce();
  });

  it("does not hold a save to what was said about another draft", async () => {
    const { store, api } = await open();
    store.set("max_total", 32);
    await rest();
    api.preview.mockImplementation(async (next) => preview(next, { restarts: [restart("工作台")] }));
    store.set("memory_mib", 1024);
    await store.save();
    expect([api.save.mock.calls.length, store.held.value]).toEqual([0, true]);
  });

  it("keeps the edits and says why when it is refused, until they change", async () => {
    const { store, api } = await open();
    api.save.mockRejectedValueOnce(refusal(400, "INVALID_SETTINGS", "storage is unavailable"));
    store.set("max_total", 32);
    await rest();
    await store.save();
    expect([store.saveProblem.value?.message, store.changeCount.value, store.saving.value]).toEqual(["storage is unavailable", 1, false]);
    store.set("max_total", 64);
    await settle();
    expect(store.saveProblem.value).toBeNull();
  });

  it("takes no edits while it is under way, and is not started twice", async () => {
    const { store, api } = await open();
    const slow = deferred<{ settings: WebServicePolicy; effects: { immediate: string[]; restart_required: string[] }; restarted: [] }>();
    api.save.mockImplementationOnce(() => slow.promise);
    store.set("max_total", 32);
    await rest();
    const saving = store.save();
    store.set("max_total", 64);
    await store.save();
    expect([store.valueOf("max_total"), api.save.mock.calls.length]).toEqual([32, 1]);
    slow.resolve({ settings: policy({ max_total: 32 }), effects: { immediate: [], restart_required: [] }, restarted: [] });
    await saving;
    expect(store.saving.value).toBe(false);
  });

  it("does nothing without a change", async () => {
    const { store, api } = await open();
    await store.save();
    expect([api.preview.mock.calls.length, api.save.mock.calls.length, store.held.value]).toEqual([0, 0, false]);
  });

  it("reads again what the policy comes to", async () => {
    const { store, api, held } = await open();
    store.set("cpus", 2);
    await rest();
    api.save.mockImplementationOnce(async (next) => {
      held.state = { ...held.state, settings: { ...next }, limits: { ...held.state.limits!, max_pids_limit: 1024 }, usage: { total: 9, users: {}, sessions: {} } };
      return { settings: { ...next }, effects: { immediate: [], restart_required: [] }, restarted: [] };
    });
    await store.save();
    expect([store.valueOf("max_pids_limit"), store.state.value?.usage.total]).toEqual([1024, 9]);
  });

  it("is not disturbed by a read that was under way", async () => {
    const { store, api, held } = await open(fakeApi({ state: state({ restarting: [{ service_id: "ws_1", name: "工作台", state: "running", operation_id: "op_1" }] }) }));
    store.set("max_total", 32);
    await rest();
    const late = deferred<{ state: typeof held.state }>(), slow = deferred<Awaited<ReturnType<typeof api.save>>>();
    api.settings.mockImplementationOnce(() => late.promise);
    await vi.advanceTimersByTimeAsync(RESTART_POLL_MS);
    api.save.mockImplementationOnce(() => slow.promise);
    const saving = store.save();
    late.resolve({ state: state({ settings: policy({ memory_mib: 4096 }) }) });
    await settle();
    expect([store.valueOf("memory_mib"), store.valueOf("max_total")]).toEqual([512, 32]);
    slow.resolve({ settings: policy({ max_total: 32 }), effects: { immediate: [], restart_required: [] }, restarted: [] });
    await saving;
  });
});

describe("the restarts a save set off", () => {
  const row = (over: object) => ({ service_id: "ws_1", name: "工作台", state: "accepted", operation_id: "op_1", ...over });

  it("are followed until they are over, and their outcome stays in sight", async () => {
    const { store, api, held } = await open(fakeApi({ state: state({ restarting: [row({ state: "running" })] }) }));
    expect(store.restarts.value.map((r) => r.state)).toEqual(["running"]);
    held.state = { ...held.state, restarting: [row({ state: "failed", error: { code: "X", message: "no" } })] };
    await vi.advanceTimersByTimeAsync(RESTART_POLL_MS);
    expect(store.restarts.value.map((r) => r.state)).toEqual(["failed"]);
    const calls = api.settings.mock.calls.length;
    await vi.advanceTimersByTimeAsync(5 * RESTART_POLL_MS);
    expect(api.settings.mock.calls.length).toBe(calls);
    // Following the restarts does not read the types over and over.
    expect(api.capabilities).toHaveBeenCalledOnce();
  });

  it("from an earlier visit are not news", async () => {
    const { store } = await open(fakeApi({ state: state({ restarting: [row({ state: "completed" }), row({ service_id: "ws_2", state: "failed", operation_id: "op_0" })] }) }));
    expect(store.restarts.value).toEqual([]);
  });

  it("that could not even be begun are said as well", async () => {
    const { store, held, restarted } = await open();
    const failed = row({ state: "failed", error: { code: "WORKSPACE_UNAVAILABLE", message: "gone" } });
    restarted.push(failed);
    store.set("max_total", 32);
    await rest();
    await store.save();
    expect(store.restarts.value).toEqual([failed]);
    expect(held.state.restarting).toEqual([failed]);
  });

  it("are not followed once a read comes in after the page went out of sight", async () => {
    const { active, api, held } = await open(fakeApi({ state: state({ restarting: [row({})] }) }));
    const late = deferred<{ state: typeof held.state }>();
    api.settings.mockImplementationOnce(() => late.promise);
    await vi.advanceTimersByTimeAsync(RESTART_POLL_MS);
    active.value = false;
    await settle();
    late.resolve({ state: held.state });
    await vi.advanceTimersByTimeAsync(3 * RESTART_POLL_MS);
    expect(api.settings).toHaveBeenCalledTimes(2);
  });

  it("are not followed while the page is out of sight, nor after it is gone", async () => {
    const { active, api, scope } = await open(fakeApi({ state: state({ restarting: [row({})] }) }));
    active.value = false;
    await settle();
    await vi.advanceTimersByTimeAsync(3 * RESTART_POLL_MS);
    expect(api.settings).toHaveBeenCalledOnce();
    active.value = true;
    await settle();
    scope.stop();
    await vi.advanceTimersByTimeAsync(3 * RESTART_POLL_MS);
    expect(api.settings).toHaveBeenCalledTimes(2);
  });

  it("do not take unsaved edits away while they are followed", async () => {
    const { store, held } = await open(fakeApi({ state: state({ restarting: [row({})] }) }));
    store.set("max_total", 32);
    // Another administrator saves something else meanwhile.
    held.state = { ...held.state, settings: policy({ memory_mib: 1024 }) };
    await vi.advanceTimersByTimeAsync(RESTART_POLL_MS);
    expect([store.valueOf("max_total"), store.valueOf("memory_mib"), store.changeCount.value]).toEqual([32, 1024, 1]);
  });

  it("do not bring back what was saved before: a read under way when Save was pressed is dropped", async () => {
    const { store, api, held } = await open(fakeApi({ state: state({ restarting: [row({})] }) }));
    store.set("max_total", 32);
    await rest();
    const late = deferred<{ state: typeof held.state }>();
    api.settings.mockImplementationOnce(() => late.promise);
    await vi.advanceTimersByTimeAsync(RESTART_POLL_MS);
    const before = { ...held.state };
    await store.save();
    late.resolve({ state: before });
    await settle();
    expect([store.state.value?.settings.max_total, store.changeCount.value]).toEqual([32, 0]);
  });

  it("do not wipe the reason a save failed", async () => {
    const { store, api } = await open(fakeApi({ state: state({ restarting: [row({})] }) }));
    api.save.mockRejectedValueOnce(new Error("disk full"));
    store.set("max_total", 32);
    await rest();
    await store.save();
    await vi.advanceTimersByTimeAsync(RESTART_POLL_MS);
    expect([store.saveProblem.value?.message, store.valueOf("max_total")]).toEqual(["disk full", 32]);
  });

  it("are followed on after one read failed", async () => {
    const { store, api, held } = await open(fakeApi({ state: state({ restarting: [row({})] }) }));
    api.settings.mockRejectedValueOnce(new Error("gone for a moment"));
    await vi.advanceTimersByTimeAsync(RESTART_POLL_MS);
    expect([store.loadMessage.value, store.restarts.value.length]).toEqual(["", 1]);
    held.state = { ...held.state, restarting: [row({ state: "completed" })] };
    await vi.advanceTimersByTimeAsync(RESTART_POLL_MS);
    expect(store.restarts.value.map((r) => r.state)).toEqual(["completed"]);
  });
});
