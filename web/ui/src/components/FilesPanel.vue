<script setup lang="ts">
import { webServicesPanelKey } from "./web-services/panelKey";
import { vTip } from "@/components/base/tip";
import { computed, defineAsyncComponent, inject, nextTick, onBeforeUnmount, onMounted, reactive, ref, shallowRef, watch } from "vue";
import type { WorkspaceCopy } from "@/api/webUnits";
import { codeReviewKey, reviewPanelRequest } from "@/agent/codeReview";
import { useI18n } from "vue-i18n";
import { ChevronLeft, Close, Document, DocumentChecked, Folder, More, Search, Upload } from "@/components/icons/lineIcons";
import { PgButton, PgEmpty, PgIconButton, PgMenu, toast, type PgMenuEntry } from "@/components/base";
import PanelPills from "./PanelPills.vue";
import LinkButton from "./LinkButton.vue";
import FileTree from "./FileTree.vue";
import FilePreview from "./FilePreview.vue";
import CodeReviewPanel from "./review/CodeReviewPanel.vue";
import { useWorkspaceGit } from "./useWorkspaceGit";
import { isDelegatedEmbed } from "@/api/delegated";
import QuickOpen from "./QuickOpen.vue";
import WorkspaceFileMenu, { type FileMenuAction } from "./WorkspaceFileMenu.vue";
import { uploadToWorkspace } from "@/api/workspaceUpload";
import { fileDownloadURL } from "@/api/client";
import { dropFolder, fileMarks } from "@/agent/fileRows";
import { beginWorkspaceFileMutation, observeWorkspaceFileMutation, publishWorkspaceFileMutation, workspacePathContains, type WorkspaceFileTarget } from "./workspaceFileActions";
import { clearTreeCache, indexEpoch, invalidateIndex, invalidateTree, revealTreeFolder, treeEpoch, treeExpanded, treeReveal } from "./fileTreeStore";
import { collectRounds } from "@/agent/roundChanges";
import { api } from "@/api/client";
import type { TimelineItem } from "@/agent/timeline";
import type { OfficeReferenceSnapshot } from "@/api/types";
import type { OfficeViewContext } from "@/agent/officeImmersion";
import { isEditableOfficeFile } from "@/agent/officeFiles";
import { roomReadOnly } from "@/agent/roomAccess";
import { shortcutText } from "@/agent/keyboardShortcuts";

// The workspace file tree and opt-in project Git view. A conversation's
// review command opens its findings on demand.
// The preview takes the whole panel rather than splitting it, so a narrow
// panel still gives file content full width.
const props = defineProps<{
  items: TimelineItem[];
  workspace?: string;
  /** What the workspace folder is called in a preview's path (first-use list #20). */
  rootName?: string;
  sessionId?: string | null;
  active?: boolean;
  officeSessions?: Record<string, string>;
  immersive?: boolean;
  revision?: number;
  /** The page can put a workspace file into the message being written. */
  referenceable?: boolean;
}>();
const emit = defineEmits<{ close: []; referenceFile: [path: string]; navigateFile: [path: string]; openOffice: [path: string]; focusOffice: [path: string]; officeClosed: [id: string]; officeEditing: [context: OfficeViewContext | null]; officeOpened: [context: OfficeViewContext]; officeReference: [snapshot: OfficeReferenceSnapshot]; exitImmersive: []; openCurrentBrowser: [request: { url: string; id: string; sessionId: string; path: string }]; openBrowser: [request: { url: string; id: string; sessionId: string }] }>();

const { t } = useI18n();
const WorkspaceServiceBar = defineAsyncComponent(() => import("./web-services/WorkspaceServiceBar.vue"));
const WorkspaceGitPanel = defineAsyncComponent(() => import("./WorkspaceGitPanel.vue"));
const searchKeys = shortcutText({ mod: true, label: "P" });

type View = "tree" | "file" | "review" | "git";
const view = ref<View>("tree");
const searching = ref(false);
// backTo remembers which tab the preview was opened from.
const backTo = ref<"tree" | "review">("tree");
const selected = ref("");
const servicePanel = inject(webServicesPanelKey, null);
const openedRoot = ref(""), folder = ref(""), savedRevision = ref(0);
/** The working copy the panel is in, as the service bar found it: what an open file of it is compared with. */
const workspaceCopy = shallowRef<WorkspaceCopy | null>(null);
/** The open file in the version its copy was made from (ui-details 57): the editor marks what changed against it. */
const copyBase = computed(() => {
  const c = workspaceCopy.value, file = selected.value;
  if (!c?.panel_path || !c.based_on || !file.startsWith(c.panel_path + "/")) return null;
  return { serviceId: c.service_id, version: c.based_on, path: file.slice(c.panel_path.length + 1) };
});
const treeRoot = computed(() => openedRoot.value || props.workspace || "");
const copyPathOnScreen = computed(() => view.value === "file" ? selected.value : folder.value || treeRoot.value);
function leaveServiceFolder() { openedRoot.value = ""; folder.value = ""; selected.value = ""; }
watch(() => [props.workspace, props.sessionId], leaveServiceFolder);
const officeView = ref<OfficeViewContext | null>(null);
function officeEditing(context: OfficeViewContext | null) {
  officeView.value = context;
  emit("officeEditing", context);
}
const preview = ref<{ prepareClose(): Promise<boolean>; refreshPreview(): Promise<boolean>; hasPendingEdits(): boolean; activeOfficePath(): string | null } | null>(null);

