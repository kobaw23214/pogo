<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { workspaceChangesTick } from "./changesStore";
import { knownHostReason } from "@/agent/hostStatusCopy";
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { Check, ChevronLeft, Close, Copy, Document, Download, Edit, Monitor, More, Undo, Warning } from "@/components/icons/lineIcons";
import { PgButton, PgIconButton, PgMenu, PgSegmented, toast, type PgMenuEntry } from "@/components/base";
import ChangeDiff from "./ChangeDiff.vue";
import ReviewSubmitBar from "./review/ReviewSubmitBar.vue";
import { parseUnifiedPatch } from "@/agent/displayDiff";
import type { TurnChangeDiff } from "@/api/types";
import type { FileChangeView } from "@/agent/roundChanges";
import { revertFile } from "@/agent/fileRevert";
import { formatMoment, formatRelativeTime, spaced } from "@/agent/timeText";
import CodeBlock from "./CodeBlock.vue";
import BlockCopy from "./blocks/BlockCopy.vue";
import MarkdownView from "./MarkdownView.vue";
import MermaidDiagram from "./MermaidDiagram.vue";
import { api, authHeaders, fileDownloadURL, fileRawURL } from "@/api/client";
import { displayPath as shownPath, formatSize, workspaceRelative } from "@/agent/fileRows";
import type { FileContent, FileRender, WorkspaceHTMLPreview } from "@/api/types";
import type { OfficeReferenceSnapshot } from "@/api/types";
import { fileLineSelection, preservePreviewTrailingLine, previewLineCount } from "./filePreviewLines";
import type { WebPreviewLanguage } from "./webHighlight";
import { formatWorkspaceJson } from "./formatWorkspaceJson";
import { editorFit } from "./code-editor/fit";
import { diffDisplay } from "./code-editor/lineDiff";
import { webUnitsApi } from "@/api/webUnits";
import { workspaceFileCardKind } from "@/agent/markdownFileLinks";
import { officeApi, officePathMounted } from "@/agent/officeTransport";
import type { OfficeOpen, OfficeSession } from "@/agent/officeTransport";
import OfficeAccessPanel from "./OfficeAccessPanel.vue";
import type { OfficeViewContext } from "@/agent/officeImmersion";
import { isEditableOfficeFile, reserveOfficeFile, workspaceFilePath } from "@/agent/officeFiles";
import { retryOfficeStartup } from "@/agent/officeStartup";
import { roomReadOnly } from "@/agent/roomAccess";
import { observeWorkspaceFileMutation, registerWorkspaceMutationGuard, workspaceMutationPending, workspacePathContains } from "./workspaceFileActions";
const OfficeEditor = defineAsyncComponent(() => import("./OfficeEditor.vue"));

// The code editor (CodeMirror) rides its own chunk, fetched the first time a
// file is edited. If that chunk will not load, the plain text box takes over.
const codeEditorFailed = ref(false);
const CodeEditor = defineAsyncComponent({
  loader: () => import("./code-editor/CodeEditor.vue"),
  onError: (_error, _retry, fail) => { codeEditorFailed.value = true; fail(); },
});

// The spreadsheet viewer: @vue-office/excel renders a real grid — sheet bar,
// cell selection, frozen headers — for legacy read-only spreadsheet formats. It
// rides an async chunk: exceljs is among the heaviest dependencies in the app,
// and only a spreadsheet preview click should ever pay for it.
const VueOfficeExcel = defineAsyncComponent(async () => {
  await import("@vue-office/excel/lib/index.css");
  const mod = await import("@vue-office/excel");
  return mod.default ?? mod;
});

// Whole-panel file viewer: breadcrumb back to the tree, then the content in
// the best shape the file allows — markdown rendered, images inline, code
// highlighted, PDFs in the browser's own viewer, docx/xlsx in the shared
// ONLYOFFICE editor. Other legacy formats retain their existing preview.
//
// The same viewer is the dock's preview tab (backClose): an attachment click
// opens it as a browser-area tab, where "back" means closing the tab.
const props = defineProps<{
  path: string;
  backClose?: boolean;
  citation?: boolean;
  lineStart?: number;
  lineEnd?: number;
  revealVersion?: number;
  /** A round's change to this file, shown first (opened from that round's file card). */
  change?: FileChangeView | null;
  revision?: number;
  sessionId?: string | null;
  officeSessionId?: string;
  immersive?: boolean;
  officeMode?: "view" | "edit";
  /** The session's workspace folder: the path is shown from its name (ui-details 25). */
  workspace?: string;
  /** What that folder is called when its own name is an internal id: the Agent's name on its page (first-use list #20), "工作区" otherwise. */
  rootName?: string;
  /** The file in the version the working copy it is in was made from: the editor marks what changed against it (ui-details 57). */
  copyBase?: { serviceId: string; version: number; path: string } | null;
  /** Who else writes in this workspace — the Agent, by name — for the bar that says the file changed under a draft. */
  otherWriter?: string;
}>();
const emit = defineEmits<{ saved: []; back: []; openFolder: [path: string]; focusOffice: [path: string]; openCopy: [path: string]; openCurrentBrowser: [request: { url: string; id: string; sessionId: string; path: string }]; openBrowser: [request: { url: string; id: string; sessionId: string }]; officeClosed: [id: string]; officeEditing: [context: OfficeViewContext | null]; officeOpened: [context: OfficeViewContext]; officeReference: [snapshot: OfficeReferenceSnapshot] }>();
const { t, locale } = useI18n();

const content = ref<FileContent | null>(null);
/** The path turned out to be a folder: said in words, with the way to see it. */
const isFolder = ref(false);
const failed = ref("");
const mdPreview = ref(true);
const copied = ref(false);
const body = ref<HTMLElement | null>(null);
const htmlError = ref("");
const mediaError = ref("");
const mediaLoading = ref(true);
const mediaDuration = ref(0);
const mediaNonce = ref(0);
const pdfLoading = ref(true);
const pdfError = ref("");
const pdfNonce = ref(0);
const htmlCurrentBrowserLoading = ref(false);
const htmlBrowserLoading = ref(false);
let htmlCurrentBrowserVersion = 0, htmlBrowserVersion = 0;
const hasLineTarget = computed(() => props.lineStart !== undefined || props.lineEnd !== undefined);
const lineSelection = computed(() => content.value ? fileLineSelection(content.value, props.lineStart, props.lineEnd) : { status: "none" } as const);
const selectedRange = computed(() => lineSelection.value.status === "available" ? lineSelection.value : null);
const officeEditing = ref(false);
const officeEnabled = ref(false);
const officeChecking = ref(false);
const officeCheckElapsed = ref(0);
const officeCheckAttempt = ref(1);
let officeCheckController: AbortController | null = null;
let officeCheckTimer: ReturnType<typeof setInterval> | undefined;
const officeBinding = ref<{ path: string; conversationId: string; id?: string; mtime?: number; size?: number; mode: "view" | "edit" } | null>(null);
const officeEditor = ref<{ prepareClose(): Promise<boolean>; refreshStatus(): Promise<void> } | null>(null);
const officeModeChanging = ref(false);
let officeModeChange: Promise<void> | null = null;
const officeNotice = ref("");
const officeVersionObserved = ref(false);
const closedOfficeSessions = new Set<string>();
const MAX_SHEET_PREVIEW_BYTES = 20 * 1024 * 1024;
let releaseOfficeFile: (() => void) | null = null;
let sheetController: AbortController | null = null;
const officeDuplicate = ref(false);
const readOnlyOffice = ref(false);
const officeClaim = ref<{ claim: OfficeOpen; instanceId: string } | null>(null);
const displayPath = computed(() => shownPath(officeBinding.value?.path || props.path, props.workspace ?? "", props.rootName || t("files.workspaceRoot")));
// The bar shows the path in two voices: the folders quietly, the file's own
// name plainly ("workspace / docs" and "report.md").
const pathParts = computed(() => {
  const parts = displayPath.value.split("/").filter(Boolean);
  const name = parts.pop() ?? displayPath.value;
  return { folder: parts.join(" / "), name };
});
// Opening an editor is a one-time layout intent. Save receipts, polling and
// later tab selections must never undo the user's choice to leave immersion.
watch(officeEditing, active => {
  const binding = officeBinding.value;
  const context = active && binding ? { path: binding.path, conversationId: binding.conversationId } : null;
  emit("officeEditing", context);
  if (context) emit("officeOpened", context);
}, { flush: "sync" });
onBeforeUnmount(() => { ++loadVersion; sheetController?.abort(); clearHTMLRequests(); cancelOfficeCheck(); releaseOfficeFile?.(); if (officeEditing.value) emit("officeEditing", null); });

// A Markdown heading's rendered row is not its source line. Every citation
// navigation starts in source mode, even when the same tab was already open.
watch([() => props.path, () => props.citation, () => props.lineStart, () => props.lineEnd, () => props.revealVersion], () => {
  if (props.citation || hasLineTarget.value) mdPreview.value = false;
}, { immediate: true });

