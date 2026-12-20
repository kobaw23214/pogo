<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { Icon } from "@iconify/vue/offline";
import { ChevronDown, ChevronLeft, ChevronRight, Close, Copy, Delete, Edit, Folder, FolderAdd, FolderOpened, Grid, Lightning, More, Search, View, Warning } from "@/components/icons/lineIcons";
import { PgButton, PgEmpty, PgIconButton, PgMenu, PgSegmented, toast, type PgMenuEntry } from "@/components/base";
import { shortcutsApi, shortcutAssetsApi, shortcutEntries, resolveStarterShortcut, ShortcutsAPIError, type ShortcutFolder, type ShortcutSnapshot, type ShortcutsView } from "@/api/shortcuts";
import { api } from "@/api/client";
import { resolveInformationEntry } from "@/api/information";
import { informationComposerParts } from "@/agent/informationComposer";
import { useInformationFilePicker } from "@/agent/useInformationFilePicker";
import type { MessageInputPart, SkillInfo } from "@/api/types";
// Panel actions (starter_actions) are never shown here: a card that opens a
// page is not material to reference (the cards part lists prompt snapshots only).
import { observeStarterShortcutsChanged } from "@/agent/shortcutSources";
import { registerStudioNavigationGuard } from "@/agent/studioNavigation";
import { randomUUID } from "@/utils/uuid";
import { cloneInputParts, inputPartsHaveFiles, inputPartsText } from "@/agent/shortcutStructure";
import { shortcutFolderNotEmpty, shortcutFolderPath, shortcutParent } from "@/agent/shortcutFolderTree";
import { folderRowKey, itemRowKey, shortcutRowAfter, shortcutRowParentKey, shortcutSearchRows, shortcutTreeRows, type ShortcutRow } from "@/agent/shortcutRows";
import { copyPlainText } from "@/agent/copyText";
import { starterIconFor } from "@/components/starterIcons";
import ShortcutEditorDialog from "./ShortcutEditorDialog.vue";
import ShortcutContent from "./ShortcutContent.vue";
import InformationPickerDialog from "./InformationPickerDialog.vue";
import ConfirmDialog from "./ConfirmDialog.vue";
import LinkButton from "./LinkButton.vue";
import { shortcutLanguage, shortcutLanguages } from "./shortcutPresentation";
import { renderMath } from "./markdownMath";
import { oneLineTex } from "@/agent/shortcutRows";

/**
 * One part of the shortcuts panel (ui-details 47): the Agent's own shortcuts
 * as a tree whose folders open in place, or the home page's cards as a flat
 * list. A click on a shortcut's row references it in the message box; the row
 * gives way to 查看 and 更多 when it is pointed at or focused. 查看 replaces the
 * list with the shortcut itself, the way a file's preview replaces the file
 * list (25). The panel's own bar (the pills, search, new, close) belongs to
 * ShortcutWorkspace; search opens here, under it.
 */
