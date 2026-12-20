import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, effectScope, h, nextTick, reactive, type Ref } from "vue";
import { renderToString } from "vue/server-renderer";
import type { StarterCard, Starters } from "@/api/types";
import type { ComposerPart } from "@/agent/composerParts";
import type { PrepareStarterDraft, StarterDraft } from "./starterCardDraft";

const host = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn(), save: vi.fn(), saveHomepage: vi.fn(), controls: {} as Record<string, ReturnType<typeof defineComponent>> }));
vi.mock("vue", async original => {
  const vue = await original<typeof import("vue")>();
  return { ...vue, resolveComponent: (name: string) => host.controls[name] ?? vue.resolveComponent(name), useSSRContext: () => ({ modules: new Set() }) };
});
vi.mock("vue-i18n", async original => ({ ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: (key: string, values?: Record<string, unknown>) => key + (values ? JSON.stringify(values) : "") }) }));
vi.mock("element-plus", () => ({ ElMessage: { success: host.success, error: host.error } }));
vi.mock("@/api/client", () => ({ api: { saveStarters: host.save } }));
vi.mock("@/api/shortcuts", async original => ({ ...await original<typeof import("@/api/shortcuts")>(), saveHomepageStarters: host.saveHomepage }));
vi.mock("./InlineComposer.vue", () => ({ default: {} }));
import StarterCards from "./StarterCards.vue";
import source from "./StarterCards.vue?raw";

interface Controller {
  working: Ref<StarterCard[]>;
  page: Ref<number>;
  pageCount: Ref<number>;
  pagedCards: Ref<{ card: StarterCard; index: number }[]>;
  filteredCards: Ref<{ card: StarterCard; index: number }[]>;
  editing: Ref<boolean>;
  saving: Ref<boolean>;
  saveError: Ref<string>;
  shortcutPreview: Ref<{ id: string; title: string; content: string; icon?: string } | null>;
  formError: Ref<string>;
  form: Ref<{ title: string; label: string; icon: string; kind: "prompt" | "panel"; panel: string; parts: ComposerPart[]; inputLayout: "top" | "inline" }>;
  openAdd(draft?: StarterDraft): void;
  openEdit(index: number): void;
  submitForm(): Promise<void>;
  saveSet(cards: StarterCard[]): Promise<boolean>;
  activateReference(part: ComposerPart): void;
  removeCard(index: number): void;
  pickCard(card: StarterCard, index: number): void;
  cancelEdit(): void;
}
const scopes: ReturnType<typeof effectScope>[] = [];
const cards = (count: number): StarterCard[] => Array.from({ length: count }, (_, index) => ({ title: `流程 ${index + 1}`, prompt: `任务 ${index + 1}` }));
const textDraft = (text = "新流程"): StarterDraft => ({ parts: [{ type: "text", text }], inputLayout: "inline" });
function mount(list: StarterCard[], onSave = vi.fn<(cards: StarterCard[]) => Promise<void>>().mockResolvedValue(undefined), prepareDraft?: PrepareStarterDraft) {
  const scope = effectScope(); scopes.push(scope);
  const props = reactive({ cards: list, fallback: "选择", readOnly: false, showDownloads: false, onSave: onSave as ((cards: StarterCard[]) => Promise<void>) | undefined, prepareDraft, query: "", disabled: false, maxCards: 0, set: undefined as Starters | undefined });
  const emit = vi.fn(); const expose = vi.fn();
  const controller = scope.run(() => (StarterCards as unknown as { setup(props: unknown, ctx: unknown): Controller }).setup(props, { emit, expose }))!;
  return { controller, props, onSave, emit, expose };
}
beforeEach(() => { host.success.mockClear(); host.error.mockClear(); host.save.mockReset(); host.saveHomepage.mockReset().mockResolvedValue({ ok: true }); });
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); });

async function renderCards({ controller, props }: ReturnType<typeof mount>) {
  const closed = defineComponent({ render: () => null });
  const passthrough = defineComponent({ setup: (_, { slots }) => () => h("div", slots.default?.()) });
  const dialog = defineComponent({ props: ["modelValue"], setup: (props, { slots }) => () => props.modelValue ? h("section", [slots.default?.(), slots.footer?.()]) : null });
  const component = { ...StarterCards, setup: () => ({ ...controller, StarterIconPicker: closed, InlineComposer: closed, OfficeReferenceDialog: closed, ShortcutReferenceDialog: closed }) };
  const app = createSSRApp({ render: () => h(component as Parameters<typeof h>[0], props) });
  host.controls = { "el-dialog": dialog };
  for (const name of ["el-form", "el-form-item", "el-input", "el-button", "el-icon", "el-radio-group", "el-radio", "el-select", "el-option"]) host.controls[name] = passthrough;
  return renderToString(app);
}