// The server-side markdown conversion for docx, fetched only when the content
// read says the file is one.
const rendered = ref<FileRender | null>(null);
const renderError = ref("");

// The xlsx bytes the spreadsheet component renders. They come from the
// download-flavoured raw endpoint — Content-Disposition means nothing to a
// fetch, and that flavour is the one allowed to carry non-image bytes.
const sheetBytes = ref<ArrayBuffer | null>(null);

// In-panel editing. Two guards: only files read in full (a truncated preview
// saved back would silently amputate the tail), and an mtime check so an
// outside change is never overwritten blind — the server 409s, and the user
// picks override or discard.
const editing = ref(false);
const pathInvalidated = ref(false);
const stopMutationGuard = registerWorkspaceMutationGuard(path => !workspacePathContains(path,props.path) || (!editing.value && !saving.value && !officeEditing.value));
const stopMutationObserver = observeWorkspaceFileMutation(change => {
  if (!workspacePathContains(change.path,props.path)) return;
  pathInvalidated.value = true;
  if (editing.value || officeEditing.value) { saveError.value = t("filePreview.pathChanged"); return; }
  emit("back");
});
onBeforeUnmount(() => { stopMutationGuard(); stopMutationObserver(); });
const draft = ref("");
const saving = ref(false);
const savedOk = ref(false);
const conflict = ref(false);
/** A sentence with a name in it, spaced where the name's Latin letters or digits meet Chinese ("走查 S29-1 也改了"). */
const named = (text: string) => locale.value.startsWith("zh")
  ? text.replace(/([A-Za-z0-9])(?=\p{Script=Han})/gu, "$1 ").replace(/(\p{Script=Han})(?=[A-Za-z0-9])/gu, "$1 ")
  : text;
/** What is on disk now, where a draft found it changed: when, and what, for "看它改了什么". */
const onDisk = ref<{ text?: string; mtime?: number } | null>(null);
const theirsOpen = ref(false);
const theirs = computed(() => theirsOpen.value && onDisk.value?.text !== undefined && content.value?.text !== undefined ? diffDisplay(content.value.text, onDisk.value.text, 2) : null);
const conflictWords = computed(() => {
  const at = onDisk.value?.mtime, when = at ? formatRelativeTime(at) : "";
  if (props.otherWriter) return named(t(when ? "filePreview.conflictBy" : "filePreview.conflictByNow", { who: props.otherWriter, time: when }));
  return t(when ? "filePreview.conflictAt" : "filePreview.conflictNow", { time: when });
});
function changedOnDisk(latest?: { text?: string; mtime_ms?: number }) {
  conflict.value = true;
  if (latest) onDisk.value = { text: latest.text, mtime: latest.mtime_ms };
}
/** The file's text in the version the copy was made from: "" for one it did not have, null where unknown. */
const baseText = ref<string | null>(null);
let baseRequest: AbortController | undefined;
watch(() => [editing.value, props.copyBase?.serviceId, props.copyBase?.version, props.copyBase?.path] as const, async ([on, service, version, path]) => {
  baseRequest?.abort(); baseText.value = null;
  if (!on || !service || !version || !path) return;
  const ctl = new AbortController(); baseRequest = ctl;
  try {
    const file = await webUnitsApi.file(service, version, path, ctl.signal);
    if (!ctl.signal.aborted) baseText.value = file.binary || file.too_big ? null : file.content;
  } catch (cause) {
    if (!ctl.signal.aborted && Number((cause as { status?: number }).status) === 404) baseText.value = "";
  }
}, { immediate: true });
onBeforeUnmount(() => baseRequest?.abort());
const saveError = ref("");
let loadVersion = 0;
let refreshAfterEdit = false;

const ext = computed(() => {
  const base = props.path.split("/").pop() ?? "";
  const i = base.lastIndexOf(".");
  return i > 0 ? base.slice(i + 1).toLowerCase() : "";
});

const isMd = computed(() => ext.value === "md" || ext.value === "markdown");
const isMermaid = computed(() => ext.value === "mmd" || ext.value === "mermaid");
const isHTML = computed(() => ext.value === "html" || ext.value === "htm");
const hasPreview = computed(() => isMd.value || isMermaid.value);
const webLanguage = computed<WebPreviewLanguage | undefined>(() => {
  switch (ext.value) {
    case "html":
    case "htm":
      return "html";
    case "js":
    case "mjs":
    case "cjs":
      return "js";
    case "ts":
    case "mts":
    case "cts":
      return "ts";
    case "css":
      return "css";
    case "jsx":
      return "jsx";
    case "tsx":
      return "tsx";
    default:
      return undefined;
  }
});

function revokeHTMLPreview(value: WorkspaceHTMLPreview, owner: string) {
  // The capability route is independent of the host token. Revocation still
  // goes through the authorized host endpoint and never visits its HTML URL.
  return api.revokeHTMLPreview(owner, value.id).catch(() => {});
}
function clearHTMLRequests() {
  htmlCurrentBrowserVersion++; htmlCurrentBrowserLoading.value = false;
  htmlBrowserVersion++; htmlBrowserLoading.value = false;
  htmlError.value = "";
}
async function issueHTMLBrowser(kind: "current" | "native") {
  const owner = props.sessionId, path = props.path;
  const loading = kind === "current" ? htmlCurrentBrowserLoading : htmlBrowserLoading;
  if (loading.value || !isHTML.value || !content.value || content.value.binary || !owner || editing.value || pathInvalidated.value) return;
  const version = kind === "current" ? ++htmlCurrentBrowserVersion : ++htmlBrowserVersion;
  const current = () => version === (kind === "current" ? htmlCurrentBrowserVersion : htmlBrowserVersion);
  loading.value = true; htmlError.value = "";
  try {
    // Every newly opened dock Page owns its own capability. The host takes
    // over its lifecycle after emission; this source tab retains no live URL.
    // A late receipt is revoked rather than opening a Page for another file.
    const value = await api.createHTMLPreview(owner, path);
    if (!current() || path !== props.path || owner !== props.sessionId || editing.value) {
      void revokeHTMLPreview(value, owner);
      return;
    }
    if (kind === "current") emit("openCurrentBrowser", { url: value.url, id: value.id, sessionId: owner, path });
    else emit("openBrowser", { url: value.browser_url, id: value.id, sessionId: owner });
  } catch (error) {
    if (current()) htmlError.value = error instanceof Error ? error.message : String(error);
  } finally {
    if (current()) loading.value = false;
  }
}
function openCurrentHTMLBrowser() { return issueHTMLBrowser("current"); }
function openHTMLBrowser() { return issueHTMLBrowser("native"); }

// Extension classes the browser cannot render on its own: the PDF gets the
// browser's viewer through the sandboxed raw endpoint; xlsx/xlsm get the
// spreadsheet component for legacy formats; old binary .doc/.xls go to the
// server's render endpoint. docx/xlsx take the direct Office route first.
const isPdf = computed(() => ext.value === "pdf");
const isAudio = computed(() => ["mp3", "wav", "ogg", "m4a", "flac", "aac", "opus"].includes(ext.value));
const isVideo = computed(() => ["mp4", "webm", "mov", "mkv", "avi", "m4v"].includes(ext.value));
const isSheet = computed(() => ext.value === "xlsx" || ext.value === "xlsm");
const isOffice = computed(() => ["docx", "doc", "xls"].includes(ext.value));
const supportsOfficeEditing = computed(() => isEditableOfficeFile(props.path));
const officeCheckLabel = computed(() => t(officeCheckElapsed.value >= 15 ? "officeEditor.startup.slow" : "officeEditor.startup.progress", { stage: t("officeEditor.startup.phases.checking"), elapsed: officeCheckElapsed.value }));

function cancelOfficeCheck() {
  officeCheckController?.abort(); officeCheckController = null;
  clearInterval(officeCheckTimer); officeCheckTimer = undefined;
  officeChecking.value = false;
}

