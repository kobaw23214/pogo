<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { scrollMotion } from "@/agent/reducedMotion";
import { vToolbar } from "@/a11y/toolbar";
import { announce } from "@/agent/announcer";
import { focusInto } from "@/a11y/regions";
import { rovingIndex, rovingMove } from "./base/roving";
import { computed, defineAsyncComponent, inject, nextTick, onBeforeUnmount, onMounted, provide, ref, useId, watch } from "vue";
import { agentWorkflowCanvasSize, isAgentWorkflowWorkspace } from "@/agent/agentWorkflowWorkspace";
import { agentWorkflowRunStatusKey, useAgentWorkflowRunStatus } from "@/agent/useAgentWorkflowRunStatus";
import { useI18n } from "vue-i18n";
import { MOTION_EASE, MOTION_MID_MS, MOTION_SLOW_MS } from "@/agent/motionTokens";
import { DOCK_DEFAULT_SHARE, DOCK_RAIL_WIDTH, PHONE_MAX, clampDockWidth, dockResizeBounds, dockKeyMove, dockOverlays, dockPixels, dockShareKey, readDockShare, shareOf } from "@/agent/dockWidth";
import { ChevronLeft, ChevronRight, Close, FullScreen, Lightning, List, Plus, Server, Workflow } from "@/components/icons/lineIcons";
import { Icon } from "@iconify/vue/offline";
import type { InformationEntry } from "@/api/information";
import CommandTokenIcon from "./CommandTokenIcon.vue";
import type { ShortcutSnapshot } from "@/api/shortcuts";
import SubagentSheet from "./SubagentSheet.vue";
import type { AgentWorkflowLocation } from "@/agent/agentWorkflowNavigation";
// The sheets are chunks of their own. The dock mounts a sheet when it is first
// opened (mountedSheets, mountedTabs below), so that is also when its code is
// fetched: a conversation that never opens the workflow editor never
// downloads the canvas and the code editor that come with it. SubagentSheet
// stays a plain import — the conversation itself renders it.
const FilesPanel = defineAsyncComponent(() => import("./FilesPanel.vue"));
const FilePreview = defineAsyncComponent(() => import("./FilePreview.vue"));
const SkillDocumentPreview = defineAsyncComponent(() => import("./SkillDocumentPreview.vue"));
const HTMLBrowserPane = defineAsyncComponent(() => import("./HTMLBrowserPane.vue"));
const WebServicePane = defineAsyncComponent(() => import("./WebServicePane.vue"));
const WorkspacePreviewPane = defineAsyncComponent(() => import("./web-services/WorkspacePreviewPane.vue"));
const ShellPanel = defineAsyncComponent(() => import("./ShellPanel.vue"));
const ShortcutWorkspace = defineAsyncComponent(() => import("./ShortcutWorkspace.vue"));
const SkillsPanel = defineAsyncComponent(() => import("./SkillsPanel.vue"));
const SentinelSheet = defineAsyncComponent(() => import("./SentinelSheet.vue"));
const TaskSheet = defineAsyncComponent(() => import("./TaskSheet.vue"));
const AgentWorkflowSheet = defineAsyncComponent(() => import("./AgentWorkflowSheet.vue"));
const WebServicesSheet = defineAsyncComponent(() => import("./web-services/WebServicesSheet.vue"));
const BrowserPane = defineAsyncComponent(() => import("./BrowserPane.vue"));
import { resolveTab, type DockTab } from "./dockSheets";
import { PgBreathingDot } from "./base";
import { askAgentKey, webServicesPanelKey } from "./web-services/panelKey";
import { browserFavicon } from "@/agent/browserFavicon";
import { fileIcon, terminalIcon, workspaceIcon, sessionIcon } from "./fileIcons";
import { LINE_SHAPE_MARKUP } from "./icons/stroke";
import type { PanelInfo } from "@/api/types";
import type { OfficeReferenceSnapshot } from "@/api/types";
import { diffOf, type SubagentSession, type TimelineItem } from "@/agent/timeline";
import { collectRounds, type FileChangeView } from "@/agent/roundChanges";
import { workspaceRootName } from "@/agent/fileRows";
import { parseDisplayDiff } from "@/agent/displayDiff";
import { officeApi, officeViewMounted, observeOfficeOpen, type OfficeSession } from "@/agent/officeTransport";
import type { OfficeRevealRequest, OfficeViewContext } from "@/agent/officeImmersion";
import { attachmentWorkspacePath, sameWorkspaceFile, workspaceFilePath } from "@/agent/officeFiles";
import { workspaceRelativePath } from "@/agent/workspaceReference";
import { workspaceFileNavigationKey } from "@/agent/workspaceFileNavigation";

const { t } = useI18n();
const hubId = useId();
const previewToolbarId = `preview-toolbar-${hubId}`;
const tabDomId = (id: string) => `hub-tab-${hubId}-${encodeURIComponent(id)}`;

// The dock is a sheet container docked on the right at full height, the
// conversation on its left — the split workflow and shortcut sheets set.
// A slim rail is always visible and switches sheets; clicking the active icon
// collapses the dock. Files, the hub, shortcuts and background tasks stay at
// the top; the skills-and-tools catalog has its own entry at the bottom.
//
// The hub is a browser-style tab strip: the shell and every -web-panel are
// pinned tabs, and each subagent anchor opened from the conversation adds a
// closable one. A strip, not a dropdown, because the tabs are peers and the
// strip is the control that shows all of them — which one is up, which are
// still running — at a glance.
const props = defineProps<{
  active: string | null;
  /**
   * Phone-wide (board 13) the rail is not at the edge: its buttons are drawn
   * where the page says — the session drawer, or in assistant mode the sheet
   * its session strip opens — and the closed dock takes no room. A selector
   * for the place; nothing for the rail at the edge.
   */
  railTarget?: string | null;
  /** The session sidebar, when the workbench has one. */
  sidebarElement?: HTMLElement | null;
  /** The hub's whole strip: every open sheet, shell and browser tabs included. */
  tabs: DockTab[];
  /** Registered -web-panels — the seeds of a browser tab's start-page card
   * grid. Restored panel tabs still validate against this set. */
  panels: PanelInfo[];
  /** Which tab is showing. Null falls back to the first tab — see resolveTab. */
  activeTab: string | null;
  /** Progress for this parent only. Keep it out of persisted tab records. */
  liveTabs: Record<string, SubagentSession>;
  /** Hash route to open the active panel tab at, e.g. "#/clusters". */
  at?: string | null;
  /** Hub fills the whole post-sidebar area; only honoured while the hub is open. */
  maximized: boolean;
  /** Layout-only expansion; all existing pane instances remain in place. */
  immersive?: boolean;
  fullscreen?: boolean;
  fullscreenAvailable?: boolean;
  items: TimelineItem[];
  workspace?: string;
  /** The Agent whose page this is, by name: its own folder goes by it in a preview's path (first-use list #20). */
  agentName?: string;
  sessionId: string | null;
  fileRevision?: number;
  browserBusy?: boolean;
  browserClosingTabIds?: readonly string[];
  browserRestoring?: boolean;
  browserRestoreError?: string;
  /** Studio shows the selected session library; installing Skills belongs to management. */
  studioBound?: boolean;
  toolRevision?: number;
  capabilityRevision?: number;
  toolsPending?: boolean;
  agentId?: string;
  workflowSelection?: AgentWorkflowLocation & { sequence: number };
  workflowConversationOpen?: boolean;
  workflowImmersive?: boolean;
  shortcutsDisabled?: boolean;
  informationBusy?: boolean;
  showBackgroundTasks?: boolean;
  backgroundCount?: number;
  /** The page can put a workspace file into the message being written: the
   *  file panel then offers 引用到输入框 and says so with referenceFile. */
  referenceableFiles?: boolean;
}>();

// In a preview's path the Agent's own folder goes by the Agent's name, not by
// its id (first-use list #20 of 11-15); any other internal folder reads as
// "工作区" (the preview's own fallback).
const workspaceName = computed(() => workspaceRootName(props.workspace ?? "", props.agentId ?? "", props.agentName ?? ""));

// A file opened from a round's file card shows that round's change to it
// first (first-use list #18 of 11-15): its steps' differences, from the
// conversation's own record of the round. A file the round made is shown whole.
const rounds = computed(() => collectRounds(props.items));
const fileNavigation = inject(workspaceFileNavigationKey, null);
function reviewPath(path: string): string | null {
  if (path.startsWith("/")) {
    const scope = fileNavigation?.scope();
    return scope && scope.conversationId === props.sessionId ? workspaceRelativePath(path, scope.cwd) : null;
  }
  const rootPath = attachmentWorkspacePath(props.workspace, path);
  return workspaceRelativePath(rootPath, props.workspace ?? "");
}
function subagentSession(tab: DockTab) {
  if (!tab.parentSession || tab.parentSession !== props.sessionId) return undefined;
  const child = props.liveTabs[tab.id];
  if (tab.agentId && child?.agentId && child.agentId !== tab.agentId) return undefined;
  return child;
}
function roundChange(tab: DockTab): FileChangeView | null {
  if (!tab.round || !tab.path) return null;
  const round = rounds.value.find(round => round.userId === tab.round);
  if (!round) return null;
  const target = reviewPath(tab.path);
  if (!target) return null;
  const file = round.files.find(file => reviewPath(file.path) === target);
  if (!file || file.status !== "modified") return null;
  const chunks = file.calls.map((call) => diffOf(call.result?.details)).filter((d): d is NonNullable<typeof d> => !!d?.diff).map((d) => parseDisplayDiff(d.diff)).filter((lines) => lines.length);
  if (!chunks.length) return null;
  return {
    chunks, added: file.added, removed: file.removed, key: `${tab.round}#${tab.roundVersion ?? 0}`,
    path: target, round: tab.round, ask: round.latest ? "" : round.ask || "…",
    recorded: !!round.recordedCount,
    undone: round.undone,
  };
}

// "后台任务，2 个在运行": the count is said, not only drawn (board 08).
const tasksLabel = computed(() => props.backgroundCount ? t("bashPanel.activeCount", { n: props.backgroundCount }, props.backgroundCount) : t("bashPanel.title"));

const workflowRunStatus = useAgentWorkflowRunStatus(() => ({ agentId: props.agentId, revision: props.toolRevision }));
provide(agentWorkflowRunStatusKey, workflowRunStatus);
const workflowRailState = computed(() => {
  const { active, waiting, running, queued, cancelling } = workflowRunStatus.counts.value;
  const parts: string[] = [];
  if (waiting) parts.push(t("uiCoverage.workflow.awaitingCount", { count: waiting }));
  if (running) parts.push(t("uiCoverage.workflow.runningCount", { count: running }));
  if (queued) parts.push(t("uiCoverage.workflow.queuedCount", { count: queued }));
  if (cancelling) parts.push(t("uiCoverage.workflow.cancellingCount", { count: cancelling }));
  const stale = workflowRunStatus.stale.value;
  const suffix = stale ? t("uiCoverage.workflow.staleActivity")
    : workflowRunStatus.connection.value === "loading" ? t("uiCoverage.workflow.checkingStatus") : "";
  return {
    kind: stale ? "stale" : waiting ? "waiting" : running ? "running" : cancelling ? "cancelling" : queued ? "queued" : "idle",
    label: [t("agentWorkflow.title"), ...parts, suffix].filter(Boolean).join(" · "),
    badge: stale ? "?" : active > 99 ? "99+" : String(active),
    show: active > 0 || stale,
  };
});
// The rail button carries the whole state in its name. Said aloud only when
// more workflows start waiting for the person, and at once (ui-details 46);
// fetching, running and queued are read on the button, and what was already
// waiting when the status first came in is not news.
watch(() => (workflowRunStatus.snapshot.value ? workflowRunStatus.counts.value.waiting : null), (waiting, before) => {
  if (waiting !== null && before != null && waiting > before) {
    announce([t("agentWorkflow.title"), t("uiCoverage.workflow.awaitingCount", { count: waiting })].join(" · "), { now: true });
  }
});

