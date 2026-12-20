import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from "vitest";
import { defineComponent, h, reactive, ref, type App, type Component } from "vue";
import { i18n, setLocale } from "@/i18n";
import { formatDay } from "@/agent/timeText";
import { egressProblems, type EgressApproval, type EgressLog as Log, type EgressLogEntry, type EgressSaved, type EgressView } from "@/api/webEgress";
import type { UnitConfig } from "@/api/webUnits";
import { clientComponent, click, deferred, find, flat, flush, input, mountComponent, type HostNode } from "../websiteComponentTestHarness";
import ConfigTab from "./ConfigTab.vue";
import EgressDialog from "./EgressDialog.vue";
import EgressLog from "./EgressLog.vue";
import EgressSection from "./EgressSection.vue";
import { codeParts, draftOf, entriesOf, hostPortsOf, lineRange, logResult, logTarget, logTone, problemsFor, problemsOnLines, problemsStill, reachOf, readableRequests, replaceLine, requestMarks, serviceUp, withRequests, type EgressTarget } from "./egress";
import { unitItem } from "./model";
import { webServicesPanelKey } from "./panelKey";
import { serviceDialogsKey } from "./useServiceActions";
import type { WebServicesPanel } from "./useWebServicesPanel";
import { aUnit, at, DAY, HOUR, MINUTE, NOW } from "./testing";

// What a standing service may reach outside (docs/design/web-services-egress.md §5). The server here answers as
// web/web_services_egress.go is to: a service's config has `egress` (or, from before, not), and only an
// administrator may change it.
const host = vi.hoisted(() => ({ unitLog: vi.fn(), serviceLog: vi.fn(), setService: vi.fn(), config: vi.fn(), toast: vi.fn() }));
vi.mock("@/api/webEgress", async original => ({ ...await original<typeof import("@/api/webEgress")>(), webEgressApi: { unitLog: host.unitLog, serviceLog: host.serviceLog, setService: host.setService } }));
vi.mock("@/api/webUnits", async original => ({ ...await original<typeof import("@/api/webUnits")>(), webUnitsApi: { config: host.config } }));
vi.mock("@/components/base/toast", () => ({ toast: host.toast, dismissToast: vi.fn() }));

const apps: App[] = [];
beforeEach(async () => {
  vi.useFakeTimers(); vi.setSystemTime(NOW); await setLocale("zh-CN");
  for (const fn of Object.values(host)) fn.mockReset();
});
afterEach(async () => { apps.splice(0).forEach(app => app.unmount()); vi.useRealTimers(); await setLocale("zh-CN"); });

// ── what the server answers ──────────────────────────────────────────────────
const approval = (mode: EgressApproval["mode"], entries: string[], host_ports?: number[]): EgressApproval => ({ mode, entries, ...(host_ports ? { host_ports } : {}), by: "admin", at: at(2 * DAY) });
const aView = (over: Partial<EgressView> = {}): EgressView => ({
  service_id: "ws_1", available: true, enabled: true, requested: [], unreadable: [], pending: [], approved: null, running: null, restart_required: false, can_approve: false, ...over,
});
const configOf = (over: Partial<UnitConfig> = {}): UnitConfig => ({
  name: "Orders", version: 7, health: "/", env: [], secrets: [], platform_env: [], egress_requested: [], notes: [], restart_required: false,
  resources: { own: {}, requested: {}, defaults: {}, effective: {}, running: {}, limits: {}, ignored: [] }, ...over,
});
const entry = (over: Partial<EgressLogEntry> = {}): EgressLogEntry => ({ at: at(5 * MINUTE), service_id: "ws_1", generation: 9, kind: "tcp", allowed: true, count: 1, ...over });
const aLog = (over: Partial<Log> = {}): Log => ({
  available: true,
  entries: [
    entry({ name: "api.example.com", address: "203.0.113.7", port: 443, count: 3, bytes_out: 1229, bytes_in: 30720 }),
    entry({ address: "198.51.100.2", port: 443, allowed: false, reason: "not_listed" }),
    entry({ kind: "dns", name: "tracker.example.net", allowed: false, reason: "name_not_listed", count: 2 }),
    entry({ name: "api.example.com", address: "203.0.113.7", port: 443, reason: "unreachable" }),
    entry({ name: "stream.example.com", address: "203.0.113.9", port: 443, count: 0, bytes_out: 2048, bytes_in: 5_242_880 }),
    entry({ kind: "dns", name: "gone.example.com", reason: "resolve_failed" }),
  ],
  // The sums go by whole hours, from the hour a day back.
  summary: { since: at(DAY + 40 * MINUTE), allowed: 12, denied: 3, bytes_out: 1229, bytes_in: 30720 },
  ...over,
});
const saved = (over: Partial<EgressSaved> = {}): EgressSaved => ({
  service_id: "ws_1", unit: "unit-1", name: "Orders", owner: "o1", account: "alice", state: "ready", requested: [], unreadable: [], pending: [],
  approved: approval("list", ["api.example.com:443"]), running: null, restart_required: false, restarted: false, ...over,
});
/** A refusal as the transport hands it on (api/platform.ts): the body, with its details, under `details`. */
const refused = (status: number, code: string, details: Record<string, unknown> = {}) => Object.assign(new Error(`${code}: in English`), { status, code, details: { error: "in English", code, details } });

// ── the page, without a browser ──────────────────────────────────────────────
const Nothing = defineComponent({ render: () => null });
const Button = defineComponent({ props: ["disabled", "loading", "size", "variant", "danger"], setup: (p, { attrs, slots }) => () => h("button", { ...attrs, disabled: p.disabled, "data-loading": p.loading }, slots.default?.()) });
const IconButton = defineComponent({ props: ["label", "disabled", "size", "tip"], setup: (p, { attrs, slots }) => () => h("button", { ...attrs, disabled: p.disabled, "aria-label": p.label }, slots.default?.()) });
const Dialog = defineComponent({
  props: ["modelValue", "title"], emits: ["update:modelValue", "opened"],
  setup: (p, { attrs, emit, slots }) => () => (p.modelValue ? h("dialog", { ...attrs, onDismiss: () => emit("update:modelValue", false), onOpened: () => emit("opened") }, [h("h2", p.title), slots.default?.(), h("footer", slots.footer?.())]) : null),
});
const STUBS: Record<string, Component> = { PgButton: Button, PgIconButton: IconButton, PgMenu: Nothing, "el-dialog": Dialog, "el-switch": Nothing, Fail: Nothing, Warning: Nothing, Key: Nothing, More: Nothing };
function mount(component: Component, file: string, props: Record<string, unknown>, panel?: WebServicesPanel): HostNode {
  const { app, root } = mountComponent(component, `./web-services/${file}`, props, configured => {
    configured.use(i18n);
    if (panel) { configured.provide(webServicesPanelKey, panel); configured.provide(serviceDialogsKey, { remove: vi.fn() } as never); }
    for (const [name, stub] of Object.entries(STUBS)) configured.component(name, stub);
    configured.component("EgressSection", clientComponent(EgressSection, "./web-services/EgressSection.vue"));
    configured.component("EgressDialog", clientComponent(EgressDialog, "./web-services/EgressDialog.vue"));
    configured.component("EgressLog", clientComponent(EgressLog, "./web-services/EgressLog.vue"));
  });
  apps.push(app);
  return root;
}
/** What is on the page to read: a comment the renderer keeps for a v-if is not. */
const shown = (node: HostNode): string => node.tag === "comment" ? "" : node.text + node.children.map(shown).join("");
const words = (node: HostNode) => shown(node).replace(/\s+/g, " ").trim();
const byId = (root: HostNode, id: string) => find(root, node => node.props["data-testid"] === id);
const has = (root: HostNode, id: string) => flat(root).some(node => node.props["data-testid"] === id);
const all = (root: HostNode, id: string) => flat(root).filter(node => node.props["data-testid"] === id);
const classes = (node: HostNode) => String(node.props.class ?? "").split(/\s+/);
/** What the part of a row with this class says, or "" where it has none. */
const part = (row: HostNode, name: string) => { const found = flat(row).find(node => node !== row && classes(node).includes(name)); return found ? words(found) : ""; };
type Focusable = HostNode & { focus: Mock; setSelectionRange: Mock };
const focusable = (node: HostNode) => Object.assign(node, { focus: vi.fn(), setSelectionRange: vi.fn() }) as Focusable;