function startOffice(mode: "view" | "edit" = props.officeMode ?? "view") {
  if (!officeEnabled.value || !supportsOfficeEditing.value || !props.sessionId || officeEditing.value) return;
  const path = workspaceFilePath(props.path);
  const reserved = officePathMounted(path, props.sessionId) ? null : reserveOfficeFile(path, props.sessionId);
  if (!reserved) {
    officeDuplicate.value = true; failed.value = t("officeEditor.duplicate"); emit("focusOffice", props.path); return;
  }
  releaseOfficeFile = reserved;
  ++loadVersion;
  const id = props.officeSessionId && !closedOfficeSessions.has(props.officeSessionId) ? props.officeSessionId : undefined;
  officeBinding.value = { path, conversationId: props.sessionId, id, mtime: content.value?.mtime_ms, size: content.value?.size, mode };
  readOnlyOffice.value = false; officeEditing.value = true; officeNotice.value = "";
}
async function viewSavedOffice() {
  // Used only when no editor was claimed. Never tear down an existing dirty
  // canvas to obtain a preview or remove another window's editing ownership.
  if (officeClaim.value) return;
  officeEditing.value = false; officeBinding.value = null;
  releaseOfficeFile?.(); releaseOfficeFile = null;
  readOnlyOffice.value = true; failed.value = "";
  await load();
}
function enableOfficeEdit(): Promise<void> {
  if (officeModeChange) return officeModeChange;
  const binding = officeBinding.value, currentEditor = officeEditor.value;
  if (!binding || binding.mode === "edit" || !currentEditor) return Promise.resolve();
  const version = loadVersion, requestedPath = props.path, owner = props.sessionId;
  officeModeChanging.value = true;
  const work = (async () => {
    // Changing the keyed mode unmounts the old canvas. Retire its exact clean
    // session first, then request a fresh editor: reusing binding.id races the
    // old component's detach beacon and yields SESSION_CLOSED on /config.
    if (!await currentEditor.prepareClose()) return;
    if (version !== loadVersion || officeBinding.value !== binding || props.path !== requestedPath || props.sessionId !== owner || !officeEditing.value) return;
    if (binding.id) officeClosedPrevious(binding.id);
    const supplied = officeClaim.value;
    officeClaim.value = supplied && supplied.claim.session.id !== binding.id ? supplied : null;
    officeBinding.value = { ...binding, id: officeClaim.value?.claim.session.id, mode: "edit" };
  })().catch(error => { if (version === loadVersion && officeBinding.value === binding) failed.value = error instanceof Error ? error.message : String(error); })
    .finally(() => { if (officeModeChange === work) { officeModeChange = null; officeModeChanging.value = false; } });
  officeModeChange = work;
  return work;
}
function editSavedOffice() {
  officeClaim.value = null;
  if (officeBinding.value) { enableOfficeEdit(); return; }
  startOffice("edit");
}
function installOfficeClaim(value: { claim: OfficeOpen; instanceId: string }) {
  officeClaim.value = value;
  if (officeBinding.value) { enableOfficeEdit(); return; }
  startOffice("edit");
  if (!officeEditing.value) { officeClaim.value = null; void officeApi.release(value.claim, value.instanceId).catch(() => {}); }
}
async function endOffice() {
  markOfficeClosed();
  officeEditing.value = false; officeBinding.value = null; officeNotice.value = "";
  releaseOfficeFile?.(); releaseOfficeFile = null;
  emit("back");
}
async function prepareClose(): Promise<boolean> {
  if (!officeEditing.value) return true;
  if (!officeEditor.value || !await officeEditor.value.prepareClose()) return false;
  markOfficeClosed();
  officeEditing.value = false; officeBinding.value = null;
  releaseOfficeFile?.(); releaseOfficeFile = null;
  return true;
}
function markOfficeClosed() {
  const id = officeBinding.value?.id;
  if (id) officeClosedPrevious(id);
}
// Made a viewer while a document is open: the server has already taken the
// editor away, so show the saved file rather than a canvas that cannot save.
watch(roomReadOnly, readOnly => {
  if (!readOnly || !officeEditing.value) return;
  markOfficeClosed();
  officeEditing.value = false; officeBinding.value = null; officeNotice.value = "";
  releaseOfficeFile?.(); releaseOfficeFile = null;
  void load();
});
function officeClosedPrevious(id: string) { closedOfficeSessions.add(id); emit("officeClosed", id); }
function officeStatus(value: OfficeSession) {
  const binding = officeBinding.value;
  // OfficeEditor has verified requestedPath and the account-scoped fileRef.
  // Keep the server's canonical path for metadata and future reopening.
  if (binding && binding.conversationId === value.conversationId && value.fileRef) { binding.path = value.path; binding.id = value.id; }
  officeVersionObserved.value = typeof value.canvasVersion === "string" && typeof value.diskVersion === "string";
  if (officeVersionObserved.value) officeNotice.value = "";
}
function officeOpenFailed(message: string) {
  // This event is emitted only after the unused server claim was released,
  // or before any claim existed. A live/dirty/unknown editor stays mounted.
  officeEditing.value = false; officeBinding.value = null;
  releaseOfficeFile?.(); releaseOfficeFile = null;
  failed.value = message; officeDuplicate.value = false;
}
function officeFocusExisting(path: string) {
  officeEditing.value = false; officeBinding.value = null;
  releaseOfficeFile?.(); releaseOfficeFile = null;
  emit("focusOffice", path); emit("back");
}
async function showPreview() { await back(); }
async function back() { if (await prepareClose()) emit("back"); }
async function refreshPreview(): Promise<boolean> {
  if (!officeEditing.value) return true;
  officeNotice.value = t("officeEditor.refreshKept");
  const binding = officeBinding.value;
  try {
    await officeEditor.value?.refreshStatus();
    if (!binding || binding !== officeBinding.value) return false;
    // The host now checks the actual file version and OfficeEditor owns the
    // conflict/reload UI. Do not replace it with a second mtime-only verdict.
    if (officeVersionObserved.value) { officeNotice.value = ""; return false; }
    const latest = await api.fileContent(binding.path);
    if (binding !== officeBinding.value) return false;
    if ((binding.mtime !== undefined && latest.mtime_ms !== binding.mtime) || (binding.size !== undefined && latest.size !== binding.size)) officeNotice.value = t("officeEditor.externalChange");
  } catch (error) { officeNotice.value = error instanceof Error ? error.message : String(error); }
  return false;
}
async function officeSaved() {
  const binding = officeBinding.value;
  if (!binding) return;
  try {
    const latest = await api.fileContent(binding.path);
    if (binding !== officeBinding.value) return;
    binding.mtime = latest.mtime_ms; binding.size = latest.size;
    officeNotice.value = "";
  } catch { /* A preview metadata failure does not claim or undo the saved Office revision. */ }
}
defineExpose({ prepareClose, refreshPreview, hasPendingEdits: () => saving.value || (editing.value && draft.value !== content.value?.text), activeOfficePath: () => officeEditing.value ? officeBinding.value?.path || null : null });

const kind = computed(() => {
  const c = content.value;
  if (!c) return "loading";
  if (!c.binary) return "text";
  if (c.mime?.startsWith("image/")) return "image";
  if (isPdf.value) return "pdf";
  if (isAudio.value) return "audio";
  if (isVideo.value) return "video";
  if (isSheet.value) return "sheet";
  if (isOffice.value) return "office";
  return "binary";
});

const webHighlighter = ref<typeof import("./webHighlight").highlightWebLines>();
watch(() => !!webLanguage.value && kind.value === "text", async available => {
  if (!available || webHighlighter.value) return;
  try {
    const { highlightWebLines } = await import("./webHighlight");
    webHighlighter.value = highlightWebLines;
  } catch { /* CodeBlock can still show the source with its built-in highlighter. */ }
}, { immediate: true });
const sourceHighlighter = computed(() => {
  const language = webLanguage.value;
  const highlight = webHighlighter.value;
  return language && highlight ? (code: string) => highlight(code, language) : undefined;
});

const baseName = computed(() => props.path.split("/").pop() ?? props.path);
const fileTypeLabel = computed(() => {
  const kind = workspaceFileCardKind(props.path);
  return kind ? t(`workspaceFiles.cardKinds.${kind}`) : "";
});
const mediaDurationLabel = computed(() => {
  const total = Math.max(0, Math.floor(mediaDuration.value));
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor(total % 3600 / 60);
  const seconds = String(total % 60).padStart(2, "0");
  return hours ? `${hours}:${String(minutes).padStart(2, "0")}:${seconds}` : `${minutes}:${seconds}`;
});
function mediaMetadata(event: Event) {
  const media = event.target as HTMLMediaElement;
  mediaLoading.value = false;
  mediaDuration.value = Number.isFinite(media.duration) && media.duration > 0 ? media.duration : 0;
}
function mediaFailed() {
  mediaLoading.value = false;
  mediaError.value = t("filePreview.mediaFailed");
}
function retryMedia() {
  mediaError.value = "";
  mediaLoading.value = true;
  mediaDuration.value = 0;
  mediaNonce.value++;
}
function pdfLoaded() {
  pdfLoading.value = false;
  pdfError.value = "";
}
function pdfFailed() {
  pdfLoading.value = false;
  pdfError.value = t("filePreview.pdfFailed");
}
function retryPDF() {
  pdfLoading.value = true;
  pdfError.value = "";
  pdfNonce.value++;
}

// Scroll only the preview pane; scrollIntoView would also move the surrounding
// conversation. The reveal version handles a second click on the same range.
watch([selectedRange, mdPreview, editing, () => props.revealVersion], async () => {
  await nextTick();
  const range = selectedRange.value;
  // Rendered Markdown can contain code blocks with their own local row numbers.
  // Only source mode's full-file rows are legitimate citation targets.
  if (!range || editing.value || (hasPreview.value && mdPreview.value)) return;
  const pane = body.value;
  const line = pane?.querySelector<HTMLElement>(`[data-source-line="${range.lineStart}"]`);
  if (pane && line) pane.scrollTop += line.getBoundingClientRect().top - pane.getBoundingClientRect().top - 40;
}, { flush: "post" });

