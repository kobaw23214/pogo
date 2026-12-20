import { afterEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, effectScope, h, nextTick, reactive, ref, type Component, type ComputedRef, type Ref, type WritableComputedRef } from "vue";
import { renderToString } from "vue/server-renderer";
import { cardDisclosureKey, createCardDisclosureState, type CardDisclosureState } from "@/agent/cardDisclosure";
import { gt, i18n, setLocale } from "@/i18n";

vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), useId: () => "thinking-test", useSSRContext: () => ({ modules: new Set() }) }));
vi.mock("vue-i18n", async original => ({ ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: (key: string) => gt(key) }) }));
vi.mock("./Chevron.vue", () => ({ default: defineComponent({ props: ["open"], setup: props => () => h("span", { "data-chevron-open": props.open }) }) }));
import ThinkingBlock from "./ThinkingBlock.vue";
import StreamTailWindow from "./StreamTailWindow.vue";

const scopes: ReturnType<typeof effectScope>[] = [];
afterEach(() => { scopes.splice(0).forEach(scope => scope.stop()); vi.unstubAllGlobals(); setLocale("zh-CN"); });
setLocale("zh-CN");
async function render(props: Record<string, unknown>, state?: CardDisclosureState, configure?: (c: Controller) => void) {
  const component = { ...ThinkingBlock, setup(props: unknown, context: unknown) {
    const c = (ThinkingBlock as unknown as { setup(props: unknown, context: unknown): Controller }).setup(props, context);
    configure?.(c);
    return c;
  } } as Component;
  const app = createSSRApp({ render: () => h(component, { id: "m1", text: "first fragment", streaming: true, ...props }) }).use(i18n);
  if (state) app.provide(cardDisclosureKey, state);
  return renderToString(app);
}
interface Controller {
  expanded: WritableComputedRef<boolean>;
  fullOpen: ComputedRef<boolean>;
  whole: Ref<boolean>;
  showingWhole: ComputedRef<boolean>;
  overflowing: Ref<boolean>;
  showCollapse: ComputedRef<boolean>;
  collapseLabel: ComputedRef<string>;
  viewportWidth: Ref<number>;
  viewportHeight: Ref<number>;
  body: Ref<HTMLElement | null>;
  toggle(): void;
  collapse(): void;
  onScroll(): void;
  onWheel(event: Pick<WheelEvent, "deltaY">): void;
  onKeydown(event: Pick<KeyboardEvent, "key">): void;
}
function mount(extra: Record<string, unknown> = {}, state = createCardDisclosureState(() => "session-a")) {
  const props = reactive({ id: "m1", text: "first", streaming: true, compact: false, ...extra });
  const app = createSSRApp({}); app.provide(cardDisclosureKey, state);
  const scope = effectScope(); scopes.push(scope);
  const c = app.runWithContext(() => scope.run(() => (ThinkingBlock as unknown as { setup(props: unknown, context: unknown): Controller }).setup(props, { emit: vi.fn(), expose() {} })))!;
  return { props, c, state };
}