const props = withDefaults(defineProps<{ agentId?: string; sessionId?: string | null; disabled?: boolean; active?: boolean; privateOnly?: boolean; sourceOnly?: boolean; readOnly?: boolean }>(), { agentId: "", sessionId: "", disabled: false, active: true, privateOnly: false, sourceOnly: false, readOnly: false });
const emit = defineEmits<{ insert: [shortcut: ShortcutSnapshot]; view: [view: ShortcutsView]; searchClosed: [] }>();
const searchOpen = defineModel<boolean>("searchOpen", { default: false });
const { t } = useI18n();
const uid = useId();
const scope = computed(() => props.agentId || "");
const view = ref<ShortcutsView | null>(null), loading = ref(false), loadError = ref(""), query = ref(""), saving = ref(false);
const editing = ref(false), editingExisting = ref(false), editingScope = ref(""), editingSession = ref(""), editingParent = ref("");
const draft = ref<ShortcutSnapshot>({ id: "", title: "", content: "", icon: "" });
const editor = ref<InstanceType<typeof ShortcutEditorDialog> | null>(null), leaveDialog = ref<InstanceType<typeof ConfirmDialog> | null>(null);
const skills = ref<SkillInfo[]>([]), deleteTarget = ref<ShortcutSnapshot | null>(null), deletingScope = ref(""), deleteError = ref("");
const folderDraft = ref<{ id: string; name: string; parent_id: string } | null>(null), folderMode = ref<"create" | "rename">("create"), folderScope = ref(""), folderInitial = ref(""), folderError = ref("");
const folderDelete = ref<ShortcutFolder | null>(null), folderDeleteScope = ref(""), folderDeleteError = ref("");
const expanded = ref<Set<string>>(new Set()), focusKey = ref(""), detail = ref<ShortcutSnapshot | null>(null), detailLanguage = ref("text"), announcement = ref("");
const tree = ref<HTMLElement | null>(null), searchInput = ref<HTMLInputElement | null>(null), detailBody = ref<HTMLElement | null>(null);
const deleteCancel = ref<InstanceType<typeof PgButton> | null>(null), folderDeleteCancel = ref<InstanceType<typeof PgButton> | null>(null), folderNameInput = ref<{ focus(): void } | null>(null);
const rowMenus = new Map<string, InstanceType<typeof PgMenu>>();
const limit = 256;
let sequence = 0, disposed = false, loadController: AbortController | undefined;
const editable = computed(() => !props.readOnly && !props.sourceOnly);
const needsAgent = computed(() => props.privateOnly && !props.agentId);
const folders = computed(() => view.value?.folders || []);
const referenceEntries = computed(() => shortcutEntries(view.value));
const allEntries = computed(() => props.sourceOnly ? (view.value?.starter_shortcuts || []).map(item => ({ ...item, source: "starter" as const })) : props.privateOnly ? view.value?.shortcuts || [] : referenceEntries.value);
const treeFolders = computed(() => props.privateOnly ? folders.value : []);
const searching = computed(() => !!query.value.trim());
const rows = computed<ShortcutRow[]>(() => searching.value ? shortcutSearchRows(treeFolders.value, allEntries.value, query.value) : shortcutTreeRows(treeFolders.value, allEntries.value, expanded.value));
const previewMath = computed(() => {
  const rendered = new Map<string, string | null>();
  for (const row of rows.value) if (row.kind === "item") for (const piece of row.preview) if (piece.math && !rendered.has(piece.text)) {
    try { rendered.set(piece.text, renderMath(oneLineTex(piece.text), false)); }
    catch { rendered.set(piece.text, null); }
  }
  return rendered;
});
const tabKey = computed(() => rows.value.some(row => row.key === focusKey.value) ? focusKey.value : rows.value[0]?.key || "");
const nothingYet = computed(() => !!view.value && !allEntries.value.length && !treeFolders.value.length);
const errorText = (error: unknown) => error instanceof Error ? error.message : String(error);
const clone = (item: ShortcutSnapshot): ShortcutSnapshot => ({ ...item, icon: item.icon || "", ...(item.parts ? { parts: cloneInputParts(item.parts) } : {}) });
watch(view, value => { if (value && props.privateOnly) emit("view", JSON.parse(JSON.stringify(value))); });
async function load() {
  const ticket = ++sequence, agent = scope.value; loadController?.abort();
  if (needsAgent.value) { view.value = null; loading.value = false; loadError.value = ""; return; }
  const controller = new AbortController(); loadController = controller; loading.value = true; loadError.value = "";
  try { const result = await shortcutsApi.list(agent, controller.signal); if (!disposed && ticket === sequence && scope.value === agent) view.value = result; }
  catch (error) { if (!disposed && ticket === sequence && !controller.signal.aborted) loadError.value = t("shortcuts.loadFailed", { message: errorText(error) }); }
  finally { if (!disposed && ticket === sequence) loading.value = false; }
}
watch(scope, () => { view.value = null; query.value = ""; expanded.value = new Set(); focusKey.value = ""; detail.value = null; void load(); }, { immediate: true });
watch(() => props.active, active => { if (active) void load(); });
const stopObservingSources = observeStarterShortcutsChanged(() => scope.value, () => { if (!disposed) void load(); });
watch(() => [props.sessionId, props.agentId], async () => { const sid = props.sessionId, agent = props.agentId; skills.value = []; if (!sid || !editable.value) return; try { const result = await api.skills(sid); if (!disposed && sid === props.sessionId && agent === props.agentId) skills.value = result.skills; } catch { /* Text editing remains available without a skill catalog. */ } }, { immediate: true });
// What is on show follows the list: a shortcut deleted or changed elsewhere is
// dropped from view, or shown as it is now.
watch(allEntries, entries => {
  if (!detail.value) return;
  const current = entries.find(entry => entry.id === detail.value!.id);
  if (!current) closeDetail(false); else if (current !== detail.value) detail.value = clone(current);
});
const canChange = () => !disposed && props.active !== false && editable.value && !props.disabled && !saving.value && !needsAgent.value && !!view.value && view.value.agent_id === scope.value;
const folderExists = (id: string) => folders.value.some(folder => folder.id === id);
function openAdd(parent = "") {
  if (!canChange() || parent && !folderExists(parent)) return;
  editingScope.value = scope.value; editingSession.value = props.sessionId || ""; editingParent.value = props.privateOnly ? parent : ""; editingExisting.value = false;
  draft.value = { id: randomUUID(), title: "", content: "", icon: "", ...(editingParent.value ? { parent_id: editingParent.value } : {}) }; editing.value = true;
}
function openEdit(item: ShortcutSnapshot) { if (!canChange() || item.source === "starter") return; editingScope.value = scope.value; editingSession.value = props.sessionId || ""; editingParent.value = shortcutParent(item); editingExisting.value = true; draft.value = clone(item); editing.value = true; }
function insert(item: ShortcutSnapshot) {
  if (disposed || props.active === false || props.disabled || saving.value || view.value?.agent_id !== scope.value || !allEntries.value.some(value => value.id === item.id)) return;
  emit("insert", clone(item));
  say(t("shortcutWorkspace.referenced", { title: item.title }));
}
function conflict(error: unknown, agent: string) { if (!(error instanceof ShortcutsAPIError) || error.status !== 409 || !error.current || error.current.agent_id !== agent || scope.value !== agent) return false; view.value = error.current; return true; }
async function prepareParts(parts: MessageInputPart[]) { if (!editable.value) throw new Error(t("shortcutWorkspace.readOnlySource")); if (!inputPartsHaveFiles(parts)) return parts; if (!editingSession.value || editingSession.value !== props.sessionId || editingScope.value !== scope.value) throw new Error(t("nestedShortcuts.sessionRequired")); return (await shortcutAssetsApi.save(editingSession.value, { parts, input_layout: "inline" })).parts; }
const uploadFile = computed(() => editable.value && props.sessionId ? (file: File) => api.uploadAttachment(props.sessionId!, file, file.name) : undefined);
const informationPicker = useInformationFilePicker({
  allowedKinds: ["file", "shortcut"], scope: () => JSON.stringify([scope.value, props.sessionId, editing.value, draft.value.id]),
  resolve: async entry => { const sid = editingSession.value; if (!editable.value || !sid || sid !== props.sessionId || editingScope.value !== scope.value) throw new Error(t("nestedShortcuts.sessionRequired")); const result = await resolveInformationEntry(sid, entry.id, entry.version); if (result.parts.length !== 1 || !["file", "shortcut"].includes(result.parts[0].type)) throw new Error(t("nestedShortcuts.invalid")); return informationComposerParts(result.parts, result.attachments); },
  errorText: value => t("nestedShortcuts.insertFailed", { message: errorText(value) }),
});
const { open: informationPickerOpen, busy: informationPickerBusy, error: informationPickerError } = informationPicker;
const pickInformation = computed(() => editable.value && props.sessionId ? informationPicker.choose : undefined);
async function resolveReference(id: string) {
  const item = referenceEntries.value.find(entry => entry.id === id); if (!item) throw new Error(t("shortcuts.itemDeleted")); if (item.source !== "starter") return clone(item);
  const sid = editingSession.value, agent = editingScope.value; if (!sid || sid !== props.sessionId || agent !== scope.value) throw new Error(t("nestedShortcuts.sessionRequired"));
  const result = await resolveStarterShortcut(sid, clone(item)); if (disposed || sid !== props.sessionId || agent !== scope.value) throw new Error(t("shortcuts.scopeChanged")); return result;
}
/** Opens every folder on the way to `id`, so what was just made in it is on show. */
function reveal(id: string) {
  if (!id) return;
  const next = new Set(expanded.value);
  for (const folder of shortcutFolderPath(folders.value, id)) next.add(folder.id);
  expanded.value = next;
}
async function saveDraft(item: ShortcutSnapshot) {
  if (!canChange() || !view.value || editingScope.value !== scope.value || editingSession.value !== (props.sessionId || "")) throw new Error(t("shortcuts.scopeChanged"));
  const before = view.value, agent = scope.value, index = before.shortcuts.findIndex(entry => entry.id === item.id), parent = editingParent.value;
  if (editingExisting.value && index < 0) throw new Error(t("shortcuts.itemDeleted"));
  if (index >= 0 && shortcutParent(before.shortcuts[index]) !== parent || parent && !folders.value.some(folder => folder.id === parent)) throw new Error(t("shortcutWorkspace.locationChanged"));
  if (index < 0 && before.shortcuts.length >= limit) throw new Error(t("shortcuts.maxItems"));
  const { source: _source, ...saved } = clone(item); if (parent) saved.parent_id = parent; else delete saved.parent_id;
  const next = [...before.shortcuts]; if (index >= 0) next[index] = saved; else next.push(saved);
  saving.value = true;
  try {
    const result = await shortcutsApi.save(agent, { ...before, folders: [...(before.folders || [])], shortcuts: next });
    if (disposed || scope.value !== agent) throw new Error(t("shortcuts.scopeChanged"));
    view.value = result;
    if (!editingExisting.value) { query.value = ""; reveal(parent); focusKey.value = itemRowKey(saved.id); }
    toast(t("shortcuts.saved"));
  }
  catch (error) { throw new Error(conflict(error, agent) ? t("shortcuts.conflict") : t("shortcuts.saveFailed", { message: errorText(error) })); }
  finally { if (!disposed) saving.value = false; }
}
function askDelete(item: ShortcutSnapshot) { if (canChange() && item.source !== "starter") { deleteTarget.value = clone(item); deletingScope.value = scope.value; deleteError.value = ""; } }
async function remove() {
  if (!canChange() || !deleteTarget.value || !view.value) return;
  if (deletingScope.value !== scope.value) { deleteError.value = t("shortcuts.scopeChanged"); return; }
  const before = view.value, agent = scope.value, id = deleteTarget.value.id; saving.value = true; deleteError.value = "";
  try { const result = await shortcutsApi.save(agent, { ...before, folders: [...(before.folders || [])], shortcuts: before.shortcuts.filter(item => item.id !== id) }); if (disposed) return; if (scope.value !== agent) { deleteError.value = t("shortcuts.scopeChanged"); return; } view.value = result; deleteTarget.value = null; toast(t("shortcuts.removed")); }
  catch (error) { if (!disposed) deleteError.value = conflict(error, agent) ? t("shortcuts.deleteConflict") : errorText(error); }
  finally { if (!disposed) saving.value = false; }
}
const deleteOpen = computed({ get: () => !!deleteTarget.value, set: value => { if (!value && !saving.value) deleteTarget.value = null; } });
function addFolder(parent = "") { if (!canChange() || !props.privateOnly || folders.value.length >= 256 || parent && !folderExists(parent)) return; folderMode.value = "create"; folderScope.value = scope.value; folderDraft.value = { id: "folder_" + randomUUID().replaceAll("-", ""), name: "", parent_id: parent }; folderInitial.value = ""; folderError.value = ""; }
function renameFolder(folder: ShortcutFolder) { if (!canChange() || !props.privateOnly) return; folderMode.value = "rename"; folderScope.value = scope.value; folderDraft.value = { ...folder, parent_id: shortcutParent(folder) }; folderInitial.value = folder.name; folderError.value = ""; }
const folderDraftDirty = computed(() => !!folderDraft.value && folderDraft.value.name !== folderInitial.value);
async function confirmFolderLeave() { if (saving.value) return false; if (!folderDraftDirty.value) return true; return await leaveDialog.value?.ask({ title: t("information.discardTitle"), body: t("information.discardBody"), confirmText: t("information.discard"), cancelText: t("shortcuts.cancel"), danger: true }) ?? false; }
async function closeFolder() { if (await confirmFolderLeave()) folderDraft.value = null; }
async function saveFolder() {
  if (!canChange() || !folderDraft.value || !view.value) return;
  const value = { ...folderDraft.value, name: folderDraft.value.name.trim() }, before = view.value, agent = scope.value;
  if (folderScope.value !== agent) { folderError.value = t("shortcuts.scopeChanged"); return; }
  if (!value.name || [...value.name].length > 120 || /[\u0000-\u001f\u007f-\u009f]/.test(value.name)) { folderError.value = t("shortcutWorkspace.folderNameInvalid"); return; }
  if (value.parent_id && !folders.value.some(folder => folder.id === value.parent_id)) { folderError.value = t("shortcutWorkspace.locationChanged"); return; }
  if (folderMode.value === "create" && shortcutFolderPath(folders.value, value.parent_id).length >= 16) { folderError.value = t("shortcutWorkspace.folderDepth"); return; }
  const next = [...(before.folders || [])], index = next.findIndex(folder => folder.id === value.id);
  if (folderMode.value === "rename" && index < 0) { folderError.value = t("shortcutWorkspace.locationChanged"); return; }
  if (index >= 0 && shortcutParent(next[index]) !== value.parent_id) { folderError.value = t("shortcutWorkspace.locationChanged"); return; }
  if (index >= 0) next[index] = value; else next.push(value);
  saving.value = true; folderError.value = "";
  try {
    const result = await shortcutsApi.save(agent, { ...before, folders: next, shortcuts: [...before.shortcuts] });
    if (disposed || scope.value !== agent) return;
    view.value = result; folderDraft.value = null; reveal(value.parent_id); focusKey.value = folderRowKey(value.id);
    toast(t("shortcuts.saved"));
  }
  catch (error) { if (!disposed && scope.value === agent) folderError.value = conflict(error, agent) ? t("shortcuts.conflict") : errorText(error); }
  finally { if (!disposed) saving.value = false; }
}
const folderPlace = computed(() => {
  const chain = shortcutFolderPath(folders.value, folderDraft.value?.parent_id || ""), parent = chain[chain.length - 1];
  return parent ? t("shortcutWorkspace.folderPlace", { name: parent.name }) : t("shortcutWorkspace.folderPlaceRoot");
});
function askDeleteFolder(folder: ShortcutFolder) { if (!canChange() || !props.privateOnly) return; folderDelete.value = { ...folder }; folderDeleteScope.value = scope.value; folderDeleteError.value = ""; }
const folderDeleteBlocked = computed(() => !!folderDelete.value && shortcutFolderNotEmpty(folders.value, view.value?.shortcuts || [], folderDelete.value.id));
async function removeFolder() {
  if (!canChange() || !folderDelete.value || !view.value || folderDeleteBlocked.value) return;
  if (folderDeleteScope.value !== scope.value) { folderDeleteError.value = t("shortcuts.scopeChanged"); return; }
  const before = view.value, agent = scope.value, id = folderDelete.value.id;
  const current = folders.value.find(folder => folder.id === id);
  if (!current || current.name !== folderDelete.value.name || shortcutParent(current) !== shortcutParent(folderDelete.value)) { folderDeleteError.value = t("shortcutWorkspace.locationChanged"); return; }
  saving.value = true;
  try { const result = await shortcutsApi.save(agent, { ...before, folders: (before.folders || []).filter(folder => folder.id !== id), shortcuts: [...before.shortcuts] }); if (disposed || scope.value !== agent) return; view.value = result; folderDelete.value = null; toast(t("shortcuts.removed")); }
  catch (error) { if (!disposed && scope.value === agent) folderDeleteError.value = conflict(error, agent) ? t("shortcuts.deleteConflict") : errorText(error); }
  finally { if (!disposed) saving.value = false; }
}

