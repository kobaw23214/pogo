import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, effectScope, h, type Component, type EffectScope } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale, SUPPORTED_LOCALES } from "@/i18n";
import type { RepositoryCheck } from "@/api/webDependencies";
import { tidy } from "@/components/base/testing";
import { vTip } from "@/components/base/tip";
import { attr, textOf } from "@/components/markupTesting";
import CacheCleanDialog from "./CacheCleanDialog.vue";
import CacheExportDialog from "./CacheExportDialog.vue";
import CacheImportDialog from "./CacheImportDialog.vue";
import DependencyNotices from "./DependencyNotices.vue";
import DependencyCacheCard from "./DependencyCacheCard.vue";
import MaintenanceCard from "./MaintenanceCard.vue";
import RepositoriesCard from "./RepositoriesCard.vue";
import StopNetworkDialog from "./StopNetworkDialog.vue";
import { sayBytes } from "./amounts";
import DependencyFillCard from "./DependencyFillCard.vue";
import DependencyFillDialog from "./DependencyFillDialog.vue";
import { dependencies, fakeDependencies, fakeNetwork, fillOf, foundOk, missed, networkService, repository, view, waitingReview, withBase } from "./testing";
import { useDependencyFill } from "./useDependencyFill";
import { useDependencies } from "./useDependencies";
import { useNetworkServices } from "./useNetworkServices";

let scopes: EffectScope[] = [];
beforeEach(() => { vi.useFakeTimers(); setLocale("zh-CN"); });
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); vi.restoreAllMocks(); vi.useRealTimers(); setLocale("zh-CN"); });
const settle = () => vi.advanceTimersByTimeAsync(0);

async function open(fake = fakeDependencies()) {
  const scope = effectScope();
  scopes.push(scope);
  const store = scope.run(() => useDependencies({ active: () => true, api: fake.api }))!;
  await settle();
  return { store, ...fake };
}

// Element's controls are the app's own in the browser; plain ones stand in.
const Plain = (tag: string) => defineComponent({ props: ["modelValue", "disabled"], setup: (p, { attrs, slots }) => () => h(tag, { ...attrs, "data-value": String(p.modelValue), disabled: p.disabled }, slots.default?.()) });
const Option = defineComponent({ props: ["value", "label"], setup: (p) => () => h("option", { value: p.value }, p.label) });
const Dialog = defineComponent({ props: ["modelValue", "title"], setup: (p, { attrs, slots }) => () => (p.modelValue ? h("dialog", attrs, [h("h2", p.title), slots.default?.(), h("footer", slots.footer?.())]) : null) });
async function render(component: Component, props: Record<string, unknown>): Promise<string> {
  const app = createSSRApp({ render: () => h(component, props) }).use(i18n);
  app.component("el-select", Plain("select")).component("el-option", Option).component("el-input", Plain("input")).component("el-checkbox", Plain("label")).component("el-dialog", Dialog).component("el-icon", Plain("i"));
  app.component("el-radio-group", Plain("fieldset")).component("el-radio", Plain("span"));
  app.directive("tip", vTip);
  return tidy(await renderToString(app));
}
type Opened = Awaited<ReturnType<typeof open>>;
const repos = ({ store }: Opened, types = view({ features: ["build", "dependencies"] })) => render(RepositoriesCard, { store, types });
/** One row of the list, with its form where that is open. */
const rowOf = (html: string, kind: string) => new RegExp(`<li[^>]*data-kind="${kind}"[\\s\\S]*?(?=<li[^>]*data-kind=|</ul></section>)`).exec(html)?.[0] ?? "";
const said = (html: string, kind: string) => textOf(new RegExp(`data-testid="ws-admin-repo-${kind}-status"[\\s\\S]*?</span></span>`).exec(html)?.[0].replace(/^[^>]*>/, "") ?? "");
const toneOf = (html: string, kind: string) => /class="is-(\w+) repo__status"/.exec(rowOf(html, kind))?.[1];
/** The words of one part of a row. */
const part = (html: string, kind: string, name: string) => textOf(new RegExp(`<span class="[^"]*\\b${name}\\b[^"]*"[^>]*>([\\s\\S]*?)</span>`).exec(rowOf(html, kind))?.[1] ?? "");
const buttons = (html: string) => [...html.matchAll(/<button[^>]*>([\s\S]*?)<\/button>/g)].map(([tag, inner]) => textOf(inner!) || attr(tag, "aria-label") || "");
/** The words of a row's button, as wide pages have them. */
const actOf = (html: string, kind: string) => {
  const inner = new RegExp(`<button[^>]*data-testid="ws-admin-repo-${kind}-act"[^>]*>([\\s\\S]*?)</button>`).exec(html)?.[1] ?? "";
  return textOf(/class="repo__act-long"[^>]*>([^<]*)</.exec(inner)?.[1] ?? inner);
};
const notices = (opened: Opened, types: unknown = view({ features: ["build", "dependencies"] })) => render(DependencyNotices, { store: opened.store, types });