describe("thinking text presentation", () => {
  it("lets the reader close a located thought and reveals the same thought again on a new request", async () => {
    const { props, c, state } = mount({ streaming: false, reveal: true, revealVersion: 1 });
    expect(c.fullOpen.value).toBe(true);
    expect(state.choice("m1:thinking")).toBeUndefined();
    c.toggle(); await nextTick();
    expect(c.fullOpen.value).toBe(false);
    expect(state.choice("m1:thinking")).toBe(false);
    Object.assign(props, { revealVersion: 2 }); await nextTick();
    expect(c.fullOpen.value).toBe(true);
    expect(state.choice("m1:thinking")).toBe(false);
  });
  it("holds only the rows there are while a thought is still short", async () => {
    expect(await render({ text: "正在" })).toContain("--stw-lines:1");
    expect(await render({ text: "第一行\n第二行" })).toContain("--stw-lines:2");
  });
  it("allows three preview rows in a tall window and fewer in shorter windows", async () => {
    for (const [height, lines] of [[900, 3], [640, 3], [639, 2], [480, 2], [479, 1]]) {
      expect(await render({ text: "one\ntwo\nthree\nfour" }, undefined, c => { c.viewportHeight.value = height!; })).toContain(`--stw-lines:${lines}`);
    }
  });
  it("shows an unfinished first fragment immediately under a row that says it is thinking", async () => {
    const html = await render({ text: "正在" });
    expect(html).toContain("正在"); expect(html).toContain("思考中"); expect(html).toContain('data-tool-kind="thinking"');
    expect(html).toContain('aria-expanded="false"'); expect(html).not.toContain("每句话");
    // Board 15: none of the old labels.
    for (const label of ["最近片段", "完整思考原文", "进行中"]) expect(html).not.toContain(label);
  });
  it("says it is thinking once: folded under the run's status line, only the newest rows show", async () => {
    const html = await render({ text: "第一行\n第二行", bare: true });
    expect(html).not.toContain('data-tool-kind="thinking"'); expect(html).not.toContain("思考中");
    expect(html).toContain("第二行"); expect(html).toContain("--stw-lines:2");
  });
  it("leaves thinking under a second out of the process, unless everything is shown", async () => {
    expect(await render({ text: "quick", streaming: false, durationMs: 400 })).not.toContain("quick");
    expect(await render({ text: "quick", streaming: false, durationMs: 400 })).not.toContain("thinking-block");
    expect(await render({ text: "quick", streaming: false, durationMs: 400, fullDetails: true })).toContain("quick");
    expect(await render({ text: "slow", streaming: false, durationMs: 1400 })).toContain("1 秒");
  });
  it("renders the actual latest rows while streaming and settles to a single header line", async () => {
    const text = Array.from({ length: 25 }, (_, n) => `fixture row ${n}`).join("\n");
    const live = await render({ text, streaming: true });
    // Collapsed while it thinks: at most the last three rows (board 15).
    for (const row of [22, 23, 24]) expect(live).toContain(`fixture row ${row}<`);
    expect(live).not.toContain("fixture row 21<"); expect(live).not.toContain("fixture row 0<");
    expect(live).toContain("--stw-lines:3");
    expect(live).not.toContain('class="thinking-full"');
    const settled = await render({ text, streaming: false, durationMs: 3400 });
    expect(settled).not.toContain("fixture row 24"); expect(settled).toContain(">思考<");
    expect(settled).toContain('data-tool-kind="thinking"'); expect(settled).toContain("3 秒"); expect(settled).toContain('aria-expanded="false"');
  });
  it("keeps verbatim text in the clamped body and escapes returned HTML", async () => {
    const state = createCardDisclosureState(() => "session-a"); state.set("m1:thinking", true);
    const text = '  original\ttext\n<script>alert(1)</script>\nFINAL_PART';
    const html = await render({ text, streaming: false, durationMs: 0 }, state);
    expect(html).toContain('aria-label="思考的全文"'); expect(html).toContain('aria-expanded="true"'); expect(html).toContain(">收起<");
    expect(html).toContain("  original\ttext\n&lt;script&gt;alert(1)&lt;/script&gt;\nFINAL_PART"); expect(html).not.toMatch(/\d+ms|\d\.\ds/);
    expect(html).not.toContain("<script>"); expect(html).not.toContain('class="stw"');
  });
  it("opens with three lines outside the Tab order, and makes the whole text focusable", async () => {
    const state = createCardDisclosureState(() => "session-a"); state.set("m1:thinking", true);
    const clamped = await render({ streaming: false }, state);
    const previewBody = clamped.match(/<div[^>]*class="[^"]*\bthinking-full\b[^>]*>/)?.[0];
    expect(previewBody).toContain("clamped"); expect(previewBody).not.toContain("tabindex");
    expect(previewBody).toContain('role="region"'); expect(previewBody).toContain('aria-label="思考的全文"');
    const overflowing = await render({ streaming: false }, state, c => { c.overflowing.value = true; });
    expect(overflowing).toMatch(/<button[^>]*class="thinking-collapse"[^>]*aria-controls="thinking-test"[^>]*aria-expanded="false"[^>]*>展开全文<\/button>/);
    const whole = await render({ streaming: false }, state, c => { c.whole.value = true; });
    const fullBody = whole.match(/<div[^>]*class="[^"]*\bthinking-full\b[^>]*>/)?.[0];
    expect(fullBody).not.toContain("clamped"); expect(fullBody).toContain('tabindex="0"');
    expect(whole).toMatch(/class="thinking-collapse"[^>]*aria-expanded="true"[^>]*>收起<\/button>/);
  });
  it("closes the step from the whole-text button and reopens it with three lines", async () => {
    const { c } = mount({ streaming: false });
    c.toggle(); c.overflowing.value = true; c.collapse(); await nextTick();
    expect(c.whole.value).toBe(true); expect(c.collapseLabel.value).toBe("收起");
    c.collapse(); await nextTick();
    expect(c.fullOpen.value).toBe(false); expect(c.whole.value).toBe(false);
    c.toggle(); await nextTick();
    expect(c.fullOpen.value).toBe(true); expect(c.showingWhole.value).toBe(false);
    c.whole.value = true; c.toggle(); await nextTick();
    expect(c.fullOpen.value).toBe(false); expect(c.whole.value).toBe(false);
  });
  it("reveals a located thought directly as whole text", async () => {
    const html = await render({ streaming: false, reveal: true });
    const body = html.match(/<div[^>]*class="[^"]*\bthinking-full\b[^>]*>/)?.[0];
    expect(body).not.toContain("clamped"); expect(body).toContain('tabindex="0"');
    const { c } = mount({ reveal: true });
    expect(c.showingWhole.value).toBe(true);
    c.toggle(); c.toggle(); await nextTick();
    expect(c.showingWhole.value).toBe(false);
  });
  it("starts full-details mode with three lines and lets Show less return to them", async () => {
    const html = await render({ fullDetails: true, text: "one\ntwo\nthree\nfour" });
    expect(html).toMatch(/class="[^"]*\bclamped\b[^"]*\bthinking-full\b/); expect(html).not.toContain("thinking-collapse");
    const whole = await render({ fullDetails: true }, undefined, c => { c.whole.value = true; });
    expect(whole).toMatch(/class="thinking-collapse"[^>]*aria-expanded="true"[^>]*>收起全文<\/button>/);
    const { c } = mount({ fullDetails: true, streaming: false });
    const el = { scrollHeight: 200, clientHeight: 72, scrollTop: 0 }; c.body.value = el as HTMLElement; await nextTick();
    expect(c.showCollapse.value).toBe(true); expect(c.collapseLabel.value).toBe("展开全文");
    c.collapse(); el.clientHeight = 200; await nextTick();
    expect(c.showingWhole.value).toBe(true); expect(c.collapseLabel.value).toBe("收起全文"); expect(c.overflowing.value).toBe(false);
    c.collapse(); expect(c.showCollapse.value).toBe(true); // Keep the same button until the clamped body is measured.
    el.clientHeight = 72; await nextTick();
    expect(c.showingWhole.value).toBe(false); expect(c.fullOpen.value).toBe(true); expect(c.showCollapse.value).toBe(true);
    c.body.value = { scrollHeight: 72, clientHeight: 72, scrollTop: 0 } as HTMLElement; await nextTick();
    expect(c.showCollapse.value).toBe(false);
  });
  it("never shows the text button in compact mode", async () => {
    for (const extra of [{}, { fullDetails: true }, { reveal: true }]) {
      const html = await render({ compact: true, ...extra }, undefined, c => { c.whole.value = true; c.overflowing.value = true; });
      expect(html).not.toContain("thinking-collapse");
    }
  });
  it("keeps compact mode a recent preview without overwriting a chosen full view", async () => {
    const state = createCardDisclosureState(() => "session-a"); state.set("m1:thinking", true);
    const compact = await render({ compact: true }, state); expect(compact).toContain('class="stw thinking-recent"'); expect(compact).not.toContain("aria-expanded");
    expect(state.choice("m1:thinking")).toBe(true);
    expect(await render({ compact: false }, state)).toContain('aria-expanded="true"');
  });
  it("does not publish temporary live ids, and preserves explicit choices after completion", async () => {
    const { props, c, state } = mount({ id: "live" }); c.toggle(); expect(c.fullOpen.value).toBe(true); expect(state.choice("live:thinking")).toBeUndefined();
    props.id = "m1"; await nextTick(); expect(c.fullOpen.value).toBe(false);
    c.toggle(); props.streaming = false; await nextTick(); expect(c.fullOpen.value).toBe(true); expect(state.choice("m1:thinking")).toBe(true);
    c.toggle(); props.text += " later"; await nextTick(); expect(c.fullOpen.value).toBe(false);
  });
  it("retains choices when remounting but isolates the session being displayed", async () => {
    const sid = ref("session-a"), state = createCardDisclosureState(() => sid.value); state.set("m1:thinking", true);
    expect(await render({}, state)).toContain('aria-expanded="true"'); sid.value = "session-b";
    expect(await render({}, state)).toContain('aria-expanded="false"'); sid.value = "session-a";
    expect(await render({}, state)).toContain('aria-expanded="true"');
  });
  it("keeps legacy StreamTailWindow props compatible without requiring playback timers", async () => {
    const html = await renderToString(createSSRApp({ render: () => h(StreamTailWindow, { text: "newest fragment", streaming: false, lines: 2, maxUnits: 80, paceMs: 420 }) }));
    expect(html).toContain("newest fragment"); expect(html).toContain("--stw-lines:2");
  });
  it("keeps the last unfinished fragment visible when the same live tail stops", async () => {
    const props = reactive({ text: "short first", streaming: true, lines: 3, maxUnits: 72, paceMs: 420 });
    const scope = effectScope(); scopes.push(scope);
    const controller = scope.run(() => (StreamTailWindow as unknown as {
      setup(props: unknown, context: unknown): { visible: ComputedRef<Array<{ text: string }>> };
    }).setup(props, { emit: vi.fn(), expose() {} }))!;
    expect(controller.visible.value.map(line => line.text)).toEqual(["short first"]);
    props.text += "\nfinal unfinished fragment"; props.streaming = false; await nextTick();
    const visible = controller.visible.value;
    expect(visible[visible.length - 1]?.text).toBe("final unfinished fragment");
  });
});

