import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { webcrypto } from "node:crypto";
import { effectScope, nextTick, reactive, type Ref } from "vue";
import { ShortcutsAPIError, type ShortcutFolder, type ShortcutSnapshot, type ShortcutsView } from "@/api/shortcuts";
import type { ShortcutRow } from "@/agent/shortcutRows";
const host = vi.hoisted(() => ({ list: vi.fn(), save: vi.fn(), skills: vi.fn(), cleanups: [] as (() => void)[] }));
vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), inject: () => null, useSSRContext: () => ({ modules: new Set() }), onBeforeUnmount: (fn: () => void) => host.cleanups.push(fn) }));
vi.mock("vue-i18n", async original => { const { ref } = await import("vue"); return { ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: (key: string) => key, locale: ref("zh-CN") }) }; });
vi.mock("element-plus", () => ({ ElMessage: { success: vi.fn() } }));
vi.mock("@/api/shortcuts", async original => ({ ...await original<typeof import("@/api/shortcuts")>(), shortcutsApi: { list: host.list, save: host.save } }));
vi.mock("@/api/client", async original => { const actual = await original<typeof import("@/api/client")>(); return { ...actual, api: { ...actual.api, skills: host.skills } }; });
vi.mock("@/agent/studioNavigation", () => ({ registerStudioNavigationGuard: () => () => {} }));
vi.mock("./ShortcutEditorDialog.vue", () => ({ default: {} }));
vi.mock("./ShortcutReference.vue", () => ({ default: {} }));
vi.mock("./InformationPickerDialog.vue", () => ({ default: {} }));
vi.mock("./ConfirmDialog.vue", () => ({ default: {} }));
import ShortcutsPanel from "./ShortcutsPanel.vue";
interface Controller { view: Ref<ShortcutsView | null>; rows: Ref<ShortcutRow[]>; query: Ref<string>; toggleFolder(id: string, open?: boolean): void; editing: Ref<boolean>; editingScope: Ref<string>; editingSession: Ref<string>; editingParent: Ref<string>; draft: Ref<ShortcutSnapshot>; folderDraft: Ref<{ id: string; name: string; parent_id: string } | null>; folderError: Ref<string>; folderDelete: Ref<ShortcutFolder | null>; folderDeleteBlocked: Ref<boolean>; deleteTarget: Ref<ShortcutSnapshot | null>; openAdd(parent?: string): void; openEdit(item: ShortcutSnapshot): void; saveDraft(item: ShortcutSnapshot): Promise<void>; askDelete(item: ShortcutSnapshot): void; remove(): Promise<void>; addFolder(parent?: string): void; renameFolder(folder: ShortcutFolder): void; saveFolder(): Promise<void>; askDeleteFolder(folder: ShortcutFolder): void; removeFolder(): Promise<void>; insert(item: ShortcutSnapshot): void; }
const scopes: ReturnType<typeof effectScope>[] = [];
const item = (id: string, parent_id?: string): ShortcutSnapshot => ({ id, title: id, content: "完整资料", ...(parent_id ? { parent_id } : {}) });
const fixture = (agent = "agent-a"): ShortcutsView => ({ scope_id: "scope-" + agent, agent_id: agent, revision: 7, folders: [{ id: "project", name: "项目" }, { id: "child", name: "子目录", parent_id: "project" }, { id: "empty", name: "空目录" }], shortcuts: [item("legacy"), item("inside", "project"), item("deep", "child")], starter_shortcuts: [{ ...item("starter-projection"), source: "starter" }], starter_actions: [{ title: "打开面板", panel: "files" }] });
async function settle() { for (let i = 0; i < 8; i++) await Promise.resolve(); await nextTick(); }
function mount(extra: Record<string, unknown> = {}) { const props = reactive({ agentId: "agent-a", sessionId: "session-a", active: true, disabled: false, privateOnly: true, sourceOnly: false, readOnly: false, ...extra }); const scope = effectScope(); scopes.push(scope); const emit = vi.fn(); const c = scope.run(() => (ShortcutsPanel as unknown as { setup(props: unknown, context: unknown): Controller }).setup(props, { emit, expose() {} }))!; return { c, props, emit }; }
beforeEach(() => { vi.stubGlobal("window", { addEventListener: vi.fn(), removeEventListener: vi.fn() }); vi.stubGlobal("crypto", { getRandomValues: webcrypto.getRandomValues.bind(webcrypto) }); host.list.mockReset().mockImplementation(async agent => fixture(agent)); host.save.mockReset().mockImplementation(async (_agent, value) => ({ ...value, revision: value.revision + 1 })); host.skills.mockReset().mockResolvedValue({ skills: [] }); });
afterEach(() => { for (const cleanup of host.cleanups.splice(0)) cleanup(); for (const scope of scopes.splice(0)) scope.stop(); vi.unstubAllGlobals(); });
describe("Agent private folders and preserved legacy root", () => {
  it("shows old parentless items at root and never duplicates starter projections into private material", async () => { const { c } = mount(); await settle(); expect(c.rows.value.map(row => row.key)).toEqual(["f:project", "f:empty", "s:legacy"]); });
  it("opens folders in place, one level further in each time, and searches every folder", async () => {
    const { c } = mount(); await settle();
    c.toggleFolder("project");
    expect(c.rows.value.map(row => `${row.key}@${row.level}`)).toEqual(["f:project@1", "f:child@2", "s:inside@2", "f:empty@1", "s:legacy@1"]);
    c.toggleFolder("child");
    expect(c.rows.value.map(row => row.key)).toEqual(["f:project", "f:child", "s:deep", "s:inside", "f:empty", "s:legacy"]);
    c.toggleFolder("project");
    expect(c.rows.value.map(row => row.key)).toEqual(["f:project", "f:empty", "s:legacy"]);
    // A search looks in every folder, closed or not, and says where each match is.
    c.query.value = "deep";
    expect(c.rows.value.map(row => [row.key, row.path.map(folder => folder.name).join("/")])).toEqual([["s:deep", "项目/子目录"]]);
    c.query.value = "目录";
    expect(c.rows.value.map(row => row.key)).toEqual(["f:child", "f:empty"]);
  });
  it("creates in the captured parent even when an editor callback omits or changes parent metadata", async () => { const { c } = mount(); await settle(); c.openAdd("project"); const created = { ...c.draft.value, title: "新资料", content: "新内容", parent_id: "wrong" }; await c.saveDraft(created); const payload = host.save.mock.calls[0][1]; expect(payload.shortcuts.find((v: ShortcutSnapshot) => v.id === created.id).parent_id).toBe("project"); expect(payload.shortcuts.filter((v: ShortcutSnapshot) => v.id !== created.id)).toEqual(fixture().shortcuts); expect(payload.folders).toEqual(fixture().folders); });
  it("preserves the original parent and complete rich content when editing from a folder", async () => { const { c } = mount(); await settle(); c.openEdit(c.view.value!.shortcuts[1]); await c.saveDraft({ id: "inside", title: "新标题", content: "富内容", language: "bash", parts: [{ type: "text", text: "先 " }, { type: "skill", name: "office" }] }); const saved = host.save.mock.calls[0][1].shortcuts.find((v: ShortcutSnapshot) => v.id === "inside"); expect(saved.parent_id).toBe("project"); expect(saved.parts).toHaveLength(2); expect(saved.language).toBe("bash"); });
  it("does not silently move an item back after its folder changed elsewhere", async () => { const { c } = mount(); await settle(); c.openEdit(c.view.value!.shortcuts[1]); c.view.value = { ...c.view.value!, shortcuts: c.view.value!.shortcuts.map(v => v.id === "inside" ? { ...v, parent_id: "child" } : v) }; await expect(c.saveDraft({ id: "inside", title: "保留草稿", content: "不能重定位" })).rejects.toThrow("shortcutWorkspace.locationChanged"); expect(host.save).not.toHaveBeenCalled(); });
  it("rejects opening an editor during the Agent-change tick before the old view has refreshed", async () => { const { c, props } = mount(); await settle(); props.agentId = "agent-b"; c.openAdd(); c.openEdit(item("legacy")); expect(c.editing.value).toBe(false); });
  it("never loads workspace-level private data when no Agent is selected", async () => { const { c } = mount({ agentId: "" }); await settle(); expect(host.list).not.toHaveBeenCalled(); expect(c.view.value).toBeNull(); c.openAdd(); expect(c.editing.value).toBe(false); });
});
describe("Folder CAS mutations", () => {
  it("creates and saves a private folder on ordinary HTTP without touching existing content", async () => {
    expect(globalThis.crypto).not.toHaveProperty("randomUUID");
    const { c } = mount(); await settle(); c.addFolder("project");
    expect(c.folderDraft.value).toMatchObject({ id: expect.stringMatching(/^folder_[0-9a-f]{12}4[0-9a-f]{3}[89ab][0-9a-f]{15}$/), parent_id: "project" });
    c.folderDraft.value!.name = "HTTP 子目录"; await c.saveFolder();
    const payload = host.save.mock.calls[0][1];
    expect(payload.shortcuts).toEqual(fixture().shortcuts);
    expect(payload.folders.slice(0, -1)).toEqual(fixture().folders);
    expect(payload.folders.at(-1)).toMatchObject({ name: "HTTP 子目录", parent_id: "project" });
    expect(c.folderDraft.value).toBeNull();
  });
  it("creates nested folders while preserving all other items, folders and the expected revision", async () => { const { c } = mount(); await settle(); c.addFolder("project"); c.folderDraft.value!.name = "新子目录"; const id = c.folderDraft.value!.id; await c.saveFolder(); const [agent, payload] = host.save.mock.calls[0]; expect(agent).toBe("agent-a"); expect(payload.revision).toBe(7); expect(payload.shortcuts).toEqual(fixture().shortcuts); expect(payload.folders.find((v: ShortcutFolder) => v.id === id)).toMatchObject({ name: "新子目录", parent_id: "project" }); expect(payload.folders.filter((v: ShortcutFolder) => v.id !== id)).toEqual(fixture().folders); });
  it("renames only a private folder without changing its parent or child content", async () => { const { c } = mount(); await settle(); c.renameFolder(c.view.value!.folders![1]); c.folderDraft.value!.name = "新的目录名"; await c.saveFolder(); const payload = host.save.mock.calls[0][1]; expect(payload.folders.find((v: ShortcutFolder) => v.id === "child")).toMatchObject({ name: "新的目录名", parent_id: "project" }); expect(payload.shortcuts).toEqual(fixture().shortcuts); });
  it.each(["project", "child"])("does not delete nonempty folder %s or any descendants", async id => { const { c } = mount(); await settle(); c.askDeleteFolder(c.view.value!.folders!.find(v => v.id === id)!); expect(c.folderDeleteBlocked.value).toBe(true); await c.removeFolder(); expect(host.save).not.toHaveBeenCalled(); });
  it("deletes only the selected empty private folder", async () => { const { c } = mount(); await settle(); c.askDeleteFolder(c.view.value!.folders![2]); await c.removeFolder(); const payload = host.save.mock.calls[0][1]; expect(payload.folders.map((v: ShortcutFolder) => v.id)).toEqual(["project", "child"]); expect(payload.shortcuts).toEqual(fixture().shortcuts); });
  it("keeps a folder rename draft when another client wins the CAS", async () => { const { c } = mount(); await settle(); c.renameFolder(c.view.value!.folders![0]); c.folderDraft.value!.name = "不应丢失"; host.save.mockRejectedValueOnce(new ShortcutsAPIError("conflict", 409, "", { ...fixture(), revision: 8 })); await c.saveFolder(); expect(c.folderDraft.value?.name).toBe("不应丢失"); expect(c.folderError.value).toBe("shortcuts.conflict"); expect(c.view.value?.revision).toBe(8); });
  it("rejects a late folder mutation response after switching Agents", async () => { let finish!: (v: ShortcutsView) => void; const { c, props } = mount(); await settle(); c.addFolder(); c.folderDraft.value!.name = "旧 Agent"; host.save.mockReturnValueOnce(new Promise(resolve => { finish = resolve; })); const pending = c.saveFolder(); props.agentId = "agent-b"; await settle(); finish({ ...fixture(), revision: 8 }); await pending; expect(c.view.value?.agent_id).toBe("agent-b"); expect(c.folderDraft.value?.name).toBe("旧 Agent"); });
});
describe("Preset Quick Card is a reference-only source", () => {
  it("includes only homepage prompt snapshots, excludes private content and executable panel actions", async () => { const { c, emit } = mount({ privateOnly: false, sourceOnly: true, readOnly: true }); await settle(); expect(c.rows.value.map(row => row.key)).toEqual(["s:starter-projection"]); const [only] = c.rows.value; if (only.kind !== "item") throw new Error("not a shortcut"); c.insert(only.item); expect(emit).toHaveBeenCalledExactlyOnceWith("insert", expect.objectContaining({ id: "starter-projection", source: "starter" })); });
  it.each(["sourceOnly", "readOnly"] as const)("blocks mutation functions as well as hiding controls for %s", async flag => { const { c } = mount({ [flag]: true }); await settle(); c.openAdd(); c.openEdit(item("legacy")); c.askDelete(item("legacy")); c.addFolder(); c.renameFolder({ id: "empty", name: "新名称" }); c.askDeleteFolder({ id: "empty", name: "空目录" }); await c.remove(); await c.removeFolder(); await c.saveFolder(); await expect(c.saveDraft(item("legacy"))).rejects.toThrow(); expect(c.editing.value).toBe(false); expect(c.folderDraft.value).toBeNull(); expect(c.folderDelete.value).toBeNull(); expect(c.deleteTarget.value).toBeNull(); expect(host.save).not.toHaveBeenCalled(); });
});
