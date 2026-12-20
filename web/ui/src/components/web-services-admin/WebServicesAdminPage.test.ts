import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, effectScope, h, type Component, type EffectScope } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, messageCatalogs, setLocale, SUPPORTED_LOCALES, type MessageTree } from "@/i18n";
import type { SettingsPreview, WebServicesAdminApi } from "@/api/webServicesAdmin";
import { tidy } from "@/components/base/testing";
import { attr, textOf } from "@/components/markupTesting";
import { fakeApi, fakeDependencies, fakeNetwork, oldView, policy, preview, restart, state, view } from "./testing";
import { PREVIEW_DELAY_MS } from "./useWebServicesAdmin";
import { useWebServicesPage, type WebServicesPageStore } from "./useWebServicesPage";
import SaveLine from "./SaveLine.vue";
import WebServicesAdminPage from "./WebServicesAdminPage.vue";

let scopes: EffectScope[] = [];
beforeEach(() => { vi.useFakeTimers(); setLocale("zh-CN"); });
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); vi.useRealTimers(); setLocale("zh-CN"); });

const settle = () => vi.advanceTimersByTimeAsync(0);
/** A deployment without a dependency proxy and without the maintenance of networks, where not said otherwise. */
async function open(fake = fakeApi(), sections: { deps?: ReturnType<typeof fakeDependencies>; network?: ReturnType<typeof fakeNetwork> } = {}) {
  const deps = sections.deps ?? fakeDependencies();
  const network = sections.network ?? fakeNetwork();
  if (!sections.deps) deps.api.state.mockRejectedValue(Object.assign(new Error("not configured"), { status: 503, code: "FEATURE_DISABLED" }));
  if (!sections.network) network.api.network.mockRejectedValue(Object.assign(new Error("not found"), { status: 404 }));
  const scope = effectScope();
  scopes.push(scope);
  const whole = scope.run(() => useWebServicesPage({ active: () => true, api: { ...fake.api, ...network.api } as WebServicesAdminApi, dependenciesApi: deps.api }))!;
  await settle();
  wholes.set(whole.policy, whole);
  return { store: whole.policy, whole, ...fake };
}
type Store = WebServicesPageStore["policy"];
const wholes = new WeakMap<Store, WebServicesPageStore>();

// Element's list is the app's own in the browser; here a plain one stands in,
// so that what it is given can be read.
const Select = defineComponent({ props: ["modelValue", "disabled"], setup: (p, { attrs, slots }) => () => h("select", { ...attrs, "data-value": String(p.modelValue), disabled: p.disabled }, slots.default?.()) });
const Option = defineComponent({ props: ["value", "label", "disabled"], setup: (p, { slots }) => () => h("option", { value: p.value, disabled: p.disabled }, slots.default?.()) });
async function render(component: Component, store: Store): Promise<string> {
  const app = createSSRApp({ render: () => h(component, { store: wholes.get(store) }) }).use(i18n);
  app.component("el-select", Select).component("el-option", Option);
  return tidy(await renderToString(app));
}
const page = (store: Store) => render(WebServicesAdminPage, store);
const line = (store: Store) => render(SaveLine, store);
/** One card of the page, by its test id. */
const card = (html: string, id: string) => new RegExp(`<section[^>]*data-testid="${id}"[\\s\\S]*?</section>`).exec(html)?.[0] ?? "";
/** The numbers on the page, by field: what is chosen and what the list is called. */
const selects = (html: string) => Object.fromEntries([...html.matchAll(/<select[^>]*>/g)].map(([tag]) => [attr(tag, "data-testid")!.replace("ws-admin-", ""), { value: attr(tag, "data-value"), label: attr(tag, "aria-label") }]));
/** What one list offers, as it is read. */
const offered = (html: string, field: string) => [...(new RegExp(`<select[^>]*data-testid="ws-admin-${field}"[\\s\\S]*?</select>`).exec(html)?.[0] ?? "").matchAll(/<option[^>]*>([\s\S]*?)<\/option>/g)].map(([tag, inner]) => textOf(inner!) + (/<option[^>]* disabled/.test(tag) ? " ✕" : ""));

