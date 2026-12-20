import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, ref, type EffectScope } from "vue";
import { setLocale } from "@/i18n";
import type { WebServicesAdminApi } from "@/api/webServicesAdmin";
import { toastStore } from "@/components/base/toastStore";
import { fakeApi, fakeDependencies, fakeNetwork, networkService, preview, restart } from "./testing";
import { useNetworkServices } from "./useNetworkServices";
import { PREVIEW_DELAY_MS } from "./useWebServicesAdmin";
import { SECTIONS_WAIT_MS, useWebServicesPage } from "./useWebServicesPage";

let scopes: EffectScope[] = [];
beforeEach(() => { vi.useFakeTimers(); setLocale("zh-CN"); });
afterEach(() => {
  for (const scope of scopes.splice(0)) scope.stop();
  vi.restoreAllMocks();
  vi.useRealTimers();
});
const settle = () => vi.advanceTimersByTimeAsync(0);
const refusal = (status: number, code: string, message = "the server's own words") => Object.assign(new Error(message), { status, code });
function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}

async function open(fakes: { policy?: ReturnType<typeof fakeApi>; deps?: ReturnType<typeof fakeDependencies>; network?: ReturnType<typeof fakeNetwork> } = {}) {
  const { policy = fakeApi(), deps = fakeDependencies(), network = fakeNetwork() } = fakes;
  const active = ref(true);
  const scope = effectScope();
  scopes.push(scope);
  const store = scope.run(() => useWebServicesPage({ active: () => active.value, api: { ...policy.api, ...network.api } as WebServicesAdminApi, dependenciesApi: deps.api }))!;
  await settle();
  return { store, active, policy, deps, network };
}

