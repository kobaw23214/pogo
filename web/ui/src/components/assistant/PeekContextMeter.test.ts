import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, effectScope, h, reactive, type Ref } from "vue";
import { renderToString } from "vue/server-renderer";
import { emptyLive, type Snapshot } from "@/api/types";

const host = vi.hoisted(() => ({ compact: vi.fn(), toast: vi.fn() }));
vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), useSSRContext: () => ({ modules: new Set() }) }));
vi.mock("@/api/client", () => ({ api: { compact: host.compact } }));
vi.mock("@/api/delegated", () => ({ isDelegatedEmbed: false }));
vi.mock("@/components/base", () => ({ toast: host.toast }));
vi.mock("vue-i18n", () => ({ useI18n: () => ({ t: (key: string) => key }) }));
vi.mock("../ContextMeter.vue", () => ({ default: defineComponent({
  props: ["sessionId", "used", "window"],
  setup: props => () => h("div", { "data-session-id": props.sessionId }, `${props.used}/${props.window}`),
}) }));

import PeekContextMeter from "./PeekContextMeter.vue";

const snapshot = (fields: Partial<Snapshot> = {}): Snapshot => ({
  seq: 1, messages: [{ id: "message", role: "user", content: [{ type: "text", text: "Read the report" }] }],
  results: {}, live: emptyLive(), policy: { mode: "standard" }, usage: { input: 7000, output: 100 },
  context_tokens: 2000, run: { active: false, context_window: 200000, working_window: 100000 }, ...fields,
});
const initial = () => ({ sessionId: "peek-one", verifiedSession: "peek-one", canCompact: true, snapshot: snapshot() });
const scopes: ReturnType<typeof effectScope>[] = [];
beforeEach(() => { host.compact.mockReset().mockResolvedValue({}); host.toast.mockReset(); });
afterEach(() => { scopes.splice(0).forEach(scope => scope.stop()); });

function controller(fields: Partial<ReturnType<typeof initial>> = {}) {
  const scope = effectScope();
  scopes.push(scope);
  const props = reactive({ ...initial(), ...fields });
  type Controls = { compact: () => Promise<void>; compacting: Ref<boolean> };
  const controls = scope.run(() => (PeekContextMeter as unknown as { setup: (props: unknown, context: unknown) => Controls }).setup(props, { expose() {} }))!;
  return { props, ...controls };
}

describe("peek conversation context", () => {
  it("renders the shared meter with the viewed session's prompt and working window", async () => {
    const props = initial();
    const html = await renderToString(createSSRApp(PeekContextMeter, props));
    expect(html).toMatch(/data-session-id="peek-one"[^>]*>2000\/100000/);
    const switched = await renderToString(createSSRApp(PeekContextMeter, { ...props, sessionId: "peek-two" }));
    expect(switched).not.toContain("2000/100000");
  });

  it("compacts only an idle, verified session with permission", async () => {
    await controller({ verifiedSession: "other" }).compact();
    await controller({ canCompact: false }).compact();
    await controller({ snapshot: snapshot({ run: { active: true } }) }).compact();
    await controller({ snapshot: snapshot({ compacting: { auto: true, started_at: 5 } }) }).compact();
    expect(host.compact).not.toHaveBeenCalled();
    await controller().compact();
    expect(host.compact).toHaveBeenCalledExactlyOnceWith("peek-one");
  });

  it("clears state on switch and ignores a previous session's late failure", async () => {
    let fail!: (error: Error) => void;
    host.compact.mockReturnValueOnce(new Promise((_resolve, reject) => { fail = reject; }));
    const view = controller();
    const first = view.compact();
    expect(view.compacting.value).toBe(true);
    Object.assign(view.props, { sessionId: "peek-two", verifiedSession: "peek-two" });
    expect(view.compacting.value).toBe(false);
    await view.compact();
    fail(new Error("old request failed"));
    await first;
    expect(host.compact.mock.calls).toEqual([["peek-one"], ["peek-two"]]);
    expect(host.toast).not.toHaveBeenCalled();
  });
});