describe("Settings › Web services", () => {
  it("goes from what is only read to what is seldom changed, with where dependencies come from in between", async () => {
    const headings = async (store: Store) => [...(await page(store)).matchAll(/<h[234][^>]*>([^<]*)<|class="care__title"[^>]*>([^<]*)</g)].map((m) => m[1] ?? m[2]);
    const all = await open(fakeApi(), { deps: fakeDependencies(), network: fakeNetwork() });
    // The three cards of dependencies are a group with a heading of its own (55, 62).
    expect(await headings(all.store)).toEqual(["Web 服务", "能用哪些类型", "依赖", "依赖仓库", "依赖缓存", "补齐依赖", "一次构建最多用多少", "一个服务最多用多少", "维护"]);
    // Neither is there where the deployment has no proxy, or the server no such maintenance.
    expect(await headings((await open()).store)).toEqual(["Web 服务", "能用哪些类型", "一次构建最多用多少", "一个服务最多用多少"]);
  });

  it("says in one place that the proxy does not answer", async () => {
    const deps = fakeDependencies();
    deps.api.state.mockRejectedValue(Object.assign(new Error("x"), { status: 503, code: "DEPENDENCIES_UNAVAILABLE" }));
    const { store } = await open(fakeApi(), { deps });
    const html = await page(store);
    // 62: the three cards are one block, which says what is not affected and where to look.
    const down = textOf(card(html, "ws-admin-deps-down"));
    expect(down).toContain("依赖代理没有回应");
    expect(down).toContain("现在看不到、也改不了依赖仓库、依赖缓存和补齐依赖。");
    expect(down).toContain("docker logs --tail 100 pogo-web-deps");
    expect(html).not.toContain('data-testid="ws-admin-repos"');
    expect(html).not.toContain("ws-admin-cache");
    expect(html).not.toContain("ws-admin-fill");
    expect(textOf(await line(store))).toContain("能用哪些类型，构建和运行各能用多少");
  });

  it("shows each type with its version, what it has, and what it lacks", async () => {
    const { store } = await open();
    const types = card(await page(store), "ws-admin-types");
    expect(textOf(types)).toContain("Python 3.11 构建环境 有 运行环境 有 可用");
    expect(textOf(types)).toContain("Java 21 构建环境 没装 这台机器上没有构建的镜像 pogo-web-build-java21 运行环境 有 不可用");
    expect(textOf(types)).toContain("没装的要由安装 Pogo 的人配好这一种的镜像，步骤在安装说明里。");
    // To be read, not changed: nothing in it can be pressed.
    expect(types).not.toMatch(/<button|<select|<a /);
    expect(textOf(types)).not.toMatch(/(python|java)-web/);
  });

  it("says nothing about installing when everything is there", async () => {
    const { store } = await open(fakeApi({ state: state(), view: view({ profiles: [view().profiles[0]!] }) }));
    expect(textOf(card(await page(store), "ws-admin-types"))).not.toMatch(/安装说明|升级/);
  });

  it("shows what is in force where nothing is set, and the runner's numbers for a build", async () => {
    const { store } = await open();
    const now = selects(await page(store));
    expect(Object.fromEntries(Object.entries(now).map(([field, { value }]) => [field, Number(value)]))).toEqual({
      build_cpus: 2, build_memory_mib: 2048, build_seconds: 600, build_disk_mib: 4096, max_builds_per_user: 4,
      cpus: 1, max_cpus: 2, memory_mib: 512, max_memory_mib: 2048, max_pids_limit: 512, max_start_timeout_seconds: 300, internal_port: 8080,
      max_services_per_user: 10, max_previews_per_user: 2, max_service_lease_seconds: 0, default_lease_seconds: 7200, max_per_session: 2, max_per_user: 4, max_total: 16,
    });
    // Every list has a name of its own, so that two called "default" can be told apart.
    const names = Object.values(now).map(({ label }) => label);
    expect(new Set(names).size).toBe(names.length);
    expect(now.max_per_user!.label).toBe("只在会话里的服务 · 每个账号最多同时跑几个，上限");
  });

  it("offers amounts in words, marks the runner's own, and what is out of reach", async () => {
    const { store } = await open();
    const html = await page(store);
    expect(offered(html, "build_cpus")).toEqual(["0.5 核", "1 核", "2 核 默认", "4 核", "8 核"]);
    expect(offered(html, "build_disk_mib")).toEqual(["1 GB", "2 GB", "4 GB 默认", "8 GB", "16 GB", "32 GB"]);
    expect(offered(html, "cpus")).toEqual(["0.25 核", "0.5 核", "1 核", "2 核", "4 核 ✕", "8 核 ✕"]);
    expect(offered(html, "max_memory_mib")).toEqual(["512 MB", "1 GB", "2 GB", "4 GB", "8 GB", "16 GB"]);
    expect(offered(html, "max_service_lease_seconds")).toEqual(["不过期", "7 天", "30 天", "90 天", "180 天", "365 天"]);
  });

  it("shows a number beyond where a list stops, at its end", async () => {
    const settings = policy({ build_cpus: 16, build_memory_mib: 65536, build_seconds: 7200, build_disk_mib: 131072 });
    const { store } = await open(fakeApi({ state: state({ settings, build_limits: { cpus: 16, memory_mib: 65536, seconds: 7200, disk_mib: 131072 } }), view: view() }));
    const html = await page(store);
    const now = selects(html);
    expect(["build_cpus", "build_memory_mib", "build_seconds", "build_disk_mib"].map((field) => now[field]!.value)).toEqual(["16", "65536", "7200", "131072"]);
    expect(["build_cpus", "build_memory_mib", "build_seconds", "build_disk_mib"].map((field) => offered(html, field).slice(-2))).toEqual([["8 核", "16 核"], ["16 GB", "64 GB"], ["60 分钟", "120 分钟"], ["32 GB", "128 GB"]]);
  });

  it("takes no change while a save is under way", async () => {
    const { store, api } = await open();
    api.preview.mockImplementation(() => new Promise(() => {}));
    store.set("max_total", 32);
    void store.save();
    expect((await page(store)).match(/<select[^>]* disabled/g)).toHaveLength(19);
  });

  it("says how many builds run at the same time only where the runner says, to be read", async () => {
    const { store } = await open();
    expect(await page(store)).not.toContain("ws-admin-concurrency");
    const told = await open(fakeApi({ state: state(), view: view({ build_concurrency: 2 }) }));
    expect(textOf(card(await page(told.store), "ws-admin-build"))).toContain("整个平台同时构建 2 个，安装时定的，这里不能改。");
    const byState = await open(fakeApi({ state: state({ build_concurrency: 3 }), view: view() }));
    expect(textOf(card(await page(byState.store), "ws-admin-build"))).toContain("整个平台同时构建 3 个");
  });

  it("leaves out the builds and says what to upgrade on an older platform", async () => {
    const { store } = await open(fakeApi({ state: state({ build_limits: undefined }), view: oldView() }));
    const html = await page(store);
    expect(html).not.toContain("ws-admin-build");
    const types = textOf(card(html, "ws-admin-types"));
    expect(types).toContain("要先升级网关和 runner，才能用 Java、Go，才能先构建再运行。");
    expect(types).toContain("Python 构建环境 — 运行环境 有 可用");
    expect(types).not.toContain("没装");
    // What it can change it still can.
    expect(Object.keys(selects(html))).toContain("max_cpus");
  });

  it("says which versions of a service keep their files, among the standing services' limits, with nothing to set", async () => {
    const { store } = await open();
    const limits = card(await page(store), "ws-admin-limits");
    expect(textOf(limits)).toContain("每个服务的版本 在用的和上一版留着文件，能退回；其余只留记录");
    expect(selects(limits).versions).toBeUndefined();
  });

  it("offers no ceiling the server does not resolve", async () => {
    const { store } = await open(fakeApi({ state: state({ limits: undefined, build_limits: undefined }), view: oldView() }));
    expect(Object.keys(selects(await page(store)))).toEqual(["cpus", "memory_mib", "internal_port", "default_lease_seconds", "max_per_session", "max_per_user", "max_total"]);
  });

  it("says why the types could not be read, with the rest of the page in place", async () => {
    const fake = fakeApi();
    fake.api.capabilities.mockRejectedValueOnce(new Error("no answer"));
    const { store } = await open(fake);
    const html = await page(store);
    expect(textOf(card(html, "ws-admin-types"))).toContain("没读到能用哪些类型：no answer 重试");
    expect(html).toContain("ws-admin-limits");
  });

  it("says that the list of types is the last one known", async () => {
    const { store } = await open(fakeApi({ state: state(), view: view({ notes: ["the runner's capabilities could not be read; its last answer is kept"] }) }));
    expect(textOf(await page(store))).toContain("这次没问到 runner 或网关，上面是上一次的结果。");
  });
});

