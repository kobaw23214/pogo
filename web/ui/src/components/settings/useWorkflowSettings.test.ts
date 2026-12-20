import { afterEach, describe, expect, it, vi } from "vitest";
import { effectScope } from "vue";
import type { WorkflowSettingsInfo } from "@/api/types";
import { useWorkflowSettings } from "./useWorkflowSettings";

const host = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn(), toast: vi.fn() }));
vi.mock("@/api/client", () => ({ api: { getWorkflowSettings: host.get, saveWorkflowSettings: host.put } }));
vi.mock("@/components/base", () => ({ toast: host.toast }));
vi.mock("vue-i18n", async (original) => ({
  ...(await original<typeof import("vue-i18n")>()),
  useI18n: () => ({ t: (key: string) => key }),
}));

/** What the server says with nothing saved: two hours, at most a day. */
const DEFAULT: WorkflowSettingsInfo = { time_limit_minutes: 0, default_minutes: 120, effective_minutes: 120, max_minutes: 1440 };
/** What it says once 90 minutes are saved. */
const NINETY: WorkflowSettingsInfo = { ...DEFAULT, time_limit_minutes: 90, effective_minutes: 90 };

const scopes: { stop(): void }[] = [];
async function loaded(info: WorkflowSettingsInfo) {
  const scope = effectScope();
  scopes.push(scope);
  const store = scope.run(() => useWorkflowSettings())!;
  host.get.mockResolvedValueOnce(info);
  await store.loadWorkflow();
  return store;
}

afterEach(() => {
  while (scopes.length) scopes.pop()!.stop();
  vi.resetAllMocks();
});

