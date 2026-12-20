import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick, reactive } from "vue";
import type { WorkspaceCopy } from "@/api/webUnits";
import { aBuild } from "./testing";
import { useWorkspaceCopy, type WorkspaceCopyContext } from "./useWorkspaceCopy";

const api = vi.hoisted(() => ({ workspaceCopy: vi.fn(), versions: vi.fn(), workspaceVersion: vi.fn(), workspaceBuild: vi.fn(), build: vi.fn() }));
const confirm = vi.hoisted(() => vi.fn());
vi.mock("@/api/webUnits", async original => ({ ...await original<typeof import("@/api/webUnits")>(), webUnitsApi: api }));
vi.mock("@/components/base", () => ({ confirmAction: confirm }));

const current = (extra: Partial<WorkspaceCopy> = {}): WorkspaceCopy => ({
  found: true, service_id: "orders", name: "Orders", project_root: "web/orders", panel_path: "workspace/web/orders",
  based_on: 3, latest_version: 3, changed_count: 1, source_digest: "sha256:a", can_activate: true, ...extra,
});
const scopeList: ReturnType<typeof effectScope>[] = [];
const words = (key: string, values?: Record<string, unknown>) => [key, ...Object.values(values ?? {})].join(" ");
async function flush() { await Promise.resolve(); await nextTick(); await Promise.resolve(); await nextTick(); }
async function mount(extra: Partial<WorkspaceCopy> = {}) {
  api.workspaceCopy.mockResolvedValue(current(extra));
  const props = reactive<WorkspaceCopyContext>({ sid: "chat", path: "workspace/web/orders/app.go", active: true, unsaved: false, revision: 1 });
  const scope = effectScope(); scopeList.push(scope);
  const saved = vi.fn(), changed = vi.fn();
  const bar = scope.run(() => useWorkspaceCopy(props, words, saved, changed))!;
  await flush();
  return { props, bar, saved, changed };
}
beforeEach(() => { vi.useFakeTimers(); vi.resetAllMocks(); });
afterEach(() => { scopeList.splice(0).forEach(scope => scope.stop()); vi.useRealTimers(); });