describe("the line beside the page's name", () => {
  const change = async (answer: Partial<SettingsPreview>) => {
    const opened = await open();
    opened.api.preview.mockImplementation(async (next) => preview(next, answer));
    opened.store.set("memory_mib", 1024);
    await vi.advanceTimersByTimeAsync(PREVIEW_DELAY_MS);
    return opened;
  };
  const say = async (store: Store) => textOf(/<div[^>]*role="status"[\s\S]*?<\/div>/.exec(await line(store))?.[0] ?? "");

  it("is what the page is for, and stays that when a save touches nothing", async () => {
    const { store } = await open();
    expect(await say(store)).toBe("能用哪些类型，构建和运行各能用多少");
    const quiet = await change({});
    expect(await say(quiet.store)).toBe("能用哪些类型，构建和运行各能用多少");
    expect(await line(quiet.store)).not.toContain("<button");
  });

  it("names the services a save restarts, the first three of many", async () => {
    const { store } = await change({ restarts: ["甲", "乙", "丙", "丁"].map((name) => restart(name)) });
    expect(await say(store)).toBe("保存会重启 4 个服务：甲、乙、丙…");
    const html = await line(store);
    expect(attr(/<button[^>]*data-testid="ws-admin-impact-toggle"[^>]*>/.exec(html)?.[0], "aria-expanded")).toBe("false");
    expect(textOf(html)).toContain("看名单");
  });

  it("names those it cannot restart and those over a ceiling", async () => {
    const { store } = await change({
      restarts: [restart("工作台"), restart("旧的", { error: { code: "WORKSPACE_UNAVAILABLE", message: "gone" } })],
      over_limit: [{ ...restart("报表"), excess: [{ field: "cpus", own: 2, running: 0, limit: 1 }], restarted: false }],
    });
    expect(await say(store)).toBe("保存会重启 1 个服务：工作台；1 个服务这次重启不了，照原样接着跑：旧的；1 个服务超过了新的上限：报表");
  });

  it("says to look first when Save was pressed too soon", async () => {
    const opened = await open();
    opened.api.preview.mockImplementation(async (next) => preview(next, { restarts: [restart("工作台")] }));
    opened.store.set("memory_mib", 1024);
    await opened.store.save();
    expect(await say(opened.store)).toBe("保存会重启 1 个服务：工作台 先看一下，再点一次“保存”。");
  });

  it("says what cannot be worked out, what cannot be saved, and what was not saved", async () => {
    const opened = await open();
    opened.api.preview.mockRejectedValueOnce(Object.assign(new Error("busy"), { status: 503 }));
    opened.store.set("memory_mib", 1024);
    await vi.advanceTimersByTimeAsync(PREVIEW_DELAY_MS);
    expect(await say(opened.store)).toBe("没能算出这次保存会影响哪些服务：busy");
    opened.api.preview.mockRejectedValueOnce(Object.assign(new Error("too low"), { status: 400 }));
    opened.store.set("memory_mib", 2048);
    await vi.advanceTimersByTimeAsync(PREVIEW_DELAY_MS);
    expect(await say(opened.store)).toBe("这组设置存不了：too low");
    opened.api.save.mockRejectedValueOnce(new Error("disk full"));
    await opened.store.save();
    expect(await say(opened.store)).toBe("没保存成：disk full");
  });

  it("follows the restarts a save set off", async () => {
    const going = (over: object) => ({ service_id: "ws_1", name: "工作台", state: "running", operation_id: "op_1", ...over });
    const opened = await open(fakeApi({ state: state({ restarting: [going({}), going({ service_id: "ws_2", name: "报表", operation_id: "op_2" })] }) }));
    expect(await say(opened.store)).toBe("正在重启 2 个服务：工作台、报表");
    opened.held.state = { ...opened.held.state, restarting: [going({ state: "completed" }), going({ service_id: "ws_2", name: "报表", operation_id: "op_2", state: "failed", error: { code: "SETTINGS_RESTART_FAILED", message: "x" } })] };
    await vi.advanceTimersByTimeAsync(1500);
    expect(await say(opened.store)).toBe("1 个服务没重启成：报表");
    opened.held.state = { ...opened.held.state, restarting: [going({ state: "completed" })] };
    await opened.store.load();
    expect(await say(opened.store)).toBe("已重启 1 个服务：工作台");
  });

  it("says which repository cannot be saved yet, and which was not saved", async () => {
    const opened = await open(fakeApi(), { deps: fakeDependencies() });
    expect(await say(opened.store)).toBe("能用哪些类型、依赖从哪里来、构建和运行各能用多少");
    opened.whole.dependencies.edit("maven", { url: "https://nexus.example.com" });
    await opened.whole.save();
    expect(await say(opened.store)).toBe("还不能保存。Maven · 账号：要重新填，或者去掉");
    opened.whole.dependencies.edit("maven", { account: { type: "none", username: "", secret: "" } });
    expect(await say(opened.store)).toBe("能用哪些类型、依赖从哪里来、构建和运行各能用多少");
    const { api } = opened.whole.dependencies;
    vi.mocked(api.save).mockRejectedValueOnce(Object.assign(new Error("the address has no host that can be used"), { status: 400, code: "INVALID_REPOSITORY", details: { details: { field: "url" } } }));
    await opened.whole.save();
    expect(await say(opened.store)).toBe("Maven 没保存成。地址：依赖代理不收，看看写得对不对");
    vi.mocked(api.save).mockRejectedValueOnce(Object.assign(new Error("x"), { status: 503, code: "DEPENDENCIES_UNAVAILABLE" }));
    await opened.whole.save();
    expect(await say(opened.store)).toBe("Maven 没保存成。依赖代理没有回应，请稍后重试");
  });

  it("is about the repository that cannot be saved, whatever there was to look at first", async () => {
    const opened = await open(fakeApi(), { deps: fakeDependencies() });
    opened.api.preview.mockImplementation(async (next) => preview(next, { restarts: [restart("工作台")] }));
    opened.store.set("memory_mib", 1024);
    await opened.whole.save();
    expect(await say(opened.store)).toContain("先看一下，再点一次“保存”。");
    const marked = async () => /class="([^"]*save-line__mark[^"]*)"/.exec(await line(opened.store))?.[1];
    expect(await marked()).not.toContain("is-bad");
    opened.whole.dependencies.edit("maven", { url: "https://nexus.example.com" });
    await opened.whole.save();
    expect(await say(opened.store)).toBe("还不能保存。Maven · 账号：要重新填，或者去掉");
    expect(await marked()).toContain("is-bad");
  });

  it("is one live region whatever it says", async () => {
    const { store } = await change({ restarts: [restart("工作台")] });
    expect((await line(store)).match(/role="status"/g)).toHaveLength(1);
    expect((await line((await open()).store)).match(/role="status"/g)).toHaveLength(1);
  });
});

