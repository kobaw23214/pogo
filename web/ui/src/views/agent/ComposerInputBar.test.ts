import { readFileSync } from "node:fs";
import { compile } from "@vue/compiler-dom";
import { parse } from "@vue/compiler-sfc";
import { ScriptTarget, transpileModule } from "typescript";
import * as Vue from "vue";
import { createRenderer, h, nextTick, reactive, ref, type App, type Component, type Directive } from "vue";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { provideAgentPage } from "@/agent/page/context";
import { vToolbar } from "@/a11y/toolbar";
import type { InputLayout } from "@/api/types";
import type { PgMenuEntry } from "@/components/base";
import messages from "@/i18n/messages/agentView";

const environment = vi.hoisted(() => ({ delegated: false }));
vi.mock("@/api/delegated", () => ({ get isDelegatedEmbed() { return environment.delegated; } }));
vi.mock("@/a11y/popoverFocus", () => ({ usePopoverFocus() {} }));
vi.mock("@vueuse/core", () => ({ useResizeObserver() {} }));
vi.mock("@/components/ContextMeter.vue", () => ({ default: {} }));
import ComposerInputBar from "./ComposerInputBar.vue";

// Like UserInputBar.focus.test: compile the client template onto a small host
// tree. The real toolbar directive runs here, including roving tabindex.
const template = parse(readFileSync(new URL("./ComposerInputBar.vue", import.meta.url), "utf8")).descriptor.template!.content;
const render = new Function("Vue", transpileModule(compile(template, { mode: "function", expressionPlugins: ["typescript"] }).code, { compilerOptions: { target: ScriptTarget.ES2022 } }).outputText)(Vue);
render._rc = true;
const original = ComposerInputBar as unknown as { setup(props: unknown, context: unknown): Record<string, unknown> };
const ClientBar = { ...ComposerInputBar, ssrRender: undefined, setup: (props: unknown, context: unknown) => ({ ...original.setup(props, context) }), render } as Component;

const doc = { activeElement: null as HostNode | null };
class HostNode {
  props: Record<string, unknown> = {};
  children: HostNode[] = [];
  parent: HostNode | null = null;
  listeners = new Map<string, EventListener>();
  constructor(public tag: string, public text = "") {}
  get parentElement() { return this.parent; }
  get disabled() { return !!this.props.disabled; }
  get tabIndex(): number { return Number(this.props.tabindex ?? (this.tag === "button" ? 0 : -1)); }
  set tabIndex(value: number) { this.props.tabindex = value; }
  getAttribute(key: string) { return this.props[key] == null ? null : String(this.props[key]); }
  setAttribute(key: string, value: string) { this.props[key] = value; }
  getBoundingClientRect() { return { width: 32, height: 32 }; }
  contains(other: unknown): boolean { return this === other || this.children.some(child => child.contains(other)); }
  matches(selector: string): boolean {
    return selector.split(",").some(part => {
      part = part.trim();
      if (part.startsWith("input:")) return this.tag === "input" && !["button", "checkbox", "radio", "submit"].includes(String(this.props.type));
      if (part === '[aria-current]:not([aria-current="false"])') return this.props["aria-current"] != null && this.props["aria-current"] !== "false";
      if (part.startsWith(".")) return String(this.props.class ?? "").split(" ").includes(part.slice(1));
      const match = part.match(/^(\w+)?(?:\[([\w-]+)(?:=["']?([^\]"']+)["']?)?\])?$/);
      return !!match && (!match[1] || this.tag === match[1]) && (!match[2] || this.props[match[2]] != null && (match[3] === undefined || String(this.props[match[2]]) === match[3]));
    });
  }
  closest(selector: string): HostNode | null { return this.matches(selector) ? this : this.parent?.closest(selector) ?? null; }
  querySelectorAll(selector: string): HostNode[] { return this.children.flatMap(flat).filter(node => node.matches(selector)); }
  addEventListener(type: string, listener: EventListener) { this.listeners.set(type, listener); }
  removeEventListener(type: string) { this.listeners.delete(type); }
  dispatch(type: string, event: Event) { this.listeners.get(type)?.(event); this.parent?.dispatch(type, event); }
  focus() { doc.activeElement = this; this.dispatch("focusin", { target: this } as unknown as FocusEvent); }
}
const flat = (node: HostNode): HostNode[] => [node, ...node.children.flatMap(flat)];
const renderer = createRenderer<HostNode, HostNode>({
  createElement: tag => new HostNode(tag), createText: text => new HostNode("text", text), createComment: text => new HostNode("comment", text),
  setText: (node, text) => { node.text = text; }, setElementText: (node, text) => { node.text = text; node.children = []; },
  patchProp: (node, key, _previous, value) => { node.props[key] = value; }, setScopeId() {},
  insert(node, parent, anchor) {
    if (node.parent) node.parent.children.splice(node.parent.children.indexOf(node), 1);
    node.parent = parent;
    const at = anchor ? parent.children.indexOf(anchor) : -1;
    if (at < 0) parent.children.push(node); else parent.children.splice(at, 0, node);
  },
  remove(node) { if (node.parent) node.parent.children.splice(node.parent.children.indexOf(node), 1); node.parent = null; },
  parentNode: node => node.parent, nextSibling: node => node.parent?.children[node.parent.children.indexOf(node) + 1] ?? null,
});
const tip: Directive<HostNode> = {
  mounted: (node, binding) => { node.props.tip = binding.value; },
  updated: (node, binding) => { node.props.tip = binding.value; },
};
const apps: App[] = [];
beforeEach(() => {
  environment.delegated = false;
  doc.activeElement = null;
  vi.stubGlobal("document", doc);
  vi.stubGlobal("HTMLElement", HostNode);
  vi.stubGlobal("getComputedStyle", () => ({ visibility: "visible", display: "block" }));
});
afterEach(() => { apps.splice(0).forEach(app => app.unmount()); vi.unstubAllGlobals(); });

