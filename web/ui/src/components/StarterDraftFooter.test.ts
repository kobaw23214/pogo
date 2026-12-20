import { describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, h } from "vue";
import { renderToString } from "vue/server-renderer";

const host = vi.hoisted(() => ({ controls: {} as Record<string, ReturnType<typeof defineComponent>> }));
vi.mock("vue", async original => {
  const vue = await original<typeof import("vue")>();
  return { ...vue, resolveComponent: (name: string) => host.controls[name] ?? vue.resolveComponent(name), useSSRContext: () => ({ modules: new Set() }) };
});
vi.mock("vue-i18n", async original => ({ ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: (key: string) => key }) }));
import StarterDraftFooter from "./StarterDraftFooter.vue";

interface Controller { reasonId: string; saveDraft(): void }
type FooterProps = { hasCards: boolean; canSaveDraft?: boolean; savingDraft?: boolean };
async function renderFooter(props: FooterProps) {
  let controller!: Controller;
  const save = vi.fn();
  const originalSetup = (StarterDraftFooter as unknown as { setup(props: unknown, context: unknown): Controller }).setup;
  const component = { ...StarterDraftFooter, setup(props: unknown, context: unknown) { controller = originalSetup(props, context); return controller; } };
  const app = createSSRApp({ render: () => h(component as Parameters<typeof h>[0], { ...props, onSaveDraft: save }) });
  host.controls["el-icon"] = defineComponent({ setup: (_, { slots }) => () => h("i", slots.default?.()) });
  const html = await renderToString(app);
  return { html, controller, save };
}

describe("shared starter draft footer", () => {
  it("keeps an unavailable save reachable and associates its empty-draft reason", async () => {
    const { html, controller, save } = await renderFooter({ hasCards: true, canSaveDraft: false });
    expect(html).toContain("starterCards.draftHint");
    expect(html).toContain("starterCards.saveDraft");
    expect(html).toContain("starterCards.saveDraftEmpty");
    expect(html).toContain('aria-disabled="true"');
    expect(html).toContain(`aria-describedby="${controller.reasonId}"`);
    expect(html).toContain(`id="${controller.reasonId}"`);
    expect(html).not.toMatch(/<button[^>]*\sdisabled(?:[\s=>])/);
    controller.saveDraft(); expect(save).not.toHaveBeenCalled();
  });

  it("emits save only when available and idle", async () => {
    const ready = await renderFooter({ hasCards: false, canSaveDraft: true });
    expect(ready.html).not.toContain("starterCards.draftHint");
    expect(ready.html).not.toContain("aria-disabled");
    ready.controller.saveDraft(); expect(ready.save).toHaveBeenCalledExactlyOnceWith();
    const saving = await renderFooter({ hasCards: true, canSaveDraft: true, savingDraft: true });
    expect(saving.html).toContain('aria-disabled="true"'); expect(saving.html).toContain("is-loading");
    saving.controller.saveDraft(); expect(saving.save).not.toHaveBeenCalled();
  });

  it("offers only the hint to viewers without draft-save rights", async () => {
    const { html, controller, save } = await renderFooter({ hasCards: true });
    expect(html).toContain("starterCards.draftHint"); expect(html).not.toContain('data-testid="starter-save-draft"');
    controller.saveDraft(); expect(save).not.toHaveBeenCalled();
    const empty = await renderFooter({ hasCards: false }); expect(empty.html).not.toContain('class="shortcut-foot"');
  });

  it("gives simultaneously mounted footers distinct reason IDs", async () => {
    const app = createSSRApp({ render: () => h("div", [
      h(StarterDraftFooter, { hasCards: false, canSaveDraft: false }),
      h(StarterDraftFooter, { hasCards: false, canSaveDraft: false }),
    ]) });
    host.controls["el-icon"] = defineComponent({ render: () => null });
    const html = await renderToString(app);
    const ids = [...html.matchAll(/aria-describedby="([^"]+)"/g)].map(match => match[1]);
    expect(ids).toHaveLength(2); expect(new Set(ids).size).toBe(2);
    for (const id of ids) expect(html).toContain(`id="${id}"`);
  });
});
