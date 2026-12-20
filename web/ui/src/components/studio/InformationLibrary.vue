<script setup lang="ts">
/**
 * The information library (ui-details 48): what every Agent shares, one list
 * of folders, files and shortcuts.
 *
 * Two forms of the same component:
 *
 *   Studio    the page: the head and toolbar of board 36, a path row inside a
 *             folder, the list (56px title/excerpt rows; 40px folders), the menus
 *             of board 22, uploads and drops. A row opens: a folder goes in,
 *             a file or shortcut opens its preview.
 *   picker    one tab of the conversation's shortcut panel (board 47): a
 *             tree that opens in place like the shortcuts and the workspace
 *             files, 32px folders and 56px title/excerpt rows; a click references a file into the message
 *             box, 查看 sits on the row, the footer counts.
 *   choose    "从信息库添加": the same tree in a dialog, where a click only
 *             chooses and the bar under it — what is chosen, Preview, Cancel,
 *             Add — is the dialog's footer.
 *
 * Either way a reference reads the exact version first (loadDetail) and
 * hands on that one, never a newer one that arrived in between. There is no
 * second folder tree beside the Studio navigation any more, and no card view
 * or "flatten": the path and the search do that work.
 */
import { computed, nextTick, onBeforeUnmount, provide, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { Icon } from "@iconify/vue/offline";
import { fileIcon } from "@/components/fileIcons";
import { ArrowUpRight, Book, Check, ChevronDown, ChevronLeft, ChevronRight, Delete, DocumentCopy, Download, Edit, Folder, FolderOpened, Lightning, Loading, More, Plus, Refresh, Search, Upload, View } from "@/components/icons/lineIcons";
import { PgButton, PgField, PgIconButton, PgMenu, confirmAction, toast, vTip, type PgMenuEntry } from "@/components/base";
import { rovingIndex, rovingMove } from "@/components/base/roving";
import { informationApi, InformationAPIError, type InformationEntry, type InformationTree } from "@/api/information";
import { shortcutsApi, shortcutEntries, type ShortcutSnapshot } from "@/api/shortcuts";
import { platformApi } from "@/api/platform";
import { api } from "@/api/client";
import type { PlatformAgent } from "@/agent/platformTypes";
import type { MessageInputPart, SkillInfo } from "@/api/types";
import { informationDescendants, informationPath, informationVisible, restoreInformationView } from "@/agent/informationLibrary";
import { fileComposerPart, shortcutComposerPart } from "@/agent/composerParts";
import { useInformationFilePicker } from "@/agent/useInformationFilePicker";
import { shortcutSearchSegments } from "@/components/shortcutPresentation";
import { validateInputParts } from "@/agent/shortcutStructure";
import { registerStudioNavigationGuard } from "@/agent/studioNavigation";
import { formatMoment, formatRelativeShort } from "@/agent/timeText";
import { formatSize } from "@/agent/fileRows";
import { informationRowSummary } from "@/agent/informationRows";
import { randomUUID } from "@/utils/uuid";
import ShortcutEditorDialog from "@/components/ShortcutEditorDialog.vue";
import ShortcutDetails from "@/components/ShortcutDetails.vue";
import InformationEntryDialog from "@/components/InformationEntryDialog.vue";
import InformationMoveTargetTree from "./InformationMoveTargetTree.vue";
import { informationCanMoveTo } from "./informationMoveTargets";
import { workspaceFileNavigationKey } from "@/agent/workspaceFileNavigation";
import ConfirmDialog from "@/components/ConfirmDialog.vue";
import StudioEntrySkeleton from "@/components/studio/StudioEntrySkeleton.vue";
import StudioPageHead from "./StudioPageHead.vue";
import StudioToolbar from "./StudioToolbar.vue";
import StudioSearch from "./StudioSearch.vue";

const props = withDefaults(defineProps<{
  picker?: boolean; filesOnly?: boolean; disabled?: boolean; active?: boolean; agents?: PlatformAgent[];
  /** The picker in a dialog: a click chooses, and the bar under the tree (Cancel, the confirm button) is the dialog's footer. */
  choose?: boolean;
  /** The confirm button of `choose` ("引用"; "添加" where it adds to something). */
  confirmLabel?: string;
}>(), { picker: false, filesOnly: false, disabled: false, active: true, choose: false, confirmLabel: "" });
const emit = defineEmits<{ select: [entry: InformationEntry]; cancel: [] }>();
const { t, locale } = useI18n();
provide(workspaceFileNavigationKey, { scope: () => null, open: () => {} });
const tree = ref<InformationTree | null>(null), loading = ref(false), error = ref(""), busy = ref(false);
const folder = ref(""), selected = ref(""), query = ref("");
const full = ref<InformationEntry | null>(null), detailLoading = ref(false), detailError = ref("");
const previewOpen = ref(false), previewTarget = ref<InformationEntry | null>(null);
const fileInput = ref<HTMLInputElement>(), listEl = ref<HTMLElement>(), dragOver = ref(false);
/** Files being uploaded, first the one in flight, then the ones waiting. */
const uploads = ref<{ key: string; name: string; size: number; state: "uploading" | "queued" }[]>([]);
const nameDialog = ref(false), nameAction = ref<"folder" | "rename">("folder"), nameDraft = ref(""), actionTarget = ref<InformationEntry | null>(null), actionScope = ref(""), actionError = ref("");
const nameInput = ref<{ input?: HTMLInputElement } | null>(null);
const moveDialog = ref(false), moveParent = ref("");
const editOpen = ref(false), editExisting = ref(false), editItem = ref<ShortcutSnapshot>({ id: "", title: "", content: "", icon: "" }), editEntry = ref<InformationEntry | null>(null), editParent = ref(""), editScope = ref("");
const skills = ref<SkillInfo[]>([]);
const referenceChoices = computed(() => entries.value.filter(entry => entry.kind === "shortcut").map(entry => ({ id: entry.id, title: entry.name })));
const importOpen = ref(false), sourceAgent = ref(""), sourceItems = ref<ShortcutSnapshot[]>([]), sourceID = ref(""), sourceLoading = ref(false), sourceError = ref(""), sourceAgents = ref<PlatformAgent[]>([]);
const confirm = ref<InstanceType<typeof ConfirmDialog> | null>(null);
/** The row whose menu is open, and the row the list's one tab stop sits on. */
const menuFor = ref(""), newMenuOpen = ref(false), focusRow = ref("");
/** The picker's tree: the folders open in place. */
const expanded = ref<string[]>([]);
/** A click in the panel waiting for its exact version to be read before it is referenced. */
const pendingInsert = ref("");
let disposed = false, loadSequence = 0, detailSequence = 0, sourceSequence = 0, moveSequence = 0;
let controller: AbortController | undefined, detailController: AbortController | undefined;
const entries = computed(() => tree.value?.entries || []);
const browsableEntries = computed(() => props.filesOnly ? entries.value.filter(entry => entry.kind !== "shortcut") : entries.value);
const writable = computed(() => !props.picker && !!tree.value?.can_write && !props.disabled);
const visible = computed(() => informationVisible(browsableEntries.value, folder.value, query.value, false));
const crumbs = computed(() => informationPath(entries.value, folder.value));
const selectedMeta = computed(() => browsableEntries.value.find(entry => entry.id === selected.value));
const currentMoveEntry = computed(() => entries.value.find(entry => entry.id === actionTarget.value?.id));
const currentMoveParent = computed(() => currentMoveEntry.value?.parent_id ?? actionTarget.value?.parent_id ?? "");
const moveSelectionDirty = computed(() => moveDialog.value && moveParent.value !== currentMoveParent.value);
const moveCanSubmit = computed(() => moveDialog.value && !!tree.value && !!currentMoveEntry.value && writable.value && editableScopesCurrent.value && !busy.value && !loading.value && moveParent.value !== currentMoveParent.value && informationCanMoveTo(entries.value, currentMoveEntry.value.id, moveParent.value));
const selectedSource = computed(() => sourceItems.value.find(item => item.id === sourceID.value));
const editableScopesCurrent = computed(() => actionScope.value === tree.value?.scope_id);
/** "9 项 · 所有 Agent 共用": the files and shortcuts, not the folders that hold them. */
const headNote = computed(() => { if (!tree.value) return ""; const n = entries.value.filter(entry => entry.kind !== "folder").length; return t("information.headNote", { n }, n); });
const folderName = computed(() => crumbs.value[crumbs.value.length - 1]?.name || t("information.root"));
/** Each row: a short time, its exact tooltip, the excerpt and the folder count. */
const listed = computed(() => {
  if (!props.picker || query.value.trim()) return visible.value.map(entry => ({ entry, depth: 0 }));
  const out: { entry: InformationEntry; depth: number }[] = [], seen = new Set<string>();
  const walk = (parent: string, depth: number) => { for (const entry of informationVisible(browsableEntries.value, parent, "", false)) { if (seen.has(entry.id)) continue; seen.add(entry.id); out.push({ entry, depth }); if (entry.kind === "folder" && expanded.value.includes(entry.id)) walk(entry.id, depth + 1); } };
  walk("", 0); return out;
});
const rows = computed(() => {
  const now = Date.now(), children = new Map<string, number>();
  for (const entry of browsableEntries.value) children.set(entry.parent_id, (children.get(entry.parent_id) || 0) + 1);
  return listed.value.map(({ entry, depth }) => {
    const at = Date.parse(entry.updated_at), count = children.get(entry.id) || 0;
    return {
      entry, depth, open: expanded.value.includes(entry.id), tree: props.picker && !query.value.trim(),
      time: Number.isNaN(at) ? "" : formatRelativeShort(at, now, locale.value),
      fullTime: Number.isNaN(at) ? "" : formatMoment(at, locale.value),
      summary: informationRowSummary(entry, t, locale.value),
      count: entry.kind === "folder" ? (count ? t("information.items", { n: count }, count) : t("information.emptyCount")) : "",
      where: informationPath(entries.value, entry.parent_id).map(item => item.name).join(" / ") || t("information.root"),
      menu: rowMenu(entry),
    };
  });
});
/** The panel's footer: "6 个文件 · 1 个快捷方式 · 4 个文件夹". */
const countLine = computed(() => (["file", "shortcut", "folder"] as const).map(kind => { const n = browsableEntries.value.filter(entry => entry.kind === kind).length; return n ? t(`information.count.${kind}`, { n }, n) : ""; }).filter(Boolean).join(" · "));
function pathLabel(id: string) { return [t("information.root"), ...informationPath(entries.value, id).map(entry => entry.name)].join(" / "); }
function iconFor(entry: InformationEntry) { return fileIcon(entry.file?.name || entry.name); }
function preview(item: InformationEntry) { if (props.disabled) return; if (item.kind === "folder") { openFolder(item); return; } previewTarget.value = item; previewOpen.value = true; }
function errorText(value: unknown) { return value instanceof Error ? value.message : String(value); }
function persist() { if (!tree.value) return; try { localStorage.setItem(`pogo:information:view:${tree.value.scope_id}`, JSON.stringify({ folder: folder.value, selected: selected.value, expanded: expanded.value })); } catch { /* Browsing remains available when preferences cannot be saved. */ } }
watch([folder, selected, expanded], persist, { deep: true });
function adopt(next: InformationTree) {
  const priorScope = tree.value?.scope_id, changed = priorScope !== next.scope_id; tree.value = next;
  if (changed) { let raw: string | null = null; try { raw = localStorage.getItem(`pogo:information:view:${next.scope_id}`); } catch { /* no local preferences */ } const state = restoreInformationView(raw, next.entries); folder.value = props.picker ? "" : state.folder; selected.value = state.selected; expanded.value = state.expanded; if (priorScope) query.value = ""; }
  else { if (folder.value && !next.entries.some(entry => entry.id === folder.value && entry.kind === "folder")) folder.value = ""; if (selected.value && !next.entries.some(entry => entry.id === selected.value)) selected.value = ""; expanded.value = expanded.value.filter(id => next.entries.some(entry => entry.id === id && entry.kind === "folder")); }
}
function adoptMutation(next: InformationTree) {
  if (tree.value?.scope_id === next.scope_id && tree.value.revision > next.revision) return;
  adopt(next);
  // Mutation responses keep their original shape. Fetch list-only excerpts
  // after a save/upload, and ignore a response if another revision arrived.
  void (async () => {
    try {
      const listed = await informationApi.tree();
      if (!disposed && tree.value?.scope_id === next.scope_id && tree.value.revision === next.revision && listed.scope_id === next.scope_id && listed.revision >= next.revision) adopt(listed);
    } catch { /* Keep the successful mutation visible; Refresh can retry the list. */ }
  })();
}
async function load() {
  if (busy.value) return;
  const ticket = ++loadSequence; controller?.abort(); const current = new AbortController(); controller = current; loading.value = true; error.value = "";
  try { const result = await informationApi.tree(current.signal); if (!disposed && ticket === loadSequence) adopt(result); }
  catch (value) { if (!disposed && ticket === loadSequence && !current.signal.aborted) error.value = t("information.loadFailed", { message: errorText(value) }); }
  finally { if (!disposed && ticket === loadSequence) loading.value = false; }
}
watch(() => props.active, active => { if (active && !tree.value && !loading.value) void load(); }, { immediate: true });
async function loadDetail() {
  const item = selectedMeta.value, scope = tree.value?.scope_id, ticket = ++detailSequence; detailController?.abort(); full.value = null; detailError.value = ""; detailLoading.value = false;
  if (!props.picker || !item || item.kind === "folder") return;
  const current = new AbortController(); detailController = current; detailLoading.value = true;
  try {
    const result = await informationApi.entry(item.id, item.version, current.signal);
    if (!disposed && ticket === detailSequence && tree.value?.scope_id === scope) { full.value = result; if (pendingInsert.value === result.id) { pendingInsert.value = ""; reference(); } }
  } catch (value) { if (!disposed && ticket === detailSequence && !current.signal.aborted) detailError.value = t("information.previewError", { message: errorText(value) }); }
  finally { if (!disposed && ticket === detailSequence) detailLoading.value = false; }
}
watch(() => [selected.value, selectedMeta.value?.version, tree.value?.scope_id], () => { void loadDetail(); });
watch(() => tree.value?.scope_id, () => { previewOpen.value = false; previewTarget.value = null; }, { flush: "sync" });
watch(() => [tree.value?.scope_id, tree.value?.can_write, props.disabled, props.picker], () => { moveSequence++; }, { flush: "sync" });
function selectItem(item: InformationEntry) {
  if (props.disabled) return;
  if (item.kind === "folder") { if (props.picker) reveal(item); else openFolder(item); return; }
  selected.value = item.id;
  if (!props.picker) { preview(item); return; }
  if (props.choose) return;
  // The panel: a click references. The exact version is read first; a second
  // click on the same row after that references it again at once.
  if (full.value?.id === item.id && full.value.version === item.version && !detailLoading.value) { reference(); return; }
  pendingInsert.value = item.id;
  if (detailError.value && !detailLoading.value) void loadDetail();
}
/** A folder in the picker: opened or closed where it is; one found by a search is opened in the tree. */
function reveal(item: InformationEntry) {
  if (query.value.trim()) { query.value = ""; expanded.value = [...new Set([...expanded.value, ...informationPath(entries.value, item.id).map(entry => entry.id)])]; focusRow.value = item.id; return; }
  toggle(item);
}
function toggle(item: InformationEntry) { expanded.value = expanded.value.includes(item.id) ? expanded.value.filter(id => id !== item.id) : [...expanded.value, item.id]; }
/** Into a folder (or to the top). The row that was clicked is gone from the new list, so keyboard focus moves on with it. */
function openFolder(item?: InformationEntry, focusOn = "") {
  const hadFocus = typeof document !== "undefined" && !!listEl.value?.contains(document.activeElement);
  folder.value = item?.id || ""; selected.value = ""; query.value = ""; focusRow.value = focusOn;
  if (hadFocus) void nextTick(() => focusListRow(focusOn));
}
function goUp(fromKeyboard = false) {
  if (!folder.value) return;
  const from = folder.value, parent = entries.value.find(entry => entry.id === crumbs.value[crumbs.value.length - 2]?.id);
  openFolder(parent, from);
  if (fromKeyboard) void nextTick(() => focusListRow(from));
}
function clearSearch() { query.value = ""; }
function mutationError(value: unknown) {
  if (value instanceof InformationAPIError && value.current && value.current.scope_id === tree.value?.scope_id) adoptMutation(value.current);
  return value instanceof InformationAPIError && value.code === "INFORMATION_CONFLICT" ? t("information.conflict") : value instanceof InformationAPIError && value.code === "INFORMATION_NAME_CONFLICT" ? t("information.nameConflict") : errorText(value);
}
function beginAction(item: InformationEntry | null) { actionTarget.value = item; actionScope.value = tree.value?.scope_id || ""; actionError.value = ""; }
function newFolder() { if (!writable.value || busy.value) return; beginAction(null); nameAction.value = "folder"; nameDraft.value = ""; nameDialog.value = true; }
function rename(item: InformationEntry) { if (!writable.value || busy.value) return; beginAction(item); nameAction.value = "rename"; nameDraft.value = item.name; nameDialog.value = true; }
/** A new name is mostly a new stem: the part before the extension is selected, the extension kept. */
function selectStem() {
  const input = nameInput.value?.input; if (!input) return;
  input.focus();
  const dot = nameAction.value === "rename" && actionTarget.value?.kind === "file" ? nameDraft.value.lastIndexOf(".") : -1;
  input.setSelectionRange(0, dot > 0 ? dot : nameDraft.value.length);
}
async function saveName() {
  if (!tree.value || busy.value || !writable.value || !nameDraft.value.trim()) return;
  if (!editableScopesCurrent.value) { actionError.value = t("information.scopeChanged"); return; }
  busy.value = true; actionError.value = "";
  const name = nameDraft.value.trim(), creating = nameAction.value === "folder";
  try { const result = creating ? await informationApi.create({ revision: tree.value.revision, parent_id: folder.value, kind: "folder", name }) : await informationApi.update(actionTarget.value!.id, { revision: tree.value.revision, name }); if (disposed) return; adoptMutation(result); nameDialog.value = false; if (result.entry && !creating) selected.value = result.entry.id; toast(t(creating ? "information.created" : "information.renamed", { name })); }
  catch (value) { if (!disposed) actionError.value = mutationError(value); }
  finally { if (!disposed) busy.value = false; }
}
function askMove(item: InformationEntry) { if (!writable.value || busy.value || loading.value) return; const current = entries.value.find(entry => entry.id === item.id); if (!current) return; moveSequence++; beginAction(current); moveParent.value = current.parent_id; moveDialog.value = true; }
/** The footer of the move dialog: where it will go, or what is still missing. */
const moveDestinationText = computed(() => {
  if (!currentMoveEntry.value) return "";
  if (!informationCanMoveTo(entries.value, currentMoveEntry.value.id, moveParent.value)) return t("information.moveTargetGone");
  return moveParent.value === currentMoveParent.value ? t("information.moveChoose") : t("information.moveDestination", { path: pathLabel(moveParent.value) });
});
async function move() {
  if (!moveCanSubmit.value || !tree.value || !currentMoveEntry.value) return;
  const scope = tree.value.scope_id, id = currentMoveEntry.value.id, ticket = moveSequence, target = moveParent.value;
  const current = () => !disposed && ticket === moveSequence && scope === tree.value?.scope_id && actionScope.value === scope && actionTarget.value?.id === id && moveDialog.value && writable.value;
  busy.value = true; actionError.value = "";
  try { const result = await informationApi.update(id, { revision: tree.value.revision, parent_id: target }); if (!current()) return; if (result.scope_id !== scope) { actionError.value = t("information.scopeChanged"); return; } adoptMutation(result); moveDialog.value = false; toast(t("information.moved", { folder: entries.value.find(entry => entry.id === target)?.name || t("information.root") })); }
  catch (value) { if (current()) actionError.value = mutationError(value); }
  finally { if (!disposed) busy.value = false; }
}
/** The tree takes the keys as soon as it opens, on the folder the item is in now. */
function focusMoveTree() { document.querySelector<HTMLElement>('[data-testid="information-move-tree"] [role="treeitem"][tabindex="0"]')?.focus(); }
async function closeMove() { const ticket = moveSequence; if (await confirmLeave() && !disposed && !busy.value && ticket === moveSequence) { moveDialog.value = false; moveSequence++; } }
/** What a delete takes with it, counted the way it is said: "4 个文件和 1 个快捷方式". Kinds with none are left out. */
function deleteBody(item: InformationEntry) {
  if (item.kind !== "folder") return t("information.deleteBody", { name: item.name });
  const ids = informationDescendants(entries.value, item.id), inside = entries.value.filter(entry => ids.has(entry.id) && entry.id !== item.id);
  const parts = (["folder", "file", "shortcut"] as const).map(kind => { const n = inside.filter(entry => entry.kind === kind).length; return n ? t(`information.count.${kind}`, { n }, n) : ""; }).filter(Boolean);
  if (!parts.length) return t("information.deleteBody", { name: item.name });
  const contents = typeof Intl.ListFormat === "function" ? new Intl.ListFormat(locale.value, { type: "conjunction" }).format(parts) : parts.join(", ");
  return t("information.deleteFolderBody", { contents });
}
async function askDelete(item: InformationEntry) {
  if (!writable.value || busy.value) return;
  beginAction(item);
  const ok = await confirmAction({ title: t("information.deleteTitle", { name: item.name }), body: deleteBody(item), confirm: t("information.remove"), cancel: t("information.cancel"), danger: true });
  if (ok && !disposed) await remove();
}
async function remove() {
  if (!tree.value || !actionTarget.value || busy.value || !writable.value || !editableScopesCurrent.value) return;
  const name = actionTarget.value.name, index = visible.value.findIndex(entry => entry.id === actionTarget.value?.id);
  busy.value = true; actionError.value = "";
  try { const result = await informationApi.remove(actionTarget.value.id, tree.value.revision, actionTarget.value.kind === "folder"); if (disposed) return; adoptMutation(result); toast(t("information.removed", { name })); void nextTick(() => focusListIndex(index)); }
  catch (value) { if (!disposed) toast(mutationError(value), { tone: "error" }); }
  finally { if (!disposed) busy.value = false; }
}
async function upload(files: File[]) {
  if (!tree.value || !writable.value || busy.value || !files.length) return;
  const scope = tree.value.scope_id, parent = folder.value; busy.value = true; error.value = "";
  uploads.value = files.map((file, index) => ({ key: `${index}:${file.name}`, name: file.name, size: file.size, state: index ? "queued" : "uploading" }));
  let done = 0;
  try {
    for (const file of files) {
      const result = await informationApi.upload(file, parent, tree.value!.revision);
      if (disposed || tree.value?.scope_id !== scope) return;
      adoptMutation(result); done++;
      uploads.value = uploads.value.slice(1).map((item, index) => index ? item : { ...item, state: "uploading" });
    }
    if (!disposed) toast(t("information.uploaded", { n: done }, done));
  }
  catch (value) { if (!disposed) error.value = t("information.uploadFailed", { name: uploads.value[0]?.name || "", message: mutationError(value) }); }
  finally { if (!disposed) { busy.value = false; uploads.value = []; } }
}
function picked(event: Event) { const input = event.target as HTMLInputElement; void upload(Array.from(input.files || [])); input.value = ""; }
function draggingFiles(event: DragEvent) { return writable.value && !!event.dataTransfer?.types.includes("Files"); }
function onDragOver(event: DragEvent) { if (!draggingFiles(event)) return; event.preventDefault(); dragOver.value = true; }
function onDragLeave(event: DragEvent) { const next = event.relatedTarget as Node | null; if (!next || !(event.currentTarget as HTMLElement).contains(next)) dragOver.value = false; }
function dropped(event: DragEvent) { dragOver.value = false; if (!writable.value || !event.dataTransfer?.files.length) return; event.preventDefault(); void upload(Array.from(event.dataTransfer.files)); }
async function openEditor(item?: InformationEntry) {
  if (!tree.value || busy.value || !writable.value) return;
  const scope = tree.value.scope_id; busy.value = true; error.value = "";
  try {
    const fullEntry = item ? await informationApi.entry(item.id, item.version) : null;
    const catalog = await api.skills().catch(() => null);
    if (disposed || tree.value?.scope_id !== scope) return;
    skills.value = catalog?.skills || [];
    editItem.value = fullEntry?.shortcut ? JSON.parse(JSON.stringify(fullEntry.shortcut)) : { id: randomUUID(), title: "", content: "", icon: "" };
    editEntry.value = fullEntry; editExisting.value = !!fullEntry; editParent.value = item?.parent_id || folder.value; editScope.value = scope; editOpen.value = true;
  } catch (value) { if (!disposed) error.value = mutationError(value); }
  finally { if (!disposed) busy.value = false; }
}
async function resolveReference(id: string) {
  const metadata = entries.value.find(entry => entry.id === id && entry.kind === "shortcut");
  if (!metadata) throw new Error(t("information.scopeChanged"));
  const result = await informationApi.entry(metadata.id, metadata.version);
  if (!result.shortcut) throw new Error(t("information.scopeChanged"));
  return result.shortcut;
}
async function prepareParts(parts: MessageInputPart[]) {
  const check = (list: MessageInputPart[]): boolean => list.every(part => part.type === "file" ? /^information-assets\/[a-f0-9]{64}\/[^/\\\u0000]+$/.test(part.path) : part.type === "shortcut" && part.parts ? check(part.parts) : true);
  if (!check(parts)) throw new Error(t("information.externalAsset"));
  if (validateInputParts(parts)) throw new Error(t("nestedShortcuts.invalid"));
  return parts;
}
async function saveShortcut(item: ShortcutSnapshot) {
  if (!tree.value || tree.value.scope_id !== editScope.value) throw new Error(t("information.scopeChanged"));
  const scope = tree.value.scope_id;
  try { const result = editEntry.value ? await informationApi.update(editEntry.value.id, { revision: tree.value.revision, name: item.title, shortcut: item }) : await informationApi.create({ revision: tree.value.revision, parent_id: editParent.value, kind: "shortcut", name: item.title, shortcut: item }); if (disposed || tree.value?.scope_id !== scope) throw new Error(t("information.scopeChanged")); adoptMutation(result); if (result.entry) selected.value = result.entry.id; toast(t("information.saved")); }
  catch (value) { throw new Error(mutationError(value)); }
}
async function uploadAsset(file: File) { const result = await informationApi.uploadAsset(file); return result.attachment; }
const informationPicker = useInformationFilePicker({
  allowedKinds: ["file", "shortcut"],
  scope: () => JSON.stringify([tree.value?.scope_id, editOpen.value, editItem.value.id, props.active]),
  resolve: async entry => {
    if (!tree.value || tree.value.scope_id !== editScope.value) throw new Error(t("information.scopeChanged"));
    const fullEntry = await informationApi.entry(entry.id, entry.version);
    if (fullEntry.kind === "shortcut" && fullEntry.shortcut) return [shortcutComposerPart({ ...fullEntry.shortcut, id: `${fullEntry.id}_v${fullEntry.version}` })];
    if (fullEntry.kind !== "file" || !fullEntry.file) throw new Error(t("nestedShortcuts.invalid"));
    const file = fullEntry.file;
    return [fileComposerPart({ key: file.asset, path: file.asset, label: file.name, mime: file.mime, size: file.size, status: "ready", asFile: true })];
  },
  errorText: value => t("nestedShortcuts.insertFailed", { message: errorText(value) }),
});
const { open: informationPickerOpen, busy: informationPickerBusy, error: informationPickerError } = informationPicker;
async function showImport() {
  if (!writable.value || busy.value) return;
  beginAction(null); sourceID.value = ""; sourceItems.value = []; sourceError.value = ""; sourceAgent.value = ""; importOpen.value = true;
  try { sourceAgents.value = props.agents || (await platformApi.list()).agents; } catch (value) { sourceError.value = t("information.importSourceError", { message: errorText(value) }); }
  await loadSource();
}
async function loadSource() {
  const agent = sourceAgent.value, ticket = ++sourceSequence; sourceLoading.value = true; sourceItems.value = []; sourceID.value = ""; sourceError.value = "";
  try { const result = await shortcutsApi.list(agent); if (!disposed && ticket === sourceSequence && importOpen.value && sourceAgent.value === agent) sourceItems.value = shortcutEntries(result); }
  catch (value) { if (!disposed && ticket === sourceSequence) sourceError.value = t("information.importSourceError", { message: errorText(value) }); }
  finally { if (!disposed && ticket === sourceSequence) sourceLoading.value = false; }
}
async function importSelected() {
  if (!tree.value || busy.value || !sourceID.value || !editableScopesCurrent.value) return;
  busy.value = true; actionError.value = "";
  try { const result = await informationApi.importShortcut({ revision: tree.value.revision, parent_id: folder.value, source_agent_id: sourceAgent.value, shortcut_id: sourceID.value }); if (disposed) return; adoptMutation(result); importOpen.value = false; if (result.entry) selected.value = result.entry.id; toast(t("information.imported")); }
  catch (value) { if (!disposed) actionError.value = mutationError(value); }
  finally { if (!disposed) busy.value = false; }
}
/** A file straight from its row's menu: the stored bytes of the version listed. */
async function download(item: InformationEntry) {
  if (!item.file) return;
  try {
    const blob = await informationApi.content(item.id, item.version, true), href = URL.createObjectURL(blob), link = document.createElement("a");
    link.href = href; link.download = item.file.name; link.click(); setTimeout(() => URL.revokeObjectURL(href), 1000);
  } catch (value) { if (!disposed) toast(t("information.failed", { message: errorText(value) }), { tone: "error" }); }
}
function reference() { if (full.value && full.value.id === selectedMeta.value?.id && full.value.version === selectedMeta.value?.version && full.value.kind !== "folder" && (!props.filesOnly || full.value.kind === "file") && !props.disabled && !busy.value) emit("select", JSON.parse(JSON.stringify(full.value))); }
/** Where the chosen item is, and which version will be handed on. */
const selectionWhere = computed(() => selectedMeta.value ? `${pathLabel(selectedMeta.value.parent_id)} · ${t("information.version", { n: selectedMeta.value.version })}` : "");
// ── The menus ──
const newItems = computed<PgMenuEntry[]>(() => [
  { key: "folder", label: t("information.folder"), description: t("information.folderDesc"), icon: Folder },
  { key: "shortcut", label: t("information.shortcut"), description: t("information.shortcutDesc"), icon: Lightning },
  { separator: true },
  { key: "import", label: t("information.importShortcut"), description: t("information.importDesc"), icon: DocumentCopy },
]);
function onNew(key: string) { if (key === "folder") newFolder(); else if (key === "shortcut") void openEditor(); else if (key === "import") void showImport(); }
function rowMenu(entry: InformationEntry): PgMenuEntry[] {
  if (props.picker) return [];
  const items: PgMenuEntry[] = [entry.kind === "folder" ? { key: "open", label: t("information.open"), icon: FolderOpened } : { key: "preview", label: t("information.preview"), icon: View }];
  if (entry.kind === "file") items.push({ key: "download", label: t("information.download"), icon: Download });
  if (!writable.value) return items;
  if (entry.kind === "shortcut") items.push({ key: "edit", label: t("information.edit"), icon: Edit });
  items.push({ key: "rename", label: t("information.rename"), icon: Edit }, { key: "move", label: t("information.moveTo"), icon: ArrowUpRight }, { separator: true }, { key: "delete", label: t("information.remove"), icon: Delete, danger: true });
  return items;
}
function onRowMenu(key: string, entry: InformationEntry) {
  if (key === "open") openFolder(entry);
  else if (key === "preview") preview(entry);
  else if (key === "download") void download(entry);
  else if (key === "edit") void openEditor(entry);
  else if (key === "rename") rename(entry);
  else if (key === "move") askMove(entry);
  else if (key === "delete") void askDelete(entry);
}
/** The context menu is the row's own menu, opened at its "more" button. */
function openRowMenu(event: MouseEvent, entry: InformationEntry) { if (props.picker || props.disabled) return; event.preventDefault(); menuFor.value = entry.id; }
/** The "more" button keeps the menu's Enter and Escape, but the up and down arrows move through the list. */
function menuButtonProps(menu: Record<string, unknown>) {
  const { onKeydown, ...rest } = menu as { onKeydown?: (event: KeyboardEvent) => void };
  return { ...rest, onKeydown: (event: KeyboardEvent) => { if (event.key !== "ArrowDown" && event.key !== "ArrowUp") onKeydown?.(event); } };
}
// ── The list's keyboard (ui-details 45): one tab stop, the arrows inside ──
function rowTab(id: string) {
  const ids = listed.value.map(row => row.entry.id);
  const home = ids.includes(focusRow.value) ? focusRow.value : ids.includes(selected.value) ? selected.value : ids[0];
  return id === home ? 0 : -1;
}
function listRows() { return Array.from(listEl.value?.querySelectorAll<HTMLButtonElement>("button.lib-open") || []); }
function focusListRow(id: string) { const all = listRows(); (all.find(button => button.dataset.id === id) || all[0])?.focus(); }
function focusListIndex(index: number) { const all = listRows(); if (all.length) all[Math.max(0, Math.min(index, all.length - 1))]?.focus(); }
function onListKey(event: KeyboardEvent) {
  const target = event.target as HTMLElement, row = target.closest<HTMLElement>("li.lib-row");
  if (!row) return;
  const entry = entries.value.find(item => item.id === row.dataset.id);
  if (props.picker && entry && target.matches("button.lib-open")) {
    // The tree's keys (board 47): → opens or steps in, ← closes or steps out, Space views.
    if (event.key === "ArrowRight") { if (entry.kind !== "folder") row.querySelector<HTMLButtonElement>("button.lib-view-btn")?.focus(); else if (!expanded.value.includes(entry.id)) toggle(entry); else focusListIndex(listRows().findIndex(button => row.contains(button)) + 1); event.preventDefault(); return; }
    if (event.key === "ArrowLeft") { if (entry.kind === "folder" && expanded.value.includes(entry.id) && !query.value.trim()) toggle(entry); else if (entry.parent_id && !query.value.trim()) focusListRow(entry.parent_id); event.preventDefault(); return; }
    if (event.key === " ") { if (entry.kind === "folder") toggle(entry); else preview(entry); event.preventDefault(); return; }
  }
  if (event.key === "ArrowRight" && target.matches("button.lib-open")) { row.querySelector<HTMLButtonElement>("button.lib-more-btn")?.focus(); event.preventDefault(); return; }
  if (event.key === "ArrowLeft" && target.matches("button.lib-more-btn, button.lib-view-btn")) { row.querySelector<HTMLButtonElement>("button.lib-open")?.focus(); event.preventDefault(); return; }
  if (event.key === "Backspace" && folder.value && !query.value) { goUp(true); event.preventDefault(); return; }
  const move = rovingMove(event.key, "vertical");
  if (!move || !target.matches("button.lib-open, button.lib-more-btn, button.lib-view-btn")) return;
  const all = listRows(), at = all.findIndex(button => row.contains(button));
  const next = all[rovingIndex(all.length, at < 0 ? 0 : at, move)];
  if (next) { next.focus(); event.preventDefault(); }
}
async function closeName() { if (await confirmLeave()) nameDialog.value = false; }
async function confirmLeave() {
  if (busy.value) return false;
  const dirtyName = nameDialog.value && nameDraft.value.trim() !== (nameAction.value === "rename" ? actionTarget.value?.name : "");
  if (!dirtyName && !moveSelectionDirty.value) return true;
  return await confirm.value?.ask({ title: t("information.discardTitle"), body: t("information.discardBody"), confirmText: t("information.discard"), cancelText: t("information.cancel"), danger: true }) ?? false;
}
const unregister = registerStudioNavigationGuard(confirmLeave);
function beforeUnload(event: BeforeUnloadEvent) { if (busy.value || nameDialog.value && nameDraft.value.trim() || moveSelectionDirty.value) { event.preventDefault(); event.returnValue = ""; } }
window.addEventListener("beforeunload", beforeUnload);
onBeforeUnmount(() => { disposed = true; controller?.abort(); detailController?.abort(); unregister(); window.removeEventListener("beforeunload", beforeUnload); });
defineExpose({ refresh: load, confirmLeave });
</script>

<template>
  <section class="information-library" :class="{ picker, 'in-panel': picker && !choose, 'is-dropping': dragOver && writable }" data-testid="information-library" :aria-label="t('information.title')" :aria-busy="loading && !tree" @dragover="onDragOver" @dragleave="onDragLeave" @drop="dropped">
    <template v-if="!picker">
      <StudioPageHead :title="t('information.title')" :note="headNote">
        <template #leading><slot name="navigation" /></template>
        <template #actions>
          <PgMenu v-model:open="newMenuOpen" :items="newItems" :width="280" placement="bottom-end" :label="t('information.new')" @select="onNew">
            <template #trigger="{ props: menu }">
              <PgButton v-bind="menu" class="lib-new" :disabled="!writable || busy || loading" :aria-label="t('information.new')" data-testid="information-new">
                <template #icon><Plus /></template><span class="lib-new-label">{{ t('information.new') }}</span><ChevronDown class="lib-new-caret" aria-hidden="true" />
              </PgButton>
            </template>
          </PgMenu>
          <PgButton variant="solid" :disabled="!writable || busy || loading" data-testid="information-upload" @click="fileInput?.click()"><template #icon><Upload /></template>{{ t('information.upload') }}</PgButton>
        </template>
      </StudioPageHead>
      <StudioToolbar>
        <StudioSearch v-model="query" class="lib-search" :placeholder="t('information.search')" />
        <template #end><PgIconButton :label="t('information.refresh')" :disabled="busy || loading" @click="load"><Refresh /></PgIconButton></template>
      </StudioToolbar>
    </template>
    <div v-else class="lib-pickbar">
      <StudioSearch v-model="query" class="lib-search" :placeholder="t('information.search')" />
      <PgIconButton :label="t('information.refresh')" :disabled="busy || loading || disabled" @click="load"><Refresh /></PgIconButton>
    </div>
    <input ref="fileInput" type="file" multiple hidden @change="picked" />

    <div v-if="query" class="lib-path is-search">
      <span role="status">{{ t('information.found', { n: visible.length }, visible.length) }}</span>
      <PgButton variant="text" size="sm" @click="clearSearch">{{ t('information.clearSearch') }}</PgButton>
    </div>
    <nav v-else-if="folder" class="lib-path" :aria-label="t('information.path')">
      <PgIconButton :label="t('information.up')" :size="28" :disabled="disabled" @click="goUp()"><ChevronLeft /></PgIconButton>
      <button type="button" class="lib-crumb" :disabled="disabled" @click="openFolder()">{{ t('information.root') }}</button>
      <template v-for="(entry, index) in crumbs" :key="entry.id">
        <span class="lib-crumb-sep" aria-hidden="true">/</span>
        <span v-if="index === crumbs.length - 1" class="lib-crumb is-current" aria-current="page">{{ entry.name }}</span>
        <button v-else type="button" class="lib-crumb" :disabled="disabled" @click="openFolder(entry)">{{ entry.name }}</button>
      </template>
    </nav>
    <p v-if="error" class="lib-error" role="alert">{{ error }}<PgButton variant="text" size="sm" @click="load">{{ t('information.retry') }}</PgButton></p>

    <div class="lib-body">
      <div v-if="loading && !tree" class="lib-loading" role="status" :aria-label="t('information.loading')" aria-busy="true"><StudioEntrySkeleton area="sessions" /></div>
      <template v-else-if="tree">
        <template v-if="rows.length || uploads.length">
          <div v-if="!picker" class="lib-head" aria-hidden="true"><span class="lib-head-name">{{ t('information.name') }}</span><span class="lib-time">{{ t('information.modified') }}</span><span class="lib-more" /></div>
          <ul ref="listEl" class="lib-list" :aria-label="query ? t('information.found', { n: visible.length }, visible.length) : folderName" data-testid="information-results" @keydown="onListKey">
            <li v-for="item in uploads" :key="item.key" class="lib-row is-entry is-uploading" data-testid="information-uploading">
              <span class="lib-open">
                <span class="lib-icon" aria-hidden="true"><el-icon class="is-loading"><Loading /></el-icon></span>
                <span class="lib-text"><span class="lib-name-text">{{ item.name }}</span><span class="lib-excerpt">{{ formatSize(item.size, locale) }}</span></span>
                <span class="lib-time">{{ t(item.state === 'uploading' ? 'information.uploading' : 'information.queued') }}</span>
              </span>
              <span v-if="!picker" class="lib-more" />
            </li>
            <li v-for="row in rows" :key="row.entry.id" class="lib-row" :class="{ selected: choose && selected === row.entry.id, 'menu-open': menuFor === row.entry.id, 'is-folder': row.entry.kind === 'folder', 'is-entry': row.entry.kind !== 'folder', 'is-search': !!query.trim() }" :data-id="row.entry.id" data-testid="information-item" :data-kind="row.entry.kind">
              <button type="button" class="lib-open" :data-id="row.entry.id" :style="row.tree ? { '--depth': row.depth } : undefined" :tabindex="rowTab(row.entry.id)" :disabled="disabled" :aria-expanded="row.tree && row.entry.kind === 'folder' ? row.open : undefined" :aria-current="choose && selected === row.entry.id ? 'true' : undefined" @click="selectItem(row.entry)" @focus="focusRow = row.entry.id" @contextmenu="openRowMenu($event, row.entry)">
                <span v-if="row.tree && row.entry.kind === 'folder'" class="lib-chev" aria-hidden="true"><el-icon><ChevronDown v-if="row.open" /><ChevronRight v-else /></el-icon></span>
                <span class="lib-icon" aria-hidden="true"><el-icon v-if="row.entry.kind === 'folder'"><FolderOpened v-if="row.open" /><Folder v-else /></el-icon><el-icon v-else-if="row.entry.kind === 'shortcut'"><Lightning /></el-icon><Icon v-else :icon="iconFor(row.entry)" /></span>
                <span class="lib-text">
                  <span class="lib-name-text"><template v-for="(segment, index) in shortcutSearchSegments(row.entry.name, query)" :key="index"><mark v-if="segment.match">{{ segment.text }}</mark><template v-else>{{ segment.text }}</template></template></span>
                  <span v-if="row.entry.kind !== 'folder'" class="lib-excerpt" data-testid="information-excerpt"><span v-if="query.trim()" class="lib-where">{{ row.where }} · </span>{{ row.summary }}</span>
                </span>
                <span v-if="query.trim() && row.entry.kind === 'folder'" class="lib-where">{{ row.where }}</span>
                <span v-if="row.entry.kind === 'folder'" class="lib-folder-count">{{ row.count }}</span>
                <el-icon v-if="pendingInsert === row.entry.id && detailLoading" class="lib-spin is-loading" :aria-label="t('information.referencing')"><Loading /></el-icon>
                <span v-else-if="row.entry.kind !== 'folder' || !picker" v-tip="row.fullTime" class="lib-time">{{ row.time }}</span>
                <el-icon v-if="choose && selected === row.entry.id" class="lib-check" aria-hidden="true"><Check /></el-icon>
              </button>
              <button v-if="picker && row.entry.kind !== 'folder'" type="button" class="lib-view-btn" tabindex="-1" :disabled="disabled" :aria-label="t('information.viewFor', { name: row.entry.name })" v-tip="t('information.view')" @click.stop="preview(row.entry)"><el-icon><View /></el-icon></button>
              <span v-if="!picker" class="lib-more">
                <PgMenu v-if="row.menu.length" :open="menuFor === row.entry.id" :items="row.menu" placement="bottom-end" :label="t('information.moreFor', { name: row.entry.name })" @update:open="(value: boolean) => (menuFor = value ? row.entry.id : menuFor === row.entry.id ? '' : menuFor)" @select="(key: string) => onRowMenu(key, row.entry)">
                  <template #trigger="{ props: menu }">
                    <button v-bind="menuButtonProps(menu)" type="button" class="lib-more-btn" tabindex="-1" :disabled="busy" :aria-label="t('information.moreFor', { name: row.entry.name })" v-tip="t('information.more')" @click.stop><el-icon><More /></el-icon></button>
                  </template>
                </PgMenu>
              </span>
            </li>
          </ul>
        </template>
        <div v-else class="lib-empty" :class="{ compact: picker }" data-testid="information-empty">
          <el-icon class="lib-empty-icon" aria-hidden="true"><Search v-if="query" /><Folder v-else-if="folder" /><Book v-else /></el-icon>
          <strong>{{ query ? t('information.noResults', { query: query.trim() }) : folder ? t('information.emptyFolder', { name: folderName }) : t('information.empty') }}</strong>
          <p>{{ query ? t('information.noResultsHint') : picker ? t('information.emptyPickerHint') : t(folder ? 'information.emptyFolderHint' : 'information.emptyHint') }}</p>
          <PgButton v-if="query" variant="text" @click="clearSearch">{{ t('information.clearSearch') }}</PgButton>
          <PgButton v-else-if="!folder && writable" :disabled="busy || loading" @click="fileInput?.click()"><template #icon><Upload /></template>{{ t('information.upload') }}</PgButton>
        </div>
      </template>
      <div v-if="dragOver && writable" class="lib-drop" aria-hidden="true"><span><el-icon><Upload /></el-icon>{{ t('information.dropHere', { folder: folderName }) }}</span></div>
    </div>

    <p v-if="picker && !choose && detailError" class="lib-error" role="alert">{{ detailError }}<PgButton variant="text" size="sm" @click="loadDetail">{{ t('information.retry') }}</PgButton></p>
    <footer v-if="picker && !choose" class="lib-count" data-testid="information-count">{{ countLine }}</footer>
    <footer v-if="choose" class="lib-pick" data-testid="information-selection">
      <div class="lib-pick-copy">
        <template v-if="selectedMeta"><strong>{{ selectedMeta.name }}</strong><small>{{ selectionWhere }}</small></template>
        <span v-else class="lib-pick-hint">{{ t('information.selectHint') }}</span>
        <small v-if="detailError" class="lib-error" role="alert">{{ detailError }}<PgButton variant="text" size="sm" @click="loadDetail">{{ t('information.retry') }}</PgButton></small>
      </div>
      <PgButton :disabled="disabled || !selectedMeta || selectedMeta.kind === 'folder'" @click="selectedMeta && preview(selectedMeta)"><template #icon><View /></template>{{ t('information.preview') }}</PgButton>
      <PgButton :disabled="disabled" @click="emit('cancel')">{{ t('information.cancel') }}</PgButton>
      <PgButton variant="solid" :disabled="disabled || detailLoading || !full || busy" :loading="disabled || detailLoading" data-testid="information-reference" @click="reference">{{ confirmLabel || t('information.select') }}</PgButton>
    </footer>
  </section>
  <InformationEntryDialog v-if="previewTarget" :key="`${tree?.scope_id}:${previewTarget.id}:${previewTarget.version}`" v-model="previewOpen" :entry-id="previewTarget.id" :version="previewTarget.version" :location="pathLabel(previewTarget.parent_id)" />
  <el-dialog v-model="nameDialog" :title="t(nameAction === 'folder' ? 'information.newFolder' : 'information.rename')" width="min(420px, calc(100vw - 32px))" class="information-name-dialog" append-to-body :close-on-click-modal="false" :show-close="!busy" :close-on-press-escape="!busy" :before-close="closeName" @opened="selectStem">
    <form @submit.prevent="saveName">
      <PgField :label="t('information.name')" :hint="t(nameAction === 'folder' ? 'information.placedIn' : 'information.locatedIn', { path: pathLabel(nameAction === 'folder' ? folder : actionTarget?.parent_id || '') })" :error="actionError">
        <template #default="{ id, describedby }"><el-input :id="id" ref="nameInput" v-model="nameDraft" :aria-describedby="describedby" :disabled="busy" :maxlength="nameAction === 'rename' && actionTarget?.kind === 'shortcut' ? 120 : 160" data-testid="information-name-input" /></template>
      </PgField>
    </form>
    <template #footer><PgButton :disabled="busy" @click="closeName">{{ t('information.cancel') }}</PgButton><PgButton variant="solid" :loading="busy" :disabled="!nameDraft.trim() || !editableScopesCurrent" data-testid="information-name-save" @click="saveName">{{ t(nameAction === 'folder' ? 'information.create' : 'information.save') }}</PgButton></template>
  </el-dialog>
  <el-dialog v-model="moveDialog" :title="t('information.moveTitle', { name: actionTarget?.name || '' })" width="min(480px, calc(100vw - 32px))" class="information-move-dialog" data-testid="information-move-dialog" append-to-body :close-on-click-modal="false" :show-close="!busy" :close-on-press-escape="!busy" :before-close="closeMove" @opened="focusMoveTree">
    <InformationMoveTargetTree v-if="moveDialog && actionTarget" :key="`${actionScope}:${actionTarget.id}`" v-model="moveParent" :entries="entries" :moving-id="actionTarget.id" :current-parent="currentMoveParent" :disabled="busy || loading || !writable || !editableScopesCurrent" />
    <p v-if="!editableScopesCurrent" class="lib-dialog-error" role="alert">{{ t('information.scopeChanged') }}</p>
    <p v-if="actionError" class="lib-dialog-error" role="alert">{{ actionError }}</p>
    <template #footer><div class="lib-dialog-foot"><span class="lib-dest" data-testid="information-move-destination">{{ moveDestinationText }}</span><PgButton :disabled="busy" @click="closeMove">{{ t('information.cancel') }}</PgButton><PgButton variant="solid" :loading="busy" :disabled="!moveCanSubmit" data-testid="information-move-save" @click="move">{{ t('information.move') }}</PgButton></div></template>
  </el-dialog>
  <ShortcutEditorDialog v-model="editOpen" :item="editItem" :existing="editExisting" :scope-key="tree?.scope_id || ''" :reference-choices="referenceChoices" :resolve-reference="resolveReference" :skills="skills" :save="saveShortcut" :prepare-parts="prepareParts" :upload-file="uploadAsset" :pick-information="informationPicker.choose" />
  <el-dialog :model-value="informationPickerOpen" :title="t('information.pickerTitle')" width="min(640px, calc(100vw - 28px))" class="information-picker-dialog" append-to-body destroy-on-close :close-on-click-modal="!informationPickerBusy" :close-on-press-escape="!informationPickerBusy" :show-close="!informationPickerBusy" @update:model-value="!$event && informationPicker.cancel()">
    <p class="lib-dialog-hint">{{ t('information.pickerHint') }}</p><p v-if="informationPickerError" class="lib-dialog-error" role="alert">{{ informationPickerError }}</p>
    <InformationLibrary v-if="informationPickerOpen" picker choose :confirm-label="t('information.add')" :disabled="informationPickerBusy" @select="informationPicker.select" @cancel="informationPicker.cancel()" />
  </el-dialog>
  <el-dialog v-model="importOpen" :title="t('information.importTitle')" width="min(640px, calc(100vw - 32px))" class="information-import-dialog" append-to-body :close-on-click-modal="false" :show-close="!busy" :close-on-press-escape="!busy">
    <p class="lib-dialog-hint">{{ t('information.importHint') }}</p>
    <PgField :label="t('information.sourceAgent')">
      <template #default="{ id }"><el-select :id="id" v-model="sourceAgent" filterable :disabled="busy" @change="loadSource"><el-option value="" :label="t('information.accountShortcuts')" /><el-option v-for="agent in sourceAgents" :key="agent.id" :value="agent.id" :label="agent.name" /></el-select></template>
    </PgField>
    <p v-if="sourceLoading" class="lib-dialog-hint" role="status">{{ t('information.loadingSources') }}</p>
    <p v-if="sourceError" class="lib-dialog-error" role="alert">{{ sourceError }}</p>
    <div v-else-if="!sourceLoading" class="lib-import">
      <div class="lib-import-list"><button v-for="item in sourceItems" :key="item.id" type="button" :class="{ selected: sourceID === item.id }" :aria-pressed="sourceID === item.id" @click="sourceID = item.id"><strong>{{ item.title }}</strong><small>{{ item.content }}</small></button><p v-if="!sourceItems.length">{{ t('information.noShortcuts') }}</p></div>
      <div class="lib-import-preview"><ShortcutDetails v-if="selectedSource" :title="selectedSource.title" :content="selectedSource.content" :parts="selectedSource.parts" :language="selectedSource.language" :icon="selectedSource.icon" /><p v-else>{{ t('information.chooseShortcut') }}</p></div>
    </div>
    <template #footer><p v-if="actionError" class="lib-dialog-error" role="alert">{{ actionError }}</p><PgButton :disabled="busy" @click="importOpen = false">{{ t('information.cancel') }}</PgButton><PgButton variant="solid" :loading="busy" :disabled="!sourceID || sourceLoading || !editableScopesCurrent" @click="importSelected">{{ t('information.import') }}</PgButton></template>
  </el-dialog>
  <ConfirmDialog ref="confirm" />
</template>

<style scoped>
/* ── The frame: a Studio page (36), or a panel's one column ── */
.information-library {
  --lib-entry-height: 56px;
  --lib-folder-height: 40px;
  --lib-picker-folder-height: 32px;
  --lib-icon-size: 16px;
  --lib-chevron-size: 14px;
  --lib-row-gap: 8px;
  --lib-entry-padding: 9px;
  --lib-tree-step: 20px;
  --lib-touch-target: 44px;
  --lib-more-size: 28px;
  --lib-view-size: 24px;
  --lib-search-inset: 12px;
  container: information-library / inline-size;
  position: relative;
  display: flex;
  flex-direction: column;
  min-width: 0;
  height: 100%;
  min-height: 0;
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
}
.lib-new { gap: 6px; }
.lib-new-caret { width: 14px; height: 14px; margin-left: 2px; color: var(--el-text-color-secondary); }
.lib-pickbar {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 40px;
  padding: 4px 8px 4px 12px;
}
.lib-pickbar .lib-search { flex: 1 1 auto; }

/* ── The path, or what a search found: one row, 40 high ── */
.lib-path {
  flex: none;
  display: flex;
  align-items: center;
  gap: 4px;
  min-height: 40px;
  padding: 0 24px 0 16px;
  overflow: hidden;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.picker .lib-path { min-height: 36px; padding: 0 12px 0 6px; }
.lib-path.is-search { justify-content: space-between; padding-left: 24px; color: var(--el-text-color-regular); }
.picker .lib-path.is-search { padding-left: 12px; }
.lib-crumb {
  flex: 0 1 auto;
  min-width: 0;
  max-width: 14rem;
  padding: 2px 2px;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: transparent;
  color: var(--el-text-color-secondary);
  font: inherit;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  cursor: pointer;
}
button.lib-crumb:hover { color: var(--el-text-color-primary); }
.lib-crumb.is-current { color: var(--el-text-color-primary); font-weight: 500; cursor: default; }
.lib-crumb-sep { flex: none; padding: 0 2px; color: var(--el-text-color-placeholder); }
.lib-error {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 8px;
  margin: 0;
  padding: 4px 24px 8px;
  color: var(--pg-danger-text);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  overflow-wrap: anywhere;
}
.picker .lib-error { padding-inline: 12px; }

/* ── The list: name and excerpt, modified, more ── */
.lib-body {
  position: relative;
  flex: 1 1 auto;
  min-height: 0;
  overflow: auto;
  padding: 0 8px 16px;
}
.picker .lib-body { padding: 0 8px 8px; }
.lib-head {
  position: sticky;
  top: 0;
  z-index: 1;
  display: flex;
  align-items: center;
  gap: var(--lib-row-gap);
  height: 32px;
  padding: 0 0 0 calc(var(--lib-icon-size) * 2 + var(--lib-row-gap));
  border-bottom: 1px solid var(--el-border-color-extra-light);
  background: var(--el-bg-color);
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
.lib-head-name { flex: 1 1 auto; color: var(--el-text-color-regular); font-weight: 500; }
.lib-list { margin: 4px 0 0; padding: 0; list-style: none; }
.lib-row {
  position: relative;
  display: flex;
  align-items: center;
  border-radius: var(--pg-radius-control);
}
.lib-row:hover, .lib-row.menu-open, .lib-row:has(:focus-visible) { background: var(--el-fill-color-light); }
.lib-row.selected { background: var(--el-fill-color); }
.lib-open {
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: var(--lib-row-gap);
  height: var(--lib-folder-height);
  box-sizing: border-box;
  padding: 0 0 0 16px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: inherit;
  font: inherit;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  text-align: left;
  cursor: pointer;
}
.lib-open:disabled { cursor: default; }
.lib-open:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.is-uploading .lib-open { cursor: default; color: var(--el-text-color-regular); }
.lib-icon { flex: none; display: inline-grid; place-items: center; width: var(--lib-icon-size); height: var(--lib-icon-size); color: var(--el-text-color-regular); font-size: 1rem; }
.lib-icon :deep(svg) { width: var(--lib-icon-size); height: var(--lib-icon-size); }
.is-folder .lib-icon { color: var(--el-text-color-secondary); }
.lib-text { flex: 1 1 auto; min-width: 0; display: flex; flex-direction: column; }
.lib-name-text { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.selected .lib-name-text { font-weight: 500; }
/* Copied from ShortcutsPanel.vue .item .node, .kind, .title and .preview: 56, 16, 8, 9; 13/20 500 and 12/18. */
.is-entry .lib-open { height: auto; min-height: var(--lib-entry-height); align-items: flex-start; gap: var(--lib-row-gap); padding-top: var(--lib-entry-padding); padding-bottom: var(--lib-entry-padding); }
.is-entry .lib-icon, .is-entry .lib-check, .is-entry .lib-spin { margin-top: calc((var(--pg-line-aux) - var(--lib-icon-size)) / 2); }
.is-entry .lib-name-text { font-weight: 500; }
.lib-excerpt { min-width: 0; max-height: var(--pg-line-note); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.lib-where { flex: 0 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.lib-time, .lib-folder-count { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-aux); font-variant-numeric: tabular-nums; white-space: nowrap; }
.lib-time { width: 7.5rem; }
.lib-head .lib-time { font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.lib-more { flex: none; display: flex; align-items: center; justify-content: center; width: 40px; }
.is-entry .lib-more { align-self: stretch; align-items: flex-start; padding-top: calc(var(--lib-entry-padding) + (var(--pg-line-aux) - var(--lib-more-size)) / 2); }
.lib-more-btn {
  display: inline-grid;
  place-items: center;
  width: var(--lib-more-size);
  height: var(--lib-more-size);
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-regular);
  cursor: pointer;
  opacity: 0;
}
.lib-row:hover .lib-more-btn, .lib-row.menu-open .lib-more-btn, .lib-row:has(:focus-visible) .lib-more-btn { opacity: 1; }
.lib-more-btn:hover { background: var(--el-fill-color); color: var(--el-text-color-primary); }
.lib-more-btn:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.lib-check { flex: none; width: 16px; height: 16px; margin: 0 12px 0 4px; font-size: 1rem; color: var(--el-text-color-primary); }
mark { padding: 0 1px; border-radius: 2px; background: color-mix(in srgb, var(--el-color-primary) 20%, transparent); color: inherit; }

/* The picker's tree: 32px folders, the same 56px entries, 20 per level. */
.picker .lib-open { gap: 6px; padding-right: var(--lib-row-gap); padding-left: calc(var(--lib-row-gap) + var(--depth, 0) * var(--lib-tree-step)); }
.picker .is-folder .lib-open { height: var(--lib-picker-folder-height); }
.picker .is-entry .lib-open { gap: var(--lib-row-gap); padding-left: calc(var(--lib-row-gap) + var(--depth, 0) * var(--lib-tree-step) + var(--lib-tree-step)); }
.picker .is-search .lib-open { padding-left: var(--lib-search-inset); }
.lib-chev { flex: none; display: inline-grid; place-items: center; width: var(--lib-chevron-size); height: var(--lib-chevron-size); color: var(--el-text-color-secondary); font-size: 0.875rem; }
.picker .lib-time { width: auto; min-width: 3rem; text-align: right; font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.picker .lib-check { margin: 0 0 0 4px; }
.picker .is-entry .lib-check { margin-top: calc((var(--pg-line-aux) - var(--lib-icon-size)) / 2); }
.lib-spin { flex: none; width: 16px; height: 16px; font-size: 1rem; color: var(--el-text-color-secondary); }
.lib-view-btn {
  position: absolute;
  top: calc(var(--lib-entry-padding) + (var(--pg-line-aux) - var(--lib-view-size)) / 2);
  right: 8px;
  display: inline-grid;
  place-items: center;
  width: var(--lib-view-size);
  height: var(--lib-view-size);
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color);
  color: var(--el-text-color-regular);
  cursor: pointer;
  opacity: 0;
}
.selected .lib-view-btn { right: calc(var(--lib-icon-size) + var(--lib-row-gap) * 2); }
.lib-row:hover .lib-view-btn, .lib-row:has(:focus-visible) .lib-view-btn { opacity: 1; }
.lib-row:has(.lib-view-btn):hover .lib-time, .lib-row:has(.lib-view-btn):has(:focus-visible) .lib-time { visibility: hidden; }
.lib-view-btn:hover { color: var(--el-text-color-primary); }
.lib-view-btn:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.lib-count {
  flex: none;
  display: flex;
  align-items: center;
  min-height: 36px;
  padding: 0 12px;
  border-top: 1px solid var(--el-border-color-extra-light);
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

/* ── Empty, loading, a drop on its way ── */
.lib-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  min-height: 15rem;
  padding: 40px 24px;
  text-align: center;
}
.lib-empty-icon { width: 32px; height: 32px; font-size: 2rem; color: var(--el-text-color-secondary); }
.lib-empty strong { margin-top: 12px; font-size: var(--pg-font-body); line-height: 1.5rem; font-weight: 600; }
.lib-empty p { max-width: 22.5rem; margin: 4px 0 0; color: var(--el-text-color-regular); font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); }
.lib-empty .pg-btn { margin-top: 16px; }
/* In a panel (47): a 32 square on a light fill, 13/20 and 12/18. */
.lib-empty.compact { min-height: 12rem; padding: 32px 24px; }
.lib-empty.compact .lib-empty-icon { width: 32px; height: 32px; padding: 7px; box-sizing: border-box; border-radius: var(--pg-radius-control); background: var(--el-fill-color-light); font-size: 1.125rem; color: var(--el-text-color-regular); }
.lib-empty.compact strong { margin-top: 10px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.lib-empty.compact p { margin-top: 2px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.lib-empty.compact .pg-btn { margin-top: 12px; }
.lib-loading { padding-top: 8px; }
.lib-drop {
  position: absolute;
  inset: 0;
  z-index: 3;
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: var(--pg-radius-card);
  box-shadow: inset 0 0 0 2px var(--el-color-primary);
  background: color-mix(in srgb, var(--el-bg-color) 72%, transparent);
  pointer-events: none;
}
.lib-drop > span {
  display: flex;
  align-items: center;
  gap: 8px;
  height: 44px;
  padding: 0 16px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color-overlay);
  box-shadow: var(--el-box-shadow-light);
  font-weight: 500;
}

/* ── The picker's bar: what is chosen, then Preview and Reference ── */
.lib-pick {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 64px;
  padding: 10px 12px;
  border-top: 1px solid var(--el-border-color-extra-light);
  background: var(--el-bg-color);
}
.lib-pick-copy { flex: 1 1 auto; min-width: 0; display: flex; flex-direction: column; }
.lib-pick-copy strong { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 500; }
.lib-pick-copy small, .lib-pick-hint { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.lib-pick-hint { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.lib-pick-copy .lib-error { padding: 0; font-size: var(--pg-font-note); line-height: var(--pg-line-note); }

/* ── The dialogs' own pieces ── */
.lib-dialog-hint { margin: 0 0 16px; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.lib-dialog-error { margin: 12px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); overflow-wrap: anywhere; }
.lib-dialog-foot { display: flex; align-items: center; gap: 8px; width: 100%; }
.lib-dest { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; text-align: left; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.lib-import { display: grid; grid-template-columns: 15rem minmax(0, 1fr); gap: 16px; min-height: 280px; max-height: 50dvh; margin-top: 16px; }
.lib-import-list { overflow: auto; padding-right: 12px; border-right: 1px solid var(--el-border-color-extra-light); }
.lib-import-list button { display: flex; flex-direction: column; justify-content: center; gap: 2px; width: 100%; min-height: 56px; padding: 8px 10px; border: 0; border-radius: var(--pg-radius-control); background: transparent; color: var(--el-text-color-primary); font: inherit; text-align: left; cursor: pointer; }
.lib-import-list button:hover { background: var(--el-fill-color-light); }
.lib-import-list button.selected { background: var(--el-fill-color); }
.lib-import-list strong { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 500; }
.lib-import-list small { display: -webkit-box; overflow: hidden; -webkit-line-clamp: 1; -webkit-box-orient: vertical; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); word-break: break-all; }
.lib-import-list p, .lib-import-preview > p { color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.lib-import-preview { overflow: auto; min-width: 0; }

/* ── Narrow (13): retain both lines; every touch target is at least 44 ── */
@container information-library (max-width: 520px) {
  .lib-search { flex: 1 1 auto; }
  .lib-open { padding-left: var(--lib-search-inset); }
  .is-folder .lib-open, .picker .is-folder .lib-open { height: var(--lib-touch-target); }
  .lib-view-btn { top: 0; right: 0; opacity: 1; width: var(--lib-touch-target); height: var(--lib-touch-target); }
  .picker .selected .lib-view-btn { right: calc(var(--lib-icon-size) + var(--lib-row-gap) * 2); }
  .lib-row:has(.lib-view-btn) .lib-time { visibility: hidden; }
  .lib-time { width: auto; min-width: 4.5rem; text-align: right; }
  .lib-head { display: none; }
  .lib-more { width: var(--lib-touch-target); }
  .is-entry .lib-more { padding-top: 0; }
  .lib-more-btn { opacity: 1; width: var(--lib-touch-target); height: var(--lib-touch-target); }
  .lib-body { padding-inline: 8px; }
  .lib-path { padding-left: 8px; }
  .lib-path.is-search, .lib-error { padding-inline: 16px; }
}
@media (max-width: 520px) {
  .lib-new :deep(.pg-btn__icon) { margin: 0; }
  .lib-new-label, .lib-new-caret { display: none; }
  .lib-new { padding-inline: 8px; }
  .lib-import { grid-template-columns: 1fr; }
  .lib-import-list { max-height: 10rem; padding: 0 0 8px; border-right: 0; border-bottom: 1px solid var(--el-border-color-extra-light); }
}
/* ── In the shortcuts panel (board 47): the same rows, search row and buttons as
   the 快捷方式 tab beside it — full width, a borderless search line, buttons
   that only fill when pointed at, 44 to press at a phone's width (13) ── */
.in-panel .lib-pickbar { box-sizing: border-box; min-height: 40px; padding: 0 8px 0 12px; border-bottom: 1px solid var(--el-border-color-extra-light); }
.in-panel .lib-pickbar:focus-within { box-shadow: inset 0 -2px 0 var(--pg-accent-line); }
.in-panel .lib-pickbar :deep(.studio-search) { flex: 1 1 auto; height: 40px; padding: 0; border: 0; border-radius: 0; background: transparent; box-shadow: none; }
.in-panel .lib-pickbar :deep(.studio-search input) { font-size: var(--pg-font-aux); }
.in-panel .lib-body { padding-inline: 0; }
.in-panel .lib-row, .in-panel .lib-open { border-radius: 0; }
.in-panel .lib-view-btn { background: transparent; }
.in-panel .lib-view-btn:hover { background: var(--el-fill-color); }
@container information-library (max-width: 520px) {
  .in-panel .lib-body { padding-inline: 0; }
  .in-panel .lib-view-btn { right: 0; width: var(--lib-touch-target); height: var(--lib-touch-target); }
}
/* Forced colours (47): the row pointed at or holding focus has a line, as the 快捷方式 tab's rows do. */
@media (forced-colors: active) {
  .in-panel .lib-row:hover .lib-open, .in-panel .lib-row:has(:focus-visible) .lib-open { outline: 1px solid CanvasText; outline-offset: -1px; }
}
</style>
<style>
.information-move-dialog { max-height: 90dvh; display: flex; flex-direction: column; }
.information-move-dialog .el-dialog__header, .information-move-dialog .el-dialog__footer { flex: none; }
.information-move-dialog .el-dialog__body { min-height: 0; overflow: auto; }
/* "从信息库添加" (ui-details 47): the picker's bar is the dialog's footer, the dialog draws none of its own. */
.information-picker-dialog .information-library.picker { height: min(56dvh, 560px); min-height: 320px; }
.information-picker-dialog .information-library.picker .lib-pickbar { padding: 0 0 8px; }
.information-picker-dialog .information-library.picker .lib-body { padding: 0; }
.information-picker-dialog .information-library.picker .lib-path { padding-left: 0; }
.information-picker-dialog .information-library.picker .lib-pick { padding: 12px 0 0; }
</style>
