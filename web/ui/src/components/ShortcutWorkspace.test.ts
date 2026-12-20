import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { computed, createSSRApp, defineComponent, effectScope, h, nextTick, reactive, ref, type Ref } from "vue";
import { renderToString } from "vue/server-renderer";
import type { InformationEntry } from "@/api/information";
import type { ShortcutSnapshot, ShortcutsView } from "@/api/shortcuts";
import type { StarterCard, Starters } from "@/api/types";
import type { PrepareStarterDraft } from "./starterCardDraft";
const host = vi.hoisted(() => ({ cleanups: [] as (() => void)[], list: vi.fn(), page: null as unknown as ReturnType<typeof makePageState> }));
vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), useSSRContext: () => ({ modules: new Set() }), onBeforeUnmount: (fn: () => void) => host.cleanups.push(fn) }));
vi.mock("vue-i18n", async original => ({ ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: (key: string, values?: Record<string, unknown>) => key + (values ? JSON.stringify(values) : "") }) }));
vi.mock("./ShortcutsPanel.vue", () => ({ default: {} }));
vi.mock("./StarterCards.vue", () => ({ default: {} }));
vi.mock("./PanelPills.vue", () => ({ default: {} }));
vi.mock("@/components/base", () => ({ PgIconButton: {}, PgMenu: {} }));
vi.mock("./studio/InformationLibrary.vue", () => ({ default: {} }));
vi.mock("@/agent/page/context", () => ({ useAgentPageContext: () => host.page }));
vi.mock("@/api/shortcuts", async original => ({ ...await original<typeof import("@/api/shortcuts")>(), shortcutsApi: { list: host.list } }));
import ShortcutWorkspace from "./ShortcutWorkspace.vue";
import StarterDraftFooter from "./StarterDraftFooter.vue";
type Section = "private" | "information" | "cards";
interface Controller {
  section: Ref<Section>; visitedInformation: Ref<boolean>; visitedCards: Ref<boolean>; privateView: Ref<ShortcutsView | null>; folders: Ref<{ id: string }[]>; privateSearch: Ref<boolean>; cardsSearch: Ref<boolean>;
  information: Ref<{ confirmLeave(): Promise<boolean> } | null>; privatePanel: Ref<{ confirmLeave(): Promise<boolean>; openAdd?(parent?: string): void; addFolder?(parent?: string): void } | null>;
  navigate(next: Section): Promise<void>; close(): Promise<void>; receivedView(view: ShortcutsView): void; insertInformation(entry: InformationEntry): void; insertShortcut(value: ShortcutSnapshot): void; onNew(key: string): void;
  cardsPanel: Ref<{ openAdd(): void } | null>; cardsQuery: Ref<string>; cardsError: Ref<string>;
  newCard(): void; cardsSaved(): Promise<void>; pickCard(card: StarterCard, index?: number): Promise<void>; closeCardsSearch(): void;
}
const scopes: ReturnType<typeof effectScope>[] = [];
const view = (agent = "agent-a"): ShortcutsView => ({ scope_id: "scope-" + agent, agent_id: agent, revision: 1, shortcuts: [{ id: "legacy", title: "原有快捷方式", content: "保留根内容" }], folders: [{ id: "project", name: "项目" }, { id: "child", name: "流程", parent_id: "project" }] });
function makePageState() {
  let saved: StarterCard[] = [{ title: "首页提示", label: "摘要", prompt: "固定说明" }];
  const starters = ref<Starters | null>({ cards: saved, followups: [] });
  return {
    starters, starterCards: computed(() => starters.value?.cards || []), canEditStarters: ref(true), isStudio: true,
    panels: ref([{ name: "files", path: "/files" }]), prepareStarterDraft: vi.fn<PrepareStarterDraft>(),
    resetStarterDraft: vi.fn(), canSaveStarterDraft: ref(false), savingStarterDraft: ref(false), saveCurrentStarterDraft: vi.fn(),
    saveStudioStarters: vi.fn(async (cards: StarterCard[]) => { saved = cards; }),
    loadStarters: vi.fn(async () => { starters.value = { cards: saved, followups: [] }; }),
    setSavedCards(cards: StarterCard[]) { saved = cards; starters.value = { cards }; },
  };
}
beforeEach(() => {
  host.page = makePageState();
  host.list.mockReset().mockImplementation(async agent => ({ ...view(agent), starter_shortcuts: host.page.starterCards.value.filter(card => !card.panel && (card.prompt?.trim() || card.parts?.length)).map((card, i) => ({ id: `starter_${i}_${card.title}_${card.label || ""}`, title: [...card.title].slice(0, 120).join(""), content: card.prompt || "", icon: card.icon, parts: card.parts, input_layout: card.input_layout })) }));
});
function mount() {
  const props = reactive({ agentId: "agent-a", sessionId: "session-a", disabled: false, active: true, informationBusy: false });
  const scope = effectScope(); scopes.push(scope); const emit = vi.fn();
  const c = scope.run(() => (ShortcutWorkspace as unknown as { setup(props: unknown, context: unknown): Controller }).setup(props, { emit, expose() {} }))!;
  const confirm = vi.fn<() => Promise<boolean>>().mockResolvedValue(true); c.privatePanel.value = { confirmLeave: confirm }; c.receivedView(view());
  return { c, props, emit, confirm };
}
function deferred() { let done!: (value: boolean) => void; return { promise: new Promise<boolean>(resolve => { done = resolve; }), resolve: (value: boolean) => done(value) }; }
const entry = Object.freeze<InformationEntry>({ id: "inf_" + "a".repeat(32), parent_id: "", kind: "file", name: "资料.csv", version: 7, created_at: "2026-10-18", updated_at: "2026-10-18", file: Object.freeze({ name: "资料.csv", mime: "text/csv", size: 3, sha256: "b".repeat(64), asset: "information-assets/" + "b".repeat(64) + "/资料.csv" }) });
afterEach(() => { for (const cleanup of host.cleanups.splice(0)) cleanup(); for (const scope of scopes.splice(0)) scope.stop(); });