describe("three-line thinking measurements", () => {
  it("shows the newest lines while streaming, then the opening lines after completion", async () => {
    const { props, c } = mount();
    const el = { scrollHeight: 1000, clientHeight: 72, scrollTop: 250 }; c.body.value = el as HTMLElement;
    c.toggle(); await nextTick(); expect(el.scrollTop).toBe(1000); expect(c.overflowing.value).toBe(true);
    el.scrollHeight = 1400; props.text += " append"; await nextTick(); expect(el.scrollTop).toBe(1400);
    props.streaming = false; await nextTick(); expect(el.scrollTop).toBe(0);
    c.toggle(); el.scrollTop = 400; c.toggle(); await nextTick(); expect(el.scrollTop).toBe(0);
  });
  it("remeasures text, window and body size changes, and disconnects its observer on disposal", async () => {
    const observe = vi.fn(), disconnect = vi.fn();
    let resize: ResizeObserverCallback;
    vi.stubGlobal("ResizeObserver", class {
      constructor(callback: ResizeObserverCallback) { resize = callback; }
      observe = observe;
      disconnect = disconnect;
    });
    const { props, c } = mount({ streaming: false }); c.toggle();
    const el = { scrollHeight: 73, clientHeight: 72, scrollTop: 40 }; c.body.value = el as HTMLElement; await nextTick();
    expect(observe).toHaveBeenCalledWith(c.body.value); expect(c.overflowing.value).toBe(false); expect(el.scrollTop).toBe(0);
    el.scrollHeight = 74; props.text += " append"; await nextTick(); expect(c.overflowing.value).toBe(true);
    el.clientHeight = 74; c.viewportWidth.value = 1000; await nextTick(); expect(c.overflowing.value).toBe(false);
    el.scrollHeight = 200; c.viewportHeight.value = 480; await nextTick(); expect(c.overflowing.value).toBe(true);
    el.clientHeight = 200; resize!([], {} as ResizeObserver); expect(c.overflowing.value).toBe(false);
    scopes[scopes.length - 1]!.stop(); expect(disconnect).toHaveBeenCalledOnce();
  });
  it("preserves whole-text scroll intent while the three-line preview moves", async () => {
    const { props, c } = mount({ fullDetails: true, streaming: false });
    const el = { scrollHeight: 1000, clientHeight: 72, scrollTop: 0 }; c.body.value = el as HTMLElement; await nextTick();
    c.collapse(); await nextTick(); await nextTick(); el.scrollTop = 300; c.onScroll();
    c.collapse(); await nextTick(); expect(el.scrollTop).toBe(0);
    c.onScroll(); c.onWheel({ deltaY: -10 }); c.onKeydown({ key: "Home" });
    props.streaming = true; props.text += " append"; await nextTick(); expect(el.scrollTop).toBe(1000);
    c.onScroll(); c.collapse(); await nextTick(); await nextTick(); expect(el.scrollTop).toBe(300);
  });
  it("ignores preview wheel and key events when the whole text was following its tail", async () => {
    const { props, c } = mount({ fullDetails: true });
    const el = { scrollHeight: 1000, clientHeight: 200, scrollTop: 0 }; c.body.value = el as HTMLElement; await nextTick();
    c.collapse(); await nextTick(); await nextTick(); el.scrollTop = 800; c.onScroll();
    c.collapse(); await nextTick();
    c.onWheel({ deltaY: -10 }); c.onKeydown({ key: "Home" });
    el.scrollHeight = 1400; props.text += " append"; await nextTick(); c.onScroll();
    c.collapse(); await nextTick(); await nextTick(); expect(el.scrollTop).toBe(1400);
  });
});