// The Web services' button (ui-details 50): what waits for the person is a
// number at the corner, before the dot for what is building or starting, before
// the red one for what failed. The marks are for the eye; its name says the same.
const webPanel = inject(webServicesPanelKey, null);
const webEntry = computed(() => !!webPanel && (webPanel.support.value === "on" || props.active === "web-services"));
const webParts = computed(() => {
  const marks = webPanel?.marks.value;
  if (!marks) return [];
  return (["running", "busy", "confirm", "failed"] as const).filter(key => marks[key]).map(key => t(`webServicePanel.rail.${key}`, { n: marks[key] }, marks[key]));
});
const webTip = computed(() => [t("webServicePanel.title"), ...webParts.value].join(" · "));
// In a phone's menu the button is the first row of 面板 (ui-details 66), across the row with what
// wants the person written at its end while there is something; else a row like the others.
const webNews = computed(() => {
  const marks = webPanel?.marks.value;
  if (!marks || !props.railTarget) return null;
  if (marks.confirm) return { tone: "confirm", text: t("webServicePanel.rail.confirm", { n: marks.confirm }, marks.confirm) };
  if (marks.failed) return { tone: "failed", text: t("webServicePanel.rail.failed", { n: marks.failed }, marks.failed) };
  return null;
});
const webLabel = computed(() => [t("webServicePanel.title"), ...webParts.value].join(t("webServicePanel.separator")));
const emit = defineEmits<{
  "update:active": [string | null];
  /** The open sheet lies over the conversation (or the whole window): the page under it is out of reach. */
  covering: [boolean];
  "update:activeTab": [string];
  closeTab: [string];
  navigateFile: [path: string];
  /** A preview tab whose path turned out to be a folder: show it in the files tree. */
  openFolder: [path: string];
  /** 引用到输入框 on a row of the file panel: a workspace path. */
  referenceFile: [path: string];
  openSentinelFile: [file: { path: string; name: string; lineStart?: number; lineEnd?: number; sourceSessionId?: string; parentSessionId?: string }];
  "update:maximized": [boolean];
  "update:immersive": [boolean];
  fileOfficeEditing: [context: OfficeViewContext | null];
  officeOpened: [request: OfficeRevealRequest];
  fullscreen: [];
  /** A panel asked the conversation something; the text is not yet policy-checked. */
  intent: [string];
  /** A panel has something for the person to ask: after what is in the input box, unsent. */
  draft: [string];
  workflowWorkspace: [boolean];
  workflowConversation: [boolean];
  "update:workflowImmersive": [boolean];
  /** A picked page element wants to join the composer as context. */
  insertShortcut: [snapshot: ShortcutSnapshot];
  insertInformation: [entry: InformationEntry];
  officeReference: [snapshot: OfficeReferenceSnapshot];
  pick: [pick: import("@/agent/elementPicker").ElementPick];
  /** The "+" menu's chosen sheet wants to become a tab. */
  addTab: [tab: DockTab];
  /** A pane learned its page's title; the tab renames itself. */
  renameTab: [id: string, label: string];
  /** A browser tab committed a navigation; the tab remembers where it is. */
  navigateTab: [id: string, url: string];
  browserState: [state: import("@/agent/nativeBrowser").NativeBrowserState];
  browserRecover: [];
  browserReopen: [id: string, url: string];
  openCurrentHtmlBrowser: [request: { url: string; id: string; sessionId: string; path: string }];
  claimHtmlCapability: [tabID: string, capabilityID: string];
  openHtmlBrowser: [request: { url: string; id: string; sessionId: string }];
  openWebsiteBrowser: [request: { url: string; title: string; sessionId: string; serviceId: string; unitId?: string }];
}>();

const filePanel = ref<{ previewPath(): string | null; activeOfficePath(): string | null } | null>(null);
type PreviewHandle = { prepareClose(): Promise<boolean> };
const previewHandles = new Map<string, PreviewHandle>();
function previewRef(id: string, value: unknown) {
  if (value && typeof (value as PreviewHandle).prepareClose === "function") previewHandles.set(id, value as PreviewHandle);
  else previewHandles.delete(id);
}
async function requestTabClose(id: string) {
  const preview = previewHandles.get(id);
  if (preview && !await preview.prepareClose()) return;
  emit("closeTab", id);
}
const officeSessions = ref<Record<string, string>>({});
const fileOfficeSessions = ref<Record<string, string>>({});
function officeOpened(context: OfficeViewContext, tabId?: string) {
  if (context.conversationId !== props.sessionId) return;
  const sheet = tabId ? "hub" : "files";
  if (props.active !== sheet || (tabId && tabId !== (props.activeTab || props.tabs[0]?.id))) return;
  emit("officeOpened", { ...context, sheet, ...(tabId ? { tabId } : {}) });
}
function focusOffice(path: string) {
  if (sameWorkspaceFile(filePanel.value?.activeOfficePath() || undefined, path)) { emit("update:active", "files"); return; }
  const existing = props.tabs.find(tab => tab.kind === "preview" && sameWorkspaceFile(tab.path, path));
  if (existing) { emit("update:activeTab", existing.id); emit("update:active", "hub"); }
}
function openOfficeFile(rawPath: string) {
  const path = workspaceFilePath(rawPath);
  const existing = props.tabs.find(tab => tab.kind === "preview" && sameWorkspaceFile(tab.path, path));
  const id = existing?.id || `preview:${path}`;
  if (!existing) emit("addTab", { id, label: path.split("/").pop() || path, kind: "preview", path, closable: true });
  mountedSheets.value.add("hub"); mountedTabs.value.add(id);
  emit("update:activeTab", id); emit("update:active", "hub");
}
const requestedOfficeViews = new Set<string>();
const closedOfficeViews = new Set<string>();
function officeClosed(id: string) {
  closedOfficeViews.add(id);
  officeSessions.value = Object.fromEntries(Object.entries(officeSessions.value).filter(([, value]) => value !== id));
  fileOfficeSessions.value = Object.fromEntries(Object.entries(fileOfficeSessions.value).filter(([, value]) => value !== id));
}
let officeDiscoveryEpoch = 0;
let officeDiscoveryEnabled = false;
let officeDiscoveryRunning = false;
let officeDiscoveryTimer: ReturnType<typeof setInterval> | undefined;
function revealOffice(session: OfficeSession) {
  if (session.closed || closedOfficeViews.has(session.id) || session.conversationId !== props.sessionId) return;
  if (officeViewMounted(session.id)) { focusOffice(session.path); return; }
  if (session.ready || session.instanceBound) return;
  requestedOfficeViews.add(session.id);
  if (sameWorkspaceFile(filePanel.value?.previewPath() || undefined, session.path)) {
    fileOfficeSessions.value = { ...fileOfficeSessions.value, [session.path]: session.id };
    emit("update:active", "files"); return;
  }
  officeSessions.value = { ...officeSessions.value, [session.path]: session.id };
  const existing = props.tabs.find(tab => tab.kind === "preview" && sameWorkspaceFile(tab.path, session.path));
  const id = existing?.id || `preview:${session.path}`;
  if (!existing) emit("addTab", { id, label: session.title || session.path.split("/").pop() || session.path, kind: "preview", path: session.path, closable: true });
  mountedSheets.value.add("hub"); mountedTabs.value.add(id);
  emit("update:activeTab", id); emit("update:active", "hub");
}
const removeOfficeOpenObserver = observeOfficeOpen(request => {
  if (request.conversationId !== props.sessionId || closedOfficeViews.has(request.id)) return;
  const epoch = officeDiscoveryEpoch;
  void officeApi.status(request.id).then(({ session }) => {
    if (epoch !== officeDiscoveryEpoch || session.id !== request.id || session.conversationId !== request.conversationId || session.path !== request.path || session.fileType !== request.fileType) return;
    revealOffice(session);
  }).catch(() => {});
});
async function discoverOffice() {
  if (!officeDiscoveryEnabled || !props.sessionId || officeDiscoveryRunning) return;
  const epoch = officeDiscoveryEpoch, conversationId = props.sessionId;
  officeDiscoveryRunning = true;
  try {
    const result = await officeApi.list(conversationId);
    if (epoch !== officeDiscoveryEpoch || conversationId !== props.sessionId) return;
    const records = result.sessions.filter(session => !session.closed && !closedOfficeViews.has(session.id) && session.conversationId === conversationId);
    const hubMapping: Record<string, string> = {}, fileMapping: Record<string, string> = {};
    for (const session of records) {
      if (session.ready && !officeViewMounted(session.id)) continue;
      const inFiles = sameWorkspaceFile(filePanel.value?.activeOfficePath() || undefined, session.path) || (!officeViewMounted(session.id) && sameWorkspaceFile(filePanel.value?.previewPath() || undefined, session.path));
      (inFiles ? fileMapping : hubMapping)[session.path] = session.id;
    }
    officeSessions.value = hubMapping; fileOfficeSessions.value = fileMapping;
    for (const session of records) {
      if (session.ready || officeViewMounted(session.id) || requestedOfficeViews.has(session.id)) continue;
      revealOffice(session);
    }
  } catch { /* Office discovery never replaces the existing file preview on failure. */ }
  finally { officeDiscoveryRunning = false; }
}
watch(() => props.sessionId, async () => {
  const epoch = ++officeDiscoveryEpoch;
  officeDiscoveryEnabled = false; officeSessions.value = {}; fileOfficeSessions.value = {}; requestedOfficeViews.clear();
  if (!props.sessionId) return;
  try {
    const config = await officeApi.configuration();
    if (epoch !== officeDiscoveryEpoch) return;
    officeDiscoveryEnabled = config.enabled; void discoverOffice();
  } catch { /* An unconfigured backend retains its original previews. */ }
}, { immediate: true });
onMounted(() => { officeDiscoveryTimer = setInterval(() => void discoverOffice(), 1200); });
onBeforeUnmount(() => { officeDiscoveryEpoch += 1; clearInterval(officeDiscoveryTimer); removeOfficeOpenObserver(); });

