import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick, reactive, ref, type ComputedRef, type Ref } from "vue";
import { api } from "@/api/client";
import type { ManagedMemoryCatalog, MemoryNote, MemoryOverview, MemoryOverviewPref, MemoryOverviewScope } from "@/api/types";
import MemoryPreferences from "./MemoryPreferences.vue";

vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), useId: () => "memory-details", useSSRContext: () => ({ modules: new Set() }) }));
vi.mock("vue-i18n", async original => ({ ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: (key: string, values?: Record<string, unknown>) => values ? `${key}:${JSON.stringify(values)}` : key, locale: ref("en") }) }));
vi.mock("@/api/client", () => ({ api: {
  memoryOverview: vi.fn(), setMemoryPaused: vi.fn(), setMemoryReadGlobal: vi.fn(), deleteMemoryPreference: vi.fn(), clearMemory: vi.fn(),
  managedMemoryCatalog: vi.fn(),
} }));
vi.mock("./ConfirmDialog.vue", () => ({ default: {} }));
vi.mock("./MemoryManager.vue", () => ({ default: {} }));

const pref: MemoryOverviewPref = { id: "weekly-report", title: "Weekly report", text: "Three sections.", quote: "from now on weekly reports in three sections", saved_at: "2026-11-08T02:00:00Z" };
function overview(): MemoryOverview {
  return { paused: false, inspect: false, scopes: [
    { id: "user", scope: "user", notes: 2, modified: "2026-11-09T01:00:00Z", prefs: [] },
    { id: "agent:ag_a", scope: "agent", agent_id: "ag_a", label: "Writer", notes: 12, modified: "2026-11-10T01:00:00Z", prefs: [{ ...pref }] },
    { id: "agent:ag_b", scope: "agent", agent_id: "ag_b", label: "Analyst", notes: 0, prefs: [] },
  ] };
}
interface Controller {
  overview: Ref<MemoryOverview | null>;
  memoryOn: ComputedRef<boolean>;
  readGlobal: ComputedRef<boolean>;
  prefScopes: ComputedRef<MemoryOverviewScope[]>;
  memoryScopes: ComputedRef<MemoryOverviewScope[]>;
  noteCount: ComputedRef<number>;
  prefCount: ComputedRef<number>;
  tab: Ref<"library" | "preferences">;
  query: Ref<string>;
  shownScopes: ComputedRef<MemoryOverviewScope[]>;
  shownPrefs: ComputedRef<{ scope: MemoryOverviewScope; prefs: MemoryOverviewPref[] }[]>;
  searchNotes: Ref<Map<string, MemoryNote[]> | null>;
  listedNotes(scope: MemoryOverviewScope): MemoryNote[];
  changeTab(tab: "library" | "preferences"): void;
  notice: Ref<{ kind: string; text: string } | null>;
  confirm: Ref<{ ask: () => Promise<boolean> } | null>;
  inspecting: Ref<boolean>;
  expandedScopeId: Ref<string>;
  detailNotes: Ref<MemoryNote[]>;
  detailLoading: Ref<boolean>;
  detailError: Ref<string>;
  setOn(value: boolean): Promise<void>;
  setGlobal(value: boolean): Promise<void>;
  deletePref(scope: MemoryOverviewScope, pref: MemoryOverviewPref): Promise<void>;
  clear(scope: MemoryOverviewScope): Promise<void>;
  toggleInspect(): Promise<void>;
  confirmLeave(): Promise<boolean>;
  toggleScope(scope: MemoryOverviewScope): void;
}
const scopes: ReturnType<typeof effectScope>[] = [];
function mount(initialAgentId?: string) {
  const props = reactive({ active: true, initialAgentId });
  const emit = vi.fn();
  const scope = effectScope(); scopes.push(scope);
  const controller = scope.run(() => (MemoryPreferences as unknown as { setup(props: unknown, context: unknown): Controller }).setup(props, { emit, expose() {} }))!;
  return { controller, emit, props };
}
async function ready(initialAgentId?: string) {
  const mounted = mount(initialAgentId);
  await vi.waitFor(() => expect(mounted.controller.overview.value).not.toBeNull());
  return mounted;
}
beforeEach(() => {
  vi.mocked(api.memoryOverview).mockReset().mockImplementation(async () => overview());
  vi.mocked(api.setMemoryPaused).mockReset().mockImplementation(async paused => ({ paused }));
  vi.mocked(api.setMemoryReadGlobal).mockReset().mockImplementation(async readGlobal => ({ read_global: readGlobal }));
  vi.mocked(api.deleteMemoryPreference).mockReset().mockResolvedValue(undefined);
  vi.mocked(api.clearMemory).mockReset().mockResolvedValue({ removed: 12 });
  vi.mocked(api.managedMemoryCatalog).mockReset().mockResolvedValue({ scopes: [], auto_generate: false, auto_generate_editable: false });
});
afterEach(() => { scopes.splice(0).forEach(scope => scope.stop()); });

