import { afterEach, describe, expect, it, vi } from "vitest";
import { effectScope, reactive, type ComputedRef } from "vue";
// The component's setup is run on its own here, without a page: its words and its SSR context are stood in for.
vi.mock("vue", async (original) => ({ ...await original<typeof import("vue")>(), useSSRContext: () => ({ modules: new Set() }) }));
vi.mock("vue-i18n", async (original) => ({ ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: (key: string) => key }) }));
import { AGENT_COLOR_IDS } from "@/theme/agentColors";
import AgentColorPicker from "./AgentColorPicker.vue";

interface Controller { chosen: ComputedRef<number>; resting: ComputedRef<number>; choose(index: number): void; onKey(event: KeyboardEvent, index: number): void }
const scopes: ReturnType<typeof effectScope>[] = [];
function mount(modelValue: string) {
  const props = reactive({ modelValue, labelledby: "x" });
  const emit = vi.fn((_: string, value: string) => { props.modelValue = value; });
  const scope = effectScope(); scopes.push(scope);
  const c = scope.run(() => (AgentColorPicker as unknown as { setup(props: unknown, ctx: unknown): Controller }).setup(props, { emit, expose() {} }))!;
  return { c, emit };
}
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); });
const key = (c: Controller, value: string, index: number) => {
  const event = { key: value, preventDefault: vi.fn() } as unknown as KeyboardEvent;
  c.onKey(event, index);
  return event;
};

describe("choosing an Agent's colour with the keyboard", () => {
  it("moves to the next swatch and chooses it with either arrow, and wraps at the ends", () => {
    const { c, emit } = mount("#5965e8");
    key(c, "ArrowRight", 0);
    expect(emit).toHaveBeenLastCalledWith("update:modelValue", AGENT_COLOR_IDS[1]);
    key(c, "ArrowDown", 1);
    expect(emit).toHaveBeenLastCalledWith("update:modelValue", AGENT_COLOR_IDS[2]);
    key(c, "ArrowLeft", 2);
    key(c, "ArrowUp", 1);
    expect(emit).toHaveBeenLastCalledWith("update:modelValue", AGENT_COLOR_IDS[0]);
    key(c, "ArrowLeft", 0);
    expect(emit).toHaveBeenLastCalledWith("update:modelValue", AGENT_COLOR_IDS[9]);
    key(c, "ArrowRight", 9);
    expect(emit).toHaveBeenLastCalledWith("update:modelValue", AGENT_COLOR_IDS[0]);
  });

  it("goes to either end with Home and End, and leaves every other key to the page", () => {
    const { c, emit } = mount("#d9a036");
    expect(c.chosen.value).toBe(6);
    key(c, "End", 6);
    expect(emit).toHaveBeenLastCalledWith("update:modelValue", AGENT_COLOR_IDS[9]);
    key(c, "Home", 9);
    expect(emit).toHaveBeenLastCalledWith("update:modelValue", AGENT_COLOR_IDS[0]);
    const calls = emit.mock.calls.length;
    for (const other of ["Enter", " ", "Tab", "a", "Escape"]) expect(key(c, other, 0).preventDefault, other).not.toHaveBeenCalled();
    expect(emit.mock.calls.length).toBe(calls);
  });

  it("chooses a swatch that is clicked, and Tab then stops on it", () => {
    const { c, emit } = mount("#5965e8");
    c.choose(4);
    expect(emit).toHaveBeenLastCalledWith("update:modelValue", "#d6474b");
    expect(c.chosen.value).toBe(4);
    expect(c.resting.value).toBe(4);
  });

  it("knows a stored colour whatever its case, and rests on the first while the colour is unknown", () => {
    expect(mount("#2FA37C").c.chosen.value).toBe(1);
    const unknown = mount("#123456").c;
    expect(unknown.chosen.value).toBe(-1);
    expect(unknown.resting.value).toBe(0);
  });
});