// ── the tree ────────────────────────────────────────────────────────────────
const blocked = computed(() => props.disabled || saving.value);
function toggleFolder(id: string, open?: boolean) {
  const next = new Set(expanded.value);
  if (open ?? !next.has(id)) next.add(id); else next.delete(id);
  expanded.value = next;
}
/** A click on a row, or Enter on it: a shortcut goes into the message box, a folder opens or closes. */
function activate(row: ShortcutRow) {
  if (blocked.value) return;
  focusKey.value = row.key;
  if (row.kind === "item") insert(row.item);
  else if (searching.value) { query.value = ""; reveal(row.folder.id); toggleFolder(row.folder.id, true); focusRow(row.key); }
  else toggleFolder(row.folder.id);
}
function nodeOf(key: string) { return tree.value?.querySelector<HTMLElement>(`[data-key="${CSS.escape(key)}"]`) ?? null; }
function focusRow(key: string) {
  if (!key) return;
  focusKey.value = key;
  void nextTick(() => nodeOf(key)?.focus());
}
function rowByKey(key: string) { return rows.value.find(row => row.key === key); }
function onTreeKey(event: KeyboardEvent) {
  const node = (event.target as HTMLElement).closest<HTMLElement>("[role='treeitem']");
  const row = node ? rowByKey(node.dataset.key || "") : undefined;
  if (!row) return;
  const move = event.key === "ArrowDown" ? "next" : event.key === "ArrowUp" ? "prev" : event.key === "Home" ? "first" : event.key === "End" ? "last" : null;
  if (move) { event.preventDefault(); focusRow(shortcutRowAfter(rows.value, row.key, move)); return; }
  if (event.key === "ArrowRight") {
    event.preventDefault();
    if (row.kind === "folder" && !searching.value) { if (!row.open) toggleFolder(row.folder.id, true); else focusRow(shortcutRowAfter(rows.value, row.key, "next")); }
    else focusActs(row.key);
    return;
  }
  if (event.key === "ArrowLeft") {
    event.preventDefault();
    if (row.kind === "folder" && row.open && !searching.value) toggleFolder(row.folder.id, false);
    else if (!searching.value) focusRow(shortcutRowParentKey(row));
    return;
  }
  if (event.key === "Enter") { event.preventDefault(); activate(row); return; }
  if (event.key === " ") { event.preventDefault(); if (row.kind === "item") openDetail(row.item); else if (!blocked.value) activate(row); return; }
  if (event.key === "ContextMenu" || event.key === "F10" && event.shiftKey) { event.preventDefault(); openRowMenu(row); }
}
/** → on a shortcut's row: to the first of its buttons, which show while the row holds focus. */
function focusActs(key: string) { nodeOf(key)?.parentElement?.querySelector<HTMLElement>(".acts button")?.focus(); }
function onActsKey(event: KeyboardEvent, key: string) {
  const buttons = Array.from((event.currentTarget as HTMLElement).querySelectorAll<HTMLElement>("button"));
  const at = buttons.indexOf(event.target as HTMLElement);
  if (event.key === "ArrowLeft" || event.key === "Escape") { event.preventDefault(); if (event.key === "ArrowLeft" && at > 0) buttons[at - 1].focus(); else nodeOf(key)?.focus(); }
  else if (event.key === "ArrowRight" && at >= 0 && at < buttons.length - 1) { event.preventDefault(); buttons[at + 1].focus(); }
}
function setRowMenu(key: string, menu: unknown) { if (menu) rowMenus.set(key, menu as InstanceType<typeof PgMenu>); else rowMenus.delete(key); }
function openRowMenu(row: ShortcutRow) {
  if (blocked.value || !rowMenu(row).length) return;
  focusKey.value = row.key;
  const trigger = nodeOf(row.key)?.parentElement?.querySelector<HTMLElement>(".acts .more");
  trigger?.focus();
  rowMenus.get(row.key)?.show();
}
const rowTitle = (row: ShortcutRow) => (row.kind === "folder" ? row.folder.name : row.item.title);
function rowMenu(row: ShortcutRow): PgMenuEntry[] {
  if (row.kind === "folder") {
    if (!editable.value) return [];
    const inside = shortcutFolderNotEmpty(folders.value, view.value?.shortcuts || [], row.folder.id);
    const count = row.count;
    return [
      { key: "new", label: t("shortcutWorkspace.newHere"), icon: Lightning, disabled: (view.value?.shortcuts.length || 0) >= limit },
      { key: "folder", label: t("shortcutWorkspace.newSubfolder"), icon: FolderAdd, disabled: folders.value.length >= 256 || shortcutFolderPath(folders.value, row.folder.id).length >= 16 },
      { key: "rename", label: t("shortcutWorkspace.rename"), icon: Edit },
      { separator: true },
      inside ? { key: "delete", label: t("shortcuts.remove"), icon: Delete, disabled: true, description: t("shortcutWorkspace.deleteFolderBlocked", { n: count }, count) } : { key: "delete", label: t("shortcuts.remove"), icon: Delete, danger: true },
    ];
  }
  const entries: PgMenuEntry[] = [{ key: "view", label: t("shortcutWorkspace.view"), icon: View }];
  if (editable.value && row.item.source !== "starter") entries.push({ key: "edit", label: t("shortcutWorkspace.edit"), icon: Edit });
  entries.push({ key: "copy", label: t("shortcutWorkspace.copyAll"), icon: Copy });
  if (editable.value && row.item.source !== "starter") entries.push({ separator: true }, { key: "delete", label: t("shortcuts.remove"), icon: Delete, danger: true });
  return entries;
}
function onRowMenu(row: ShortcutRow, key: string) {
  if (row.kind === "folder") {
    if (key === "new") { reveal(row.folder.id); toggleFolder(row.folder.id, true); openAdd(row.folder.id); }
    else if (key === "folder") addFolder(row.folder.id);
    else if (key === "rename") renameFolder(row.folder);
    else if (key === "delete") askDeleteFolder(row.folder);
    return;
  }
  if (key === "view") openDetail(row.item);
  else if (key === "edit") openEdit(row.item);
  else if (key === "copy") void copyAll(row.item);
  else if (key === "delete") askDelete(row.item);
}
const textOf = (item: ShortcutSnapshot) => (item.parts?.length ? inputPartsText(item.parts) : item.content);
async function copyAll(item: ShortcutSnapshot) {
  const ok = await copyPlainText(textOf(item));
  if (ok) toast(t("shortcutWorkspace.copied", { title: item.title }));
  else toast(t("shortcutWorkspace.copyFailed"), { tone: "error" });
}
function say(text: string) { announcement.value = ""; void nextTick(() => { announcement.value = text; }); }
const iconOf = (item: ShortcutSnapshot) => starterIconFor(item.icon);
const indent = (row: ShortcutRow) => ({ "--indent": `${8 + (row.level - 1) * 20}px` });
const pathText = (row: ShortcutRow) => row.path.map(folder => folder.name).join(" / ");