const failedFavicons = ref(new Map<string, string>());
const tabFavicons = computed(() => new Map(props.tabs.flatMap(tab => {
  const src = tab.kind === "browser" ? browserFavicon(tab.favicon) : undefined;
  return src && failedFavicons.value.get(tab.id) !== src ? [[tab.id, src] as const] : [];
})));
function faviconFailed(tab: DockTab) {
  const src = browserFavicon(tab.favicon);
  if (src) failedFavicons.value.set(tab.id, src);
}
watch(() => props.tabs, tabs => {
  const ids = new Set(tabs.map(tab => tab.id));
  for (const id of failedFavicons.value.keys()) if (!ids.has(id)) failedFavicons.value.delete(id);
});

const open = computed(() => props.active !== null);
const hubOpen = computed(() => props.active === "hub");
const workflowWorkspace = ref(false);
const canvasWorkspace = computed(() => isAgentWorkflowWorkspace(props.active, workflowWorkspace.value, props.agentId, !!props.immersive, !!props.workflowImmersive));
function setWorkflowImmersive(requested: boolean) {
  const active = isAgentWorkflowWorkspace(props.active, workflowWorkspace.value, props.agentId, !!props.immersive, requested);
  if (active !== !!props.workflowImmersive) emit("update:workflowImmersive", active);
}
watch(() => props.agentId, () => { workflowWorkspace.value = false; setWorkflowImmersive(false); });
watch(() => props.sessionId, () => { setWorkflowImmersive(false); });
watch(() => props.active, active => { if (active !== "workflows") setWorkflowImmersive(false); });
watch(() => props.immersive, active => { if (active) setWorkflowImmersive(false); });
watch(workflowWorkspace, selected => { if (!selected) setWorkflowImmersive(false); });
watch(canvasWorkspace, active => {
  emit("workflowWorkspace", active);
  if (!active) emit("workflowConversation", false);
}, { immediate: true });

function toggle(id: string) {
  emit("update:active", props.active === id ? null : id);
}

// A panel opened from the keyboard takes focus (ui-details 45). Its content
// comes before the rail in the page, so Tab from the rail's button would never
// reach it; from inside, Tab runs through the panel and comes out on the rail.
// Opened with the mouse, focus stays where it was.
let railKeyAt = 0;
function onRailClick(event: MouseEvent) {
  // A click made by Enter or Space carries no click count. Phone-wide the
  // rail's buttons are in the session drawer (railTarget) and the panel they
  // open covers the window: the button is out of sight behind it, so the
  // panel takes focus however it was opened.
  railKeyAt = event.detail === 0 || props.railTarget ? Date.now() : 0;
}
function enterPanel(tries = 0) {
  const sheet = [...(panelEl.value?.querySelectorAll<HTMLElement>(".dock-inner > .slot > *") ?? [])]
    .find((el) => el.getBoundingClientRect().width > 0 && getComputedStyle(el).display !== "none");
  if (sheet && focusInto(sheet)) return;
  // The sheet's code may still be on its way.
  if (tries < 40 && props.active !== null) requestAnimationFrame(() => enterPanel(tries + 1));
}
watch(() => props.active, (id, before) => {
  if (!id || id === before || Date.now() - railKeyAt > 1500) return;
  railKeyAt = 0;
  void nextTick(() => enterPanel());
});

// Generic app-window icon: the hub's rail icon while collapsed, and every
// panel tab's icon.
const panelIcon = {
  body:
    `<rect x="3" y="4" width="18" height="16" rx="2" ${LINE_SHAPE_MARKUP}/>` +
    `<path d="M3 9h18" ${LINE_SHAPE_MARKUP}/>` +
    '<circle cx="6.5" cy="6.5" r="0.5" fill="currentColor"/>' +
    '<circle cx="9.5" cy="6.5" r="0.5" fill="currentColor"/>',
  width: 24,
  height: 24,
};

// A delegated run's tab icon: a small agent glyph, so the strip says what the
// tab is before anyone reads its label.
const agentIcon = {
  body:
    `<circle cx="12" cy="6.5" r="3" ${LINE_SHAPE_MARKUP}/>` +
    `<path d="M5 20c0-3.9 3.1-7 7-7s7 3.1 7 7" ${LINE_SHAPE_MARKUP}/>`,
  width: 24,
  height: 24,
};

const tab = computed(() => resolveTab(props.tabs, props.activeTab));
const canImmerse = computed(() => tab.value && ["browser", "panel", "preview", "skill", "html"].includes(tab.value.kind));
// A preview tab wears the file's own type icon — the strip says what the tab
// is before anyone reads its label, same contract as the shell's terminal and
// the browser's globe.
const tabIcon = (tb: DockTab) =>
  tb.kind === "sentinel" || tb.kind === "task" ? sessionIcon : tb.kind === "shell"
    ? terminalIcon
    : tb.kind === "browser" || tb.kind === "html" || tb.kind === "website" || tb.kind === "workspace-preview"
      ? globeIcon
      : tb.kind === "panel"
        ? panelIcon
        : tb.kind === "preview" || tb.kind === "skill"
          ? fileIcon(tb.label)
          : agentIcon;

// The globe is the free-navigation sheet's icon: unlike a panel it belongs to
// no application, it goes wherever the address bar is pointed.
const globeIcon = {
  body:
    `<circle cx="12" cy="12" r="10" ${LINE_SHAPE_MARKUP}/>` +
    `<path d="M2 12h20M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10z" ${LINE_SHAPE_MARKUP}/>`,
  width: 24,
  height: 24,
};

// The add menu offers two kinds of sheet: the browser and the shell. Panels
// are no longer sheets of their own — a browser sheet starts on the new-tab
// page, whose card grid carries the panel links (seeded from the registry and
// curated by hand), so the intranet apps live one card-click away instead of
// one menu-click away and the strip stays two concepts wide.
function addBrowser() {
  if (props.browserBusy) return;
  emit("addTab", { id: "", label: t("agentView.dock.browser"), kind: "browser", closable: true });
}
function addShell() {
  emit("addTab", { id: "shell", label: t("agentView.dock.shell"), kind: "shell", closable: true });
}
// The empty workspace's two tiles: the add menu's two entries, each with the
// line that says what it opens. The browser's says it is opened on the server,
// "打开远程浏览器" (2026-12-05); its tab is still called the browser.
const hubTiles = computed(() => [
  { kind: "browser", icon: globeIcon, name: t("agentView.dock.openRemoteBrowser"), hint: t("agentView.dock.emptyHubBrowserHint"), open: addBrowser },
  { kind: "shell", icon: terminalIcon, name: t("agentView.dock.shell"), hint: t("agentView.dock.emptyHubShellHint"), open: addShell },
]);

// Collapsed, the rail shows the generic hub icon rather than the active tab's:
// an icon that changes while the dock is shut would read as a button that does
// different things on different days. Open, it mirrors the tab, which is what
// gives the single button back some at-a-glance identity.
const hubIcon = computed(() => (hubOpen.value && tab.value ? tabIcon(tab.value) : panelIcon));
// The rail's second button says what it is for: 浏览器与终端 (first-use list
// #22 of 11-15; it was "面板", the name of the whole rail). A terminal tab goes
// by the reader's word for it, whatever label it was kept with.
const tabName = (tb: DockTab) => (tb.kind === "shell" ? t("agentView.dock.shell") : tb.label);
const hubTitle = computed(() =>
  tab.value ? `${t("agentView.dock.hub")} · ${tabName(tab.value)}` : t("agentView.dock.hub"),
);
// The side area is named after the panel that is open (ui-details 46:
// 侧边「工作区文件」); with none open it holds only the rail.
const regionName = computed(() => {
  switch (props.active) {
    case "files": return t("agentView.topbar.files");
    case "hub": return hubTitle.value;
    case "shortcuts": return t("shortcuts.title");
    case "tasks": return t("bashPanel.title");
    case "automations": return t("tasks.automations");
    case "workflows": return t("agentWorkflow.title");
    case "web-services": return t("webServicePanel.title");
    case "skills": return t("agentView.dock.skills");
    default: return t("a11y.regionPanel");
  }
});

// ── Keep-alive ─────────────────────────────────────────────────────────────
// Every sheet and hub tab, once shown, stays mounted: switching only hides it
// (v-show), it never destroys it (v-if). An iframe torn out of the DOM reloads
// on the way back — the PDF back on page 1, the browser tab back on its start
// page, the shell reconnecting — so the pane's whole live state is the thing
// being preserved here. Mounting stays lazy: a tab nobody opened costs nothing.
const everOpened = ref(false);
const mountedSheets = ref(new Set<string>());
watch(
  open,
  (v) => {
    if (v) everOpened.value = true;
  },
  { immediate: true },
);
watch(
  () => props.active,
  (v) => {
    if (v) mountedSheets.value.add(v);
  },
  { immediate: true },
);
// The hub's per-tab instances, by tab id. A tab mounts on its first activation;
// closing it is the one real destroy — the instance would have nowhere to show.
const mountedTabs = ref(new Set<string>());
watch(
  tab,
  (t) => {
    if (t) mountedTabs.value.add(t.id);
  },
  { immediate: true },
);
watch(
  () => props.tabs,
  (ts) => {
    const live = new Set(ts.map((t) => t.id));
    for (const id of [...mountedTabs.value]) {
      if (!live.has(id)) mountedTabs.value.delete(id);
    }
  },
);



// Maximize is an explicit, temporary override of the 0.5 conversation floor
// below — a force graph or a wide table is worth the whole width for a moment.
// It is scoped to the hub because that is where the sheets that need it live,
// and it is not persisted: a maximized dock on next boot would hide the
// conversation with nothing on screen to explain why.
const maximized = computed(() => canvasWorkspace.value || props.maximized && (hubOpen.value || props.active === "tasks"));

// The dock's width is a fraction of the space left after the sidebar, not a
// fixed pixel count: collapsing the sidebar or resizing the window must keep
// the split (default is an even 1/2). Drags update the fraction; the pixel
// width is derived from the measured parent. The fraction is remembered per
// Agent (ui-details 25; agent/dockWidth.ts has the rules).
// The 0.5 cap is a hard lock, not a default: beside the dock the conversation
// never shrinks below half of the post-sidebar space, wherever the drag ends.
const shareStore = () => { try { return localStorage; } catch { return undefined; } };
const ratio = ref(readDockShare(shareStore(), props.agentId));
watch(ratio, (r) => { try { localStorage.setItem(dockShareKey(props.agentId), String(r)); } catch { /* this page only */ } });
watch(() => props.agentId, (id) => { ratio.value = readDockShare(shareStore(), id); });
localStorage.removeItem("pogo:files-width");
// Retired with the bottom stack: the dock is always the right-side split now.
localStorage.removeItem("pogo:files-height");

const width = ref(0);
const availW = ref(0);
const availH = ref(0);
const panelEl = ref<HTMLElement | null>(null);
let panelRO: ResizeObserver | undefined;

// measure caches the space the dock may take: everything right of the
// sidebar. Maximize reads it from a computed, so it has to live in refs
// rather than be measured on demand.
function measure() {
  const parent = panelEl.value?.parentElement;
  if (!parent) return;
  availW.value = parent.clientWidth - (props.sidebarElement?.clientWidth ?? 0);
  availH.value = parent.clientHeight;
  applyRatio();
}

