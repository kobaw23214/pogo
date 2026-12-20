import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from "vitest";
import { createSSRApp, defineComponent, effectScope, h, markRaw, type App, type Component, type EffectScope } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import type { EgressAdminService, EgressAdminState, EgressApproval, EgressLog, EgressSaved, EgressSwitched } from "@/api/webEgress";
import type { WebServicesAdminApi } from "@/api/webServicesAdmin";
import { tidy } from "@/components/base/testing";
import EgressDialog from "@/components/web-services/EgressDialog.vue";
import EgressLogView from "@/components/web-services/EgressLog.vue";
import { button, clientComponent, click, find, flat, flush, mountComponent, type HostNode } from "../websiteComponentTestHarness";
import AdminCard from "./AdminCard.vue";
import EgressCard from "./EgressCard.vue";
import EgressSwitchDialog from "./EgressSwitchDialog.vue";
import WebServicesAdminPage from "./WebServicesAdminPage.vue";
import { fakeApi, fakeDependencies, fakeNetwork } from "./testing";
import { useEgressAdmin, type EgressAdminStore } from "./useEgressAdmin";
import { useWebServicesPage } from "./useWebServicesPage";

// Settings › Web services › 连到外面 (docs/design/web-services-egress.md §4, §5): the main switch and the services
// that ask to reach outside or may. The server here answers as GET/PUT /api/web-services/egress are to.
const host = vi.hoisted(() => ({ serviceLog: vi.fn(), unitLog: vi.fn(), setService: vi.fn(), toast: vi.fn() }));
vi.mock("@/api/webEgress", async original => ({ ...await original<typeof import("@/api/webEgress")>(), webEgressApi: { serviceLog: host.serviceLog, unitLog: host.unitLog, setService: host.setService } }));
vi.mock("@/components/base/toast", () => ({ toast: host.toast, dismissToast: vi.fn() }));

const apps: App[] = [];
let scopes: EffectScope[] = [];
beforeEach(async () => { await setLocale("zh-CN"); for (const fn of Object.values(host)) fn.mockReset(); });
afterEach(() => { apps.splice(0).forEach(app => app.unmount()); scopes.splice(0).forEach(scope => scope.stop()); });

const approval = (mode: EgressApproval["mode"], entries: string[], host_ports?: number[]): EgressApproval => ({ mode, entries, ...(host_ports ? { host_ports } : {}), by: "admin", at: "2026-11-23T02:00:00Z" });
const service = (name: string, over: Partial<EgressAdminService> = {}): EgressAdminService => ({
  service_id: `ws_${name}`, unit: `unit-${name}`, name, owner: `o_${name}`, account: "alice", state: "ready", requested: [], unreadable: [], pending: [], approved: null, running: null, restart_required: false, ...over,
});
const stateOf = (over: Partial<EgressAdminState> = {}): EgressAdminState => ({ available: true, gateway: "ok", enabled: false, services: [], ...over });
/** The server, as far as the card asks it: what it holds, and what turning the switch comes to. */
function fakeEgress(held: { state: EgressAdminState; switched?: Partial<EgressSwitched> }) {
  const api = {
    admin: vi.fn(async (_signal?: AbortSignal) => ({ ...held.state, services: held.state.services.map(row => ({ ...row })) })),
    setEnabled: vi.fn(async (enabled: boolean): Promise<EgressSwitched> => {
      held.state = { ...held.state, enabled };
      return { enabled, restarted: 0, failed: [], ...held.switched };
    }),
  };
  return { api, held };
}
const refusal = (status: number, message: string, code = "") => Object.assign(new Error(message), { status, code });
async function storeOf(fake = fakeEgress({ state: stateOf() })) {
  const scope = effectScope();
  scopes.push(scope);
  const store = markRaw(scope.run(() => useEgressAdmin({ active: () => true, api: fake.api }))!);
  await flush();
  return { store, ...fake };
}