// ── search ──────────────────────────────────────────────────────────────────
watch(searchOpen, open => { if (open) void nextTick(() => searchInput.value?.focus()); else query.value = ""; });
function closeSearch() { query.value = ""; searchOpen.value = false; emit("searchClosed"); }
function onSearchKey(event: KeyboardEvent) {
  if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); closeSearch(); }
  else if (event.key === "ArrowDown" && rows.value.length) { event.preventDefault(); focusRow(rows.value[0].key); }
}

// ── 查看 ────────────────────────────────────────────────────────────────────
const detailPath = computed(() => (detail.value && props.privateOnly ? shortcutFolderPath(folders.value, shortcutParent(detail.value)) : []));
const detailIsMarkdown = computed(() => !detail.value?.parts?.length && shortcutLanguage(detail.value?.language) === "markdown");
const detailCode = computed(() => !!detail.value && !detail.value.parts?.length && !detailIsMarkdown.value);
const languageName = (value: string) => t(`shortcuts.languages.${shortcutLanguage(value)}`);
const languageItems = computed<PgMenuEntry[]>(() => shortcutLanguages.filter(value => value !== "markdown").map(value => ({ key: value, label: languageName(value), checked: detailLanguage.value === value })));
const modeOptions = computed(() => [{ value: "markdown", label: t("shortcutWorkspace.previewMode") }, { value: "text", label: t("shortcutWorkspace.sourceMode") }]);
const detailMenu = computed<PgMenuEntry[]>(() => {
  if (!detail.value) return [];
  const own = editable.value && detail.value.source !== "starter";
  const entries: PgMenuEntry[] = [];
  if (own) entries.push({ key: "edit", label: t("shortcutWorkspace.edit"), icon: Edit });
  entries.push({ key: "copy", label: t("shortcutWorkspace.copyAll"), icon: Copy });
  if (own) entries.push({ separator: true }, { key: "delete", label: t("shortcuts.remove"), icon: Delete, danger: true });
  return entries;
});
const detailMeta = computed(() => {
  const item = detail.value;
  if (!item) return "";
  if (item.parts?.length) {
    const refs = item.parts.filter(part => part.type !== "text").length;
    return refs ? t("shortcutWorkspace.metaRefs", { n: refs }, refs) : t("shortcutWorkspace.metaChars", { n: [...inputPartsText(item.parts)].length }, [...inputPartsText(item.parts)].length);
  }
  if (detailCode.value) { const lines = item.content.split("\n").length; return t("shortcutWorkspace.metaLines", { language: languageName(item.language || "text"), n: lines }, lines); }
  const chars = [...item.content].length;
  return t("shortcutWorkspace.metaChars", { n: chars }, chars);
});
function openDetail(item: ShortcutSnapshot) {
  if (props.disabled) return;
  detail.value = clone(item);
  detailLanguage.value = shortcutLanguage(item.language);
  focusKey.value = itemRowKey(item.id);
  void nextTick(() => detailBody.value?.focus());
}
function closeDetail(restoreFocus = true) {
  const id = detail.value?.id;
  detail.value = null;
  if (restoreFocus && id) focusRow(itemRowKey(id));
}
function onDetailMenu(key: string) {
  const item = detail.value;
  if (!item) return;
  if (key === "edit") openEdit(allEntries.value.find(entry => entry.id === item.id) || item);
  else if (key === "copy") void copyAll(item);
  else if (key === "delete") askDelete(item);
}
function onDetailKey(event: KeyboardEvent) { if (event.key === "Escape" && !event.defaultPrevented) { event.preventDefault(); closeDetail(); } }