// applyRatio derives the pixel width from the fraction. It runs on every
// relevant resize: the observer covers window resizes and the sidebar's own
// collapse, the watchers cover immersion flips and drag updates.
function applyRatio() {
  if (availW.value <= 0) return;
  width.value = dockPixels(ratio.value, availW.value);
  windowW.value = window.innerWidth;
}
const windowW = ref(typeof window === "undefined" ? 0 : window.innerWidth);
// Beside the dock the conversation keeps 480; when it could not, the sheet
// lies over the conversation and only the rail takes room in the row.
const overlay = computed(() => open.value && !maximized.value && !props.immersive && !canvasWorkspace.value && dockOverlays(availW.value, width.value, windowW.value));
// Too narrow to stand beside the conversation, the open sheet covers it: the
// whole window up to PHONE_MAX wide, part of the conversation above that. The
// page under it is then out of reach (AgentView makes it inert, so Tab cannot
// go where nothing shows), and Esc closes the sheet, as it does any layer over
// the page, with focus back on the rail button that opened it (ui-details 45).
const covering = computed(() => open.value && !props.immersive && !canvasWorkspace.value && (overlay.value || windowW.value <= PHONE_MAX));
watch(covering, (now) => emit("covering", now), { immediate: true });
// A Web service's page put something into the input box (ui-details 59): a
// sheet that covers the conversation steps aside so that it can be read.
function onWebServiceDraft(text: string) {
  emit("draft", text);
  if (covering.value) emit("update:active", null);
}
// The same way in for the rest of the column: a working copy's bar in the files, its preview's tab (ui-details 57).
provide(askAgentKey, onWebServiceDraft);
function onCoveringKey(event: KeyboardEvent) {
  if (event.key !== "Escape" || !covering.value || event.defaultPrevented || event.isComposing) return;
  if ((event.target as HTMLElement | null)?.closest("input, textarea, select, [contenteditable=true], .cm-editor, [role=menu], [role=dialog], [role=listbox], .el-popper")) return;
  event.preventDefault();
  const opener = panelEl.value?.querySelector<HTMLElement>('.rail-btn[aria-expanded="true"]');
  emit("update:active", null);
  void nextTick(() => { if (opener?.isConnected && opener.getClientRects().length) opener.focus(); });
}
watch([ratio, () => props.immersive], measure, { flush: "post" });
watch(() => props.sidebarElement, (sidebar, before) => {
  if (before) panelRO?.unobserve(before);
  if (sidebar) panelRO?.observe(sidebar);
  measure();
}, { flush: "post" });

onMounted(() => {
  const parent = panelEl.value?.parentElement;
  if (parent) {
    panelRO = new ResizeObserver(measure);
    panelRO.observe(parent);
    if (props.sidebarElement) panelRO.observe(props.sidebarElement);
  }
  measure();
});
onBeforeUnmount(() => {
  panelRO?.disconnect();
});

// Paging the tab strip: the strip scrolls sideways on overflow, but a hidden
// scrollbar makes that undiscoverable — Chrome-style arrows appear at the
// strip's edges only while there is something to scroll to. The mutation
// observer catches tab additions and label changes; the resize observer
// catches the strip itself shrinking.
const stripEl = ref<HTMLElement | null>(null);
const stripOverflow = ref(false);
const stripCanLeft = ref(false);
const stripCanRight = ref(false);
const addTabEl = ref<HTMLButtonElement | null>(null);

function tabKey(event: KeyboardEvent, tb: DockTab, index: number) {
  if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey || event.isComposing) return;
  if (event.key === "Delete" && tb.closable) {
    event.preventDefault();
    void requestTabClose(tb.id);
    return;
  }
  const move = rovingMove(event.key, "horizontal");
  if (!move) return;
  event.preventDefault();
  const next = rovingIndex(props.tabs.length, index, move);
  emit("update:activeTab", props.tabs[next].id);
  stripEl.value?.querySelectorAll<HTMLButtonElement>('[role="tab"]')[next]?.focus({ preventScroll: true });
}

function measureStrip() {
  const el = stripEl.value;
  if (!el) {
    stripOverflow.value = false;
    stripCanLeft.value = stripCanRight.value = false;
    return;
  }
  // The paging buttons release their width when hidden. Count it here so
  // the buttons disappear as soon as the tabs fit without them.
  const paging = el.parentElement?.querySelectorAll<HTMLElement>(".strip-page") ?? [];
  const pagingWidth = Array.from(paging).reduce((width, button) => width + button.offsetWidth, 0);
  stripOverflow.value = el.scrollWidth > el.clientWidth + pagingWidth + 1;
  stripCanLeft.value = el.scrollLeft > 1;
  stripCanRight.value = el.scrollLeft + el.clientWidth < el.scrollWidth - 1;
}

function pageStrip(direction: 1 | -1) {
  const el = stripEl.value;
  if (el) el.scrollBy({ left: direction * el.clientWidth * 0.85, behavior: scrollMotion() });
}

// The strip is mounted lazily, often after the dock itself has already mounted.
watch(stripEl, (el, _, onCleanup) => {
  measureStrip();
  if (!el) return;
  const resize = new ResizeObserver(measureStrip);
  resize.observe(el);
  const labels = new MutationObserver(measureStrip);
  labels.observe(el, { childList: true, subtree: true, characterData: true });
  onCleanup(() => { resize.disconnect(); labels.disconnect(); });
}, { flush: "post" });

watch([() => tab.value?.id, hubOpen, stripEl], () => {
  if (!hubOpen.value) return;
  stripEl.value?.querySelector('[aria-selected="true"]')?.closest(".tab-item")
    ?.scrollIntoView({ block: "nearest", inline: "nearest" });
}, { flush: "post" });

watch(() => props.tabs, tabs => {
  const focused = document.activeElement?.closest<HTMLElement>(".tab-item");
  if (!focused || !stripEl.value?.contains(focused) || tabs.some(tb => tb.id === focused.dataset.id)) return;
  // Parent-owned tab closure can finish asynchronously after a save prompt.
  void nextTick(() => {
    if (!hubOpen.value || document.activeElement !== document.body) return;
    const active = stripEl.value?.querySelector<HTMLElement>('[aria-selected="true"]');
    (active || addTabEl.value)?.focus();
  });
});

// The rail stays at the edge even when no sheet is open: it is the only way
// to open one. So the aside's size is sheet size + rail, or rail alone.
const workflowOverlay = computed(() => overlay.value && props.active === "workflows");
const resizeBounds = computed(() => dockResizeBounds(availW.value, workflowOverlay.value));
// The wider overlay is a separate reading surface. Resizing it must not
// change the split used later for files or for a wider workspace.
const requestedWorkflowWidth = ref<number>();
watch(() => props.agentId, () => { requestedWorkflowWidth.value = undefined; });
const displayedWidth = computed(() => workflowOverlay.value
  ? clampDockWidth(requestedWorkflowWidth.value ?? width.value, resizeBounds.value)
  : width.value);
const panelStyle = computed(() => {
  if (props.immersive) return { width: "100%", height: "100%" };
  if (canvasWorkspace.value) return agentWorkflowCanvasSize(availW.value, availH.value);
  // With the rail drawn elsewhere, the closed dock is nothing at all.
  if (!open.value) return { width: props.railTarget ? "0px" : `${DOCK_RAIL_WIDTH}px`, ...(leaving.value ? { "--dock-sheet": `${leavingSheet.value}px` } : {}) };
  if (maximized.value) return { width: `${Math.max(240, availW.value)}px` };
  if (overlay.value) return { width: `${DOCK_RAIL_WIDTH}px`, "--dock-sheet": `${Math.max(0, displayedWidth.value - DOCK_RAIL_WIDTH)}px` };
  return { width: `${width.value}px` };
});

const dragging = ref(false);

// Opening and closing slide (ui-details 33: "the column follows with a
// transform; the width is not changed frame by frame"). The dock's width used
// to ease, and the conversation beside it was laid out again on every frame
// of that: on a long conversation and a slow machine, three or four frames
// of 35 to 70 ms in the 180 of a close. Now the layout flips once, on the
// frame of the click, and the sheet then travels by a transform — in from
// under the rail on the slow step, out under it one step faster, as the
// sidebar on the other side does (page/useDock.ts, which also lets the
// conversation glide the half of the difference it has to move).
//
// `flipping` takes the width transition away for that one change. `leaving`
// keeps the sheet drawn for the time it takes to slide out: the dock is the
// rail alone by then, so the sheet hangs off its left side, as the overlay's
// does. It is closed already: for those 180 ms it is only a picture, inert to
// the pointer, the keyboard and a screen reader. Maximizing and restoring still ease the width: the conversation is
// not shown beside a maximized sheet. Nothing slides on a phone (the sheet
// covers the window there), in the immersive view, or with "reduce motion".
const flipping = ref(false);
const leaving = ref(false);
const leavingSheet = ref(0);
// The sheet that is drawn: the open one, or, for the time it slides out, the
// one that was. Only what is shown follows this; what is on, focused or live
// goes by `active`, which is already null.
const lastActive = ref<string | null>(props.active);
watch(() => props.active, (_now, was) => { if (was) lastActive.value = was; }, { flush: "sync" });
const drawn = computed(() => props.active ?? (leaving.value ? lastActive.value : null));
const innerEl = ref<HTMLElement | null>(null);
let slide: Animation | undefined;
function slideDone() { slide = undefined; leaving.value = false; flipping.value = false; }
watch(open, (now) => {
  if (slide) { slide.onfinish = slide.oncancel = null; slide.cancel(); }
  slideDone();
  const still = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
  if (!panelEl.value || props.immersive || canvasWorkspace.value || props.maximized || windowW.value <= PHONE_MAX || still) return;
  flipping.value = true;
  if (!now) {
    // Still the open layout: this runs before the page is drawn again.
    leavingSheet.value = innerEl.value?.offsetWidth ?? 0;
    leaving.value = leavingSheet.value > 0;
  }
  void nextTick(() => {
    const sheet = innerEl.value;
    const distance = now ? sheet?.offsetWidth ?? 0 : leavingSheet.value;
    if (!sheet || !distance || typeof sheet.animate !== "function") { slideDone(); return; }
    const away = { transform: `translateX(${distance}px)` }, home = { transform: "translateX(0)" };
    slide = sheet.animate(now ? [away, home] : [home, away], { duration: now ? MOTION_SLOW_MS : MOTION_MID_MS, easing: MOTION_EASE });
    slide.onfinish = slide.oncancel = slideDone;
  });
}, { flush: "sync" });
onBeforeUnmount(() => { if (slide) { slide.onfinish = slide.oncancel = null; slide.cancel(); } });
function setPanelWidth(pixels: number) {
  const next = clampDockWidth(pixels, resizeBounds.value);
  if (workflowOverlay.value) requestedWorkflowWidth.value = next;
  else {
    width.value = next;
    ratio.value = shareOf(next, availW.value);
  }
}