describe("what a service may reach, in words", () => {
  it("is nothing, the list, or anywhere, the internet and local networks alike, and nothing while the main switch is off", () => {
    expect(reachOf(null, true)).toEqual({ key: "none", n: 0 });
    expect(reachOf(approval("list", ["a.example.com", "b.example.com"]), true)).toEqual({ key: "list", n: 2 });
    expect(reachOf(approval("open", []), true)).toEqual({ key: "open", n: 0 });
    // An open approval from before 2026-12-12 may carry a list of local addresses: it adds nothing now.
    expect(reachOf(approval("open", ["10.0.0.0/8"]), true)).toEqual({ key: "open", n: 0 });
    expect(reachOf(approval("list", ["a.example.com"]), false)).toEqual({ key: "switchedOff", n: 0 });
  });
  it("says the ports of this machine apart, in order, and a list of them alone as such", () => {
    expect(reachOf(approval("list", [], [9100, 9200]), true)).toEqual({ key: "hostOnly", n: 2 });
    expect(reachOf(approval("list", ["a.example.com"], [9100]), true)).toEqual({ key: "list", n: 1 });
    expect(reachOf(approval("open", [], [9100]), true)).toEqual({ key: "open", n: 0 });
    expect(reachOf(approval("list", [], [9100]), false)).toEqual({ key: "switchedOff", n: 0 });
    expect(hostPortsOf(approval("open", [], [9200, 22, 9100]), true)).toEqual([22, 9100, 9200]);
    // None while the switch is off, without an approval, or from a server before.
    expect([hostPortsOf(approval("list", [], [9100]), false), hostPortsOf(null, true), hostPortsOf(approval("list", ["a.example.com"]), true)]).toEqual([[], [], []]);
  });
  it("marks each request as approved, waiting, or unreadable", () => {
    expect(requestMarks({ requested: ["a:443", "b", "http://c"], unreadable: ["http://c"], pending: ["b", "http://c"] })).toEqual([
      { text: "a:443", mark: "approved" }, { text: "b", mark: "pending" }, { text: "http://c", mark: "unreadable" },
    ]);
    expect(readableRequests(["a:443", "http://c", " "], ["http://c"])).toEqual(["a:443"]);
  });
  it("counts a service as running while it runs or is on its way", () => {
    expect(["ready", "degraded", "starting", "reconciling"].every(serviceUp)).toBe(true);
    expect(["stopped", "failed", "stopping", "deleting", "expired", ""].some(serviceUp)).toBe(false);
  });
  it("puts names that are code where each language's sentence has them", () => {
    expect(codeParts("在 \u0000 里写上，比如 \u0001。", { "\u0000": "network.egress", "\u0001": "api.example.com:443" })).toEqual([
      { text: "在 ", code: false }, { text: "network.egress", code: true }, { text: " 里写上，比如 ", code: false }, { text: "api.example.com:443", code: true }, { text: "。", code: false },
    ]);
    expect(codeParts("\u0001 なら \u0000", { "\u0000": "F", "\u0001": "E" }).map(one => one.text)).toEqual(["E", " なら ", "F"]);
  });
});

describe("the list as it is typed", () => {
  it("is a line an entry, blank lines left out, each knowing its line", () => {
    expect(entriesOf("a.example.com\n\n  b.example.com:443 \n")).toEqual({ entries: ["a.example.com", "b.example.com:443"], lines: [1, 3] });
  });
  it("takes what is asked for under what is there, each once whatever its case", () => {
    expect(withRequests("API.example.com:443\n\n", ["api.example.com:443", "pay.example.com", "pay.example.com"])).toBe("API.example.com:443\npay.example.com");
    expect(withRequests("", ["a", "b"])).toBe("a\nb");
    expect(withRequests("a", ["A"])).toBe("a");
  });
  it("starts from the approval, or from what is asked for on a list, with the ports of this machine approved and none else", () => {
    expect(draftOf(approval("open", ["10.1.2.3"]), ["x"])).toEqual({ mode: "open", text: "10.1.2.3", ports: "" });
    expect(draftOf(approval("list", ["a.example.com"], [9200, 9100]), ["x"])).toEqual({ mode: "list", text: "a.example.com", ports: "9100\n9200" });
    expect(draftOf(null, ["x", "y"])).toEqual({ mode: "list", text: "x\ny", ports: "" });
  });
  it("says apart what a refusal names of the ports of this machine and of the list", () => {
    const problems = [{ line: 2, code: "ENTRY_HOST_NAME", message: "m" }, { line: 1, code: "HOST_PORT_PLATFORM", message: "m", field: "host_ports" }, { line: 0, code: "TOO_MANY_ENTRIES", message: "m" }, { line: 0, code: "TOO_MANY_HOST_PORTS", message: "m", field: "host_ports" }];
    expect(problemsFor(problems, "list").map(one => one.code)).toEqual(["ENTRY_HOST_NAME", "TOO_MANY_ENTRIES"]);
    expect(problemsFor(problems, "host_ports").map(one => one.code)).toEqual(["HOST_PORT_PLATFORM", "TOO_MANY_HOST_PORTS"]);
  });
  it("shows a refused entry on the line of the text it came from, until that line is changed", () => {
    const sent = entriesOf("ok.example.com\n\nhttps://x.example.com/a\n10.1.2.3/24");
    const lines = problemsOnLines([
      { line: 2, code: "ENTRY_SCHEME", message: "m", suggestion: "x.example.com:443" },
      { line: 3, code: "ENTRY_NOT_CANONICAL", message: "m", suggestion: " 10.1.2.0/24 " },
      { line: 0, code: "TOO_MANY_ENTRIES", message: "m" },
    ], sent);
    expect(lines.map(one => [one.line, one.text, one.suggestion])).toEqual([[3, "https://x.example.com/a", "x.example.com:443"], [4, "10.1.2.3/24", "10.1.2.0/24"], [0, "", ""]]);
    const fixed = replaceLine("ok.example.com\n\nhttps://x.example.com/a\n10.1.2.3/24", 3, "x.example.com:443");
    expect(fixed).toBe("ok.example.com\n\nx.example.com:443\n10.1.2.3/24");
    expect(problemsStill(lines, fixed, false).map(one => one.code)).toEqual(["ENTRY_NOT_CANONICAL"]);
    expect(problemsStill(lines, fixed, true).map(one => one.code)).toEqual(["ENTRY_NOT_CANONICAL", "TOO_MANY_ENTRIES"]);
    expect(lineRange(fixed, 3)).toEqual([16, 33]);
    expect(lineRange(fixed, 0)).toEqual([fixed.length, fixed.length]);
  });
  it("reads the lines a refusal names, and nothing from another refusal", () => {
    const problem = { line: 1, text: "*", code: "ENTRY_WILDCARD", message: "only in front" };
    expect(egressProblems(refused(422, "EGRESS_INVALID", { problems: [problem, { nonsense: true }] }))).toEqual([problem]);
    expect(egressProblems(refused(409, "FEATURE_UNAVAILABLE"))).toBeNull();
  });
});