async function load(keepHTMLSource?: unknown) {
  // Read-only availability checks must never tear down an existing canvas.
  if (officeEditing.value) { officeNotice.value = t("officeEditor.refreshKept"); return; }
  const version = ++loadVersion;
  clearHTMLRequests();
  cancelOfficeCheck();
  sheetController?.abort();
  sheetController = null;
  const path = props.path;
  const conversationId = props.sessionId;
  const current = () => version === loadVersion && path === props.path && conversationId === props.sessionId;
  refreshAfterEdit = false;
  // Keep the current HTML source visible while a completed run's updated
  // contents are fetched. Rendered Pages belong to the explicit browser tabs.
  if (keepHTMLSource !== true || !isHTML.value) content.value = null;
  failed.value = "";
  isFolder.value = false;
  mediaError.value = "";
  mediaLoading.value = true;
  mediaDuration.value = 0;
  pdfLoading.value = true;
  pdfError.value = "";
  rendered.value = null;
  renderError.value = "";
  sheetBytes.value = null;
  officeDuplicate.value = false;
  // The Office canvas is an editor, and a room's viewer is refused one. They
  // read the saved file through the plain preview below instead.
  if (supportsOfficeEditing.value && !readOnlyOffice.value && !roomReadOnly.value) {
    officeEnabled.value = false;
    if (!conversationId) { failed.value = t("officeEditor.noSession"); return; }
    const controller = new AbortController(), startedAt = Date.now();
    officeCheckController = controller; officeChecking.value = true; officeCheckElapsed.value = 0; officeCheckAttempt.value = 1;
    officeCheckTimer = setInterval(() => { if (officeCheckController === controller) officeCheckElapsed.value = Math.max(0, Math.floor((Date.now() - startedAt) / 1000)); }, 1000);
    try {
      const config = await retryOfficeStartup("checking", signal => officeApi.configuration(signal), { signal: controller.signal, onAttempt: value => { if (officeCheckController === controller) officeCheckAttempt.value = value.attempt; } });
      if (!current()) return;
      // A restarting/slow upstream is transient. The scoped open request owns
      // its five-minute readiness wait; a short health check must not preempt it.
      officeEnabled.value = config.enabled && config.state !== "config_error" && config.state !== "disabled";
      if (!officeEnabled.value) {
        failed.value = knownHostReason(config.reason) || t(config.configured || config.enabled ? "officeEditor.unavailable" : "officeEditor.notConfigured");
        return;
      }
      startOffice();
    } catch (error) {
      if (current() && !controller.signal.aborted) failed.value = (error as { code?: string }).code === "OFFICE_STARTUP_TIMEOUT" ? t("officeEditor.startup.timeout", { stage: t("officeEditor.startup.phases.checking") }) : t("officeEditor.startup.failed", { stage: t("officeEditor.startup.phases.checking"), message: error instanceof Error ? error.message : String(error) });
    } finally {
      if (officeCheckController === controller) { clearInterval(officeCheckTimer); officeCheckTimer = undefined; officeCheckController = null; officeChecking.value = false; }
    }
    return;
  }
  try {
    const result = await api.fileContent(path);
    if (!current()) return;
    content.value = result;
  } catch (e) {
    if (!current()) return;
    const message = e instanceof Error ? e.message : String(e);
    // A folder is refused by the server as "is a directory: use /api/files"
    // (web/files.go): not a failure to show in red, but a folder to show in the tree.
    isFolder.value = /^is a directory\b/.test(message);
    failed.value = (e as { status?: number } | null)?.status === 404
      ? t("workspaceFiles.notFound")
      : isFolder.value ? t("filePreview.isDirectory") : message;
    return;
  }
  if (kind.value === "sheet") await loadSheet(path, current);
  else if (kind.value === "office") await loadRender(path, current);
}

// The spreadsheet component takes the file's bytes; the fetch is ours so the
// loading and failure states are ours too.
async function loadSheet(path: string, current: () => boolean) {
  const size = content.value?.size;
  if (size !== undefined && size > MAX_SHEET_PREVIEW_BYTES) {
    renderError.value = t("filePreview.tooLarge");
    return;
  }
  const controller = new AbortController();
  sheetController = controller;
  try {
    const res = await fetch(fileDownloadURL(path), { headers: authHeaders(), signal: controller.signal });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const bytes = await res.arrayBuffer();
    if (current()) sheetBytes.value = bytes;
  } catch (e) {
    if (current()) renderError.value = e instanceof Error ? e.message : String(e);
  } finally {
    if (sheetController === controller) sheetController = null;
  }
}

async function loadRender(path: string, current: () => boolean) {
  try {
    const result = await api.fileRender(path);
    if (current()) rendered.value = result;
  } catch (e) {
    if (current()) renderError.value = e instanceof Error ? e.message : String(e);
  }
}

// The component's own failure (a workbook it cannot parse) lands in the same
// error slot as the fetch's, with the download button one row up as the way
// out.
function sheetFailed(info: unknown) {
  const detail = info instanceof Event ? "" : info instanceof Error ? info.message : String(info ?? "");
  renderError.value = detail ? `${t("filePreview.renderFailed")}${detail}` : t("filePreview.renderFailed");
}
// A writer in the same working copy can save while this editor has a draft.
let checkSequence = 0;
async function checkDraftBase() {
  const base = content.value, path = props.path, sid = props.sessionId, token = ++checkSequence;
  if (!base || saving.value || !editing.value || pathInvalidated.value) return;
  const current = () => token === checkSequence && editing.value && !saving.value && base === content.value && path === props.path && sid === props.sessionId;
  try {
    const latest = await api.fileContent(path);
    if (current() && latest.text !== base.text) changedOnDisk(latest);
  } catch (cause) {
    if (current() && Number((cause as { status?: number }).status) === 404) {
      pathInvalidated.value = true; saveError.value = t("filePreview.pathChanged");
    }
  }
}
// Each citation click reads the current file again, even in a kept-alive tab.
// Defer same-file refreshes while a draft or save is pending.
// A turn's changes taken back, or the conversation taken back with its files
// (changesStore), change the file under an open preview: it reads it again,
// and its footer says when it changed (first-use list #17).
watch([() => props.path, () => props.sessionId, () => props.citation ? props.revealVersion : undefined, () => props.revision, () => workspaceChangesTick.value], ([path, conversationId], previous) => {
  if (path !== previous?.[0] || conversationId !== previous?.[1]) pathInvalidated.value = false;
  if (path !== previous?.[0] || conversationId !== previous?.[1]) { readOnlyOffice.value = false; officeClaim.value = null; }
  if ((editing.value || saving.value) && path === previous?.[0] && conversationId === previous?.[1]) {
    refreshAfterEdit = true;
    void checkDraftBase();
    return;
  }
  if (officeEditing.value) { officeNotice.value = t("officeEditor.refreshKept"); return; }
  void load(isHTML.value && path === previous?.[0] && conversationId === previous?.[1]);
}, { immediate: true });
watch([editing, saving], ([active, pending]) => {
  if (!active && !pending && refreshAfterEdit) void load();
});

async function copyPath() {
  try {
    // The path as a tool would write it: from the workspace's own folder.
    await navigator.clipboard.writeText(workspaceRelative(officeBinding.value?.path || props.path, props.workspace ?? ""));
    copied.value = true;
    window.setTimeout(() => (copied.value = false), 1200);
    return true;
  } catch {
    // Clipboard access can be denied; the Office panel's button fails quietly.
    return false;
  }
}