describe("the page as a whole", () => {
  it("is shown when all that may be on it is known, and does not wait for long", async () => {
    const slow = fakeDependencies();
    const answer = deferred<Awaited<ReturnType<typeof slow.api.state>>>();
    slow.api.state.mockImplementationOnce(async () => answer.promise);
    const { store } = await open({ deps: slow });
    expect(store.ready.value).toBe(false);
    answer.resolve(slow.held.state);
    await settle();
    expect(store.ready.value).toBe(true);

    const late = fakeNetwork();
    const services = deferred<{ services: [] }>();
    late.api.network.mockImplementationOnce(async () => services.promise);
    const second = await open({ network: late });
    expect(second.store.ready.value).toBe(false);
    services.resolve({ services: [] });
    await settle();
    expect(second.store.ready.value).toBe(true);

    const never = fakeDependencies();
    never.api.state.mockImplementation(() => new Promise(() => {}));
    const other = await open({ deps: never });
    await vi.advanceTimersByTimeAsync(SECTIONS_WAIT_MS - 1);
    expect(other.store.ready.value).toBe(false);
    await vi.advanceTimersByTimeAsync(1);
    expect(other.store.ready.value).toBe(true);
  });

  it("waits for the policy however long, and for a section that is refused not at all", async () => {
    const policy = fakeApi();
    policy.api.settings.mockRejectedValue(refusal(503, "FEATURE_DISABLED"));
    const { store, deps: unasked, network: unread } = await open({ policy });
    await vi.advanceTimersByTimeAsync(SECTIONS_WAIT_MS * 2);
    // And asks for nothing else where Web services are not set up.
    expect([unasked.api.state.mock.calls.length, unread.api.network.mock.calls.length]).toEqual([0, 0]);
    expect([store.ready.value, store.loadMessage.value]).toEqual([false, "这里还没有开 Web 服务。要由安装 Pogo 的人配好网关和 runner，步骤在安装说明里。"]);

    const deps = fakeDependencies(), network = fakeNetwork();
    deps.api.state.mockRejectedValue(refusal(503, "FEATURE_DISABLED"));
    network.api.network.mockRejectedValue(refusal(404, ""));
    const without = await open({ deps, network });
    expect([without.store.ready.value, without.store.dependencies.off.value, without.store.network.off.value]).toEqual([true, true, true]);
  });

  it("counts and discards the two together", async () => {
    const { store } = await open();
    store.policy.set("max_total", 32);
    store.dependencies.edit("go", { url: "https://goproxy.io", allowPrivate: true });
    expect(store.changeCount.value).toBe(3);
    store.discard();
    expect([store.changeCount.value, store.policy.valueOf("max_total"), store.dependencies.draft("go").url]).toEqual([0, 16, "https://goproxy.cn"]);
  });

  it("saves both and says so once", async () => {
    const { store, policy, deps } = await open();
    const shown = vi.spyOn(toastStore, "show");
    store.policy.set("max_total", 32);
    store.dependencies.edit("go", { url: "https://goproxy.io" });
    await vi.advanceTimersByTimeAsync(PREVIEW_DELAY_MS);
    await store.save();
    expect([policy.api.save.mock.calls.length, deps.api.save.mock.calls.length, store.changeCount.value]).toEqual([1, 1, 0]);
    expect(shown.mock.calls.map(([text]) => text)).toEqual(["Web 服务的设置已保存"]);
  });

  it("saves only what is changed", async () => {
    const { store, policy, deps } = await open();
    const shown = vi.spyOn(toastStore, "show");
    store.dependencies.edit("go", { url: "https://goproxy.io" });
    await store.save();
    store.policy.set("max_total", 32);
    await vi.advanceTimersByTimeAsync(PREVIEW_DELAY_MS);
    await store.save();
    expect([policy.api.save.mock.calls.length, deps.api.save.mock.calls.length]).toEqual([1, 1]);
    expect(shown.mock.calls).toHaveLength(2);
  });

  it("saves nothing while the policy's part is held back, and both with the second press", async () => {
    const policy = fakeApi();
    policy.api.preview.mockImplementation(async (next) => preview(next, { restarts: [restart("工作台")] }));
    const { store, deps } = await open({ policy });
    store.policy.set("memory_mib", 1024);
    store.dependencies.edit("go", { url: "https://goproxy.io" });
    await store.save();
    expect([store.policy.held.value, policy.api.save.mock.calls.length, deps.api.save.mock.calls.length, store.changeCount.value]).toEqual([true, 0, 0, 2]);
    await store.save();
    expect([policy.api.save.mock.calls.length, deps.api.save.mock.calls.length, store.changeCount.value]).toEqual([1, 1, 0]);
  });

  it("saves nothing while something typed for a repository cannot be saved", async () => {
    const { store, policy, deps } = await open();
    store.policy.set("max_total", 32);
    store.dependencies.edit("go", { url: "goproxy.io" });
    await vi.advanceTimersByTimeAsync(PREVIEW_DELAY_MS);
    await store.save();
    expect([policy.api.save.mock.calls.length, deps.api.save.mock.calls.length, store.dependencies.blocked.value]).toEqual([0, 0, "go"]);
  });

  it("does not go on to the repositories when the policy is refused", async () => {
    const { store, policy, deps } = await open();
    policy.api.save.mockRejectedValueOnce(refusal(400, "INVALID_SETTINGS"));
    store.policy.set("max_total", 32);
    store.dependencies.edit("go", { url: "https://goproxy.io" });
    await vi.advanceTimersByTimeAsync(PREVIEW_DELAY_MS);
    await store.save();
    expect([deps.api.save.mock.calls.length, store.changeCount.value]).toEqual([0, 2]);
  });

  it("is saving while either is, and takes no second press", async () => {
    const { store, deps } = await open();
    const slow = deferred<Awaited<ReturnType<typeof deps.api.save>>>();
    deps.api.save.mockImplementationOnce(async () => slow.promise);
    store.dependencies.edit("go", { url: "https://goproxy.io" });
    const saved = store.save();
    expect(store.saving.value).toBe(true);
    await store.save();
    slow.resolve(deps.held.state.repositories[1]!);
    await saved;
    expect([deps.api.save.mock.calls.length, store.saving.value]).toEqual([1, false]);
  });

  it("reads the rest once the policy is there after all", async () => {
    const policy = fakeApi();
    policy.api.settings.mockRejectedValueOnce(refusal(503, "FEATURE_DISABLED"));
    const { store, deps, network } = await open({ policy });
    await store.load();
    await settle();
    expect([store.ready.value, deps.api.state.mock.calls.length, network.api.network.mock.calls.length]).toEqual([true, 1, 1]);
  });

  it("reads all three again", async () => {
    const { store, policy, deps, network } = await open();
    await store.load();
    expect([policy.api.settings.mock.calls.length, deps.api.state.mock.calls.length, network.api.network.mock.calls.length]).toEqual([2, 2, 2]);
  });
});