const Nothing = defineComponent({ render: () => null });
const Button = defineComponent({ props: ["disabled", "loading", "size", "variant", "danger"], setup: (p, { attrs, slots }) => () => h("button", { ...attrs, disabled: p.disabled, "data-danger": p.danger, "data-variant": p.variant }, slots.default?.()) });
const Dialog = defineComponent({
  props: ["modelValue", "title"], emits: ["update:modelValue", "opened"],
  setup: (p, { attrs, emit, slots }) => () => (p.modelValue ? h("dialog", { ...attrs, onDismiss: () => emit("update:modelValue", false), onOpened: () => emit("opened") }, [h("h2", p.title), slots.default?.(), h("footer", slots.footer?.())]) : null),
});
const Switch = defineComponent({
  props: ["modelValue", "disabled", "loading"], emits: ["update:modelValue"],
  setup: (p, { attrs, emit }) => () => h("button", { ...attrs, role: "switch", "aria-checked": String(!!p.modelValue), disabled: p.disabled, onClick: () => emit("update:modelValue", !p.modelValue) }),
});
function mountCard(store: EgressAdminStore): HostNode {
  const { app, root } = mountComponent(EgressCard, "./web-services-admin/EgressCard.vue", { store }, configured => {
    configured.use(i18n);
    for (const [name, stub] of Object.entries({ PgButton: Button, "el-dialog": Dialog, "el-switch": Switch, Warning: Nothing })) configured.component(name, stub);
    configured.component("AdminCard", clientComponent(AdminCard, "./web-services-admin/AdminCard.vue"));
    configured.component("EgressSwitchDialog", clientComponent(EgressSwitchDialog, "./web-services-admin/EgressSwitchDialog.vue"));
    configured.component("EgressDialog", clientComponent(EgressDialog, "./web-services/EgressDialog.vue"));
    configured.component("EgressLog", clientComponent(EgressLogView, "./web-services/EgressLog.vue"));
  });
  apps.push(app);
  return root;
}
const shown = (node: HostNode): string => node.tag === "comment" ? "" : node.text + node.children.map(shown).join("");
const words = (node: HostNode) => shown(node).replace(/\s+/g, " ").trim();
const byId = (root: HostNode, id: string) => find(root, node => node.props["data-testid"] === id);
const has = (root: HostNode, id: string) => flat(root).some(node => node.props["data-testid"] === id);
const all = (root: HostNode, id: string) => flat(root).filter(node => node.props["data-testid"] === id);
const classed = (root: HostNode, name: string) => find(root, node => String(node.props.class ?? "").split(/\s+/).includes(name));
const part = (row: HostNode, name: string) => words(classed(row, name));

describe("what the card holds", () => {
  it("is nothing on a server from before, and why it could not be read on one that failed, with a way to read it again", async () => {
    const old = fakeEgress({ state: stateOf() });
    old.api.admin.mockRejectedValue(refusal(404, "not found"));
    const { store } = await storeOf(old);
    expect([store.known.value, store.off.value]).toEqual([true, true]);

    const broken = fakeEgress({ state: stateOf() });
    broken.api.admin.mockRejectedValueOnce(refusal(500, "boom"));
    const { store: failed } = await storeOf(broken);
    expect([failed.known.value, failed.off.value]).toEqual([true, false]);
    const root = mountCard(failed);
    expect(words(find(root, node => node.props.role === "alert"))).toBe("没读到连到外面的设置：boom");
    await click(button(root, "重试"));
    expect(has(root, "ws-admin-reach-switch")).toBe(true);
  });

  it("says only that this platform cannot yet where it lacks the gateway or a runner that knows it", async () => {
    const asking = service("Orders", { requested: ["api.example.com:443"], pending: ["api.example.com:443"] });
    for (const state of [stateOf({ available: false, gateway: "unconfigured", services: [asking] }), stateOf({ available: false, gateway: "ok" })]) {
      const root = mountCard((await storeOf(fakeEgress({ state }))).store);
      expect(words(byId(root, "ws-admin-reach-unconfigured"))).toBe("这个平台还不能连到外面：要换新的 runner、加上对外网关，步骤在安装说明里。");
      for (const id of ["ws-admin-reach-switch", "ws-admin-reach-row", "ws-admin-reach-none"]) expect(has(root, id), id).toBe(false);
    }
  });

  it("says when the gateway does not run, and where to look, beside all the rest", async () => {
    const root = mountCard((await storeOf(fakeEgress({ state: stateOf({ gateway: "down", enabled: true }) }))).store);
    expect(words(byId(root, "ws-admin-reach-down"))).toBe("对外网关没在跑：批准过的服务现在也连不到外部地址。装机的人可以在服务器上看它的日志：docker logs --tail 100 pogo-web-egress");
    expect(byId(root, "ws-admin-reach-switch").props["aria-checked"]).toBe("true");
    expect(words(byId(root, "ws-admin-reach-none"))).toBe("还没有服务申请连到外面。");
  });
});