// Switching sessions can switch the workspace the panel is scoped to; a
// preview left over from the previous one would show a file this tree does
// not even list.
watch(
  () => props.workspace,
  async () => {
    if (view.value === "file" && preview.value && !await preview.value.prepareClose()) return;
    if (view.value === "file") view.value = "tree";
    selected.value = "";
  },
);
// A folder someone asked to see (a work log's read of a directory, or a preview
// that turned out to be a folder): the tree, already opened down to it by
// revealTreeFolder, with the folder's row scrolled into view. Rows below the root
// load a level at a time, so the row is looked for until it is there or a few
// seconds have passed. A draft being edited is not thrown away for it, as
// switching sessions does not. A request older than a moment is not acted on when
// the panel mounts, so a panel opened later does not jump to an old folder.
let revealTimer: ReturnType<typeof setTimeout> | undefined;
watch(treeReveal, async (request) => {
  if (!request || Date.now() - request.at > 3000) return;
  if (view.value === "file" && preview.value && !await preview.value.prepareClose()) return;
  if (openedRoot.value) leaveServiceFolder();
  searching.value = false;
  view.value = "tree";
  folder.value = request.path;
  clearTimeout(revealTimer);
  const selector = `[data-path="${typeof CSS !== "undefined" && CSS.escape ? CSS.escape(request.path) : request.path.replace(/["\\]/g, "\\$&")}"]`;
  let tries = 0;
  const look = () => {
    const row = document.getElementById("files-panel-tree")?.querySelector<HTMLElement>(selector);
    if (row) row.scrollIntoView({ block: "center" });
    else if (++tries < 40) revealTimer = setTimeout(look, 100);
  };
  await nextTick();
  look();
}, { immediate: true });
onBeforeUnmount(() => clearTimeout(revealTimer));
function revealFolder(path: string) {
  revealTreeFolder(treeRoot.value, path);
}
// epoch forces a tree/preview remount after a refresh: every still-expanded
// directory refetches, which is exactly what the refresh button promises.
const epoch = ref(0);

const menuTarget = ref<WorkspaceFileTarget | null>(null);
const menuX = ref(0), menuY = ref(0);
const action = ref<"rename" | "delete" | null>(null);
const actionTarget = ref<WorkspaceFileTarget | null>(null);
const actionName = ref("");
const renameInput = ref<{ input?: HTMLInputElement } | null>(null);
const actionError = ref("");
const actionBusy = ref(false);
let actionScope = "";
const currentScope = () => JSON.stringify([props.workspace || "",props.sessionId || ""]);
// The row's menu: the right-click and the row's "更多" open the same one. A
// room's reader gets the entries that change nothing.
let menuReturn: HTMLElement | null = null;
function showMenu(target: WorkspaceFileTarget, x: number, y: number) {
  if (actionBusy.value) return;
  menuReturn = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  menuTarget.value = target; menuX.value = x; menuY.value = y;
}
function closeMenu() {
  menuTarget.value = null;
  // Back to the row (or its "更多") the menu was opened from.
  const back = menuReturn; menuReturn = null;
  if (back?.isConnected) back.focus({ preventScroll: true });
}
function onMenu(kind: FileMenuAction, target: WorkspaceFileTarget) {
  menuTarget.value = null;
  if (kind === "git") { closeMenu(); void git.lookup(relativeToWorkspace(target.path), "enable"); return; }
  if (kind === "rename" || kind === "delete") { menuReturn = null; showAction(kind, target); return; }
  if (kind === "open") void openFile(target.path);
  else if (kind === "reference") emit("referenceFile", target.path);
  else if (kind === "download") download(target.path);
  else if (kind === "copyPath") void copyPath(target.path);
  else if (kind === "uploadHere") pickUpload(target.path);
  if (kind !== "open") closeMenu();
}
function download(path: string) {
  const link = document.createElement("a");
  link.href = fileDownloadURL(path); link.download = path.split("/").pop() || "";
  document.body.appendChild(link); link.click(); link.remove();
}
/** The path from the workspace's own folder, the way the Agent's tools take it. */
function relativeToWorkspace(path: string) {
  const ws = (props.workspace ?? "").replace(/\/+$/, "");
  return ws && path.startsWith(ws + "/") ? path.slice(ws.length + 1) : path;
}
async function copyPath(path: string) {
  try { await navigator.clipboard.writeText(relativeToWorkspace(path)); toast(t("files.pathCopied")); }
  catch { toast(t("files.copyFailed"), { tone: "error" }); }
}
function showAction(kind: "rename" | "delete", target: WorkspaceFileTarget) {
  menuTarget.value = null; actionTarget.value = { ...target }; actionName.value = target.name;
  actionError.value = ""; actionScope = currentScope(); action.value = kind;
}
function cancelAction() { if (!actionBusy.value) { action.value = null; actionTarget.value = null; actionError.value = ""; } }
function actionVisibility(value: boolean) { if (!value) cancelAction(); }
function focusAction() {
  if (action.value !== "rename") return;
  const input = renameInput.value?.input; if (!input) return;
  input.focus(); const dot = actionName.value.lastIndexOf(".");
  input.setSelectionRange(0, !actionTarget.value?.dir && dot > 0 ? dot : actionName.value.length);
}
const actionValid = computed(() => action.value === "delete" || (!!actionName.value.trim() && actionName.value !== actionTarget.value?.name && !/[\/\\\u0000\r\n]/.test(actionName.value) && actionName.value !== "." && actionName.value !== ".."));
async function submitAction() {
  const target = actionTarget.value, kind = action.value;
  if (actionBusy.value || !target || !kind || !actionValid.value) return;
  if (actionScope !== currentScope()) { cancelAction(); return; }
  const release = beginWorkspaceFileMutation(target.path);
  if (!release) { actionError.value = t("filesPanel.editingBlocked"); return; }
  actionBusy.value = true; actionError.value = "";
  try {
    const result = kind === "rename" ? await api.renameFile(target.path,actionName.value,target.mtime_ms,target.size) : await api.deleteFile(target.path,target.dir,target.mtime_ms,target.size);
    publishWorkspaceFileMutation(result);
    action.value = null; actionTarget.value = null;
  } catch (error) {
    // A lost response or a partially removed directory is not a promise that
    // nothing changed. Refresh listings without automatically replaying it.
    invalidateTree(); invalidateIndex();
    actionError.value = error instanceof Error ? error.message : String(error);
  }
  finally { release(); actionBusy.value = false; }
}
watch(() => [props.workspace,props.sessionId], () => { menuTarget.value = null; if (!actionBusy.value) cancelAction(); });
const removeMutationObserver = observeWorkspaceFileMutation(change => {
  if (selected.value && workspacePathContains(change.path,selected.value)) { selected.value = ""; view.value = "tree"; }
  indexPaths.value = null;
});
onBeforeUnmount(removeMutationObserver);