describe("the workflow page's store", () => {
  it("puts the limit in force into the field and has nothing to save", async () => {
    const store = await loaded(NINETY);
    expect(host.get).toHaveBeenCalledOnce();
    expect(store.workflow.value).toEqual(NINETY);
    expect(store.workflowMinutes.value).toBe(90);
    expect(store.workflowDirty.value).toBe(false);
    expect(store.workflowChangeCount.value).toBe(0);
    expect(store.workflowLoading.value).toBe(false);
    expect(store.workflowError.value).toBe("");
  });

  it("saves the default as 0, so the setting follows the default", async () => {
    const store = await loaded(NINETY);
    store.workflowMinutes.value = 120;
    expect(store.workflowDirty.value).toBe(true);
    expect(store.workflowChangeCount.value).toBe(1);
    host.put.mockResolvedValueOnce(DEFAULT);
    await store.saveWorkflow();
    expect(host.put).toHaveBeenCalledExactlyOnceWith(0);
    expect(store.workflow.value).toEqual(DEFAULT);
    expect(store.workflowMinutes.value).toBe(120);
    expect(store.workflowChangeCount.value).toBe(0);
    expect(host.toast).toHaveBeenCalledExactlyOnceWith("settingsDialog.workflowSaved", { tone: "success" });
  });

  it("saves any other number of minutes as it is, and takes the answer as the new snapshot", async () => {
    const store = await loaded(DEFAULT);
    store.workflowMinutes.value = 45;
    const answer = { ...DEFAULT, time_limit_minutes: 45, effective_minutes: 45 };
    host.put.mockResolvedValueOnce(answer);
    expect(store.workflowSaving.value).toBe(false);
    const saving = store.saveWorkflow();
    expect(store.workflowSaving.value).toBe(true);
    await saving;
    expect(store.workflowSaving.value).toBe(false);
    expect(host.put).toHaveBeenCalledExactlyOnceWith(45);
    expect(store.workflow.value).toEqual(answer);
    expect(store.workflowMinutes.value).toBe(45);
    expect(store.workflowDirty.value).toBe(false);
  });

  it("refuses what is not a whole number of minutes within the server's bound, without a request", async () => {
    const store = await loaded({ ...DEFAULT, max_minutes: 600 });
    for (const typed of [0, -5, 601, 1441, 1.5, ""]) {
      store.workflowMinutes.value = typed;
      await store.saveWorkflow();
      expect(store.workflowMinutes.value, String(typed)).toBe(typed);
      expect(store.workflowDirty.value, String(typed)).toBe(true);
    }
    expect(host.put).not.toHaveBeenCalled();
    expect(host.toast).toHaveBeenCalledTimes(6);
    for (const call of host.toast.mock.calls) expect(call).toEqual(["settingsDialog.workflowTimeLimitBad", { tone: "error" }]);
    // The bounds themselves are taken.
    for (const edge of [1, 600]) {
      host.put.mockResolvedValueOnce({ ...DEFAULT, max_minutes: 600, time_limit_minutes: edge, effective_minutes: edge });
      store.workflowMinutes.value = edge;
      await store.saveWorkflow();
    }
    expect(host.put.mock.calls).toEqual([[1], [600]]);
  });

  it("keeps what was typed and shows why when the save fails", async () => {
    const store = await loaded(DEFAULT);
    store.workflowMinutes.value = 300;
    const refusal = "workflow time limit applied for this run but prefs.json would not load (bad json); the change was not persisted";
    host.put.mockRejectedValueOnce(new Error(refusal));
    await store.saveWorkflow();
    expect(store.workflowError.value).toBe(refusal);
    expect(store.workflowMinutes.value).toBe(300);
    expect(store.workflow.value).toEqual(DEFAULT);
    expect(store.workflowChangeCount.value).toBe(1);
    expect(store.workflowSaving.value).toBe(false);
    expect(host.toast).not.toHaveBeenCalled();

    // Saving again clears the line once it goes through.
    host.put.mockResolvedValueOnce({ ...DEFAULT, time_limit_minutes: 300, effective_minutes: 300 });
    await store.saveWorkflow();
    expect(host.put.mock.calls).toEqual([[300], [300]]);
    expect(store.workflowError.value).toBe("");
    expect(store.workflowChangeCount.value).toBe(0);
  });

  it("says in its own words that a 409 applied without being kept, and shows the limit now in force", async () => {
    const store = await loaded(DEFAULT);
    store.workflowMinutes.value = 300;
    host.put.mockRejectedValueOnce(Object.assign(new Error("workflow time limit applied for this run but prefs.json would not load"), { status: 409 }));
    host.get.mockResolvedValueOnce({ ...DEFAULT, effective_minutes: 300 });
    await store.saveWorkflow();
    expect(store.workflowError.value).toBe("settingsDialog.workflowTimeLimitNotKept");
    expect(store.workflow.value?.effective_minutes).toBe(300);
    expect(store.workflowMinutes.value).toBe(300);
    expect(host.get).toHaveBeenCalledTimes(2);
  });

  it("drops an edit back to the limit in force", async () => {
    const store = await loaded(NINETY);
    store.workflowMinutes.value = 30;
    expect(store.workflowDirty.value).toBe(true);
    store.discardWorkflow();
    expect(store.workflowMinutes.value).toBe(90);
    expect(store.workflowDirty.value).toBe(false);
    expect(host.put).not.toHaveBeenCalled();
  });

  it("has nothing to save or discard when the limit could not be read", async () => {
    const scope = effectScope();
    scopes.push(scope);
    const store = scope.run(() => useWorkflowSettings())!;
    host.get.mockRejectedValueOnce(new Error("admin only"));
    await store.loadWorkflow();
    expect(store.workflow.value).toBeNull();
    expect(store.workflowError.value).toBe("admin only");
    expect(store.workflowLoading.value).toBe(false);
    expect(store.workflowChangeCount.value).toBe(0);
    store.discardWorkflow();
    await store.saveWorkflow();
    expect(host.put).not.toHaveBeenCalled();
    expect(host.toast).not.toHaveBeenCalled();
  });
});
