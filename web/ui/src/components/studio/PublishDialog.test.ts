import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, type ComputedRef, type Ref } from "vue";
import type { PlatformAgent } from "@/agent/platformTypes";

const list = vi.hoisted(() => vi.fn());
vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), useSSRContext: () => ({ modules: new Set() }) }));
vi.mock("vue-i18n", async original => ({ ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: (key: string) => key }) }));
vi.mock("@/api/agentWorkflows", () => ({ agentWorkflowsApi: { list } }));
vi.mock("@/api/client", () => ({ token: "fixture-only" }));
vi.mock("@/components/AgentAvatar.vue", () => ({ default: { render: () => null } }));
vi.mock("@/components/base", () => ({ confirmAction: vi.fn(), PgSegmented: { render: () => null } }));
import PublishDialog from "./PublishDialog.vue";

type Dialog = {
  open(agent: PlatformAgent): void;
  onClosed(): void;
  surface: Ref<"chat" | "workflows">;
  workflowId: Ref<string>;
  workflows: Ref<{ id: string; name: string }[]>;
  loadError: Ref<boolean>;
  retry: Ref<number>;
  url: ComputedRef<string>;
  urlWithKey: ComputedRef<string>;
  snippet: ComputedRef<string>;
  copiedKind: Ref<string | null>;
  copy(kind: "link" | "link-key" | "iframe"): Promise<void>;
};

const writeText = vi.fn();
const ready = { id: "a", status: "ready" } as PlatformAgent;
let scope: ReturnType<typeof effectScope>;
let dialog: Dialog;
beforeEach(() => {
  vi.stubGlobal("window", { location: { origin: "https://pogo.example", search: "?token=fixture-only" } });
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  scope = effectScope();
  const component = PublishDialog as unknown as { setup(props: unknown, ctx: unknown): Dialog };
  dialog = scope.run(() => component.setup({ canManage: true }, { emit: vi.fn(), expose() {} }))!;
});
afterEach(() => {
  scope.stop();
  vi.resetAllMocks();
  vi.unstubAllGlobals();
});

describe("Publish and embed", () => {
  it("keeps the original chat by default and loads only the chosen Agent's workflows on demand", async () => {
    dialog.open({ ...ready, status: "draft" });
    expect(dialog.url.value).toBe("");
    dialog.open(ready);
    expect(dialog.url.value).toBe("https://pogo.example/a/a");
    expect(dialog.urlWithKey.value).toBe("https://pogo.example/a/a?token=fixture-only");
    expect(dialog.snippet.value).toContain('/a/a?embed=1"');
    expect(list).not.toHaveBeenCalled();
    list.mockResolvedValueOnce({ ok: true, agent_id: "a", workflows: [
      { id: "f_1", name: "Example", agent_id: "a", steps: [{ value: "private" }] },
      { id: "f_2", archived: true }, { id: "f_3", deleted: true },
      { id: "f_4", agent_id: "other" }, { id: "../bad" },
    ] });
    dialog.surface.value = "workflows";
    await Promise.resolve();
    expect(list).toHaveBeenCalledWith("a", expect.any(AbortSignal));
    expect(dialog.workflows.value).toEqual([{ id: "f_1", name: "Example" }]);
    expect(dialog.url.value).toBe("https://pogo.example/a/a/workflows");
    expect(dialog.urlWithKey.value).toBe("");
    await dialog.copy("link-key");
    expect(writeText).not.toHaveBeenCalled();
    await dialog.copy("link");
    expect(writeText).toHaveBeenLastCalledWith(dialog.url.value);
    expect(dialog.copiedKind.value).toBe("link");
    dialog.workflowId.value = "f_1";
    expect(dialog.copiedKind.value).toBeNull();
    expect(dialog.url.value).toBe("https://pogo.example/a/a/workflows/f_1");
    await dialog.copy("iframe");
    expect(writeText).toHaveBeenLastCalledWith(dialog.snippet.value);
    expect(dialog.snippet.value).toContain('/a/a/workflows/f_1?embed=1"');
    expect(dialog.snippet.value).not.toMatch(/token|fixture-only|private/);
    dialog.onClosed();
    dialog.open(ready);
    expect(dialog.surface.value).toBe("chat");
    expect(dialog.workflowId.value).toBe("");
    expect(dialog.workflows.value).toEqual([]);
  });

  it("still supports list links after an error and ignores late responses after close", async () => {
    list.mockRejectedValueOnce(new Error("timeout"));
    dialog.open(ready);
    dialog.surface.value = "workflows";
    await Promise.resolve();
    expect(dialog.loadError.value).toBe(true);
    expect(dialog.snippet.value).toContain('/a/a/workflows?embed=1"');
    let finish!: (value: unknown) => void;
    list.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    dialog.retry.value++;
    const signal = list.mock.calls[1]![1] as AbortSignal;
    dialog.onClosed();
    expect(signal.aborted).toBe(true);
    list.mockResolvedValueOnce({ ok: true, workflows: [{ id: "current", name: "Current" }] });
    dialog.open({ ...ready, id: "b" });
    dialog.surface.value = "workflows";
    await Promise.resolve();
    finish({ ok: true, workflows: [{ id: "prior" }] });
    await Promise.resolve();
    expect(dialog.workflows.value).toEqual([{ id: "current", name: "Current" }]);
    expect(dialog.url.value).toBe("https://pogo.example/a/b/workflows");
  });
});
