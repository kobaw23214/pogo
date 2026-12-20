import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, h, ref, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { tidy } from "@/components/base/testing";
import { attr, textOf } from "@/components/markupTesting";
import type { WebServiceRecord } from "@/api/webServices";
import type { BuildRun, KeptAsk, UnitManifest, UnitPlatform, UnitRequest, WebUnit } from "@/api/webUnits";
import KeptCard from "./KeptCard.vue";
import BuildBlock from "./BuildBlock.vue";
import BuildSteps from "./BuildSteps.vue";
import LazyPart from "./LazyPart.vue";
import ManifestSummary from "./ManifestSummary.vue";
import OutputView from "./OutputView.vue";
import OverviewTab from "./OverviewTab.vue";
import PageHead from "./PageHead.vue";
import RequestCard from "./RequestCard.vue";
import ServiceList from "./ServiceList.vue";
import SiteBuilds from "./SiteBuilds.vue";
import UnitPage from "./UnitPage.vue";
import { railMark, railMarks, sharedUnitItem, siteItem, sortServices, unitItem, type ServiceItem } from "./model";
import { webServicesPanelKey } from "./panelKey";
import { serviceDialogsKey, useServiceActions, type ServiceDialogs } from "./useServiceActions";
import type { WebServicesPanel } from "./useWebServicesPanel";
import { aBuild, aSite, aUnit, at, HOUR, NOW } from "./testing";

beforeEach(async () => { vi.useFakeTimers(); vi.setSystemTime(NOW); await setLocale("zh-CN"); });
afterEach(() => vi.useRealTimers());

const READY: UnitPlatform = { ready: true, profiles: [], limits: {} };
/** The page's state, as far as a component reads it. */
function panelOf(all: WebUnit[] = [], sites: WebServiceRecord[] = [], extra: Record<string, unknown> = {}): WebServicesPanel {
  const units = all.filter(unit => !unit.detached), detachedItems = ref(sortServices(all.filter(unit => unit.detached).map(unit => unitItem(unit)), "zh-CN"));
  const unitItems = ref(sortServices(units.map(unit => unitItem(unit)), "zh-CN")), siteItems = ref(sortServices(sites.map(site => siteItem(site)), "zh-CN"));
  const items = ref([...unitItems.value, ...siteItems.value]);
  return {
    sites: { now: ref(NOW), busy: ref({}), deleting: ref({}), stale: ref(false), operations: ref({}), actionErrors: ref({}), deleteErrors: ref({}), listed: ref(true), unavailable: ref(false), error: ref(""), records: ref(sites), refresh: vi.fn() },
    units: ref(units), quota: ref({ current: units.length, limit: 20 }), platform: ref(READY), unitSupport: ref("on"), unitsLoaded: ref(true), unitsLoading: ref(false), unitsFailure: ref(null), unitBusy: ref({}), unitProblems: ref({}), builds: ref({}),
    items, unitItems, siteItems, detachedItems, unitBuilds: ref("on"), moveHere: vi.fn(async () => true), itemOf: (key: string) => items.value.find(item => item.key === key), marks: ref(railMarks(items.value)), mark: ref(railMark(railMarks(items.value))), support: ref("on"),
    sharedUnits: ref([]), canOpenWorkspace: ref(true), workspaceRequest: ref(null), openWorkspace: vi.fn(), canCreate: ref(true), olderPlatform: ref(false), quotaFull: ref(false), canKeep: ref(true), keeping: ref(""), place: ref({ kind: "list" }), notice: ref(""), linked: ref(false), drafts: ref({}), go: vi.fn(), openItem: vi.fn(), open: vi.fn(), load: vi.fn(),
    address: vi.fn(), addressOf: () => "", addressFresh: () => false, unitOfService: () => undefined, sessionId: ref("s1"), agentId: ref("ag_1"), room: ref(false), shown: ref(false), me: ref(""), admin: ref(false), agentName: ref("代码讲解"), ...extra,
  } as unknown as WebServicesPanel;
}
const dialogs: ServiceDialogs = { create: vi.fn(), importPackage: vi.fn(), exportUnit: vi.fn(), rename: vi.fn(), moreTime: vi.fn(), remove: vi.fn(), kept: vi.fn(), copyVersion: vi.fn() };
async function render(component: Component, props: Record<string, unknown> = {}, panel = panelOf(), slots: Record<string, () => unknown> = {}): Promise<string> {
  const app = createSSRApp({ render: () => h(component, props, slots) }).use(i18n);
  app.provide(webServicesPanelKey, panel); app.provide(serviceDialogsKey, dialogs);
  return tidy(await renderToString(app));
}
/** What can be done with a service, in a setup where the page's state is there. */
async function actionsIn(panel: WebServicesPanel): Promise<ReturnType<typeof useServiceActions>> {
  let actions!: ReturnType<typeof useServiceActions>;
  await render({ setup() { actions = useServiceActions(); return () => null; } }, {}, panel);
  return actions;
}
const labels = (item: ServiceItem, actions: ReturnType<typeof useServiceActions>, on?: "row" | "page") => actions.menu(item, on).flatMap(entry => "key" in entry ? [`${entry.disabled ? "-" : ""}${entry.label}`] : ["|"]);