function mount(options: { attachments?: boolean; compact?: boolean; busy?: boolean } = {}) {
  const editor = new HostNode("textarea");
  const composerLayout = ref<InputLayout>("top");
  const toggleComposerLayout = vi.fn(() => {
    composerLayout.value = composerLayout.value === "top" ? "inline" : "top";
    // The existing insertion composable focuses the editor after switching.
    void nextTick(() => editor.focus());
  });
  const page = {
    isStudio: false, studioAgentId: "a", studioAgent: ref(null), delegatedUi: ref(null),
    canUse: (capability: string) => capability !== "attachments" || options.attachments !== false,
    t: (key: string) => key.startsWith("agentView.composer.")
      ? messages.messages["zh-CN"].composer[key.slice("agentView.composer.".length) as keyof typeof messages.messages["zh-CN"]["composer"]]
      : key,
    stream: { run: ref({}), switching: ref(false), contextTokens: ref(0), contextEstimated: ref(false), overheadTokens: ref(0), overheadBreakdown: ref({}), messages: ref([]), results: ref({}), contextPrompt: ref(null), compactions: ref([]), clearTrigger: ref(0), usage: ref(null), displaySessionId: ref("s"), shellTasks: ref([]), connected: ref(true), webServiceChanged: ref(0) },
    studioCapabilities: ref(null), studioCapabilitiesError: ref(null), pendingWorkspace: ref(null), draftModel: ref(""),
    studioModelSyncing: ref(false), studioModelDeferred: ref(false), pickerModels: ref([]), studioModelTip: ref(""),
    current: ref("s"), studioEntryLoading: ref(false), personalAssistant: ref(false), input: ref("文字"), sending: ref(false), composerLayout,
    attachInput: ref(null), folderInput: ref(null), attachments: ref([]), sendableAttachments: ref([]), busy: ref(options.busy ?? false),
    policy: ref({ mode: "standard" }), gated: ref(false), composerComposing: ref(false), composerToken: ref<{ kind: string } | null>(null),
    composerSkills: ref([]), composerMcps: ref([]), composerShortcuts: ref([]), composerOffices: ref([]),
    skillInvocation: ref(null), mcpInvocation: ref(null), composerInvocationError: ref(null), composerInvocationWaiting: ref(false), composerWaitingMessage: ref(""),
    compacting: ref(false), elementPicks: ref([]), toggleComposerLayout, currentRoomBrief: ref(null),
    backgroundCount: ref(0), openTaskCommands: vi.fn(), openScheduleCenter: vi.fn(), attachPop: ref(false), sessionAttachments: ref([]), sessionTree: ref({ hasDir: false }),
    starterCards: ref([]), canEditStarters: ref(false), sideQuestionAvailable: ref(false), sideQuestionEmpty: ref(true),
    goal: ref(null), goalAvailable: ref(false), goalMenuDisabled: ref(false),
    drafting: ref(false), modelInEffect: ref<string | undefined>(undefined), modelUnconnected: ref(false),
  };
  const props = reactive({ compact: options.compact ?? false });
  const app = renderer.createApp({ setup() { provideAgentPage(page as unknown as Parameters<typeof provideAgentPage>[0]); return () => h(ClientBar, props); } });
  app.provide(Vue.ssrContextKey, { modules: new Set() });
  app.directive("toolbar", vToolbar);
  app.directive("tip", tip);
  app.component("ComposerAttachMenu", Vue.defineComponent({
    props: { extras: { type: Array as Vue.PropType<PgMenuEntry[]>, required: true } }, emits: ["extra", "pick"],
    setup: (p, { emit }) => () => h("div", [
      h("button", { "data-testid": "attach-add" }),
      h("div", { role: "menu" }, p.extras.flatMap(entry => "key" in entry ? [h("button", {
        "data-key": entry.key, "aria-checked": entry.checked, "data-description": entry.description, disabled: entry.disabled,
        onClick: () => emit("extra", entry.key),
      }, entry.label)] : [])),
    ]),
  }));
  for (const name of ["ModelPicker", "PolicyPicker", "ContextMeter"]) app.component(name, { render: () => null });
  for (const name of ["IconSend", "IconStop"]) app.component(name, { render: () => h("svg") });
  const root = new HostNode("root"); apps.push(app); app.mount(root);
  const find = (key: string) => flat(root).find(node => node.props["data-testid"] === key);
  const layoutRow = () => flat(root).find(node => node.props["data-key"] === "layout");
  const button = () => find("composer-layout-toggle")!;
  const toolbar = flat(root).find(node => node.props.role === "toolbar")!;
  const send = flat(root).find(node => String(node.props.class).split(" ").includes("send-btn"))!;
  return { root, page, props, editor, button, find, layoutRow, toolbar, send };
}
function click(node: HostNode) { if (!node.disabled) (node.props.onClick as (event: MouseEvent) => void)({ currentTarget: node } as unknown as MouseEvent); }
function key(node: HostNode, value: string) {
  const event = { target: node, key: value, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; } };
  node.dispatch("keydown", event as unknown as KeyboardEvent);
  // Native buttons synthesize click for Enter/Space unless keydown was swallowed.
  if (!event.defaultPrevented && ["Enter", " "].includes(value)) click(node);
}
const aboveTip = "引用卡片放在上面 · 点一下改为随文字排列，按输入的顺序";
const inlineTip = "引用卡片随文字排列，按输入的顺序 · 点一下改回放在上面";

