import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick } from "vue";
import type { WorkspacePreview } from "@/api/webUnits";

const api = vi.hoisted(() => ({ workspacePreview: vi.fn(), startWorkspacePreview: vi.fn(), stopWorkspacePreview: vi.fn() }));
vi.mock("@/api/webUnits", async original => ({ ...await original<typeof import("@/api/webUnits")>(), webUnitsApi: api }));
const { forgetWorkspacePreviews, useWorkspacePreview } = await import("./workspacePreviews");

const ID = "wp_0123456789abcdef0123456789abcdef";
const at = (state: WorkspacePreview["state"], extra: Partial<WorkspacePreview> = {}): WorkspacePreview => ({ preview_id: ID, state, ...extra });
const key = { sid: "s1", serviceId: "wu_1", root: "orders" };
const flush = async () => { for (let i = 0; i < 6; i++) await Promise.resolve(); await nextTick(); };

beforeEach(() => { vi.useFakeTimers(); for (const fn of Object.values(api)) fn.mockReset(); });
afterEach(() => { forgetWorkspacePreviews(); vi.useRealTimers(); });

describe("a working copy's preview, as the bar, its tab and a card read it (ui-details 57)", () => {
  it("is asked of the server once however many show it, and quicker while it builds", async () => {
    api.workspacePreview.mockResolvedValue(at("building"));
    const scope = effectScope();
    const [bar, tab] = scope.run(() => [useWorkspacePreview(() => key), useWorkspacePreview(() => key)])!;
    await flush();
    expect(api.workspacePreview).toHaveBeenCalledTimes(1);
    expect(bar.preview.value?.state).toBe("building"); expect(tab.preview.value).toBe(bar.preview.value);
    expect(bar.since.value).toBeGreaterThan(0);
    api.workspacePreview.mockResolvedValue(at("ready", { ready: true, generation: 1 }));
    await vi.advanceTimersByTimeAsync(1000); await flush();
    expect(api.workspacePreview).toHaveBeenCalledTimes(2); expect(tab.started.value).toBe(true);
    // Running: every five seconds.
    await vi.advanceTimersByTimeAsync(4000); await flush();
    expect(api.workspacePreview).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(1000); await flush();
    expect(api.workspacePreview).toHaveBeenCalledTimes(3);
    scope.stop();
    await vi.advanceTimersByTimeAsync(30_000);
    expect(api.workspacePreview).toHaveBeenCalledTimes(3);
  });

  it("says when a newer start of the page is up, and not for the first", async () => {
    api.workspacePreview.mockResolvedValue(at("ready", { ready: true, generation: 1 }));
    const scope = effectScope();
    const view = scope.run(() => useWorkspacePreview(() => key))!;
    await flush();
    expect(view.updated.value).toBe(0);
    api.workspacePreview.mockResolvedValue(at("building", { ready: true, generation: 1 }));
    await vi.advanceTimersByTimeAsync(5000); await flush();
    expect(view.updated.value).toBe(0);
    api.workspacePreview.mockResolvedValue(at("ready", { ready: true, generation: 2 }));
    await vi.advanceTimersByTimeAsync(1000); await flush();
    expect(view.updated.value).toBeGreaterThan(0);
    scope.stop();
  });

  it("starts with one operation however often it is asked, and keeps it when the answer was lost", async () => {
    api.workspacePreview.mockResolvedValue(at("inactive"));
    api.startWorkspacePreview.mockRejectedValueOnce(new Error("disconnected")).mockResolvedValueOnce(at("queued"));
    const scope = effectScope();
    const view = scope.run(() => useWorkspacePreview(() => key))!;
    await flush();
    await expect(view.start()).rejects.toThrow("disconnected");
    await view.start(); await flush();
    expect(api.startWorkspacePreview).toHaveBeenCalledTimes(2);
    expect(api.startWorkspacePreview.mock.calls[0]).toEqual(api.startWorkspacePreview.mock.calls[1]);
    expect(view.preview.value?.state).toBe("queued");
    scope.stop();
  });

  it("is gone where the copy is not this account's any more", async () => {
    api.workspacePreview.mockRejectedValue(Object.assign(new Error("not found"), { status: 404 }));
    const scope = effectScope();
    const view = scope.run(() => useWorkspacePreview(() => key))!;
    await flush();
    expect(view.gone.value).toBe(true); expect(view.preview.value).toBeUndefined();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(api.workspacePreview).toHaveBeenCalledTimes(1);
    scope.stop();
  });
});