// ── 底栏 ─────────────────────────────────────────────────────────────────────
const footer = computed(() => {
  if (!view.value || nothingYet.value) return "";
  if (props.sourceOnly) { const n = allEntries.value.length; return t("shortcutWorkspace.footerCards", { n }, n); }
  const shortcuts = allEntries.value.length, folderCount = treeFolders.value.length;
  const parts = [t("shortcutWorkspace.footerShortcuts", { n: shortcuts }, shortcuts)];
  if (folderCount) parts.push(t("shortcutWorkspace.footerFolders", { n: folderCount }, folderCount));
  return parts.join(" · ");
});

async function confirmLeave() {
  if (saving.value || informationPickerBusy.value) return false;
  if (editing.value) { if (!editor.value || !await editor.value.confirmLeave()) return false; editing.value = false; }
  if (!await confirmFolderLeave()) return false; folderDraft.value = null; deleteTarget.value = null; folderDelete.value = null; return true;
}
const unregister = registerStudioNavigationGuard(async () => { if (!folderDraft.value) return true; return confirmFolderLeave(); });
function beforeUnload(event: BeforeUnloadEvent) { if (folderDraftDirty.value || saving.value) { event.preventDefault(); event.returnValue = ""; } }
window.addEventListener("beforeunload", beforeUnload);
onBeforeUnmount(() => { disposed = true; sequence++; loadController?.abort(); stopObservingSources(); unregister(); window.removeEventListener("beforeunload", beforeUnload); });
defineExpose({ refresh: load, confirmLeave, openAdd, addFolder, renameFolder, askDeleteFolder, canAdd: () => canChange() && (view.value?.shortcuts.length || 0) < limit, canAddFolder: () => canChange() && props.privateOnly && folders.value.length < 256 });
</script>
<template>
  <section class="shortcuts-panel" :class="{ cards: sourceOnly }" data-testid="shortcuts-panel">
    <div v-if="searchOpen && !detail" class="search-row">
      <el-icon class="search-icon" aria-hidden="true"><Search /></el-icon>
      <input ref="searchInput" v-model="query" type="search" class="search-input" :placeholder="t('shortcutWorkspace.searchPlaceholder')" :aria-label="t(sourceOnly ? 'shortcutWorkspace.searchCards' : 'shortcutWorkspace.search')" data-testid="shortcuts-search" @keydown="onSearchKey" />
      <PgIconButton v-if="query" :size="28" :icon-size="14" :label="t('shortcuts.clearSearch')" data-testid="shortcuts-search-clear" @click="query = ''; searchInput?.focus()"><Close /></PgIconButton>
    </div>

    <div v-if="detail" class="detail" data-testid="shortcut-detail" @keydown="onDetailKey">
      <div class="detail-bar">
        <PgIconButton :size="28" :label="t('shortcutWorkspace.back')" data-testid="shortcut-detail-back" @click="closeDetail()"><ChevronLeft /></PgIconButton>
        <span class="crumbs">
          <template v-for="folder in detailPath" :key="folder.id"><span class="crumb">{{ folder.name }}</span><span class="crumb-sep" aria-hidden="true">/</span></template>
          <strong class="crumb-current">{{ detail.title }}</strong>
        </span>
        <PgSegmented v-if="detailIsMarkdown" v-model="detailLanguage" size="sm" :options="modeOptions" :label="t('shortcutWorkspace.format')" />
        <PgMenu v-else-if="detailCode" :items="languageItems" :label="t('shortcutWorkspace.format')" placement="bottom-end" @select="detailLanguage = $event">
          <template #trigger="{ props: bind }">
            <button v-bind="bind" type="button" class="format-btn" :aria-label="t('shortcutWorkspace.formatNamed', { name: languageName(detailLanguage) })" data-testid="shortcut-detail-format">{{ languageName(detailLanguage) }}<el-icon aria-hidden="true"><ChevronDown /></el-icon></button>
          </template>
        </PgMenu>
        <PgMenu :items="detailMenu" :label="t('shortcutWorkspace.moreNamed', { title: detail.title })" placement="bottom-end" @select="onDetailMenu">
          <template #trigger="{ props: bind }">
            <PgIconButton v-bind="bind" :size="28" :label="t('shortcutWorkspace.moreNamed', { title: detail.title })" :tip="t('files.more')" data-testid="shortcut-detail-more"><More /></PgIconButton>
          </template>
        </PgMenu>
      </div>
      <div ref="detailBody" class="detail-body" tabindex="0" :aria-label="detail.title" data-testid="shortcut-reference-body"><ShortcutContent :parts="detail.parts" :content="detail.content" :language="detail.parts?.length ? detail.language : detailLanguage" /></div>
      <div class="detail-foot">
        <span class="detail-meta">{{ detailMeta }}</span>
        <PgButton variant="solid" :disabled="disabled || saving" data-testid="shortcut-detail-add" @click="insert(detail)">{{ t('shortcutWorkspace.addToMessage') }}</PgButton>
      </div>
    </div>

    <div v-show="!detail" class="body">
      <PgEmpty v-if="needsAgent" :body="t('shortcutWorkspace.agentRequired')" />
      <div v-else-if="loading && !view" class="skeleton" role="status" :aria-label="t('shortcuts.loading')">
        <div v-for="width in [52, 40, 58, 46]" :key="width" class="skeleton-row"><span :style="{ width: `${width}%` }" /><span :style="{ width: `${width + 24}%` }" /></div>
      </div>
      <PgEmpty v-else-if="loadError" role="alert" :icon="Warning" tone="danger" :title="t('shortcutWorkspace.loadFailedTitle')" :body="loadError">
        <template #action><PgButton @click="load">{{ t('shortcuts.retry') }}</PgButton></template>
      </PgEmpty>
      <PgEmpty v-else-if="nothingYet" data-testid="shortcuts-empty" :icon="Lightning" :title="t(sourceOnly ? 'shortcutWorkspace.cardsEmptyTitle' : 'shortcutWorkspace.emptyTitle')" :body="t(sourceOnly ? 'shortcutWorkspace.cardsEmptyBody' : 'shortcutWorkspace.emptyBody')">
        <template v-if="editable" #action><PgButton :disabled="disabled || !view" data-testid="shortcut-add-empty" @click="openAdd()"><template #icon><Lightning /></template>{{ t('shortcutWorkspace.newShortcut') }}</PgButton></template>
      </PgEmpty>
      <template v-else-if="view">
        <p v-if="searching && !rows.length" class="no-match">{{ t('shortcutWorkspace.noMatch', { query: query.trim() }) }}<LinkButton @click="query = ''; searchInput?.focus()">{{ t('shortcuts.clearSearch') }}</LinkButton></p>
        <div v-else ref="tree" class="tree" role="tree" :aria-label="t(sourceOnly ? 'shortcutWorkspace.cardsFolder' : 'shortcuts.title')" :aria-describedby="`${uid}-hint`" @keydown="onTreeKey">
          <template v-for="row in rows" :key="row.key">
            <div class="row" :class="[row.kind, { searching, 'one-line': row.kind === 'item' && !row.preview.length && !(searching && row.path.length) }]" :style="indent(row)" role="none">
              <div
                class="node"
                role="treeitem"
                :tabindex="row.key === tabKey ? 0 : -1"
                :aria-level="row.level"
                :aria-setsize="row.setsize"
                :aria-posinset="row.posinset"
                :aria-expanded="row.kind === 'folder' && !searching ? row.open : undefined"
                :aria-disabled="blocked || undefined"
                :data-key="row.key"
                :data-testid="row.kind === 'folder' ? 'shortcut-folder-row' : 'shortcut-item'"
                @click="activate(row)"
                @focus="focusKey = row.key"
                @contextmenu.prevent="openRowMenu(row)"
              >
                <template v-if="row.kind === 'folder'">
                  <el-icon v-if="!searching" class="chev" :class="{ open: row.open }" aria-hidden="true"><ChevronRight /></el-icon>
                  <el-icon class="kind" aria-hidden="true"><FolderOpened v-if="row.open" /><Folder v-else /></el-icon>
                  <span class="name"><template v-for="(segment, index) in row.segments" :key="index"><mark v-if="segment.match">{{ segment.text }}</mark><template v-else>{{ segment.text }}</template></template></span>
                  <span v-if="searching && row.path.length" class="where">{{ pathText(row) }}</span>
                  <span class="count" aria-hidden="true">{{ row.count || t('shortcutWorkspace.folderEmpty') }}</span>
                  <span class="pg-sr-only">{{ t('shortcutWorkspace.folderItems', { n: row.count }, row.count) }}</span>
                </template>
                <template v-else>
                  <span class="kind" aria-hidden="true"><Icon v-if="iconOf(row.item)" :icon="iconOf(row.item)!" /><Grid v-else-if="row.item.source === 'starter'" /><Lightning v-else /></span>
                  <span class="text">
                    <span class="title"><template v-for="(segment, index) in row.titleSegments" :key="index"><mark v-if="segment.match">{{ segment.text }}</mark><template v-else>{{ segment.text }}</template></template></span>
                    <span class="preview"><template v-if="searching && row.path.length">{{ pathText(row) }} · </template><template v-for="(piece, index) in row.preview" :key="index"><template v-if="piece.math"><span v-if="previewMath.get(piece.text)" class="preview-math" v-html="previewMath.get(piece.text)" /><code v-else class="preview-tex">{{ piece.text }}</code></template><mark v-else-if="piece.match">{{ piece.text }}</mark><span v-else-if="piece.ref" class="ref">{{ piece.text }}</span><template v-else>{{ piece.text }}</template>{{ ' ' }}</template></span>
                  </span>
                </template>
              </div>
              <span v-if="row.kind === 'item' || rowMenu(row).length" class="acts" role="none" @keydown="onActsKey($event, row.key)">
                <PgIconButton v-if="row.kind === 'item'" :size="28" :icon-size="16" tabindex="-1" :label="t('shortcutWorkspace.viewNamed', { title: row.item.title })" :tip="t('shortcutWorkspace.view')" data-testid="shortcut-view" @click="openDetail(row.item)"><View /></PgIconButton>
                <PgMenu v-if="rowMenu(row).length" :ref="menu => setRowMenu(row.key, menu)" :items="rowMenu(row)" :label="t('shortcutWorkspace.moreNamed', { title: rowTitle(row) })" placement="bottom-end" @select="onRowMenu(row, $event)">
                  <template #trigger="{ props: bind }">
                    <PgIconButton v-bind="bind" class="more" :size="28" :icon-size="16" tabindex="-1" :label="t('shortcutWorkspace.moreNamed', { title: rowTitle(row) })" :tip="t('files.more')" :disabled="blocked" data-testid="shortcut-more"><More /></PgIconButton>
                  </template>
                </PgMenu>
              </span>
            </div>
            <!-- Seen, not read: the folder's row already says it holds nothing, and its
                 menu has 在这里新建快捷方式 for a keyboard. Inside the tree only rows take focus. -->
            <p v-if="row.kind === 'folder' && row.open && !row.count && !searching" class="hint" aria-hidden="true" :style="{ '--indent': `${8 + row.level * 20 + 20}px` }">{{ t('shortcutWorkspace.emptyFolder') }}<LinkButton v-if="editable" tabindex="-1" :disabled="blocked" @click="openAdd(row.folder.id)">{{ t('shortcutWorkspace.emptyFolderNew') }}</LinkButton></p>
          </template>
        </div>
      </template>
    </div>

    <footer v-if="footer && !detail" class="foot" data-testid="shortcuts-footer"><span class="foot-text">{{ footer }}</span></footer>
    <span :id="`${uid}-hint`" class="pg-sr-only">{{ t('shortcutWorkspace.treeHint') }}</span>
    <span class="pg-sr-only" aria-live="polite">{{ announcement }}</span>

    <ShortcutEditorDialog v-if="editable" ref="editor" v-model="editing" :item="draft" :existing="editingExisting" :scope-key="scope" :session-id="sessionId" :library="view?.shortcuts || []" :reference-choices="referenceEntries" :resolve-reference="resolveReference" :skills="skills" :disabled="disabled" :save="saveDraft" :prepare-parts="prepareParts" :upload-file="uploadFile" :pick-information="pickInformation" />
    <InformationPickerDialog v-if="editable && informationPickerOpen" :model-value="informationPickerOpen" :disabled="informationPickerBusy" :error="informationPickerError" @update:model-value="!$event && informationPicker.cancel()" @select="informationPicker.select" />
    <el-dialog v-model="deleteOpen" :title="t('shortcutWorkspace.deleteQuestion', { title: deleteTarget?.title || '' })" width="min(420px, calc(100vw - 32px))" append-to-body :show-close="false" :close-on-click-modal="!saving" :close-on-press-escape="!saving" data-testid="shortcut-delete-confirm" @opened="deleteCancel?.$el?.focus()">
      <p class="dialog-body">{{ t('shortcutWorkspace.deleteBody') }}</p>
      <p v-if="deleteError" class="dialog-error" role="alert">{{ deleteError }}</p>
      <template #footer>
        <PgButton ref="deleteCancel" :disabled="saving" @click="deleteTarget = null">{{ t('shortcuts.cancel') }}</PgButton>
        <PgButton danger :loading="saving" :disabled="disabled || !editable || deletingScope !== scope || !view" data-testid="shortcut-delete-yes" @click="remove">{{ t('shortcuts.deleteConfirm') }}</PgButton>
      </template>
    </el-dialog>
    <el-dialog :model-value="!!folderDraft" :title="t(folderMode === 'create' ? 'shortcutWorkspace.addFolder' : 'shortcutWorkspace.renameFolder')" width="min(420px, calc(100vw - 32px))" append-to-body :show-close="false" :close-on-click-modal="false" :close-on-press-escape="!saving" :before-close="closeFolder" data-testid="shortcut-folder-editor" @opened="folderNameInput?.focus()">
      <form v-if="folderDraft" class="folder-form" novalidate @submit.prevent="saveFolder">
        <label :for="`${uid}-folder-name`">{{ t('shortcutWorkspace.nameLabel') }}</label>
        <el-input :id="`${uid}-folder-name`" ref="folderNameInput" v-model="folderDraft.name" :disabled="saving" :placeholder="t('shortcutWorkspace.folderNamePlaceholder')" :aria-invalid="folderError ? 'true' : undefined" data-testid="shortcut-folder-name" />
        <p v-if="folderMode === 'create'" class="folder-place">{{ folderPlace }}</p>
        <p v-if="folderError || folderScope !== scope" class="dialog-error" role="alert">{{ folderScope !== scope ? t('shortcuts.scopeChanged') : folderError }}</p>
      </form>
      <template #footer>
        <PgButton :disabled="saving" @click="closeFolder">{{ t('shortcuts.cancel') }}</PgButton>
        <PgButton variant="solid" :disabled="disabled || !editable || folderScope !== scope || !folderDraft?.name.trim()" :loading="saving" data-testid="shortcut-folder-save" @click="saveFolder">{{ t(folderMode === 'create' ? 'shortcutWorkspace.create' : 'shortcuts.save') }}</PgButton>
      </template>
    </el-dialog>
    <el-dialog :model-value="!!folderDelete" :title="t('shortcutWorkspace.deleteFolderQuestion', { name: folderDelete?.name || '' })" width="min(420px, calc(100vw - 32px))" append-to-body :show-close="false" :close-on-click-modal="!saving" :close-on-press-escape="!saving" data-testid="shortcut-folder-delete-confirm" @update:model-value="!saving && !$event && (folderDelete = null)" @opened="folderDeleteCancel?.$el?.focus()">
      <p class="dialog-body">{{ folderDeleteBlocked ? t('shortcutWorkspace.folderNotEmpty', { name: folderDelete?.name }) : t('shortcutWorkspace.deleteFolderBody') }}</p>
      <p v-if="folderDeleteError" class="dialog-error" role="alert">{{ folderDeleteError }}</p>
      <template #footer>
        <PgButton ref="folderDeleteCancel" :disabled="saving" @click="folderDelete = null">{{ t('shortcuts.cancel') }}</PgButton>
        <PgButton v-if="!folderDeleteBlocked" danger :disabled="disabled || !editable || folderDeleteScope !== scope" :loading="saving" data-testid="shortcut-folder-delete-yes" @click="removeFolder">{{ t('shortcuts.remove') }}</PgButton>
      </template>
    </el-dialog>
    <ConfirmDialog ref="leaveDialog" />
  </section>