describe("a part of the panel that is fetched when it is looked at", () => {
  it("is on its way, or says why it is not there and what helps", async () => {
    expect(textOf(await render(LazyPart))).toBe("正在加载…");
    const failed = await render(LazyPart, { error: new Error("Failed to fetch dynamically imported module") });
    expect(textOf(failed)).toBe("这一页没有加载出来 可能是网络断了，或者 Pogo 刚升级过。刷新页面以后重试。 刷新页面"); expect(failed).toContain('role="alert"');
  });
});

describe("the list", () => {
  it("gives an invited editor a direct workspace entry and a files and versions page", async () => {
    const shared = { id: "w-shared", name: "协作服务", profile: "go-web", current_version: 1, latest_version: 2, role: "editor" as const };
    const panel = panelOf([], [], { sharedUnits: ref([shared]) });
    const list = await render(ServiceList, { phone: false }, panel);
    expect(textOf(list)).toContain("共享给我的服务"); expect(list).toContain("web-service-shared-w-shared");
    expect(list).not.toContain("web-services-empty");
    const page = await render(UnitPage, { item: sharedUnitItem(shared), phone: false }, panel);
    expect(page).toContain("web-service-tab-files"); expect(page).toContain("web-service-tab-versions");
    expect(page).not.toContain("web-service-tab-config"); expect(page).not.toContain("web-service-tab-logs"); expect(page).not.toContain("web-service-page-open");
    expect(page).not.toContain("web-service-tab-resources");
  });
  it("has a row a service, the conversation's own under their own heading, and counts the standing ones", async () => {
    const html = await render(ServiceList, { phone: false }, panelOf([aUnit(), aUnit({ id: "unit-2", name: "旧版接口", state: "stopped", running: false })], [aSite()]));
    expect(html.match(/data-testid="web-service-row"/g)).toHaveLength(3);
    expect(textOf(html)).toContain("只在这个会话里"); expect(textOf(html)).toContain("2 个服务 · 1 个正在运行");
    // One stop for the whole list; the buttons at a row's end are in no Tab order.
    expect(html.match(/<button[^>]*class="main"[^>]*tabindex="0"/g)).toHaveLength(1);
    expect(html).toContain('aria-label="Orders，正在运行，Java 17 · v7.0.0');
  });
  it("is empty with a way to begin", async () => {
    const html = await render(ServiceList, { phone: false });
    expect(textOf(html)).toContain("还没有 Web 服务"); expect(html).toContain("web-services-create-empty"); expect(html).toContain("web-services-import-empty");
  });
  it("says on an older platform what is not there, and offers none of it", async () => {
    const html = await render(ServiceList, { phone: false }, panelOf([], [aSite()], { canCreate: ref(false), canKeep: ref(false), olderPlatform: ref(true) }));
    expect(textOf(html)).toContain("这里的平台还不支持新建、导入和留下来"); expect(html).not.toContain("web-services-create"); expect(html).not.toContain("web-service-keep");
  });
  it("says that a group's own are the group's", async () => {
    expect(textOf(await render(ServiceList, { phone: false }, panelOf([], [aSite()], { room: ref(true), canKeep: ref(false) })))).toContain("只在这个群聊里");
  });
  it("says what went wrong, why, and what it does not touch", async () => {
    const html = await render(ServiceList, { phone: false }, panelOf([], [], { unitsFailure: ref(Object.assign(new Error("x"), { status: 503, code: "RUNNER_UNAVAILABLE" })), unitsLoaded: ref(false) }));
    expect(textOf(html)).toContain("服务列表没有加载出来 连不上运行服务的那一部分。已经在跑的服务不受影响。 重试"); expect(html).not.toContain("web-services-create");
  });
  it("tells an administrator where Web services are set up, and everyone else whom to ask", async () => {
    const off = { support: ref("off"), unitSupport: ref("off"), canCreate: ref(false) };
    expect(textOf(await render(ServiceList, { phone: false }, panelOf([], [], { ...off, admin: ref(true) })))).toContain("去设置里开通");
    expect(textOf(await render(ServiceList, { phone: false }, panelOf([], [], off)))).toContain("请管理员开通。");
  });
  it("can be searched from nine services on", async () => {
    const many = Array.from({ length: 9 }, (_, index) => aUnit({ id: `unit-${index}`, name: `服务 ${index}`, service_id: `ws_${index}` }));
    expect(await render(ServiceList, { phone: false }, panelOf(many))).toContain("web-services-search-toggle");
    expect(await render(ServiceList, { phone: false }, panelOf(many.slice(1)))).not.toContain("web-services-search-toggle");
  });
  it("shows the first service in the current conversation's list and detail page", async () => {
    const unit = aUnit(), panel = panelOf([unit]);
    const list = await render(ServiceList, { phone: false }, panel);
    const detail = await render(UnitPage, { item: unitItem(unit), phone: false }, panel);
    for (const page of [list, detail]) {
      expect(textOf(page)).toContain(unit.name);
      expect(textOf(page)).not.toContain("开一个新对话");
    }
  });
});