const codeReview = inject(codeReviewKey, null);
const hasReviewableChanges = computed(() => collectRounds(props.items).some(round => !round.undone && round.files.length > 0));
const reviewAvailable = computed(() => !!props.sessionId && codeReview?.sessionId.value === props.sessionId && codeReview.available.value);
const marks = computed(() => fileMarks(props.items, props.workspace ?? ""));
const gitSession = () => isDelegatedEmbed ? null : props.sessionId;
const git = useWorkspaceGit(gitSession, () => props.workspace, () => { void switchView("git"); }, () => { if (view.value === "git") view.value = "tree"; });
const gitPrompt = computed(() => {
  const choice = git.choice.value;
  if (!choice?.state) return "";
  const directory = (dir: string) => [props.rootName || props.workspace, dir === "." ? "" : dir].filter(Boolean).join("/") || t("projectGit.rootFolder");
  if (choice.mode === "disable") return t("projectGit.disableHint", { dir: directory(choice.dir) });
  if (choice.state.parent) return t("projectGit.parentHint", { dir: directory(choice.state.parent) });
  if (choice.state.unavailable === "reserved") return t("projectGit.reservedHint");
  if (choice.state.unavailable === "parent_outside") return t("projectGit.outsideHint");
  if (choice.state.unavailable === "unsupported") return t("projectGit.unsupportedHint");
  if (!choice.state.canWrite) return t("projectGit.readOnlyHint");
  return t(choice.state.existing ? "projectGit.adoptHint" : "projectGit.initHint", { dir: directory(choice.dir) });
});
const gitAction = computed(() => {
  if (git.problem.value) return "projectGit.retry";
  const choice = git.choice.value;
  if (!choice?.state) return;
  if (choice.mode === "disable") return choice.state.canWrite ? "projectGit.disable" : undefined;
  if (choice.state.parent) return "projectGit.chooseParent";
  if (choice.state.canWrite && !choice.state.unavailable) return "projectGit.enable";
});
const pills = computed(() => [
  { value: "tree" as const, label: t("files.tabFiles") },
  ...(git.state.value?.enabled ? [{ value: "git" as const, label: t("projectGit.tab") }] : []),
]);
const pill = computed<"tree" | "git">({ get: () => view.value === "git" ? "git" : "tree", set: (value) => { void switchView(value); } });

// --- hidden files, the root's counts, the more menu ------------------------
const HIDDEN_KEY = "pogo:files-show-hidden";
const showHidden = ref((() => { try { return localStorage.getItem(HIDDEN_KEY) === "1"; } catch { return false; } })());
watch(showHidden, (value) => { try { localStorage.setItem(HIDDEN_KEY, value ? "1" : "0"); } catch { /* this visit only */ } });
const rootCounts = ref({ shown: 0, hidden: 0, hiddenFolders: 0 });
const rootListed = ref(false);
function onListed(counts: { shown: number; hidden: number; hiddenFolders: number }) { rootCounts.value = counts; rootListed.value = true; }
const moreItems = computed<PgMenuEntry[]>(() => [
  ...(roomReadOnly.value ? [] : [{ key: "folder", label: t("files.newFolder"), icon: Folder }]),
  ...(reviewAvailable.value && (codeReview?.review.value || hasReviewableChanges.value) ? [{ key: "review", label: t("codeReview.region"), icon: DocumentChecked }] : []),
  { key: "hidden", label: t("files.showHidden"), checked: showHidden.value },
  ...(gitSession() && !roomReadOnly.value ? [
    ...(git.dir.value !== "." || !git.state.value?.enabled ? [{ key: "git-enable", label: t("projectGit.enable") }] : []),
    ...(git.state.value?.enabled ? [{ key: "git-disable", label: t("projectGit.disable") }] : []),
  ] : []),
  { separator: true as const },
  { key: "refresh", label: t("files.refresh") },
]);
function onMore(key: string) {
  if (key === "folder") openNewFolder();
  else if (key === "review" && reviewAvailable.value) {
    void switchView("review");
    if (!codeReview?.review.value) void codeReview?.start();
  }
  else if (key === "git-enable") void git.lookup(".", "enable");
  else if (key === "git-disable") void git.lookup(git.dir.value, "disable");
  else if (key === "hidden") showHidden.value = !showHidden.value;
  else if (key === "refresh") void refresh();
}

// --- new folder ---------------------------------------------------------------
const folderOpen = ref(false), folderName = ref(""), folderError = ref(""), folderBusy = ref(false);
const folderInput = ref<{ input?: HTMLInputElement } | null>(null);
function openNewFolder() { folderName.value = ""; folderError.value = ""; folderOpen.value = true; }
async function createFolder() {
  const name = folderName.value.trim();
  if (!name || folderBusy.value) return;
  if (/[\/\\\u0000]/.test(name) || name === "." || name === "..") { folderError.value = t("files.badName"); return; }
  folderBusy.value = true; folderError.value = "";
  const ws = treeRoot.value.replace(/\/+$/, "");
  try {
    await api.mkdir(ws ? `${ws}/${name}` : name);
    folderOpen.value = false; invalidateTree();
  } catch (error) {
    folderError.value = (error as { status?: number }).status === 409 ? t("files.nameTaken") : error instanceof Error ? error.message : String(error);
  } finally { folderBusy.value = false; }
}

