import { describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, h, type Ref } from "vue";
import { renderToString } from "vue/server-renderer";
import type { StarterCard, Starters } from "@/api/types";
import type { PrepareStarterDraft, StarterDraft } from "./starterCardDraft";

const host = vi.hoisted(() => ({ controls: {} as Record<string, ReturnType<typeof defineComponent>> }));
vi.mock("vue", async original => {
  const vue = await original<typeof import("vue")>();
  return { ...vue, resolveComponent: (name: string) => host.controls[name] ?? vue.resolveComponent(name), useSSRContext: () => ({ modules: new Set() }) };
});
vi.mock("vue-i18n", async original => ({ ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: (key: string) => key }) }));
vi.mock("./StarterCards.vue", () => ({ default: {} }));
import StarterCardsDialog from "./StarterCardsDialog.vue";
import StarterDraftFooter from "./StarterDraftFooter.vue";

interface Controller {
  open: Ref<boolean>;
  editor: Ref<{ openAdd(draft?: StarterDraft): void } | undefined>;
  openAdd(draft?: StarterDraft): Promise<void>;
}
interface CardsBindings {
  cards: StarterCard[]; set?: Starters; fallback: string; showDownloads: boolean; readOnly: boolean;
  onSave?: (cards: StarterCard[]) => Promise<void>; prepareDraft?: PrepareStarterDraft;
  onPick(card: StarterCard): void; onSaved(): void; onResetDraft(): void;
}
async function renderDialog(props: Record<string, unknown> = {}) {
  let controller!: Controller, bindings!: CardsBindings;
  const events = { pick: vi.fn(), saved: vi.fn(), resetDraft: vi.fn(), saveDraft: vi.fn(), closed: vi.fn() };
  const originalSetup = (StarterCardsDialog as unknown as { setup(props: unknown, context: unknown): Controller }).setup;
  const cards = defineComponent({ props: {
    cards: Array, set: Object, fallback: String, showDownloads: Boolean, readOnly: Boolean,
    onSave: Function, prepareDraft: Function, onPick: Function, onSaved: Function, onResetDraft: Function,
  }, setup: props => { bindings = props as unknown as CardsBindings; return () => h("div", { "data-testid": "shared-cards" }); } });
  const component = { ...StarterCardsDialog, setup(props: unknown, context: unknown) { controller = originalSetup(props, context); return { ...controller, StarterCards: cards, StarterDraftFooter }; } };
  const app = createSSRApp({ render: () => h(component as Parameters<typeof h>[0], {
    modelValue: true, cards: [{ title: "建议", prompt: "正文" }], ...props,
    onPick: events.pick, onSaved: events.saved, onResetDraft: events.resetDraft, onSaveDraft: events.saveDraft, onClosed: events.closed,
  }) });
  host.controls["el-dialog"] = defineComponent({ props: ["modelValue"], setup: (props, { slots }) => () => props.modelValue ? h("section", [slots.default?.(), slots.footer?.()]) : null });
  host.controls["el-icon"] = defineComponent({ setup: (_, { slots }) => () => h("i", slots.default?.()) });
  const html = await renderToString(app);
  return { html, controller, bindings, events };
}

describe("starter cards dialog", () => {
  it("uses the default card component and shared footer with the existing save hooks", async () => {
    const set = { cards: [{ title: "建议", prompt: "正文" }] }, onSave = vi.fn(), prepareDraft = vi.fn();
    const { html, bindings, events } = await renderDialog({ cards: set.cards, set, readOnly: false, onSave, prepareDraft, canSaveDraft: false });
    expect(bindings.cards).toBe(set.cards); expect(bindings.set).toBe(set);
    expect(bindings.fallback).toBe("starterCards.pickHint"); expect(bindings.showDownloads).toBe(true);
    expect(bindings.onSave).toBe(onSave); expect(bindings.prepareDraft).toBe(prepareDraft);
    expect(html).not.toContain("layout="); expect(html).toContain('data-testid="starter-save-draft"');
    expect(html).toContain("starterCards.draftHint"); expect(html).toContain("starterCards.saveDraftEmpty"); expect(html).toContain('aria-disabled="true"');
    bindings.onPick(set.cards[0]); expect(events.pick).toHaveBeenCalledExactlyOnceWith(set.cards[0]);
    bindings.onSaved(); expect(events.saved).toHaveBeenCalledOnce();
    bindings.onResetDraft(); expect(events.resetDraft).toHaveBeenCalledOnce();
  });

  it("keeps downloads for read-only viewers and the empty fallback", async () => {
    const populated = await renderDialog();
    expect(populated.bindings.readOnly).toBe(true); expect(populated.bindings.showDownloads).toBe(true);
    expect(populated.html).toContain("starterCards.draftHint"); expect(populated.html).not.toContain('data-testid="starter-save-draft"');
    const empty = await renderDialog({ cards: [] });
    expect(empty.bindings.fallback).toBe("starterCards.emptyShortcuts"); expect(empty.html).not.toContain('class="shortcut-foot"');
  });

  it("opens a detached draft once the editor is available", async () => {
    const { controller: c } = await renderDialog({ modelValue: false, readOnly: false });
    const draft: StarterDraft = { parts: [{ type: "text", text: "原草稿" }], inputLayout: "inline" };
    const openAdd = vi.fn();
    const opening = c.openAdd(draft);
    expect(c.open.value).toBe(true);
    draft.parts[0] = { type: "text", text: "后续改动" };
    c.editor.value = { openAdd }; await opening;
    expect(openAdd).toHaveBeenCalledExactlyOnceWith({ parts: [{ type: "text", text: "原草稿" }], inputLayout: "inline" });
  });

  it("does not open an editor for read-only viewers", async () => {
    const { controller: c } = await renderDialog({ modelValue: false });
    const openAdd = vi.fn(); c.editor.value = { openAdd };
    await c.openAdd(); expect(c.open.value).toBe(false); expect(openAdd).not.toHaveBeenCalled();
  });
});
