import { describe, it, expect, vi } from "vitest";
import { effectScope, ref } from "vue";
import { appOptions, useComputerApps, validAppScope } from "./computerApps";
import { canStreamWindow, applicationSupport, canSwitchApps, canUseDesktopFusion, canUseFullDesktop, supportsDesktopPreview } from "./computers";
import { computerApi, type ComputerApps, type ComputerDevice } from "@/api/client";

vi.mock("@/api/client", () => ({ computerApi: { apps: vi.fn() } }));

const app = (name: string, active = false) => ({ name, active });
const snapshot = (active: string): ComputerApps => ({
  apps: [app("Other"), app(active, true), app("Other window 2")], truncated: false,
});

describe("explicit cross-app control", () => {
  it("keeps v5 single-window and requires an eligible managed v6–v20 device to stream across apps", () => {
    const pc: ComputerDevice = { id: "a", name: "Desk", fingerprint: "0123456789abcdef", state: "ready", busy: false,
      capabilities: ["tree", "image", "invoke"], live_control: true, managed: true, client_version: "pogo-win/5" };
    expect(canSwitchApps(pc)).toBe(false);
    expect(canStreamWindow(pc)).toBe(true);
    for (const version of [6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20]) for (const prefix of ["pogo-win/", "pogo-win-test/"]) {
      const current = { ...pc, client_version: prefix + version };
      expect(supportsDesktopPreview({ ...current, preview_capable: true })).toBe(version >= 17);
      expect(supportsDesktopPreview(current)).toBe(false);
      expect(canSwitchApps(current)).toBe(true);
      expect(canSwitchApps({ ...current, pending_actions: 1 })).toBe(version >= 9);
      expect(canUseFullDesktop({ ...current, full_desktop: true, desktop_fusion: true })).toBe(version >= 10);
      expect(canUseFullDesktop({ ...current, desktop_fusion: true })).toBe(false);
      expect(canUseFullDesktop({ ...current, full_desktop: true })).toBe(false);
      expect(canSwitchApps({ ...current, capabilities: ["tree", "image", "set_value"] })).toBe(false);
      expect(canStreamWindow(current)).toBe(true);
      expect(applicationSupport(current)).toBe("supported");
      expect(canStreamWindow({ ...current, live_control: false })).toBe(false);
      expect(canStreamWindow({ ...current, managed: false })).toBe(false);
      expect(canStreamWindow({ ...current, capabilities: ["tree"] })).toBe(false);
      expect(canStreamWindow({ ...current, busy: true })).toBe(false);
    }
  });

  it("offers local desktop analysis only when both the client and gateway support it", () => {
    const pc: ComputerDevice = { id: "a", name: "Desk", fingerprint: "0123456789abcdef", state: "ready", busy: false,
      capabilities: ["tree", "image"], live_control: true, managed: true, client_version: "pogo-win/9", desktop_fusion: true };
    expect(canUseDesktopFusion(pc)).toBe(true);
    expect(canUseDesktopFusion({ ...pc, client_version: "pogo-win-test/9" })).toBe(true);
    for (const patch of [
      { desktop_fusion: undefined }, { desktop_fusion: false }, { client_version: "pogo-win/7" },
      { client_version: "pogo-win/8" }, { client_version: "pogo-win/21" }, { client_version: "pogo-win-test/019" }, { managed: false }, { live_control: false },
      { busy: true }, { capabilities: ["tree"] }, { capabilities: ["image"] },
    ]) expect(canUseDesktopFusion({ ...pc, ...patch })).toBe(false);
  });

  it("only offers uniquely named visible processes and never guesses a foreground window", () => {
    expect(appOptions({ ...snapshot("Front"), truncated: true })).toBeUndefined();
    for (const apps of [
      [], [app("A")], [app("A", true), app("B", true)], [app("A", true), app("a")],
      [app("A ", true)], [app("A", true), ...Array(64).fill(app("B"))],
    ]) expect(appOptions({ apps, truncated: false })).toBeUndefined();
    expect(appOptions({ apps: [app("A"), app("a"), app("B", true), app("C"), app("odd/name"), app("应用")], truncated: false }))
      .toEqual({ foreground: "B", others: ["C"] });
    for (const names of [[], ["A"], ["A", "a"], ["A", "B", "C", "D", "E"],
      ["A", "B "], ["A", ".B"], ["A", "B\u0000"], ["A", "B".repeat(65)]]) expect(validAppScope(names)).toBe(false);
    expect(validAppScope(["A", "B", "C_2-3.1", "_D 1"])).toBe(true);
  });

  it("only loads on opt-in and discards old lists on device change, refresh, dismissal or failure", async () => {
    const target = ref<string>();
    const scope = effectScope();
    const ui = scope.run(() => useComputerApps(target))!;
    const api = vi.mocked(computerApi.apps);
    expect(api).not.toHaveBeenCalled();
    let stale!: (data: ComputerApps) => void;
    api.mockImplementationOnce(() => new Promise(resolve => { stale = resolve; }));
    api.mockResolvedValueOnce(snapshot("Current"));
    target.value = "old";
    expect(ui.pending.value).toBe(true);
    target.value = "current";
    expect(api.mock.calls[0][1]?.aborted).toBe(true);
    expect(api.mock.calls[1][0]).toBe("current");
    stale(snapshot("Stale"));
    await vi.waitFor(() => expect(ui.pending.value).toBe(false));
    expect(ui.options.value?.foreground).toBe("Current");
    expect(ui.scope.value).toBeUndefined();
    ui.selected.value = ["Invalid"];
    expect(ui.scope.value).toBeUndefined();
    ui.selected.value = ["Other"];
    expect(ui.scope.value).toEqual(["Current", "Other"]);
    api.mockRejectedValueOnce(new Error("offline"));
    ui.refresh();
    expect(ui.scope.value).toBeUndefined();
    expect(ui.selected.value).toEqual([]);
    await vi.waitFor(() => expect(ui.pending.value).toBe(false));
    expect(ui.options.value).toBeUndefined();
    api.mockResolvedValueOnce(snapshot("Current"));
    ui.refresh();
    target.value = undefined;
    expect(api.mock.calls[3][1]?.aborted).toBe(true);
    await Promise.resolve();
    expect(ui.options.value).toBeUndefined();
    scope.stop();
  });
});