// --- uploads ------------------------------------------------------------------
interface UploadRow { id: number; file: File; folder: string; loaded: number; total: number; error: string; controller: AbortController | null }
const uploads = reactive<UploadRow[]>([]);
let uploadSeq = 0;
const fileInput = ref<HTMLInputElement | null>(null);
/** The folder the next picked files go to; the panel's root unless a folder's menu said otherwise. */
let uploadFolder: string | null = null;
const rootFolder = () => treeRoot.value.replace(/\/+$/, "");
function pickUpload(folder = rootFolder()) { uploadFolder = folder; fileInput.value?.click(); }
function onPicked(event: Event) {
  const input = event.target as HTMLInputElement; const files = Array.from(input.files ?? []); input.value = "";
  startUploads(files, uploadFolder ?? rootFolder()); uploadFolder = null;
}
function startUploads(files: File[], folder: string) {
  if (roomReadOnly.value) return;
  for (const file of files) { const row = reactive<UploadRow>({ id: ++uploadSeq, file, folder, loaded: 0, total: file.size, error: "", controller: null }); uploads.push(row); void runUpload(row); }
}
async function runUpload(row: UploadRow) {
  row.error = ""; row.loaded = 0; row.controller = new AbortController();
  try {
    await uploadToWorkspace(row.folder, row.file, { signal: row.controller.signal, onProgress: (loaded, total) => { row.loaded = loaded; row.total = total; } });
    removeUpload(row.id);
    if (row.folder) treeExpanded.add(row.folder);
    invalidateTree(); invalidateIndex();
  } catch (error) {
    if ((error as Error)?.name === "AbortError") { removeUpload(row.id); return; }
    row.error = error instanceof Error ? error.message : String(error);
  } finally { row.controller = null; }
}
function removeUpload(id: number) { const at = uploads.findIndex((row) => row.id === id); if (at >= 0) uploads.splice(at, 1); }
function cancelUpload(row: UploadRow) { if (row.controller) row.controller.abort(); else removeUpload(row.id); }
const percent = (row: UploadRow) => (row.total ? Math.min(100, Math.round((row.loaded / row.total) * 100)) : 0);

// --- dragging files in ----------------------------------------------------------
const dropTarget = ref<string | null>(null);
let dragDepth = 0;
const dragging = ref(false);
function dragKind(event: DragEvent) { return !!event.dataTransfer && [...event.dataTransfer.types].includes("Files") && !roomReadOnly.value; }
function dragTargetOf(event: DragEvent): string {
  const row = (event.target as HTMLElement | null)?.closest<HTMLElement>(".row[data-path]");
  if (!row) return rootFolder();
  return dropFolder({ path: row.dataset.path ?? "", dir: row.dataset.dir === "1" });
}
function onDragEnter(event: DragEvent) { if (!dragKind(event)) return; event.preventDefault(); dragDepth++; dragging.value = true; }
function onDragOver(event: DragEvent) {
  if (!dragKind(event)) return;
  event.preventDefault();
  if (event.dataTransfer) event.dataTransfer.dropEffect = "copy";
  dropTarget.value = dragTargetOf(event);
}
function onDragLeave() { dragDepth = Math.max(0, dragDepth - 1); if (!dragDepth) { dragging.value = false; dropTarget.value = null; } }
function onDrop(event: DragEvent) {
  if (!dragKind(event)) return;
  event.preventDefault();
  const folder = dragTargetOf(event);
  dragDepth = 0; dragging.value = false; dropTarget.value = null;
  startUploads(Array.from(event.dataTransfer?.files ?? []), folder);
}
const droppingAtRoot = computed(() => dragging.value && dropTarget.value === rootFolder());

async function openFile(path: string) {
  emit("navigateFile", path);
  // Office owns one persistent hub sheet, shared with attachments and agent
  // opens. Navigating the file tree never tears down an unsaved editor.
  if (isEditableOfficeFile(path)) { emit("openOffice", path); return; }
  if (view.value === "file" && path !== selected.value && preview.value && !await preview.value.prepareClose()) return;
  if (view.value !== "file") backTo.value = view.value === "review" ? "review" : "tree";
  selected.value = path;
  folder.value = path.split("/").slice(0, -1).join("/");
  view.value = "file";
}

// The list and the preview take turns in the panel: a row pressed to open a
// file, or the preview's way back, leaves together with its view, and focus
// would be left on the page. It goes into what came instead: the preview's
// first control (its way back), or, back in the list, the row of the file
// that was open (walkthrough #35). Never when focus is somewhere already.
// Focus that lands elsewhere in the panel while the view is still being drawn
// is the page's own focus-return net (a11y/regions.ts), not the person: the
// wait is short enough that no one has moved yet.
// Only in a page: a test renders the panel with no document, and a step left
// waiting when the panel goes is dropped with it.
const panelRoot = ref<HTMLElement | null>(null);
let focusTimer: ReturnType<typeof setTimeout> | undefined;
let panelGone = false;
onBeforeUnmount(() => { panelGone = true; clearTimeout(focusTimer); });
function focusSoon(find: () => HTMLElement | null | undefined, ms = 2000) {
  if (typeof document === "undefined") return;
  clearTimeout(focusTimer);
  const end = Date.now() + ms;
  const tick = () => {
    if (panelGone || typeof document === "undefined") return;
    const active = document.activeElement;
    if (active && active !== document.body && active.isConnected && !panelRoot.value?.contains(active)) return;
    const el = find();
    if (el) { if (el !== active) el.focus(); return; }
    if (Date.now() < end) focusTimer = setTimeout(tick, 100);
  };
  void nextTick(tick);
}
watch(view, (now, before) => {
  if (typeof document === "undefined" || typeof CSS === "undefined") return;
  const root = () => panelRoot.value;
  if (now === "file") focusSoon(() => root()?.querySelector<HTMLElement>(".back"));
  else if (before === "file") {
    const row = `[data-testid="${CSS.escape(`file-row-${selected.value}`)}"]`;
    focusSoon(() => root()?.querySelector<HTMLElement>(row) ?? root()?.querySelector<HTMLElement>('[role="tab"][aria-selected="true"], #files-tab-tree[tabindex="-1"]'));
  }
});
// Esc in the preview goes back to the list, as its back button does, unless
// a field, an editor or a layer in it has a use for Esc.
async function previewEsc(e: KeyboardEvent) {
  if (e.defaultPrevented || e.isComposing) return;
  if ((e.target as HTMLElement | null)?.closest("input, textarea, select, [contenteditable=true], .cm-editor, [role=menu], [role=dialog], [role=listbox]")) return;
  e.preventDefault();
  if (preview.value && !await preview.value.prepareClose()) return;
  view.value = backTo.value;
}