describe("full thinking scroll intent", () => {
  it("follows a large append when the reader was at the bottom before the DOM grows", async () => {
    const { props, c } = mount(); c.toggle(); c.whole.value = true; await nextTick();
    const el = { scrollHeight: 1000, clientHeight: 200, scrollTop: 800 }; c.body.value = el as HTMLElement; c.onScroll();
    props.text += " a large append"; await nextTick(); el.scrollHeight = 2400; await nextTick();
    expect(el.scrollTop).toBe(2400);
  });
  it("does not pull a reader back down after they scroll up between patch and follow", async () => {
    const { props, c } = mount(); c.toggle(); c.whole.value = true; await nextTick();
    const el = { scrollHeight: 1000, clientHeight: 200, scrollTop: 800 }; c.body.value = el as HTMLElement; c.onScroll();
    props.text += " append"; await nextTick(); el.scrollHeight = 2400; el.scrollTop = 450; c.onScroll(); await nextTick();
    expect(el.scrollTop).toBe(450);
  });
  it("preserves a manually selected position and does not collapse when streaming stops", async () => {
    const { props, c } = mount(); c.toggle(); c.whole.value = true; await nextTick();
    const el = { scrollHeight: 1000, clientHeight: 200, scrollTop: 300 }; c.body.value = el as HTMLElement; c.onScroll();
    props.text += " append"; props.streaming = false; await nextTick(); await nextTick();
    expect(el.scrollTop).toBe(300); expect(c.fullOpen.value).toBe(true);
  });
  it("honors upward wheel and keyboard intentions before an actual scroll event arrives", async () => {
    for (const interrupt of [(c: Controller) => c.onWheel({ deltaY: -10 }), (c: Controller) => c.onKeydown({ key: "PageUp" })]) {
      const { props, c } = mount(); c.toggle(); c.whole.value = true; await nextTick();
      const el = { scrollHeight: 1000, clientHeight: 200, scrollTop: 800 }; c.body.value = el as HTMLElement; c.onScroll();
      props.text += " append"; await nextTick(); el.scrollHeight = 2400; interrupt(c); await nextTick();
      expect(el.scrollTop).toBe(800);
    }
  });
});