interface CardsBindings {
  cards: StarterCard[]; set: Starters; readOnly: boolean; query: string; maxCards?: number;
  fallback: string; showDownloads: boolean; agentId?: string;
  panels?: unknown[]; prepareDraft: PrepareStarterDraft; onSave?: (cards: StarterCard[]) => Promise<void>;
  onSaved(): Promise<void>; onPick(card: StarterCard, index: number): Promise<void>; onResetDraft(): void;
}
interface FooterBindings { hasCards: boolean; canSaveDraft?: boolean; savingDraft?: boolean; onSaveDraft(): void }
async function renderWorkspace({ c, props }: ReturnType<typeof mount>) {
  let bindings!: CardsBindings;
  let footerBindings!: FooterBindings;
  const closed = defineComponent({ render: () => null });
  const iconButton = defineComponent({ setup: (_, { attrs, slots }) => () => h("button", attrs, slots.default?.()) });
  const cards = defineComponent({ props: {
    cards: Array, set: Object, readOnly: Boolean, query: String, maxCards: Number, panels: Array,
    prepareDraft: Function, onSave: Function, onSaved: Function, onPick: Function, onResetDraft: Function,
    fallback: String, showDownloads: Boolean, agentId: String,
  }, setup: props => { bindings = props as unknown as CardsBindings; return () => h("div", { "data-testid": "shared-starter-cards" }); } });
  const footer = defineComponent({ props: ["hasCards", "canSaveDraft", "savingDraft", "onSaveDraft"], setup: props => { footerBindings = props as unknown as FooterBindings; return () => h(StarterDraftFooter, footerBindings); } });
  const component = { ...ShortcutWorkspace, setup: () => ({ ...c, StarterCards: cards, StarterDraftFooter: footer, ShortcutsPanel: closed, InformationLibrary: closed, PanelPills: closed, PgMenu: closed, PgIconButton: iconButton }) };
  const app = createSSRApp({ render: () => h(component as Parameters<typeof h>[0], props) });
  app.component("el-icon", iconButton);
  const html = await renderToString(app);
  return { html, bindings, footerBindings };
}