// Dragging the docked left edge resizes (col-resize). The transition is
// suspended for the drag or it lags behind.
function startDrag(e: MouseEvent) {
  if (canvasWorkspace.value) return;
  e.preventDefault();
  const startPos = e.clientX;
  const startSize = displayedWidth.value;
  dragging.value = true;
  const move = (ev: MouseEvent) => {
    if (canvasWorkspace.value) return;
    // The drag sets pixels live; the fraction follows so the next sidebar
    // collapse or window resize rebuilds the same split.
    setPanelWidth(startSize + (startPos - ev.clientX));
  };
  const up = () => {
    dragging.value = false;
    window.removeEventListener("mousemove", move);
    window.removeEventListener("mouseup", up);
  };
  window.addEventListener("mousemove", move);
  window.addEventListener("mouseup", up);
}

// A double click on the edge goes back to the even split; the keyboard has the
// same edge: ← and → move it, Home and End go to the ends, Enter is the default.
function resetWidth() {
  if (workflowOverlay.value) requestedWorkflowWidth.value = undefined;
  else ratio.value = DOCK_DEFAULT_SHARE;
}
function onGripKey(event: KeyboardEvent) {
  if (event.altKey || event.ctrlKey || event.metaKey) return;
  const move = dockKeyMove(event.key, displayedWidth.value, availW.value, workflowOverlay.value);
  if (move === null) return;
  event.preventDefault();
  if (move === "reset") resetWidth();
  else setPanelWidth(move);
}
</script>