describe("memory and preferences", () => {
  it("shows the switch, preferences and per-memory summaries before opening a row", async () => {
    const { controller } = await ready();
    expect(controller.memoryOn.value).toBe(true);
    expect(controller.prefScopes.value.map(s => s.id)).toEqual(["agent:ag_a"]);
    // Empty memories have nothing to clear and are not listed; Agents first.
    expect(controller.memoryScopes.value.map(s => s.id)).toEqual(["agent:ag_a", "user"]);
    expect(controller.inspecting.value).toBe(false);
    expect(api.managedMemoryCatalog).not.toHaveBeenCalled();
  });

  it("lists the Agent it was opened for first, even with nothing kept", async () => {
    const { controller } = await ready("ag_b");
    expect(controller.memoryScopes.value.map(s => s.id)).toEqual(["agent:ag_b", "agent:ag_a", "user"]);
  });

  it("turns memory off and on for the user", async () => {
    const { controller } = await ready();
    await controller.setOn(false);
    expect(api.setMemoryPaused).toHaveBeenCalledWith(true);
    expect(controller.memoryOn.value).toBe(false);
    await controller.setOn(true);
    expect(api.setMemoryPaused).toHaveBeenLastCalledWith(false);
    expect(controller.memoryOn.value).toBe(true);
  });

  it("keeps each Agent to its own memory until the user lets them read the others'", async () => {
    const { controller } = await ready();
    // Off when the server does not say: an older server keeps memory apart too.
    expect(controller.readGlobal.value).toBe(false);
    await controller.setGlobal(true);
    expect(api.setMemoryReadGlobal).toHaveBeenCalledWith(true);
    expect(controller.readGlobal.value).toBe(true);
    expect(controller.memoryOn.value).toBe(true);
    vi.mocked(api.setMemoryReadGlobal).mockRejectedValueOnce(new Error("offline"));
    await controller.setGlobal(false);
    expect(controller.readGlobal.value).toBe(true);
    expect(controller.notice.value).toEqual({ kind: "error", text: "offline" });
    await controller.setGlobal(false);
    expect(api.setMemoryReadGlobal).toHaveBeenLastCalledWith(false);
    expect(controller.readGlobal.value).toBe(false);
    expect(api.setMemoryPaused).not.toHaveBeenCalled();
  });

  it("deletes a preference only once confirmed", async () => {
    const { controller } = await ready();
    const ask = vi.fn().mockResolvedValueOnce(false).mockResolvedValueOnce(true);
    controller.confirm.value = { ask };
    const scope = controller.prefScopes.value[0];
    await controller.deletePref(scope, scope.prefs[0]);
    expect(api.deleteMemoryPreference).not.toHaveBeenCalled();
    await controller.deletePref(scope, scope.prefs[0]);
    expect(api.deleteMemoryPreference).toHaveBeenCalledExactlyOnceWith("agent:ag_a", "weekly-report");
    expect(controller.prefScopes.value).toHaveLength(0);
    expect(controller.notice.value?.kind).toBe("success");
  });

  it("clears a memory once confirmed and says when a consolidation is running", async () => {
    const { controller } = await ready();
    controller.confirm.value = { ask: vi.fn().mockResolvedValue(true) };
    vi.mocked(api.clearMemory).mockRejectedValueOnce(Object.assign(new Error("busy"), { status: 409 }));
    const writer = controller.memoryScopes.value[0];
    await controller.clear(writer);
    expect(controller.notice.value).toEqual({ kind: "error", text: "memoryPanel.clearBusy" });
    expect(writer.notes).toBe(12);
    await controller.clear(writer);
    expect(api.clearMemory).toHaveBeenLastCalledWith("agent:ag_a");
    expect(controller.memoryScopes.value.map(s => s.id)).toEqual(["user"]);
    expect(controller.notice.value?.kind).toBe("success");
  });

  it("opens the notes manager only for those allowed to troubleshoot, and asks before leaving it", async () => {
    vi.mocked(api.memoryOverview).mockResolvedValueOnce({ ...overview(), inspect: true });
    const { controller } = await ready();
    expect(controller.overview.value?.inspect).toBe(true);
    await controller.toggleInspect();
    expect(controller.inspecting.value).toBe(true);
    expect(await controller.confirmLeave()).toBe(true); // nothing mounted to ask
  });

  const note: MemoryNote = { path: "fact.md", type: "project", content: "Kept fact\n", modified: "2026-11-10T01:00:00Z", origin: "session", size_bytes: 10 };
  function catalog(id: string): ManagedMemoryCatalog {
    return { scopes: [{ id, scope: id === "user" ? "user" : "agent", directory: "", writable: true, notes: [note, { ...note, path: "pref-weekly-report.md" }, { ...note, path: "pref-inactive.md" }] }], auto_generate: false, auto_generate_editable: false };
  }
  function pendingCatalog() {
    let finish!: (data: ManagedMemoryCatalog) => void;
    let fail!: (err: Error) => void;
    vi.mocked(api.managedMemoryCatalog).mockReturnValueOnce(new Promise<ManagedMemoryCatalog>((resolve, reject) => {
      finish = resolve;
      fail = reject;
    }));
    return { finish, fail };
  }

  it("searches only overview scopes and ordinary notes using one catalog snapshot per search", async () => {
    const { controller: c } = await ready();
    const writer = c.memoryScopes.value[0];
    const data = catalog(writer.id);
    data.scopes[0].notes[0] = { ...note, description: "发布端口" };
    data.scopes.push(
      { id: "user", scope: "user", directory: "", writable: true, notes: [{ ...note, path: "setup.md", content: "发布端口 9090" }] },
      { id: "agent:unlisted", scope: "agent", directory: "", writable: true, notes: [{ ...note, content: "excluded fixture" }] },
    );
    vi.mocked(api.managedMemoryCatalog).mockResolvedValueOnce(data);
    await c.toggleInspect();
    expect(c.inspecting.value).toBe(false);
    expect(api.managedMemoryCatalog).not.toHaveBeenCalled();
    c.query.value = "  发布端口 ";
    await nextTick();
    await vi.waitFor(() => expect(c.shownScopes.value.map(s => s.id)).toEqual([writer.id, "user"]));
    expect(c.searchNotes.value?.has("agent:unlisted")).toBe(false);
    expect(c.listedNotes(writer).map(n => n.path)).toEqual(["fact.md"]);
    c.toggleScope(writer);
    expect(c.expandedScopeId.value).toBe(writer.id);
    c.query.value = "WRITER";
    await nextTick();
    expect(c.expandedScopeId.value).toBe("");
    expect(c.shownScopes.value.map(s => s.id)).toEqual([writer.id]);
    expect(c.listedNotes(writer).map(n => n.path)).toEqual(["fact.md", "pref-inactive.md"]);
    for (const text of ["pref-weekly-report.md", "excluded fixture"]) {
      c.query.value = text;
      await nextTick();
      expect(c.shownScopes.value).toEqual([]);
    }
    c.query.value = "SETUP.MD";
    await nextTick();
    expect(c.shownScopes.value.map(s => s.id)).toEqual(["user"]);
    expect(c.noteCount.value).toBe(14);
    expect(c.prefCount.value).toBe(1);
    expect(api.managedMemoryCatalog).toHaveBeenCalledTimes(1);
  });

  it("filters preferences by Agent, title, text or original quote without fetching note bodies", async () => {
    const { controller: c } = await ready();
    c.changeTab("preferences");
    await nextTick();
    for (const query of ["writer", "Weekly Report", "three sections.", "FROM NOW ON"]) {
      c.query.value = query;
      await nextTick();
      expect(c.shownPrefs.value.map(g => g.prefs.map(p => p.id))).toEqual([[pref.id]]);
    }
    c.query.value = "not present";
    await nextTick();
    expect(c.shownPrefs.value).toEqual([]);
    c.changeTab("library");
    await nextTick();
    expect(c.tab.value).toBe("library");
    expect(c.query.value).toBe("");
    expect(api.managedMemoryCatalog).not.toHaveBeenCalled();
  });

  it("discards an old search when a cleared query starts a new request", async () => {
    const { controller: c } = await ready();
    const old = pendingCatalog();
    const fresh = pendingCatalog();
    c.query.value = "fact";
    await nextTick();
    expect(c.detailLoading.value).toBe(true);
    c.query.value = "  ";
    await nextTick();
    expect(c.detailLoading.value).toBe(false);
    c.query.value = "inactive";
    await nextTick();
    expect(api.managedMemoryCatalog).toHaveBeenCalledTimes(2);
    old.finish(catalog("agent:ag_a"));
    await nextTick();
    expect(c.searchNotes.value).toBeNull();
    expect(c.detailLoading.value).toBe(true);
    fresh.finish(catalog("user"));
    await vi.waitFor(() => expect(c.shownScopes.value.map(s => s.id)).toEqual(["user"]));
  });

  it.each(["preferences", "deactivate", "inspector"] as const)("drops pending search results when leaving for %s", async destination => {
    vi.mocked(api.memoryOverview).mockResolvedValueOnce({ ...overview(), inspect: true });
    const { controller: c, props } = await ready();
    const request = pendingCatalog();
    c.query.value = "fact";
    await nextTick();
    expect(c.detailLoading.value).toBe(true);
    if (destination === "preferences") c.changeTab("preferences");
    else if (destination === "inspector") await c.toggleInspect();
    else props.active = false;
    await nextTick();
    if (destination === "preferences") request.fail(new Error("stale catalog error"));
    else request.finish(catalog("agent:ag_a"));
    await nextTick();
    expect(c.query.value).toBe("");
    expect(c.detailLoading.value).toBe(false);
    expect(c.detailError.value).toBe("");
    expect(c.searchNotes.value).toBeNull();
    expect(c.detailNotes.value).toEqual([]);
  });

  it("invalidates search and preserves preferences when a memory is cleared", async () => {
    const { controller: c } = await ready();
    const writer = c.memoryScopes.value[0];
    const request = pendingCatalog();
    c.query.value = "fact";
    await nextTick();
    expect(c.detailLoading.value).toBe(true);
    c.confirm.value = { ask: vi.fn().mockResolvedValue(true) };
    await c.clear(writer);
    await nextTick();
    request.finish(catalog(writer.id));
    await nextTick();
    expect(c.query.value).toBe("");
    expect(c.searchNotes.value).toBeNull();
    expect(c.shownScopes.value.map(s => s.id)).toEqual(["user"]);
    expect(c.noteCount.value).toBe(2);
    expect(c.prefCount.value).toBe(1);
  });

  it("does not repeat preferences in force, but keeps ordinary notes with a preference filename", async () => {
    const { controller } = await ready();
    vi.mocked(api.managedMemoryCatalog).mockResolvedValueOnce(catalog("agent:ag_a"));
    controller.toggleScope(controller.memoryScopes.value[0]);
    await vi.waitFor(() => expect(controller.detailLoading.value).toBe(false));
    expect(controller.detailNotes.value.map(n => n.path)).toEqual(["fact.md", "pref-inactive.md"]);
  });

  it("ignores a read that finishes after another row was opened", async () => {
    const { controller } = await ready("ag_b");
    let finish!: (value: ManagedMemoryCatalog) => void;
    vi.mocked(api.managedMemoryCatalog).mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    controller.toggleScope(controller.memoryScopes.value[1]); // Writer
    controller.toggleScope(controller.memoryScopes.value[0]); // Analyst
    await vi.waitFor(() => expect(controller.detailLoading.value).toBe(false));
    finish(catalog("agent:ag_a"));
    await Promise.resolve();
    expect(controller.expandedScopeId.value).toBe("agent:ag_b");
    expect(controller.detailNotes.value).toEqual([]);
  });

  it("does not restore notes from an in-flight read after clearing the opened memory", async () => {
    const { controller } = await ready();
    let finish!: (value: ManagedMemoryCatalog) => void;
    vi.mocked(api.managedMemoryCatalog).mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    const writer = controller.memoryScopes.value[0];
    controller.toggleScope(writer);
    controller.confirm.value = { ask: vi.fn().mockResolvedValue(true) };
    await controller.clear(writer);
    finish(catalog(writer.id));
    await Promise.resolve();
    expect(controller.expandedScopeId.value).toBe(writer.id);
    expect(controller.memoryScopes.value).toContainEqual(writer);
    expect(controller.detailNotes.value).toEqual([]);
    expect(controller.detailLoading.value).toBe(false);
  });

  it("discards an in-flight read when the page is deactivated", async () => {
    const { controller, props } = await ready();
    let finish!: (value: ManagedMemoryCatalog) => void;
    vi.mocked(api.managedMemoryCatalog).mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    controller.toggleScope(controller.memoryScopes.value[0]);
    props.active = false;
    await Promise.resolve();
    finish(catalog("agent:ag_a"));
    await Promise.resolve();
    expect(controller.expandedScopeId.value).toBe("");
    expect(controller.detailNotes.value).toEqual([]);
  });
});