describe("starter cards share the page's editor and source references", () => {
  it("mounts StarterCards with the same page refs and Studio save/draft hooks as the dialog", async () => {
    const mounted = mount(); await mounted.c.navigate("cards");
    const { html, bindings, footerBindings } = await renderWorkspace(mounted);
    expect(html).toContain('data-testid="shared-starter-cards"'); expect(html).toContain('data-testid="starter-new"');
    expect(html).toContain("shortcutWorkspace.footerCards"); expect(html).not.toContain("manage-starters");
    expect(bindings.cards).toBe(host.page.starterCards.value); expect(bindings.set).toBe(host.page.starters.value);
    expect(html).not.toContain('layout="panel"'); expect(bindings).not.toHaveProperty("layout"); expect(bindings.onSave).toBe(host.page.saveStudioStarters);
    expect(bindings.prepareDraft).toBe(host.page.prepareStarterDraft); expect(bindings.maxCards).toBe(0); expect(bindings.panels).toBeUndefined();
    expect(bindings.agentId).toBe("agent-a"); expect(bindings.showDownloads).toBe(true); expect(bindings.fallback).toBe("starterCards.pickHint");
    expect(bindings.onResetDraft).toBe(host.page.resetStarterDraft);
    expect(html).toContain('data-testid="starter-save-draft"'); expect(html).toContain("starterCards.saveDraft"); expect(html).toContain("starterCards.draftHint");
    expect(footerBindings.canSaveDraft).toBe(false); expect(footerBindings.onSaveDraft).toBe(host.page.saveCurrentStarterDraft);
  });
  it("passes the shared footer's live availability, loading state and save action from the page", async () => {
    const mounted = mount(); await mounted.c.navigate("cards");
    host.page.canSaveStarterDraft.value = true; host.page.savingStarterDraft.value = true;
    const { html, footerBindings } = await renderWorkspace(mounted);
    expect(footerBindings.hasCards).toBe(true); expect(footerBindings.canSaveDraft).toBe(true); expect(footerBindings.savingDraft).toBe(true);
    expect(html).toContain('aria-disabled="true"');
    footerBindings.onSaveDraft(); expect(host.page.saveCurrentStarterDraft).toHaveBeenCalledOnce();
  });
  it("saves through the shared function, reloads the page and projection, and references the new ID even immediately after save", async () => {
    const mounted = mount(); await mounted.c.navigate("cards");
    const { bindings } = await renderWorkspace(mounted);
    const updated = { ...host.page.starterCards.value[0], title: "新标题" };
    await bindings.onSave!([updated]);
    const refresh = bindings.onSaved();
    const pick = bindings.onPick(updated, 0);
    await Promise.all([refresh, pick]);
    expect(host.page.saveStudioStarters).toHaveBeenCalledExactlyOnceWith([updated]); expect(host.page.loadStarters).toHaveBeenCalledOnce();
    expect(host.list).toHaveBeenCalledTimes(2);
    expect(host.page.starterCards.value[0].title).toBe("新标题");
    expect(mounted.c.privateView.value?.starter_shortcuts?.[0].title).toBe("新标题");
    expect(mounted.emit).toHaveBeenCalledExactlyOnceWith("insert", expect.objectContaining({ id: "starter_0_新标题_摘要", title: "新标题", source: "starter" }));
  });
  it("passes global cards, permissions, panels and search to the same component, and preserves external dialog updates", async () => {
    host.page.isStudio = false;
    const mounted = mount(); await mounted.c.navigate("cards"); mounted.c.cardsQuery.value = "角标";
    let rendered = await renderWorkspace(mounted);
    expect(rendered.bindings.query).toBe("角标"); expect(rendered.bindings.onSave).toBeUndefined(); expect(rendered.bindings.maxCards).toBeUndefined(); expect(rendered.bindings.panels).toBe(host.page.panels.value);
    host.page.setSavedCards([{ title: "浮窗改过", prompt: "新的提示词" }]); await nextTick();
    rendered = await renderWorkspace(mounted); expect(rendered.bindings.cards[0].title).toBe("浮窗改过");
    host.page.canEditStarters.value = false;
    rendered = await renderWorkspace(mounted); expect(rendered.bindings.readOnly).toBe(true); expect(rendered.html).not.toContain('data-testid="starter-new"');
    expect(rendered.bindings.showDownloads).toBe(true); expect(rendered.footerBindings.canSaveDraft).toBeUndefined(); expect(rendered.html).not.toContain('data-testid="starter-save-draft"');
    await rendered.bindings.onPick(host.page.starterCards.value[0], 0);
    expect(mounted.emit).toHaveBeenCalledWith("insert", expect.objectContaining({ title: "浮窗改过", source: "starter" }));
  });
  it("uses the dialog's empty fallback and still offers downloads when there are no cards", async () => {
    host.page.setSavedCards([]);
    const mounted = mount(); await mounted.c.navigate("cards");
    const { html, bindings, footerBindings } = await renderWorkspace(mounted);
    expect(bindings.fallback).toBe("starterCards.emptyShortcuts"); expect(bindings.showDownloads).toBe(true);
    expect(footerBindings.hasCards).toBe(false); expect(html).toContain('data-testid="starter-save-draft"');
  });
  it("opens the shared new-card dialog from +, guards read-only users and closes search with its query cleared", async () => {
    const { c } = mount(); const openAdd = vi.fn(); c.cardsPanel.value = { openAdd };
    c.newCard(); expect(openAdd).not.toHaveBeenCalled();
    await c.navigate("cards"); c.newCard(); expect(openAdd).toHaveBeenCalledOnce();
    host.page.canEditStarters.value = false; c.newCard(); expect(openAdd).toHaveBeenCalledOnce();
    c.cardsSearch.value = true; c.cardsQuery.value = "摘要"; c.closeCardsSearch();
    expect(c.cardsSearch.value).toBe(false); expect(c.cardsQuery.value).toBe("");
  });
  it("maps duplicate occurrences and cards after panel actions without matching only the title", async () => {
    host.page.setSavedCards([{ title: "页面", panel: "files" }, { title: "同名", prompt: "资料一" }, { title: "同名", prompt: "资料二" }, { title: "同名", prompt: "资料二" }]);
    const { c, emit } = mount(); await c.navigate("cards");
    await c.pickCard(host.page.starterCards.value[3], 3);
    expect(emit).toHaveBeenCalledExactlyOnceWith("insert", expect.objectContaining({ id: "starter_2_同名_", content: "资料二", source: "starter" }));
    await c.pickCard(host.page.starterCards.value[0], 0); expect(emit).toHaveBeenCalledOnce();
  });
  it("refreshes the source ID after a label-only edit, even though title and prompt stay the same", async () => {
    const { c, emit } = mount(); await c.navigate("cards");
    const updated = { ...host.page.starterCards.value[0], label: "新的角标" };
    await host.page.saveStudioStarters([updated]);
    const saved = c.cardsSaved();
    await c.pickCard(updated, 0); await saved;
    expect(emit).toHaveBeenCalledExactlyOnceWith("insert", expect.objectContaining({ id: "starter_0_首页提示_新的角标", content: "固定说明" }));
  });
  it("rejects a stale or misaligned projection instead of referencing another card", async () => {
    const { c, emit } = mount(); await c.navigate("cards");
    host.list.mockResolvedValueOnce({ ...view(), starter_shortcuts: [{ id: "stale", title: "首页提示", content: "旧说明" }] });
    await c.pickCard(host.page.starterCards.value[0], 0); expect(emit).not.toHaveBeenCalled(); expect(c.cardsError.value).toContain("starterCards.referenceChanged");
  });
  it.each(["session", "tab", "agent", "unmount", "disabled", "inactive"] as const)("ignores a late pick after %s changes", async change => {
    const { c, props, emit } = mount(); await c.navigate("cards");
    let resolve!: (view: ShortcutsView) => void;
    host.list.mockReturnValueOnce(new Promise<ShortcutsView>(done => { resolve = done; }));
    const picking = c.pickCard(host.page.starterCards.value[0], 0); await nextTick();
    if (change === "session") props.sessionId = "session-b";
    if (change === "tab") await c.navigate("private");
    if (change === "agent") { props.agentId = "agent-b"; await nextTick(); }
    if (change === "unmount") for (const cleanup of host.cleanups.splice(0)) cleanup();
    if (change === "disabled") props.disabled = true;
    if (change === "inactive") props.active = false;
    resolve({ ...view(), starter_shortcuts: [{ id: "late", title: "首页提示", content: "固定说明" }] }); await picking;
    expect(emit).not.toHaveBeenCalled();
  });
});
describe("Agent shortcut workspace: three parts under one bar", () => {
  it("starts on the Agent's own shortcuts and loads neither other part before it is shown", () => { const { c } = mount(); expect(c.section.value).toBe("private"); expect(c.visitedInformation.value).toBe(false); expect(c.visitedCards.value).toBe(false); expect(c.folders.value.map(folder => folder.id)).toEqual(["project", "child"]); });
  it("rejects a part that does not exist without asking the open one", async () => { const { c, confirm } = mount(); await c.navigate("@information" as Section); expect(c.section.value).toBe("private"); expect(confirm).not.toHaveBeenCalled(); });
  it("lazily shows the other parts without discarding the private tree or reclassifying its old root entries", async () => { const { c } = mount(); await c.navigate("information"); expect(c.visitedInformation.value).toBe(true); expect(c.visitedCards.value).toBe(false); await c.navigate("cards"); expect(c.visitedCards.value).toBe(true); await c.navigate("private"); expect(c.section.value).toBe("private"); expect(c.privateView.value?.shortcuts[0]).not.toHaveProperty("parent_id"); });
  it("ignores a view emitted by the previous Agent, and an Agent switch goes back to its own shortcuts with search closed", async () => { const { c, props } = mount(); c.privateSearch.value = true; await c.navigate("cards"); c.cardsSearch.value = true; props.agentId = "agent-b"; await nextTick(); expect(c.section.value).toBe("private"); expect(c.privateSearch.value).toBe(false); expect(c.cardsSearch.value).toBe(false); c.receivedView(view()); expect(c.privateView.value).toBeNull(); expect(c.folders.value).toEqual([]); c.receivedView(view("agent-b")); expect(c.folders.value).toHaveLength(2); });
  it.each(["disabled", "informationBusy"] as const)("rejects switching, new and close while %s", async flag => { const { c, props, emit, confirm } = mount(); const openAdd = vi.fn(); c.privatePanel.value = { confirmLeave: confirm, openAdd }; props[flag] = true; await c.navigate("cards"); await c.close(); c.onNew("shortcut"); expect(confirm).not.toHaveBeenCalled(); expect(openAdd).not.toHaveBeenCalled(); expect(emit).not.toHaveBeenCalled(); expect(c.visitedCards.value).toBe(false); });
  it("makes something new only in the Agent's own part, at the root", async () => { const { c, confirm } = mount(); const openAdd = vi.fn(), addFolder = vi.fn(); c.privatePanel.value = { confirmLeave: confirm, openAdd, addFolder }; c.onNew("shortcut"); c.onNew("folder"); expect(openAdd).toHaveBeenCalledExactlyOnceWith(""); expect(addFolder).toHaveBeenCalledExactlyOnceWith(""); await c.navigate("cards"); c.onNew("shortcut"); expect(openAdd).toHaveBeenCalledOnce(); });
});
describe("Workspace protects private rich drafts and read-only viewers", () => {
  it.each(["information", "cards", "close"] as const)("a cancelled private editor leave keeps %s from proceeding", async next => { const { c, emit, confirm } = mount(); confirm.mockResolvedValueOnce(false); if (next === "close") await c.close(); else await c.navigate(next); expect(c.section.value).toBe("private"); expect(emit).not.toHaveBeenCalled(); expect(c.visitedCards.value).toBe(false); expect(c.visitedInformation.value).toBe(false); });
  it("also protects an active information preview before switching back to private content", async () => { const { c } = mount(); await c.navigate("information"); const viewer = vi.fn<() => Promise<boolean>>().mockResolvedValue(false); c.information.value = { confirmLeave: viewer }; await c.navigate("private"); expect(viewer).toHaveBeenCalledOnce(); expect(c.section.value).toBe("information"); });
  it.each(["navigate", "close"] as const)("serializes all commands while %s is waiting", async action => { const { c, confirm, emit } = mount(), wait = deferred(); confirm.mockReturnValue(wait.promise); const pending = action === "close" ? c.close() : c.navigate("cards"); await c.navigate("information"); await c.navigate("cards"); await c.close(); expect(confirm).toHaveBeenCalledOnce(); wait.resolve(true); await pending; if (action === "close") expect(emit).toHaveBeenCalledExactlyOnceWith("close"); else { expect(c.section.value).toBe("cards"); expect(emit).not.toHaveBeenCalled(); } });
  for (const action of ["navigate", "close"] as const) it.each(["disabled", "informationBusy", "agent", "session", "unmount"] as const)(`rejects a late ${action} after %s changes`, async change => { const { c, props, confirm, emit } = mount(), wait = deferred(); confirm.mockReturnValueOnce(wait.promise); const pending = action === "close" ? c.close() : c.navigate("cards"); if (change === "disabled") props.disabled = true; if (change === "informationBusy") props.informationBusy = true; if (change === "agent") { props.agentId = "agent-b"; await nextTick(); } if (change === "session") props.sessionId = "session-b"; if (change === "unmount") for (const cleanup of host.cleanups.splice(0)) cleanup(); wait.resolve(true); await pending; expect(c.section.value).toBe("private"); expect(c.visitedCards.value).toBe(false); expect(emit).not.toHaveBeenCalled(); });
});
describe("Workspace references never execute preset panels", () => {
  it("forwards a complete immutable information file only in its active part", async () => { const { c, emit } = mount(); await c.navigate("information"); c.insertInformation(entry); expect(emit).toHaveBeenCalledExactlyOnceWith("insertInformation", entry); expect(entry.file?.sha256).toBe("b".repeat(64)); });
  it.each(["folder", "disabled", "informationBusy", "inactive", "cards", "private"] as const)("does not forward information selections in %s state", async state => { const { c, props, emit } = mount(); await c.navigate("information"); if (state === "disabled") props.disabled = true; if (state === "informationBusy") props.informationBusy = true; if (state === "inactive") props.active = false; if (state === "cards" || state === "private") await c.navigate(state); c.insertInformation(state === "folder" ? { ...entry, kind: "folder", file: undefined } : entry); expect(emit).not.toHaveBeenCalled(); });
  it("forwards prompt snapshots as references while cards are active without emitting openStarter or management", async () => { const { c, emit } = mount(); await c.navigate("cards"); const snapshot: ShortcutSnapshot = { id: "starter-hash", title: "首页提示", content: "固定说明", source: "starter" }; c.insertShortcut(snapshot); expect(emit).toHaveBeenCalledExactlyOnceWith("insert", snapshot); });
  it("does not forward references while a private leave decision is pending", async () => { const { c, confirm, emit } = mount(), wait = deferred(); confirm.mockReturnValue(wait.promise); const pending = c.navigate("cards"); c.insertShortcut({ id: "legacy", title: "旧资料", content: "不能晚到" }); expect(emit).not.toHaveBeenCalled(); wait.resolve(false); await pending; });
});