describe("the words of the page", () => {
  const strings = (tree: MessageTree): string[] => Object.values(tree).flatMap((value) => (typeof value === "string" ? [value] : strings(value)));
  const words = (locale: (typeof SUPPORTED_LOCALES)[number]) => strings(messageCatalogs[locale].webServiceSettings as MessageTree);

  it("are none of those the design keeps off the page (ui-details 56)", () => {
    // "部署参数" is where the cache's limit is set, the coordinator's words for it; a version is never 部署ed.
    for (const banned of [/网站/, /项目/, /单元/, /部署(?!参数)/, /发布/, /上线/, /回滚/, /制品/, /产物/, /出站/, /白名单/, /期限/, /续期/, /(python|node|java|go)-web/]) {
      expect(words("zh-CN").filter((text) => banned.test(text)), String(banned)).toEqual([]);
    }
    for (const banned of [/網站/, /專案/, /單元/, /部署(?!參數)/, /發布/, /期限/]) expect(words("zh-TW").filter((text) => banned.test(text)), String(banned)).toEqual([]);
  });

  it("leave a space between Chinese and a number or a Latin word", () => {
    for (const text of words("zh-CN")) expect(text.replace(/\{\w+\}/g, "").replace(/“[^”]*”/g, ""), text).not.toMatch(/\p{Script=Han}[A-Za-z0-9]|[A-Za-z0-9]\p{Script=Han}/u);
  });

  it("call the page by one name in the settings and on itself", async () => {
    for (const locale of SUPPORTED_LOCALES) {
      setLocale(locale);
      const { store } = await open();
      const title = (messageCatalogs[locale].webServiceSettings as Record<string, string>).title;
      expect(textOf(await line(store)), locale).toContain(title);
      // Nothing is left untranslated or unfilled on the whole page.
      expect(textOf(await page(store)), locale).not.toMatch(/webServiceSettings\.|\{\w+\}| \| /);
    }
  });

  it("are the same numbers in every language", async () => {
    for (const locale of SUPPORTED_LOCALES) {
      setLocale(locale);
      const { store } = await open(fakeApi({ state: state({ settings: policy({ cpus: 0.5 }) }) }));
      expect(Object.keys(selects(await page(store))), locale).toHaveLength(19);
    }
  });
});