describe("a version that waits for its owner", () => {
  const request = (extra: Partial<UnitRequest> = {}): UnitRequest => ({ id: "wr_1", state: "pending", service_version: 8, based_on: 7, current_version: 7, files: { added: 1, modified: 2, deleted: 0 }, changes: [], message: "修掉上传接口的空指针", agent: "ag_1", session: "s1", tests: { state: "succeeded", passed: 14, failed: 0, skipped: 0 }, created_at: at(), created_by: "", ...extra });
  const requestsOf = (list: UnitRequest[], asks: KeptAsk[] = []) => ({ requests: ref(list), asks: ref(asks), limit: ref(10), error: ref(""), requestOf: (n: number) => list.find(one => one.service_version === n), deciding: ref(""), decide: vi.fn(async () => true), load: vi.fn() });
  const waiting = () => unitItem(aUnit({ pending_requests: 1 }));
  it("is on top of the overview, asked as its card in the conversation asks: what it changes, how it was built and tested, and the two answers", async () => {
    const html = await render(OverviewTab, { item: waiting(), requests: requestsOf([request()]) });
    expect(textOf(html)).toMatch(/^1 件事等你确认 把“Orders”换成 v8.0.0 吗？ 等你确认 修掉上传接口的空指针 改了 3 个文件 构建通过 测试 14 \/ 14 通过 查看改动 先不换 换上 v8.0.0 正在运行/);
    expect(attr(/<button[^>]*web-service-request-accept[^>]*>/.exec(html)?.[0], "class")).toContain("pg-btn--solid");
    expect(textOf(await render(OverviewTab, { item: unitItem(aUnit()), requests: requestsOf([request()]) }))).not.toContain("等你确认");
    // The card is what there is to say of the newest version: no line under the state says it again.
    const newer = unitItem(aUnit({ pending_requests: 1, latest_version: 8 }));
    expect(textOf(await render(OverviewTab, { item: newer, requests: requestsOf([request()]) }))).not.toContain("最新的是 v8.0.0");
    expect(textOf(await render(OverviewTab, { item: newer, requests: requestsOf([request({ service_version: 9 })]) }))).toContain("最新的是 v8.0.0，在“版本”里可以换上。");
  });
  it("says where one proposed while nobody was there came from, and on the versions tab is named by its number (board 52)", async () => {
    const away = request({ away: true, place: "扩线原料 · 停了，没有再拉起", created_at: new Date(Date.now() - 6 * 3600_000).toISOString() });
    const html = textOf(await render(RequestCard, { item: waiting(), request: away, requests: requestsOf([away]), variant: "versions" }));
    expect(html).toMatch(/^v8.0.0：修掉上传接口的空指针 等你确认 代码讲解 · .+ 在“扩线原料 · 停了，没有再拉起”里提交，那时你不在 · 等了 6 小时/);
    expect(html).not.toMatch(/等你确认 .*修掉上传接口的空指针 改了/);
  });
  it("lists what the Agent asked for while nobody was there, with what waits counted, and what is of no use with only 知道了 (board 60（二）H)", async () => {
    const ask = (extra: Partial<KeptAsk> = {}): KeptAsk => ({ id: "wa_1", kind: "restart", service_id: "wu_1", agent: "ag_1", session: "s1", place: "", state: "pending", created_at: at(),
      card: { kind: "restart", service_id: "wu_1", name: "Orders", message: "健康检查连续 3 次没过", state: "degraded", running: true, current_version: 7 }, ...extra });
    const html = textOf(await render(OverviewTab, { item: unitItem(aUnit({ pending_requests: 1 })), requests: requestsOf([], [ask(), ask({ id: "wa_2", state: "stale", reason: "recovered", decided_at: at() })]) }));
    expect(html).toMatch(/^1 件事等你确认 重启“Orders”吗？ 等你确认 代码讲解 · .+ 提出，那时你不在 健康检查连续 3 次没过 现在：没有响应 · v7.0.0 会断几秒，运行数据不动 在对话里看 先不重启 重启/);
    expect(html).toMatch(/重启“Orders”吗？ 不用再定了 代码讲解 · .+ 提出，那时你不在 健康检查连续 3 次没过 .*服务已经自己恢复了 在对话里看 知道了/);
    // A secret is typed on the request itself; its value goes to the service's secrets.
    const secret = await render(KeptCard, { ask: ask({ kind: "secret", card: { kind: "secret", service_id: "wu_1", name: "Orders", secret: "GEO_API_KEY" } }), agentName: "代码讲解", place: "panel" });
    expect(secret).toContain('data-testid="web-service-kept-secret"');
    expect(textOf(secret)).toMatch(/“Orders”要用密钥 GEO_API_KEY，现在填吗？ 等你确认 .* GEO_API_KEY 先不填 保存/);
    // Above the composer: the confirm card's look, no chip, no countdown.
    const composer = await render(KeptCard, { ask: ask(), agentName: "代码讲解", place: "composer" });
    expect(textOf(composer)).toMatch(/^重启“Orders”吗？ 代码讲解 · .+ 提出，那时你不在/);
    expect(composer).not.toContain("后按拒绝处理");
  });
  it("turns round when its tests did not pass: not putting it into use is the answer to press", async () => {
    const html = await render(RequestCard, { item: waiting(), request: request({ tests: { state: "failed", passed: 12, failed: 2, skipped: 0 } }), requests: requestsOf([]) });
    expect(textOf(html)).toContain("测试有 2 个没过 查看改动 仍然换上 先不换");
    expect(attr(/<button[^>]*web-service-request-decline[^>]*>/.exec(html)?.[0], "class")).toContain("pg-btn--solid");
    expect(attr(/<button[^>]*web-service-request-accept[^>]*>/.exec(html)?.[0], "class")).toContain("is-danger");
  });
  it("asks to start using one where none is in use, says nothing of building where nothing is built, and waits while something else is under way", async () => {
    expect(textOf(await render(RequestCard, { item: waiting(), request: request({ current_version: 0 }), requests: requestsOf([]) }))).toMatch(/^让“Orders”用上 v8.0.0 吗？/);
    expect(textOf(await render(RequestCard, { item: unitItem(aUnit({ pending_requests: 1, builds: false })), request: request(), requests: requestsOf([]) }))).toContain("改了 3 个文件 测试 14 / 14 通过");
    const busy = await render(RequestCard, { item: unitItem(aUnit({ pending_requests: 1, activation: { version: 9, state: "building", at: at() } })), request: request(), requests: requestsOf([]) });
    expect(/<button[^>]*web-service-request-accept[^>]*>/.exec(busy)?.[0]).toMatch(/\sdisabled[\s>=]/);
  });
});