</template>
<style scoped>
.shortcuts-panel { display: flex; flex-direction: column; height: 100%; min-height: 0; min-width: 0; color: var(--el-text-color-primary); background: var(--el-bg-color); }

/* Search: a row of its own under the bar, 40 high (47). */
.search-row { flex: none; display: flex; align-items: center; gap: 8px; height: 40px; padding: 0 8px 0 12px; box-sizing: border-box; border-bottom: 1px solid var(--el-border-color-extra-light); }
.search-icon { flex: none; font-size: 1rem; color: var(--el-text-color-secondary); }
.search-input { flex: 1 1 auto; min-width: 0; height: 28px; padding: 0; border: 0; outline: 0; background: transparent; color: var(--el-text-color-primary); font: inherit; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.search-input::placeholder { color: var(--el-text-color-placeholder); }
.search-input::-webkit-search-cancel-button { display: none; }
.search-row:focus-within { box-shadow: inset 0 -2px 0 var(--pg-accent-line); }

.body { flex: 1 1 auto; min-height: 0; overflow: auto; overscroll-behavior: contain; padding: 4px 0; }

/* The tree: one row a folder (32) or a shortcut (56), twenty further in a level. */
.tree { display: flex; flex-direction: column; }
.row { position: relative; display: flex; align-items: stretch; min-width: 0; }
.row:hover, .row:has(:focus-visible) { background: var(--el-fill-color-light); }
.node { flex: 1 1 auto; min-width: 0; display: flex; align-items: center; gap: 6px; padding: 0 12px 0 var(--indent); box-sizing: border-box; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); color: var(--el-text-color-primary); cursor: pointer; outline: none; user-select: none; }
.folder .node { height: 32px; }
.item .node { min-height: 56px; align-items: flex-start; gap: 8px; padding-top: 9px; padding-bottom: 9px; padding-left: calc(var(--indent) + 20px); }
.searching.item .node { padding-left: 12px; }
.one-line .node { align-items: center; padding-top: 0; padding-bottom: 0; }
.one-line .kind { margin-top: 0; }
.searching.folder .node { padding-left: 12px; }
.node[aria-disabled="true"] { cursor: default; }
.node:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; border-radius: var(--pg-radius-tag); }
.chev { flex: 0 0 14px; width: 14px; font-size: 0.875rem; color: var(--el-text-color-secondary); transition: transform var(--pg-dur-fast) var(--pg-ease); }
.chev.open { transform: rotate(90deg); }
.kind { flex: 0 0 16px; width: 16px; height: 16px; display: inline-flex; align-items: center; justify-content: center; font-size: 1rem; color: var(--el-text-color-regular); }
.kind :deep(svg) { width: 16px; height: 16px; }
.item .kind { margin-top: 2px; }
.name { flex: 0 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.where { flex: 0 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.count { flex: none; margin-left: auto; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; }
.text { flex: 1 1 auto; min-width: 0; display: flex; flex-direction: column; }
.title { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-weight: 500; }
.preview { min-width: 0; max-height: var(--pg-line-note); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.preview .ref { color: var(--pg-accent-text); }
/* On the words' baseline; fractions are written on the line (oneLineTex), so
   a formula fits the line and the words beside it keep their place. */
.preview-math { display: inline; }
/* An ellipsis would cut a formula's parts apart: a line holding one fades out instead. */
.preview:has(> .preview-math) { text-overflow: clip; mask-image: linear-gradient(to right, black calc(100% - 2em), transparent); }
.preview-math :deep(.katex) { font-size: inherit; line-height: 1; vertical-align: baseline; }
.preview-tex { font-family: var(--pg-mono); font-size: inherit; line-height: inherit; vertical-align: baseline; }
mark { padding: 0 1px; border-radius: 2px; background: color-mix(in srgb, var(--el-color-primary) 18%, transparent); color: inherit; }

/* 查看 and 更多: hidden until the row is pointed at or holds focus (45: a button
   that shows on hover shows on focus too). Twenty-four square, as on 41. */
.acts { position: absolute; right: 8px; top: 50%; transform: translateY(-50%); display: flex; align-items: center; gap: 4px; opacity: 0; pointer-events: none; transition: opacity var(--pg-dur-fast) var(--pg-ease); }
.folder .acts { top: 16px; }
.item .acts { top: 28px; }
.acts :deep(.pg-iconbtn) { width: 24px; height: 24px; border-radius: var(--pg-radius-tag); }
.row:hover .acts, .row:has(:focus-visible) .acts, .acts:focus-within, .acts:has([aria-expanded="true"]) { opacity: 1; pointer-events: auto; }
.row:hover .count, .row:has(:focus-visible) .count, .row:has(.acts:focus-within) .count { visibility: hidden; }
.row.item:hover .node, .row.item:has(:focus-visible) .node { padding-right: 68px; }
.row.folder:hover .node, .row.folder:has(:focus-visible) .node { padding-right: 40px; }

/* A line in the list that is not a row: an empty folder, nothing found. */
.hint, .no-match { display: flex; align-items: center; gap: 6px; min-height: 32px; margin: 0; padding: 0 12px 0 var(--indent, 12px); color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.no-match { padding-top: 8px; }

/* Nothing yet, or nothing loaded: in the middle, one thing to do (09, 17). */

/* Loading: the rows' outline, no words (31). */
.skeleton { padding: 4px 0; }
.skeleton-row { display: flex; flex-direction: column; justify-content: center; gap: 8px; height: 56px; padding: 0 12px 0 28px; }
.skeleton-row span { display: block; height: 12px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color); }
.skeleton-row span + span { height: 10px; background: var(--el-fill-color-light); }

/* 底栏: how many, 36 high, as on 41. */
.foot { flex: none; display: flex; align-items: center; gap: 8px; height: 36px; padding: 0 12px 0 16px; box-sizing: border-box; border-top: 1px solid var(--el-border-color-extra-light); color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.foot-text { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

/* 查看: the list gives way, as a file's preview does (25). */
.detail { flex: 1 1 auto; min-height: 0; display: flex; flex-direction: column; }
.detail-bar { flex: none; display: flex; align-items: center; gap: 6px; height: 40px; padding: 0 8px 0 6px; box-sizing: border-box; border-bottom: 1px solid var(--el-border-color-extra-light); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.detail-bar :deep(.pg-iconbtn:not(:hover, .is-active)) { color: var(--el-text-color-secondary); }
.crumbs { flex: 1 1 auto; min-width: 0; display: flex; align-items: center; gap: 6px; overflow: hidden; white-space: nowrap; }
.crumb { flex: 0 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; color: var(--el-text-color-secondary); }
.crumb-sep { flex: none; color: var(--el-text-color-secondary); }
.crumb-current { flex: 0 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; font-weight: 500; }
.format-btn { flex: none; display: inline-flex; align-items: center; gap: 4px; height: 28px; padding: 0 6px 0 8px; border: 0; border-radius: var(--pg-radius-control); background: none; color: var(--el-text-color-regular); font: inherit; font-size: var(--pg-font-note); line-height: var(--pg-line-note); cursor: pointer; }
.format-btn:hover, .format-btn[aria-expanded="true"] { background: var(--el-fill-color-light); }
.format-btn .el-icon { font-size: 0.75rem; }
.format-btn:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.detail-body { flex: 1 1 auto; min-height: 0; overflow: auto; overscroll-behavior: contain; padding: 16px 20px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); user-select: text; overflow-wrap: anywhere; outline: none; }
.detail-body:focus-visible { box-shadow: inset 0 0 0 2px var(--el-color-primary); }
.detail-body :deep(.bar) { display: none; }
.detail-body :deep(.code-block) { border: 0; background: transparent; margin: -12px -14px; }
.detail-body :deep(.body) { overflow: visible; }
.detail-body :deep(pre), .detail-body :deep(.txt) { white-space: pre-wrap; overflow-wrap: anywhere; }
.detail-foot { flex: none; display: flex; align-items: center; gap: 8px; height: 48px; padding: 0 12px 0 16px; box-sizing: border-box; border-top: 1px solid var(--el-border-color-extra-light); }
.detail-meta { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }

.dialog-body { margin: 0; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); overflow-wrap: anywhere; }
.dialog-error { margin: 8px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.folder-form { display: flex; flex-direction: column; gap: 6px; }
.folder-form label { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; }
.folder-place { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }

/* No pointer to hover with: 更多 stays, and every row is 44 to press (13). */
@media (hover: none), (pointer: coarse) {
  .acts { opacity: 1; pointer-events: auto; }
  .acts :deep(.pg-iconbtn) { width: 44px; height: 44px; }
  .acts :deep(.pg-iconbtn:not(.more)) { display: none; }
  .folder .node { height: 44px; }
  .folder .acts { top: 22px; }
  .count { visibility: hidden; }
  .node { padding-right: 52px; }
}
/* A phone's width (13: under 600, the panel then under 520), with or without a
   pointer: the same, as the information library's tab beside it does. */
@container shortcut-workspace (max-width: 520px) {
  .acts { opacity: 1; pointer-events: auto; }
  .acts :deep(.pg-iconbtn) { width: 44px; height: 44px; }
  .acts :deep(.pg-iconbtn:not(.more)) { display: none; }
  .folder .node { height: 44px; }
  .folder .acts { top: 22px; }
  .count { visibility: hidden; }
  .node { padding-right: 52px; }
}

@media (forced-colors: active) {
  .row:hover .node, .row:has(:focus-visible) .node { outline: 1px solid CanvasText; outline-offset: -1px; }
  mark { forced-color-adjust: none; background: Highlight; color: HighlightText; }
}
</style>