describe("dependency repositories", () => {
  it("shows the four as the board does: name, address, whether it answers, and what to do", async () => {
    const opened = await open(fakeDependencies({ state: dependencies(), answers: { npm: foundOk({ ok: false, code: "timeout" }) } }));
    const html = await repos(opened);
    expect(["maven", "go", "pypi", "npm"].map((kind) => [part(html, kind, "repo__name"), part(html, kind, "repo__address"), said(html, kind), toneOf(html, kind), actOf(html, kind)])).toEqual([
      ["Maven", "maven.aliyun.com/repository/public", "连接正常 · 账号已保存", "ok", "测试连接"],
      ["Go 模块", "goproxy.cn", "连接正常", "ok", "测试连接"],
      ["PyPI", "没填", "只用已有的缓存", "idle", "填写"],
      ["npm", "registry.npmmirror.com", "连不上：10 秒没有回应", "bad", "重试"],
    ]);
    // The buttons have names of their own, and what was found goes with them.
    expect(["maven", "pypi", "npm"].map((kind) => attr(/<button[^>]*data-testid="ws-admin-repo-\w+-act"[^>]*>/.exec(rowOf(html, kind))![0], "aria-label"))).toEqual(["测试 Maven 的连接", "填写 PyPI 的地址", "再测一次 npm 的连接"]);
    const act = /<button[^>]*data-testid="ws-admin-repo-npm-act"[^>]*>/.exec(html)![0];
    expect(html).toContain(`id="${attr(act, "aria-describedby")}"`);
    // Closed: no form, and it says so.
    expect(html).not.toContain("repo__form");
    expect(attr(/<button[^>]*data-testid="ws-admin-repo-maven-open"[^>]*>/.exec(html)![0], "aria-expanded")).toBe("false");
    // 62: what the address has, after it, and the word of the button shortened at phone width.
    expect([...rowOf(html, "maven").matchAll(/data-tag="(\w+)"/g)].map((m) => m[1])).toEqual(["account"]);
    expect(rowOf(html, "go")).not.toContain("data-tag=");
    expect(textOf(/class="repo__act-short"[^>]*>([^<]*)</.exec(rowOf(html, "maven"))![1]!)).toBe("测试");
  });

  it("says what a state means under it, also while the row is closed", async () => {
    const opened = await open(fakeDependencies({ state: dependencies(), answers: { maven: foundOk({ ok: false, code: "answers" }), go: foundOk({ ok: false, code: "address" }) } }));
    const html = await repos(opened);
    expect(html).not.toContain("repo__form");
    expect([textOf(/data-testid="ws-admin-repo-maven-more"[^>]*>([^<]*)</.exec(html)![1]!), textOf(/data-testid="ws-admin-repo-go-more"[^>]*>([^<]*)</.exec(html)![1]!)]).toEqual([
      "只放自己的包的仓库会这样；也可能是地址不对。", "本机、内网和云的元数据地址默认不许连。仓库在内网的话，在“更多”里勾上“在内网”。",
    ]);
  });

  it("says plainly that a machine with none of the four uses what it has", async () => {
    const empty = { url: "", account: { saved: false } };
    const repositories = (["maven", "go", "pypi", "npm"] as const).map((kind) => repository(kind, empty));
    const none = await open(fakeDependencies({ state: dependencies({ repositories }) }));
    expect(textOf(/data-testid="ws-admin-repos-none"[\s\S]*?<\/p>/.exec(await repos(none))![0].replace(/^[^>]*>/, ""))).toBe("四处都没填：构建只用依赖缓存里已有的。没网的机器就该是这样。缺了什么，在“补齐依赖”里看。");
    const based = await open(fakeDependencies({ state: withBase({ repositories }) }));
    expect(textOf(await repos(based))).toContain("（基础库 1200 个）");
    expect(await repos(await open())).not.toContain("ws-admin-repos-none");
  });

  it("says above the cards that a runner which builds is not connected to the proxy", async () => {
    const opened = await open();
    expect(await notices(opened)).not.toContain("ws-admin-repos-unconnected");
    expect(textOf(await notices(opened, view({ features: ["build"] })))).toContain("runner 还没接上依赖代理，构建现在用不到这里的仓库和缓存。要由安装 Pogo 的人把 runner 接上");
    // One that does not build at all, or does not say, is told of elsewhere.
    for (const types of [view({ features: [] }), view({ features: ["build"], negotiated: false }), null]) expect(await notices(opened, types)).not.toContain("ws-admin-repos-unconnected");
  });

  it("keeps what it has when the proxy does not answer any more, and changes nothing meanwhile", async () => {
    const opened = await open();
    opened.api.state.mockRejectedValueOnce(Object.assign(new Error("x"), { status: 503, code: "DEPENDENCIES_UNAVAILABLE" }));
    await opened.store.load();
    const html = await repos(opened);
    expect(textOf(/data-testid="ws-admin-deps-stale"[\s\S]*?<\/p>/.exec(await notices(opened))![0].replace(/^[^>]*>/, ""))).toMatch(/^依赖代理刚才没有回应，下面是上次读到的（.+）。现在测试不了、也改不了，按钮先灰着。 重试$/);
    expect([rowOf(html, "maven") !== "", / disabled/.test(/<button[^>]*data-testid="ws-admin-repo-maven-act"[^>]*>/.exec(html)![0])]).toEqual([true, true]);
  });

  it("says what went wrong where it is not the proxy", async () => {
    const fake = fakeDependencies();
    fake.api.state.mockRejectedValueOnce(Object.assign(new Error("no answer"), { status: 500 }));
    expect(textOf(await notices(await open(fake)))).toBe("没读到依赖的设置 没读到依赖仓库、依赖缓存和补齐依赖：no answer 重试");
  });

  it("says what an older proxy cannot do", async () => {
    expect(textOf(await notices(await open()))).toBe("依赖代理是旧版本，做不了：并入基础库、逐个对比、导入本地仓库、补齐。升级依赖代理以后，这些会自己出现；仓库和缓存照常能用。");
    const now = await open(fakeDependencies({ state: withBase({ features: ["base-library", "import-review", "fill", "local-repositories", "import-summary"] }) }));
    expect(await notices(now)).not.toContain("ws-admin-deps-old");
  });

  it("is being tested, was not tested, could not be tested", async () => {
    const fake = fakeDependencies();
    fake.api.test.mockImplementation(() => new Promise<RepositoryCheck>(() => {}));
    const opened = await open(fake);
    const html = await repos(opened);
    expect([said(html, "go"), attr(/<button[^>]*data-testid="ws-admin-repo-go-act"[^>]*>/.exec(html)![0], "aria-busy")]).toEqual(["正在测试…", "true"]);

    const failing = fakeDependencies();
    failing.api.test.mockRejectedValue(Object.assign(new Error("boom"), { status: 500 }));
    failing.api.test.mockRejectedValueOnce(Object.assign(new Error("x"), { status: 503, code: "DEPENDENCIES_UNAVAILABLE" }));
    const other = await repos(await open(failing));
    expect([said(other, "maven"), said(other, "go"), toneOf(other, "go"), buttons(rowOf(other, "go")).slice(-1)[0]]).toEqual(["没测成：依赖代理没有回应，请稍后重试", "没测成：boom", "bad", "重试"]);
  });

  it("says what is not saved, beside what was found of it", async () => {
    const opened = await open();
    const { store, api } = opened;
    store.edit("go", { url: "https://goproxy.io" });
    expect([said(await repos(opened), "go"), toneOf(await repos(opened), "go")]).toEqual(["改了还没保存", "idle"]);
    await store.test("go");
    expect(said(await repos(opened), "go")).toBe("连接正常 · 还没保存");
    api.test.mockResolvedValueOnce(foundOk({ ok: false, code: "unauthorized", status: 401 }));
    store.edit("go", { account: { type: "basic", username: "a", secret: "b" } });
    await store.test("go");
    expect(said(await repos(opened), "go")).toBe("账号不对 · 还没保存");
    store.edit("go", { url: "" });
    expect([said(await repos(opened), "go"), buttons(rowOf(await repos(opened), "go")).slice(-1)[0]]).toEqual(["只用已有的缓存 · 还没保存", "填写"]);
  });

  it("does not say that an account is saved where it is of no use", async () => {
    const opened = await open(fakeDependencies({ state: dependencies(), answers: { maven: foundOk({ ok: false, code: "unauthorized", status: 401 }) } }));
    expect(said(await repos(opened), "maven")).toBe("账号不对");
  });

  it("offers to allow each host that files are on", async () => {
    const opened = await open(fakeDependencies({ state: dependencies(), answers: { npm: foundOk({ ok: false, code: "file-host", missing_hosts: ["cdn.npmmirror.com", "b.example.com"] }) } }));
    expect(buttons(rowOf(await repos(opened), "npm"))).toEqual(["npm registry.npmmirror.com", "重试", "允许 cdn.npmmirror.com", "允许 b.example.com"]);
    void opened.store.allowHost("npm", "cdn.npmmirror.com");
    await settle();
    expect(buttons(rowOf(await repos(opened), "npm"))).not.toContain("允许 cdn.npmmirror.com");
  });
});