describe("the services whose Agent is gone", () => {
  const lost = (id = "unit-9") => aUnit({ id, name: `Left ${id}`, agent: "ag_gone", service_id: `ws_${id}`, detached: true });
  it("are folded away under their own heading, with how many there are", async () => {
    const html = await render(ServiceList, { phone: false }, panelOf([aUnit(), lost(), lost("unit-8")]));
    expect(textOf(html)).toContain("原来的 Agent 已删除 2"); expect(textOf(html)).not.toContain("Left"); expect(html.match(/data-testid="web-service-row"/g)).toHaveLength(1);
    expect(attr(/<button[^>]*aria-controls="[^"]*-detached"[^>]*>/.exec(html)?.[0], "aria-expanded")).toBe("false");
    // Nobody's: the foot counts this Agent's own.
    expect(textOf(html)).toContain("1 个服务 · 1 个正在运行");
  });
  it("are there beside an empty list, too, and not at all where there are none", async () => {
    const html = await render(ServiceList, { phone: false }, panelOf([lost()]));
    expect(textOf(html)).toContain("还没有 Web 服务"); expect(textOf(html)).toContain("原来的 Agent 已删除 1");
    expect(textOf(await render(ServiceList, { phone: false }, panelOf([aUnit()])))).not.toContain("原来的 Agent 已删除");
    // A list that could not be read says so, and nothing from before it.
    const failed = await render(ServiceList, { phone: false }, panelOf([lost()], [], { unitsFailure: ref(new Error("x")) }));
    expect(failed).toContain("web-services-failed"); expect(textOf(failed)).not.toContain("原来的 Agent 已删除");
  });
  it("can be moved to this Agent, from the menu and from the page", async () => {
    const panel = panelOf([lost()]), actions = await actionsIn(panel), item = unitItem(lost());
    expect(labels(item, actions)).toEqual(["打开", "复制访问地址", "|", "重启", "停止", "|", "移到这个 Agent", "|", "用服务包更新…", "导出…", "改名…", "|", "删除…"]);
    actions.choose(item, "moveHere"); await Promise.resolve(); expect(panel.moveHere).toHaveBeenCalledExactlyOnceWith("unit-9");
    expect(textOf(await render(OverviewTab, { item }, panel))).toContain("谁能改 原来的 Agent 已删除，服务照常运行。移到这个 Agent 以后，就在这里管它、改它。 移到这个 Agent");
    // One that is on an Agent has no such thing.
    expect(labels(unitItem(aUnit()), actions)).not.toContain("移到这个 Agent");
    actions.choose(unitItem(aUnit()), "moveHere"); await Promise.resolve(); expect(panel.moveHere).toHaveBeenCalledOnce();
  });
  it("is not moved while something else is asked of it", async () => {
    const panel = panelOf([lost()], [], { unitBusy: ref({ "unit-9": "move" }) }), actions = await actionsIn(panel);
    expect(labels(unitItem(lost()), actions)).toContain("-移到这个 Agent");
    actions.choose(unitItem(lost()), "moveHere"); expect(panel.moveHere).not.toHaveBeenCalled();
  });
});

describe("what can be done with a service", () => {
  it("is all of it in a standing one's menu, and less where it does not run", async () => {
    const actions = await actionsIn(panelOf());
    expect(labels(unitItem(aUnit()), actions)).toEqual(["打开", "复制访问地址", "|", "重启", "停止", "|", "在工作区打开", "用服务包更新…", "导出…", "改名…", "|", "删除…"]);
    expect(labels(unitItem(aUnit({ state: "stopped", running: false })), actions)).toEqual(["-打开", "-复制访问地址", "|", "启动", "|", "在工作区打开", "用服务包更新…", "导出…", "改名…", "|", "删除…"]);
    // On its page 打开 is a button already.
    expect(labels(unitItem(aUnit()), actions, "page")[0]).toBe("复制访问地址");
  });
  it("is the old popover's six, 留下来 and more time, for a conversation's own", async () => {
    const actions = await actionsIn(panelOf());
    expect(labels(siteItem(aSite()), actions)).toEqual(["打开", "复制访问地址", "|", "重新启动", "停止", "日志", "|", "留下来", "再留一段时间…", "改名…", "|", "删除…"]);
    const older = await actionsIn(panelOf([], [], { canCreate: ref(false), canKeep: ref(false) }));
    expect(labels(siteItem(aSite()), older)).toEqual(["打开", "复制访问地址", "|", "重新启动", "停止", "日志", "|", "再留一段时间…", "改名…", "|", "删除…"]);
  });
  it("starts one whose time is over afresh, if its settings are known, and cannot give it more time", async () => {
    const actions = await actionsIn(panelOf()), over = aSite({ state: "expired", lease_expires_at: at(HOUR) });
    expect(labels(siteItem(over), actions)).toEqual(["-打开", "-复制访问地址", "|", "重新启动", "日志", "|", "留下来", "-再留一段时间…", "改名…", "|", "删除…"]);
    const lost = siteItem({ ...over, spec: undefined });
    expect(labels(lost, actions)).toContain("-重新启动");
    expect(actions.menu(lost).find(entry => "key" in entry && entry.key === "start")).toMatchObject({ description: "缺少启动设置，让 Agent 重新启动它。" });
  });
  it("is neither opened, restarted nor made to stay longer while it is being started", async () => {
    const actions = await actionsIn(panelOf());
    expect(labels(unitItem(aUnit({ state: "starting" })), actions)).toEqual(["-打开", "-复制访问地址", "|", "-重启", "停止", "|", "在工作区打开", "用服务包更新…", "导出…", "改名…", "|", "删除…"]);
    expect(labels(siteItem(aSite({ state: "preparing" })), actions).slice(0, 5)).toEqual(["-打开", "-复制访问地址", "|", "-重新启动", "停止"]);
  });
  it("is only its deletion, while a deletion is under way", async () => {
    const actions = await actionsIn(panelOf());
    expect(labels(siteItem(aSite({ phase: "deleting" })), actions)).toEqual(["删除…"]);
    expect(labels(unitItem(aUnit({ state: "deleting" })), actions)).toEqual([]);
  });
});

describe("a service's page", () => {
  it("has the name, what it is written in, and its tabs with a mark on the one something waits under", async () => {
    const html = await render(PageHead, { item: unitItem(aUnit()), phone: false, id: "web-service", modelValue: "overview", tabs: [{ value: "overview", label: "概览" }, { value: "versions", label: "版本", dot: true }] });
    expect(textOf(html)).toContain("Orders Java 17"); expect(html).toContain('data-testid="web-service-back"'); expect(html).toContain("marks-versions");
    expect(attr(/<button[^>]*data-testid="web-service-tab-overview"[^>]*>/.exec(html)?.[0], "aria-selected")).toBe("true");
  });
  it("has a 资源 tab between its files and its settings (the user's word on 11-27)", async () => {
    const html = await render(UnitPage, { item: unitItem(aUnit()), phone: false });
    const order = ["overview", "versions", "files", "resources", "config", "logs"].map(tab => html.indexOf(`data-testid="web-service-tab-${tab}"`));
    expect(order.every((at, i) => at > 0 && (i === 0 || at > order[i - 1]))).toBe(true);
    expect(textOf(/<button[^>]*data-testid="web-service-tab-resources"[^>]*>[\s\S]*?<\/button>/.exec(html)?.[0] ?? "")).toBe("资源");
  });
  it("shows the way back from a version in place of the tabs", async () => {
    const html = await render(PageHead, { item: unitItem(aUnit()), phone: false, id: "web-service", modelValue: "versions", tabs: [{ value: "versions", label: "版本" }], crumbs: ["版本", "v5.0.0"] });
    expect(textOf(html)).toContain("版本 / v5.0.0"); expect(html).not.toContain("web-service-tab-versions"); expect(attr(/<button[^>]*data-testid="web-service-up"[^>]*>/.exec(html)?.[0], "aria-label")).toBe("返回版本");
  });
  it("says first how the service is and what can be done", async () => {
    const running = textOf(await render(OverviewTab, { item: unitItem(aUnit({ last_health_check: { checked_at: at(4000), relative_path: "/health" } })) }));
    expect(running).toContain("正在运行 v7.0.0 · 已连续运行 3 天 打开 重启 停止"); expect(running).toContain("健康检查 /health 刚刚通过"); expect(running).toContain("谁能改 代码讲解");
    const gaveUp = textOf(await render(OverviewTab, { item: unitItem(aUnit({ state: "failed", running: false, current_version: 2, latest_version: 2, last_error: { code: "SERVICE_RESTART_GAVE_UP", message: "", details: { restarts: 5 } } })) }));
    expect(gaveUp).toContain("出错了：接连退出，不再自动重启"); expect(gaveUp).not.toContain("接连几次没起来");
    // What was last asked for did not come to be: it goes on as it was, and the page says so.
    const went = { current_version: 1, latest_version: 2, failure: { code: "BUILD_FAILED", message: "" } };
    expect(textOf(await render(OverviewTab, { item: unitItem(aUnit(went)) }))).toContain("最新的是 v2.0.0，在“版本”里可以换上。 上一次操作没成：构建没过");
    // A build that was given up is no news: somebody wanted that.
    expect(textOf(await render(OverviewTab, { item: unitItem(aUnit({ ...went, failure: { code: "OPERATION_CANCELLED", message: "" } })) }))).not.toContain("上一次操作没成");
    expect(textOf(await render(OverviewTab, { item: unitItem(aUnit({ ...went, activation: { version: 2, state: "building", at: at() } })) }))).not.toContain("上一次操作没成");
    const failed = await render(OverviewTab, { item: unitItem(aUnit({ state: "failed", running: false, current_version: 2, latest_version: 2, last_error: { code: "SERVICE_OUT_OF_MEMORY", message: "", details: { memory_mib: 512, restarts: 5 } } })) });
    expect(textOf(failed)).toContain("出错了：内存不够，被停掉了 v2.0.0 · 上限 512 MB 接连几次没起来，已经不再自动重启。 调高内存 重新启动 看日志");
    // What it uses is a line of figures here, with the way to its curves; the curves are on its 资源 page.
    expect(failed).toContain('data-testid="web-service-usage-summary"'); expect(failed).toContain('data-testid="web-service-usage-curves"');
    expect(failed).not.toContain('data-testid="web-service-usage"');
  });
  it("says of one that was never built only that, and where the reason is", async () => {
    const failed = (code: string) => unitItem(aUnit({ state: "failed", running: false, current_version: 1, latest_version: 1, last_error: { code, message: "" } }));
    expect(textOf(await render(OverviewTab, { item: failed("BUILD_FAILED") }))).toContain("没构建成功 v1.0.0 启动 看哪里没过");
    // Why, where there is more to it.
    expect(textOf(await render(OverviewTab, { item: failed("BUILD_TIMEOUT") }))).toContain("没构建成功：构建超过了时间上限 v1.0.0 启动 看哪里没过");
  });
  it("says nothing of its health while it is being started: the last check was of the start before", async () => {
    const checked = { last_health_check: { checked_at: at(4000), relative_path: "/health" } };
    expect(textOf(await render(OverviewTab, { item: unitItem(aUnit({ ...checked, state: "starting" })) }))).not.toContain("健康检查");
    expect(textOf(await render(OverviewTab, { item: unitItem(aUnit({ ...checked, state: "degraded" })) }))).toContain("健康检查 /health 刚刚没过");
    // Nor of a check that has no time.
    expect(textOf(await render(OverviewTab, { item: unitItem(aUnit({ last_health_check: { checked_at: "0001-01-01T00:00:00Z", relative_path: "" } })) }))).not.toContain("健康检查");
  });
  it("says that something was asked for only where nothing else shows it", async () => {
    const asked = (action: string, generation: number) => ({ sites: { ...panelOf().sites, operations: ref({ ws_site: { action, id: "o", uncertain: false, startedAt: NOW, generation } }) } });
    const waiting = async (action: string, generation: number) => textOf(await render(OverviewTab, { item: siteItem(aSite()) }, panelOf([], [aSite()], asked(action, generation)))).includes("已经收到，正在等结果。");
    expect(await waiting("restart", 1)).toBe(true); expect(await waiting("stop", 1)).toBe(true);
    expect(await waiting("restart", 0)).toBe(false); expect(await waiting("rename", 1)).toBe(false);
  });
  it("offers to keep a conversation's own, where that can be", async () => {
    expect(textOf(await render(OverviewTab, { item: siteItem(aSite()) }))).toContain("变成常驻的：会话删了也在，地址和数据不变。 留下来");
    expect(textOf(await render(OverviewTab, { item: siteItem(aSite()) }, panelOf([], [], { canKeep: ref(false) })))).not.toContain("留下来");
    expect(textOf(await render(OverviewTab, { item: siteItem(aSite()) }))).toContain("改了源码要重新启动才生效，数据保留。");
  });
});

describe("a build", () => {
  const block = (props: Record<string, unknown>) => render(BuildBlock, { now: NOW, version: 8, running: 7, ...props });
  it("shows what it is doing, a line a step, and can be given up where that can be asked for", async () => {
    const html = await block({ run: aBuild(1), note: "修掉空指针 · 你", cancel: vi.fn() });
    expect(textOf(html)).toContain("正在构建 v8.0.0 已用 32 秒 取消 修掉空指针 · 你 取源码"); expect(textOf(html)).toContain("构建 ，正在进行 mvn -B -DskipTests package 27 秒");
    expect(await block({ run: aBuild(1) })).not.toContain("web-service-build-cancel");
    // Once it is being put into use there is nothing left to give up.
    expect(await block({ run: aBuild(3), cancel: vi.fn() })).not.toContain("web-service-build-cancel");
    expect(textOf(await block({ run: aBuild(3) }))).toContain("正在换上 v8.0.0"); expect(textOf(await block({ run: aBuild(2) }))).toContain("正在构建 v8.0.0");
  });
  it("stands as it was for the moment between its end and that of the swap", async () => {
    const run = aBuild(3, { state: "succeeded", finished_at: at(2000) }); run.steps[3].state = "succeeded";
    const html = await block({ run, cancel: vi.fn() });
    expect(textOf(html)).toContain("正在换上 v8.0.0 已用 30 秒 取源码 ，做完了"); expect(html).not.toContain("web-service-build-cancel"); expect(html).not.toContain("没构建成功");
  });
  it("of a conversation's own that passed is told with its steps, not with an empty block above them", async () => {
    const builds = (run: BuildRun) => ({ runs: ref([run]), builds: ref(true), loaded: ref(true), error: ref(""), load: vi.fn() });
    const done = await render(SiteBuilds, { item: siteItem(aSite()), builds: builds(aBuild(3, { state: "succeeded", finished_at: at(2000) })) });
    expect(done).not.toContain('data-testid="web-service-build"'); expect(textOf(done)).toContain("构建成功");
    expect(await render(SiteBuilds, { item: siteItem(aSite()), builds: builds(aBuild(1)) })).toContain('data-testid="web-service-build"');
  });
  it("starts the current version, rather than putting it in another's place", async () => {
    expect(textOf(await block({ run: aBuild(3), version: 1, current: 1, running: 0, idle: true }))).toContain("正在启动 v1.0.0");
    expect(textOf(await block({ run: aBuild(3), version: 7, current: 7 }))).toContain("正在启动 v7.0.0");
    // Between one that has stopped and the next that has not started, it is still in the other's place.
    expect(textOf(await block({ run: aBuild(3), version: 8, current: 7, running: 0, idle: true }))).toContain("正在换上 v8.0.0");
    // A conversation's own has no versions to name.
    expect(textOf(await block({ run: aBuild(3), version: undefined, running: undefined }))).toContain("正在启动");
  });
  it("builds nothing of a plain one: it is put in the other's place from the first", async () => {
    const start = { kind: "start" as const, name: "start", state: "running" as const, started_at: at(3000) };
    const plain = aBuild(0, { state: "preparing", steps: [start] });
    expect(textOf(await block({ run: plain, version: 8, current: 7 }))).toBe("正在换上 v8.0.0 已用 32 秒 启动并检查 ，正在进行 3 秒");
    expect(textOf(await block({ run: plain, version: 7, current: 7 }))).toContain("正在启动 v7.0.0");
    // Nor of one whose files are only collected.
    expect(textOf(await block({ run: aBuild(0, { state: "preparing", steps: [{ kind: "source", name: "source", state: "running", started_at: at(3000) }, { ...start, state: "pending" }] }), version: 8, current: 7 }))).toContain("正在换上 v8.0.0");
  });
  it("says that the version in use goes on, and which lines say why it did not pass", async () => {
    const run = aBuild(1, { state: "failed", error: { code: "BUILD_FAILED", message: "" }, excerpt: "[INFO] x\nA.java:42: 错误: 找不到符号" });
    run.steps[1].state = "failed";
    const html = await block({ run });
    expect(textOf(html)).toContain("v8.0.0 没构建成功 停在“构建” v7.0.0 照常在跑，没有受影响。"); expect(html).toContain('<span class="b c-err">错误</span>'); expect(textOf(html)).not.toContain("[INFO]");
    expect(textOf(await block({ run, running: 0, idle: true }))).not.toContain("照常在跑");
  });
  it("does not say that the other goes on, when it was stopped for this one", async () => {
    const run = aBuild(3, { state: "failed", error: { code: "SERVICE_RESTART_GAVE_UP", message: "" } });
    run.steps[3].state = "failed";
    const text = textOf(await block({ run })); expect(text).toContain("v8.0.0 没启动起来 自己退出了"); expect(text).not.toContain("照常在跑");
    // Once the service is known to stand still, it says so, and what is started when it is started again.
    expect(textOf(await block({ run, current: 7, running: 0, idle: true }))).toContain("v8.0.0 没启动起来 自己退出了。服务现在停着，重新启动用的是 v7.0.0。 看启动日志");
  });
  it("lists the tests that did not pass", async () => {
    const run = aBuild(2, { state: "failed", error: { code: "TESTS_FAILED", message: "" }, tests: { passed: 12, failed: 1, skipped: 1, failures: [{ step: 0, suite: "UploadTest", name: "拒绝空文件名", kind: "failure", message: "expected 400" }] } });
    expect(textOf(await block({ run }))).toContain("v8.0.0 测试没过"); expect(textOf(await block({ run }))).toContain("12 个通过，1 个没过，1 个跳过 UploadTest › 拒绝空文件名 expected 400");
  });
  it("says what it went back to, and how long nothing answered", async () => {
    const run = aBuild(3, { state: "failed", rollback: { state: "restored", reason: { code: "HEALTH_CHECK_FAILED", message: "" }, waited_seconds: 120, down_seconds: 124 } });
    expect(textOf(await block({ run }))).toContain("v8.0.0 没启动起来，已退回 v7.0.0 健康检查没过。启动后等了 2 分，中间断了大约 2 分 4 秒，现在是退回的那一版在跑。 看启动日志");
    expect(textOf(await block({ run: { ...run, rollback: { ...run.rollback!, reason: { code: "SERVICE_RESTART_GAVE_UP", message: "" } } } }))).toContain("自己退出了。启动后等了 2 分");
    expect(textOf(await block({ run: { ...run, rollback: { state: "failed", reason: run.rollback!.reason } } }))).toContain("v8.0.0 没启动起来 健康检查没过。退回上一版也没启动起来，服务现在停着。");
  });
  it("has no versions to name for a conversation's own", async () => {
    const run = aBuild(3, { state: "failed", rollback: { state: "restored" } });
    expect(textOf(await block({ run, version: undefined, running: undefined }))).toContain("新的一版没启动起来，已退回上一版 没启动起来。现在是退回的那一版在跑。");
  });
  it("says when nothing was built again, and what was left out", async () => {
    const run = aBuild(3, { reused: true, state: "succeeded" });
    run.steps[1].state = "succeeded"; run.steps[2].state = "skipped";
    const text = textOf(await render(BuildSteps, { run, now: NOW }));
    expect(text).toContain("用了上次的构建结果"); expect(text).toContain("跳过");
    // What a step came to is read once: the word at the right is the same again.
    const given = aBuild(1, { state: "cancelled" }); given.steps[1].state = "cancelled";
    expect(await render(BuildSteps, { run: given, now: NOW })).toMatch(/aria-hidden="true">已取消</);
  });
});

describe("what is written of a manifest", () => {
  it("is a line a thing, and never the platform's name for the kind", async () => {
    const manifest: UnitManifest = { schema: 1, profile: "java-web", version: "17", build: [{ toolchain: "java-17", workdir: "web", argv: ["mvn", "-B", "package"] }], test: [{ toolchain: "java-17", workdir: ".", argv: ["mvn", "test"] }], artifact: { include: ["web/target/a.jar"], entry: "web/target/a.jar" }, start: ["java", "-jar", "a.jar"], health: "/health", start_timeout_seconds: 120, resources: { cpus: 1, memory_mib: 768 }, env: [{ name: "DIR", value: "/data" }, { name: "TOKEN", secret: true }] };
    const text = textOf(await render(ManifestSummary, { manifest }));
    expect(text).toBe("用什么写 Java 17 构建 mvn -B package · 在 web/ 里 测试 mvn test 构建结果 web/target/a.jar 启动 java -jar a.jar 健康检查 /health · 最多等 120 秒 环境变量 DIR 、 TOKEN （密钥） 想要的资源 1 核 · 768 MB");
  });
});

describe("what a service prints", () => {
  it("is drawn line by line, the newest of a long one, with a way to the ones before", async () => {
    const html = await render(OutputView, { text: Array.from({ length: 1600 }, (_, index) => `line ${index}`).join("\n"), label: "这次启动" });
    expect(textOf(html)).toContain("前面还有 100 行"); expect(textOf(html)).toContain("line 1599"); expect(textOf(html)).not.toContain("line 99 ");
  });
  it("marks what is looked for, and says where a secret was", async () => {
    const html = await render(OutputView, { text: "TOKEN=••••••\nPOST /mcp\nGET /", label: "x", query: "post", at: 0 });
    expect(html.match(/class="at found line"/g)).toHaveLength(1); expect(html).toContain('data-note="（密钥已遮住）"');
  });
});

// The block at the top of the overview, in each of its states (ui-details 58): one dark button, for
// what is likeliest wanted, and nothing to press while its data is put back.
describe("how a service is, at the top of its overview", () => {
  async function top(unit: Partial<WebUnit>) {
    const html = await render(OverviewTab, { item: unitItem(aUnit(unit)) });
    const at0 = html.indexOf('class="now"'), block = html.slice(at0, html.indexOf("</section>", at0));
    const button = (id: string) => block.match(new RegExp(`<button[^>]*data-testid="${id}"[^>]*>`))?.[0];
    return { block, text: textOf(block), button };
  }
  it("starting: how long it has waited, and only a way to stop it", async () => {
    const { text, button } = await top({ state: "starting", started_at: at(12_000) });
    expect(text).toContain("正在启动"); expect(text).toContain("v7.0.0 · 已等 12 秒");
    expect(button("web-service-stop")).toBeTruthy();
    expect(button("web-service-overview-open")).toBeUndefined(); expect(button("web-service-restart")).toBeUndefined();
  });
  it("not answering: the checks that failed, and starting it again before anything else", async () => {
    const { block, text, button } = await top({ state: "degraded", last_error: { code: "HEALTH_CHECK_FAILED", message: "" }, last_health_check: { checked_at: at(4000), relative_path: "/health" } });
    expect(text).toContain("没有响应"); expect(text).toContain("v7.0.0 · 健康检查 /health 连续 3 次没过");
    expect(button("web-service-restart")).toContain("pg-btn--solid"); expect(text).toContain("看日志");
    expect(button("web-service-overview-open")).toBeUndefined();
    expect(block.match(/pg-btn--solid/g)).toHaveLength(1);
  });
  it("while another version is put in its place: still running, and restart and stop grey, not busy", async () => {
    const { text, button } = await top({ latest_version: 8, activation: { version: 8, state: "activating", at: at(6000) } });
    expect(text).toContain("正在运行"); expect(text).toContain("v7.0.0 · 正在换上 v8.0.0，已等 6 秒");
    expect(button("web-service-overview-open")).not.toContain("disabled");
    for (const id of ["web-service-restart", "web-service-stop"]) { expect(button(id)).toContain("disabled"); expect(button(id)).not.toContain("is-loading"); }
  });
  it("while its data is put back: from which backup, what then, and nothing to press", async () => {
    const { block, text } = await top({ phase: "restoring", state: "starting" });
    expect(text).toContain("正在恢复数据"); expect(text).toContain("服务停着，好了会启动 v7.0.0");
    expect(block).not.toContain('class="acts');
  });
  it("a restore cut short: stopped first, then what became of the data, and starting it as it is", async () => {
    const { block, text, button } = await top({ state: "stopped", running: false, lately: { id: "n1", kind: "restore-interrupted", at: at() } });
    expect(text).toContain("恢复数据被打断，服务停着"); expect(text).toContain("上次恢复做到一半时 Pogo 重启了");
    expect(block).toContain("is-failed");
    // Which backup it was is read with the backups; until then the one way on is to start it.
    expect(block).toContain("直接启动"); expect(block).not.toContain("再恢复一次");
    expect(button("web-service-start")).toContain("pg-btn--solid");
  });
});
