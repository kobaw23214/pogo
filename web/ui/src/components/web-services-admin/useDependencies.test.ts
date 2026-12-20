import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, ref, type EffectScope } from "vue";
import { setLocale } from "@/i18n";
import type { DependencyRepository, DependencyState, RepositoryCheck } from "@/api/webDependencies";
import { toastStore } from "@/components/base/toastStore";
import { dependencies, fakeDependencies, foundOk, repository } from "./testing";
import { CHECK_KEEPS_MS, COUNTING_POLL_MS, useDependencies } from "./useDependencies";

let scopes: EffectScope[] = [];
beforeEach(() => { vi.useFakeTimers(); setLocale("zh-CN"); });
afterEach(() => {
  for (const scope of scopes.splice(0)) scope.stop();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

const settle = () => vi.advanceTimersByTimeAsync(0);
async function open(fake = fakeDependencies()) {
  const active = ref(true);
  const scope = effectScope();
  scopes.push(scope);
  const store = scope.run(() => useDependencies({ active: () => active.value, api: fake.api }))!;
  await settle();
  return { store, active, scope, ...fake };
}
function deferred<T>() {
  let resolve!: (value: T) => void, reject!: (cause: unknown) => void;
  const promise = new Promise<T>((done, fail) => { resolve = done; reject = fail; });
  return { promise, resolve, reject };
}
const refusal = (status: number, code: string, message = "the server's own words", field?: string) => Object.assign(new Error(message), { status, code, ...(field ? { details: { error: message, code, details: { field } } } : {}) });
const timeout = foundOk({ ok: false, code: "timeout" });

describe("reading", () => {
  it("reads once it is on screen, and asks each repository that has an address", async () => {
    const fake = fakeDependencies();
    const active = ref(false);
    const scope = effectScope();
    scopes.push(scope);
    const store = scope.run(() => useDependencies({ active: () => active.value, api: fake.api }))!;
    await settle();
    expect([fake.api.state.mock.calls.length, store.known.value]).toEqual([0, false]);
    active.value = true;
    await settle();
    expect(store.repositories.value.map((row) => row.kind)).toEqual(["maven", "go", "pypi", "npm"]);
    expect(fake.api.test.mock.calls.map(([kind, settings]) => [kind, settings])).toEqual([["maven", null], ["go", null], ["npm", null]]);
    expect([store.checkOf("maven")?.code, store.checkOf("pypi")]).toEqual(["ok", undefined]);
  });

  it("asks again when it comes back only where the proxy has forgotten what it found, or that is a while ago", async () => {
    const { store, active, api, held } = await open();
    const comeBack = async () => {
      api.test.mockClear();
      active.value = false;
      await settle();
      active.value = true;
      await settle();
      return api.test.mock.calls.map(([kind]) => kind);
    };
    held.state.repositories = held.state.repositories.map((row) => (row.kind === "maven" ? { ...row, check: foundOk() } : row));
    // Maven's check was remembered; Go's and npm's are gone.
    expect(await comeBack()).toEqual(["go", "npm"]);
    expect(store.checkOf("go")?.code).toBe("ok");
    held.state.repositories = held.state.repositories.map((row) => (row.url ? { ...row, check: foundOk() } : row));
    expect(await comeBack()).toEqual([]);
    await vi.advanceTimersByTimeAsync(CHECK_KEEPS_MS);
    expect(await comeBack()).toEqual(["maven", "go", "npm"]);
  });

  it("asks nothing when the cache is read again", async () => {
    const { store, api, held } = await open();
    api.test.mockClear();
    held.state = { ...held.state, cache: { ...held.state.cache, entries: 7 } };
    await vi.advanceTimersByTimeAsync(CHECK_KEEPS_MS);
    await store.refresh();
    expect([api.test.mock.calls.length, store.state.value?.cache.entries]).toEqual([0, 7]);
  });

  it("asks all of them the first time, whatever the proxy remembers", async () => {
    const fake = fakeDependencies();
    fake.held.state.repositories = fake.held.state.repositories.map((row) => (row.url ? { ...row, check: foundOk() } : row));
    const { api } = await open(fake);
    expect(api.test).toHaveBeenCalledTimes(3);
  });

  it("does not ask what is being edited, or what is being asked", async () => {
    const { store, active, api } = await open();
    store.edit("go", { allowPrivate: true });
    const slow = deferred<RepositoryCheck>();
    api.test.mockClear();
    api.test.mockImplementation(async (kind) => (kind === "maven" ? slow.promise : foundOk()));
    void store.test("maven");
    active.value = false;
    await settle();
    active.value = true;
    await settle();
    expect(api.test.mock.calls.map(([kind]) => kind)).toEqual(["maven", "npm"]);
  });

  it("is not there where no proxy is set up, where the server does not know it, or for who may not see it", async () => {
    for (const cause of [refusal(503, "FEATURE_DISABLED"), refusal(404, ""), refusal(403, "")]) {
      const fake = fakeDependencies();
      fake.api.state.mockRejectedValue(cause);
      const { store } = await open(fake);
      expect([store.off.value, store.known.value, store.changeCount.value]).toEqual([true, true, 0]);
    }
  });

  it("says when the proxy does not answer, and keeps what is on screen when it does not answer again", async () => {
    const fake = fakeDependencies();
    fake.api.state.mockRejectedValueOnce(refusal(503, "DEPENDENCIES_UNAVAILABLE"));
    const { store, active, api } = await open(fake);
    expect([store.off.value, store.loadProblem.value?.code, store.state.value]).toEqual([false, "DEPENDENCIES_UNAVAILABLE", null]);
    await store.load();
    expect([store.loadProblem.value, store.repositories.value.length]).toEqual([null, 4]);
    api.state.mockRejectedValueOnce(refusal(503, "DEPENDENCIES_UNAVAILABLE"));
    active.value = false;
    await settle();
    active.value = true;
    await settle();
    expect([store.loadProblem.value?.code, store.repositories.value.length, store.off.value]).toEqual(["DEPENDENCIES_UNAVAILABLE", 4, false]);
  });

  it("looks again while the cache is being counted, without asking the repositories again", async () => {
    const fake = fakeDependencies();
    fake.held.state = dependencies({ cache: { ...dependencies().cache, counting: true, bytes: 1 } });
    const slow = deferred<RepositoryCheck>();
    fake.api.test.mockImplementation(async () => slow.promise);
    const { store, active, api, held } = await open(fake);
    await vi.advanceTimersByTimeAsync(COUNTING_POLL_MS);
    expect([api.state.mock.calls.length, api.test.mock.calls.length]).toEqual([2, 3]);
    held.state = dependencies();
    await vi.advanceTimersByTimeAsync(COUNTING_POLL_MS);
    expect(store.state.value?.cache.counting).toBeUndefined();
    await vi.advanceTimersByTimeAsync(COUNTING_POLL_MS * 3);
    expect(api.state).toHaveBeenCalledTimes(3);
    // Off screen it stops looking.
    held.state = dependencies({ cache: { ...dependencies().cache, counting: true } });
    await store.load();
    active.value = false;
    await vi.advanceTimersByTimeAsync(COUNTING_POLL_MS * 3);
    expect(api.state).toHaveBeenCalledTimes(4);
  });

  it("drops an answer to an older reading", async () => {
    const { store, api } = await open();
    const older = deferred<DependencyState>();
    api.state.mockImplementationOnce(async () => older.promise);
    const first = store.load();
    await store.load();
    older.resolve(dependencies({ repositories: [] }));
    await first;
    expect(store.repositories.value).toHaveLength(4);
  });

  it("keeps edits on top of what somebody else has saved", async () => {
    const { store, held } = await open();
    store.edit("go", { allowPrivate: true });
    held.state.repositories = held.state.repositories.map((row) => (row.kind === "go" ? repository("go", { url: "https://theirs.example.com", updated_at: "2026-11-25T00:00:00Z" }) : row));
    await store.load();
    expect([store.draft("go").url, store.draft("go").allowPrivate, store.changes("go")]).toEqual(["https://theirs.example.com", true, ["allow_private"]]);
  });
});

describe("editing", () => {
  it("counts what is different, field by field and repository by repository", async () => {
    const { store } = await open();
    store.edit("maven", { url: "https://nexus.example.com", account: { type: "bearer", username: "", secret: "k" } });
    store.edit("pypi", { url: "https://pypi.org/simple" });
    expect([store.changeCount.value, store.changes("maven"), store.isChanged("go")]).toEqual([3, ["url", "account"], false]);
    store.edit("maven", { url: "https://maven.aliyun.com/repository/public", account: null });
    expect(store.changeCount.value).toBe(1);
    store.discard();
    expect([store.changeCount.value, store.draft("pypi").url]).toEqual([0, ""]);
  });

  it("says what is wrong only once it was asked for", async () => {
    const { store } = await open();
    store.edit("pypi", { url: "pypi.org" });
    expect(store.problems("pypi")).toEqual({});
    await store.test("pypi");
    expect([store.problems("pypi"), store.opened.value.has("pypi")]).toEqual([{ url: "scheme" }, true]);
    store.edit("pypi", { url: "https://pypi.org" });
    expect(store.problems("pypi")).toEqual({});
    // From then on it follows what is typed, until it is as it was.
    store.edit("pypi", { url: "ftp://pypi.org" });
    expect(store.problems("pypi")).toEqual({ url: "scheme" });
    store.edit("pypi", { url: "" });
    store.edit("pypi", { url: "ftp://pypi.org" });
    expect(store.problems("pypi")).toEqual({});
  });
});

describe("testing", () => {
  it("tests what is saved, or the draft where there is one", async () => {
    const { store, api } = await open();
    api.test.mockClear();
    await store.test("go");
    store.edit("go", { url: "https://goproxy.io", sumdb: "https://sum.golang.org" });
    await store.test("go");
    expect(api.test.mock.calls.map(([kind, settings]) => [kind, settings])).toEqual([["go", null], ["go", { url: "https://goproxy.io", file_hosts: [], allow_private: false, sumdb: "https://sum.golang.org" }]]);
  });

  it("speaks of a draft only while that is the draft", async () => {
    const { store, api } = await open();
    api.test.mockResolvedValue(timeout);
    store.edit("go", { url: "https://goproxy.io" });
    expect(store.checkOf("go")).toBeUndefined();
    await store.test("go");
    expect(store.checkOf("go")?.code).toBe("timeout");
    store.edit("go", { url: "https://goproxy.io/x" });
    expect(store.checkOf("go")).toBeUndefined();
    store.edit("go", { url: "https://goproxy.io" });
    expect(store.checkOf("go")?.code).toBe("timeout");
    // What is saved was found in order when the page opened, and still is.
    store.discard();
    expect(store.checkOf("go")?.code).toBe("ok");
  });

  it("calls off a test of what is no longer on the page, and one that a newer one replaces", async () => {
    const { store, api } = await open();
    const signals: AbortSignal[] = [];
    const first = deferred<RepositoryCheck>(), second = deferred<RepositoryCheck>();
    api.test.mockImplementationOnce(async (_kind, _settings, signal) => { signals.push(signal!); return first.promise; });
    store.edit("go", { url: "https://a.example.com" });
    const asked = store.test("go");
    expect(store.isTesting("go")).toBe(true);
    store.edit("go", { url: "https://b.example.com" });
    expect([signals[0]!.aborted, store.isTesting("go"), store.checkOf("go")]).toEqual([true, false, undefined]);
    api.test.mockImplementationOnce(async (_kind, _settings, signal) => { signals.push(signal!); return second.promise; });
    const again = store.test("go");
    api.test.mockResolvedValueOnce(timeout);
    const newest = store.test("go");
    first.resolve(foundOk());
    second.resolve(foundOk());
    await Promise.all([asked, again, newest]);
    expect([signals[1]!.aborted, store.checkOf("go")?.code]).toEqual([true, "timeout"]);
  });

  it("stops when what it is about is discarded", async () => {
    const { store, api } = await open();
    let signal!: AbortSignal;
    api.test.mockImplementationOnce(async (_kind, _settings, given) => { signal = given!; return new Promise(() => {}); });
    store.edit("go", { url: "https://a.example.com" });
    void store.test("go");
    store.discard();
    expect([signal.aborted, store.isTesting("go"), store.checkOf("go")?.code]).toEqual([true, false, "ok"]);
  });

  it("does not stop for an edit that changes nothing", async () => {
    const { store, api } = await open();
    const slow = deferred<RepositoryCheck>();
    api.test.mockImplementationOnce(async () => slow.promise);
    const asked = store.test("go");
    store.edit("go", { allowPrivate: false });
    expect(store.isTesting("go")).toBe(true);
    slow.resolve(timeout);
    await asked;
    expect(store.checkOf("go")?.code).toBe("timeout");
  });

  it("says that it could not be tested", async () => {
    const { store, api } = await open();
    api.test.mockRejectedValueOnce(refusal(503, "DEPENDENCIES_UNAVAILABLE"));
    await store.test("go");
    expect([store.testProblem("go")?.code, store.checkOf("go"), store.isTesting("go")]).toEqual(["DEPENDENCIES_UNAVAILABLE", undefined, false]);
    await store.test("go");
    expect([store.testProblem("go"), store.checkOf("go")?.code]).toEqual([undefined, "ok"]);
  });

  it("does not test what has no address or cannot be saved", async () => {
    const { store, api } = await open();
    api.test.mockClear();
    await store.test("pypi");
    store.edit("maven", { url: "https://elsewhere.example.com" });
    await store.test("maven");
    expect(api.test).not.toHaveBeenCalled();
    expect(store.problems("maven")).toEqual({ account: "accountElsewhere" });
  });

  it("allows a host that files are on, and asks again", async () => {
    const fake = fakeDependencies();
    const lacking = foundOk({ ok: false, code: "file-host", missing_hosts: ["cdn.npmmirror.com"] });
    fake.api.test.mockImplementation(async (kind, settings) => (kind !== "npm" || settings?.file_hosts?.includes("cdn.npmmirror.com") ? foundOk() : lacking));
    const { store, api } = await open(fake);
    expect(store.checkOf("npm")?.missing_hosts).toEqual(["cdn.npmmirror.com"]);
    await store.allowHost("npm", "cdn.npmmirror.com");
    expect([store.checkOf("npm")?.code, store.draft("npm").fileHosts, store.changes("npm")]).toEqual(["ok", ["cdn.npmmirror.com"], ["file_hosts"]]);
    await store.allowHost("npm", "cdn.npmmirror.com");
    expect([store.draft("npm").fileHosts, api.test.mock.lastCall?.[1]?.file_hosts]).toEqual([["cdn.npmmirror.com"], ["cdn.npmmirror.com"]]);
  });
});

describe("saving", () => {
  it("saves each repository that is changed, says so once, and asks what it saved", async () => {
    const { store, api } = await open();
    store.edit("go", { url: "https://goproxy.io/" });
    store.edit("pypi", { url: "https://pypi.org/simple", account: { type: "basic", username: "ci", secret: "pw" } });
    api.test.mockClear();
    const shown = vi.spyOn(toastStore, "show");
    await store.save();
    await settle();
    expect(api.save.mock.calls).toEqual([
      ["go", { url: "https://goproxy.io/", file_hosts: [], allow_private: false }],
      ["pypi", { url: "https://pypi.org/simple", file_hosts: [], allow_private: false, account: { type: "basic", username: "ci", secret: "pw" } }],
    ]);
    expect([store.changeCount.value, store.draft("pypi").account, store.saving.value]).toEqual([0, null, false]);
    expect(api.test.mock.calls.map(([kind, settings]) => [kind, settings])).toEqual([["go", null], ["pypi", null]]);
    expect(shown.mock.calls.map(([text]) => text)).toEqual(["Web 服务的设置已保存"]);
    expect(store.checkOf("pypi")?.code).toBe("ok");
  });

  it("says nothing of it where the caller does, and does not ask what has no address any more", async () => {
    const { store, api } = await open();
    store.edit("go", { url: "" });
    api.test.mockClear();
    const shown = vi.spyOn(toastStore, "show");
    await store.save(true);
    expect([api.save.mock.calls, api.test.mock.calls.length, shown.mock.calls.length]).toEqual([[["go", { url: "" }]], 0, 0]);
    expect(store.repositories.value.find((row) => row.kind === "go")?.url).toBe("");
  });

  it("saves none while one of them cannot be saved, and opens that one", async () => {
    const { store, api } = await open();
    store.edit("go", { url: "https://goproxy.io" });
    store.edit("pypi", { url: "pypi.org" });
    store.edit("npm", { url: "http://npm.corp" });
    await store.save();
    expect(api.save).not.toHaveBeenCalled();
    expect([store.blocked.value, [...store.opened.value], store.problems("pypi"), store.problems("npm"), store.problems("go")]).toEqual(["pypi", ["pypi", "npm"], { url: "scheme" }, { url: "http" }, {}]);
    store.edit("pypi", { url: "https://pypi.org/simple" });
    expect(store.blocked.value).toBe("");
    expect(store.check()).toBe(false);
    expect(store.blocked.value).toBe("npm");
    store.edit("npm", { allowPrivate: true });
    expect(store.check()).toBe(true);
  });

  it("keeps the edits of one that is refused, and says what of it", async () => {
    const { store, api } = await open();
    store.edit("go", { url: "https://goproxy.io" });
    store.edit("npm", { url: "https://npm.example.com/%2e%2e" });
    api.save.mockImplementationOnce(async () => repository("go", { url: "https://goproxy.io", updated_at: "2026-11-26T00:00:00Z" }));
    api.save.mockRejectedValueOnce(refusal(400, "INVALID_REPOSITORY", "the path of the address cannot be used", "url"));
    const shown = vi.spyOn(toastStore, "show");
    await store.save();
    expect([store.isChanged("go"), store.isChanged("npm"), store.problems("npm"), store.opened.value.has("npm"), shown.mock.calls.length]).toEqual([false, true, { url: "refused" }, true, 0]);
    store.edit("npm", { url: "https://npm.example.com" });
    expect([store.problems("npm"), store.refusals.value.size]).toEqual([{}, 0]);
  });

  it("goes by what the proxy says of an account that was entered for another address, and by no more than that", async () => {
    for (const [cause, problems, key] of [
      [refusal(409, "ACCOUNT_FOR_ANOTHER_ADDRESS", "x", "account"), { account: "accountElsewhere" }, "accountElsewhere"],
      [refusal(400, "INVALID_REPOSITORY", "x", "file_hosts"), { file_hosts: "refused" }, "refused"],
      [refusal(400, "INVALID_REPOSITORY"), {}, ""],
      [refusal(503, "DEPENDENCIES_UNAVAILABLE", "x", "url"), {}, ""],
    ] as const) {
      const { store, api } = await open();
      store.edit("go", { allowPrivate: true });
      api.save.mockRejectedValueOnce(cause);
      await store.save();
      expect([store.problems("go"), store.refusals.value.get("go")?.about?.key ?? "", store.refusals.value.get("go")?.code]).toEqual([problems, key, cause.code]);
      store.discard();
      expect(store.refusals.value.size).toBe(0);
    }
  });

  it("saves one at a time and once, and neither takes edits nor asks anything meanwhile", async () => {
    const { store, api } = await open();
    const slow = deferred<DependencyRepository>();
    api.test.mockClear();
    store.edit("go", { url: "https://goproxy.io" });
    api.save.mockImplementationOnce(async () => slow.promise);
    const saved = store.save();
    void store.save();
    store.edit("go", { url: "https://other.example.com" });
    expect([store.saving.value, store.draft("go").url]).toEqual([true, "https://goproxy.io"]);
    expect([await store.test("maven"), api.test.mock.calls.length]).toEqual([false, 0]);
    slow.resolve(repository("go", { url: "https://goproxy.io", updated_at: "2026-11-26T00:00:00Z" }));
    await saved;
    expect(api.save).toHaveBeenCalledTimes(1);
  });

  it("is not undone by a reading that began before it", async () => {
    const { store, api } = await open();
    const older = deferred<DependencyState>();
    api.state.mockImplementationOnce(async () => older.promise);
    const reading = store.load();
    store.edit("go", { url: "https://goproxy.io" });
    await store.save();
    older.resolve(dependencies());
    await reading;
    expect(store.repositories.value.find((row) => row.kind === "go")?.url).toBe("https://goproxy.io");
  });

  it("stops everything with the page", async () => {
    const { scope, store, api } = await open();
    const signals: AbortSignal[] = [];
    api.test.mockImplementationOnce(async (_kind, _settings, signal) => { signals.push(signal!); return deferred<RepositoryCheck>().promise; });
    void store.test("go");
    scope.stop();
    expect(signals[0]!.aborted).toBe(true);
  });
});
