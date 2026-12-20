import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, h, ref, type App } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { tidy } from "@/components/base/testing";
import { textOf } from "@/components/markupTesting";
import type { BuildRun, MissingDependency } from "@/api/webUnits";
import { button, click, find, flat, mountComponent, text, type HostNode } from "../websiteComponentTestHarness";
import BuildBlock from "./BuildBlock.vue";
import BuildDetail from "./BuildDetail.vue";
import MissingDeps from "./MissingDeps.vue";
import { canSwitch, FILL_SEEK_KEY, fixDraft, openDependencyFill, shortName, switchDraft, takeFillSeek, usable } from "./missingDeps";
import { askAgentKey, webServicesPanelKey } from "./panelKey";
import { aBuild, NOW } from "./testing";
import type { WebServicesPanel } from "./useWebServicesPanel";

const navigated = vi.hoisted(() => vi.fn(async () => {}));
const copied = vi.hoisted(() => vi.fn(async () => true));
const toasted = vi.hoisted(() => vi.fn());
vi.mock("@/api/platform", async (original) => ({ ...await original<typeof import("@/api/platform")>(), navigateStudio: navigated }));
vi.mock("@/agent/copyText", () => ({ copyPlainText: copied }));
vi.mock("@/components/base/toast", () => ({ toast: toasted, dismissToast: vi.fn() }));

/** A tab's storage, as far as the link to filling in uses it. */
function storage(): Storage {
  const kept = new Map<string, string>();
  return { getItem: (key: string) => kept.get(key) ?? null, setItem: (key: string, value: string) => void kept.set(key, value), removeItem: (key: string) => void kept.delete(key), clear: () => kept.clear(), key: () => null, get length() { return kept.size; } };
}
const apps: App[] = [];
beforeEach(async () => { vi.useFakeTimers(); vi.setSystemTime(NOW); await setLocale("zh-CN"); [navigated, copied, toasted].forEach(f => f.mockClear()); vi.stubGlobal("sessionStorage", storage()); });
afterEach(() => { apps.splice(0).forEach(app => app.unmount()); vi.useRealTimers(); vi.unstubAllGlobals(); });

const lib: MissingDependency = {
  kind: "maven", name: "org.springframework.boot:spring-boot-starter-web", version: "3.9.9", path: "/maven/org/springframework/boot/spring-boot-starter-web/3.9.9/spring-boot-starter-web-3.9.9.pom", reason: "absent",
  available: [{ version: "3.5.16", base: true }, { version: "3.4.1" }, { version: "3.4.0" }, { version: "3.3.5" }, { version: "3.3.4" }], more_available: 2,
};
const flask: MissingDependency = { kind: "pypi", name: "flask", version: "9.9.9", reason: "no-match", available: [{ version: "3.2.0", elsewhere: true }, { version: "3.1.3", base: true }] };
const express: MissingDependency = { kind: "npm", name: "express", version: "^9.0.0", reason: "no-match", available: [] };
const old: MissingDependency = { kind: "go", name: "example.com/m", version: "v9.0.0", path: "/go/example.com/m/@v/v9.0.0.zip", reason: "unauthorized" };
const failed = (missing: MissingDependency[]): BuildRun => {
  const run = aBuild(1, { build_id: "bld_0123456789abcdef0123", state: "failed", error: { code: "BUILD_FAILED", message: "" }, excerpt: "[ERROR] Failed to collect dependencies at\n[ERROR] BUILD FAILURE", missing, finished_at: new Date(NOW - 1000).toISOString() });
  run.steps[1].state = "failed";
  return run;
};
const panelOf = (admin: boolean) => ({ admin: ref(admin), agentName: ref("代码讲解") }) as unknown as WebServicesPanel;
const say = (key: string, params?: Record<string, unknown>) => i18n.global.t(`webServicePanel.${key}`, params ?? {});

