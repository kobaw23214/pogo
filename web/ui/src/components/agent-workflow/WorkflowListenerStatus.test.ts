import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { renderToString } from "vue/server-renderer";
import { createSSRApp, effectScope, nextTick, reactive, type ComputedRef } from "vue";
import WorkflowListenerStatus from "./WorkflowListenerStatus.vue";

const api = vi.hoisted(() => ({ sources: vi.fn(), list: vi.fn() }));
vi.mock("@/api/mcpEvents", () => ({ mcpEvents: api }));
vi.mock("vue-i18n", () => ({ useI18n: () => ({ t: (k: string) => k, te: () => true }) }));
vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), useSSRContext: () => ({ modules: new Set() }) }));
const scopes: ReturnType<typeof effectScope>[] = [];
const flush = async () => { await Promise.resolve(); await nextTick(); await Promise.resolve(); };
function mount() {
  const props = reactive({ agentId: "a", workflowId: "w", published: true, visible: true });
  const scope = effectScope();
  scopes.push(scope);
  const vm = scope.run(() => (WorkflowListenerStatus as unknown as {
    setup(input: typeof props, ctx: unknown): {status: ComputedRef<string>};
  }).setup(props, { emit() {}, expose() {} }))!;
  return {props, vm};
}
beforeEach(() => {
  vi.useFakeTimers(); vi.resetAllMocks();
  api.sources.mockResolvedValue({ enabled: true });
  api.list.mockResolvedValue({ subscriptions: [] });
});
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); vi.useRealTimers(); });

describe("dataflow listener status", () => {
  it("renders a named, noninteractive status with a single visible label", async () => {
    const html = await renderToString(createSSRApp(WorkflowListenerStatus, {agentId:"a", workflowId:"w", published:true, visible:false}));
    expect(html).toContain('role="status"');
    expect(html).toContain('aria-label="mcpEvents.listenStatus"');
    expect(html).not.toContain("<button");
    expect(html).not.toContain(">mcpEvents.listenStatus<");
  });
  it("shows the real states of multiple bindings, distinguishes a disabled global switch and recovers from an error", async () => {
    api.list.mockResolvedValue({subscriptions:[{state:"reconnecting"},{state:"active"},{state:"active"},{state:"archived"}]});
    const { vm } = mount(); expect(vm.status.value).toBe("common.loading"); await flush();
    expect(vm.status.value).toBe("mcpEvents.states.active × 2 · mcpEvents.states.reconnecting × 1");
    api.sources.mockResolvedValueOnce({enabled:false}); await vi.advanceTimersByTimeAsync(5000);
    expect(vm.status.value).toBe("mcpEvents.listenOff");
    api.list.mockRejectedValueOnce(new Error("temporarily unavailable")); await vi.advanceTimersByTimeAsync(5000);
    expect(vm.status.value).toBe("mcpEvents.listenUnavailable");
    api.list.mockResolvedValue({subscriptions:[]}); await vi.advanceTimersByTimeAsync(5000);
    expect(vm.status.value).toBe("mcpEvents.noBinding");
  });
  it("ignores a previous workflow response and stops polling while the sheet is hidden", async () => {
    let resolve!: (v: object) => void;
    api.list.mockImplementationOnce(() => new Promise(done => { resolve = done; }));
    api.list.mockResolvedValue({subscriptions:[{state:"paused_version"}]});
    const { vm, props } = mount(); props.workflowId = "next"; await flush(); await flush();
    expect(api.list).toHaveBeenLastCalledWith("a", "next");
    expect(vm.status.value).toBe("mcpEvents.states.paused_version");
    resolve({subscriptions:[{state:"active"}]}); await flush();
    expect(vm.status.value).toBe("mcpEvents.states.paused_version");
    props.visible = false; await flush(); await vi.advanceTimersByTimeAsync(16000);
    expect(api.list).toHaveBeenCalledTimes(2);
  });
});