describe("the services on the new network", () => {
  async function openNetwork(network = fakeNetwork({ services: [networkService("报表", { unit: "wu_1", account: "zhou" }), networkService("工作台")] })) {
    const active = ref(true);
    const scope = effectScope();
    scopes.push(scope);
    const store = scope.run(() => useNetworkServices({ active: () => active.value, api: network.api }))!;
    await settle();
    return { store, active, network };
  }

  it("reads them once it is on screen and again when it comes back", async () => {
    const { store, active, network } = await openNetwork();
    expect(store.services.value?.map((row) => row.name)).toEqual(["报表", "工作台"]);
    active.value = false;
    await settle();
    active.value = true;
    await settle();
    expect(network.api.network).toHaveBeenCalledTimes(2);
  });

  it("stops all of them, says what it came to, and reads what is left", async () => {
    const network = fakeNetwork({ services: [networkService("报表"), networkService("工作台")], outcome: { stopped: 1, failed: [{ service_id: "ws_工作台", name: "工作台", owner: "k", code: "STOP_UNCONFIRMED", message: "x" }] } });
    const { store, active } = await openNetwork(network);
    await store.stop();
    expect([store.outcome.value?.stopped, store.outcome.value?.failed.length, store.services.value?.map((row) => row.name), store.stopping.value]).toEqual([1, 1, ["工作台"], false]);
    // What it came to is not news the next time the page is opened.
    active.value = false;
    await settle();
    active.value = true;
    await settle();
    expect(store.outcome.value).toBeNull();
  });

  it("stops once however often it is pressed, and is not read in between", async () => {
    const { store, active, network } = await openNetwork();
    const slow = deferred<{ stopped: number; failed: [] }>();
    network.api.stopNetwork.mockImplementationOnce(async () => slow.promise);
    const stopped = store.stop();
    void store.stop();
    active.value = false;
    await settle();
    active.value = true;
    await settle();
    expect([network.api.stopNetwork.mock.calls.length, network.api.network.mock.calls.length, store.stopping.value]).toEqual([1, 1, true]);
    slow.resolve({ stopped: 2, failed: [] });
    await stopped;
    expect([store.outcome.value?.stopped, network.api.network.mock.calls.length]).toEqual([2, 2]);
  });

  it("says when it could not be stopped or read", async () => {
    const { store, network } = await openNetwork();
    network.api.stopNetwork.mockRejectedValueOnce(refusal(503, "RUNNER_UNAVAILABLE"));
    await store.stop();
    expect([store.stopProblem.value?.code, store.outcome.value, store.services.value?.length]).toEqual(["RUNNER_UNAVAILABLE", null, 2]);
    await store.stop();
    expect([store.stopProblem.value, store.outcome.value?.stopped]).toEqual([null, 2]);

    const broken = fakeNetwork();
    broken.api.network.mockRejectedValue(refusal(500, "INTERNAL"));
    const other = await openNetwork(broken);
    expect([other.store.off.value, other.store.known.value, other.store.problem.value?.status]).toEqual([false, true, 500]);
  });

  it("is not there where the server has not got it, or for who may not see it", async () => {
    for (const cause of [refusal(503, "FEATURE_DISABLED"), refusal(404, ""), refusal(403, "")]) {
      const network = fakeNetwork();
      network.api.network.mockRejectedValue(cause);
      expect((await openNetwork(network)).store.off.value).toBe(true);
    }
  });

  it("goes by what was read last", async () => {
    const { store, network } = await openNetwork();
    const slow = deferred<{ services: ReturnType<typeof networkService>[] }>();
    network.api.network.mockImplementationOnce(async () => slow.promise);
    const first = store.load();
    await store.load();
    slow.resolve({ services: [] });
    await first;
    expect([store.services.value?.length, store.loading.value]).toEqual([2, false]);
  });

  it("does without lists that are left out", async () => {
    const network = fakeNetwork();
    network.api.network.mockResolvedValue({} as never);
    network.api.stopNetwork.mockResolvedValue({ stopped: 0 } as never);
    const { store } = await openNetwork(network);
    await store.stop();
    expect([store.services.value, store.outcome.value]).toEqual([[], { stopped: 0, failed: [] }]);
  });
});