async function render(component: object, props: Record<string, unknown>, opts: { admin?: boolean; ask?: (text: string) => void } = {}): Promise<string> {
  const app = createSSRApp({ render: () => h(component, props) }).use(i18n);
  app.provide(webServicesPanelKey, panelOf(opts.admin ?? false));
  if (opts.ask) app.provide(askAgentKey, opts.ask);
  return tidy(await renderToString(app));
}
const block = (run: BuildRun, opts: { admin?: boolean; ask?: (text: string) => void; output?: boolean } = {}) => render(BuildBlock, { run, now: NOW, version: 8, running: 7, name: "扩线原料", output: opts.output }, opts);
const detail = (run: BuildRun, opts: { admin?: boolean; ask?: (text: string) => void } = {}) =>
  render(BuildDetail, { run, read: () => new Promise(() => {}), version: 8, running: 7, current: 7, name: "扩线原料", by: "代码讲解", missingList: async () => {} }, opts);

describe("what the Agent is asked", () => {
  it("names each package as a sentence would, and what a build here could take instead", () => {
    expect([lib, flask, express, old].map(shortName)).toEqual(["spring-boot-starter-web", "flask", "express", "example.com/m"]);
    expect(usable(flask).map(version => version.version)).toEqual(["3.1.3"]);
    expect(canSwitch([express, old])).toBe(false);
    expect(canSwitch([express, flask])).toBe(true);
  });
  it("is to switch to the newest version that is here, and to replace what has none, then submit again", async () => {
    expect(switchDraft([lib, flask, express, old], { name: "扩线原料", version: "v8.0.0" }, say)).toBe("扩线原料 v8.0.0 缺依赖没构建成功。把 spring-boot-starter-web 改用 3.5.16、flask 改用 3.1.3，express、example.com/m 换一个这里有的库，改完再提交。");
    // Two misses of one package are one thing to change.
    expect(switchDraft([lib, { ...lib, path: "/maven/x.jar" }], { name: "扩线原料", version: "v8.0.0" }, say)).toBe("扩线原料 v8.0.0 缺依赖没构建成功。把 spring-boot-starter-web 改用 3.5.16，改完再提交。");
    expect(switchDraft([flask], { name: "扩线原料" }, say)).toBe("扩线原料的构建缺依赖，没构建成功。把 flask 改用 3.1.3，改完再提交。");
    expect(fixDraft({ name: "扩线原料", version: "v8.2.1", step: "构建" }, say)).toBe("扩线原料 v8.2.1 没构建成功，停在“构建”。看一下这一步的输出，修好再提交。");
    await setLocale("en");
    expect(switchDraft([lib, express], { name: "expand", version: "v8.0.0" }, say)).toBe("v8.0.0 of expand did not build: dependencies are missing. Switch spring-boot-starter-web to 3.5.16, replace express with libraries that are here, then submit again.");
  });
  it("leads an administrator to the card of filling in, once", () => {
    openDependencyFill();
    expect(navigated).toHaveBeenCalledWith("/manage/settings?tab=general");
    expect(sessionStorage.getItem(FILL_SEEK_KEY)).toBe("1");
    expect(takeFillSeek()).toBe(true);
    expect(takeFillSeek()).toBe(false);
  });
});

describe("a build that missed dependencies, at the top of the versions", () => {
  it("says how many, names the first two, and leads to its page", async () => {
    const html = await block(failed([lib, flask, express, old]), { output: true });
    expect(textOf(html)).toContain("v8.0.0 没构建成功：缺 4 个依赖 停在“构建” v7.0.0 照常在跑，没有受影响。 Maven org.springframework.boot:spring-boot-starter-web 3.9.9 PyPI flask 9.9.9 看缺了哪些");
    expect(textOf(html)).not.toContain("express");
    // Its lines are on its page: here they would only push the way on down.
    expect(html).not.toContain('class="excerpt"');
    // Without an input box to put it in, the Agent cannot be asked from here.
    expect(textOf(html)).not.toContain("让 Agent 改用");
    expect(textOf(await block(failed([lib]), { output: true, ask: vi.fn() }))).toContain("看缺了哪些 让 Agent 改用…");
    // Nothing here to switch to: only filling in helps.
    expect(textOf(await block(failed([express]), { output: true, ask: vi.fn() }))).not.toContain("让 Agent 改用");
  });
  it("of one that did not pass for another reason, gives its lines and asks the Agent to fix it", async () => {
    const html = await block(failed([]), { output: true, ask: vi.fn() });
    expect(textOf(html)).toContain("v8.0.0 没构建成功 停在“构建” v7.0.0 照常在跑，没有受影响。");
    expect(html).toContain('class="excerpt"');
    expect(textOf(html)).toContain("让 Agent 修 看完整输出");
    expect(await block(failed([]), { output: true })).not.toContain("web-service-build-fix");
  });
});