// ── the bar (ui-details 25) ──────────────────────────────────────────────────
/** Rendered or as written: the switch in the bar, for files that have both. */
const viewMode = computed<"preview" | "source">({
  get: () => (mdPreview.value ? "preview" : "source"),
  set: (mode) => { mdPreview.value = mode === "preview"; },
});
const viewModes = computed(() => [
  { value: "preview" as const, label: t("filePreview.preview") },
  { value: "source" as const, label: t("filePreview.source") },
]);
/** A round's change or the whole file (first-use list #18): the change first, each time it is opened from the card. */
const changeMode = ref<"change" | "whole">("change");
watch(() => props.change?.key, (key) => { if (key) changeMode.value = "change"; });
const showingChange = computed(() => !!props.change && !editing.value && !officeEditing.value && changeMode.value === "change");
const frozenDiff = ref<TurnChangeDiff | null>(null);
const diffFailed = ref(false);
const diffRetry = ref(0);
watch(
  [() => showingChange.value && props.change?.recorded, () => props.change?.round, () => props.change?.path, () => props.sessionId, diffRetry],
  async ([recorded, round, path, sid], _, cleanup) => {
    frozenDiff.value = null;
    diffFailed.value = false;
    if (!recorded || !round || !path || !sid) return;
    const request = new AbortController();
    cleanup(() => request.abort());
    try {
      const result = await api.turnChangeDiff(sid, round, path, request.signal);
      if (!request.signal.aborted) frozenDiff.value = result;
    } catch {
      if (!request.signal.aborted) diffFailed.value = true;
    }
  }, { immediate: true },
);
const frozenLines = computed(() => parseUnifiedPatch(frozenDiff.value?.patch ?? ""));
const changeModes = computed(() => [
  { value: "change" as const, label: t("files.viewChange") },
  { value: "whole" as const, label: t("files.viewWhole") },
]);
/** The round's lines take comments (parity list #5), on the file as the conversation names it. */
const changeReview = computed(() => (props.change && props.sessionId ? { sessionId: props.sessionId, path: props.change.path, turnId: props.change.recorded ? props.change.round : undefined } : null));
/** "还原这个文件" (parity list #5): the file back to before the round, once per opening of the round's change. */
const revertedChange = ref<string | null>(null);
const canRevert = computed(() => !!props.change?.recorded && !props.change.undone && !!props.sessionId && !roomReadOnly.value && revertedChange.value !== props.change.key);
async function revertToRound() {
  const change = props.change;
  if (!change?.recorded || change.undone || !props.sessionId) return;
  const done = await revertFile({
    sessionId: props.sessionId,
    userId: change.round,
    path: change.path,
    ask: change.ask,
  }, t);
  if (!done) return;
  revertedChange.value = change.key;
  // What is there now: the file as it was, read again (the workspace tick above).
  changeMode.value = "whole";
}
/** Everything else that can be done with the file, behind one button. */
const sourceVisible = computed(() => content.value && kind.value === "text" && !editing.value && !officeEditing.value && !showingChange.value && !(hasPreview.value && mdPreview.value));
const documentSource = computed(() => !!props.backClose && !!sourceVisible.value);
const htmlActions = computed(() => isHTML.value && sourceVisible.value);
const documentLines = computed(() => documentSource.value && content.value ? previewLineCount(content.value) : undefined);
const moreItems = computed<PgMenuEntry[]>(() => [
  ...(htmlActions.value ? [{ key: "open-browser", label: t("filePreview.htmlOpenBrowser"), icon: Monitor, disabled: !props.sessionId || pathInvalidated.value || htmlBrowserLoading.value }] : []),
  ...(documentSource.value && canFormatJson.value ? [{ key: "format-json", label: t("filePreview.formatJson"), disabled: saving.value }] : []),
  ...(canEdit.value && !editing.value ? [{ key: "edit", label: t("files.edit"), icon: Edit }] : []),
  { key: "copy", label: t("files.copyPath"), icon: Copy },
  // The original bytes: a text preview is served decoded and possibly cut
  // short, so this is the only way to the file itself.
  ...((content.value || supportsOfficeEditing.value) ? [{ key: "download", label: t("files.download"), icon: Download }] : []),
  // Taking the file back cannot itself be undone: apart, and in red.
  ...(canRevert.value ? [{ separator: true as const }, { key: "revert", label: t("review.revertFile"), icon: Undo, danger: true }] : []),
]);
async function onMore(key: string) {
  if (key === "open-browser") await openHTMLBrowser();
  else if (key === "format-json") await formatJson();
  else if (key === "revert") void revertToRound();
  else if (key === "edit") startEdit();
  else if (key === "copy") toast((await copyPath()) ? t("files.pathCopied") : t("files.copyFailed"), (copied.value ? undefined : { tone: "error" }));
  else if (key === "download") {
    const link = document.createElement("a");
    link.href = fileDownloadURL(props.path);
    link.download = baseName.value;
    document.body.append(link);
    link.click();
    link.remove();
  }
}
/** "今天 18:05 修改": when the file last changed, the way the tree says times. */
const modifiedText = computed(() => {
  const ms = content.value?.mtime_ms;
  return ms ? spaced(t("files.modified", { time: formatRelativeTime(ms, Date.now(), locale.value, { year: "always" }) }), locale.value) : "";
});

const canEdit = computed(() => kind.value === "text" && content.value && !content.value.truncated && !pathInvalidated.value && !workspaceMutationPending(props.path) && !roomReadOnly.value);
const canFormatJson = computed(() => ext.value === "json" && canEdit.value && !editing.value && !showingChange.value);

// Which editor a draft opens in is settled by the file as read, not by the
// growing draft: a file never switches editors under the caret.
const fit = computed(() => content.value?.text === undefined ? null : editorFit(content.value.text, content.value.size));
const useCodeEditor = computed(() => fit.value?.editor === "code" && !codeEditorFailed.value);
const editorLineBreak = computed(() => fit.value?.editor === "code" ? fit.value.lineBreak : undefined);
const plainEditorNote = computed(() => fit.value?.editor === "plain" ? t(`sourceEditor.${fit.value.reason}`) : codeEditorFailed.value ? t("sourceEditor.unavailable") : "");
const editorLabel = computed(() => t("sourceEditor.label", { name: baseName.value }));

function startEdit() {
  if (!canEdit.value || saving.value) return;
  draft.value = content.value?.text ?? "";
  conflict.value = false; onDisk.value = null; theirsOpen.value = false;
  saveError.value = "";
  editing.value = true;
}

function save(force = false) {
  return saveText(draft.value, force);
}

async function formatJson() {
  const base = content.value;
  if (!canFormatJson.value || saving.value || base?.text === undefined) return;
  const source = base.text;

  let formatted: string;
  try {
    // The preview can contain replacement characters if decoding lost bytes.
    if (new TextEncoder().encode(source).length !== base.size) throw new SyntaxError();
    formatted = formatWorkspaceJson(source);
  } catch (error) {
    toast(t(error instanceof RangeError ? "filePreview.formatJsonTooLarge" : "filePreview.invalidJson"), { tone: "error" });
    return;
  }
  await saveText(formatted);
}

async function saveText(text: string, force = false) {
  if (pathInvalidated.value || workspaceMutationPending(props.path)) { saveError.value = t("filePreview.pathChanged"); return; }
  const base = content.value;
  if (!base || saving.value || roomReadOnly.value || conflict.value && !force) return;
  const path = props.path, owner = props.sessionId, version = loadVersion;
  const current = () => version === loadVersion && path === props.path && owner === props.sessionId;
  const fromEditor = editing.value;
  saving.value = true;
  saveError.value = "";
  try {
    const res = await api.saveFile(path, text, base.mtime_ms ?? 0, force);
    if (!current()) return;
    clearHTMLRequests();
    content.value = { ...base, text, size: res.size, mtime_ms: res.mtime_ms };
    editing.value = false;
    conflict.value = false; onDisk.value = null; theirsOpen.value = false;
    savedOk.value = true;
    emit("saved");
    window.setTimeout(() => (savedOk.value = false), 1500);
  } catch (error) {
    if (!current()) return;
    const stale = (error as { status?: number } | null)?.status === 409;
    const message = error instanceof Error ? error.message : String(error);
    if (fromEditor) {
      if (stale) {
        changedOnDisk();
        void api.fileContent(path).then(latest => { if (current() && conflict.value) onDisk.value = { text: latest.text, mtime: latest.mtime_ms }; }).catch(() => undefined);
      } else saveError.value = message;
    } else {
      if (stale) refreshAfterEdit = true;
      toast(stale ? t("filePreview.conflict") : message, { tone: "error" });
    }
  } finally {
    saving.value = false;
  }
}

// discard reloads from disk: the user picked the file's version over theirs.
async function discard() {
  editing.value = false;
  conflict.value = false; onDisk.value = null; theirsOpen.value = false;
  await load();
}
</script>

