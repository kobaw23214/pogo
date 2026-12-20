import { afterEach, describe, expect, it, vi } from "vitest";
import { effectScope, reactive, ref, type ComputedRef, type Ref } from "vue";
// The picker's setup is run on its own here, without a page: its words, its SSR context
// and the shared icon library are stood in for.
vi.mock("vue", async (original) => ({ ...await original<typeof import("vue")>(), useSSRContext: () => ({ modules: new Set() }) }));
vi.mock("vue-i18n", async (original) => ({ ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: (key: string) => key }) }));
const hidden = { agents: [] as string[] };
vi.mock("@/agent/uiIcons", () => ({
  customUIIcons: () => [],
  hiddenUIBuiltins: (module: "agents") => hidden[module] ?? [],
  refreshUIIcons: async () => null,
  uiIconName: () => "",
  uiIconPaths: ref({}),
  ensureUIIcon: () => undefined,
}));
import { AGENT_ICONS } from "@/components/agentIcons";
import StarterIconPicker from "./StarterIconPicker.vue";

interface Controller {
  options: ComputedRef<string[]>; open: Ref<boolean>; active: Ref<number>; panelWidth: ComputedRef<string | number>;
  popperOptions: { strategy: string; modifiers: { name: string; options: { padding: number } }[] }; popperStyle: ComputedRef<Record<string, string>>;
  show(): void; onKey(event: KeyboardEvent): void; iconLabel(name: string): string; onHidden(): void;
}
const scopes: ReturnType<typeof effectScope>[] = [];
function mount(props: Record<string, unknown>) {
  const scope = effectScope(); scopes.push(scope);
  const c = scope.run(() => (StarterIconPicker as unknown as { setup(props: unknown, ctx: unknown): Controller })
    .setup(reactive({ module: "starters", allowNone: true, color: "#5965e8", disabled: false, ...props }), { emit: vi.fn(), expose() {} }))!;
  return c;
}
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); hidden.agents = []; });
const press = (c: Controller, key: string) => c.onKey({ key, preventDefault: vi.fn(), stopPropagation: vi.fn() } as unknown as KeyboardEvent);

describe("the icon panel of an Agent's editor", () => {
  it("offers the thirty marks in their order, and no 'none'", () => {
    const c = mount({ modelValue: "spark", label: "图标", module: "agents", allowNone: false });
    expect(c.options.value).toEqual([...AGENT_ICONS]);
  });

  it("leaves out the marks an admin has hidden, but keeps the one the Agent has", () => {
    hidden.agents = ["music", "heart"];
    const c = mount({ modelValue: "heart", label: "图标", module: "agents", allowNone: false });
    expect(c.options.value).not.toContain("music");
    expect(c.options.value[c.options.value.length - 1]).toBe("heart");
    expect(c.options.value).toHaveLength(29);
  });

  it("names each mark with the Agent's own words, and is wider than the opening-card panel but never wider than the window", () => {
    const agents = mount({ modelValue: "spark", label: "图标", module: "agents", allowNone: false });
    for (const name of AGENT_ICONS) expect(agents.iconLabel(name)).toBe(`agentEditor.appearance.icons.${name}`);
    expect(agents.panelWidth.value).toBe("min(384px, calc(100vw - 24px))");
    // A narrower frame than the default 12px leaves the names under the tiles more room.
    expect(agents.popperStyle.value.padding).toBe("8px");
    // An opening card's picker is as it was.
    const starters = mount({ modelValue: "", label: "图标" });
    expect(starters.panelWidth.value).toBe(300);
    expect(starters.popperStyle.value.padding).toBeUndefined();
    expect(starters.iconLabel("search")).toBe("studioManagement.text309");
  });

  // Tab in the panel: Element Plus closes it and gives focus back to the button. The picker hears of it,
  // so ↓ on the button opens the panel again rather than "closing" one that is already gone.
  it("knows when Element Plus has closed the panel itself", () => {
    const c = mount({ modelValue: "spark", label: "图标", module: "agents", allowNone: false });
    c.show();
    expect(c.open.value).toBe(true);
    c.onHidden();
    expect(c.open.value).toBe(false);
    c.show();
    expect(c.open.value).toBe(true);
  });

  // On a phone the panel is pushed back inside the window; it stops 12px short of the edge rather than on it.
  it("keeps the panel off the window's edges", () => {
    const c = mount({ modelValue: "spark", label: "图标", module: "agents", allowNone: false });
    expect(c.popperOptions.strategy).toBe("fixed");
    expect(c.popperOptions.modifiers).toContainEqual({ name: "preventOverflow", options: { padding: 12 } });
  });

  it("opens on the Agent's mark and moves a row of six with up and down", () => {
    const c = mount({ modelValue: "file", label: "图标", module: "agents", allowNone: false });
    c.show();
    expect(c.open.value).toBe(true);
    expect(c.active.value).toBe(6);
    press(c, "ArrowDown");
    expect(c.options.value[c.active.value]).toBe("database");
    press(c, "ArrowRight");
    expect(c.options.value[c.active.value]).toBe("server");
    press(c, "ArrowUp");
    press(c, "ArrowUp");
    expect(c.options.value[c.active.value]).toBe("search");
    // Up from the first row, and down from the last, stay where they are: a grid does not jump to its ends.
    press(c, "ArrowUp");
    expect(c.options.value[c.active.value]).toBe("search");
    press(c, "End");
    expect(c.options.value[c.active.value]).toBe("heart");
    press(c, "ArrowLeft");
    press(c, "ArrowLeft");
    press(c, "ArrowDown");
    expect(c.options.value[c.active.value]).toBe("map");
    // Left and right still stop at the ends.
    press(c, "Home");
    press(c, "ArrowLeft");
    expect(c.active.value).toBe(0);
    press(c, "Escape");
    expect(c.open.value).toBe(false);
  });
});