describe("a build's page", () => {
  it("says how it went, by whom and when, and opens the step it stopped at", async () => {
    const html = await detail(failed([lib, flask, express, old]), { admin: true, ask: vi.fn() });
    const all = textOf(html);
    expect(all).toContain("v8.0.0 没构建成功 停在“构建” 代码讲解提交 · ");
    expect(all).toContain("用了 31 秒 v7.0.0 照常在跑，没有受影响。 取源码");
    // What was not done is not drawn as failed.
    expect(all).toContain("测试 没做 启动并检查 没做");
    // The step it stopped at is open: what it missed, the ways on, then its last lines.
    expect(html).toMatch(/aria-expanded="true"[^>]*>.*构建/);
    expect(html.indexOf("web-service-build-missing")).toBeLessThan(html.indexOf("这一步最后几行"));
    expect(all).toContain("这一步最后几行 看这一步的全部输出 [ERROR] Failed to collect dependencies at");
    // Asking the Agent to fix it is for another reason than missing dependencies.
    expect(html).not.toContain("web-service-build-fix");
  });
  it("lists the first three, each as a sentence to a screen reader, and what each version is", async () => {
    const html = await detail(failed([lib, flask, express, old]), { admin: true, ask: vi.fn() });
    const all = textOf(html);
    expect(all).toContain("缺的依赖 4 个 下载缺失清单");
    expect(all).toContain("Maven，org.springframework.boot:spring-boot-starter-web，要 3.9.9，基础库和缓存里没有。 Maven org.springframework.boot:spring-boot-starter-web 要 3.9.9 · 基础库和缓存里没有 可用 3.5.16 · 基础库 3.4.1 · 缓存 3.4.0 · 缓存 3.3.5 · 缓存 还有 3 个版本");
    expect(all).toContain("PyPI flask 要 9.9.9 · 没有合要求的版本 可用 3.2.0 · 别的平台 3.2.0，这里装不上 3.1.3 · 基础库");
    // No version of it at all: said once as the reason, and where the versions would be.
    expect(all).toContain("npm express 要 ^9.0.0 · 基础库和缓存里一个版本也没有 可用：没有");
    expect(all).toContain("还有 1 个");
    expect(all).not.toContain("example.com/m");
    expect(html).toContain('aria-label="让 Agent 改用 3.5.16（基础库）"');
    expect(html).toContain('aria-label="让 Agent 改用 3.4.1（缓存）"');
    // Another platform's is not something to take.
    expect(html.match(/data-testid="web-service-build-missing-take"/g)).toHaveLength(5);
  });
  it("gives the two ways on: the Agent switches, or an administrator fills it in", async () => {
    const admin = textOf(await detail(failed([lib]), { admin: true, ask: vi.fn() }));
    expect(admin).toContain("接下来 A 改用这里有的版本 最快。Agent 把上面几个换成列出的版本，再构建。 让 Agent 改用… B 一定要原来的版本：补齐 下载缺失清单，到能上网的 Pogo 上补齐，带回补齐包导入这里，再构建。 去补齐依赖 下载缺失清单");
    const own = textOf(await detail(failed([lib]), { ask: vi.fn() }));
    expect(own).toContain("B 一定要原来的版本：请管理员补齐 把清单发给管理员。补齐以后回到这里再构建。 复制清单 下载缺失清单");
    // With nothing here to switch to, the first way says why it is closed.
    expect(textOf(await detail(failed([express, old]), { ask: vi.fn() }))).toContain("A 改用这里有的版本 上面几个在这里都没有可用的版本，这条路走不通。 B");
  });
  it("of one that did not pass for another reason asks the Agent to fix it", async () => {
    expect(textOf(await detail(failed([]), { ask: vi.fn() }))).toContain("这一步最后几行 看这一步的全部输出 [ERROR] Failed to collect dependencies at [ERROR] BUILD FAILURE 让 Agent 修");
  });
});