<template>
  <div class="preview" :class="{ 'tab-document': backClose }">
    <!-- The second row of the panel's head (ui-details 25), 40 high: back,
         where the file is from the workspace's own name, how it is shown,
         and the rest of what can be done with it behind one button. -->
    <div v-if="!officeEditing" class="bar">
      <PgIconButton v-if="!backClose" class="back" :size="28" :label="t('files.backToList')" @click="back"><ChevronLeft /></PgIconButton>
      <span class="path" v-tip="displayPath" data-testid="file-path">
        <span v-if="pathParts.folder" class="path-folder">{{ pathParts.folder }}</span>
        <span v-if="pathParts.folder" class="path-sep" aria-hidden="true">/</span>
        <span class="path-name">{{ pathParts.name }}</span>
      </span>
      <span v-if="savedOk" class="saved" role="status">{{ t("filePreview.saved") }}</span>
      <PgSegmented v-if="change && !editing" v-model="changeMode" class="modes" size="sm" :options="changeModes" :label="t('files.viewChangeOrWhole')" data-testid="file-change-mode" />
      <PgSegmented v-if="content && !editing && kind === 'text' && hasPreview && !showingChange" v-model="viewMode" class="modes" size="sm" :options="viewModes" :label="t('files.viewAs')" data-testid="file-view-mode" />
      <PgButton v-if="htmlActions" class="html-preview-action" size="sm" data-testid="html-open-current-browser"
        v-tip="t('filePreview.htmlOpenCurrentBrowser')" :aria-label="t('filePreview.htmlOpenCurrentBrowser')"
        :loading="htmlCurrentBrowserLoading" :disabled="!sessionId || pathInvalidated" @click="openCurrentHTMLBrowser">
        <template #icon><Monitor /></template>{{ t('filePreview.preview') }}
      </PgButton>
      <BlockCopy v-if="documentSource" :content="() => content?.text ?? ''" :label="t('contentBlock.copyCode')" />
      <PgMenu :items="moreItems" :label="t('files.fileActions')" placement="bottom-end" @select="onMore">
        <template #trigger="{ props: bind }">
          <PgIconButton v-bind="bind" :size="28" :label="t('files.fileActions')" data-testid="file-more"><More /></PgIconButton>
        </template>
      </PgMenu>
    </div>

    <p v-if="officeEditing && officeNotice" class="note office-notice" role="status">{{ officeNotice }}</p>
    <OfficeEditor v-if="officeEditing && officeBinding" :key="`${officeBinding.path}:${officeBinding.mode}`" ref="officeEditor" :path="officeBinding.path" :conversation-id="officeBinding.conversationId" :current-conversation-id="sessionId || undefined" :office-session-id="officeBinding.id" :initial-open="officeClaim?.claim" :initial-instance-id="officeClaim?.instanceId" :immersive="immersive" :view-only="officeBinding.mode === 'view'" @preview="showPreview" @closed="endOffice" @closed-previous="officeClosedPrevious" @saved="officeSaved" @status="officeStatus" @open-failed="officeOpenFailed" @view-saved="viewSavedOffice" @focus-existing="officeFocusExisting" @reference="emit('officeReference', $event)">
      <template #document-details>
        <code class="office-detail-path">{{ displayPath }}</code>
        <div class="office-detail-actions">
          <button v-if="officeBinding.mode === 'view'" type="button" class="ghost" :disabled="officeModeChanging || !officeEditor" :aria-busy="officeModeChanging" @click="enableOfficeEdit"><el-icon><Edit /></el-icon>{{ t('officeEditor.edit') }}</button>
          <button type="button" class="ghost" v-tip="t('filePreview.copyPath')" @click="copyPath"><el-icon><Check v-if="copied" /><Copy v-else /></el-icon>{{ t('filePreview.copyPath') }}</button>
          <button type="button" class="ghost" v-tip="backClose ? t('common.close') : t('filePreview.back')" @click="back"><el-icon><Close v-if="backClose" /><ChevronLeft v-else /></el-icon>{{ backClose ? t('common.close') : t('filePreview.back') }}</button>
        </div>
      </template>
    </OfficeEditor>

    <OfficeAccessPanel v-if="readOnlyOffice && !officeEditing && sessionId" :path="path" :conversation-id="sessionId" @edit="editSavedOffice" @claimed="installOfficeClaim" @refresh="load" @open-copy="emit('openCopy', $event)" />

    <template v-else-if="showingChange && change">
      <div class="body change-body" data-testid="file-change">
        <template v-if="change.recorded">
          <p v-if="diffFailed" class="note" role="alert">{{ t("turnResults.reviewLoadFailed") }} <PgButton size="sm" @click="diffRetry++">{{ t("files.retry") }}</PgButton></p>
          <p v-else-if="!frozenDiff" class="note" role="status">{{ t("common.loading") }}</p>
          <ChangeDiff v-else-if="frozenLines.length" :lines="frozenLines" :path="path" :label="t('files.diffOf', { name: baseName })" :review="changeReview" />
          <p v-else-if="frozenDiff.binary" class="note">{{ t("projectGit.binary") }}</p>
          <p v-else-if="!frozenDiff.truncated" class="note">{{ t("projectGit.noDiff") }}</p>
          <p v-if="frozenDiff?.truncated" class="note">{{ t("projectGit.truncated") }}</p>
        </template>
        <template v-else>
          <ChangeDiff v-for="(lines, index) in change.chunks" :key="index" :lines="lines" :path="path" :label="t('files.diffOf', { name: baseName })" :review="changeReview" />
        </template>
      </div>
      <ReviewSubmitBar :session-id="sessionId" :turn-id="change.recorded ? change.round : undefined" />
    </template>
    <div v-else-if="failed" class="note" :class="{ bad: !isFolder }" :role="isFolder ? 'status' : 'alert'">
      {{ failed }}
      <button v-if="isFolder" type="button" class="ghost" data-testid="preview-open-folder" @click="emit('openFolder', path)">{{ t('filePreview.openInTree') }}</button>
      <button v-if="supportsOfficeEditing" type="button" class="ghost" @click="officeDuplicate ? emit('focusOffice', path) : load()">{{ t(officeDuplicate ? 'officeEditor.openExisting' : 'officeEditor.retry') }}</button>
    </div>
    <div v-else-if="officeChecking" class="note office-checking" role="status" aria-live="polite"><span>{{ officeCheckLabel }}</span><small v-if="officeCheckAttempt > 1">{{ t('officeEditor.startup.retrying', { stage: t('officeEditor.startup.phases.checking'), attempt: officeCheckAttempt, max: 3 }) }}</small></div>
    <div v-else-if="!content" class="note">{{ t("common.loading") }}</div>

    <!-- The user's own draft. Saving checks the file's mtime against the one
         this preview read; a 409 offers override or discard, never a blind
         overwrite. -->
    <template v-if="editing && !officeEditing">
      <!-- Somebody else saved the file while this draft was open (ui-details 57): nothing is written over
           it without asking. What they changed can be looked at first. -->
      <div v-if="conflict" class="conflict" role="alert" data-testid="file-conflict">
        <p class="conflict-text">
          <Warning class="conflict-icon" />
          <span>{{ conflictWords }}</span>
        </p>
        <div class="conflict-acts">
          <PgButton v-if="onDisk?.text !== undefined" size="sm" :aria-expanded="theirsOpen" data-testid="file-conflict-theirs" @click="theirsOpen = !theirsOpen">{{ t(theirsOpen ? "filePreview.hideTheirs" : otherWriter ? "filePreview.seeTheirs" : "filePreview.seeChange") }}</PgButton>
          <PgButton size="sm" danger :disabled="saving" data-testid="file-conflict-mine" @click="save(true)">{{ t(otherWriter ? "filePreview.keepMine" : "filePreview.overwrite") }}</PgButton>
          <PgButton size="sm" variant="text" data-testid="file-conflict-drop" @click="discard">{{ t("filePreview.dropMine") }}</PgButton>
        </div>
        <div v-if="theirs" class="conflict-diff">
          <ChangeDiff v-if="theirs.length" :lines="theirs" :path="path" :label="t('files.diffOf', { name: baseName })" />
          <p v-else class="conflict-same">{{ t("filePreview.sameOnDisk") }}</p>
        </div>
      </div>
      <div v-if="saveError" class="note bad">{{ saveError }}</div>
      <CodeEditor v-if="useCodeEditor" v-model="draft" :path="path" :label="editorLabel" :line-break="editorLineBreak" :base="baseText" @save="save(false)" />
      <template v-else>
        <p v-if="plainEditorNote" class="note editor-note" role="status">{{ plainEditorNote }}</p>
        <textarea v-model="draft" class="editor" spellcheck="false" :aria-label="editorLabel" @keydown.meta.s.prevent="save(false)" @keydown.ctrl.s.prevent="save(false)" />
      </template>
      <div class="editbar">
        <button class="act primary" :disabled="saving || conflict || pathInvalidated" @click="save(false)">
          {{ saving ? t("filePreview.saving") : t("common.save") }}
        </button>
        <button class="act" @click="discard">{{ t("common.cancel") }}</button>
      </div>
    </template>

    <template v-else-if="content && !officeEditing">
      <div v-if="isHTML && htmlError" class="note bad html-error" role="alert">
        <span>{{ t('filePreview.renderFailed') }}{{ htmlError }}</span>
      </div>

      <div v-if="citation || hasLineTarget" class="citation-note" role="status">
        <span>{{ t("citationFile.currentFile") }}</span>
        <span v-if="selectedRange" class="citation-location">
          {{ selectedRange.lineStart === selectedRange.lineEnd
            ? t("citationFile.line", { line: selectedRange.lineStart })
            : t("citationFile.lines", { start: selectedRange.lineStart, end: selectedRange.lineEnd }) }}
        </span>
        <span v-else-if="lineSelection.status === 'unavailable'" class="citation-warning">
          {{ t(`citationFile.${lineSelection.reason}`) }}
        </span>
      </div>

      <!-- The round's change to the file, step by step, before the file itself. -->
      <div ref="body" class="body" :class="{ 'document-source': documentSource }">
        <div v-if="kind === 'image'" class="image-wrap">
          <img :src="fileRawURL(path)" :alt="path" />
        </div>
        <div v-else-if="kind === 'audio'" class="media-wrap">
          <audio :key="`${path}:${mediaNonce}`" controls preload="metadata" :src="fileRawURL(path)" :aria-label="t('filePreview.audioLabel', { name: baseName })" @loadedmetadata="mediaMetadata" @error="mediaFailed" />
        </div>
        <div v-else-if="kind === 'video'" class="media-wrap">
          <video :key="`${path}:${mediaNonce}`" controls playsinline preload="metadata" :src="fileRawURL(path)" :aria-label="t('filePreview.videoLabel', { name: baseName })" @loadedmetadata="mediaMetadata" @error="mediaFailed" />
        </div>
        <div v-if="(kind === 'audio' || kind === 'video') && (mediaLoading || mediaDuration)" class="media-meta" role="status">
          <span v-if="mediaLoading">{{ t('filePreview.rendering') }}</span>
          <span v-else>{{ t('filePreview.duration', { time: mediaDurationLabel }) }}</span>
        </div>
        <!-- The browser's own PDF viewer, through the sandboxed raw endpoint —
             search, zoom and pagination for free, no plugin of ours. -->
        <div v-else-if="kind === 'pdf'" class="pdf-wrap">
          <p v-if="pdfLoading" class="media-loading" role="status">{{ t('filePreview.rendering') }}</p>
          <p v-if="pdfError" class="media-error" role="alert">{{ pdfError }} <button type="button" @click="retryPDF">{{ t('filePreview.retry') }}</button></p>
          <iframe :key="`${path}:${pdfNonce}`" class="pdf-frame" :src="fileRawURL(path)" :title="path" referrerpolicy="no-referrer" @load="pdfLoaded" @error="pdfFailed" />
          <div class="media-fallback">
            <span>{{ t('filePreview.pdfFallback') }}</span>
            <a :href="fileRawURL(path)" target="_blank" rel="noopener noreferrer">{{ t('filePreview.openRaw') }}</a>
            <a :href="fileDownloadURL(path)" :download="baseName">{{ t('filePreview.download') }}</a>
          </div>
        </div>
        <p v-if="mediaError" class="media-error" role="alert">{{ mediaError }} <button type="button" @click="retryMedia">{{ t('filePreview.retry') }}</button> <a :href="fileDownloadURL(path)" :download="baseName">{{ t('filePreview.download') }}</a></p>
        <!-- xlsx/xlsm: the spreadsheet component — a real grid with sheet
             tabs, not a flattened table. -->
        <div v-else-if="kind === 'sheet'" class="sheet-wrap">
          <div v-if="renderError" class="note bad">{{ renderError }}</div>
          <div v-else-if="!sheetBytes" class="note">{{ t("filePreview.rendering") }}</div>
          <VueOfficeExcel v-else :src="sheetBytes" class="sheet-view" @error="sheetFailed" />
        </div>
        <!-- docx: the server's markdown conversion. A refusal (old binary
             formats, a broken zip) is stated in the endpoint's own words with
             the download button one row up as the way out. -->
        <template v-else-if="kind === 'office'">
          <div v-if="renderError" class="note bad">{{ renderError }}</div>
          <div v-else-if="!rendered" class="note">{{ t("filePreview.rendering") }}</div>
          <MarkdownView v-else class="md" :source="rendered.text" />
        </template>
        <!-- A file this panel cannot show: say so, say what it is, and give
             the one way to open it (ui-details 41). -->
        <div v-else-if="kind === 'binary'" class="no-preview" data-testid="file-no-preview">
          <span class="no-preview-sign" aria-hidden="true"><el-icon><Document /></el-icon></span>
          <h3>{{ t("files.noPreviewTitle") }}</h3>
          <p>{{ baseName }}<template v-if="content.size"> · {{ formatSize(content.size) }}</template></p>
          <p>{{ t("files.noPreviewBody") }}</p>
          <a class="no-preview-download" :href="fileDownloadURL(path)" :download="baseName">{{ t("files.download") }}</a>
        </div>
        <MarkdownView
          v-else-if="isMd && mdPreview"
          class="md"
          :source="content.text ?? ''"
        />
        <MermaidDiagram
          v-else-if="isMermaid && mdPreview"
          class="md"
          :source="content.text ?? ''"
        />
        <CodeBlock
          v-else-if="kind === 'text'"
          :code="content.text ?? ''"
          :lang="ext"
          :highlight-source="sourceHighlighter"
          line-numbers
          :plain="documentSource"
          :uncollapsed="hasLineTarget || documentSource"
          :preserve-trailing-line="preservePreviewTrailingLine(content)"
          :highlight-start="selectedRange?.lineStart"
          :highlight-end="selectedRange?.lineEnd"
          :collapsed-height="520"
          :expanded-height="100000"
        >
          <template v-if="canFormatJson" #actions>
            <PgButton variant="text" size="sm" :loading="saving" data-testid="file-format-json" @click="formatJson">
              {{ t(saving ? 'filePreview.saving' : 'filePreview.formatJson') }}
            </PgButton>
          </template>
        </CodeBlock>
      </div>
      <!-- One small line under the file (ui-details 25): how big it is and
           when it last changed, and anything about how much of it is shown. -->
      <footer class="meta" data-testid="file-meta">
        <template v-if="documentLines !== undefined">
          <span v-if="ext" class="source-language">{{ ext }}</span>
          <span>{{ t('codeBlock.lineCount', { n: documentLines }) }}</span>
          <span aria-hidden="true">·</span>
        </template>
        <span>{{ formatSize(content.size) }}</span>
        <template v-if="content.mtime_ms">
          <span aria-hidden="true">·</span>
          <span v-tip="formatMoment(content.mtime_ms)">{{ modifiedText }}</span>
        </template>
        <template v-if="fileTypeLabel">
          <span aria-hidden="true">·</span>
          <span>{{ fileTypeLabel }}</span>
        </template>
        <span v-if="content.truncated" class="warn">
          {{ content.truncated_by === "lines" ? t("filePreview.truncatedLines") : t("filePreview.truncatedSize") }}
        </span>
        <span v-if="rendered?.truncated" class="warn">{{ t("filePreview.renderTruncated") }}</span>
      </footer>
    </template>
  </div>