describe("连到外面 on a service's 配置", () => {
  const item = () => unitItem(aUnit());
  const section = (view: EgressView, extra: Record<string, unknown> = {}) => mount(EgressSection, "EgressSection.vue", { item: item(), view, runs: true, busy: false, ...extra });
  const panelOf = () => ({ unitBusy: ref({}), restart: vi.fn(async () => true), loadSoon: vi.fn(), agentName: ref("代码讲解") }) as unknown as WebServicesPanel;

  it("is under the variables where the server says what it may reach, and not there from a server before that", async () => {
    host.config.mockResolvedValue(configOf());
    const old = mount(ConfigTab, "ConfigTab.vue", { item: item() }, panelOf());
    await flush();
    expect(words(old)).toContain("环境变量");
    expect(has(old, "web-service-config-reach")).toBe(false);

    host.config.mockResolvedValue(configOf({ egress: aView({ restart_required: true, approved: approval("list", ["api.example.com:443"]) }) }));
    const panel = panelOf();
    const root = mount(ConfigTab, "ConfigTab.vue", { item: item() }, panel);
    await flush();
    const blocks = find(root, node => node.props.class === "scroll").children.filter(node => node.tag !== "comment");
    const at = blocks.findIndex(node => node.props["data-testid"] === "web-service-config-reach");
    expect(at).toBeGreaterThan(0);
    expect(words(blocks[at - 1]!)).toContain("环境变量");
    // Its restart is the page's own.
    await click(byId(root, "web-service-reach-restart"));
    expect(panel.restart).toHaveBeenCalledWith("unit-1");
  });

  it("is not there where the platform cannot reach outside and nothing is asked for", () => {
    expect(has(section(aView({ available: false })), "web-service-config-reach")).toBe(false);
  });

  it("says first what it may reach now, with an icon, and who approved it", () => {
    const status = (view: EgressView) => words(byId(section(view), "web-service-reach-status"));
    expect(status(aView())).toBe("不能连外部地址");
    expect(status(aView({ approved: approval("list", ["api.example.com:443", "10.20.0.0/16:5432"]) }))).toBe("只能连名单里的 2 个地址");
    expect(status(aView({ approved: approval("open", []) }))).toBe("能连外网和局域网");
    // An open approval from before may carry a list: it adds nothing now, and is neither counted nor shown.
    const old = section(aView({ approved: approval("open", ["10.20.1.5:6000-6010"]) }));
    expect(words(byId(old, "web-service-reach-status"))).toBe("能连外网和局域网");
    expect(has(old, "web-service-reach-approved")).toBe(false);
    expect(status(aView({ enabled: false, approved: approval("list", ["api.example.com:443"]) }))).toBe("管理员关着总开关，现在不能连外部地址");
    const root = section(aView({ approved: approval("list", ["api.example.com:443", "*.example.org"]) }));
    expect(flat(byId(root, "web-service-reach-status")).some(node => node.tag === "svg")).toBe(true);
    expect(words(root)).toContain(`admin ${formatDay(Date.parse(at(2 * DAY)), NOW, "zh-CN")}批准`);
    expect(flat(byId(root, "web-service-reach-approved")).filter(node => node.tag === "li").map(words)).toEqual(["api.example.com:443", "*.example.org"]);
    expect(byId(root, "web-service-reach-approved").props["aria-label"]).toBe("批准的名单");
  });

  it("says the ports of this machine it may reach, and that whatever listens on them there is open to it", () => {
    const host = (view: EgressView) => { const root = section(view); return has(root, "web-service-reach-host") ? words(byId(root, "web-service-reach-host")) : ""; };
    const note = "本机在这些端口上的服务都会对它敞开，不只是你想让它连的那一个。";
    const listed = section(aView({ approved: approval("list", ["api.example.com:443"], [9200, 9100]) }));
    expect(words(byId(listed, "web-service-reach-status"))).toBe("只能连名单里的 1 个地址");
    expect(words(byId(listed, "web-service-reach-host"))).toBe(`能连本机 2 个端口：9100、9200${note}`);
    // The list says only the list.
    expect(flat(byId(listed, "web-service-reach-approved")).filter(node => node.tag === "li").map(words)).toEqual(["api.example.com:443"]);
    expect(host(aView({ approved: approval("open", [], [5432]) }))).toBe(`能连本机 1 个端口：5432${note}`);
    const alone = section(aView({ approved: approval("list", [], [9100]) }));
    expect([words(byId(alone, "web-service-reach-status")), has(alone, "web-service-reach-approved")]).toEqual(["只能连本机的端口", false]);
    expect(words(byId(alone, "web-service-reach-host"))).toBe(`能连本机 1 个端口：9100${note}`);
    // Nothing of them while the switch is off, nor where none are approved.
    expect([host(aView({ enabled: false, approved: approval("list", [], [9100]) })), host(aView({ approved: approval("list", ["api.example.com:443"]) })), host(aView())]).toEqual(["", "", ""]);
  });

  it("marks each address the manifest asks for", () => {
    const root = section(aView({
      requested: ["api.example.com:443", "pay.example.com", "https://x.example.com"], unreadable: ["https://x.example.com"], pending: ["pay.example.com", "https://x.example.com"],
      approved: approval("list", ["api.example.com:443"]),
    }));
    const rows = flat(byId(root, "web-service-reach-requested")).filter(node => node.tag === "li");
    expect(rows.map(row => [part(row, "entry"), part(row, "tag")])).toEqual([["api.example.com:443", "已批准"], ["pay.example.com", "等管理员批准"], ["https://x.example.com", "写法不对"]]);
  });

  it("tells its owner how to ask, and gives only an administrator the dialog", () => {
    const owner = section(aView());
    expect(has(owner, "web-service-reach-edit")).toBe(false);
    const how = byId(owner, "web-service-reach-how");
    expect(words(how)).toBe("要连外部地址，在清单 pogo-web.json 的 network.egress 里写上，比如 api.example.com:443；管理员批准以后生效。");
    expect(flat(how).filter(node => node.tag === "code").map(words)).toEqual(["network.egress", "api.example.com:443"]);
    const admin = section(aView({ can_approve: true }));
    expect(words(byId(admin, "web-service-reach-edit"))).toBe("批准…");
    expect(has(admin, "web-service-reach-how")).toBe(false);
    expect(words(byId(section(aView({ can_approve: true, approved: approval("open", []) })), "web-service-reach-edit"))).toBe("修改…");
    // One that never ran has no service to approve for, nor a log.
    const never = section(aView({ service_id: "", can_approve: true, requested: ["api.example.com:443"], pending: ["api.example.com:443"] }));
    expect([has(never, "web-service-reach-edit"), has(never, "web-service-reach-log-toggle"), has(never, "web-service-reach-requested")]).toEqual([false, false, true]);
  });

  it("says only that the platform cannot, beside what is asked for", () => {
    const root = section(aView({ available: false, can_approve: true, requested: ["api.example.com:443", "bad entry"], unreadable: ["bad entry"], pending: ["api.example.com:443", "bad entry"] }));
    expect(words(byId(root, "web-service-reach-unsupported"))).toBe("这里的平台还不支持连到外面。");
    const rows = flat(byId(root, "web-service-reach-requested")).filter(node => node.tag === "li");
    expect(rows.map(row => [part(row, "entry"), part(row, "tag")])).toEqual([["api.example.com:443", ""], ["bad entry", "写法不对"]]);
    for (const id of ["web-service-reach-status", "web-service-reach-edit", "web-service-reach-how", "web-service-reach-log-toggle"]) expect(has(root, id), id).toBe(false);
  });

  it("says when what is approved takes effect, with a restart where it runs", async () => {
    const restart = vi.fn();
    const root = section(aView({ restart_required: true, approved: approval("list", ["api.example.com:443"]) }), { onRestart: restart });
    expect(words(byId(root, "web-service-reach-restart-needed"))).toBe("重启后生效现在重启");
    await click(byId(root, "web-service-reach-restart"));
    expect(restart).toHaveBeenCalledOnce();
    expect(byId(section(aView({ restart_required: true }), { busy: true }), "web-service-reach-restart").props.disabled).toBe(true);
    const stopped = section(aView({ restart_required: true }), { runs: false });
    expect(words(byId(stopped, "web-service-reach-restart-needed"))).toBe("下次启动时生效");
    expect(has(stopped, "web-service-reach-restart")).toBe(false);
    expect(has(section(aView()), "web-service-reach-restart-needed")).toBe(false);
  });

  it("reads what it reached only once that is opened", async () => {
    host.unitLog.mockResolvedValue(aLog());
    const root = section(aView({ approved: approval("list", ["api.example.com:443"]) }));
    await flush();
    const toggle = () => byId(root, "web-service-reach-log-toggle");
    expect(words(toggle())).toBe("最近的连接记录");
    expect([toggle().props["aria-expanded"], has(root, "web-service-reach-log"), host.unitLog.mock.calls.length]).toEqual([false, false, 0]);
    await click(toggle());
    expect(host.unitLog).toHaveBeenCalledTimes(1);
    expect(host.unitLog.mock.calls[0]![0]).toBe("unit-1");
    expect(toggle().props["aria-expanded"]).toBe(true);
    expect(toggle().props["aria-controls"]).toBe(byId(root, "web-service-reach-log").parent!.props.id);
    expect(all(root, "web-service-reach-log-row")).toHaveLength(6);
    await click(toggle());
    expect(has(root, "web-service-reach-log")).toBe(false);
  });

  it("opens the dialog with what is approved and asked for, and reads the page again once it is saved", async () => {
    host.config.mockResolvedValue(configOf({ egress: aView({ can_approve: true, requested: ["api.example.com:443"], pending: ["api.example.com:443"] }) }));
    const panel = panelOf();
    const root = mount(ConfigTab, "ConfigTab.vue", { item: item() }, panel);
    await flush();
    expect(has(root, "web-service-reach-dialog")).toBe(false);
    await click(byId(root, "web-service-reach-edit"));
    expect(words(find(byId(root, "web-service-reach-dialog"), node => node.tag === "h2"))).toBe("连到外面：Orders");
    expect(byId(root, "web-service-reach-entries").props.value).toBe("api.example.com:443");
    host.setService.mockResolvedValue(saved({ restarted: true }));
    await click(byId(root, "web-service-reach-save"));
    expect(host.setService).toHaveBeenCalledWith("ws_1", { mode: "list", entries: ["api.example.com:443"], host_ports: [], restart: true });
    expect(has(root, "web-service-reach-dialog")).toBe(false);
    expect(host.config).toHaveBeenCalledTimes(2);
    expect(panel.loadSoon).toHaveBeenCalled();
  });
});