describe("the dependencies a build missed", () => {
  const mount = (props: Record<string, unknown>, ask = vi.fn()) => {
    const { app, root } = mountComponent(MissingDeps, "./web-services/MissingDeps.vue", { name: "扩线原料", version: "v8.0.0", ...props }, (configured) => {
      configured.use(i18n);
      configured.provide(askAgentKey, ask);
      configured.component("PgButton", { props: ["size", "variant", "disabled"], setup: (_p: unknown, { attrs, slots }: { attrs: Record<string, unknown>; slots: { default?: () => unknown; icon?: () => unknown } }) => () => h("button", attrs, [slots.icon?.(), slots.default?.()] as never) });
      for (const name of ["IconExport", "ChatLineSquare", "CopyDocument"]) configured.component(name, { render: () => null });
    });
    apps.push(app);
    return root;
  };
  const shown = (node: HostNode): string => (node.tag === "comment" ? "" : node.text + node.children.map(shown).join(""));
  it("puts what the Agent is asked into the input box: a version, or all of them", async () => {
    const ask = vi.fn();
    const root = mount({ run: failed([lib, flask, express]) }, ask);
    await click(find(root, node => node.props["aria-label"] === "让 Agent 改用 3.4.1（缓存）"));
    expect(ask).toHaveBeenLastCalledWith("把 spring-boot-starter-web 改用 3.4.1");
    await click(find(root, node => node.props["data-testid"] === "web-service-build-missing-ask"));
    expect(ask).toHaveBeenLastCalledWith("扩线原料 v8.0.0 缺依赖没构建成功。把 spring-boot-starter-web 改用 3.5.16、flask 改用 3.1.3，express 换一个这里有的库，改完再提交。");
  });
  it("downloads the list, for anybody, and leads an administrator to filling in", async () => {
    const download = vi.fn(async () => {});
    const admin = mount({ run: failed([lib, flask]), admin: true, download });
    await click(find(admin, node => node.props["data-testid"] === "web-service-build-missing-download"));
    expect(download).toHaveBeenCalledTimes(1);
    await click(button(admin, "去补齐依赖"));
    expect(navigated).toHaveBeenCalledWith("/manage/settings?tab=general");
    const own = mount({ run: failed([lib, flask]), download });
    expect(flat(own).some(node => node.props["data-testid"] === "web-service-build-missing-download")).toBe(true);
    expect(flat(own).some(node => node.props["data-testid"] === "web-service-build-missing-go-fill")).toBe(false);
  });
  it("copies the list for an administrator, and says how many and for whom", async () => {
    const own = mount({ run: failed([lib, express]) });
    await click(find(own, node => node.props["data-testid"] === "web-service-build-missing-copy"));
    expect(copied).toHaveBeenCalledWith("扩线原料 v8.0.0 构建时缺的依赖：\nMaven org.springframework.boot:spring-boot-starter-web 3.9.9（基础库和缓存里没有）\nnpm express ^9.0.0（基础库和缓存里一个版本也没有）");
    expect(toasted).toHaveBeenCalledWith("已复制 2 个依赖，可以发给管理员");
  });
  it("shows the first three, and the rest on request", async () => {
    const root = mount({ run: failed([lib, flask, express, old]) });
    expect(flat(root).filter(node => node.props["data-testid"] === "web-service-build-missing-item")).toHaveLength(3);
    await click(find(root, node => node.props["data-testid"] === "web-service-build-missing-all"));
    expect(flat(root).filter(node => node.props["data-testid"] === "web-service-build-missing-item")).toHaveLength(4);
    expect(flat(root).some(node => node.props["data-testid"] === "web-service-build-missing-all")).toBe(false);
    expect(shown(find(root, node => node.props["data-testid"] === "web-service-build-missing-switch"))).toContain("改用这里有的版本");
    expect(text(root)).toContain("Go 模块");
  });
});