<template>
  <aside
    ref="panelEl"
    class="dock"
    :aria-label="regionName"
    @keydown="onCoveringKey"
    :class="{ open, dragging, maximized, immersive, overlay, 'canvas-workspace': canvasWorkspace, flip: flipping, leaving }"
    :style="panelStyle"
  >
    <!-- The panel's left edge (ui-details 25): six pixels to take hold of, a
         two-pixel line while the pointer or the focus is on it. -->
    <div
      v-if="open && !maximized && !immersive && !canvasWorkspace && (active !== 'workflows' || windowW > PHONE_MAX)"
      class="grip"
      role="separator"
      aria-orientation="vertical"
      tabindex="0"
      :aria-label="t('files.resizePanel')"
      :aria-valuenow="displayedWidth"
      :aria-valuemin="resizeBounds.min"
      :aria-valuemax="resizeBounds.max"
      v-tip="t('files.resizeTip')"
      data-testid="dock-grip"
      @mousedown="startDrag"
      @dblclick="resetWidth"
      @keydown="onGripKey"
    />
    <div v-if="everOpened" v-show="open || leaving" ref="innerEl" class="dock-inner" :inert="leaving || undefined">
      <div class="slot">
        <!-- Sheets switch by hiding, never by destroying — see keep-alive above. -->
        <FilesPanel
          v-if="mountedSheets.has('files')"
          v-show="drawn === 'files'"
          :active="active === 'files'"
          :items="items"
          :workspace="workspace"
          :root-name="workspaceName"
          ref="filePanel"
          :session-id="sessionId"
          :revision="fileRevision"
          :office-sessions="fileOfficeSessions"
          :immersive="immersive"
          @open-office="openOfficeFile"
          :referenceable="referenceableFiles"
          @navigate-file="emit('navigateFile', $event)"
          @reference-file="emit('referenceFile', $event)"
          @open-browser="emit('openHtmlBrowser', $event)"
          @open-current-browser="emit('openCurrentHtmlBrowser', $event)"
          @focus-office="focusOffice"
          @office-closed="officeClosed"
          @office-editing="emit('fileOfficeEditing', $event)"
          @office-opened="officeOpened($event)"
          @office-reference="emit('officeReference', $event)"
          @exit-immersive="emit('update:immersive', false)"
          @close="emit('update:active', null)"
        />
        <ShortcutWorkspace
          v-if="mountedSheets.has('shortcuts')"
          v-show="drawn === 'shortcuts'"
          :agent-id="agentId"
          :session-id="sessionId"
          :disabled="shortcutsDisabled"
          :information-busy="informationBusy"
          :active="active === 'shortcuts'"
          @insert="emit('insertShortcut', $event)"
          @insert-information="emit('insertInformation', $event)"
          @close="emit('update:active', null)"
        />
        <section
          v-if="mountedSheets.has('tasks')"
          v-show="drawn === 'tasks'"
          class="task-workspace"
          data-testid="task-center-workspace"
        >
          <slot name="tasks" />
        </section>
        <section v-if="mountedSheets.has('automations')" v-show="drawn === 'automations'" class="task-workspace">
          <slot name="automations" />
        </section>
        <AgentWorkflowSheet
          v-if="mountedSheets.has('workflows') && agentId"
          :key="agentId"
          v-show="drawn === 'workflows'"
          :agent-id="agentId"
          :session-id="sessionId"
          :visible="active === 'workflows'"
          :selection="workflowSelection"
          :tool-revision="toolRevision"
          :conversation-open="workflowConversationOpen"
          :immersive="canvasWorkspace"
          @workspace="workflowWorkspace = $event"
          @immersive="setWorkflowImmersive"
          @conversation="emit('workflowConversation', $event)"
          @intent="emit('intent', $event)"
          @close="emit('update:active', null)"
        />
        <WebServicesSheet
          v-if="mountedSheets.has('web-services') && webPanel"
          :key="agentId"
          v-show="drawn === 'web-services'"
          @close="emit('update:active', null)"
          @draft="onWebServiceDraft"
        />
        <SkillsPanel
          v-if="mountedSheets.has('skills') && (!studioBound || sessionId)"
          :key="studioBound ? `${agentId || ''}:${sessionId || ''}` : 'workspace-skills'"
          v-show="drawn === 'skills'"
          :agent-id="agentId"
          :active="active === 'skills'"
          :session-id="studioBound ? sessionId || undefined : undefined"
          :read-only="studioBound"
          :tool-revision="toolRevision"
          :tools-pending="toolsPending"
          :capability-revision="capabilityRevision"
          @close="emit('update:active', null)"
        />
        <!-- The hub: one tab strip for every occupant, so switching tabs does
             not move the layout and close controls around. -->
        <section v-if="mountedSheets.has('hub')" v-show="drawn === 'hub'" class="hub-sheet">
          <header class="sheet-head">
            <div class="tab-group">
              <button v-if="stripOverflow" class="ghost head-btn strip-page" :disabled="!stripCanLeft" v-tip="t('agentView.dock.scrollTabsLeft')" :aria-label="t('agentView.dock.scrollTabsLeft')" @click="pageStrip(-1)">
                <el-icon><ChevronLeft /></el-icon>
              </button>
              <div ref="stripEl" class="tabstrip" role="tablist" :aria-label="t('agentView.dock.hub')" @scroll.passive="measureStrip">
                <div v-for="(tb, index) in tabs" :key="tb.id" class="tab-item" :class="{ on: tb.id === tab?.id }" :data-id="tb.id" role="presentation">
                  <button
                    :id="tabDomId(tb.id)"
                    type="button"
                    class="tab"
                    :class="{ on: tb.id === tab?.id }"
                    role="tab"
                    :aria-selected="tb.id === tab?.id"
                    :aria-controls="mountedTabs.has(tb.id) ? tabDomId(tb.id) + '-panel' : undefined"
                    :tabindex="tb.id === tab?.id ? 0 : -1"
                    :data-sheet-id="tb.id"
                    :data-browser-tab-id="tb.browserBinding?.tab_id"
                    :data-browser-context-ref="tb.browserBinding?.context_ref"
                    v-tip="tabName(tb)"
                    @click="emit('update:activeTab', tb.id)"
                    @auxclick.middle.prevent="tb.closable && requestTabClose(tb.id)"
                    @keydown="tabKey($event, tb, index)"
                  >
                    <span
                      v-if="tb.kind === 'subagent' && subagentSession(tb)?.running"
                      class="tablive"
                      aria-hidden="true"
                    />
                    <img v-else-if="tabFavicons.get(tb.id)" class="tab-favicon" :src="tabFavicons.get(tb.id)" alt="" aria-hidden="true" @error="faviconFailed(tb)" />
                    <Icon v-else :icon="tabIcon(tb)" width="15" aria-hidden="true" />
                    <span class="tab-name">{{ tabName(tb) }}</span>
                  </button>
                  <button
                    v-if="tb.closable"
                    type="button"
                    class="tab-close x"
                    :tabindex="tb.id === tab?.id ? 0 : -1"
                    :aria-label="`${t('common.close')} · ${tabName(tb)}`"
                    v-tip="t('common.close')"
                    @click="requestTabClose(tb.id)"
                  >
                    <el-icon><Close /></el-icon>
                  </button>
                </div>
              </div>
              <button v-if="stripOverflow" class="ghost head-btn strip-page" :disabled="!stripCanRight" v-tip="t('agentView.dock.scrollTabsRight')" :aria-label="t('agentView.dock.scrollTabsRight')" @click="pageStrip(1)">
                <el-icon><ChevronRight /></el-icon>
              </button>
              <el-dropdown trigger="click" placement="bottom-start" @command="(cmd: string) => (cmd === 'shell' ? addShell() : addBrowser())">
                <button ref="addTabEl" type="button" class="tab add" v-tip="t('agentView.dock.addSheet')" :aria-label="t('agentView.dock.addSheet')">
                  <el-icon><Plus /></el-icon>
                </button>
                <template #dropdown>
                  <el-dropdown-menu>
                    <el-dropdown-item command="browser:@new" :disabled="browserBusy">
                      <Icon :icon="globeIcon" width="13" />
                      {{ t("agentView.dock.openRemoteBrowser") }}
                    </el-dropdown-item>
                    <el-dropdown-item command="shell">
                      <Icon :icon="terminalIcon" width="13" />
                      {{ t("agentView.dock.shell") }}
                    </el-dropdown-item>
                  </el-dropdown-menu>
                </template>
              </el-dropdown>
            </div>
            <!-- Preview controls share the tab row, leaving the whole pane
                 below it available to the website or workspace HTML. -->
            <div :id="previewToolbarId" class="preview-controls" />
            <div class="window-actions">
              <button v-if="canImmerse" class="ghost head-btn immersion-toggle" :class="{ on: immersive }" v-tip="t(immersive ? 'immersiveBrowser.exitTip' : 'immersiveBrowser.enter')" :aria-label="t(immersive ? 'immersiveBrowser.exit' : 'immersiveBrowser.enter')" :aria-pressed="Boolean(immersive)" @click="emit('update:immersive', !immersive)">
                <svg width="16" height="16" viewBox="0 0 16 16" fill="none" aria-hidden="true"><rect x="1.5" y="2.5" width="13" height="11" rx="2" stroke="currentColor" stroke-width="1.5" vector-effect="non-scaling-stroke"/><rect x="8" y="7" width="5" height="5" rx="1" fill="currentColor" opacity=".8"/></svg>
              </button>
              <button v-if="immersive && fullscreenAvailable" class="ghost head-btn" v-tip="t(fullscreen ? 'immersiveBrowser.leaveFullscreen' : 'immersiveBrowser.fullscreen')" :aria-label="t(fullscreen ? 'immersiveBrowser.leaveFullscreen' : 'immersiveBrowser.fullscreen')" :aria-pressed="Boolean(fullscreen)" @click="emit('fullscreen')">
                <FullScreen width="16" height="16" />
              </button>
              <button
                v-if="!immersive"
                class="ghost head-btn"
                v-tip="maximized ? t('agentView.dock.restore') : t('agentView.dock.maximize')"
                :aria-label="maximized ? t('agentView.dock.restore') : t('agentView.dock.maximize')"
                :aria-pressed="Boolean(maximized)"
                @click="emit('update:maximized', !maximized)"
              >
                <svg v-if="!maximized" width="15" height="15" viewBox="0 0 15 15" fill="none" aria-hidden="true">
                  <path d="M6 2.5H2.5V6M9 12.5H12.5V9" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" vector-effect="non-scaling-stroke" />
                  <path d="M8.5 6.5L12.5 2.5M6.5 8.5L2.5 12.5" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" vector-effect="non-scaling-stroke" />
                </svg>
                <svg v-else width="15" height="15" viewBox="0 0 15 15" fill="none" aria-hidden="true">
                  <path d="M9.5 6V2.5M9.5 6H6M5.5 9V12.5M5.5 9H9" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" vector-effect="non-scaling-stroke" />
                  <path d="M13 2.5L9.5 6M2 12.5L5.5 9" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" vector-effect="non-scaling-stroke" />
                </svg>
              </button>
              <button v-if="!immersive" class="ghost head-btn close-window" :aria-label="`${t('common.close')} · ${t('agentView.dock.hub')}`" v-tip="t('common.close')" @click="emit('update:active', null)">
                <svg width="16" height="16" viewBox="0 0 20 20" fill="none" aria-hidden="true"><rect x="2.5" y="3.5" width="15" height="13" rx="2.5" stroke="currentColor" stroke-width="1.5" vector-effect="non-scaling-stroke"/><path d="M11.8 4v12M5.8 7.5 8 10l-2.2 2.5" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" vector-effect="non-scaling-stroke"/></svg>
              </button>
            </div>
          </header>
          <!-- An empty workspace is a place to add from, not a shut dock: the
               watermark says what lives here, and the tiles are the add menu
               made visible — the same actions, one click shorter. -->
          <div v-if="!tab" class="hub-empty">
            <p class="hub-empty-title">
              <span class="hub-empty-lead">{{ t("agentView.dock.emptyHub") }}</span>
              <span>{{ t("agentView.dock.emptyHubMore") }}</span>
            </p>
            <div class="hub-empty-tiles">
              <!-- The name is the button's name and the hint its description,
                   so a reader hears "终端" and then what it is for. -->
              <button
                v-for="tile in hubTiles"
                :key="tile.kind"
                type="button"
                class="tile"
                :aria-labelledby="`${hubId}-tile-${tile.kind}`"
                :aria-describedby="`${hubId}-tile-${tile.kind}-hint`"
                @click="tile.open"
              >
                <span class="tile-mark" aria-hidden="true"><Icon :icon="tile.icon" width="24" height="24" /></span>
                <span class="tile-text">
                  <span :id="`${hubId}-tile-${tile.kind}`" class="tile-name">{{ tile.name }}</span>
                  <span :id="`${hubId}-tile-${tile.kind}-hint`" class="tile-hint">{{ tile.hint }}</span>
                </span>
              </button>
            </div>
          </div>
          <!-- Every opened tab keeps a live body — switching hides, it never
               destroys (see keep-alive above). A tab's instance is keyed by
               the v-for, so each keeps its own history the way browser tabs
               do. -->
          <template v-for="tb in tabs" :key="tb.id">
            <div v-if="mountedTabs.has(tb.id)" v-show="tab?.id === tb.id" :id="tabDomId(tb.id) + '-panel'" class="hub-pane" role="tabpanel" :aria-labelledby="tabDomId(tb.id)">
              <ShellPanel
                v-if="tb.kind === 'shell'"
                :header="false"
                :session-id="sessionId"
                :workspace="workspace"
                @close="emit('update:active', null)"
              />
              <SubagentSheet
                v-else-if="tb.kind === 'subagent' && tb.childSession"
                :child-session="tb.childSession"
                :parent-session="tb.parentSession"
                :agent-id="tb.agentId ?? subagentSession(tb)?.agentId"
                :live="!!subagentSession(tb)?.running"
                :frames="subagentSession(tb)?.frames"
              />
              <SentinelSheet
                v-else-if="tb.kind === 'sentinel' && tb.sentinelId"
                :sentinel-id="tb.sentinelId"
                :parent-session="tb.parentSession"
                :agent-id="tb.agentId"
                :visible="hubOpen && tab?.id === tb.id"
                @open-file="emit('openSentinelFile', $event)"
              />
              <TaskSheet
                v-else-if="tb.kind === 'task' && tb.taskId && tb.taskSource === 'schedule' && tb.taskSourceId && tb.agentId && tb.agentId === agentId"
                :task-id="tb.taskId"
                :task-source="tb.taskSource"
                :task-source-id="tb.taskSourceId"
                :agent-id="tb.agentId"
                :task-run-session="tb.taskRunSession"
                :label="tb.label"
                :visible="hubOpen && tab?.id === tb.id"
              />
              <!-- A browser tab is the same pane pointed anywhere — and nowhere,
                   until a destination is chosen: with no url it opens on the
                   new-tab page, whose cards are the way in to the panels. Its
                   label follows the page it is on, like every browser tab. -->
              <BrowserPane
                v-else-if="tb.kind === 'browser'"
                :initial-url="tb.browserDraft || tb.url"
                :binding="tb.browserBinding"
                :closing="browserClosingTabIds?.includes(tb.id) === true"
                :unavailable="tb.browserUnavailable"
                :restoring="browserRestoring"
                :restore-error="browserRestoreError"
                :title="tb.label"
                :session-id="sessionId"
                :active="hubOpen && tab?.id === tb.id"
                @pick="(p) => emit('pick', p)"
                @title="(v) => emit('renameTab', tb.id, v)"
                @navigate="(u) => emit('navigateTab', tb.id, u)"
                @state="emit('browserState', $event)"
                @recover="emit('browserRecover')"
                @reopen="(url) => emit('browserReopen', tb.id, url)"
                @open-file="openOfficeFile(attachmentWorkspacePath(workspace, $event))"
              />
              <!-- A preview tab is the browser-area reading of an opened file: the
                   same viewer the files panel uses, as a tab — the way a browser
                   opens a PDF or an image as a tab rather than a lightbox. Back
                   closes the tab; there is no tree to return to in the hub. -->
              <WebServicePane
                v-else-if="tb.kind === 'website' && tb.webUnitId"
                :ref="value => previewRef(tb.id, value)"
                :unit-id="tb.webUnitId"
                :open-request="tb.websiteOpenRequest"
                :toolbar-target="`#${previewToolbarId}`"
                :active="hubOpen && tab?.id === tb.id"
                @open-browser="emit('openWebsiteBrowser', $event)"
              />
              <WebServicePane
                v-else-if="tb.kind === 'website' && tb.webServiceId && tb.parentSession && tb.parentSession === sessionId"
                :ref="value => previewRef(tb.id, value)"
                :session-id="tb.parentSession"
                :service-id="tb.webServiceId"
                :open-request="tb.websiteOpenRequest"
                :toolbar-target="`#${previewToolbarId}`"
                :active="hubOpen && tab?.id === tb.id"
                @open-browser="emit('openWebsiteBrowser', $event)"
              />
              <WorkspacePreviewPane
                v-else-if="tb.kind === 'workspace-preview' && tb.previewSession && tb.previewService && tb.previewRoot && tb.parentSession === sessionId"
                :sid="tb.previewSession"
                :service-id="tb.previewService"
                :root="tb.previewRoot"
                :label="tb.previewName || tb.label"
                :active="hubOpen && tab?.id === tb.id"
              />
              <HTMLBrowserPane
                v-else-if="tb.kind === 'html' && tb.path && tb.parentSession"
                :path="tb.path"
                :session-id="tb.parentSession"
                :initial-url="tb.url"
                :initial-id="tb.htmlPreviewId"
                :toolbar-target="`#${previewToolbarId}`"
                :active="hubOpen && tab?.id === tb.id"
                @claim-capability="emit('claimHtmlCapability', tb.id, $event)"
                @open-browser="emit('openHtmlBrowser', $event)"
              />
              <SkillDocumentPreview
                v-else-if="tb.kind === 'skill' && tb.skill && tb.path && tb.parentSession"
                :skill="tb.skill"
                :session-id="tb.parentSession"
                :path="tb.path"
              />
              <FilePreview
                v-else-if="tb.kind === 'preview' && tb.path"
                :path="tb.path"
                :workspace="workspace"
                :root-name="workspaceName"
                :ref="(value) => previewRef(tb.id, value)"
                :session-id="sessionId"
                :revision="fileRevision"
                :office-session-id="officeSessions[tb.path]"
                :immersive="immersive"
                :citation="tb.citation"
                :line-start="tb.lineStart"
                :line-end="tb.lineEnd"
                :reveal-version="tb.revealVersion"
                :change="roundChange(tb)"
                :back-close="true"
                @back="requestTabClose(tb.id)"
                @open-folder="emit('openFolder', $event)"
                @open-browser="emit('openHtmlBrowser', $event)"
                @open-current-browser="emit('openCurrentHtmlBrowser', $event)"
                @focus-office="focusOffice"
                @open-copy="openOfficeFile"
                @office-closed="officeClosed"
                @office-opened="officeOpened($event, tb.id)"
                @office-reference="emit('officeReference', $event)"
              />
            </div>
          </template>
        </section>
      </div>
    </div>
    <!-- One stop, ↑ ↓ inside (ui-details 45; a11y/toolbar.ts). Phone-wide,
         the same buttons are drawn where the page leaves a place for them
         (board 13: both icon rails go into the menu): #pg-drawer-panels in
         the session drawer, #pg-assistant-panels in assistant mode's sheet. -->
    <Teleport defer :to="railTarget || 'body'" :disabled="!railTarget">
    <nav v-show="!immersive" class="rail" :class="{ 'in-drawer': !!railTarget }" role="toolbar" :aria-label="t('a11y.panelRail')" v-toolbar="'vertical'" @click.capture="onRailClick">
      <!-- Phone-wide, Web services come first (ui-details 66); at the edge they stay under the workflows (50). -->
      <button
        v-if="webEntry && railTarget"
        class="rail-btn web-entry web-row"
        :class="{ on: active === 'web-services', wide: !!webNews }"
        :aria-label="webLabel"
        :data-name="t('webServicePanel.title')"
        :aria-expanded="active === 'web-services'"
        data-testid="web-services-open"
        @click="toggle('web-services')"
      >
        <Server class="web-icon" />
        <span v-if="webNews" class="web-news" :class="webNews.tone" aria-hidden="true" data-testid="web-services-news">{{ webNews.text }}</span>
        <PgBreathingDot v-else-if="webPanel?.mark.value === 'busy'" class="rail-dot" :size="6" aria-hidden="true" data-testid="web-services-busy" />
      </button>
      <button
        class="rail-btn"
        :class="{ on: active === 'files' }"
        v-tip="t('agentView.topbar.files')"
        :aria-label="t('agentView.topbar.files')"
        :aria-expanded="active === 'files'"
        @click="toggle('files')"
      >
        <Icon :icon="workspaceIcon" width="18" />
      </button>
      <button class="rail-btn" :class="{ on: hubOpen }" v-tip="hubTitle" :aria-label="hubTitle" :aria-expanded="hubOpen" @click="toggle('hub')">
        <Icon :icon="hubIcon" width="18" />
      </button>
      <button
        class="rail-btn"
        :class="{ on: active === 'shortcuts' }"
        v-tip="t('shortcuts.title')"
        :aria-label="t('shortcuts.title')"
        :aria-expanded="active === 'shortcuts'"
        @click="toggle('shortcuts')"
      >
        <el-icon :size="18" aria-hidden="true"><Lightning /></el-icon>
      </button>
      <button
        v-if="showBackgroundTasks"
        class="rail-btn bash-entry"
        :class="{ on: active === 'tasks' }"
        v-tip="tasksLabel"
        :aria-label="tasksLabel"
        :aria-expanded="active === 'tasks'"
        data-testid="background-tasks-open"
        @click="toggle('tasks')"
      >
        <el-icon :size="18"><List /></el-icon>
        <span v-if="backgroundCount" class="rail-count" aria-hidden="true" data-testid="background-running">{{ backgroundCount > 99 ? "99+" : backgroundCount }}</span>
      </button>
      <button
        v-if="agentId"
        class="rail-btn workflow-entry"
        :class="[{ on: active === 'workflows' }, `workflow-entry--${workflowRailState.kind}`]"
        v-tip="workflowRailState.label"
        :aria-label="workflowRailState.label"
        :aria-expanded="active === 'workflows'"
        data-testid="agent-workflows-open"
        @click="toggle('workflows')"
      >
        <Workflow width="18" height="18" />
        <span v-if="workflowRailState.show" class="workflow-rail-count" aria-hidden="true" data-testid="workflow-rail-run-status">{{ workflowRailState.badge }}</span>
      </button>
      <button
        v-if="webEntry && !railTarget"
        class="rail-btn web-entry"
        :class="{ on: active === 'web-services' }"
        v-tip="webTip"
        :aria-label="webLabel"
        :data-name="t('webServicePanel.title')"
        :aria-expanded="active === 'web-services'"
        data-testid="web-services-open"
        @click="toggle('web-services')"
      >
        <Server class="web-icon" />
        <span v-if="webPanel?.mark.value === 'confirm'" class="rail-count" aria-hidden="true" data-testid="web-services-confirm">{{ webPanel.marks.value.confirm > 99 ? "99+" : webPanel.marks.value.confirm }}</span>
        <PgBreathingDot v-else-if="webPanel?.mark.value === 'busy'" class="rail-dot" :size="6" aria-hidden="true" data-testid="web-services-busy" />
        <span v-else-if="webPanel?.mark.value === 'failed'" class="rail-dot failed" aria-hidden="true" data-testid="web-services-failed-mark" />
      </button>
      <button
        class="rail-btn skills-entry"
        :class="{ on: active === 'skills' }"
        v-tip="studioBound && !sessionId ? t('agentView.dock.skillsAwaitSession') : t('agentView.dock.skills')"
        :aria-label="t('agentView.dock.skills')"
        :aria-expanded="active === 'skills'"
        :disabled="studioBound && !sessionId"
        data-testid="skills-open"
        @click="toggle('skills')"
      >
        <CommandTokenIcon kind="skill" />
      </button>
    </nav>
    </Teleport>
  </aside>