describe("the dialog an administrator decides in", () => {
  const target = (over: Partial<EgressTarget> = {}): EgressTarget => ({
    service_id: "ws_1", name: "Orders", running: true, requested: ["api.example.com:443", "pay.example.com", "https://x.example.com"], unreadable: ["https://x.example.com"], approved: null, ...over,
  });
  function dialog(of: EgressTarget | null = target()) {
    const props = reactive({ target: of, onClose: vi.fn(), onSaved: vi.fn() });
    return { root: mount(EgressDialog, "EgressDialog.vue", props), props };
  }
  const entries = (root: HostNode) => byId(root, "web-service-reach-entries");
  const choose = async (root: HostNode, mode: string) => { (byId(root, `web-service-reach-mode-${mode}`).props.onChange as () => void)(); await flush(); };
  const checked = (root: HostNode) => ["off", "list", "open"].filter(mode => byId(root, `web-service-reach-mode-${mode}`).props.checked);

  it("is not there until it is asked for", () => {
    expect(has(dialog(null).root, "web-service-reach-dialog")).toBe(false);
  });

  it("starts from what is asked for where nothing is approved, and from the approval where there is one", async () => {
    const { root } = dialog();
    expect(words(find(root, node => node.tag === "h2"))).toBe("连到外面：Orders");
    expect(checked(root)).toEqual(["list"]);
    // What cannot be read is not put on the list.
    expect(entries(root).props.value).toBe("api.example.com:443\npay.example.com");
    expect(byId(root, "web-service-reach-fill").props.disabled).toBe(true);
    expect(words(byId(root, "web-service-reach-examples"))).toContain("*.example.com:443这个域名和它所有的子域名");

    const listed = dialog(target({ approved: approval("list", ["10.20.1.5:6000-6010"]) })).root;
    expect(checked(listed)).toEqual(["list"]);
    expect(entries(listed).props.value).toBe("10.20.1.5:6000-6010");
    await click(byId(listed, "web-service-reach-fill"));
    expect(entries(listed).props.value).toBe("10.20.1.5:6000-6010\napi.example.com:443\npay.example.com");
    expect(byId(listed, "web-service-reach-fill").props.disabled).toBe(true);
  });

  it("asks for no list where it may reach anywhere, and keeps what was typed for a list chosen again", async () => {
    const choice = (root: HostNode, mode: string) => words(find(root, node => node.tag === "label" && flat(node).includes(byId(root, `web-service-reach-mode-${mode}`))));
    // An open approval from before may carry a list of local addresses.
    const { root } = dialog(target({ approved: approval("open", ["10.20.1.5:6000-6010"]) }));
    expect(checked(root)).toEqual(["open"]);
    expect(choice(root, "open")).toBe("能连外网和局域网公网和局域网里的地址都能连。");
    expect(words(byId(root, "web-service-reach-open-note"))).toBe("选了这一项，服务能连公网和局域网里的任何地址，不用写名单。本机（运行 Pogo 的这台机器）、平台内部和云元数据的地址仍然一律不许连；本机的端口要在下面一个一个写。");
    for (const id of ["web-service-reach-entries", "web-service-reach-fill", "web-service-reach-examples", "web-service-reach-problems"]) expect(has(root, id), id).toBe(false);
    // The one field there is the ports of this machine, which open may have too.
    expect(flat(root).filter(node => node.tag === "textarea").map(node => node.props["data-testid"])).toEqual(["web-service-reach-ports"]);
    await choose(root, "list");
    expect([has(root, "web-service-reach-open-note"), entries(root).props.value, entries(root).props.disabled]).toEqual([false, "10.20.1.5:6000-6010", false]);
    await input(entries(root), "10.20.1.5:6000-6010\nnas.corp:9100");
    await choose(root, "open");
    expect(has(root, "web-service-reach-entries")).toBe(false);
    await choose(root, "list");
    expect(entries(root).props.value).toBe("10.20.1.5:6000-6010\nnas.corp:9100");
  });

  it("sends no list where it may reach anywhere", async () => {
    host.setService.mockResolvedValue(saved({ approved: approval("open", []) }));
    const old = dialog(target({ approved: approval("open", ["10.20.1.5:6000-6010"]) }));
    await click(byId(old.root, "web-service-reach-save"));
    expect(host.setService).toHaveBeenLastCalledWith("ws_1", { mode: "open", entries: [], host_ports: [], restart: true });
    const { root } = dialog(target({ approved: approval("list", ["api.example.com:443"]) }));
    await choose(root, "open");
    await click(byId(root, "web-service-reach-save"));
    expect(host.setService).toHaveBeenLastCalledWith("ws_1", { mode: "open", entries: [], host_ports: [], restart: true });
    expect(host.setService).toHaveBeenCalledTimes(2);
  });

  it("has the ports of this machine under the list and under anywhere, none by default, and says what they open", async () => {
    const ports = (root: HostNode) => byId(root, "web-service-reach-ports");
    const { root } = dialog();
    expect([ports(root).props.value, ports(root).props.disabled, has(root, "web-service-reach-ports-note")]).toEqual(["", false, false]);
    const label = find(root, node => node.tag === "label" && node.props.for === ports(root).props.id);
    expect(words(label)).toBe("可连的本机端口");
    const hint = find(root, node => node.props.id === String(ports(root).props["aria-describedby"]).split(" ")[0]);
    expect(words(hint)).toBe("一行一个端口，最多 16 个。服务用本机的 IP 地址连这些端口（localhost、host.docker.internal 都不行）。平台的端口（19770、19771、2375、2376）一律不许连。");
    await input(ports(root), "9100\n");
    expect(words(byId(root, "web-service-reach-ports-note"))).toBe("本机在这些端口上的服务都会对它敞开，不只是你想让它连的那一个。");
    expect(String(ports(root).props["aria-describedby"]).split(" ")).toContain(byId(root, "web-service-reach-ports-note").props.id);
    // Open has them too; nothing has none, and keeps what was typed for later.
    await choose(root, "open");
    expect([has(root, "web-service-reach-ports-note"), ports(root).props.disabled]).toEqual([true, false]);
    await choose(root, "off");
    expect([has(root, "web-service-reach-ports-note"), ports(root).props.disabled, ports(root).props.value]).toEqual([false, true, "9100\n"]);
    // An approval's ports, a line each, in order.
    expect(ports(dialog(target({ approved: approval("open", [], [9200, 9100]) })).root).props.value).toBe("9100\n9200");
  });

  it("sends the ports a line each under the list and under anywhere, and none where it reaches nothing", async () => {
    host.setService.mockResolvedValue(saved());
    const { root } = dialog(target({ approved: approval("list", ["api.example.com:443"], [9100]) }));
    await input(byId(root, "web-service-reach-ports"), "9100\n\n 9200 \n");
    await click(byId(root, "web-service-reach-save"));
    expect(host.setService).toHaveBeenLastCalledWith("ws_1", { mode: "list", entries: ["api.example.com:443"], host_ports: ["9100", "9200"], restart: true });
    const open = dialog(target({ approved: approval("open", [], [9100]) })).root;
    await click(byId(open, "web-service-reach-save"));
    expect(host.setService).toHaveBeenLastCalledWith("ws_1", { mode: "open", entries: [], host_ports: ["9100"], restart: true });
    await choose(open, "off");
    await click(byId(open, "web-service-reach-save"));
    expect(host.setService).toHaveBeenLastCalledWith("ws_1", { mode: "off", entries: [], host_ports: [], restart: true });
  });

  it("says under the ports what is wrong on which line, the platform's ports named, apart from the list", async () => {
    host.setService.mockRejectedValue(refused(422, "EGRESS_INVALID", { problems: [
      { line: 2, text: "pogo-host.invalid:9100", code: "ENTRY_HOST_NAME", message: "m" },
      { line: 2, text: "nine", code: "HOST_PORT_INVALID", message: "m", field: "host_ports" },
      { line: 3, text: "9100-9200", code: "HOST_PORT_RANGE", message: "m", field: "host_ports" },
      { line: 4, text: "0", code: "HOST_PORT_OUT_OF_RANGE", message: "m", field: "host_ports" },
      { line: 5, text: "19770", code: "HOST_PORT_PLATFORM", message: "m", field: "host_ports" },
      { line: 0, code: "TOO_MANY_HOST_PORTS", message: "m", field: "host_ports" },
    ] }));
    const { root } = dialog(target({ requested: [], unreadable: [] }));
    const area = focusable(byId(root, "web-service-reach-entries")), ports = focusable(byId(root, "web-service-reach-ports"));
    await input(area, "api.example.com:443\npogo-host.invalid:9100");
    await input(ports, "9100\n\nnine\n9100-9200\n0\n19770");
    await click(byId(root, "web-service-reach-save"));
    expect(host.setService).toHaveBeenLastCalledWith("ws_1", expect.objectContaining({ host_ports: ["9100", "nine", "9100-9200", "0", "19770"] }));
    expect(all(root, "web-service-reach-problem").map(row => [part(row, "where"), part(row, "why")])).toEqual([["第 2 行 pogo-host.invalid:9100：", "这个名字代表本机：本机的端口写在下面的“可连的本机端口”里"]]);
    const listed = byId(root, "web-service-reach-port-problems");
    expect([listed.props.role, words(find(listed, node => classes(node).includes("problems-head")))]).toEqual(["alert", "本机端口里有 5 处要改"]);
    // The lines are the field's: the blank one is counted.
    expect(all(root, "web-service-reach-port-problem").map(row => [part(row, "where"), part(row, "why")])).toEqual([
      ["第 3 行 nine：", "一行写一个端口号，比如 9100"], ["第 4 行 9100-9200：", "一个一个写，不能写范围"], ["第 5 行 0：", "端口是 1 到 65535 的数"],
      ["第 6 行 19770：", "平台的端口（19770、19771、2375、2376）一律不许连"], ["", "最多 16 个"],
    ]);
    const uid = String(ports.props.id).replace(/-ports$/, "");
    expect([ports.props["aria-invalid"], listed.props.id, String(ports.props["aria-describedby"]).split(" ")]).toEqual(["true", `${uid}-port-problems`, [`${uid}-ports-hint`, `${uid}-port-problems`, `${uid}-ports-note`]]);
    // The caret is on the first line of the list that is refused.
    expect(area.setSelectionRange).toHaveBeenLastCalledWith(20, 42);
    // A changed line of the ports takes back what was said of it; what was said of the whole goes with any change of them.
    await input(ports, "9100\n\n9300\n9100-9200\n0\n19770");
    expect(all(root, "web-service-reach-port-problem").map(row => part(row, "where"))).toEqual(["第 4 行 9100-9200：", "第 5 行 0：", "第 6 行 19770："]);

    // Where only the ports are refused, the caret goes there.
    host.setService.mockRejectedValue(refused(422, "EGRESS_INVALID", { problems: [{ line: 1, text: "19771", code: "HOST_PORT_PLATFORM", message: "m", field: "host_ports" }] }));
    const alone = dialog(target({ requested: [], unreadable: [] })).root;
    const field = focusable(byId(alone, "web-service-reach-ports"));
    await input(field, "19771");
    await click(byId(alone, "web-service-reach-save"));
    expect([field.focus.mock.calls.length > 0, has(alone, "web-service-reach-problems")]).toEqual([true, false]);
    expect(field.setSelectionRange).toHaveBeenLastCalledWith(0, 5);
  });

  it("takes the list away where it may reach nothing, and brings it back with what is asked for", async () => {
    const { root } = dialog(target({ approved: approval("list", ["API.example.com:443"]) }));
    expect(has(root, "web-service-reach-open-note")).toBe(false);
    await choose(root, "off");
    expect([checked(root), entries(root).props.disabled]).toEqual([["off"], true]);
    await click(byId(root, "web-service-reach-fill"));
    expect([checked(root), entries(root).props.disabled, entries(root).props.value]).toEqual([["list"], false, "API.example.com:443\npay.example.com"]);
  });

  it("sends a line an entry, and restarts the service where it runs and that is left ticked", async () => {
    host.setService.mockResolvedValue(saved({ restarted: true }));
    const { root, props } = dialog();
    await input(entries(root), "api.example.com:443\n\n  pay.example.com  \n");
    await click(byId(root, "web-service-reach-save"));
    expect(host.setService).toHaveBeenCalledWith("ws_1", { mode: "list", entries: ["api.example.com:443", "pay.example.com"], host_ports: [], restart: true });
    expect(host.toast).toHaveBeenCalledWith("已保存，正在重启");
    expect(props.onSaved).toHaveBeenCalledWith(expect.objectContaining({ service_id: "ws_1", restarted: true }));
    expect(props.onClose).toHaveBeenCalledOnce();

    host.setService.mockResolvedValue(saved());
    const later = dialog();
    (byId(later.root, "web-service-reach-restart").props.onChange as (event: unknown) => void)({ target: { checked: false } });
    await flush();
    expect(words(later.root)).toContain("不重启的话，下次启动时生效。");
    await choose(later.root, "off");
    await click(byId(later.root, "web-service-reach-save"));
    expect(host.setService).toHaveBeenLastCalledWith("ws_1", { mode: "off", entries: [], host_ports: [], restart: false });
    expect(host.toast).toHaveBeenLastCalledWith("已保存");

    // One that does not run is not offered a restart, and none is asked for.
    const stopped = dialog(target({ running: false }));
    expect(has(stopped.root, "web-service-reach-restart")).toBe(false);
    await click(byId(stopped.root, "web-service-reach-save"));
    expect(host.setService).toHaveBeenLastCalledWith("ws_1", expect.objectContaining({ restart: false }));

    host.setService.mockResolvedValue(saved({ restart_error: { code: "SETTINGS_RESTART_FAILED", message: "no" } }));
    await click(byId(dialog().root, "web-service-reach-save"));
    expect(host.toast).toHaveBeenLastCalledWith("存好了，但没有重启：no", { tone: "error" });
  });

  it("says under the list what is wrong on which line, and puts the way to write it in its place", async () => {
    host.setService.mockRejectedValue(refused(422, "EGRESS_INVALID", { problems: [
      { line: 2, text: "https://api.example.com/v1", code: "ENTRY_SCHEME", message: "write the name and the port", suggestion: "api.example.com:443" },
      { line: 3, text: "10.1.2.3/24", code: "ENTRY_NOT_CANONICAL", message: "host bits", suggestion: "10.1.2.0/24" },
      { line: 4, text: "x", code: "ENTRY_SOMETHING_NEW", message: "Something the page has no words for" },
    ] }));
    const { root, props } = dialog(target({ requested: [], unreadable: [] }));
    const area = focusable(entries(root));
    await input(area, "pay.example.com\n\nhttps://api.example.com/v1\n10.1.2.3/24\nx");
    await click(byId(root, "web-service-reach-save"));
    expect(props.onClose).not.toHaveBeenCalled();
    const problems = byId(root, "web-service-reach-problems");
    expect(problems.props.role).toBe("alert");
    expect(words(find(problems, node => classes(node).includes("problems-head")))).toBe("名单里有 3 处要改");
    // The lines are the text's: the blank one is counted.
    expect(all(root, "web-service-reach-problem").map(row => [part(row, "where"), part(row, "why"), part(row, "suggest")])).toEqual([
      ["第 3 行 https://api.example.com/v1：", "不要带 https:// 和路径，只写域名和端口", "建议写成api.example.com:443"],
      ["第 4 行 10.1.2.3/24：", "网段写得不规范", "建议写成10.1.2.0/24"],
      ["第 5 行 x：", "Something the page has no words for", ""],
    ]);
    expect(area.props["aria-invalid"]).toBe("true");
    expect(area.props["aria-describedby"]).toBe(`${area.props.id}`.replace("-entries", "-hint") + " " + problems.props.id);
    // The caret is on the first of them.
    expect(area.focus).toHaveBeenCalled();
    expect(area.setSelectionRange).toHaveBeenLastCalledWith(17, 43);

    const suggestion = all(root, "web-service-reach-suggestion")[0]!;
    expect(suggestion.props["aria-label"]).toBe("换成 api.example.com:443");
    await click(suggestion);
    expect(area.props.value).toBe("pay.example.com\n\napi.example.com:443\n10.1.2.3/24\nx");
    expect(all(root, "web-service-reach-problem")).toHaveLength(2);
    expect(area.setSelectionRange).toHaveBeenLastCalledWith(17, 36);
    // Changing a line by hand is as good.
    await input(area, "pay.example.com\n\napi.example.com:443\n10.1.2.0/24\nx");
    expect(all(root, "web-service-reach-problem").map(row => part(row, "why"))).toEqual(["Something the page has no words for"]);
  });

  it("says what is wrong with the list as a whole until it is changed, and other refusals as they are", async () => {
    host.setService.mockRejectedValue(refused(422, "EGRESS_INVALID", { problems: [{ line: 0, code: "LIST_EMPTY", message: "empty" }] }));
    const { root } = dialog(target({ requested: [], unreadable: [] }));
    await click(byId(root, "web-service-reach-save"));
    expect(all(root, "web-service-reach-problem").map(words)).toEqual(["名单是空的：至少写一条或一个本机端口，或者选“不能连外部地址”"]);
    await input(entries(root), "api.example.com:443");
    expect(has(root, "web-service-reach-problems")).toBe(false);

    host.setService.mockRejectedValue(refused(409, "FEATURE_UNAVAILABLE"));
    await click(byId(root, "web-service-reach-save"));
    expect(words(byId(root, "web-service-reach-error"))).toBe(i18n.global.t("webServicePanel.reason.olderPlatform"));
    expect(byId(root, "web-service-reach-error").props.role).toBe("alert");
  });

  it("says what open reaches in every language, nothing left unsaid or unfilled", async () => {
    for (const locale of ["zh-TW", "en", "ja", "ko", "de", "fr", "es"] as const) {
      await setLocale(locale);
      const { root } = dialog(target({ approved: approval("open", ["10.20.1.5:6000-6010"]) }));
      expect(words(byId(root, "web-service-reach-open-note")), locale).not.toBe("");
      expect(words(root), locale).not.toMatch(/webServicePanel\.|\{\w+\}| \| /);
      const status = words(byId(mount(EgressSection, "EgressSection.vue", { item: unitItem(aUnit()), view: aView({ approved: approval("open", ["10.20.1.5:6000-6010"]) }), runs: true, busy: false }), "web-service-reach-status"));
      expect(status, locale).toBe(i18n.global.t("webServicePanel.reach.open"));
      expect(status, locale).not.toMatch(/webServicePanel\.|\{\w+\}|\d/);
    }
    expect(i18n.global.t("webServicePanel.reach.open", {}, { locale: "en" })).toBe("Can reach the internet and local networks");
  });

  it("says the ports of this machine in every language, nothing left unsaid or unfilled", async () => {
    host.setService.mockRejectedValue(refused(422, "EGRESS_INVALID", { problems: [
      { line: 1, text: "pogo-host.invalid", code: "ENTRY_HOST_NAME", message: "m" }, { line: 0, code: "TOO_MANY_ENTRIES", message: "m" }, { line: 0, code: "LIST_EMPTY", message: "m" },
      ...["HOST_PORT_INVALID", "HOST_PORT_RANGE", "HOST_PORT_OUT_OF_RANGE", "HOST_PORT_PLATFORM"].map((code, index) => ({ line: index + 1, text: String(index), code, message: "m", field: "host_ports" })),
      { line: 0, code: "TOO_MANY_HOST_PORTS", message: "m", field: "host_ports" },
    ] }));
    for (const locale of ["zh-TW", "en", "ja", "ko", "de", "fr", "es"] as const) {
      await setLocale(locale);
      const { root } = dialog(target({ requested: [], unreadable: [], approved: approval("open", [], [9100, 9200]) }));
      await choose(root, "list");
      await click(byId(root, "web-service-reach-save"));
      expect(all(root, "web-service-reach-port-problem"), locale).toHaveLength(5);
      expect(words(root), locale).not.toMatch(/webServicePanel\.|\{\w+\}| \| /);
      expect(words(root), locale).toContain("19770");
      for (const view of [aView({ approved: approval("list", ["a.example.com"], [9100, 9200]) }), aView({ approved: approval("list", [], [9100]) })]) {
        const page = words(mount(EgressSection, "EgressSection.vue", { item: unitItem(aUnit()), view, runs: true, busy: false }));
        expect(page, locale).not.toMatch(/webServicePanel\.|\{\w+\}| \| /);
        expect(page, locale).toContain("9100");
      }
    }
    expect([1, 2].map(n => i18n.global.t("webServicePanel.reach.hostPorts", { n, ports: "9100" }, { plural: n, locale: "en" }))).toEqual(["Can reach 1 port of this machine: 9100", "Can reach 2 ports of this machine: 9100"]);
  });

  it("can be used from the keyboard: focus on the choice made, Ctrl+Enter saves, and Esc closes unless it is saving", async () => {
    const { root, props } = dialog();
    const list = focusable(byId(root, "web-service-reach-mode-list"));
    const dialogNode = () => byId(root, "web-service-reach-dialog");
    (dialogNode().props.onOpened as () => void)();
    expect(list.focus).toHaveBeenCalled();
    expect(find(root, node => node.props.role === "radiogroup").props["aria-label"]).toBe("能连到哪里");
    expect(flat(root).filter(node => node.props.type === "radio").map(node => node.props.name)).toEqual(Array(3).fill(list.props.name));
    const label = find(root, node => node.tag === "label" && node.props.for === entries(root).props.id);
    expect(words(label)).toBe("名单");
    expect(dialogNode().props["close-on-press-escape"]).toBe(true);

    const pending = deferred<EgressSaved>();
    host.setService.mockReturnValue(pending.promise);
    const key = (over: Record<string, unknown>) => { const event = { key: "Enter", ctrlKey: false, metaKey: false, isComposing: false, preventDefault: vi.fn(), ...over }; (entries(root).props.onKeydown as (e: unknown) => void)(event); return event; };
    expect(key({}).preventDefault).not.toHaveBeenCalled();
    expect(host.setService).not.toHaveBeenCalled();
    expect(key({ metaKey: true }).preventDefault).toHaveBeenCalled();
    await flush();
    expect(host.setService).toHaveBeenCalledTimes(1);
    // While it saves, nothing closes it and nothing is changed under it.
    expect(dialogNode().props["close-on-press-escape"]).toBe(false);
    expect(entries(root).props.disabled).toBe(true);
    (dialogNode().props.onDismiss as () => void)();
    await flush();
    expect(props.onClose).not.toHaveBeenCalled();
    pending.resolve(saved());
    await flush();
    expect(props.onClose).toHaveBeenCalledOnce();
  });
});