describe("the main switch", () => {
  const services = () => [
    service("Orders", { approved: approval("list", ["api.example.com:443"]) }),
    service("Reports", { account: "bob", state: "degraded", approved: approval("open", []) }),
    service("Stopped", { state: "stopped", approved: approval("list", ["x.example.com"]) }),
    service("Asking", { requested: ["y.example.com"], pending: ["y.example.com"] }),
  ];

  it("is off until it is turned on, and is labelled and explained", async () => {
    const root = mountCard((await storeOf(fakeEgress({ state: stateOf({ services: services() }) }))).store);
    const toggle = byId(root, "ws-admin-reach-switch");
    expect(toggle.props["aria-checked"]).toBe("false");
    expect(words(find(root, node => node.tag === "label" && node.props.for === toggle.props.id))).toBe("允许 Web 服务连外部地址");
    const note = find(root, node => node.props.id === toggle.props["aria-describedby"]);
    expect(words(note)).toBe("关着：谁的批准都不生效，所有服务都连不到外部地址。");
  });

  it("asks first, naming the services that running and approved are restarted, with focus on 取消", async () => {
    const fake = fakeEgress({ state: stateOf({ services: services() }) });
    const root = mountCard((await storeOf(fake)).store);
    await click(byId(root, "ws-admin-reach-switch"));
    const confirm = byId(root, "ws-admin-reach-confirm");
    expect(words(find(confirm, node => node.tag === "h2"))).toBe("打开总开关？");
    expect(words(confirm)).toContain("打开以后，批准过的服务要重启一次才能连外部地址。确认后会重启这 2 个服务：");
    const listed = byId(root, "ws-admin-reach-confirm-list");
    expect([listed.props.tabindex, listed.props["aria-label"]]).toEqual(["0", "会重启的服务"]);
    expect(flat(listed).filter(node => node.tag === "li").map(row => [part(row, "name"), part(row, "about")])).toEqual([["Orders", "alice"], ["Reports", "bob"]]);
    const cancel = Object.assign(button(confirm, "取消"), { focus: vi.fn() }) as HostNode & { focus: Mock };
    (confirm.props.onOpened as () => void)();
    expect(cancel.focus).toHaveBeenCalled();
    await click(cancel);
    expect([has(root, "ws-admin-reach-confirm"), fake.api.setEnabled.mock.calls.length, byId(root, "ws-admin-reach-switch").props["aria-checked"]]).toEqual([false, 0, "false"]);
  });

  it("is turned once confirmed, and says how many were restarted and which were not", async () => {
    const fake = fakeEgress({ state: stateOf({ services: services() }), switched: { restarted: 1, failed: [{ service_id: "ws_Reports", name: "Reports", account: "bob", code: "SETTINGS_RESTART_FAILED", message: "in English" }] } });
    const root = mountCard((await storeOf(fake)).store);
    await click(byId(root, "ws-admin-reach-switch"));
    expect(byId(root, "ws-admin-reach-confirm-yes").props["data-variant"]).toBe("solid");
    await click(byId(root, "ws-admin-reach-confirm-yes"));
    expect(fake.api.setEnabled).toHaveBeenCalledWith(true);
    expect(fake.api.admin).toHaveBeenCalledTimes(2);
    expect(byId(root, "ws-admin-reach-switch").props["aria-checked"]).toBe("true");
    const outcome = byId(root, "ws-admin-reach-outcome");
    expect(outcome.props.role).toBe("status");
    expect(words(classed(outcome, "reach__line"))).toBe("总开关已打开；重启了 1 个服务；1 个没重启成");
    expect(flat(classed(outcome, "reach__left")).filter(node => node.tag === "li").map(row => [part(row, "reach__who"), part(row, "reach__account"), part(row, "reach__why")])).toEqual([["Reports", "bob", "没重启成，看它的状态和日志"]]);

    // And off again, the same way.
    fake.held.switched = { restarted: 2, failed: [] };
    await click(byId(root, "ws-admin-reach-switch"));
    const confirm = byId(root, "ws-admin-reach-confirm");
    expect(words(find(confirm, node => node.tag === "h2"))).toBe("关掉总开关？");
    expect(byId(root, "ws-admin-reach-confirm-yes").props["data-danger"]).toBe(true);
    await click(byId(root, "ws-admin-reach-confirm-yes"));
    expect(fake.api.setEnabled).toHaveBeenLastCalledWith(false);
    expect(words(classed(byId(root, "ws-admin-reach-outcome"), "reach__line"))).toBe("总开关已关掉；重启了 2 个服务");
  });

  it("says why it was not turned, and nothing restarts where nothing would", async () => {
    const fake = fakeEgress({ state: stateOf() });
    fake.api.setEnabled.mockRejectedValueOnce(refusal(409, "the platform cannot", "FEATURE_UNAVAILABLE"));
    const root = mountCard((await storeOf(fake)).store);
    await click(byId(root, "ws-admin-reach-switch"));
    expect(words(byId(root, "ws-admin-reach-confirm"))).toContain("打开以后，批准过的服务下次启动时就能连外部地址。现在没有要重启的服务。");
    expect(has(root, "ws-admin-reach-confirm-list")).toBe(false);
    await click(byId(root, "ws-admin-reach-confirm-yes"));
    expect(words(find(root, node => node.props.role === "alert"))).toBe("总开关没改成：the platform cannot");
    expect(byId(root, "ws-admin-reach-switch").props["aria-checked"]).toBe("false");
  });
});

