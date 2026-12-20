import { effectScope, nextTick, reactive } from "vue";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Snapshot } from "@/api/types";
import { usePeekComposerSettings } from "./usePeekComposerSettings";

const host = vi.hoisted(() => ({ models: vi.fn(), studioSessionCapabilities: vi.fn(), setModel: vi.fn(), setPolicy: vi.fn() }));
vi.mock("@/api/client", () => ({ api: host }));

const scopes: ReturnType<typeof effectScope>[] = [];
const catalog = ["glm", "kimi", "outside"].map(id => ({ id, provider: "provider", context_window: 100_000, configured: true }));
const allowed = { model: "glm", models: ["glm", "kimi"], skills: [], mcp_servers: [] };
function snapshot(model = "glm", active = false): Snapshot {
  return { run: { model, active }, policy: { mode: "standard" } } as Snapshot;
}

function bind(allowChanges = true) {
  const scope = effectScope();
  scopes.push(scope);
  const selected = reactive({ agentId: "agent", sessionId: "worker-a", allowChanges });
  const view = reactive({ verifiedSession: "worker-a", canDecide: true, snapshot: snapshot() });
  const settings = scope.run(() => usePeekComposerSettings(() => selected, () => view))!;
  return { selected, view, settings };
}

async function settle() {
  await nextTick();
  await nextTick();
  await nextTick();
}

beforeEach(() => {
  vi.resetAllMocks();
  host.models.mockResolvedValue({ models: catalog });
  host.studioSessionCapabilities.mockResolvedValue(allowed);
  host.setModel.mockResolvedValue({ model: "kimi", provider: "provider" });
  host.setPolicy.mockResolvedValue({ mode: "strict" });
});
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); });

describe("right-pane composer settings", () => {
  it("honors the verified worker allowlist and follows its receipts and stream", async () => {
    const { view, settings } = bind();
    await settle();
    expect(host.studioSessionCapabilities).toHaveBeenCalledWith("agent", "worker-a");
    expect(settings.models.value.map(item => item.id)).toEqual(["glm", "kimi"]);
    await settings.switchModel("outside");
    expect(host.setModel).not.toHaveBeenCalled();
    await settings.switchModel("kimi");
    expect(host.setModel).toHaveBeenCalledExactlyOnceWith("worker-a", "kimi");
    expect(settings.model.value).toBe("kimi");
    await settings.pickPolicy("strict");
    expect(host.setPolicy).toHaveBeenCalledExactlyOnceWith("worker-a", "strict");
    expect(settings.policy.value?.mode).toBe("strict");
    view.snapshot = { ...snapshot("other", true), policy: { mode: "plan" } };
    await settle();
    expect(settings.model.value).toBe("other");
    expect(settings.modelLocked.value).toBe(true);
    expect(settings.policy.value?.mode).toBe("plan");
  });

  it("ignores a prior session receipt and locks settings without verified access", async () => {
    const { selected, view, settings } = bind();
    await settle();
    let complete!: (receipt: { model: string; provider: string }) => void;
    host.setModel.mockReturnValueOnce(new Promise<{ model: string; provider: string }>(resolve => { complete = resolve; }));
    const pending = settings.switchModel("kimi");
    selected.sessionId = "worker-b";
    expect(settings.modelLocked.value).toBe(true);
    expect(settings.policyLocked.value).toBe(true);
    view.verifiedSession = "worker-b";
    view.snapshot = snapshot("second");
    await settle();
    complete({ model: "kimi", provider: "provider" });
    await pending;
    expect(settings.model.value).toBe("second");
    expect(host.studioSessionCapabilities.mock.calls).toEqual([["agent", "worker-a"], ["agent", "worker-b"]]);
  });

  it("shows settings without letting non-owners change a shared session", async () => {
    const { settings } = bind(false);
    await settle();
    expect(settings.model.value).toBe("glm");
    expect(settings.policy.value?.mode).toBe("standard");
    expect(settings.modelLocked.value).toBe(true);
    expect(settings.policyLocked.value).toBe(true);
    expect(host.studioSessionCapabilities).not.toHaveBeenCalled();
    await settings.switchModel("kimi");
    await settings.pickPolicy("strict");
    expect(host.setModel).not.toHaveBeenCalled();
    expect(host.setPolicy).not.toHaveBeenCalled();
  });
});