describe("what a service reached lately", () => {
  const log = (read: () => Promise<Log>) => mount(EgressLog, "EgressLog.vue", { read });

  it("adds up the last day, then a line a minute and a target, newest first", async () => {
    const root = log(async () => aLog());
    expect(words(root)).toBe("正在加载…");
    await flush();
    expect(words(byId(root, "web-service-reach-log-summary"))).toBe("最近 24 小时：允许 12 次，拦下 3 次；发出 1.2 KB，收到 30 KB");
    const rows = all(root, "web-service-reach-log-row");
    expect(rows.map(row => [part(row, "target"), part(row, "count"), part(row, "result"), part(row, "bytes")])).toEqual([
      ["api.example.com203.0.113.7:443", "×33 次", "允许", "发出 1.2 KB · 收到 30 KB"],
      ["198.51.100.2:443", "×11 次", "拦下：不在名单里", ""],
      ["tracker.example.netDNS", "×22 次", "拦下：域名不在名单里", ""],
      // Allowed, and it did not get through: not a refusal.
      ["api.example.com203.0.113.7:443", "×11 次", "允许了，但没连上", ""],
      // A connection kept open: no count of 0, only what it moved.
      ["stream.example.com203.0.113.9:443", "", "仍在传输", "发出 2 KB · 收到 5 MB"],
      ["gone.example.comDNS", "×11 次", "允许了，但域名没解析出来", ""],
    ]);
    // A port of this machine, as any line; those it was kept from say why.
    const machine = log(async () => aLog({ entries: [entry({ address: "192.168.75.249", port: 9100, count: 2 }), entry({ address: "192.168.75.249", port: 19770, allowed: false, reason: "platform_port" }), entry({ address: "192.168.75.249", port: 22, allowed: false, reason: "host_port" })] }));
    await flush();
    expect(all(machine, "web-service-reach-log-row").map(row => [part(row, "target"), part(row, "result")])).toEqual([
      ["192.168.75.249:9100", "允许"], ["192.168.75.249:19770", "拦下：平台的端口，一律不许连"], ["192.168.75.249:22", "拦下：本机的这个端口没有批准"],
    ]);
    expect(rows.map(row => classes(row).find(name => name.startsWith("is-")))).toEqual(["is-ok", "is-bad", "is-bad", "is-warn", "is-ok", "is-warn"]);
    expect(words(root)).not.toMatch(/×0|0 次/);
    const time = find(rows[0]!, node => node.tag === "time");
    expect([time.props.datetime, /^\d{2}:\d{2}$/.test(words(time))]).toEqual([at(5 * MINUTE), true]);
    expect(find(root, node => node.tag === "ul").props["aria-label"]).toBe("连接记录");
  });

  it("says the last 24 hours whichever hour the sums start from, and not when that was", async () => {
    for (const since of [at(DAY), at(DAY + 59 * MINUTE), at(2 * HOUR)]) {
      const root = log(async () => aLog({ summary: { since, allowed: 1, denied: 0, bytes_out: 0, bytes_in: 0 } }));
      await flush();
      expect(words(byId(root, "web-service-reach-log-summary"))).toBe("最近 24 小时：允许 1 次，拦下 0 次；发出 0 B，收到 0 B");
    }
  });

  it("says there is nothing, that it cannot be read, or why it was not, with a way to read it again", async () => {
    const none = log(async () => aLog({ entries: [] }));
    await flush();
    expect(words(none)).toContain("还没有记录。");
    const away = log(async () => aLog({ available: false, entries: [] }));
    await flush();
    expect(words(byId(away, "web-service-reach-log-unavailable"))).toBe("现在读不到记录：管连到外面的那一部分没有回应。");
    expect(has(away, "web-service-reach-log-summary")).toBe(false);
    const read = vi.fn().mockRejectedValueOnce(refused(503, "RUNNER_UNAVAILABLE")).mockResolvedValue(aLog());
    const failed = log(read);
    await flush();
    expect(words(find(failed, node => node.props.role === "alert"))).toBe(`没读到记录：${i18n.global.t("webServicePanel.reason.unreachable")}`);
    await click(find(failed, node => node.tag === "button"));
    expect([read.mock.calls.length, all(failed, "web-service-reach-log-row").length]).toEqual([2, 6]);
  });

  it("shows the first fifty lines, and the rest when asked", async () => {
    const root = log(async () => aLog({ entries: Array.from({ length: 60 }, (_, index) => entry({ address: `203.0.113.${index}`, port: 443 })) }));
    await flush();
    expect(all(root, "web-service-reach-log-row")).toHaveLength(50);
    await click(byId(root, "web-service-reach-log-all"));
    expect([all(root, "web-service-reach-log-row").length, has(root, "web-service-reach-log-all")]).toEqual([60, false]);
  });

  it("names where a line went and how it went", () => {
    expect(logTarget(entry({ name: "a.example.com", address: "203.0.113.1", port: 8443 }))).toEqual({ name: "a.example.com", address: "203.0.113.1:8443" });
    expect(logTarget(entry({ kind: "dns", name: "a.example.com" }))).toEqual({ name: "a.example.com", address: "" });
    const lines = [entry(), entry({ count: 0 }), entry({ reason: "unreachable" }), entry({ reason: "resolve_failed", count: 0 }), entry({ reason: "limit" }), entry({ allowed: false, reason: "inside" }), entry({ allowed: false })];
    expect(lines.map(logResult)).toEqual([
      { kind: "allowed" }, { kind: "ongoing" }, { kind: "notThrough", reason: "unreachable" }, { kind: "notThrough", reason: "resolve_failed" },
      // A reason that is not one of a failure does not make an allowed line a refusal.
      { kind: "allowed" }, { kind: "denied", reason: "inside" }, { kind: "denied", reason: "" },
    ]);
    expect(lines.map(logTone)).toEqual(["ok", "ok", "warn", "warn", "ok", "bad", "bad"]);
  });

  it("is in every language, with the reasons the gateway gives", async () => {
    for (const locale of ["en", "de", "ja"] as const) {
      await setLocale(locale);
      const root = log(async () => aLog());
      await flush();
      expect(words(root), locale).not.toMatch(/webServicePanel\.|\{\w+\}| \| /);
    }
    expect(i18n.global.t("webServicePanel.reach.list", { n: 1 }, { plural: 1, locale: "en" })).toBe("Can reach only the 1 address on the list");
    expect(i18n.global.t("webServicePanel.reach.list", { n: 3 }, { plural: 3, locale: "en" })).toBe("Can reach only the 3 addresses on the list");
  });
});
