import { defineComponent, effectScope, h, markRaw, reactive, type App, type Component, type EffectScope } from "vue";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { i18n, setLocale } from "@/i18n";
import type { ImportResult, RepositoryCheck } from "@/api/webDependencies";
import { click, clientComponent, deferred, find, flat, flush, mountComponent, type HostNode } from "../websiteComponentTestHarness";
import CacheCleanDialog from "./CacheCleanDialog.vue";
import CacheExportDialog from "./CacheExportDialog.vue";
import CacheImportDialog from "./CacheImportDialog.vue";
import CacheKinds from "./CacheKinds.vue";
import DependencyFillCard from "./DependencyFillCard.vue";
import DependencyFillDialog from "./DependencyFillDialog.vue";
import CacheScopes from "./CacheScopes.vue";
import DialogSteps from "./DialogSteps.vue";
import FillFiles from "./FillFiles.vue";
import FillOutcome from "./FillOutcome.vue";
import ImportCheck from "./ImportCheck.vue";
import ImportEach from "./ImportEach.vue";
import ImportOutcome from "./ImportOutcome.vue";
import ImportPick from "./ImportPick.vue";
import LocalFound from "./LocalFound.vue";
import DependencyCacheCard from "./DependencyCacheCard.vue";
import MaintenanceCard from "./MaintenanceCard.vue";
import RepositoryAccount from "./RepositoryAccount.vue";
import RepositoryRow from "./RepositoryRow.vue";
import StopNetworkDialog from "./StopNetworkDialog.vue";
import { draftOf, type AccountDraft, type RepositoryDraft } from "./repositoryDraft";
import { dependencies, fakeDependencies, fakeNetwork, fillOf, foundOk, localReview, missed, networkService, repository, view, waitingReview, withBase, withLocal, withSummary } from "./testing";
import { useDependencyFill } from "./useDependencyFill";
import { useDependencies } from "./useDependencies";
import { useNetworkServices } from "./useNetworkServices";

const announced = vi.hoisted(() => vi.fn());
const toasted = vi.hoisted(() => vi.fn());
vi.mock("@/components/base/toast", () => ({ toast: toasted, dismissToast: vi.fn() }));
vi.mock("@/a11y/announce", async (original) => ({ ...await original<typeof import("@/a11y/announce")>(), announce: announced }));