describe("a service copy in the file workspace", () => {
  it("lets an editor build, test and save only a candidate, using files on disk", async () => {
    const { props, bar, saved } = await mount({ can_activate: false });
    expect(api.workspaceCopy).toHaveBeenCalledWith("chat", props.path, expect.any(AbortSignal));
    const completed = aBuild(0, { state: "succeeded" });
    api.workspaceBuild.mockResolvedValue({ build: completed });
    api.workspaceVersion.mockResolvedValue({ version: 4, current_version: 1 });
    props.unsaved = true; await bar.build("test"); await bar.save(false);
    expect(api.workspaceBuild).not.toHaveBeenCalled(); expect(api.workspaceVersion).not.toHaveBeenCalled();
    props.unsaved = false;
    await bar.build("build"); await bar.build("test"); await bar.save(true); await bar.save(false);
    for (const purpose of ["build", "test"]) expect(api.workspaceBuild).toHaveBeenCalledWith("orders", "chat", "web/orders", expect.any(String), purpose);
    expect(bar.run.value).toEqual(completed);
    expect(api.workspaceVersion).toHaveBeenCalledExactlyOnceWith("orders", {
      session_id: "chat", project_root: "web/orders", based_on: 3, activate: false, operation_id: expect.any(String), note: words("workspace.saveNote"),
    });
    expect(saved).toHaveBeenCalledOnce();
  });
  it("asks the owner again for the saved candidate whose checks failed and replays its original operation", async () => {
    const { bar } = await mount();
    api.workspaceVersion.mockResolvedValueOnce({ version: 4, current_version: 1, activation_state: "needs_confirmation", failed_checks: ["check-1"] })
      .mockResolvedValueOnce({ version: 4, current_version: 5, activation_state: "superseded" });
    api.workspaceCopy.mockResolvedValue(current({ based_on: 4, latest_version: 5, changed_count: 0 }));
    await bar.save(true);
    const first = api.workspaceVersion.mock.calls[0][1];
    expect(bar.confirmation.value?.result.failed_checks).toEqual(["check-1"]);
    await bar.save(true); expect(api.workspaceVersion).toHaveBeenCalledTimes(1);
    bar.confirmActivation(); await flush();
    expect(api.workspaceVersion).toHaveBeenLastCalledWith("orders", { ...first, based_on: 3, confirm_failed: true });
    expect(bar.confirmation.value).toBeNull(); expect(bar.notice.value).toBe("workspace.superseded v4.0.0 v5.0.0");
  });
  it("follows an asynchronous activation to its outcome using reads, and keeps the actual current version visible on failure", async () => {
    const { bar } = await mount();
    api.workspaceVersion.mockResolvedValue({ version: 4, current_version: 2, activation_state: "starting" });
    api.versions.mockResolvedValueOnce({ versions: [{ number: 4 }], current_version: 2 })
      .mockResolvedValueOnce({ versions: [{ number: 4, outcome: { state: "rolled-back", error: { code: "START_FAILED" } } }], current_version: 2 });
    await bar.save(true); await flush();
    expect(bar.notice.value).toBe("workspace.activating v4.0.0");
    await vi.advanceTimersByTimeAsync(1500);
    expect(api.workspaceVersion).toHaveBeenCalledOnce(); expect(api.versions).toHaveBeenCalledTimes(2);
    expect(bar.problem.value).toContain("workspace.activateFailed v4.0.0"); expect(bar.notice.value).toBe("versionCurrent v2.0.0");
  });
  it("saves a merged copy that fell behind against the latest version, with what the dialog took (ui-details 57)", async () => {
    const { bar } = await mount({ latest_version: 5, can_activate: false });
    await bar.save(false); await bar.save(true, true);
    expect(api.workspaceVersion).not.toHaveBeenCalled();
    const error = Object.assign(new Error("changed again"), { status: 409, code: "VERSION_STALE", details: { details: { conflicts: ["main.go"] } } });
    api.workspaceVersion.mockRejectedValueOnce(error);
    await bar.save(false, true, "  合并了 v5.0.0  ");
    expect(api.workspaceVersion).toHaveBeenCalledExactlyOnceWith("orders", expect.objectContaining({ based_on: 3, resolved_against: 5, activate: false, note: "合并了 v5.0.0" }));
    expect(bar.unresolved.value).toEqual(["main.go"]); expect(bar.retryAction.value).toBeNull();
    expect(confirm).not.toHaveBeenCalled();
  });
  it("reports the existing version after a manual merge already matches its files", async () => {
    const { bar } = await mount({ latest_version: 5 });
    api.workspaceVersion.mockResolvedValue({ version: 5, current_version: 2, already_current: true });
    confirm.mockResolvedValueOnce(true);
    await bar.save(false, true);
    expect(bar.notice.value).toBe("workspace.alreadyCurrent v5.0.0"); expect(bar.problem.value).toBe("");
  });
  it("lets a lost save receipt be retried only with the original operation and base", async () => {
    const { bar } = await mount();
    api.workspaceVersion.mockRejectedValueOnce(new Error("disconnected")).mockResolvedValueOnce({ version: 4, current_version: 1 });
    api.workspaceCopy.mockResolvedValue(current({ based_on: 4, latest_version: 4, changed_count: 0 }));
    await bar.save(false); expect(bar.disabled.value).toBe(true);
    bar.retryAction.value!(); await flush();
    expect(api.workspaceVersion.mock.calls[1]).toEqual(api.workspaceVersion.mock.calls[0]); expect(bar.notice.value).toBe("workspace.saved v4.0.0");
  });
  it("refreshes on an external edit with the same changed count, and drops actions after access is revoked", async () => {
    const { props, bar, changed } = await mount();
    api.workspaceCopy.mockResolvedValueOnce(current({ source_digest: "sha256:b" }));
    props.revision++; await nextTick(); await vi.advanceTimersByTimeAsync(151);
    expect(changed).toHaveBeenCalledOnce(); expect(bar.copy.value?.source_digest).toBe("sha256:b");
    api.workspaceCopy.mockRejectedValueOnce(Object.assign(new Error("missing"), { status: 404 }));
    await vi.advanceTimersByTimeAsync(12000); expect(bar.copy.value).toBeNull();
    await bar.save(false); expect(api.workspaceVersion).not.toHaveBeenCalled();
  });
  it("discards slow responses when the reader switches to another conversation", async () => {
    const { props, bar, saved } = await mount();
    let finish!: (value: unknown) => void;
    api.workspaceVersion.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
    const save = bar.save(false);
    props.sid = "another-chat"; api.workspaceCopy.mockResolvedValueOnce({ found: false }); await flush();
    finish({ version: 4, current_version: 1 }); await save;
    expect(saved).not.toHaveBeenCalled(); expect(bar.notice.value).toBe(""); expect(bar.copy.value).toBeNull();
  });
});