async function refresh() {
  clearTreeCache();
  git.reload();
  resetSearchIndex();
  if (view.value === "file" && preview.value && !await preview.value.refreshPreview()) return;
  epoch.value++;
}
async function switchView(target: Exclude<View, "file">) {
  if (target === "git" && !git.state.value?.enabled) return;
  if (view.value === "file" && preview.value && !await preview.value.prepareClose()) return;
  searching.value = false;
  view.value = target;
}
// Only the panel for the session that invoked the command consumes the request.
watch([reviewPanelRequest, () => props.sessionId], ([requested, current]) => {
  if (!requested || requested !== current || !reviewAvailable.value) return;
  reviewPanelRequest.value = null;
  searching.value = false;
  void switchView("review");
}, { immediate: true });
watch(reviewAvailable, available => {
  if (!available && view.value === "review") view.value = "tree";
});
watch(() => props.sessionId, () => {
  if (view.value === "review") view.value = "tree";
  backTo.value = "tree";
});

// The service sheet may open before the lazy Files panel has mounted.
watch(() => servicePanel?.workspaceRequest.value, async request => {
  if (!servicePanel || !request || request.sid !== props.sessionId) return;
  servicePanel.workspaceRequest.value = null;
  if (preview.value?.hasPendingEdits()) { toast(t("webServicePanel.workspace.unsavedFile")); return; }
  if (preview.value && !await preview.value.prepareClose()) return;
  if (request.sid !== props.sessionId) return;
  const workspace = props.workspace?.replace(/\/+$/, "");
  openedRoot.value = workspace && workspace !== "." ? workspace + "/" + request.copy.project_root : request.copy.panel_path;
  folder.value = openedRoot.value;
  selected.value = ""; searching.value = false; view.value = "tree";
  invalidateTree(); invalidateIndex();
}, { immediate: true });
// --- quick open (⌘P / Ctrl+P) ----------------------------------------------
const indexPaths = ref<string[] | null>(null);
let indexRequest: ReturnType<typeof api.fileIndex> | null = null;

function resetSearchIndex() {
  indexPaths.value = null;
  indexRequest = null;
  if (searching.value) void loadSearchIndex();
}
watch(indexEpoch, resetSearchIndex);
watch([() => props.sessionId, () => props.workspace], () => {
  searching.value = false;
  resetSearchIndex();
});

// Quick-open follows the same scoping as the tree: with a session workspace
// set, only paths under it are offered.
const workspacePrefix = computed(() => treeRoot.value.replace(/\/+$/, ""));
const scopedIndex = computed(() => {
  const all = indexPaths.value ?? [];
  const ws = workspacePrefix.value;
  return ws ? all.filter((p) => p.startsWith(ws + "/")) : all;
});

async function loadSearchIndex() {
  if (indexPaths.value !== null || indexRequest) return;
  const request = api.fileIndex();
  indexRequest = request;
  try {
    const { paths } = await request;
    if (indexRequest === request) indexPaths.value = paths;
  } catch {
    if (indexRequest === request) indexPaths.value = [];
  } finally {
    if (indexRequest === request) indexRequest = null;
  }
}

function closeSearch() {
  searching.value = false;
  focusSoon(() => panelRoot.value?.querySelector<HTMLElement>('[data-testid="files-search-toggle"]')
    ?? panelRoot.value?.querySelector<HTMLElement>('[role="tab"][aria-selected="true"]')
    ?? panelRoot.value?.querySelector<HTMLElement>(".head button"));
}
function toggleSearch() {
  if (searching.value) { closeSearch(); return; }
  searching.value = true;
  void loadSearchIndex();
}
function searchEscape(event: KeyboardEvent) {
  if (!searching.value || event.defaultPrevented || event.isComposing) return;
  if ((event.target as HTMLElement | null)?.closest('[role="menu"], [role="dialog"]')) return;
  event.preventDefault();
  event.stopPropagation();
  closeSearch();
}

async function openFromSearch(path: string) {
  await openFile(path);
  searching.value = false;
}