const apps: App[] = [];
let scopes: EffectScope[] = [];
beforeEach(() => { setLocale("zh-CN"); announced.mockReset(); toasted.mockReset(); });
afterEach(() => {
  apps.splice(0).forEach((app) => app.unmount());
  scopes.splice(0).forEach((scope) => scope.stop());
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const Nothing = defineComponent({ render: () => null });
const Button = defineComponent({ props: ["disabled", "loading"], setup: (p, { attrs, slots }) => () => h("button", { ...attrs, disabled: p.disabled, "data-loading": p.loading }, slots.default?.()) });
const IconButton = defineComponent({ props: ["label", "disabled"], setup: (p, { attrs }) => () => h("button", { ...attrs, disabled: p.disabled, "aria-label": p.label }) });
const Field = defineComponent({ props: ["label", "hint", "error"], setup: (p, { attrs, slots }) => () => h("div", attrs, [h("b", p.label), p.error ? h("em", p.error) : null, slots.default?.({ id: "x", describedby: "y", invalid: !!p.error })]) });
const Input = defineComponent({ props: ["modelValue", "disabled"], emits: ["update:modelValue"], setup: (p, { attrs, emit }) => () => h("input", { ...attrs, value: p.modelValue, disabled: p.disabled, onInput: (event: { target: { value: string } }) => emit("update:modelValue", event.target.value) }) });
const Choice = defineComponent({ props: ["modelValue", "disabled"], emits: ["update:modelValue"], setup: (p, { attrs, emit, slots }) => () => h("select", { ...attrs, value: p.modelValue, disabled: p.disabled, onPick: (value: unknown) => emit("update:modelValue", value) }, slots.default?.()) });
const Box = defineComponent({ props: ["modelValue", "disabled"], emits: ["update:modelValue"], setup: (p, { attrs, emit, slots }) => () => h("label", { ...attrs, "data-on": p.modelValue, disabled: p.disabled, onClick: () => emit("update:modelValue", !p.modelValue) }, slots.default?.()) });
const Dialog = defineComponent({ props: ["modelValue", "title"], emits: ["update:modelValue", "opened"], setup: (p, { attrs, emit, slots }) => () => (p.modelValue ? h("dialog", { ...attrs, onDismiss: () => emit("update:modelValue", false) }, [h("h2", p.title), slots.default?.(), h("footer", slots.footer?.())]) : null) });
const RadioGroup = defineComponent({ props: ["modelValue", "disabled"], emits: ["update:modelValue"], setup: (p, { attrs, emit, slots }) => () => h("fieldset", { ...attrs, "data-value": p.modelValue, disabled: p.disabled, onPick: (value: unknown) => emit("update:modelValue", value) }, slots.default?.()) });
const Radio = defineComponent({ props: ["value"], setup: (p, { attrs, slots }) => () => h("span", { ...attrs, "data-radio": p.value }, slots.default?.()) });
const Segmented = defineComponent({ props: ["modelValue", "options", "label"], emits: ["update:modelValue"], setup: (p, { attrs, emit }) => () => h("div", { ...attrs, role: "radiogroup", "aria-label": p.label, "data-value": p.modelValue, onPick: (value: unknown) => emit("update:modelValue", value) }) });
const Diff = defineComponent({ props: ["diff", "path", "added", "removed"], setup: (p) => () => h("pre", { "data-testid": "diff" }, `${p.path} +${p.added} -${p.removed} ${p.diff}`) });

function mount(component: Component, file: string, props: Record<string, unknown>, children: Record<string, Component> = {}) {
  const { root, app } = mountComponent(component, `./web-services-admin/${file}`, props, (configured) => {
    configured.use(i18n);
    const base: Record<string, Component> = {
      PgButton: Button, PgIconButton: IconButton, PgField: Field, PgSegmented: Segmented, DiffView: Diff, "el-input": Input, "el-select": Choice, "el-option": Nothing, "el-checkbox": Box, "el-dialog": Dialog,
      "el-radio-group": RadioGroup, "el-radio": Radio, Warning: Nothing, Upload: Nothing, Close: Nothing, IconCheck: Nothing, IconWarning: Nothing,
      IconChevronDown: Nothing, IconChevronRight: Nothing, Check: Nothing, Clock: Nothing, Archive: Nothing, CopyDocument: Nothing, Download: Nothing, Key: Nothing,
      ArrowLeft: Nothing, ArrowRight: Nothing, Refresh: Nothing,
      ImportOutcome: clientComponent(ImportOutcome, "./web-services-admin/ImportOutcome.vue"),
      LocalFound: clientComponent(LocalFound, "./web-services-admin/LocalFound.vue"),
      ImportPick: clientComponent(ImportPick, "./web-services-admin/ImportPick.vue"),
      ImportCheck: clientComponent(ImportCheck, "./web-services-admin/ImportCheck.vue"),
      ImportEach: clientComponent(ImportEach, "./web-services-admin/ImportEach.vue"),
      DialogSteps: clientComponent(DialogSteps, "./web-services-admin/DialogSteps.vue"),
      CacheScopes: clientComponent(CacheScopes, "./web-services-admin/CacheScopes.vue"),
      FillFiles: clientComponent(FillFiles, "./web-services-admin/FillFiles.vue"),
      FillOutcome: clientComponent(FillOutcome, "./web-services-admin/FillOutcome.vue"),
    };
    for (const [name, child] of Object.entries({ ...base, ...children })) configured.component(name, child);
  });
  apps.push(app);
  return root;
}
/** Comments hold the place of what is not there; they are not text. */
const text = (node: HostNode): string => (node.tag === "comment" ? "" : node.text + node.children.map(text).join(""));
/** A press whose outcome is not waited for. */
const press = async (node: HostNode) => { if (node.props.disabled) throw new Error("disabled"); (node.props.onClick as () => unknown)(); await flush(); };
const byId = (root: HostNode, id: string) => find(root, (node) => node.props["data-testid"] === id);
const has = (root: HostNode, id: string) => flat(root).some((node) => node.props["data-testid"] === id);
const labelled = (root: HostNode, label: string) => find(root, (node) => node.tag === "button" && (text(node).trim() === label || node.props["aria-label"] === label));
const pick = async (node: HostNode, value: unknown) => { (node.props.onPick as (value: unknown) => void)(value); await flush(); };
const type = async (node: HostNode, value: string) => { (node.props.onInput as (event: unknown) => void)({ target: { value } }); await flush(); };
const words = (root: HostNode) => text(root).replace(/\s+/g, " ").trim();

async function proxy(fake = fakeDependencies()) {
  const scope = effectScope();
  scopes.push(scope);
  const store = markRaw(scope.run(() => useDependencies({ active: () => true, api: fake.api }))!);
  await flush();
  return { store, ...fake };
}

describe("the account of a repository", () => {
  const saved = repository("maven", { url: "https://maven.example.com", account: { saved: true, type: "basic" } });
  function account(draft: RepositoryDraft, of = saved) {
    const changes: (AccountDraft | null)[] = [];
    const props = reactive({ saved: of, draft, disabled: false, onChange: (next: AccountDraft | null) => { changes.push(next); props.draft = { ...props.draft, account: next }; } });
    return { root: mount(RepositoryAccount, "RepositoryAccount.vue", props), changes, props };
  }

  it("is replaced, and can be left as it was", async () => {
    const { root, changes } = account(draftOf(saved));
    expect(has(root, "ws-admin-repo-account-type")).toBe(false);
    await click(byId(root, "ws-admin-repo-account-replace"));
    expect(changes).toEqual([{ type: "basic", username: "", secret: "" }]);
    await type(byId(root, "ws-admin-repo-username"), "ci");
    await type(byId(root, "ws-admin-repo-secret"), "pw");
    expect(changes.slice(-1)[0]).toEqual({ type: "basic", username: "ci", secret: "pw" });
    await pick(byId(root, "ws-admin-repo-account-type"), "bearer");
    expect([changes.slice(-1)[0], has(root, "ws-admin-repo-username")]).toEqual([{ type: "bearer", username: "ci", secret: "pw" }, false]);
    await click(labelled(root, "不换了"));
    expect([changes.slice(-1)[0], has(root, "ws-admin-repo-account-replace")]).toEqual([null, true]);
  });

  it("is replaced by one of its kind", async () => {
    const bearer = repository("maven", { url: "https://maven.example.com", account: { saved: true, type: "bearer" } });
    const { root, changes } = account(draftOf(bearer), bearer);
    await click(byId(root, "ws-admin-repo-account-replace"));
    expect([changes, has(root, "ws-admin-repo-username"), byId(root, "ws-admin-repo-secret").props["aria-label"]]).toEqual([[{ type: "bearer", username: "", secret: "" }], false, "密钥"]);
  });

  it("is removed, and that can be taken back", async () => {
    const { root, changes } = account(draftOf(saved));
    await click(byId(root, "ws-admin-repo-account-remove"));
    expect([changes, words(root)]).toEqual([[{ type: "none", username: "", secret: "" }], "账号保存以后去掉账号不去掉了"]);
    await click(labelled(root, "不去掉了"));
    expect(changes.slice(-1)[0]).toBeNull();
    // The same by choosing none while it is being replaced.
    await click(byId(root, "ws-admin-repo-account-replace"));
    await pick(byId(root, "ws-admin-repo-account-type"), "none");
    expect(words(root)).toContain("保存以后去掉账号");
  });

  it("is entered again or removed with another address, and not kept", async () => {
    const { root, changes } = account({ ...draftOf(saved), url: "https://other.example.com" });
    await click(byId(root, "ws-admin-repo-account-again"));
    expect([changes.slice(-1)[0], flat(root).some((node) => text(node).trim() === "不换了")]).toEqual([{ type: "basic", username: "", secret: "" }, false]);
    await pick(byId(root, "ws-admin-repo-account-type"), "none");
    expect(words(root)).toBe("账号保存以后去掉账号重新填");
    await click(labelled(root, "重新填"));
    expect(has(root, "ws-admin-repo-username")).toBe(true);
  });

  it("starts as none where none is saved, and choosing none again is no change", async () => {
    const none = repository("go", { url: "https://goproxy.cn" });
    const { root, changes } = account(draftOf(none), none);
    expect([byId(root, "ws-admin-repo-account-type").props.value, has(root, "ws-admin-repo-secret")]).toEqual(["none", false]);
    await pick(byId(root, "ws-admin-repo-account-type"), "bearer");
    await type(byId(root, "ws-admin-repo-secret"), "key");
    expect([changes.slice(-1)[0], byId(root, "ws-admin-repo-secret").props["aria-label"], byId(root, "ws-admin-repo-secret").props.type]).toEqual([{ type: "bearer", username: "", secret: "key" }, "密钥", "password"]);
    await pick(byId(root, "ws-admin-repo-account-type"), "none");
    expect(changes.slice(-1)[0]).toBeNull();
  });
});

describe("a row", () => {
  const row = async (kind: "maven" | "go" | "pypi" | "npm", fake = fakeDependencies()) => {
    const opened = await proxy(fake);
    const Account = defineComponent({ props: ["draft"], emits: ["change"], setup: (_p, { emit }) => () => h("button", { "data-testid": "account", onClick: () => emit("change", { type: "none", username: "", secret: "" }) }) });
    return { root: mount(RepositoryRow, "RepositoryRow.vue", { store: opened.store, kind }, { RepositoryAccount: Account }), ...opened };
  };

  it("opens onto its form, and closes", async () => {
    const { root } = await row("maven");
    const toggle = byId(root, "ws-admin-repo-maven-open");
    expect([toggle.props["aria-expanded"], has(root, "ws-admin-repo-maven-form")]).toEqual([false, false]);
    await click(toggle);
    expect([toggle.props["aria-expanded"], toggle.props["aria-controls"], has(root, "ws-admin-repo-url")]).toEqual([true, byId(root, "ws-admin-repo-maven-form").props.id, true]);
    await click(toggle);
    expect(has(root, "ws-admin-repo-maven-form")).toBe(false);
  });

  it("opens where there is nothing to test, and takes what is typed", async () => {
    const { root, store, api } = await row("pypi");
    api.test.mockClear();
    await click(byId(root, "ws-admin-repo-pypi-act"));
    expect([has(root, "ws-admin-repo-pypi-form"), api.test.mock.calls.length]).toEqual([true, 0]);
    await type(byId(root, "ws-admin-repo-url"), "https://pypi.org/simple");
    // Its words, and the shorter ones of phone width, which the page's width shows one of.
    expect([store.draft("pypi").url, words(byId(root, "ws-admin-repo-pypi-act"))]).toEqual(["https://pypi.org/simple", "测试连接测试"]);
    await click(byId(root, "account"));
    expect(store.draft("pypi").account?.type).toBe("none");
  });

  it("says what a test found to who asked for it, and not what the page asked by itself", async () => {
    const { root, api } = await row("go");
    expect(announced).not.toHaveBeenCalled();
    api.test.mockResolvedValueOnce(foundOk({ ok: false, code: "timeout" }));
    await click(byId(root, "ws-admin-repo-go-act"));
    expect(announced.mock.calls).toEqual([["Go 模块：连不上：10 秒没有回应"]]);
    expect(words(byId(root, "ws-admin-repo-go-act"))).toBe("重试");
  });

  it("says nothing of a test that something else was typed under", async () => {
    const { root, store, api } = await row("go");
    const slow = deferred<RepositoryCheck>();
    api.test.mockImplementationOnce(async () => slow.promise);
    await press(byId(root, "ws-admin-repo-go-act"));
    store.edit("go", { url: "https://goproxy.io" });
    slow.resolve(foundOk());
    await flush();
    expect(announced).not.toHaveBeenCalled();
  });

  it("says nothing of a host that was allowed and forbidden again before it was known", async () => {
    const { root, store, api } = await row("npm", fakeDependencies({ state: dependencies(), answers: { npm: foundOk({ ok: false, code: "file-host", missing_hosts: ["cdn.example.com"] }) } }));
    const slow = deferred<RepositoryCheck>();
    api.test.mockImplementationOnce(async () => slow.promise);
    await press(labelled(root, "允许 cdn.example.com"));
    store.edit("npm", { fileHosts: [] });
    slow.resolve(foundOk());
    await flush();
    expect(announced).not.toHaveBeenCalled();
  });

  it("says nothing of a test that was not made because of what is typed", async () => {
    const { root, store } = await row("go");
    store.edit("go", { url: "goproxy.io" });
    await click(byId(root, "ws-admin-repo-go-act"));
    expect([announced.mock.calls.length, words(byId(root, "ws-admin-repo-go-form")).includes("要以 https:// 开头")]).toEqual([0, true]);
  });

  it("allows a host, forbids one, and clears the address", async () => {
    const fake = fakeDependencies();
    fake.api.test.mockImplementation(async (kind, settings): Promise<RepositoryCheck> => (kind !== "npm" || settings?.file_hosts?.length ? foundOk() : foundOk({ ok: false, code: "file-host", missing_hosts: ["cdn.example.com"] })));
    const { root, store } = await row("npm", fake);
    await click(labelled(root, "允许 cdn.example.com"));
    expect([store.draft("npm").fileHosts, announced.mock.lastCall]).toEqual([["cdn.example.com"], ["npm：连接正常 · 还没保存"]]);
    await click(byId(root, "ws-admin-repo-npm-open"));
    await click(labelled(root, "去掉 cdn.example.com"));
    expect(store.draft("npm").fileHosts).toEqual([]);
    await click(byId(root, "ws-admin-repo-clear"));
    expect([store.draft("npm").url, words(byId(root, "ws-admin-repo-npm-act")), has(root, "ws-admin-repo-clear")]).toEqual(["", "填写", false]);
  });

  it("does not close More under what is being changed in it", async () => {
    const fake = fakeDependencies();
    fake.held.state.repositories = fake.held.state.repositories.map((row) => (row.kind === "go" ? { ...row, allow_private: true } : row));
    const { root, store } = await row("go", fake);
    await click(byId(root, "ws-admin-repo-go-open"));
    await click(byId(root, "ws-admin-repo-private"));
    expect([store.draft("go").allowPrivate, has(root, "ws-admin-repo-private")]).toEqual([false, true]);
    await click(byId(root, "ws-admin-repo-more"));
    expect(has(root, "ws-admin-repo-private")).toBe(false);
  });

  it("has what is seldom needed under More, open where something of it is set", async () => {
    const { root, store } = await row("go");
    await click(byId(root, "ws-admin-repo-go-open"));
    const more = byId(root, "ws-admin-repo-more");
    expect(more.props["aria-expanded"]).toBe(false);
    await click(more);
    await click(byId(root, "ws-admin-repo-private"));
    await type(byId(root, "ws-admin-repo-sumdb"), "https://sum.golang.org");
    expect([store.draft("go").allowPrivate, store.draft("go").sumdb]).toEqual([true, "https://sum.golang.org"]);
    await click(more);
    expect([more.props["aria-expanded"], has(root, "ws-admin-repo-sumdb")]).toEqual([false, false]);
    // What is wrong in it is not hidden, and does not hide again while it is put right.
    store.edit("go", { sumdb: "sum" });
    await store.test("go");
    await flush();
    expect([more.props["aria-expanded"], words(root).includes("要以 https:// 开头")]).toEqual([true, true]);
    await type(byId(root, "ws-admin-repo-sumdb"), "https://sum.golang.org");
    expect([more.props["aria-expanded"], words(root).includes("要以 https:// 开头")]).toEqual([true, false]);
  });
});

describe("the cache", () => {
  it("opens one dialog at a time", async () => {
    const { store } = await proxy();
    const Stub = (id: string) => defineComponent({ props: ["open", "store"], emits: ["close"], setup: (p, { emit }) => () => (p.open ? h("button", { "data-testid": id, onClick: () => emit("close") }) : null) });
    const root = mount(DependencyCacheCard, "DependencyCacheCard.vue", { store }, { AdminCard: defineComponent({ setup: (_p, { slots }) => () => h("section", [slots.actions?.(), slots.default?.()]) }), CacheExportDialog: Stub("export"), CacheImportDialog: Stub("import"), CacheCleanDialog: Stub("clean") });
    const shown = () => ["export", "import", "clean"].filter((id) => has(root, id));
    for (const id of ["export", "import", "clean"]) {
      await click(byId(root, `ws-admin-cache-${id}`));
      expect(shown()).toEqual([id]);
      await click(byId(root, id));
      expect(shown()).toEqual([]);
    }
  });

  const boxes = (root: HostNode) => flat(root).filter((node) => node.tag === "label").map((node) => [node.props["data-kind"], node.props["data-on"]]);
  const kinds = { CacheKinds: clientComponent(CacheKinds, "./web-services-admin/CacheKinds.vue") };

  it("is downloaded by the browser, in the kinds that were chosen, when the proxy answers", async () => {
    const { store, api } = await proxy();
    const link = { href: "", download: "x", click: vi.fn() };
    vi.stubGlobal("document", { createElement: () => link });
    const closed = vi.fn();
    const root = mount(CacheExportDialog, "CacheExportDialog.vue", { open: true, store, onClose: closed }, kinds);
    expect(boxes(root)).toEqual([["maven", true], ["go", true], ["pypi", false], ["npm", true]]);
    await click(find(root, (node) => node.props["data-kind"] === "go"));
    api.state.mockRejectedValueOnce(Object.assign(new Error("x"), { code: "DEPENDENCIES_UNAVAILABLE" }));
    await click(byId(root, "ws-admin-cache-export-yes"));
    expect([link.click.mock.calls.length, words(root).includes("依赖代理没有回应，请稍后重试"), closed.mock.calls.length]).toEqual([0, true, 0]);
    await click(byId(root, "ws-admin-cache-export-yes"));
    expect([link.href, link.click.mock.calls.length, closed.mock.calls.length, toasted.mock.calls]).toEqual(["/api/web-services/dependencies/cache/export?kind=maven&kind=npm", 1, 1, [["已开始下载，约 2.2 GB", { tone: "success" }]]]);
  });

  it("is downloaded whole where all kinds are chosen, and not at all where none is", async () => {
    const every = dependencies();
    const { store } = await proxy(fakeDependencies({ state: { ...every, cache: { ...every.cache, kinds: every.cache.kinds.map((kind) => ({ ...kind, entries: 1 })) } } }));
    const link = { href: "", download: "", click: vi.fn() };
    vi.stubGlobal("document", { createElement: () => link });
    const root = mount(CacheExportDialog, "CacheExportDialog.vue", { open: true, store }, kinds);
    await click(byId(root, "ws-admin-cache-export-yes"));
    expect(link.href).toBe("/api/web-services/dependencies/cache/export");
    for (const kind of ["maven", "go", "pypi", "npm"]) await click(find(root, (node) => node.props["data-kind"] === kind));
    expect(byId(root, "ws-admin-cache-export-yes").props.disabled).toBe(true);
  });

  it("is cleared of what was chosen, and says what came of it", async () => {
    const { store, api } = await proxy();
    const closed = vi.fn();
    const props = reactive({ open: true, store, onClose: closed });
    const root = mount(CacheCleanDialog, "CacheCleanDialog.vue", props, kinds);
    await click(byId(root, "ws-admin-cache-clean-yes"));
    await click(find(root, (node) => node.props["data-kind"] === "npm"));
    await pick(byId(root, "ws-admin-cache-clean-which"), 0);
    api.clean.mockResolvedValueOnce({ entries: 0, bytes: 0 });
    await click(byId(root, "ws-admin-cache-clean-yes"));
    expect([api.clean.mock.calls, toasted.mock.calls.map(([said]) => said), closed.mock.calls.length, api.state.mock.calls.length]).toEqual([
      [[{ kinds: ["maven", "go", "npm"], unused_seconds: 2592000 }], [{ kinds: ["maven", "go"] }]], ["清掉了 12 个，腾出 1 MB", "没有可清理的"], 2, 3,
    ]);
    // Opened again it starts from the beginning.
    props.open = false;
    await flush();
    props.open = true;
    await flush();
    expect([boxes(root).filter(([, on]) => on).length, byId(root, "ws-admin-cache-clean-which").props.value]).toEqual([3, 2592000]);
  });

  it("is cleared of everything where all kinds are chosen, and says why it was not", async () => {
    const every = dependencies();
    const { store, api } = await proxy(fakeDependencies({ state: { ...every, cache: { ...every.cache, kinds: every.cache.kinds.map((kind) => ({ ...kind, entries: 1 })) } } }));
    const closed = vi.fn();
    const root = mount(CacheCleanDialog, "CacheCleanDialog.vue", { open: true, store, onClose: closed }, kinds);
    await pick(byId(root, "ws-admin-cache-clean-which"), 0);
    api.clean.mockRejectedValueOnce(Object.assign(new Error("disk"), { code: "INTERNAL" }));
    await click(byId(root, "ws-admin-cache-clean-yes"));
    expect([api.clean.mock.calls[0], words(root).includes("没清理成：disk"), closed.mock.calls.length]).toEqual([[{}], true, 0]);
    api.clean.mockRejectedValueOnce(Object.assign(new Error("x"), { code: "DEPENDENCIES_UNAVAILABLE" }));
    await click(byId(root, "ws-admin-cache-clean-yes"));
    expect(words(root)).toContain("没清理成：依赖代理没有回应，请稍后重试");
  });

  const file = { name: "cache.tar", size: 3 * 1024 * 1024 } as File;
  async function importing(fake = fakeDependencies()) {
    const opened = await proxy(fake);
    const closed = vi.fn();
    const props = reactive({ open: false, store: opened.store, onClose: closed });
    const root = mount(CacheImportDialog, "CacheImportDialog.vue", props);
    props.open = true;
    await flush();
    const choose = async (chosen: unknown = file) => {
      const target = { files: [chosen], value: "x" };
      (byId(root, "ws-admin-cache-import-file").props.onChange as (event: unknown) => void)({ target });
      await flush();
      // The same file can be chosen again, after it was made anew.
      expect(target.value).toBe("");
    };
    return { root, closed, props, choose, ...opened };
  }

  it("takes a file, says how much has gone, and what came of it", async () => {
    const { root, choose, api, closed } = await importing();
    expect(byId(root, "ws-admin-cache-import-yes").props.disabled).toBe(true);
    await choose();
    expect(words(root)).toContain("cache.tar3 MB");
    const slow = deferred<ImportResult>();
    api.importArchive.mockImplementationOnce(async (_file, options) => { options!.onProgress!(0.5); return slow.promise; });
    await press(byId(root, "ws-admin-cache-import-yes"));
    expect([find(root, (node) => node.props.role === "progressbar").props["aria-valuenow"], words(root).includes("正在上传")]).toEqual([50, true]);
    const progress = api.importArchive.mock.calls[0]![1]!.onProgress!;
    progress(1);
    await flush();
    expect(words(root)).toContain("正在核对：数里面有什么、和这边比。别关这一页。");
    slow.resolve({ added: 812, present: 40, kept: 3, bytes: 1181116006 });
    await flush();
    expect(words(byId(root, "ws-admin-cache-import-result"))).toBe("已导入，放进了缓存加了 812 个40 个已经有3 个不一样的，留的是这边的缓存多了 1.1 GB构建现在就能用这些；在“依赖缓存”里能看到缓存多了多少。");
    expect(api.state).toHaveBeenCalledTimes(2);
    await click(labelled(root, "关闭"));
    expect(closed).toHaveBeenCalledOnce();
  });

  it("says only what there is to say", async () => {
    const { root, choose, api } = await importing();
    await choose();
    api.importArchive.mockResolvedValueOnce({ added: 0, present: 0, kept: 0, bytes: 0 });
    await click(byId(root, "ws-admin-cache-import-yes"));
    expect(words(byId(root, "ws-admin-cache-import-result"))).toBe("已导入，放进了缓存加了 0 个构建现在就能用这些；在“依赖缓存”里能看到缓存多了多少。");
  });

  it("says why a file was refused, and can be tried again", async () => {
    const { root, choose, api } = await importing();
    await choose();
    for (const [code, said] of [["INVALID_ARCHIVE", "这个文件不是“导出”得到的"], ["CACHE_LIMIT", "放不下：导入以后会超过缓存的上限 10 GB。"], ["BUSY", "正在导入另一个文件"], ["NETWORK", "没传完，连接断了。"], ["DEPENDENCIES_UNAVAILABLE", "依赖代理没有回应"], ["OTHER", "没导入成：own words"]] as const) {
      api.importArchive.mockRejectedValueOnce(Object.assign(new Error("own words"), { code }));
      await click(byId(root, "ws-admin-cache-import-yes"));
      expect(words(root), code).toContain(said);
    }
    expect(words(root)).toContain("cache.tar");
    // Another file is another try.
    await choose({ name: "other.tar", size: 1 });
    expect([words(root).includes("other.tar"), words(root).includes("没导入成")]).toEqual([true, false]);
  });

  it("can be called off while it is sent, and is not closed by a click beside it", async () => {
    const { root, choose, api, closed, props } = await importing();
    await choose();
    let signal!: AbortSignal;
    api.importArchive.mockImplementationOnce(async (_file, options) => { signal = options!.signal!; return new Promise(() => {}); });
    await press(byId(root, "ws-admin-cache-import-yes"));
    (find(root, (node) => node.tag === "dialog").props.onDismiss as () => void)();
    await flush();
    expect([closed.mock.calls.length, signal.aborted]).toEqual([0, false]);
    await click(labelled(root, "取消"));
    expect([signal.aborted, has(root, "ws-admin-cache-import-file"), closed.mock.calls.length]).toEqual([true, true, 0]);
    (find(root, (node) => node.tag === "dialog").props.onDismiss as () => void)();
    await flush();
    expect(closed).toHaveBeenCalledOnce();
    // Opened again nothing is left of it.
    props.open = false;
    await flush();
    props.open = true;
    await flush();
    expect(words(root)).toContain("把文件拖到这里");
  });

  it("says nothing of what comes of it once it was called off", async () => {
    for (const end of ["resolve", "reject"] as const) {
      const { root, choose, api } = await importing();
      await choose();
      const slow = deferred<ImportResult>();
      api.importArchive.mockImplementationOnce(async () => slow.promise);
      await press(byId(root, "ws-admin-cache-import-yes"));
      await click(labelled(root, "取消"));
      if (end === "resolve") slow.resolve({ added: 1, present: 0, kept: 0, bytes: 1 });
      else slow.reject(Object.assign(new Error("late"), { code: "OTHER" }));
      await flush();
      expect([has(root, "ws-admin-cache-import-result"), words(root).includes("没导入成"), byId(root, "ws-admin-cache-import-yes").props["data-loading"]]).toEqual([false, false, false]);
    }
  });

  it("takes a file that is dropped", async () => {
    const { root } = await importing();
    const zone = find(root, (node) => typeof node.props.onDrop === "function");
    (zone.props.onDragenter as (event: unknown) => void)({ preventDefault() {} });
    await flush();
    expect(String(zone.props.class)).toContain("is-over");
    (zone.props.onDrop as (event: unknown) => void)({ preventDefault() {}, dataTransfer: { files: [file] } });
    await flush();
    expect([words(root).includes("cache.tar"), String(zone.props.class).includes("is-over")]).toEqual([true, false]);
  });
});

describe("the base library and imports that wait", () => {
  const kinds = { CacheKinds: clientComponent(CacheKinds, "./web-services-admin/CacheKinds.vue"), CacheScopes: clientComponent(CacheScopes, "./web-services-admin/CacheScopes.vue") };
  const card = (store: unknown) => {
    const Stub = (id: string) => defineComponent({ props: ["open", "store", "resume"], emits: ["close", "clean"], setup: (p, { emit }) => () => (p.open ? h("div", { "data-testid": id, "data-resume": String(!!p.resume) }, [h("button", { "data-testid": `${id}-close`, onClick: () => emit("close") }), h("button", { "data-testid": `${id}-clean`, onClick: () => emit("clean") })]) : null) });
    return mount(DependencyCacheCard, "DependencyCacheCard.vue", { store }, { AdminCard: defineComponent({ setup: (_p, { slots }) => () => h("section", [slots.actions?.(), slots.default?.()]) }), CacheExportDialog: Stub("export"), CacheImportDialog: Stub("import"), CacheCleanDialog: Stub("clean") });
  };

  it("says what is in the base library, which is not within the limit", async () => {
    const { store } = await proxy(fakeDependencies({ state: withBase() }));
    const root = card(store);
    expect(words(byId(root, "ws-admin-cache-used"))).toBe("2.2 GB / 10 GB");
    expect(words(byId(root, "ws-admin-cache-base"))).toBe("基础库1,200 个 · 1 GB不算在上限里，缓存满了也不删");
    expect(words(byId(root, "ws-admin-cache-rest"))).toContain("基础库以外的");
    expect(has(root, "ws-admin-cache-waiting")).toBe(false);
  });

  it("offers what waits, and opens the import at its check; a refusal can lead to cleaning", async () => {
    const { store } = await proxy(fakeDependencies({ state: withBase({ review: { ...waitingReview(), files: undefined } }) }));
    const root = card(store);
    expect(words(byId(root, "ws-admin-cache-waiting"))).toMatch(/^导入的依赖包在等你确认：2 个文件这边也有、内容不一样.+ 以前不定，就自动放弃去确认…$/);
    await click(byId(root, "ws-admin-cache-waiting-open"));
    expect(byId(root, "import").props["data-resume"]).toBe("true");
    await click(byId(root, "import-close"));
    await click(byId(root, "ws-admin-cache-import"));
    expect(byId(root, "import").props["data-resume"]).toBe("false");
    await click(byId(root, "import-clean"));
    expect([has(root, "import"), has(root, "clean")]).toEqual([false, true]);
  });

  const file = { name: "cache.tar", size: 3 * 1024 * 1024 } as File;
  async function importing(state = withSummary(), review = waitingReview({ base: false, fits: { base: true, cache: true } })) {
    const opened = await proxy(fakeDependencies({ state, review }));
    const closed = vi.fn();
    const cleaned = vi.fn();
    const props = reactive({ open: true, resume: false, store: opened.store, onClose: closed, onClean: cleaned });
    const root = mount(CacheImportDialog, "CacheImportDialog.vue", props, kinds);
    await flush();
    (byId(root, "ws-admin-cache-import-file").props.onChange as (event: unknown) => void)({ target: { files: [file], value: "x" } });
    await flush();
    opened.api.importArchive.mockResolvedValueOnce({ added: 0, present: 0, kept: 0, bytes: 0, review });
    return { root, closed, cleaned, props, ...opened };
  }
  const steps = (root: HostNode) => attr(byId(root, "ws-admin-steps"), "aria-label");
  const attr = (node: HostNode, name: string) => node.props[name];
  const placeOf = (root: HostNode, base: boolean) => find(root, (node) => node.tag === "input" && node.props.value === String(base));
  const POM = "maven/org/x/a/1.0/a-1.0.pom";
  const TGZ = "npm/file/b/b-1.0.0.tgz";

  it("checks every import first, with nothing changed, and says what it has and where it goes", async () => {
    const { root, api } = await importing();
    expect([steps(root), words(byId(root, "ws-admin-cache-import-yes"))]).toEqual(["第 1 步，共 3 步：选文件", "上传核对"]);
    await click(byId(root, "ws-admin-cache-import-yes"));
    // A machine with repositories keeps what it is given in the cache, to begin with.
    expect(api.importArchive.mock.calls[0]![1]).toMatchObject({ summary: true, base: false });
    expect(steps(root)).toBe("第 2 步，共 3 步：核对");
    expect(words(byId(root, "ws-admin-cache-review-file"))).toBe("cache.tar另一台 Pogo 导出的依赖包3 MB");
    expect(words(byId(root, "ws-admin-cache-review-tiles"))).toBe("8新的1一样的2不一样的1版本列表，两边合并");
    expect(words(byId(root, "ws-admin-cache-review-place"))).toBe("放到哪并入基础库缓存满了也不删。没网的机器长期要用的放这里放进缓存算在上限里，满了先删最久没用的基础库还能放 18,800 个；缓存还剩 7.8 GB。两边都放得下。");
    expect([placeOf(root, true).props.checked, placeOf(root, false).props.checked]).toEqual([false, true]);
    expect(words(root)).toMatch(/.+ 以前不定，就自动放弃。这期间这边什么都没改。/);
    expect(api.commitReview).not.toHaveBeenCalled();
    (placeOf(root, true).props.onChange as (event: unknown) => void)({ target: { checked: true } });
    await flush();
    await click(byId(root, "ws-admin-cache-review-yes"));
    expect(api.commitReview.mock.calls[0]![0]).toEqual({ id: "r1", default: "keep", base: true });
    expect(steps(root)).toBe("第 3 步，共 3 步：结果");
    expect(words(byId(root, "ws-admin-cache-import-result"))).toBe("已导入，并入了基础库加了 8 个1 个已经有2 个不一样的，留的是这边的1 个版本列表合并了两边的版本基础库多了 4 KB构建现在就能用这些；在“依赖缓存”里能看到基础库多了多少。");
  });

  it("puts what a machine without repositories imports into the base library, to begin with", async () => {
    const empty = (["maven", "go", "pypi", "npm"] as const).map((kind) => repository(kind));
    const { root, api } = await importing(withSummary({ repositories: empty }), waitingReview({ base: true, fits: { base: true, cache: true } }));
    await click(byId(root, "ws-admin-cache-import-yes"));
    expect(api.importArchive.mock.calls[0]![1]).toMatchObject({ summary: true, base: true });
  });

  it("greys the place where it does not fit, and keeps the other", async () => {
    const { root, api } = await importing(withSummary(), waitingReview({ base: true, fits: { base: false, cache: true } }));
    await click(byId(root, "ws-admin-cache-import-yes"));
    const base = find(root, (node) => node.props["data-place"] === "base");
    expect([String(base.props.class).includes("is-off"), placeOf(root, true).props["aria-disabled"], words(base)]).toEqual([true, true, "并入基础库缓存满了也不删。没网的机器长期要用的放这里基础库放不下这么多，只能放进缓存。"]);
    (placeOf(root, true).props.onChange as (event: unknown) => void)({ target: { checked: true } });
    await flush();
    await click(byId(root, "ws-admin-cache-review-yes"));
    expect(api.commitReview.mock.calls[0]![0]).toMatchObject({ base: false });
    const other = await importing(withSummary(), waitingReview({ base: false, fits: { base: true, cache: false } }));
    await click(byId(other.root, "ws-admin-cache-import-yes"));
    expect(words(find(other.root, (node) => node.props["data-place"] === "cache"))).toContain("缓存放不下（上限 10 GB），只能并入基础库。");
    await click(byId(other.root, "ws-admin-cache-review-yes"));
    expect(other.api.commitReview.mock.calls[0]![0]).toMatchObject({ base: true });
  });

  it("chooses the files that differ one by one, by the names a person reads", async () => {
    const { root, api } = await importing();
    await click(byId(root, "ws-admin-cache-import-yes"));
    await pick(byId(root, "ws-admin-cache-review-all"), "each");
    expect(words(byId(root, "ws-admin-cache-review-brief"))).toBe("cache.tar放进缓存 · 新的 8 · 一样的 1改去向");
    const rows = flat(byId(root, "ws-admin-cache-review-files")).filter((node) => node.props.role === "option");
    expect(rows.map((row) => words(row))).toEqual(["Mavena-1.0.pomorg/x/a/1.0/这边的导入的2 KB → 3 KB", "npmb-1.0.0.tgzb/这边的导入的2 KB → 3 KB"]);
    expect(rows[0]!.props["aria-label"]).toMatch(/^a-1\.0\.pom，Maven，这边 2 KB · .+拿到，导入的 3 KB · .+拿到，留这边的$/);
    // The text one is compared at once: what differs, with the lines around it.
    expect(api.reviewDiff.mock.calls[0]!.slice(0, 2)).toEqual(["r1", POM]);
    expect(words(byId(root, "ws-admin-cache-review-compare"))).toContain("− 这边的+ 导入的1 处不一样");
    expect(flat(byId(root, "ws-admin-cache-review-lines")).filter((node) => node.tag === "li").map((node) => node.props["aria-label"])).toEqual(["第 1 行：<project>", "第 2 行，删去：  <name>ours</name>", "第 2 行，加上：  <name>theirs</name>"]);
    // Up and down go along the list, right takes the import's.
    const list = byId(root, "ws-admin-cache-review-files");
    (list.props.onKeydown as (event: unknown) => void)({ key: "ArrowRight", preventDefault() {} });
    await flush();
    expect(words(byId(root, "ws-admin-cache-review-yes"))).toBe("导入（换掉 1 个）");
    expect(announced).toHaveBeenLastCalledWith("a-1.0.pom：用导入的");
    (list.props.onKeydown as (event: unknown) => void)({ key: "ArrowDown", preventDefault() {} });
    await flush();
    expect(words(byId(root, "ws-admin-cache-review-table"))).toContain("大小2 KB3 KB");
    expect(words(root)).toContain("不是文本，只能比大小、拿到的时间和校验值。");
    await click(byId(root, "ws-admin-cache-review-yes"));
    expect(api.commitReview.mock.calls[0]![0]).toEqual({ id: "r1", default: "keep", take: [POM], base: false });
  });

  it("lists the first thousand, and says what the rest get", async () => {
    const { root, api } = await importing(withSummary(), waitingReview({ base: false, conflicts: 1500, fits: { base: true, cache: true } }));
    await click(byId(root, "ws-admin-cache-import-yes"));
    await pick(byId(root, "ws-admin-cache-review-all"), "take");
    await pick(byId(root, "ws-admin-cache-review-all"), "each");
    expect(words(root)).toContain("一共 1,500 个，列出前 2 个；其余按“全部用导入的”处理。");
    expect(words(byId(root, "ws-admin-cache-review-yes"))).toBe("导入（换掉 1500 个）");
    (find(flat(byId(root, "ws-admin-cache-review-files")).find((node) => node.props["data-key"] === TGZ)!, (node) => node.props["data-choice"] === "keep").props.onClick as (event: unknown) => void)({ stopPropagation() {} });
    await flush();
    await click(byId(root, "ws-admin-cache-review-yes"));
    expect(api.commitReview.mock.calls[0]![0]).toEqual({ id: "r1", default: "take", keep: [TGZ], base: false });
  });

  it("lets go of an import, or leaves it waiting", async () => {
    const later = await importing();
    await click(byId(later.root, "ws-admin-cache-import-yes"));
    await click(byId(later.root, "ws-admin-cache-review-later"));
    expect([later.closed.mock.calls.length, later.api.discardReview.mock.calls.length]).toEqual([1, 0]);
    const { root, api, closed } = await importing();
    await click(byId(root, "ws-admin-cache-import-yes"));
    await click(byId(root, "ws-admin-cache-review-discard"));
    expect([api.discardReview.mock.calls[0], toasted.mock.calls[0], closed.mock.calls.length]).toEqual([["r1"], ["已放弃这次导入，缓存没有变", { tone: "success" }], 1]);
  });

  it("opens on the import that waits, and says when it is not there any more", async () => {
    const opened = await proxy(fakeDependencies({ state: withSummary(), review: waitingReview({ fits: { base: true, cache: true } }) }));
    const root = mount(CacheImportDialog, "CacheImportDialog.vue", reactive({ open: true, resume: true, store: opened.store }), kinds);
    await flush();
    expect([words(byId(root, "ws-admin-cache-review-file")), has(root, "ws-admin-cache-review-place")]).toEqual(["另一台 Pogo 导出的依赖包4 KB", true]);
    opened.api.commitReview.mockRejectedValueOnce(Object.assign(new Error("x"), { code: "NO_REVIEW" }));
    await click(byId(root, "ws-admin-cache-review-yes"));
    expect(words(byId(root, "ws-admin-cache-import-gone"))).toBe("这次导入已经不在了：过期了、被放弃了，或者依赖代理重启过。要用的话重新导入。");
    await click(byId(root, "ws-admin-cache-import-again"));
    expect(has(root, "ws-admin-cache-import-file")).toBe(true);
    const gone = await proxy(fakeDependencies({ state: withSummary() }));
    const empty = mount(CacheImportDialog, "CacheImportDialog.vue", { open: true, resume: true, store: gone.store }, kinds);
    await flush();
    expect([has(empty, "ws-admin-cache-import-gone"), has(empty, "ws-admin-cache-review-yes")]).toEqual([true, false]);
  });

  it("says why it was refused, with the one thing to do about it", async () => {
    const { root, api, cleaned, closed } = await importing();
    api.importArchive.mockReset();
    for (const [refusal, said, action] of [
      [{ code: "REVIEW_WAITING" }, "有一次导入在等你确认，先做完或者放弃它。缓存没有变。", "review"],
      [{ code: "BUSY" }, "正在导入另一个文件，做完以后重试。", "retry"],
      [{ code: "CACHE_LIMIT", details: { details: { most_entries: "218453", base_entries: "218000" } } }, "放不下：基础库和缓存加起来最多 218,453 个，基础库已经有 218,000 个。缓存没有变。", "clean"],
    ] as const) {
      api.importArchive.mockRejectedValueOnce(Object.assign(new Error("x"), refusal));
      await click(byId(root, "ws-admin-cache-import-yes"));
      expect([words(byId(root, "ws-admin-cache-import-problem")), has(root, `ws-admin-cache-import-act-${action}`)], refusal.code).toEqual([`${said}${{ review: "去确认…", retry: "重试", clean: "关掉，去清理" }[action]}`, true]);
    }
    await click(byId(root, "ws-admin-cache-import-act-clean"));
    expect([closed.mock.calls.length, cleaned.mock.calls.length]).toEqual([1, 1]);
  });

  it("exports the base library alone, or the rest", async () => {
    const { store } = await proxy(fakeDependencies({ state: withBase() }));
    const link = { href: "", download: "x", click: vi.fn() };
    vi.stubGlobal("document", { createElement: () => link });
    const root = mount(CacheExportDialog, "CacheExportDialog.vue", { open: true, store }, kinds);
    expect(words(byId(root, "ws-admin-cache-export-scope"))).toBe("导出哪些全部3.2 GB只要基础库1 GB只要基础库以外的2.2 GB");
    await pick(find(root, (node) => node.tag === "fieldset"), "base");
    expect(flat(root).filter((node) => node.tag === "label").map((node) => [node.props["data-kind"], node.props["data-on"]])).toEqual([["maven", false], ["go", true], ["pypi", false], ["npm", false]]);
    expect(words(root)).toContain("约 1 GB");
    await click(byId(root, "ws-admin-cache-export-yes"));
    expect([link.href, toasted.mock.calls[0]]).toEqual(["/api/web-services/dependencies/cache/export?kind=go&scope=base", ["已开始下载，约 1 GB", { tone: "success" }]]);
  });

  it("clears the base library only when it is asked to, says what that means, and what the button does", async () => {
    const { store, api } = await proxy(fakeDependencies({ state: withBase() }));
    const root = mount(CacheCleanDialog, "CacheCleanDialog.vue", { open: true, store }, kinds);
    expect([has(root, "ws-admin-cache-clean-base-warn"), words(byId(root, "ws-admin-cache-clean-yes"))]).toEqual([false, "清理"]);
    await pick(byId(root, "ws-admin-cache-clean-which"), 0);
    await pick(find(root, (node) => node.tag === "fieldset"), "base");
    expect([words(byId(root, "ws-admin-cache-clean-base-warn")), words(byId(root, "ws-admin-cache-clean-yes"))]).toEqual(["基础库里的清掉以后，只能再导入。", "清理基础库"]);
    await click(byId(root, "ws-admin-cache-clean-yes"));
    expect(api.clean).toHaveBeenCalledWith({ kinds: ["go"], scope: "base" });
  });
});

describe("local repositories", () => {
  const file = { name: "m2.tar.gz", size: 3 * 1024 * 1024 } as File;
  async function importing(state = withSummary(), review = localReview()) {
    const opened = await proxy(fakeDependencies({ state, review }));
    const root = mount(CacheImportDialog, "CacheImportDialog.vue", reactive({ open: true, store: opened.store, onClose: vi.fn() }));
    await flush();
    (byId(root, "ws-admin-cache-import-file").props.onChange as (event: unknown) => void)({ target: { files: [file], value: "x" } });
    await flush();
    return { root, ...opened };
  }
  async function reviewing(review = localReview()) {
    const opened = await proxy(fakeDependencies({ state: withSummary({ review: { ...review, files: undefined } }), review }));
    const root = mount(CacheImportDialog, "CacheImportDialog.vue", reactive({ open: true, resume: true, store: opened.store, onClose: vi.fn() }));
    await flush();
    return { root, ...opened };
  }

  it("says what can be imported, and how a local repository is packed", async () => {
    const { root } = await importing();
    expect(words(root)).toContain("选一个 tar 或 tar.gz 文件：另一台 Pogo 导出的依赖包、补齐包，或者打包好的本地仓库。上传以后先给你看里面有什么，这边什么都还没改。");
    expect(byId(root, "ws-admin-cache-import-file").props.accept).toBe(".tar,.tar.gz,.tgz,application/x-tar,application/gzip");
    expect(has(root, "ws-admin-cache-import-packing")).toBe(false);
    await click(byId(root, "ws-admin-cache-import-how"));
    expect(byId(root, "ws-admin-cache-import-how").props["aria-expanded"]).toBe(true);
    const packing = words(byId(root, "ws-admin-cache-import-packing"));
    for (const said of [
      "Maven 本地仓库tar -czf m2.tar.gz -C ~/.m2 repository",
      'Go 下载缓存tar -czf go.tar.gz -C "$(go env GOMODCACHE)" cache/download',
      "Python 包tar -czf py.tar.gz pkgs",
      "pkgs 是放 wheel 和源码包的目录，比如 pip download -d pkgs 下载到的。",
      "npm 的缓存不能直接导入：npm 的依赖用“补齐依赖”读 package-lock.json。",
    ]) expect(packing).toContain(said);
    // Each command can be copied, and the button says which.
    expect(flat(byId(root, "ws-admin-cache-import-packing")).filter((node) => node.props["aria-label"]).map((node) => node.props["aria-label"])).toEqual(["复制Maven 本地仓库的打包命令", "复制Go 下载缓存的打包命令", "复制Python 包的打包命令"]);
  });

  it("takes an export at once where the proxy cannot check first", async () => {
    const older = await importing(withBase());
    expect(words(byId(older.root, "ws-admin-cache-import-old"))).toBe("依赖代理是旧版本：只能导入另一台 Pogo 导出的依赖包，这边已有的一律留着；不能先核对，也不能并入基础库、导入本地仓库。");
    await click(byId(older.root, "ws-admin-cache-import-yes"));
    expect([older.api.importArchive.mock.calls[0]![1], has(older.root, "ws-admin-cache-import-how"), words(byId(older.root, "ws-admin-cache-import-result"))]).toEqual([
      expect.not.objectContaining({ summary: true }), false, "已导入，放进了缓存加了 3 个2 个已经有缓存多了 4 KB构建现在就能用这些；在“依赖缓存”里能看到缓存多了多少。",
    ]);
  });

  it("says why a file was refused, by what was in it, and what to do", async () => {
    const { root, api } = await importing();
    for (const [details, said, action] of [
      [{ why: "unknown" }, "没认出这个文件：它不是导出的依赖包，也不是 Maven 本地仓库、Go 下载缓存或放 Python 包的目录。缓存没有变。", "换一个文件…"],
      [{ why: "npm-cache" }, "这是 npm 的缓存，不能直接导入：npm 的依赖用“补齐依赖”读 package-lock.json。缓存没有变。", "去补齐依赖"],
      [{ why: "link", path: "repository/latest" }, "包里有链接或特殊文件（repository/latest），没有导入。", "换一个文件…"],
      [{ why: "path", path: "../etc/x" }, "包里有指到包外面的路径（../etc/x），没有导入。", "换一个文件…"],
      [{ why: "members", most: "1747624" }, "包里的文件和目录太多（超过 1,747,624 个），没有导入。", "换一个文件…"],
      [{}, "这个文件不完整或者坏了：可能没有下载完、没有拷完整。", "换一个文件…"],
    ] as const) {
      api.importArchive.mockRejectedValueOnce(Object.assign(new Error("x"), { code: "INVALID_ARCHIVE", details: { details } }));
      await click(byId(root, "ws-admin-cache-import-yes"));
      const problem = words(byId(root, "ws-admin-cache-import-problem"));
      expect([problem.includes(said), problem.endsWith(action)], JSON.stringify(details)).toEqual([true, true]);
    }
    // The file stays, to be sent again.
    expect(words(root)).toContain("m2.tar.gz3 MB换一个文件…");
  });

  it("says what was found in it, and what is left out and why", async () => {
    const { root } = await reviewing();
    expect(words(byId(root, "ws-admin-cache-review-file"))).toBe("本地仓库：Maven、PyPI1.2 GB");
    const found = words(byId(root, "ws-admin-cache-review-local"));
    for (const said of [
      "认出的内容",
      "Maven 本地仓库在包里的 home/me/.m2/repository3,412 个文件 · 1.2 GB",
      "Python 包在包里的 pkgs2 个文件 · 2 KB",
      "另生成 2 个版本列表，构建按它们找版本。",
      "跳过 221 个文件SNAPSHOT 版本12 个Maven、Go 自己的下载记录206 个认不出的文件比如 README.md3 个",
    ]) expect(found).toContain(said);
    // Only of those that a reason does not say enough of, one of them.
    expect(found).not.toContain("_remote.repositories");
    expect(words(byId(root, "ws-admin-cache-review-tiles"))).toBe("3,410新的4一样的1不一样的");
  });

  it("goes where it is chosen to, with the files as chosen, and says what it left out", async () => {
    const { root, api } = await reviewing(localReview({ default: "take" }));
    // What the import asked for is where choosing begins.
    expect(byId(root, "ws-admin-cache-review-all").props["data-value"]).toBe("take");
    (find(root, (node) => node.tag === "input" && node.props.value === "true").props.onChange as (event: unknown) => void)({ target: { checked: true } });
    await flush();
    api.commitReview.mockResolvedValueOnce({ added: 3410, present: 4, kept: 0, took: 1, merged: 2, base: 3416, bytes: 1288490188, local: localReview().local });
    await click(byId(root, "ws-admin-cache-review-yes"));
    expect(api.commitReview.mock.calls[0]![0]).toEqual({ id: "r9", default: "take", base: true });
    expect(words(byId(root, "ws-admin-cache-import-result"))).toBe("已导入，并入了基础库加了 3,410 个4 个已经有1 个不一样的，换成了导入的2 个版本列表合并了两边的版本基础库多了 1.2 GB没拿：SNAPSHOT 版本 12 个、认不出的 3 个构建现在就能用这些；在“依赖缓存”里能看到基础库多了多少。");
  });

  it("says on the card that a local repository waits", async () => {
    const { store } = await proxy(fakeDependencies({ state: withLocal({ review: { ...localReview(), files: undefined } }) }));
    const Stub = defineComponent({ props: ["open", "store", "resume"], setup: () => () => null });
    const Card = defineComponent({ props: ["title", "hint"], setup: (p, { slots }) => () => h("section", [h("p", { "data-testid": "hint" }, p.hint), slots.actions?.(), slots.default?.()]) });
    const root = mount(DependencyCacheCard, "DependencyCacheCard.vue", { store }, { AdminCard: Card, CacheExportDialog: Stub, CacheImportDialog: Stub, CacheCleanDialog: Stub });
    expect(words(byId(root, "hint"))).toContain("手里现成的 Maven、Go、Python 本地仓库也能直接导入。");
    expect(words(byId(root, "ws-admin-cache-waiting"))).toMatch(/^导入的本地仓库在等你确认：1 个文件这边也有、内容不一样.+去确认…$/);
  });
});

describe("filling in dependencies", () => {
  const withFill = (over: Parameters<typeof withBase>[0] = {}) => withBase({ features: ["base-library", "import-review", "fill"], ...over });
  async function filling(fake = fakeDependencies({ state: withFill() })) {
    const opened = await proxy(fake);
    const scope = effectScope();
    scopes.push(scope);
    const fill = markRaw(scope.run(() => useDependencyFill({ active: () => true, store: opened.store }))!);
    await flush();
    return { fill, ...opened };
  }
  const Stub = defineComponent({ props: ["open", "view", "store", "types"], emits: ["close", "download"], setup: (p, { emit }) => () => (p.open ? h("div", { "data-testid": "fill-dialog", "data-view": String(p.view) }, [h("button", { "data-testid": "fill-dialog-close", onClick: () => emit("close") })]) : null) });
  const card = (fill: unknown, types: unknown = view({ profiles: [{ profile: "python-web", version: "3.11", run: true, build: true, arch: "amd64" }] })) =>
    mount(DependencyFillCard, "DependencyFillCard.vue", { store: fill, types }, { AdminCard: defineComponent({ setup: (_p, { slots }) => () => h("section", slots.default?.()) }), DependencyFillDialog: Stub });

  it("says what builds here did not get, once each, as a table, and what was filled in since", async () => {
    const { fill } = await filling(fakeDependencies({
      state: withFill(),
      problems: [missed("maven", "org/x/a/1.0/a-1.0.jar", { count: 2 }), missed("npm", "@s%2fb/-/b-1.0.0.tgz"), missed("maven", "org/x/a/1.0/a-1.0.jar"), missed("go", "x/@v/v1.0.0.zip", { present: true }), missed("maven", "org/x/c/1.0/c-1.0.pom", { code: "stale" })],
    }));
    const root = card(fill);
    expect(words(byId(root, "ws-admin-fill-missing"))).toBe("构建最近没拿到 2 个：Maven 1 个、npm 1 个");
    const rows = flat(byId(root, "ws-admin-fill-missing-list")).filter((node) => node.props.role === "row").map((row) => words(row));
    expect(rows[0]).toBe("哪类缺的为什么构建要过");
    expect(rows.slice(1).map((row) => row.replace(/ · .+$/, ""))).toEqual(["Mavenorg/x/a/1.0/a-1.0.jar这一台没填这类仓库3 次", "npm@s/b/-/b-1.0.0.tgz这一台没填这类仓库1 次", "Go 模块x/@v/v1.0.0.zip已经补上1 次"]);
    // What was filled in is struck through, and still read as filled in.
    expect(flat(byId(root, "ws-admin-fill-missing-list")).filter((node) => node.tag === "s").map((node) => words(node))).toEqual(["x/@v/v1.0.0.zip"]);
    // The list says what machine this is; which step is this one's.
    expect(words(byId(root, "ws-admin-fill-here"))).toContain("清单里写着这一台是 x86-64、Python 3.11，那台补齐时会照着选。");
    expect(flat(byId(root, "ws-admin-fill-route")).filter((node) => node.props["aria-current"] === "step").map((node) => words(node))).toEqual(["2在能上网的 Pogo 上补齐"]);
    const link = { href: "", download: "x", click: vi.fn() };
    vi.stubGlobal("document", { createElement: () => link });
    await click(byId(root, "ws-admin-fill-missing-download"));
    expect([link.href, link.click.mock.calls.length]).toEqual(["/api/web-services/dependencies/problems/missing", 1]);
  });

  it("says on a machine without repositories that it cannot fill in for elsewhere", async () => {
    const empty = (["maven", "go", "pypi", "npm"] as const).map((kind) => repository(kind));
    const { fill } = await filling(fakeDependencies({ state: withFill({ repositories: empty }), problems: [missed("maven", "org/x/a/1.0/a-1.0.jar")] }));
    const root = card(fill);
    expect([words(byId(root, "ws-admin-fill-offline")), has(root, "ws-admin-fill-open")]).toEqual(["这一台没填任何仓库，补齐不了：要在能上网的那台 Pogo 上做。", false]);
    expect(flat(byId(root, "ws-admin-fill-route")).filter((node) => node.props["aria-current"] === "step").map((node) => words(node))).toEqual(["1下载缺失清单"]);
  });

  it("offers a fill, says how far one is, and where the last one came to", async () => {
    const fake = fakeDependencies({ state: withFill() });
    const { fill } = await filling(fake);
    const root = card(fill);
    expect([words(byId(root, "ws-admin-fill-for")).includes("把那台的缺失清单，或者代码里的 package-lock.json"), has(root, "ws-admin-fill-view"), has(root, "ws-admin-fill-package")]).toEqual([true, false, false]);
    await click(byId(root, "ws-admin-fill-open"));
    expect(find(root, (node) => node.props["data-testid"] === "fill-dialog").props["data-view"]).toBe("false");
    await click(byId(root, "fill-dialog-close"));
    fake.held.fill = fillOf({ state: "running", done: 6, found: 24, finished: undefined });
    await fill.loadFill();
    expect(words(byId(root, "ws-admin-fill-running"))).toBe("正在补齐：做完 6 个，已找到 24 个");
    expect([find(root, (node) => node.props.role === "progressbar").props["aria-valuenow"], has(root, "ws-admin-fill-open")]).toEqual([25, false]);
    fake.held.fill = fillOf({ target: { os: "linux", arch: "arm64", python: "3.11" }, export_name: "pogo-web-deps-fill-20261127-1101.tar" });
    await fill.loadFill();
    expect(words(byId(root, "ws-admin-fill-last"))).toMatch(/^上次补齐（.+）：拿到 23 个，50 MB；1 个没拿到$/);
    // What broke off and was asked for once more (lane 4's Fill.retried) is said between the two.
    fake.held.fill = { ...fake.held.fill, retried: 2 };
    await fill.loadFill();
    expect(words(byId(root, "ws-admin-fill-last"))).toMatch(/^上次补齐（.+）：拿到 23 个，50 MB；2 个第一次没取成，又取了一次；1 个没拿到$/);
    expect(words(byId(root, "ws-admin-fill-package-line"))).toBe("给 ARM64、Python 3.11 · pogo-web-deps-fill-20261127-1101.tar");
    const link = { href: "", download: "x", click: vi.fn() };
    vi.stubGlobal("document", { createElement: () => link });
    await click(byId(root, "ws-admin-fill-package"));
    expect(link.href).toBe("/api/web-services/dependencies/fill/export");
    await click(byId(root, "ws-admin-fill-view"));
    expect(find(root, (node) => node.props["data-testid"] === "fill-dialog").props["data-view"]).toBe("true");
  });

  it("is not offered where the proxy cannot fill", async () => {
    const { fill } = await filling(fakeDependencies({ state: withBase() }));
    const root = card(fill);
    expect([words(byId(root, "ws-admin-fill-old")), has(root, "ws-admin-fill-open")]).toEqual(["依赖代理是旧版本，还不能补齐。升级依赖代理以后，“补齐…”会出现在这里。", false]);
  });

  async function dialog(fake = fakeDependencies({ state: withFill() }), props: { view?: boolean } = {}) {
    const opened = await filling(fake);
    const closed = vi.fn();
    const downloaded = vi.fn();
    const root = mount(DependencyFillDialog, "DependencyFillDialog.vue", reactive({ open: true, view: !!props.view, store: opened.fill, types: view({ profiles: [{ profile: "python-web", version: "3.11.9", run: true, build: true }] }), onClose: closed, onDownload: downloaded }));
    await flush();
    const choose = async (...files: File[]) => {
      (byId(root, "ws-admin-fill-file").props.onChange as (event: unknown) => void)({ target: { files, value: "x" } });
      await vi.waitFor(() => expect(opened.api.planFill.mock.calls.length).toBeGreaterThan(0), { timeout: 2000 });
      await vi.waitFor(() => expect(words(byId(root, "ws-admin-fill-files"))).not.toContain("正在看…"), { timeout: 2000 });
    };
    return { root, closed, downloaded, choose, ...opened };
  }
  const named = (name: string, content = "x") => new File([content], name);
  const steps = (root: HostNode) => byId(root, "ws-admin-steps").props["aria-label"];

  it("says back what each file is, and what of it is skipped, by reasons", async () => {
    const { root, choose, api } = await dialog();
    expect([steps(root), byId(root, "ws-admin-fill-start").props.disabled]).toEqual(["第 1 步，共 4 步：交文件", true]);
    await choose(named("pom.xml"), named("requirements.txt"), named("README.md"));
    expect(steps(root)).toBe("第 2 步，共 4 步：认出了什么");
    const files = words(byId(root, "ws-admin-fill-files"));
    expect(files).toContain("pom.xmlMaven 工程 org.acme:app:1 · 顺着父 pom、依赖和插件找下去");
    expect(files).toContain("requirements.txtPython 依赖 · 要拿 2 个跳过 1 个：没有写死版本 1 个");
    expect(files).toContain("README.md认不出这个文件，不会用它");
    expect(flat(root).filter((node) => node.props["data-form"]).map((node) => node.props["data-form"])).toEqual(["pom", "requirements", "unknown"]);
    await click(labelled(root, "跳过 1 个：没有写死版本 1 个"));
    expect(words(byId(root, "ws-admin-fill-files"))).toContain("没有写死版本1 个requests>=2列出全部 1 个");
    // Python is asked for where there is Python, as the runner has it.
    expect(byId(root, "ws-admin-fill-python").props.value).toBe("3.11");
    expect(words(root)).toContain("一共要拿 2 个");
    await click(labelled(root, "去掉 requirements.txt"));
    await vi.waitFor(() => expect(has(root, "ws-admin-fill-python")).toBe(false), { timeout: 2000 });
    expect(api.planFill.mock.calls[api.planFill.mock.calls.length - 1]![0].map((file: { name: string }) => file.name)).toEqual(["pom.xml", "README.md"]);
    expect(byId(root, "ws-admin-fill-start").props.disabled).toBe(false);
  });

  it("chooses the target as a list of misses says, until it is changed", async () => {
    const fake = fakeDependencies({ state: withFill() });
    fake.api.planFill.mockImplementation(async (files) => ({ sources: files.map((file) => ({ name: file.name, form: "missing", things: 3, target: { os: "linux", arch: "arm64", python: "3.12" } })), things: [{ kind: "pypi", count: 3 }] }));
    const { root, choose } = await dialog(fake);
    await choose(named("pogo-web-deps-missing.tsv"));
    expect(words(byId(root, "ws-admin-fill-files"))).toContain("缺失清单 · 要拿 3 个 · 那台是 ARM64、Python 3.12");
    await vi.waitFor(() => expect(byId(root, "ws-admin-fill-arch").props["data-value"]).toBe("arm64"), { timeout: 2000 });
    expect([byId(root, "ws-admin-fill-python").props.value, words(byId(root, "ws-admin-fill-target-hint"))]).toEqual(["3.12", "已按缺失清单选好：那台是 ARM64、Python 3.12。npm 和 Python 有些包分平台。"]);
    await pick(byId(root, "ws-admin-fill-arch"), "amd64");
    expect(words(byId(root, "ws-admin-fill-target-hint"))).toBe("npm 和 Python 有些包分平台；内网的服务器一般是 x86-64。");
  });

  it("takes pnpm's lock file, and says what of it cannot be got and why", async () => {
    const { root, choose } = await dialog();
    expect(words(root)).toContain("缺失清单、package-lock.json、pnpm-lock.yaml、go.sum、写死版本的 requirements.txt、pom.xml 都可以，能一起放。");
    await choose(named("pnpm-lock.yaml"));
    expect(words(byId(root, "ws-admin-fill-files"))).toContain("pnpm-lock.yamlpnpm 锁文件 · 要拿 28 个跳过 21 个：不是从仓库装的 1 个、锁文件写死了下载地址，构建时不经过依赖代理 1 个、给别的平台用的 1 个");
    expect(flat(root).filter((node) => node.props["data-form"]).map((node) => node.props["data-form"])).toEqual(["pnpm-lock"]);
    await click(find(byId(root, "ws-admin-fill-files"), (node) => node.tag === "button" && words(node).startsWith("跳过 21 个")));
    await click(labelled(root, "列出全部 21 个"));
    const files = words(byId(root, "ws-admin-fill-files"));
    expect(files).toContain("git-dep@1.2.0不是从仓库装的");
    expect(files).toContain("debug@4.3.4锁文件写死了下载地址，构建时不经过依赖代理");
    expect(files).toContain("fsevents@2.3.3给别的平台用的");
    expect(files).toContain("还有 18 个");
    expect(byId(root, "ws-admin-fill-start").props.disabled).toBe(false);
  });

  it("gets what pnpm 8's lock file names, and says how to make it one the build reads", async () => {
    const { root, choose } = await dialog();
    await choose(named("pnpm8-lock.yaml"), named("pnpm-lock.yaml"));
    const rows = flat(root).filter((node) => node.props["data-form"]);
    expect(rows.map((node) => node.props["data-form"])).toEqual(["pnpm-lock-6", "pnpm-lock"]);
    expect(words(rows[0]!)).toBe("pnpm8-lock.yamlpnpm 8 的锁文件 · 要拿 30 个构建用的 pnpm 10 不认这一版。在代码目录里用 pnpm 9 转一下再构建（版本不变，这里拿的照样能用）：npx pnpm@9 install --lockfile-only");
    // Only the old one says so, and only it is marked to be looked at.
    expect(flat(root).filter((node) => node.props["data-testid"] === "ws-admin-fill-convert")).toHaveLength(1);
    expect(flat(root).filter((node) => typeof node.props.class === "string" && node.props.class.includes("file__mark")).map((node) => node.props.class)).toEqual(["file__mark is-warn", "file__mark is-ok"]);
    expect(byId(root, "ws-admin-fill-start").props.disabled).toBe(false);
  });

  it("begins, says how far it is, can be stopped, and says what came of it", async () => {
    const { root, choose, api, held, fill, downloaded, closed } = await dialog();
    await choose(named("go.sum"), named("requirements.txt"));
    await pick(byId(root, "ws-admin-fill-arch"), "arm64");
    await vi.waitFor(() => expect(api.planFill.mock.calls[api.planFill.mock.calls.length - 1]![1]).toEqual({ os: "linux", arch: "arm64", python: "3.11" }), { timeout: 2000 });
    await vi.waitFor(() => expect(byId(root, "ws-admin-fill-start").props.disabled).toBe(false), { timeout: 2000 });
    await click(byId(root, "ws-admin-fill-start"));
    expect(api.startFill.mock.calls[0]![1]).toEqual({ os: "linux", arch: "arm64", python: "3.11" });
    expect([steps(root), words(byId(root, "ws-admin-fill-progress"))]).toEqual(["第 3 步，共 4 步：正在补齐", "做完 0 / 9 个"]);
    held.fill = { ...held.fill!, done: 5, fetched: 4, present: 1, bytes: 2048, entries: 5, current: ["maven/org/x/a/1.0/a-1.0.jar"] };
    await fill.loadFill();
    expect(words(root)).toContain("4拿到1本来就有0没拿到2 KB已拿到的大小正在拿Mavenorg/x/a/1.0/a-1.0.jar关掉这个框也会接着补齐，进度在卡片上。");
    await click(byId(root, "ws-admin-fill-stop"));
    expect(steps(root)).toBe("第 4 步，共 4 步：结果");
    expect(words(byId(root, "ws-admin-fill-result"))).toBe("已停止拿到 4 个，共 2 KB1 个本来就有补齐包补齐包 · 2 KB · 给 ARM64、Python 3.11已经拿到的可以先打包带走；再补齐时，拿过的不会再拿。");
    await click(byId(root, "ws-admin-fill-download"));
    expect(downloaded).toHaveBeenCalledOnce();
    await click(byId(root, "ws-admin-fill-again"));
    expect(words(byId(root, "ws-admin-fill-files"))).toContain("go.sum");
    await click(labelled(root, "取消"));
    expect(closed).toHaveBeenCalledOnce();
  });

  it("shows the last fill, with why things were not got and what to do about it", async () => {
    const { root } = await dialog(fakeDependencies({ state: withFill(), fill: fillOf({ kinds: [{ kind: "maven", count: 20 }, { kind: "npm", count: 3 }], export_name: "pogo-web-deps-fill-20261127-1101.tar", retried: 2 }) }), { view: true });
    expect(words(byId(root, "ws-admin-fill-result"))).toMatch(/^补齐完了拿到 20 个，共 50 MB3 个本来就有2 个第一次没取成（中途断了、超时或连不上），结束前又取了一次1 个没拿到：算不出用哪个版本 1 个看看是哪些pogo-web-deps-fill-20261127-1101\.tar补齐包 · 50 MB · 给 x86-64 · Maven 20、npm 3下一步：/);
    await click(byId(root, "ws-admin-fill-failures-show"));
    expect(words(byId(root, "ws-admin-fill-failures"))).toBe("算不出用哪个版本 · 1 个版本范围、快照、靠外部属性的版本：在工程里写死版本Mavenorg.acme:z:${from.outside}");
    expect(words(root)).toContain("下一步：把补齐包带到没网的那台，在“依赖缓存”里点“导入…”，核对时选“并入基础库”。");
  });

  it("says why it did not begin, and what cannot be got here", async () => {
    const fake = fakeDependencies({ state: withFill() });
    fake.api.planFill.mockImplementation(async (files) => ({ sources: files.map((file) => ({ name: file.name, form: "go-sum", kind: "go", things: 3 })), things: [{ kind: "go", count: 3 }], unreachable: ["go"] }));
    const { root, choose, api } = await dialog(fake);
    await choose(named("go.sum"));
    expect(words(byId(root, "ws-admin-fill-unreachable"))).toBe("这一台没填 Go 模块 的仓库地址，这几类拿不到。先在“依赖仓库”里填好。");
    api.startFill.mockRejectedValueOnce(Object.assign(new Error("x"), { code: "BUSY" }));
    await click(byId(root, "ws-admin-fill-start"));
    expect(words(root)).toContain("没开始：正在补齐另一批，做完以后再来。");
    (byId(root, "ws-admin-fill-file").props.onChange as (event: unknown) => void)({ target: { files: [new File([new Uint8Array(33 * 1024 * 1024)], "huge.json")], value: "x" } });
    await flush();
    expect(words(root)).toContain("文件太大：加起来最多 32 MB。");
  });
});

describe("maintenance", () => {
  async function care(network = fakeNetwork({ services: [networkService("报表导出", { unit: "wu_1", account: "zhou" }), networkService("工作台")] })) {
    const scope = effectScope();
    scopes.push(scope);
    const store = markRaw(scope.run(() => useNetworkServices({ active: () => true, api: network.api }))!);
    await flush();
    const root = mount(MaintenanceCard, "MaintenanceCard.vue", { store }, { StopNetworkDialog: clientComponent(StopNetworkDialog, "./web-services-admin/StopNetworkDialog.vue") });
    return { root, store, network };
  }

  it("reads the list again when it is opened, and says whose the services are", async () => {
    const { root, network } = await care();
    network.held.services.push(networkService("第三个"));
    await click(byId(root, "ws-admin-maintenance-open"));
    expect([network.api.network.mock.calls.length, words(root).includes("现在有 3 个在用新网络 报表导出 · zhou、工作台、第三个"), words(byId(root, "ws-admin-network-stop"))]).toEqual([2, true, "停掉这 3 个…"]);
    await click(byId(root, "ws-admin-maintenance-open"));
    expect([network.api.network.mock.calls.length, has(root, "ws-admin-network-stop")]).toEqual([2, false]);
  });

  it("is one sentence where there is none", async () => {
    const { root } = await care(fakeNetwork());
    await click(byId(root, "ws-admin-maintenance-open"));
    expect([words(byId(root, "ws-admin-network-none")), has(root, "ws-admin-network-stop"), words(root).includes("退回旧的网关")]).toEqual(["没有用新网络的服务。", false, false]);
  });

  it("says why the list could not be read, and reads it again", async () => {
    const network = fakeNetwork();
    network.api.network.mockRejectedValueOnce(Object.assign(new Error("no answer"), { status: 500 })).mockRejectedValueOnce(Object.assign(new Error("no answer"), { status: 500 }));
    const { root } = await care(network);
    await click(byId(root, "ws-admin-maintenance-open"));
    expect(words(root)).toContain("没读到哪些服务在用新网络：no answer");
    await click(labelled(root, "重试"));
    expect(words(root)).toContain("没有用新网络的服务。");
  });

  it("lists them before anything is stopped, and stops nothing when that is dismissed", async () => {
    const { root, network } = await care();
    await click(byId(root, "ws-admin-maintenance-open"));
    await click(byId(root, "ws-admin-network-stop"));
    expect(words(find(root, (node) => node.tag === "dialog"))).toBe("停掉这 2 个服务？停掉以后打不开，数据和版本都留着。报表导出常驻 · zhou工作台只在会话里取消停掉");
    await click(labelled(root, "取消"));
    expect([network.api.stopNetwork.mock.calls.length, flat(root).some((node) => node.tag === "dialog")]).toEqual([0, false]);
    await click(byId(root, "ws-admin-network-stop"));
    (find(root, (node) => node.tag === "dialog").props.onDismiss as () => void)();
    await flush();
    expect([network.api.stopNetwork.mock.calls.length, flat(root).some((node) => node.tag === "dialog")]).toEqual([0, false]);
  });

  it("stops them, and says what did not stop and why", async () => {
    const { root, network } = await care();
    network.held.outcome = { stopped: 1, failed: [{ service_id: "ws_工作台", name: "工作台", owner: "k", account: "lin", code: "STOP_UNCONFIRMED", message: "not confirmed" }] };
    await click(byId(root, "ws-admin-maintenance-open"));
    await click(byId(root, "ws-admin-network-stop"));
    await click(byId(root, "ws-admin-network-yes"));
    expect(words(byId(root, "ws-admin-network-outcome"))).toBe("停掉了 1 个；1 个没停掉工作台lin还没确认停下来");
    expect(words(byId(root, "ws-admin-network-stop"))).toBe("停掉这 1 个…");
    network.held.outcome = { stopped: 0, failed: [{ service_id: "ws_工作台", name: "工作台", owner: "k", code: "SOMETHING_NEWER", message: "its own words" }] };
    await click(byId(root, "ws-admin-network-stop"));
    await click(byId(root, "ws-admin-network-yes"));
    expect(words(byId(root, "ws-admin-network-outcome"))).toBe("1 个没停掉工作台its own words");
    network.held.outcome = undefined;
    await click(byId(root, "ws-admin-network-stop"));
    await click(byId(root, "ws-admin-network-yes"));
    expect([words(byId(root, "ws-admin-network-outcome")), has(root, "ws-admin-network-stop"), has(root, "ws-admin-network-none")]).toEqual(["停掉了 1 个", false, false]);
  });

  it("says that there was none left to stop", async () => {
    const { root, network } = await care();
    network.held.outcome = { stopped: 0, failed: [] };
    await click(byId(root, "ws-admin-maintenance-open"));
    await click(byId(root, "ws-admin-network-stop"));
    await click(byId(root, "ws-admin-network-yes"));
    expect([words(byId(root, "ws-admin-network-outcome")), has(root, "ws-admin-network-stop")]).toEqual(["没有用新网络的服务。", false]);
  });

  it("says that it could not be done at all", async () => {
    const { root, network } = await care();
    network.api.stopNetwork.mockRejectedValueOnce(Object.assign(new Error("no space left"), { status: 500, code: "" }));
    await click(byId(root, "ws-admin-maintenance-open"));
    await click(byId(root, "ws-admin-network-stop"));
    await click(byId(root, "ws-admin-network-yes"));
    expect(words(root)).toContain("没停成：no space left");
  });

  it("cannot be pressed twice while it stops", async () => {
    const { root, network } = await care();
    network.api.stopNetwork.mockImplementationOnce(() => new Promise(() => {}));
    await click(byId(root, "ws-admin-maintenance-open"));
    await click(byId(root, "ws-admin-network-stop"));
    await press(byId(root, "ws-admin-network-yes"));
    expect([byId(root, "ws-admin-network-stop").props["data-loading"], words(byId(root, "ws-admin-network-stop")), flat(root).some((node) => node.tag === "dialog")]).toEqual([true, "正在停…", false]);
  });
});