describe("shared starter card grid", () => {
  it("shows edit/delete on every card and offers add, import, export and sample tools", async () => {
    const mounted = mount(cards(12));
    const html = await renderCards(mounted);
    expect(html.match(/class="card-wrap"/g)).toHaveLength(9);
    for (let i = 1; i <= 9; i++) {
      expect(html).toContain(`aria-label="starterCards.edit：流程 ${i}"`);
      expect(html).toContain(`aria-label="common.delete：流程 ${i}"`);
    }
    for (const tool of ["add", "import", "export", "sample"]) expect(html).toContain(`data-testid="starter-${tool}"`);
    expect(html).toContain('data-testid="starter-pager"');
    const fabStyle = source.match(/\.fab \{([\s\S]*?)\n\}/)?.[1];
    expect(fabStyle).toBeDefined();
    expect(fabStyle).not.toMatch(/opacity:\s*0\b|visibility:\s*hidden|display:\s*none|pointer-events:\s*none/);
  });
  it("opens the shared edit dialog for both editing and adding while retaining the grid", async () => {
    const mounted = mount(cards(2));
    mounted.controller.openEdit(1);
    const edit = await renderCards(mounted);
    expect(edit).toContain('data-testid="starter-edit-dialog"');
    expect(edit).toContain('data-testid="starter-form-title"'); expect(edit).toContain('data-testid="starter-form-save"');
    expect(edit.match(/class="card-wrap"/g)).toHaveLength(2);
    expect(mounted.controller.form.value.title).toBe("流程 2");
    mounted.controller.cancelEdit(); await nextTick();
    expect(await renderCards(mounted)).not.toContain('data-testid="starter-edit-dialog"');
    mounted.controller.openAdd(); expect(mounted.controller.form.value.title).toBe("");
    expect(await renderCards(mounted)).toContain('data-testid="starter-edit-dialog"');
    mounted.controller.cancelEdit(); expect(mounted.controller.editing.value).toBe(false);
  });
  it("uses the original index after filtering by title, label or prompt and deletes the selected card", async () => {
    const mounted = mount([{ title: "同名", label: "角标一", prompt: "第一个" }, { title: "同名", label: "角标二", prompt: "第二个" }]);
    for (const query of ["角标二", "第二个"]) {
      mounted.props.query = query;
      expect(mounted.controller.filteredCards.value.map(row => row.index)).toEqual([1]);
      expect((await renderCards(mounted)).match(/class="card-wrap"/g)).toHaveLength(1);
    }
    mounted.props.query = "同名"; expect(mounted.controller.filteredCards.value).toHaveLength(2);
    mounted.controller.removeCard(1); await nextTick(); await nextTick();
    expect(mounted.onSave).toHaveBeenCalledExactlyOnceWith([mounted.props.cards[0]]);
  });
  it("picks the original card occurrence from a filtered list, including for read-only viewers", () => {
    const { controller: c, props, emit } = mount([{ title: "同名", prompt: "第一个" }, { title: "同名", parts: [{ type: "text", text: "混合提示词" }] }]);
    props.readOnly = true; props.query = "混合提示词";
    const row = c.filteredCards.value[0];
    expect(row.index).toBe(1);
    c.pickCard(row.card, row.index);
    expect(emit).toHaveBeenCalledExactlyOnceWith("pick", props.cards[1], 1);
    props.disabled = true; c.pickCard(row.card, row.index); expect(emit).toHaveBeenCalledOnce();
  });
  it("uses the homepage revision save when no Studio hook is supplied and preserves the rest of the set", async () => {
    const { controller: c, props, emit } = mount(cards(1)); props.onSave = undefined;
    props.set = { revision: "homepage-version", heading: "原来的开场建议", send: true, cards: props.cards, followups: [{ when: ["完成"], chips: [{ title: "下一步", prompt: "继续" }] }] };
    c.openEdit(0); c.form.value.title = "改过的标题"; await c.submitForm();
    expect(host.saveHomepage).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ heading: props.set.heading, send: true, followups: props.set.followups, cards: [expect.objectContaining({ title: "改过的标题", prompt: "任务 1" })] }), "homepage-version");
    expect(host.save).not.toHaveBeenCalled(); expect(emit).toHaveBeenCalledWith("saved");
  });
  it("leaves read-only cards available for picking and downloads without editing controls", async () => {
    const mounted = mount(cards(2)); mounted.props.readOnly = true; mounted.props.showDownloads = true;
    const html = await renderCards(mounted);
    expect(html.match(/class="card"/g)).toHaveLength(2);
    expect(html).not.toMatch(/class="card"[^>]*disabled/);
    expect(html).not.toContain('class="fab '); expect(html).not.toContain('data-testid="starter-add"'); expect(html).not.toContain('data-testid="starter-import"');
    expect(html).toContain('data-testid="starter-export"'); expect(html).toContain('data-testid="starter-sample"');
    mounted.controller.openAdd(); mounted.controller.openEdit(0); mounted.controller.removeCard(0);
    expect(mounted.controller.editing.value).toBe(false); expect(mounted.onSave).not.toHaveBeenCalled();
  });
  it("filters all pages, resets to the first result page and keeps saved occurrence indices", async () => {
    const mounted = mount(cards(20));
    const c = mounted.controller;
    c.page.value = 3;
    mounted.props.query = "流程 1"; await nextTick();
    expect(c.page.value).toBe(1); expect(c.pageCount.value).toBe(2);
    c.page.value = 2;
    expect(c.pagedCards.value.map(row => row.index)).toEqual([17, 18]);
    const row = c.pagedCards.value[1];
    c.pickCard(row.card, row.index);
    expect(mounted.emit).toHaveBeenCalledWith("pick", mounted.props.cards[18], 18);
    c.openEdit(row.index); expect(c.form.value.title).toBe("流程 19");
    await c.submitForm(); expect(c.page.value).toBe(2);
    mounted.props.query = "找不到"; await nextTick();
    expect(c.page.value).toBe(1); expect(c.pageCount.value).toBe(1);
    const html = await renderCards(mounted);
    expect(html).toContain("shortcutWorkspace.noMatch"); expect(html).not.toContain('data-testid="starter-pager"');
  });
});