describe("the composer's reference layout toggle", () => {
  it.each([true, false])("sits immediately before send with attachments permission %s, outside the + menu", attachments => {
    const bar = mount({ attachments });
    const elements = bar.toolbar.children.filter(node => !["comment", "text"].includes(node.tag));
    expect(elements[elements.indexOf(bar.send) - 1]).toBe(bar.button());
    expect(bar.find("attach-add") !== undefined).toBe(attachments);
    expect(bar.layoutRow()).toBeUndefined();
  });
  it("sits left of the follow-up send mid-run, which stays next to stop", () => {
    const bar = mount({ busy: true });
    const elements = bar.toolbar.children.filter(node => node.tag === "button");
    const followUp = elements.find(node => String(node.props.class).split(" ").includes("follow-up"));
    expect(bar.send.props.class).toContain("stop");
    expect(followUp).toBeDefined();
    expect(elements[elements.indexOf(bar.send) - 1]).toBe(followUp);
    expect(elements[elements.indexOf(followUp!) - 1]).toBe(bar.button());
  });
  it("keeps a fixed name, announces pressed state, and describes both arrangements", async () => {
    const bar = mount();
    expect(bar.button().props["aria-label"]).toBe("引用卡片随文字排列");
    expect(bar.button().props["aria-pressed"]).toBe(false);
    expect(bar.button().props.tip).toBe(aboveTip);
    click(bar.button()); await nextTick();
    expect(bar.page.toggleComposerLayout).toHaveBeenCalledOnce();
    expect(bar.button().props["aria-label"]).toBe("引用卡片随文字排列");
    expect(bar.button().props["aria-pressed"]).toBe(true);
    expect(bar.button().props.tip).toBe(inlineTip);
    click(bar.button()); await nextTick();
    expect(bar.button().props["aria-pressed"]).toBe(false);
  });
  it("keeps the compact toggle only in +, with its current state ticked and explained", async () => {
    const bar = mount({ compact: true });
    expect(bar.find("composer-layout-toggle")).toBeUndefined();
    expect(bar.layoutRow()!.text).toBe("引用卡片随文字排列");
    expect(bar.layoutRow()!.props["aria-checked"]).toBe(false);
    expect(bar.layoutRow()!.props["data-description"]).toBe(aboveTip);
    click(bar.layoutRow()!); await nextTick();
    expect(bar.page.toggleComposerLayout).toHaveBeenCalledOnce();
    expect(bar.layoutRow()!.props["aria-checked"]).toBe(true);
    expect(bar.layoutRow()!.props["data-description"]).toBe(inlineTip);
  });
  it.each([false, true])("hides layout controls in a delegated embed (compact %s)", compact => {
    environment.delegated = true;
    const bar = mount({ compact });
    expect(bar.find("composer-layout-toggle")).toBeUndefined();
    expect(bar.layoutRow()).toBeUndefined();
  });
  it.each([false, true])("disables the toggle during IME composition or a command (compact %s)", async compact => {
    const bar = mount({ compact });
    const control = () => compact ? bar.layoutRow()! : bar.button();
    bar.page.composerComposing.value = true; await nextTick();
    expect(control().disabled).toBe(true);
    bar.page.composerComposing.value = false;
    bar.page.composerToken.value = { kind: "command" }; await nextTick();
    expect(control().disabled).toBe(true);
    bar.page.composerToken.value = { kind: "skill" }; await nextTick();
    expect(control().disabled).toBe(false);
  });
  it("is one of the toolbar's arrow stops and keeps keyboard focus after Enter and Space", async () => {
    const bar = mount();
    const plus = bar.find("attach-add")!;
    const stops = () => flat(bar.toolbar).filter(node => node.tag === "button" && !node.closest('[role="menu"]') && node.tabIndex === 0);
    expect(stops()).toEqual([plus]);
    plus.focus(); key(plus, "ArrowRight");
    expect(doc.activeElement).toBe(bar.button());
    expect(stops()).toEqual([bar.button()]);
    key(bar.button(), "Enter"); await nextTick(); await nextTick();
    expect(bar.page.composerLayout.value).toBe("inline");
    expect(doc.activeElement).toBe(bar.button());
    key(bar.button(), " "); await nextTick(); await nextTick();
    expect(bar.page.composerLayout.value).toBe("top");
    expect(doc.activeElement).toBe(bar.button());
    key(bar.button(), "ArrowRight"); expect(doc.activeElement).toBe(bar.send);
    key(bar.send, "ArrowLeft"); expect(doc.activeElement).toBe(bar.button());
    expect(stops()).toEqual([bar.button()]);
  });
  it("prevents mouse down from taking focus out of the editor", async () => {
    const bar = mount();
    bar.editor.focus();
    const event = { preventDefault: vi.fn() };
    (bar.button().props.onMousedown as (event: unknown) => void)(event);
    expect(event.preventDefault).toHaveBeenCalledOnce();
    expect(doc.activeElement).toBe(bar.editor);
    click(bar.button()); await nextTick(); await nextTick();
    expect(doc.activeElement).toBe(bar.editor);
  });
});

describe("send while no model is connected (board 65)", () => {
  it("is off and says why while the model is the installation's placeholder, and back once it is not", async () => {
    const bar = mount();
    expect(bar.send.props.disabled).toBe(false);
    expect(bar.send.props["aria-label"]).toBe("common.send");
    bar.page.modelUnconnected.value = true;
    await nextTick();
    expect(bar.send.props.disabled).toBe(true);
    expect(bar.send.props["aria-label"]).toBe("modelMissing.sendOff");
    bar.page.modelUnconnected.value = false;
    await nextTick();
    expect(bar.send.props.disabled).toBe(false);
  });
});