</template>

<style scoped lang="scss">
.dock {
  position: relative;
  flex: 0 0 auto;
  /* Pinned to the shell's right edge: when maximize hides .main (display:none)
     the row suddenly has free space, and flex's left packing would drop the
     dock next to the sidebar — the width transition then grew it rightward
     back to the edge, the "expands right" glitch. The auto margin eats the
     free space instead, so the right edge stays put and the sheet sweeps
     left. In steady state there is no free space (.main is flex:1). */
  margin-left: auto;
  overflow: hidden;
  /* A panel changes the layout: it arrives on the slow step and leaves one
     step faster (ui-details 32), as the sidebar on the other side does. The
     duration in force is the one of the state being entered, so .open below
     times the opening and this rule the closing; both used to take the mid
     step. */
  transition: width var(--pg-dur-mid) var(--pg-ease);
  display: flex;

  &.dragging {
    transition: none;
  }

  /* Opening or closing: the width changes at once and the sheet slides (see
     the script). The rail stays where it is, above the sheet that passes
     under it. */
  &.flip {
    transition: none;

    .rail {
      position: relative;
      z-index: 40;
    }
  }

  &.open {
    transition-duration: var(--pg-dur-slow);
    /* What the sheet has not reached yet while it slides in is the
       conversation's own ground, not the shell's. */
    background: var(--el-bg-color);
    /* A definite divider, because this is the one edge in the layout with content
       of a different kind on both sides. It used to be pure black — the
       light-grey line read as no boundary at all on two adjacent white panels —
       and with the warm palette a dark warm line does the same job without
       drawing a hard rule across the window. */
    border-left: 1px solid var(--el-border-color-darker);
  }
}

/* The edge: six wide to take hold of, straddling the border; what shows is a
   two-pixel line, while the pointer is on it, the keyboard is, or it is
   being dragged. */
.grip {
  position: absolute;
  left: -3px;
  top: 0;
  bottom: 0;
  width: 6px;
  cursor: col-resize;
  z-index: 2;
  outline: none;

  &::after {
    content: "";
    position: absolute;
    top: 0;
    bottom: 0;
    left: 2px;
    width: 2px;
    background: transparent;
    transition: background var(--pg-dur-fast) var(--pg-ease);
  }

  &:hover::after,
  &:focus-visible::after {
    background: var(--el-color-primary);
  }
}
.dock.dragging .grip::after { background: var(--el-color-primary); }

/* Sliding in beside the conversation: the dividing line travels with the
   sheet's edge instead of standing where the sheet will stop. */
.dock.open.flip:not(.overlay) {
  border-left-color: transparent;

  .dock-inner {
    box-shadow: -1px 0 0 var(--el-border-color-darker);
  }
}

/* Sliding out: the dock is the rail alone again, and the sheet, hung off its
   left side as the overlay's is, goes out under it. */
.dock.leaving {
  overflow: visible;

  .dock-inner {
    position: absolute;
    top: 0;
    right: 100%;
    bottom: 0;
    z-index: 30;
    width: var(--dock-sheet);
    background: var(--el-bg-color);
    box-shadow: -1px 0 0 var(--el-border-color-darker);
  }
}

/* Too little room to stand beside the conversation (it would have under
   480): the sheet lies over the conversation instead. Only the rail takes
   room in the row; the sheet hangs off its left side. */
.dock.open.overlay {
  overflow: visible;
  border-left: 0;

  .dock-inner {
    position: absolute;
    top: 0;
    right: 100%;
    bottom: 0;
    z-index: 30;
    width: var(--dock-sheet);
    border-left: 1px solid var(--el-border-color-darker);
    background: var(--el-bg-color);
    box-shadow: -12px 0 32px rgb(0 0 0 / 14%);
  }

  .grip { left: calc(-1 * var(--dock-sheet) - 3px); z-index: 31; }
}

.task-workspace {
  display: flex;
  flex-direction: column;
  container: task-center / inline-size;
  overflow: hidden;
}

.dock-inner {
  display: flex;
  flex: 1 1 0;
  min-width: 0;
  min-height: 0;
  overflow: hidden;
}

.slot {
  flex: 1 1 0;
  min-width: 0;
  min-height: 0;
  display: flex;
  overflow: hidden;

  > * {
    flex: 1 1 0;
    min-width: 0;
    min-height: 0;
  }
}

// The sheet rail: always visible, this is how sheets are opened at all.
.rail {
  flex: 0 0 48px;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 4px;
  padding: 8px 0;
  /* The same light line as the sidebar's and the top bar's (board 00). */
  border-left: 1px solid var(--el-border-color-lighter);
  background: var(--el-bg-color-page);
}

.rail-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-regular);
  cursor: pointer;
  transition:
    background var(--pg-transition),
    color var(--pg-transition);

  &.skills-entry {
    margin-top: auto;
    flex-shrink: 0;
  }

  /* The dock clips, and the rail is only as wide as its buttons: the ring is
     drawn inside the button. */
  &:focus-visible {
    outline-offset: -2px;
  }

  &:disabled {
    opacity: 0.45;
    cursor: not-allowed;
  }

  &:hover {
    background: var(--el-fill-color-light);
    color: var(--el-text-color-primary);
  }

  /* The open sheet's button: a darker fill and full-strength ink (board 08),
     drawn the way the open conversation is in the sidebar's list. */
  &.on {
    background: var(--el-fill-color);
    color: var(--el-text-color-primary);
  }

  &.bash-entry {
    position: relative;
    overflow: visible;
  }
}

.workflow-entry {
  position: relative;
  overflow: visible;
  --workflow-status-color: var(--el-color-info);
  /* The count's own fill: the status as a text colour, which is held to 4.5:1
     against the canvas on every skin, so the canvas colour reads on it. White
     on the raw status colour does not once the skin is dark. */
  --workflow-count-fill: var(--el-text-color-secondary);
  &.workflow-entry--running { --workflow-status-color: var(--el-color-primary); --workflow-count-fill: var(--pg-accent-text); color: var(--workflow-status-color); }
  &.workflow-entry--waiting { --workflow-status-color: var(--el-color-warning-dark-2); --workflow-count-fill: var(--pg-warning-text); color: var(--workflow-status-color); }
  &.workflow-entry--queued { --workflow-status-color: var(--el-color-primary-light-3); --workflow-count-fill: var(--pg-accent-text); }
  &.workflow-entry--stale { --workflow-status-color: var(--el-text-color-secondary); }
  /* A workflow is running: the breathing dot, at the corner the count badge
     does not use. */
  &.workflow-entry--running::after {
    content: ""; position: absolute; right: 3px; bottom: 3px; width: 6px; height: 6px; border-radius: 50%;
    background: var(--workflow-status-color); pointer-events: none; animation: var(--pg-breathe);
  }
}
.workflow-rail-count {
  position: absolute; top: -4px; right: -5px; min-width: 18px; height: 18px; box-sizing: border-box;
  display: inline-flex; align-items: center; justify-content: center; padding: 0 3px;
  border: 2px solid var(--el-bg-color-page); border-radius: var(--pg-radius-control); background: var(--workflow-count-fill);
  color: var(--el-bg-color); font-size: var(--pg-font-note); line-height: 1; font-weight: 700; font-variant-numeric: tabular-nums;
  pointer-events: none; z-index: 1;
}
.workflow-entry--stale .workflow-rail-count { background: var(--el-bg-color); color: var(--el-text-color-secondary); box-shadow: inset 0 0 0 1px var(--el-border-color); }
/* A count at the corner: 16 high with no ring round it (boards 08 and 00). */
.rail-count {
  position: absolute; top: -2px; right: -2px; min-width: 16px; height: 16px; box-sizing: border-box;
  display: inline-flex; align-items: center; justify-content: center; padding: 0 4px;
  border-radius: var(--pg-radius-control); background: var(--pg-accent-text);
  color: var(--el-bg-color); font-size: 0.75rem; line-height: 1rem; font-weight: 600; font-variant-numeric: tabular-nums;
  pointer-events: none; z-index: 1;
}

