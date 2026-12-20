import { describe, expect, it, vi } from "vitest";
import { effectScope, ref } from "vue";
import { computerApi, type ComputerModels } from "@/api/client";
import { compatibilityHint, draftVisionOptions, useComputerVision, visionOptions } from "./computerVision";

vi.mock("@/api/client", () => ({ computerApi: { models: vi.fn() } }));

const model = { id: "fast", provider: "example" };
const list = { current: "primary", models: [model] };

describe("computer vision recipients", () => {
  it("only presents known compatibility states and translates reasons from a fixed set", () => {
    expect(compatibilityHint(model)).toBeUndefined();
    for (const compatibility of ["unknown", "ready"] as const) {
      expect(compatibilityHint({ ...model, compatibility, reason: "model_schema" })).toBeUndefined();
    }
    expect(compatibilityHint({ ...model, compatibility: "adapted", reason: "model_parameters" }))
      .toEqual({ label: "computer.adapted", hint: "computer.adaptedHint", warning: false });
    expect(compatibilityHint({ ...model, compatibility: "unsupported", reason: "model_tools" }))
      .toEqual({ label: "computer.unsupported", hint: "runNotice.reason.computerModelTools", warning: true });
    for (const reason of [undefined, "provider secret", "__proto__", "toString"]) {
      expect(compatibilityHint({ ...model, compatibility: "unsupported", reason } as ComputerModels["models"][number])?.hint)
        .toBe("runNotice.reason.computerModelIncompatible");
    }
  });
  it("only previews configured vision models in a new draft", () => {
    const candidate = { ...model, sees_images: true, configured: true, context_window: 8000 };
    expect(draftVisionOptions([candidate, { ...candidate, configured: false }, { ...candidate, sees_images: false },
      { ...candidate, placeholder: true }])).toEqual([model]);
  });
  it("rejects stale, ambiguous, or anonymous policies", () => {
    expect(visionOptions(list, "primary")).toEqual([model]);
    expect(visionOptions(list, "other")).toBeUndefined();
    for (const bad of [{ ...model, id: " " }, { ...model, provider: "" }, { ...model, provider: "another" }]) {
      expect(visionOptions({ ...list, models: [model, bad] }, "primary")).toBeUndefined();
    }
  });
  it("only requests models in the active live picker and drops stale responses", async () => {
    const enabled = ref(false), sid = ref<string | null>("old"), primary = ref("primary");
    const scope = effectScope();
    const ui = scope.run(() => useComputerVision(enabled, sid, primary, ref([])))!;
    const api = vi.mocked(computerApi.models);
    let stale!: (p: ComputerModels) => void;
    api.mockImplementationOnce(() => new Promise(resolve => { stale = resolve; }));
    api.mockResolvedValueOnce(list);
    expect(api).not.toHaveBeenCalled();
    enabled.value = true;
    expect(ui.pending.value).toBe(true);
    sid.value = "current";
    expect(api.mock.calls[0][1]?.aborted).toBe(true);
    stale({ ...list, models: [{ ...model, id: "stale" }] });
    await vi.waitFor(() => expect(ui.pending.value).toBe(false));
    expect(ui.options.value).toEqual([model]);
    api.mockRejectedValueOnce(new Error("offline"));
    ui.refresh();
    expect(ui.options.value).toBeUndefined();
    await vi.waitFor(() => expect(ui.failed.value).toBe(true));
    api.mockResolvedValueOnce(list);
    ui.refresh();
    enabled.value = false;
    expect(api.mock.calls[3][1]?.aborted).toBe(true);
    await Promise.resolve();
    expect(ui.options.value).toBeUndefined();
    sid.value = null;
    enabled.value = true;
    expect(api).toHaveBeenCalledTimes(4);
    expect(ui.options.value).toEqual([]);
    scope.stop();
  });
});