// ⌘P is the browser's print shortcut: intercept it only while the panel is
// open, which is exactly when the user means "open a file".
function onKeydown(e: KeyboardEvent) {
  if (!e.defaultPrevented && !e.isComposing && (e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "p" && panelRoot.value?.getClientRects().length) {
    e.preventDefault();
    if (!e.repeat) toggleSearch();
  }
}
onMounted(() => window.addEventListener("keydown", onKeydown));
onBeforeUnmount(() => window.removeEventListener("keydown", onKeydown));
defineExpose({ previewPath: () => view.value === "file" ? selected.value : null, activeOfficePath: () => preview.value?.activeOfficePath() || null });
</script>

<template>
  <section ref="panelRoot" class="panel" @keydown.esc="searchEscape">
    <header v-if="immersive && officeView" class="head office-head">
      <strong class="office-title" v-tip="officeView.path">{{ officeView.path.split('/').pop() }}</strong>
      <button class="ghost office-exit" v-tip="t('immersiveBrowser.exitTip')" :aria-label="t('immersiveBrowser.exit')" @click="emit('exitImmersive')">
        <svg width="16" height="16" viewBox="0 0 16 16" fill="none" aria-hidden="true"><rect x="1.5" y="2.5" width="13" height="11" rx="2" stroke="currentColor"/><rect x="8" y="7" width="5" height="5" rx="1" fill="currentColor" opacity=".8"/></svg>
        <span>{{ t('immersiveBrowser.exit') }}</span>
      </button>
    </header>
    <header v-else class="head">
      <template v-if="view === 'review'">
        <PgIconButton :size="28" :label="t('files.backToList')" @click="view = 'tree'"><ChevronLeft /></PgIconButton>
        <strong>{{ t("codeReview.region") }}</strong>
      </template>
      <PanelPills v-else-if="pills.length > 1" id="files" v-model="pill" class="pills" :pills="pills" :label="t('files.tabsLabel')" />
      <strong v-else id="files-tab-tree" tabindex="-1">{{ t("files.tabFiles") }}</strong>
      <span class="gap" />
      <!-- Uploading and the list's own options belong to the list: while a file
           is on show the row is search and close. ⌘P also searches from a review. -->
      <PgIconButton v-if="searching || view === 'tree' || view === 'file'" :size="28" :label="t('files.search')" :shortcut="searchKeys" :active="searching" :aria-pressed="searching" data-testid="files-search-toggle" @click="toggleSearch"><Search /></PgIconButton>
      <PgIconButton v-if="!roomReadOnly && view === 'tree'" :size="28" :label="t('files.upload')" data-testid="files-upload" @click="pickUpload()"><Upload /></PgIconButton>
      <PgMenu v-if="view === 'tree'" :items="moreItems" :label="t('files.more')" placement="bottom-end" selection="multiple" @select="onMore">
        <template #trigger="{ props: bind }">
          <PgIconButton v-bind="bind" :size="28" :label="t('files.more')" data-testid="files-more"><More /></PgIconButton>
        </template>
      </PgMenu>
      <PgMenu v-if="view === 'git' && git.state.value?.canWrite && !roomReadOnly" :items="[{ key: 'git-disable', label: t('projectGit.disable') }]" :label="t('files.more')" placement="bottom-end" @select="onMore">
        <template #trigger="{ props: bind }"><PgIconButton v-bind="bind" :size="28" :label="t('files.more')"><More /></PgIconButton></template>
      </PgMenu>
      <PgIconButton :size="28" :label="t('common.close')" @click="emit('close')"><Close /></PgIconButton>
    </header>
    <div v-if="openedRoot && view === 'tree'" class="workspace-crumb">
      <PgButton size="sm" variant="text" @click="leaveServiceFolder">{{ t("webServicePanel.workspace.back") }}</PgButton><code>{{ openedRoot.split("/").pop() }}</code>
    </div>
    <WorkspaceServiceBar v-if="servicePanel && sessionId && !isDelegatedEmbed && !servicePanel.room.value && (view === 'tree' || view === 'file')" :sid="sessionId" :path="copyPathOnScreen" :inside-opened-copy="!!openedRoot && (copyPathOnScreen === openedRoot || copyPathOnScreen.startsWith(openedRoot + '/'))" :active="active !== false && !searching" :revision="treeEpoch + (revision ?? 0) + savedRevision" :unsaved="!!preview?.hasPendingEdits()" :unsaved-name="selected.split('/').pop() || ''" :compact="view === 'file'" @copy="workspaceCopy = $event" @saved="servicePanel.loadSoon()" @changed="savedRevision++; invalidateTree(); invalidateIndex()" />
    <input ref="fileInput" type="file" multiple hidden @change="onPicked" />
    <div class="content">
      <QuickOpen v-if="searching" :paths="scopedIndex" :workspace="workspacePrefix" :loading="indexPaths === null" @open="openFromSearch" />
      <!-- Files being uploaded: a row each, with how far along and a way to stop. -->
      <ul v-if="uploads.length && !searching && view === 'tree'" class="uploads" aria-live="polite">
        <li v-for="row in uploads" :key="row.id" class="upload" :class="{ failed: !!row.error }">
          <el-icon class="upload-icon" aria-hidden="true"><Document /></el-icon>
          <!-- On its way: the name with how far along beside it, the bar under
               both. Not made it: why, under the name. -->
          <span class="upload-text">
            <span class="upload-line">
              <span class="upload-name">{{ row.file.name }}</span>
              <span v-if="!row.error" class="upload-state">{{ t("files.uploading", { percent: percent(row) }) }}</span>
            </span>
            <span v-if="row.error" class="upload-state is-error">{{ t("files.uploadFailed", { reason: row.error }) }}</span>
            <span v-else class="bar" role="progressbar" :aria-label="row.file.name" :aria-valuenow="percent(row)" aria-valuemin="0" aria-valuemax="100"><span :style="{ width: `${percent(row)}%` }" /></span>
          </span>
          <PgButton v-if="row.error" size="sm" @click="runUpload(row)">{{ t("files.retry") }}</PgButton>
          <PgIconButton :size="28" :icon-size="14" :label="t(row.error ? 'files.dismissNamed' : 'files.cancelNamed', { name: row.file.name })" @click="cancelUpload(row)"><Close /></PgIconButton>
        </li>
      </ul>
      <!-- Keep the tree and its scroll container mounted behind search. -->
      <div
        v-if="view === 'tree'"
        v-show="!searching"
        class="scroll"
        :class="{ 'is-dragging': dragging }"
        id="files-panel-tree"
        :role="pills.length > 1 ? 'tabpanel' : 'region'"
        aria-labelledby="files-tab-tree"
        @dragenter="onDragEnter"
        @dragover="onDragOver"
        @dragleave="onDragLeave"
        @drop="onDrop"
      >
        <!-- The tree roots at the session's workspace and re-roots itself
             smoothly on a switch (hold-dim-swap inside FileTree), so the
             key deliberately does NOT include the workspace. Emitted paths
             stay root-relative, so preview and save need no mapping. -->
        <FileTree
          :key="`${epoch}-${treeEpoch}`"
          :path="treeRoot"
          :depth="0"
          :selected="selected"
          :marks="marks"
          :show-hidden="showHidden"
          :drop-target="dropTarget"
          :referenceable="referenceable"
          @directory="folder = $event"
          @open="openFile"
          @context="showMenu"
          @reference="emit('referenceFile', $event)"
          @listed="onListed"
        />
        <PgEmpty v-if="rootListed && !rootCounts.shown && !rootCounts.hidden && !uploads.length" data-testid="files-empty" :icon="Folder" :title="t('files.emptyTitle')" :body="t('files.emptyBody')">
          <template v-if="!roomReadOnly" #action><PgButton @click="pickUpload()">{{ t("files.uploadFiles") }}</PgButton></template>
        </PgEmpty>
        <p v-if="dragging" class="drop-root" :class="{ on: droppingAtRoot }">{{ t(droppingAtRoot ? "files.dropRoot" : "files.dropHint") }}</p>
      </div>
      <footer v-if="!searching && view === 'tree' && rootListed && (rootCounts.shown || rootCounts.hidden)" class="foot">
        <!-- One phrase, as it is read: "5 项 · 还有 1 个隐藏的文件夹". -->
        <span class="foot-text">{{ t("files.count", { n: rootCounts.shown }, rootCounts.shown) }}<template v-if="rootCounts.hidden"> · {{ rootCounts.hidden === rootCounts.hiddenFolders ? t("files.hiddenFolders", { n: rootCounts.hidden }, rootCounts.hidden) : t("files.hiddenItems", { n: rootCounts.hidden }, rootCounts.hidden) }}</template></span>
        <LinkButton v-if="rootCounts.hidden" class="foot-act" @click="showHidden = true">{{ t("files.show") }}</LinkButton>
        <LinkButton v-else-if="showHidden" class="foot-act" @click="showHidden = false">{{ t("files.hideHidden") }}</LinkButton>
      </footer>
      <FilePreview v-if="view === 'file'" v-show="!searching" ref="preview" @keydown.esc="previewEsc" :key="`${selected}#${epoch}`" :path="selected" :copy-base="copyBase" :other-writer="servicePanel?.agentName.value || undefined" :workspace="workspace" :root-name="rootName" :session-id="sessionId" :revision="(revision ?? 0) + savedRevision" :office-session-id="officeSessions?.[selected]" :immersive="immersive" @saved="savedRevision++" @back="view = backTo" @open-folder="revealFolder" @focus-office="emit('focusOffice', $event)" @open-copy="emit('openOffice', $event)" @office-closed="emit('officeClosed', $event)" @office-editing="officeEditing" @office-opened="emit('officeOpened', $event)" @office-reference="emit('officeReference', $event)" @open-browser="emit('openBrowser', $event)" @open-current-browser="emit('openCurrentBrowser', $event)" />
      <div v-if="!searching && view === 'review' && sessionId && reviewAvailable" class="scroll">
        <CodeReviewPanel :key="sessionId" :items="items" :session-id="sessionId" :workspace="workspace" :has-changes="hasReviewableChanges" @preview="openFile" />
      </div>
      <div v-if="!searching && view === 'git' && git.state.value?.enabled && sessionId" class="scroll" id="files-panel-git" role="tabpanel" aria-labelledby="files-tab-git">
        <WorkspaceGitPanel :key="JSON.stringify([sessionId, git.dir.value])" :session-id="sessionId" :dir="git.dir.value" :state="git.state.value" @state="git.update" />
      </div>
    </div>
    <WorkspaceFileMenu :target="menuTarget" :x="menuX" :y="menuY" :referenceable="referenceable" :read-only="roomReadOnly" :git-available="!!gitSession()" @close="closeMenu" @action="onMenu" />
    <el-dialog :model-value="git.open.value" :title="t(git.choice.value?.mode === 'disable' ? 'projectGit.disableTitle' : 'projectGit.enableTitle')" width="min(440px, calc(100vw - 32px))" append-to-body :close-on-click-modal="!git.busy.value" :close-on-press-escape="!git.busy.value" :show-close="!git.busy.value" @update:model-value="(value: boolean) => { if (!value) git.cancel(); }">
      <p v-if="git.problem.value" role="alert">{{ git.problem.value }}</p>
      <p v-else>{{ gitPrompt || t('common.loading') }}</p>
      <template #footer>
        <PgButton :disabled="git.busy.value" @click="git.cancel">{{ t('common.cancel') }}</PgButton>
        <PgButton v-if="gitAction" variant="solid" :loading="git.busy.value" @click="git.confirm">{{ t(gitAction) }}</PgButton>
      </template>
    </el-dialog>
    <el-dialog v-model="folderOpen" :title="t('files.newFolder')" width="min(420px, calc(100vw - 32px))" append-to-body :close-on-click-modal="!folderBusy" @opened="folderInput?.input?.focus()">
      <form class="file-action-content" novalidate @submit.prevent="createFolder">
        <label for="workspace-new-folder">{{ t('files.folderName') }}</label>
        <el-input id="workspace-new-folder" ref="folderInput" v-model="folderName" :disabled="folderBusy" maxlength="255" :aria-invalid="folderError ? 'true' : undefined" />
        <p v-if="folderError" class="file-action-error" role="alert">{{ folderError }}</p>
      </form>
      <template #footer>
        <PgButton :disabled="folderBusy" @click="folderOpen = false">{{ t('common.cancel') }}</PgButton>
        <PgButton variant="solid" :loading="folderBusy" :disabled="!folderName.trim()" @click="createFolder">{{ t('files.create') }}</PgButton>
      </template>
    </el-dialog>
    <el-dialog :model-value="!!action" :title="t(action === 'rename' ? 'filesPanel.renameTitle' : 'filesPanel.deleteTitle')" width="min(460px, calc(100vw - 32px))" append-to-body :close-on-click-modal="!actionBusy" :close-on-press-escape="!actionBusy" :show-close="!actionBusy" @update:model-value="actionVisibility" @opened="focusAction">
      <div v-if="actionTarget" class="file-action-content">
        <strong class="file-action-name">{{ actionTarget.name }}</strong>
        <span class="file-action-path">{{ actionTarget.path }}</span>
        <template v-if="action === 'rename'">
          <label for="workspace-file-name">{{ t('filesPanel.newName') }}</label>
          <el-input id="workspace-file-name" ref="renameInput" v-model="actionName" :disabled="actionBusy" maxlength="255" @keydown.enter.prevent="submitAction" />
        </template>
        <p v-else class="delete-note">{{ t(actionTarget.dir ? 'filesPanel.deleteFolderBody' : 'filesPanel.deleteFileBody') }}</p>
        <p v-if="actionError" class="file-action-error" role="alert">{{ actionError }}</p>
      </div>
      <template #footer>
        <el-button :disabled="actionBusy" @click="cancelAction">{{ t('common.cancel') }}</el-button>
        <el-button :type="action === 'delete' ? 'danger' : 'primary'" :disabled="!actionValid" :loading="actionBusy" @click="submitAction">{{ t(action === 'rename' ? 'filesPanel.rename' : 'filesPanel.deleteConfirm') }}</el-button>
      </template>
    </el-dialog>
  </section>
</template>

<style scoped lang="scss">
.workspace-crumb { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; padding: 4px 10px; font-size: var(--pg-font-note); }

.panel {
  height: 100%;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: var(--el-bg-color);
}

.head {
  flex: none;
  display: flex;
  align-items: center;
  gap: 4px;
  height: 44px;
  padding: 0 8px 0 12px;
  box-sizing: border-box;
  border-bottom: 1px solid var(--el-border-color-extra-light);
}
/* The panel's name, as the other panels write theirs: 14/600. */
.head > strong { font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 600; }
/* The bar's icon buttons are in the quiet ink until they are pointed at or on. */
.head :deep(.pg-iconbtn:not(:hover, .is-active)) { color: var(--el-text-color-secondary); }
.head .pills { overflow-x: auto; scrollbar-width: thin; }
.head .pills :deep(.pill) { flex-shrink: 0; }

.gap { flex: 1 1 auto; }

.office-head { min-height: 36px; box-sizing: border-box; padding: 4px 10px; }
.office-title { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--pg-font-note); }
.office-exit { display: inline-flex; align-items: center; gap: 6px; height: 28px; padding: 0 9px; color: var(--pg-accent-text); background: var(--el-color-primary-light-9); border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-control); font-size: var(--pg-font-note); }