</template>

<style scoped lang="scss">
.preview {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}
.office-notice { margin: 0; font-size: var(--pg-font-note); }
.office-checking { display: flex; flex-direction: column; gap: 6px; }.office-checking small { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); }
.office-detail-path { display: block; overflow-wrap: anywhere; font-size: var(--pg-font-note); color: var(--el-text-color-regular); }
.office-detail-actions { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.html-preview-action { flex: none; }
.tab-document .bar { min-height: 40px; height: auto; padding: 4px 10px 4px 14px; gap: 5px; }
.source-language { text-transform: uppercase; }
.html-error { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin: 0; }

/* The second row of the panel's head (ui-details 25): 40 high, six between
   its parts, the back button six from the edge. */
.bar {
  display: flex;
  flex: none;
  align-items: center;
  gap: 6px;
  height: 40px;
  box-sizing: border-box;
  padding: 0 8px 0 6px;
  border-bottom: 1px solid var(--el-border-color-extra-light);
}
/* Its icon buttons are in the quiet ink until pointed at, as the row above's are. */
.bar :deep(.pg-iconbtn:not(:hover, .is-active)) { color: var(--el-text-color-secondary); }

/* Where the file is, from the workspace's own name. The folders give way
   first when the row is narrow; the file's name is the last thing to be cut. */
.path {
  display: flex;
  flex: 1 1 auto;
  align-items: baseline;
  gap: 6px;
  min-width: 0;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  white-space: nowrap;
}
.path-folder {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  color: var(--el-text-color-secondary);
  text-overflow: ellipsis;
}
.path-sep {
  flex: none;
  color: var(--el-text-color-secondary);
}
.path-name {
  flex: 0 1 auto;
  min-width: 48px;
  overflow: hidden;
  color: var(--el-text-color-primary);
  font-weight: 500;
  text-overflow: ellipsis;
}
/* 预览 / 源码, the small kind: in a bar it sits on the lighter fill, and the
   one not chosen is in the quiet ink (board 25, as the top bar's). */
.modes {
  flex: none;
  background: var(--el-fill-color-light);
}
.modes :deep(.pg-seg__item:not(.is-on, :hover, :disabled)) { color: var(--el-text-color-secondary); }

.ghost {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  border: 0;
  background: transparent;
  padding: 4px;
  border-radius: 4px;
  font-size: 0.75rem;
  color: var(--el-text-color-secondary);
  cursor: pointer;
  flex: 0 0 auto;
  text-decoration: none; /* the download affordance is an <a>, not a button */

  &:hover {
    background: var(--el-fill-color);
  }
}

/* One small line under the file: its size and when it last changed. 28 high;
   a warning that does not fit wraps under it. */
.meta {
  display: flex;
  flex: none;
  flex-wrap: wrap;
  align-items: center;
  gap: 0 6px;
  min-height: 28px;
  box-sizing: border-box;
  padding: 4px 14px;
  border-top: 1px solid var(--el-border-color-extra-light);
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);

  .warn {
    margin-left: 6px;
    color: var(--pg-warning-text);
  }
}