describe("the services", () => {
  it("are those that wait for an approval, then those that have one, a group each, each in one of them", async () => {
    const root = mountCard((await storeOf(fakeEgress({ state: stateOf({ enabled: true, services: [
      service("Orders", { approved: approval("list", ["a.example.com", "b.example.com"]), requested: ["a.example.com", "c.example.com"], pending: ["c.example.com"], restart_required: true }),
      service("Reports", { account: "bob", approved: approval("open", ["10.0.0.0/8"]) }),
      service("Asking", { account: "carol", requested: ["y.example.com", "https://z"], unreadable: ["https://z"], pending: ["y.example.com", "https://z"] }),
      service("Broken", { account: "dan", requested: ["https://z"], unreadable: ["https://z"], pending: ["https://z"] }),
      service("Open", { account: "erin", approved: approval("open", []) }),
    ] }) }))).store);
    const group = (id: string) => byId(root, `ws-admin-reach-${id}`);
    expect(words(find(group("pending"), node => node.tag === "h4"))).toBe("等批准3");
    expect(words(find(group("approved"), node => node.tag === "h4"))).toBe("已批准2");
    const rows = (id: string) => all(group(id), "ws-admin-reach-row").map(row => [part(row, "reach__title"), part(row, "reach__about")]);
    expect(rows("pending")).toEqual([
      ["Orders · alice", "只能连 2 个地址 · 1 条等批准 · 重启后生效"],
      ["Asking · carol", "不能连外部 · 1 条等批准 · 1 条写法不对"],
      ["Broken · dan", "不能连外部 · 1 条写法不对"],
    ]);
    // Open reaches local networks too: one from before that carries a list says no more than one without.
    expect(rows("approved")).toEqual([["Reports · bob", "能连外网和局域网"], ["Open · erin", "能连外网和局域网"]]);
    // What waits is said in amber, what cannot be read in red.
    const about = classed(all(group("pending"), "ws-admin-reach-row")[1]!, "reach__about");
    expect(about.children.filter(node => node.tag === "span").map(node => [words(node), node.props.class])).toEqual([["不能连外部", ""], ["1 条等批准", "is-warn"], ["1 条写法不对", "is-bad"]]);
    expect(group("pending").props["aria-labelledby"]).toBe(find(group("pending"), node => node.tag === "h4").props.id);
  });

  it("opens the dialog of one from its row, filled in with what it asks for, and reads them all again once it is saved", async () => {
    const asking = service("Asking", { account: "carol", requested: ["y.example.com:443", "https://z"], unreadable: ["https://z"], pending: ["y.example.com:443", "https://z"] });
    const fake = fakeEgress({ state: stateOf({ enabled: true, services: [asking] }) });
    const root = mountCard((await storeOf(fake)).store);
    const handle = byId(root, "ws-admin-reach-handle");
    expect([words(handle), handle.props["aria-label"]]).toEqual(["处理…", "处理：Asking"]);
    await click(handle);
    const dialog = byId(root, "web-service-reach-dialog");
    expect(words(find(dialog, node => node.tag === "h2"))).toBe("连到外面：Asking");
    expect(byId(root, "web-service-reach-entries").props.value).toBe("y.example.com:443");
    const approved = service("Asking", { account: "carol", requested: ["y.example.com:443", "https://z"], unreadable: ["https://z"], pending: ["https://z"], approved: approval("list", ["y.example.com:443"]) });
    host.setService.mockResolvedValue({ ...approved, restarted: true } satisfies EgressSaved);
    fake.held.state = { ...fake.held.state, services: [approved] };
    await click(byId(root, "web-service-reach-save"));
    expect(host.setService).toHaveBeenCalledWith("ws_Asking", { mode: "list", entries: ["y.example.com:443"], host_ports: [], restart: true });
    expect(host.toast).toHaveBeenCalledWith("已保存，正在重启");
    expect([has(root, "web-service-reach-dialog"), fake.api.admin.mock.calls.length]).toEqual([false, 2]);
    // What is left cannot be approved as it is written: it is among those that have an approval now.
    expect(has(root, "ws-admin-reach-pending")).toBe(false);
    expect(all(byId(root, "ws-admin-reach-approved"), "ws-admin-reach-row").map(row => part(row, "reach__about"))).toEqual(["只能连 1 个地址 · 1 条写法不对"]);
  });

  it("say the ports of this machine a service may reach and what they open, and one of them alone without a list", async () => {
    const root = mountCard((await storeOf(fakeEgress({ state: stateOf({ enabled: true, services: [
      service("Orders", { approved: approval("list", ["a.example.com"], [9200, 9100]) }),
      service("Reports", { account: "bob", approved: approval("open", [], [5432]) }),
      service("Probe", { account: "carol", approved: approval("list", [], [9100]), restart_required: true }),
      service("Plain", { account: "dan", approved: approval("list", ["a.example.com"]) }),
    ] }) }))).store);
    const rows = all(byId(root, "ws-admin-reach-approved"), "ws-admin-reach-row");
    expect(rows.map(row => part(row, "reach__about"))).toEqual(["只能连 1 个地址 · 能连本机 2 个端口：9100、9200", "能连外网和局域网 · 能连本机 1 个端口：5432", "能连本机 1 个端口：9100 · 重启后生效", "只能连 1 个地址"]);
    const note = "本机在这些端口上的服务都会对它敞开";
    expect(rows.map(row => has(row, "ws-admin-reach-host") ? words(byId(row, "ws-admin-reach-host")) : "")).toEqual([note, note, note, ""]);
    // In amber, as what waits is.
    expect(classed(rows[0]!, "reach__about").children.filter(node => node.tag === "span").map(node => node.props.class)).toEqual(["", "is-warn"]);
    // Its dialog has them, a line each.
    await click(byId(rows[0]!, "ws-admin-reach-handle"));
    expect(byId(root, "web-service-reach-ports").props.value).toBe("9100\n9200");
  });

  it("offers a stopped one no restart", async () => {
    const root = mountCard((await storeOf(fakeEgress({ state: stateOf({ services: [service("Idle", { state: "stopped", requested: ["a.example.com"], pending: ["a.example.com"] })] }) }))).store);
    await click(byId(root, "ws-admin-reach-handle"));
    expect(has(root, "web-service-reach-restart")).toBe(false);
  });

  it("reads one's log only once its row is opened, from the administrator's route", async () => {
    const log: EgressLog = { available: true, entries: [{ at: new Date().toISOString(), service_id: "ws_Orders", generation: 1, kind: "tcp", name: "api.example.com", address: "203.0.113.7", port: 443, allowed: true, count: 2 }], summary: { since: new Date(Date.now() - 86_400_000).toISOString(), allowed: 2, denied: 0, bytes_out: 0, bytes_in: 0 } };
    host.serviceLog.mockResolvedValue(log);
    const root = mountCard((await storeOf(fakeEgress({ state: stateOf({ enabled: true, services: [service("Orders", { approved: approval("list", ["api.example.com:443"]) })] }) }))).store);
    const toggle = () => byId(root, "ws-admin-reach-log");
    expect([words(toggle()), toggle().props["aria-label"], toggle().props["aria-expanded"]]).toEqual(["记录", "Orders 的连接记录", false]);
    expect(host.serviceLog).not.toHaveBeenCalled();
    await click(toggle());
    expect(host.serviceLog.mock.calls[0]![0]).toBe("ws_Orders");
    expect(host.unitLog).not.toHaveBeenCalled();
    expect(toggle().props["aria-expanded"]).toBe(true);
    expect(find(root, node => node.props.id === toggle().props["aria-controls"])).toBeTruthy();
    expect(all(root, "web-service-reach-log-row")).toHaveLength(1);
    await click(toggle());
    expect(has(root, "web-service-reach-log")).toBe(false);
  });
});