.uploads {
  flex: none;
  margin: 0;
  padding: 4px 0;
  list-style: none;
  border-bottom: 1px solid var(--el-border-color-extra-light);
}
/* A file on its way up, 48 high (board 41). */
.upload {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 48px;
  padding: 0 8px 0 12px;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.upload-icon { flex: none; width: 16px; height: 16px; color: var(--el-text-color-regular); font-size: 1rem; }
.upload.failed .upload-icon { color: var(--pg-danger-text); }
.upload-text { flex: 1 1 auto; display: flex; flex-direction: column; min-width: 0; }
.upload-line { display: flex; align-items: center; gap: 8px; min-width: 0; }
.upload-name { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.upload-state { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; }
.upload-state.is-error { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--pg-danger-text); }
.bar {
  height: 3px;
  margin-top: 4px;
  overflow: hidden;
  border-radius: 2px;
  background: var(--el-fill-color);
}
.bar > span {
  display: block;
  height: 100%;
  border-radius: 2px;
  background: var(--pg-solid);
  transition: width var(--pg-dur-fast) linear;
}
/* The way to stop one, or to clear one that did not make it: 24 square, quiet. */
.upload :deep(.pg-iconbtn) { width: 24px; height: 24px; border-radius: var(--pg-radius-tag); }
.upload :deep(.pg-iconbtn:not(:hover)) { color: var(--el-text-color-secondary); }

/* Nothing here yet: said in the panel itself, sixteen in, not on a card. */

/* While a file is being dragged over the panel: one quiet line under the
   list saying where it lands when it is let go over no folder (board 41);
   in the accent once the pointer is there. */
.drop-root {
  margin: 8px 0 0;
  padding: 0 12px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
.drop-root.on {
  color: var(--pg-accent-text);
  font-weight: 500;
}

.foot {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 36px;
  padding: 0 12px 0 16px;
  border-top: 1px solid var(--el-border-color-extra-light);
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
.foot-text { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.foot-act { margin-left: auto; padding: 0; font-size: var(--pg-font-note); line-height: var(--pg-line-note); }

.content {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

/* The list runs from edge to edge: a row's own padding sets it in. */
.scroll {
  flex: 1;
  overflow: auto;
  padding: 0 0 4px;
}
.file-action-content { display: flex; flex-direction: column; gap: 10px; }
.file-action-name { color: var(--el-text-color-primary); overflow-wrap: anywhere; }
.file-action-path { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); overflow-wrap: anywhere; }
.file-action-content label { margin-top: 7px; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); }
.delete-note { margin: 8px 0 0; line-height: 1.7; }
.file-action-error { margin: 0; color: var(--pg-danger-text); line-height: 1.6; }
</style>