/* Web services (ui-details 50): a breathing dot while one is being built or
   started, a still red one when one failed, at the corner the count does not use. */
.web-entry { position: relative; overflow: visible; }
.web-news { order: 2; flex: none; padding: 1px 6px; border-radius: var(--pg-radius-tag); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 500; white-space: nowrap; }
.web-news.confirm { background: var(--pg-accent-wash); color: var(--pg-accent-text); }
.web-news.failed { color: var(--pg-danger-text); }
.web-icon { width: 18px; height: 18px; }
.rail-dot { position: absolute; right: 3px; bottom: 3px; pointer-events: none; }
.rail-dot.failed { width: 6px; height: 6px; border-radius: 50%; background: var(--el-color-danger); }
@media (forced-colors: active) { .rail-dot { forced-color-adjust: none; } }

/* Phone-wide the rail is drawn in the session drawer (board 13): the same
   buttons two to a row and 44 high, each with its name written beside the
   icon — there is no hover to ask on a touch screen. The name is the
   button's own label, so the two cannot disagree. */
.rail.in-drawer {
  display: grid;
  grid-template-columns: 1fr 1fr;
  flex: none;
  gap: 0 4px;
  padding: 0;
  border-left: 0;
  background: transparent;

  .rail-btn {
    justify-content: flex-start;
    gap: 10px;
    width: auto;
    min-width: 0;
    height: 44px;
    margin: 0;
    padding: 0 8px;
    font: inherit;
    font-size: 0.875rem;
    line-height: 1.375rem;
  }

  .rail-btn > * {
    flex: none;
  }

  .rail-btn::after {
    content: attr(aria-label);
    flex: 1 1 auto;
    min-width: 0;
    overflow: hidden;
    text-align: left;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  /* Its name says how many run as well, which is more than half a row holds. */
  .web-entry::after { content: attr(data-name); }

  /* While something wants the person, Web services take the first row whole,
     with what it is at the row's end (ui-details 66). */
  .web-row.wide { grid-column: 1 / -1; }

  /* The counts sit at the row's end instead of on the icon's corner. */
  .rail-count,
  .rail-dot,
  .workflow-rail-count {
    position: static;
    order: 2;
    border: 0;
  }
}

.hub-sheet {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;

  /* The tab body fills what the strip leaves. */
  > :not(.sheet-head) {
    flex: 1 1 0;
    min-height: 0;
  }
}

/* A kept-alive tab body: the flex sizing comes from the .hub-sheet child rule
   above; the pane passes the height through to whichever tenant it wraps. */
.hub-pane {
  display: flex;
  flex-direction: column;
  min-width: 0;

  > * {
    flex: 1 1 0;
    min-width: 0;
    min-height: 0;
  }
}

/* The empty workspace: a watermark plus the add menu as tiles. Centred and
   quiet — it is a doorstep, not a dashboard. Centred by the auto margins
   above the watermark and under the tiles rather than by justify-content:
   when the window is too short for it, those margins come to nothing and it
   scrolls from its top, instead of being cut off at both ends. */
.hub-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 20px;
  padding: 24px 16px;
  overflow-y: auto;
}

.hub-empty-title {
  max-width: 30em;
  margin: auto 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  text-align: center;
}
/* What opens here, then where else things come from: a sentence a line, each
   wrapping on its own when the dock is narrow. The first is the lead. */
.hub-empty-title > span {
  display: block;
  text-wrap: balance;
}
.hub-empty-lead {
  margin-bottom: 2px;
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  font-weight: 600;
}

/* Two across while each still has 9.25rem, one above the other when the
   dock is narrower than that; never wider than two of 11.5rem. The columns
   are counted by their least width (a 1fr maximum is not a length), so a
   phone keeps the two side by side. In rem, so a larger text size widens
   them. */
.hub-empty-tiles {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 9.25rem), 1fr));
  gap: 12px;
  width: min(100%, calc(23rem + 12px));
  margin-bottom: auto;
}

/* A card the whole of which is the button: the mark on its base, the name,
   and the line that says what it opens. At rest it stands on the sheet (the
   lifted surface and its line on a dark skin, where a shadow shows nothing);
   under the pointer or keyboard focus its base takes the accent, and under
   the pointer it rises a pixel, as the starter cards do. */
.tile {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 12px;
  min-width: 0;
  padding: 20px 14px 18px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color-overlay);
  box-shadow: var(--pg-shadow-raised);
  color: var(--el-text-color-primary);
  font: inherit;
  text-align: center;
  cursor: pointer;
  transition:
    border-color var(--pg-transition),
    box-shadow var(--pg-transition),
    translate var(--pg-transition);

  &:hover {
    border-color: var(--pg-accent-line);
    box-shadow: var(--pg-shadow-float);
    translate: 0 -1px;
  }

  /* Under the press the tile sets down: the lift goes, and it is one step
     deeper, as a row is (styles/_press.scss; its hover's shadow would
     otherwise hide that rule's veil). */
  &:active {
    translate: none;
    box-shadow: inset 0 0 0 100vmax var(--pg-press);
  }
}

.tile-mark {
  display: flex;
  align-items: center;
  justify-content: center;
  flex: none;
  width: 48px;
  height: 48px;
  border-radius: var(--pg-radius-card);
  background: var(--pg-float-fill-strong);
  color: var(--el-text-color-primary);
  transition:
    background-color var(--pg-transition),
    color var(--pg-transition);

  .tile:hover &,
  .tile:focus-visible & {
    background: var(--pg-accent-wash);
    color: var(--pg-accent-text);
  }
}

.tile-text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
  max-width: 100%;
}

.tile-name {
  overflow: hidden;
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.tile-hint {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  text-wrap: balance;
  overflow-wrap: anywhere;
}

/* Reduced motion: the card does not rise; its line and its base still answer. */
@media (prefers-reduced-motion: reduce) {
  .tile:hover {
    translate: none;
  }
}

.sheet-head {
  display: flex;
  align-items: center;
  flex: none;
  flex-wrap: wrap;
  gap: 0 6px;
  box-sizing: border-box;
  min-height: 44px;
  padding: 5px 7px;
  border-bottom: 1px solid var(--el-border-color-extra-light);
  background: var(--el-bg-color-page);
  container: preview-toolbar / inline-size;
}

.tab-group, .tabstrip, .tab-item, .window-actions, .preview-controls {
  display: flex;
  align-items: center;
  min-width: 0;
}
.tab-group { flex: 1 1 0; }
.tab-group :deep(.el-dropdown) { flex: none; margin-inline-start: 3px; }
.tabstrip {
  flex: 0 1 auto;
  gap: 3px;
  overflow-x: auto;
  overscroll-behavior-x: contain;
  scrollbar-width: none;
  &::-webkit-scrollbar { display: none; }
}
.tab-item {
  position: relative;
  flex: none;
  box-sizing: border-box;
  min-width: 6rem;
  max-width: 12rem;
  border-radius: var(--pg-radius-control);
  color: var(--el-text-color-secondary);
  transition: color var(--pg-transition), background-color var(--pg-transition);

  &:hover { background: var(--el-fill-color-light); color: var(--el-text-color-primary); }
  &.on {
    background: var(--el-fill-color);
    color: var(--el-text-color-primary);
    box-shadow: inset 0 0 0 1px var(--el-border-color-lighter);
  }
}
.tab, .tab-close, .head-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  box-sizing: border-box;
  border: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  cursor: pointer;
}
.tab {
  justify-content: flex-start;
  flex: 1;
  min-width: 0;
  height: 32px;
  gap: 7px;
  padding: 0 9px;
  border-radius: inherit;
  font-size: var(--pg-font-ui);
  &:focus-visible { outline-offset: -2px; }
  > svg { flex: none; }
}
.tab-item:has(.tab-close) > .tab { padding-inline-end: 4px; }
.tab.on { font-weight: 550; }
.tab-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.tab-favicon { width: 15px; height: 15px; flex: none; object-fit: contain; }

.tab-close {
  flex: none;
  width: 22px;
  height: 24px;
  margin-inline-end: 3px;
  border-radius: var(--pg-radius-tag);
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  opacity: 0;
  &:hover { background: var(--el-fill-color-darker); color: var(--el-text-color-primary); }
}
.tab-item:is(:hover, :focus-within, .on) .tab-close { opacity: 1; }

.window-actions { flex: none; gap: 2px; }
.head-btn, .tab.add {
  flex: none;
  width: 30px;
  height: 30px;
  padding: 0;
  justify-content: center;
  border-radius: var(--pg-radius-control);
  color: var(--el-text-color-regular);
  &:hover { color: var(--el-text-color-primary); background: var(--el-fill-color); }
  &:focus-visible { outline-offset: -2px; }
}
.head-btn[aria-pressed=true], .head-btn.close-window { background: var(--el-fill-color); }
.head-btn[aria-pressed=true] { color: var(--pg-accent-text); }
.head-btn.close-window:hover { background: var(--el-fill-color-darker); }
.head-btn svg { display: block; }
.head-btn.strip-page {
  width: 21px;
  color: var(--el-text-color-secondary);
  &:disabled { opacity: 0.32; cursor: default; background: transparent; }
}
.preview-controls { flex: none; }
.preview-controls:empty { display: none; }
@container preview-toolbar (max-width: 34rem) {
  /* At phone width, lease and preview actions get their own space. */
  .preview-controls:not(:empty) { order: 1; flex: 1 0 100%; justify-content: flex-end; }
  .window-actions { gap: 0; }
  .tab-item { min-width: 5rem; max-width: 9rem; }
}
@media (pointer: coarse) {
  .tab, .head-btn, .tab.add { min-height: 40px; }
  .tab-close { width: 28px; height: 30px; }
}

/* A delegated run still in flight: the same pulsing dot the subagent card's
   own header uses, so the strip and the card agree on what "running" is. */
.tablive {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--el-color-primary);
  flex: 0 0 auto;
  animation: var(--pg-breathe);
}

@media (prefers-reduced-motion: reduce) {
  .tablive {
    animation: none;
  }
}

.dock.immersive {
  position: absolute;
  inset: 0;
  margin: 0;
  border: 0;
  transition: none;
  .sheet-head { min-height: 44px; padding-right: 12px; }
}
.dock.canvas-workspace {
  min-height: 0;
  border: 0;
  transition: none;
}
/* Phone-wide the open sheet is the whole window: there is nothing beside it
   to drag its edge against. And the dock's width does not ease there — shut,
   it is nothing, and easing toward that squeezed the conversation into a
   sliver for the length of the transition. */
@media (max-width: 599px) {
  .dock { transition: none; }
  .dock.open:not(.immersive) .grip { display: none; }
}
@media (max-width: 720px) {
  /* A split pane has no useful reading width on a phone. Keep the same
     close control and rail while showing the selected sheet over the chat. */
  .dock.open:not(.immersive) {
    position: fixed;
    inset: 0 0 0 auto;
    z-index: 75;
    width: 100vw !important;
    height: 100dvh !important;
    margin: 0;
    background: var(--el-bg-color);
  }
  .dock.immersive .sheet-head { padding-right: 4px; }
}
</style>