describe("on the page", () => {
  const Select = defineComponent({ props: ["modelValue", "disabled"], setup: (p, { attrs, slots }) => () => h("select", { ...attrs, "data-value": String(p.modelValue), disabled: p.disabled }, slots.default?.()) });
  async function page(egress?: EgressAdminStore): Promise<string> {
    const network = fakeNetwork(), deps = fakeDependencies();
    network.api.network.mockRejectedValue(refusal(404, "not found"));
    deps.api.state.mockRejectedValue(refusal(503, "not configured", "FEATURE_DISABLED"));
    const scope = effectScope();
    scopes.push(scope);
    const whole = scope.run(() => useWebServicesPage({ active: () => true, api: { ...fakeApi().api, ...network.api } as WebServicesAdminApi, dependenciesApi: deps.api }))!;
    await flush();
    const app = createSSRApp({ render: () => h(WebServicesAdminPage, { store: whole, egress }) }).use(i18n);
    const stubs: Record<string, Component> = { "el-select": Select, "el-option": Nothing, "el-switch": Nothing, "el-dialog": Nothing };
    for (const [name, stub] of Object.entries(stubs)) app.component(name, stub);
    return tidy(await renderToString(app));
  }
  const headings = (html: string) => [...html.matchAll(/<h[234][^>]*>([^<]*)</g)].map(match => match[1]);

  it("comes after what a service may use and before what is seldom needed, and is not there on a server from before", async () => {
    const { store } = await storeOf(fakeEgress({ state: stateOf({ enabled: true }) }));
    const html = await page(store);
    expect(headings(html)).toEqual(["Web 服务", "能用哪些类型", "一次构建最多用多少", "一个服务最多用多少", "连到外面"]);
    expect(html).toContain('data-testid="ws-admin-reach"');
    const old = fakeEgress({ state: stateOf() });
    old.api.admin.mockRejectedValue(refusal(404, "not found"));
    expect(await page((await storeOf(old)).store)).not.toContain("ws-admin-reach");
  });

  it("is in every language, nothing left unsaid or unfilled", async () => {
    const { store } = await storeOf(fakeEgress({ state: stateOf({ gateway: "down", services: [
      service("Orders", { approved: approval("list", ["a.example.com"]), requested: ["b.example.com"], pending: ["b.example.com"], restart_required: true }),
      service("Reports", { approved: approval("open", ["10.0.0.0/8"]) }),
      service("Ports", { approved: approval("list", [], [9100, 9200]) }),
      service("Both", { approved: approval("list", ["a.example.com"], [9100]) }),
    ] }) }));
    for (const locale of ["zh-TW", "en", "ja", "ko", "de", "fr", "es"] as const) {
      await setLocale(locale);
      const html = await page(store);
      const card = /<section[^>]*data-testid="ws-admin-reach"[\s\S]*$/.exec(html)?.[0] ?? "";
      expect(card, locale).not.toBe("");
      expect(card.replace(/<[^>]*>/g, " "), locale).not.toMatch(/webServiceSettings\.|webServicePanel\.|\{\w+\}| \| /);
      expect(card, locale).toContain("9200");
    }
    expect([1, 2].map(n => i18n.global.t("webServiceSettings.reach.hostPorts", { n, ports: "9100" }, { plural: n, locale: "en" }))).toEqual(["1 port of this machine: 9100", "2 ports of this machine: 9100"]);
  });
});