describe("the form of a repository", () => {
  const formOf = async (opened: Opened, kind: "maven" | "go" | "pypi" | "npm") => {
    opened.store.toggle(kind, true);
    return rowOf(await repos(opened), kind);
  };

  it("is the address alone while there is none", async () => {
    const form = await formOf(await open(), "pypi");
    expect([...form.matchAll(/<(input|select|label)[^>]*data-testid="([^"]*)"/g)].map((m) => m[2])).toEqual(["ws-admin-repo-url"]);
    expect(attr(/<input[^>]*>/.exec(form)![0], "placeholder")).toBe("https://mirrors.aliyun.com/pypi/simple");
    expect(form).not.toContain("ws-admin-repo-clear");
  });

  it("never shows a saved account, and offers to replace or remove it", async () => {
    const opened = await open();
    const form = await formOf(opened, "maven");
    const account = /data-testid="ws-admin-repo-account"[\s\S]*?(?=<button[^>]*data-testid="ws-admin-repo-more")/.exec(form)![0];
    expect([textOf(account).includes("用户名和密码已保存"), buttons(account)]).toEqual([true, ["更换", "去掉"]]);
    expect(account).not.toMatch(/<input|<select/);
    opened.held.state.repositories = opened.held.state.repositories.map((row) => (row.kind === "maven" ? { ...row, account: { saved: true, type: "bearer" } } : row));
    await opened.store.load();
    expect(textOf(await formOf(opened, "maven"))).toContain("密钥已保存");
  });

  it("takes a user name and a password, or a key, and can go back to what is saved", async () => {
    const opened = await open();
    opened.store.edit("maven", { account: { type: "basic", username: "ci", secret: "pw" } });
    const basic = await formOf(opened, "maven");
    expect([...basic.matchAll(/<input[^>]*data-testid="(ws-admin-repo-(?:username|secret))"[^>]*>/g)].map(([tag, id]) => [id, attr(tag, "aria-label"), attr(tag, "type"), attr(tag, "data-value")])).toEqual([["ws-admin-repo-username", "用户名", undefined, "ci"], ["ws-admin-repo-secret", "密码", "password", "pw"]]);
    expect(buttons(basic)).toContain("不换了");
    // The browser does not offer the passwords it keeps for this site.
    expect(attr(/<input[^>]*type="password"[^>]*>/.exec(basic)![0], "autocomplete")).toBe("new-password");
    opened.store.edit("maven", { account: { type: "bearer", username: "", secret: "k" } });
    expect([...(await formOf(opened, "maven")).matchAll(/<input[^>]*data-testid="ws-admin-repo-(?:username|secret)"[^>]*>/g)].map(([tag]) => attr(tag, "aria-label"))).toEqual(["密钥"]);
    opened.store.edit("maven", { account: { type: "none", username: "", secret: "" } });
    const removed = await formOf(opened, "maven");
    expect([textOf(removed).includes("保存以后去掉账号"), buttons(removed).includes("不去掉了")]).toEqual([true, true]);
  });

  it("wants the account entered again, or removed, with another address", async () => {
    const opened = await open();
    opened.store.edit("maven", { url: "https://nexus.example.com" });
    const form = await formOf(opened, "maven");
    expect([textOf(form).includes("换了地址，原来的账号不会发到新地址"), buttons(form)]).toEqual([true, expect.arrayContaining(["重新填", "去掉"])]);
    expect(form).not.toContain('role="alert"');
    await opened.store.test("maven");
    expect(textOf(await formOf(opened, "maven"))).toContain("要重新填，或者去掉");
    // Replacing it is all there is: what is saved cannot come along.
    opened.store.edit("maven", { account: { type: "basic", username: "", secret: "" } });
    expect(buttons(await formOf(opened, "maven"))).not.toContain("不换了");
    opened.store.edit("maven", { account: { type: "none", username: "", secret: "" } });
    expect(buttons(await formOf(opened, "maven"))).toEqual(expect.not.arrayContaining(["不去掉了"]));
  });

  it("lists the hosts that are allowed, each with a way to remove it", async () => {
    const opened = await open();
    expect(await formOf(opened, "npm")).not.toContain("repo__hostlist");
    opened.store.edit("npm", { fileHosts: ["cdn.npmmirror.com", "b.example.com"] });
    const form = await formOf(opened, "npm");
    expect([...form.matchAll(/class="repo__host"[^>]*>([^<]*)</g)].map((m) => m[1])).toEqual(["cdn.npmmirror.com", "b.example.com"]);
    expect(form).toContain('aria-label="去掉 cdn.npmmirror.com"');
  });

  it("has the internal network, and for Go the checksum database, under More", async () => {
    const opened = await open();
    const closed = await formOf(opened, "go");
    expect([textOf(closed).includes("更多 在内网、校验库"), closed.includes("ws-admin-repo-private")]).toEqual([true, false]);
    // Open by itself where something of it is saved, and then whatever is done in it.
    opened.held.state.repositories = opened.held.state.repositories.map((row) => (row.kind === "go" ? { ...row, sumdb: "https://sum.golang.org" } : row.kind === "maven" ? { ...row, allow_private: true } : row));
    await opened.store.load();
    opened.store.edit("go", { sumdb: "" });
    const go = await formOf(opened, "go");
    expect([go.includes("ws-admin-repo-private"), go.includes("ws-admin-repo-sumdb")]).toEqual([true, true]);
    const maven = await formOf(opened, "maven");
    expect([textOf(maven).includes("更多 在内网"), maven.includes("ws-admin-repo-private"), maven.includes("ws-admin-repo-sumdb")]).toEqual([true, true, false]);
  });

  it("explains what was found where there is something to do about it", async () => {
    const opened = await open(fakeDependencies({ state: dependencies(), answers: { maven: foundOk({ ok: false, code: "answers" }), go: foundOk({ ok: false, code: "address" }), npm: foundOk({ ok: true, code: "answers" }) } }));
    expect(textOf(await formOf(opened, "maven"))).toContain("只放自己的包的仓库会这样；也可能是地址不对。");
    expect(textOf(await formOf(opened, "go"))).toContain("在“更多”里勾上“在内网”");
    expect(textOf(await formOf(opened, "npm"))).toContain("常见的包都没有，只放自己的包的仓库会这样。");
    expect(said(await repos(opened), "npm")).toBe("连接正常");
  });

  it("says what a build did not get last, and offers to allow its host", async () => {
    vi.setSystemTime(Date.parse("2026-11-26T01:10:00Z"));
    const problem = { at: "2026-11-26T01:05:00Z", path: "/npm/left-pad", client: "10.212.0.2", code: "file-host", message: "x", host: "cdn.example.com", status: 424, count: 3 };
    const fake = fakeDependencies();
    fake.held.state.repositories = fake.held.state.repositories.map((row) => (row.kind === "npm" ? { ...row, last_problem: problem } : row));
    const opened = await open(fake);
    const form = await formOf(opened, "npm");
    expect([textOf(form).includes("5 分钟前有构建没拿到 /npm/left-pad：文件在 cdn.example.com 上，还没允许"), buttons(form)]).toEqual([true, expect.arrayContaining(["允许 cdn.example.com"])]);
    // Not while a draft is something else, nor when the cache stood in.
    opened.store.edit("npm", { allowPrivate: true });
    expect(await formOf(opened, "npm")).not.toContain("left-pad");
    opened.store.discard();
    fake.held.state.repositories = fake.held.state.repositories.map((row) => (row.kind === "npm" ? { ...row, last_problem: { ...problem, code: "stale" } } : row));
    await opened.store.load();
    expect(await formOf(opened, "npm")).not.toContain("left-pad");
    // Where there is nothing to allow, or the row above offers it already, it only says so.
    const only = async (last_problem: object, answers = {}) => {
      const other = fakeDependencies({ state: dependencies(), answers });
      other.held.state.repositories = other.held.state.repositories.map((row) => (row.kind === "npm" ? { ...row, last_problem: { ...problem, ...last_problem } } : row));
      return buttons(await formOf(await open(other), "npm")).filter((name) => name.startsWith("允许"));
    };
    expect(await only({ code: "unreachable" })).toEqual([]);
    expect(await only({}, { npm: foundOk({ ok: false, code: "file-host", missing_hosts: ["cdn.example.com"] }) })).toEqual(["允许 cdn.example.com"]);
  });

  it("says why it was refused, at its field or below", async () => {
    const opened = await open();
    opened.store.edit("go", { url: "https://go.example.com/%2e" });
    opened.api.save.mockRejectedValueOnce(Object.assign(new Error("x"), { status: 400, code: "INVALID_REPOSITORY", details: { details: { field: "url" } } }));
    await opened.store.save();
    const invalid = /<div class="[^"]*\bis-invalid\b[^"]*"[\s\S]*?role="alert"[^>]*>([^<]*)</.exec(rowOf(await repos(opened), "go"))!;
    expect([textOf(invalid[0]).startsWith("地址 不填就只用缓存里已有的"), invalid[1]]).toEqual([true, "依赖代理不收，看看写得对不对"]);
    expect(textOf(rowOf(await repos(opened), "go"))).not.toContain("没保存成");
    opened.store.edit("go", { url: "https://go.example.com" });
    opened.api.save.mockRejectedValueOnce(Object.assign(new Error("disk full"), { status: 500 }));
    await opened.store.save();
    expect(textOf(rowOf(await repos(opened), "go"))).toContain("Go 模块 没保存成。disk full");
  });

  it("takes nothing while it is being saved", async () => {
    const opened = await open();
    opened.store.toggle("maven", true);
    opened.store.edit("maven", { allowPrivate: true });
    opened.api.save.mockImplementation(() => new Promise(() => {}));
    void opened.store.save();
    const form = rowOf(await repos(opened), "maven");
    for (const tag of form.match(/<(input|label|button)[^>]*data-testid="ws-admin-repo-(?:url|private|clear|maven-act|account-\w+)"[^>]*>/g)!) expect(tag).toContain(" disabled");
  });
});

describe("the dependency cache", () => {
  it("says how much there is of how much, with one unit for both, and where the limit is set", async () => {
    const { store } = await open();
    const html = await render(DependencyCacheCard, { store });
    expect(textOf(/data-testid="ws-admin-cache-rest"[\s\S]*?<\/dd><\/div>/.exec(html)![0].replace(/^[^>]*>/, ""))).toContain("已用 3.2 GB / 10 GB");
    expect([attr(/class="track"[^>]*><span[^>]*>/.exec(html)![0].replace(/^[^<]*</, "<"), "style")?.replace(/(\d+)\.\d+/, (all) => String(Math.round(Number(all)))).replace(";", ""), textOf(html).includes("满了先删最久没用的 · 上限在部署参数里改"), buttons(html)]).toEqual(["width:32%", true, ["导出…", "导入…", "清理…"]]);
    // The meter is read as a sentence.
    expect(attr(/<div class="track"[^>]*>/.exec(html)![0], "aria-valuetext")).toBe("已用 3.2 GB，上限 10 GB");
  });

  it("says the base library and what else there is on two lines, the meter only of the latter", async () => {
    const html = await render(DependencyCacheCard, { store: (await open(fakeDependencies({ state: withBase() }))).store });
    expect(textOf(/data-testid="ws-admin-cache-base"[\s\S]*?<\/div>/.exec(html)![0].replace(/^[^>]*>/, ""))).toBe("基础库 1,200 个 · 1 GB 不算在上限里，缓存满了也不删");
    expect(textOf(/data-testid="ws-admin-cache-rest"[\s\S]*?<\/dd><\/div>/.exec(html)![0])).toContain("基础库以外的");
    expect(html.match(/class="track"/g)).toHaveLength(1);
  });

  it("turns amber from nine tenths on, and says the two ways out", async () => {
    const html = await render(DependencyCacheCard, { store: (await open(fakeDependencies({ state: dependencies({ cache: { ...dependencies().cache, bytes: 9663676416 } }) }))).store });
    expect(html).toContain("amount is-full");
    expect(textOf(html)).toContain("快满了：满了先删最久没用的 要多放，在部署参数里调大上限；或者用“清理…”清掉很久没用的。");
  });

  it("says until when an import waits", async () => {
    const html = await render(DependencyCacheCard, { store: (await open(fakeDependencies({ state: withBase({ review: { ...waitingReview(), files: undefined } }) }))).store });
    expect(textOf(/data-testid="ws-admin-cache-waiting"[\s\S]*?<\/button>/.exec(html)![0].replace(/^[^>]*>/, ""))).toMatch(/^导入的依赖包在等你确认：\d+ 个文件这边也有、内容不一样 .+ 以前不定，就自动放弃 去确认…$/);
  });

  it("says what the installation came with, and how far it is", async () => {
    const seeds = [
      { name: "base-library-20261127.tar", bytes: 1, state: "done" as const, at: "2026-11-27T01:00:00Z", result: { added: 1180, present: 3, kept: 0, bytes: 1, merged: 2 } },
      { name: "extra.tar", bytes: 1, state: "importing" as const },
      { name: "broken.tar", bytes: 1, state: "failed" as const, code: "INVALID_ARCHIVE", error: "this is not an exported cache" },
      { name: "later.tar", bytes: 1, state: "new" as const },
      { name: "old.tar", bytes: 1, state: "done" as const, gone: true },
    ];
    const opened = await open(fakeDependencies({ state: withBase({ seeds }) }));
    const html = await render(DependencyCacheCard, { store: opened.store });
    const block = /data-testid="ws-admin-cache-seeds"[\s\S]*?<\/ul>/.exec(html)?.[0] ?? "";
    const lines = [...block.matchAll(/<li[^>]*data-state="(\w+)"[^>]*>([\s\S]*?)<\/li>/g)].map(([, state, text]) => [state, textOf(text!)]);
    expect(textOf(/<h5[^>]*>([^<]*)</.exec(block)![1]!)).toBe("安装包带来的");
    expect(lines.map(([state]) => state)).toEqual(["done", "importing", "failed", "new"]);
    expect(lines[0]![1]).toMatch(/^base-library-20261127\.tar 已并入基础库 · .+ · 加了 1,182 个$/);
    expect(lines.slice(1).map(([, text]) => text)).toEqual([
      "extra.tar 正在并入基础库…", "broken.tar 没并入：这个文件不是导出的依赖包，或者没有拷完整", "later.tar 后放进来的：依赖代理下次启动时并入基础库",
    ]);
  });

  it("writes both units where they differ, and says while it is counting", async () => {
    const fake = fakeDependencies({ state: dependencies({ cache: { ...dependencies().cache, bytes: 20971520, counting: true } }) });
    const html = await render(DependencyCacheCard, { store: (await open(fake)).store });
    expect(textOf(html)).toContain("已用 / 10 GB 正在数…");
    expect([textOf(html).includes("依赖代理刚启动，还在数，数字会涨。"), textOf(html).includes("部署参数")]).toEqual([true, false]);
  });

  it("is never more than full", async () => {
    const fake = fakeDependencies({ state: dependencies({ cache: { ...dependencies().cache, bytes: 21474836480 } }) });
    expect(await render(DependencyCacheCard, { store: (await open(fake)).store })).toContain("width:100%");
    const none = fakeDependencies({ state: dependencies({ cache: { bytes: 0, limit_bytes: 0, entries: 0, kinds: [] } }) });
    expect(await render(DependencyCacheCard, { store: (await open(none)).store })).toContain("width:0%");
  });

  it("exports what there is, and says what is in it", async () => {
    const opened = await open();
    const html = await render(CacheExportDialog, { store: opened.store, open: true });
    expect([...html.matchAll(/<label[^>]*data-kind="(\w+)"[^>]*>/g)].map(([tag, kind]) => [kind, attr(tag, "data-value"), / disabled/.test(tag)])).toEqual([["maven", "true", false], ["go", "true", false], ["pypi", "false", true], ["npm", "true", false]]);
    expect(textOf(html)).toContain("Maven 2 GB Go 模块 1 GB PyPI 没有 npm 205 MB");
    expect(textOf(html)).toContain("约 3.2 GB 取消 导出");
    // Kinds may add up to more than there is: the same content twice.
    const shared = await open(fakeDependencies({ state: dependencies({ cache: { ...dependencies().cache, bytes: 1073741824 } }) }));
    expect(textOf(await render(CacheExportDialog, { store: shared.store, open: true }))).toContain("约 1 GB 取消 导出");
    expect(textOf(html)).toContain("里面没有账号，但有仓库的地址，不要给外人。");
    const empty = await open(fakeDependencies({ state: dependencies({ cache: { bytes: 0, limit_bytes: 1, entries: 0, kinds: [{ kind: "maven", bytes: 0, entries: 0 }] } }) }));
    const none = await render(CacheExportDialog, { store: empty.store, open: true });
    expect([textOf(none).includes("缓存里还什么都没有：构建拿过的依赖才会在这里。"), none.includes("ws-admin-cache-export-yes"), buttons(none)]).toEqual([true, false, ["关闭"]]);
  });

  it("clears what nobody asked for lately, unless told otherwise, and warns of what cannot be fetched again", async () => {
    const opened = await open();
    const html = await render(CacheCleanDialog, { store: opened.store, open: true });
    expect([...html.matchAll(/<option[^>]*>([^<]*)</g)].map((m) => m[1])).toEqual(["30 天没用过的", "90 天没用过的", "180 天没用过的", "全部"]);
    expect(attr(/<select[^>]*>/.exec(html)![0], "data-value")).toBe(String(30 * 86400));
    // PyPI has no address, but nothing of it is there to be cleared.
    expect(textOf(html)).not.toContain("没填地址");
    const offline = await open(fakeDependencies({ state: dependencies({ repositories: [repository("maven"), repository("go"), repository("pypi"), repository("npm", { url: "https://registry.npmmirror.com" })] }) }));
    const warned = textOf(await render(CacheCleanDialog, { store: offline.store, open: true }));
    expect(warned).toContain("清掉的下次构建再下载；没填地址的，下载不了。 Maven、Go 模块 都没填地址：清掉的构建拿不到，构建会失败。");
  });

  it("takes a file to import, and nothing until one is chosen", async () => {
    const { store } = await open();
    const html = await render(CacheImportDialog, { store, open: true });
    expect([textOf(html).includes("把文件拖到这里 或者 选文件…"), / disabled/.test(/<button[^>]*data-testid="ws-admin-cache-import-yes"[^>]*>/.exec(html)![0])]).toEqual([true, true]);
    expect(attr(/<input[^>]*type="file"[^>]*>/.exec(html)![0], "accept")).toBe(".tar,application/x-tar");
  });

  it("says sizes as they are read", () => {
    const t = i18n.global.t as never;
    expect([0, 100, 1536, 20480, 1048576, 1572864, 215000000, 1073741824, 3435973836, 10737418240, 107374182400].map((bytes) => sayBytes(t, "zh-CN", bytes))).toEqual(["0 KB", "0.1 KB", "1.5 KB", "20 KB", "1 MB", "1.5 MB", "205 MB", "1 GB", "3.2 GB", "10 GB", "100 GB"]);
    expect(sayBytes(t, "de", 3435973836)).toContain("3,2");
  });
});

describe("maintenance", () => {
  async function care(network = fakeNetwork({ services: [networkService("报表导出", { unit: "wu_1", account: "zhou" }), networkService("工作台")] })) {
    const scope = effectScope();
    scopes.push(scope);
    const store = scope.run(() => useNetworkServices({ active: () => true, api: network.api }))!;
    await settle();
    return store;
  }

  it("is closed, with a line on what it is", async () => {
    const html = await render(MaintenanceCard, { store: await care() });
    expect([attr(/<button[^>]*>/.exec(html)![0], "aria-expanded"), textOf(html)]).toEqual(["false", "维护 平时用不到。退回旧版本之前要做的事在这里。"]);
  });

  it("names what would be stopped, and whose it is where the server says", async () => {
    const services = [networkService("报表导出", { unit: "wu_1", account: "zhou" }), networkService("工作台")];
    const html = await render(StopNetworkDialog, { services, open: true });
    expect(textOf(html)).toBe("停掉这 2 个服务？ 停掉以后打不开，数据和版本都留着。 报表导出 常驻 · zhou 工作台 只在会话里 取消 停掉");
    // An account's key is nobody's name.
    expect(html).not.toContain("local");
    expect(attr(/<ul[^>]*>/.exec(html)![0], "aria-label")).toBe("会停掉的服务");
  });
});

describe("in every language", () => {
  it("leaves nothing untranslated or unfilled", async () => {
    for (const locale of SUPPORTED_LOCALES) {
      setLocale(locale);
      const opened = await open(fakeDependencies({ state: dependencies(), answers: { maven: foundOk({ ok: false, code: "answers" }), go: foundOk({ ok: false, code: "address" }), npm: foundOk({ ok: false, code: "file-host", missing_hosts: ["cdn.example.com"] }) } }));
      opened.store.edit("maven", { url: "https://elsewhere.example.com" });
      opened.store.edit("go", { allowPrivate: true, sumdb: "x", fileHosts: ["a.example.com"] });
      opened.store.check();
      for (const kind of ["maven", "go", "pypi", "npm"] as const) opened.store.toggle(kind, true);
      const based = await open(fakeDependencies({
        state: withBase({ review: { ...waitingReview(), files: undefined }, seeds: [
          { name: "a.tar", bytes: 1, state: "done", at: "2026-11-27T01:00:00Z", result: { added: 3, present: 0, kept: 0, bytes: 1 } }, { name: "b.tar", bytes: 1, state: "importing" },
          { name: "c.tar", bytes: 1, state: "pending" }, { name: "d.tar", bytes: 1, state: "failed", code: "CACHE_LIMIT" }, { name: "e.tar", bytes: 1, state: "new" },
        ] }),
        review: waitingReview(),
      }));
      const filling = async (fill: ReturnType<typeof fillOf> | undefined) => {
        const opened = await open(fakeDependencies({ state: withBase({ features: ["base-library", "import-review", "fill"] }), problems: [missed("maven", "org/x/a/1.0/a-1.0.jar", { count: 3 }), missed("npm", "a/-/a-1.0.0.tgz")], fill }));
        const scope = effectScope();
        scopes.push(scope);
        const store = scope.run(() => useDependencyFill({ active: () => true, store: opened.store }))!;
        await settle();
        return store;
      };
      const done = await filling(fillOf({ state: "stopped" }));
      const running = await filling(fillOf({ state: "running", done: 3, current: ["npm/a/-/a-1.0.0.tgz"] }));
      const none = await filling(undefined);
      const html = [
        await repos(opened, view({ features: ["build"] })), await render(DependencyCacheCard, { store: opened.store }),
        await render(CacheExportDialog, { store: opened.store, open: true }), await render(CacheImportDialog, { store: opened.store, open: true }), await render(CacheCleanDialog, { store: opened.store, open: true }),
        await render(StopNetworkDialog, { services: [networkService("a", { unit: "u" }), networkService("b")], open: true }),
        await render(DependencyCacheCard, { store: based.store }), await render(CacheExportDialog, { store: based.store, open: true }),
        await render(CacheImportDialog, { store: based.store, open: true }), await render(CacheCleanDialog, { store: based.store, open: true }),
        await render(DependencyFillCard, { store: done }), await render(DependencyFillCard, { store: running }), await render(DependencyFillCard, { store: none }),
        await render(DependencyFillDialog, { store: done, open: true, view: true }), await render(DependencyFillDialog, { store: running, open: true, view: false }),
        await render(DependencyFillDialog, { store: none, open: true, view: false }),
      ].join(" ");
      expect(textOf(html), locale).not.toMatch(/webServiceSettings\.|\{\w+\}| \| /);
    }
  });
});