.citation-note {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 10px;
  padding: 7px 10px;
  border-bottom: 1px solid var(--el-border-color-lighter);
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: 1.6;
}

.citation-location {
  color: var(--pg-accent-text);
}

.citation-warning {
  color: var(--pg-warning-text);
}

.body {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: 8px;
}
.body.document-source {
  padding: 0;
  background: var(--el-bg-color);
  :deep(.code-block > .body) { overflow: visible; }
  :deep(.code-block) { overflow: visible; }
}

/* A round's change: each step's difference in a frame, eight apart, as the changes tab draws them. */
.change-body {
  display: flex;
  flex-direction: column;
  gap: 8px;

  :deep(.change-diff) {
    flex: none;
    overflow: hidden;
    border: 1px solid var(--el-border-color-lighter);
    border-radius: var(--pg-radius-control);
  }
}

/* Said in the panel itself, sixteen in — not on a card (board 41). */
.no-preview {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  /* Sixteen from the panel's edges: the body around it has eight of its own. */
  padding: 8px;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);

  h3 { margin: 10px 0 4px; color: var(--el-text-color-primary); font-size: var(--pg-font-ui); font-weight: 600; line-height: var(--pg-line-ui); }
  p { margin: 0; overflow-wrap: anywhere; }
}
.no-preview-sign {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
  font-size: 1rem;
}
.no-preview-download {
  display: inline-flex;
  align-items: center;
  height: 32px;
  margin-top: 12px;
  padding: 0 12px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
  text-decoration: none;

  &:hover { border-color: var(--el-border-color-hover); background: var(--el-fill-color-lighter); }
}

.note {
  padding: 16px 12px;
  font-size: 0.75rem;
  color: var(--el-text-color-secondary);

  &.bad {
    color: var(--pg-danger-text);
  }
}

.saved {
  font-size: var(--pg-font-note);
  color: var(--pg-success-text);
  flex: 0 0 auto;
}

.editor {
  flex: 1;
  min-height: 0;
  border: 0;
  resize: none;
  padding: 10px 12px;
  font: 0.75rem/1.6 ui-monospace, SFMono-Regular, Menlo, monospace;
  color: var(--el-text-color-primary);
  background: var(--el-bg-color);
  tab-size: 4;
}

/* The app's ring, pulled inside: the box fills the panel, which clips. */
.editor:focus-visible {
  outline-offset: -2px;
}

.editor-note {
  flex: none;
  margin: 8px 10px;
  padding: 6px 10px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
}

.editbar {
  display: flex;
  gap: 8px;
  padding: 8px 10px;
  border-top: 1px solid var(--el-border-color-lighter);
}

.act {
  border: 1px solid var(--el-border-color);
  background: var(--el-bg-color);
  padding: 4px 14px;
  border-radius: var(--pg-radius-tag);
  font-size: 0.75rem;
  color: var(--el-text-color-regular);
  cursor: pointer;

  &.primary {
    background: var(--pg-solid);
    border-color: var(--pg-solid);
    color: var(--pg-on-solid);
  }

  &:disabled {
    opacity: 0.5;
    cursor: default;
  }
}

.conflict {
  flex: none;
  margin: 8px 10px;
  padding: 8px 10px;
  border-radius: var(--pg-radius-control);
  background: var(--el-color-warning-light-9);
  color: var(--pg-warning-text);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.conflict-text {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  margin: 0;
  overflow-wrap: anywhere;
}

.conflict-icon {
  flex: none;
  width: 14px;
  height: 14px;
  margin-top: 2px;
}

.conflict-acts {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 8px;
}

.conflict-diff {
  margin-top: 8px;
  max-height: 16em;
  overflow: auto;
  background: var(--el-bg-color);
  border-radius: var(--pg-radius-tag);
  color: var(--el-text-color-primary);
}

.conflict-same {
  margin: 0;
  padding: 6px 8px;
  color: var(--el-text-color-secondary);
}

.image-wrap {
  display: flex;
  justify-content: center;

  img {
    max-width: 100%;
    border-radius: var(--pg-radius-tag);
  }
}

/* The PDF fills the viewer: its own toolbar (zoom, search, page) replaces
   anything we would draw around it. */
.pdf-wrap {
  display: flex;
  flex-direction: column;
  height: 100%;
}

.pdf-frame {
  flex: 1 1 0;
  border: 0;
  border-radius: var(--pg-radius-tag);
  min-width: 0;
  min-height: 0;
}

.media-wrap {
  display: flex;
  align-items: center;
  justify-content: center;
  height: 100%;
  min-height: 120px;
}
.media-wrap audio { width: 100%; }
.media-wrap video { width: 100%; max-height: 70vh; border-radius: var(--pg-radius-control); background: var(--el-color-black); }
.media-fallback {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 12px;
  padding: 8px 2px 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
}
.media-fallback a, .media-error a { color: var(--pg-accent-text); text-decoration: none; }
.media-fallback a:hover, .media-error a:hover { text-decoration: underline; }
.media-meta, .media-loading { margin: 0; padding: 6px 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); }
.media-error { margin: 8px 0; color: var(--pg-warning-text); font-size: 0.75rem; }
.media-error a { margin-left: 6px; }
.media-error button { margin: 0 6px; padding: 0; border: 0; background: transparent; color: var(--pg-accent-text); cursor: pointer; font: inherit; }
.media-error button:hover { text-decoration: underline; }

/* The spreadsheet component sizes itself to its container, so the chain from
   .body down needs a definite height. */
.sheet-wrap {
  height: 100%;
  display: flex;
  flex-direction: column;
  min-height: 0;
}

.sheet-view {
  flex: 1 1 0;
  min-height: 0;
}

/* A document read in the panel (ui-details 25): 15/26 in the page's ink, 24
   under the bar and 28 in from the sides (the body around it has eight of its
   own). Its title is 20/30 with twelve under it; a list's lines are four
   apart, each behind a quiet "·" at the title's edge, its words eight on. The
   rest follows an answer's rules (AnswerText), a size smaller; tables have
   their borders — the UA stylesheet draws none, and a GFM table would read as
   aligned text without them. */
.md {
  padding: 16px 20px;
  color: var(--el-text-color-primary);
  font-size: 0.9375rem;
  line-height: 1.625rem;

  :deep(.markdown-content > :first-child) { margin-top: 0; }
  :deep(.markdown-content > :last-child) { margin-bottom: 0; }

  :deep(:is(h1, h2, h3, h4, h5, h6)) {
    margin: 24px 0 12px;
    font-size: 0.9375rem;
    font-weight: 600;
    line-height: 1.625rem;
  }
  /* Sized by the level that was written: the tag, or the class MarkdownView
     keeps it in when it shifts the levels (headingBase). */
  :deep(:is(h1, h2)) { font-size: 1.25rem; line-height: 1.875rem; }
  :deep(h3) { font-size: 1.0625rem; line-height: 1.625rem; }
  :deep(:is(.md-h1, .md-h2)) { font-size: 1.25rem; line-height: 1.875rem; }
  :deep(.md-h3) { font-size: 1.0625rem; line-height: 1.625rem; }
  :deep(:is(.md-h4, .md-h5, .md-h6)) { font-size: 0.9375rem; line-height: 1.625rem; }
  :deep(:is(h1, h2, h3, h4, h5, h6) + *) { margin-top: 0; }
  :deep(:is(strong, b)) { font-weight: 600; }

  :deep(p) {
    margin: 12px 0;
  }

  :deep(ul),
  :deep(ol) {
    margin: 12px 0;
    padding-left: 0;
  }
  :deep(ul) { list-style: none; }
  :deep(ul > li:not(.task-list-item)) {
    position: relative;
    padding-left: 12px;
  }
  :deep(ul > li:not(.task-list-item)::before) {
    content: "·";
    position: absolute;
    left: 0;
    color: var(--el-text-color-secondary);
  }
  :deep(ol) { padding-left: 20px; }
  :deep(ol > li) { padding-left: 8px; }
  :deep(li::marker) {
    color: var(--el-text-color-secondary);
    font-variant-numeric: tabular-nums;
  }
  :deep(li) { margin: 4px 0; }
  :deep(li > p),
  :deep(li > ul),
  :deep(li > ol) { margin: 4px 0; }

  :deep(pre) {
    background: var(--el-fill-color-light);
    padding: 8px 10px;
    border-radius: var(--pg-radius-tag);
    overflow-x: auto;
    font: 0.75rem/1.55 ui-monospace, monospace;
  }

  :deep(code) {
    font-family: ui-monospace, monospace;
    font-size: 0.92em;
  }

  :deep(table) {
    border-collapse: collapse;
    margin: 0.5em 0;
    font-size: 0.8125rem;
    display: block;
    width: max-content;
    max-width: 100%;
    overflow-x: auto;
  }

  :deep(th),
  :deep(td) {
    border: 1px solid var(--el-border-color);
    padding: 4px 10px;
    text-align: left;
  }

  :deep(th) {
    background: var(--el-fill-color-light);
  }
}
</style>