describe("Shortcut save and pagination", () => {
  it("resets captured draft context when the editor closes or opens an existing card, while preserving a supplied draft", () => {
    const { controller: c, emit } = mount(cards(1));
    c.openAdd(textDraft());
    expect(emit).not.toHaveBeenCalledWith("resetDraft");
    c.editing.value = false;
    expect(emit).toHaveBeenCalledExactlyOnceWith("resetDraft");
    emit.mockClear();
    c.openAdd(textDraft());
    c.openEdit(0);
    expect(emit).toHaveBeenCalledExactlyOnceWith("resetDraft");
    emit.mockClear();
    c.openAdd();
    expect(emit).toHaveBeenCalledExactlyOnceWith("resetDraft");
  });

  it("opens an immutable material snapshot from a chip in the starter editor", () => {
    const { controller: c, onSave } = mount([]);
    const reference: ComposerPart = { type: "shortcut", id: "occurrence", shortcutId: "material", label: "资料", title: "资料", text: "原始资料正文" };
    c.openAdd({ inputLayout: "inline", parts: [reference] });
    c.activateReference(reference);
    expect(c.shortcutPreview.value).toEqual({ id: "material", title: "资料", content: "原始资料正文" });
    reference.text = "后续编辑";
    expect(c.shortcutPreview.value?.content).toBe("原始资料正文");
    expect(c.editing.value).toBe(true); expect(onSave).not.toHaveBeenCalled();
  });

  it("exposes draft prefill and retains a detached mixed prompt", () => {
    const { controller: c, expose } = mount([]);
    const draft: StarterDraft = { parts: [{ type: "text", text: "处理 " }, { type: "file", id: "f", key: "k", label: "报告.xlsx" }], inputLayout: "inline" };
    c.openAdd(draft);
    expect(expose).toHaveBeenCalledWith({ openAdd: c.openAdd, editing: c.editing, saving: c.saving });
    expect(c.editing.value).toBe(true);
    expect(c.form.value.title).toBe("处理 〔报告.xlsx〕");
    c.form.value.parts[0] = { type: "text", text: "已修改" };
    expect(draft.parts[0]).toEqual({ type: "text", text: "处理 " });
  });
  it("waits for preparation and persistence before closing or showing page 2", async () => {
    let prepared!: (value: Awaited<ReturnType<PrepareStarterDraft>>) => void;
    let persisted!: () => void;
    const prepare = vi.fn<PrepareStarterDraft>().mockImplementation(() => new Promise(resolve => { prepared = resolve; }));
    const onSave = vi.fn<(cards: StarterCard[]) => Promise<void>>().mockImplementation(() => new Promise(resolve => { persisted = resolve; }));
    const { controller: c, props, emit } = mount(cards(9), onSave, prepare);
    c.openAdd(textDraft());
    const saving = c.submitForm();
    expect(c.saving.value).toBe(true); expect(c.editing.value).toBe(true); expect(c.page.value).toBe(1); expect(onSave).not.toHaveBeenCalled();
    prepared({ prompt: "新流程", parts: [{ type: "text", text: "新流程" }], input_layout: "inline" });
    await nextTick();
    expect(onSave).toHaveBeenCalledTimes(1); expect(c.editing.value).toBe(true);
    persisted(); await saving; await nextTick();
    expect(c.page.value).toBe(2); expect(c.pagedCards.value).toHaveLength(1); expect(c.pagedCards.value[0].card.title).toBe("新流程");
    expect(c.editing.value).toBe(false); expect(emit).toHaveBeenCalledWith("saved");
    props.cards = [...c.working.value]; await nextTick();
    expect(c.page.value).toBe(2);
  });
  it("keeps the prompt after preparation or write failure and retries explicitly", async () => {
    const prepare = vi.fn<PrepareStarterDraft>().mockRejectedValueOnce(new Error("upload interrupted")).mockResolvedValue({ parts: [{ type: "text", text: "新流程" }], input_layout: "inline" });
    const onSave = vi.fn<(cards: StarterCard[]) => Promise<void>>().mockRejectedValueOnce(new Error("write denied")).mockResolvedValue(undefined);
    const { controller: c } = mount(cards(9), onSave, prepare);
    c.openAdd(textDraft());
    await c.submitForm();
    expect(c.editing.value).toBe(true); expect(c.saveError.value).toContain("upload interrupted"); expect(c.form.value.parts).toEqual(textDraft().parts);
    expect(c.working.value).toHaveLength(9); expect(c.page.value).toBe(1);
    await c.submitForm();
    expect(c.editing.value).toBe(true); expect(c.saveError.value).toContain("write denied"); expect(c.working.value).toHaveLength(9);
    await c.submitForm(); await nextTick();
    expect(c.editing.value).toBe(false); expect(c.working.value).toHaveLength(10); expect(c.page.value).toBe(2);
  });
  it("supports unlimited pages and clamps only after the saved list shrinks", async () => {
    const { controller: c } = mount(cards(45));
    c.page.value = 5; expect(c.pagedCards.value[0].card.title).toBe("流程 37");
    c.openAdd(textDraft("第46张")); expect(c.formError.value).toBe("");
    await c.submitForm(); await nextTick();
    expect(c.pageCount.value).toBe(6); expect(c.page.value).toBe(6); expect(c.pagedCards.value[0].card.title).toBe("第46张");
    await c.saveSet(cards(8)); await nextTick(); expect(c.page.value).toBe(1);
  });
  it("preserves an edited file card and strips prompt parts when changing to a panel", async () => {
    const original: StarterCard = { title: "文件", prompt: "〔报告.xlsx〕", parts: [{ type: "file", path: "starter-assets/id/报告.xlsx", as_file: true }], input_layout: "inline" };
    const { controller: c, onSave } = mount([original]);
    c.openEdit(0); expect(c.form.value.parts[0]).toMatchObject({ type: "file", label: "报告.xlsx", asFile: true });
    await c.submitForm(); expect(onSave.mock.calls[0][0][0]).toMatchObject(original);
    c.openEdit(0); c.form.value.kind = "panel"; c.form.value.panel = "dashboard";
    await c.submitForm();
    expect(onSave.mock.calls[1][0][0]).toEqual({ title: "文件", panel: "dashboard" });
  });
});
