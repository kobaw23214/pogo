import { computed, nextTick, onBeforeUnmount, provide, reactive, ref, useId, watch } from "vue";
import { usePhoneLayout } from "@/agent/phoneLayout";
import { MOTION_EASE, MOTION_MID_MS, MOTION_SLOW_MS } from "@/agent/motionTokens";
import { agentDisplayName, sessionDisplayName } from "@/agent/superAssistantName";
import type { OfficeViewContext } from "@/agent/officeImmersion";
import { shouldRevealCreatedAgentWorkflow } from "@/agent/agentWorkflowWorkspace";
import { webServiceLink } from "@/agent/webServiceLinks";
import type { OpenWebServiceRequest } from "@/api/webServices";
import { agentWorkflowNavigationKey, validAgentWorkflowId, type AgentWorkflowLocation } from "@/agent/agentWorkflowNavigation";
import { useImmersiveBrowser } from "@/agent/useImmersiveBrowser";
import { BrowserImmersionPolicy, type BrowserRevealRequest } from "@/agent/browserView";
import { browserSheetVisible } from "@/agent/browserSheets";
import { BrowserFocusPolicy } from "@/agent/browserFocus";
import { BrowserTabClosures } from "@/agent/browserTabClose";
import { citeFaviconKey, createCiteFavicons } from "@/agent/citeFavicon";
import { migrateBrowserStorage } from "@/agent/browserBookmarks";
import { closeTab, migrateSheet, openTab, HTML_PREFIX, restoreTabs, SHEET_KEY, TABS_KEY, TENANT_KEY, siteTabId, unitTabId, workspacePreviewTabId, type DockTab, type StoredTabs } from "@/components/dockSheets";
import { api } from "@/api/client";
import { isDelegatedEmbed } from "@/api/delegated";
import type { PanelInfo } from "@/api/types";
import type { PageStateApi } from "./usePageState";
import type { AttachmentsApi } from "./useAttachments";

export type HTMLBrowserPreviewRequest = { url: string; id: string; sessionId: string };

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "embedded" | "storeKey" | "isStudio" | "sessions" | "current" | "studioAgent" | "t" |
    "studioAgentId" | "stream" | "showFlash" | "viewClosed"> &
  Pick<AttachmentsApi,
    "cancelPendingAnswerFile" | "cancelPendingTaskNavigation">;

// The right-hand dock and the page layout: sheets, hub tabs and browser state, office previews,
// citation favicons, the sidebar's collapsed state and the immersive modes.
export function useDock(page: Needs) {
  const {
    embedded, storeKey, isStudio, sessions, current, studioAgent, t, studioAgentId, stream, showFlash,
    viewClosed, cancelPendingAnswerFile, cancelPendingTaskNavigation
  } = page;

  let websiteOpenSequence = 0;

  // Sidebar collapse, persisted: anyone who folds it away wants it to stay that
  // way on the next visit.
  const sidebarPreference = embedded ? storeKey("pogo:sidebar-collapsed") : "pogo:sidebar-collapsed";
  const narrowAgentPage = isStudio && window.matchMedia("(max-width: 720px)").matches;
  // Under 600 wide the page is one column (board 13): the session list is a
  // drawer the top bar's menu button opens, and the two icon rails are gone.
  // There `collapsed` means the drawer is shut. It starts shut, and opening it
  // is a passing thing, not the preference the wide page remembers.
  const phone = usePhoneLayout();
  const preferCollapsed = () => (embedded ? localStorage.getItem(sidebarPreference) !== "0" : localStorage.getItem(sidebarPreference) === "1");
  const collapsed = ref(phone.value || narrowAgentPage || preferCollapsed());
  watch(collapsed, (v) => { if (!phone.value) localStorage.setItem(sidebarPreference, v ? "1" : "0"); });
  watch(phone, (isPhone) => { collapsed.value = isPhone || preferCollapsed(); }, { flush: "sync" });

  const sidebarEl = ref<HTMLElement | null>(null);
  const sidebarFullEl = ref<HTMLElement | null>(null);
  const mainEl = ref<HTMLElement | null>(null);
  const immersiveChatId = useId();
  const immersive = useImmersiveBrowser(mainEl, dismissAutomaticImmersion);
  const workflowFloating = useImmersiveBrowser(mainEl, exitWorkflowImmersive, {
    fullscreen: false,
    focusSurface: () => mainEl.value?.closest(".shell")?.querySelector<HTMLElement>('[data-testid="agent-workflow-canvas"]') ?? null,
  });
  const { active: browserImmersive, motionPhase: immersiveMotionPhase, interacting: immersiveInteracting, fullscreen: browserFullscreen } = immersive;
  const immersiveTitle = computed(() => sessionDisplayName(studioAgent.value, sessions.value.find(s => s.id === current.value)?.title ?? "", t) || agentDisplayName(studioAgent.value, t) || t("immersiveBrowser.chat"));
  watch(current, () => immersive.exit(false));

  // Both directions slide — as a FLIP transform via WAAPI, never a
  // width transition: animating width/flex-basis re-lays out the whole
  // unvirtualized conversation every frame (that was the expand stutter).
  // Both directions flip the layout FIRST (one reflow, on the click frame) and
  // then replay the motion into place with transforms only. Collapsing used to
  // do it the other way around (slide, then flip) and the end-of-slide flip
  // snapped the main column 194px wider in one frame — the visible "卡一下".
  // The timing is board 32's: something that changes the layout arrives in
  // 240 ms and leaves one step faster, in 180, on the one curve (the sidebar's
  // crossfade in AgentSidebar.vue uses the same two tokens). With "reduce
  // motion" on nothing slides: the layout flips and the crossfade is all there is.
  const SLIDE_DX = 260 - 56; // sidebar width minus the collapsed rail width
  const SLIDE_IN: KeyframeAnimationOptions = { duration: MOTION_SLOW_MS, easing: MOTION_EASE };
  const SLIDE_OUT: KeyframeAnimationOptions = { duration: MOTION_MID_MS, easing: MOTION_EASE };
  const stillMotion = () => typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;

  async function expandSidebar() {
    if (!collapsed.value) return;
    collapsed.value = false;
    await nextTick();
    // The drawer slides by its own rule and lies over the page: nothing else moves.
    if (phone.value || stillMotion()) return;
    const from = { transform: `translateX(${-SLIDE_DX}px)` };
    const to = { transform: "translateX(0)" };
    sidebarEl.value?.animate([from, to], SLIDE_IN);
    mainEl.value?.animate([from, to], SLIDE_IN);
  }

  async function collapseSidebar() {
    if (collapsed.value) return;
    // Flip to the collapsed layout first (one reflow, on the click frame). The
    // wide layer keeps its fixed 260px box and the aside no longer clips it, so
    // right after the flip it still covers exactly the pixels it did before the
    // click — the flip frame is visually identical to the old layout.
    collapsed.value = true;
    await nextTick();
    if (phone.value || stillMotion()) return;
    // Then replay the motion with transforms only: the wide layer slides off to
    // the left while crossfading out (the CSS opacity transition started at the
    // flip), revealing the rail underneath; the main column replays from
    // +SLIDE_DX, its right edge clipped by the shell, so it visibly follows the
    // sidebar's trailing edge into place. The animation's end state IS the
    // layout, so nothing snaps at the end; nothing re-lays out per frame.
    sidebarFullEl.value?.animate(
      [{ transform: "translateX(0)" }, { transform: `translateX(${-SLIDE_DX}px)` }],
      SLIDE_OUT,
    );
    mainEl.value?.animate(
      [{ transform: `translateX(${SLIDE_DX}px)` }, { transform: "translateX(0)" }],
      SLIDE_OUT,
    );
  }

  // The right dock holds workspace files, the tabbed hub, shortcuts, background
  // tasks, workflows and skills. Which sheet is open persists; the hub's strip
  // (pinned shell/panel tabs plus any opened subagent tabs) persists alongside it. migrateSheet and
  // restoreTabs fold every id older builds wrote onto this pair, both
  // idempotent so downgrades cannot strand anyone.
  const stored = migrateSheet({
    sheet: localStorage.getItem(storeKey(SHEET_KEY)),
    // The legacy keys are account-wide, so Studio does not even read them: an
    // old build's dock state belongs to the classic workbench, not to an Agent.
    legacyFiles: !isStudio && localStorage.getItem("pogo:files-open") === "1",
    legacyShell: !isStudio && localStorage.getItem("pogo:shell-open") === "1",
  });
  const activeSheet = ref<string | null>(isDelegatedEmbed ? null : stored.sheet);
  const internalWorkflowSelection = ref<AgentWorkflowLocation & { sequence: number }>();
  const internalWorkflowSequence = { value: 0 };
  provide(agentWorkflowNavigationKey, {
    agentId: () => studioAgentId || undefined,
    open(location) {
      if (!isStudio || !validAgentWorkflowId(location.workflowId) || location.runId && !validAgentWorkflowId(location.runId)) return;
      internalWorkflowSelection.value = { ...location, sequence: ++internalWorkflowSequence.value };
      selectActiveSheet("workflows");
    },
  });
  watch(stream.agentWorkflowUpdate, update => {
    if (!update || !isStudio || !shouldRevealCreatedAgentWorkflow(update, activeSheet.value, studioAgentId, current.value)) return;
    internalWorkflowSelection.value = { workflowId: update.workflowId, sequence: ++internalWorkflowSequence.value };
    selectActiveSheet("workflows");
  });
  // Deliberately not persisted — see DockArea's maximized comment.
  const hubMaximized = ref(false);
  // The conversation stays beside the workflow by default. Explicit immersion
  // only repositions the same main element; its draft and stream stay mounted.
  const workflowWorkspaceOpen = ref(false), workflowImmersiveRequested = ref(false);

  function exitWorkflowImmersive() { workflowImmersiveRequested.value = false; }

  function readStoredTabs(): StoredTabs {
    try {
      return JSON.parse(localStorage.getItem(storeKey(TABS_KEY)) ?? "{}") as StoredTabs;
    }
    catch {
      return {};
    }
  }

  // The workspace's whole strip is user state now — nothing is auto-pinned, so
  // what was open comes back as it was, independently of the panel catalog.
  const hubTabs = ref<DockTab[]>([]);
  const hubActiveTab = ref<string | null>(stored.tab);
  const visibleHubTabs = computed(() => hubTabs.value.filter(tab => browserSheetVisible(tab, current.value) &&
    (tab.kind !== "sentinel" || !isStudio || tab.agentId === studioAgentId) &&
    (tab.kind !== "task" || isStudio && tab.agentId === studioAgentId)));
  const browserSelections = ref<Record<string, string | null>>({});
  const browserBusy = ref(false);
  const browserClosingTabs = reactive(new Map<string, string>());
  const browserClosingTabIds = computed(() => visibleHubTabs.value.filter(tab => {
    const binding = tab.browserBinding;
    return binding && browserClosingTabs.has(JSON.stringify([binding.sessionId, binding.context_ref, binding.tab_id]));
  }).map(tab => tab.id));
  const browserMutationBusy = computed(() => browserBusy.value || [...browserClosingTabs.values()].some(sid => sid === current.value));
  const browserContexts = new Map<string, string>();
  const browserGenerations = new Map<string, { context: string; generation: number }>();
  const browserReadySession = ref<string | null>(null);
  const browserRestoreError = ref("");
  const browserRestoring = computed(() => !!current.value && browserReadySession.value !== current.value);
  const browserRestoreAttempts = { value: 0 };
  const browserSessionEpoch = { value: 0 };
  const manuallySelectedRecovery: { value: string | null } = { value: null };
  const browserReadEpoch = { value: 0 };
  const browserReadController: { value: AbortController | undefined } = { value: undefined };
  const browserPoll: { value: ReturnType<typeof setTimeout> | undefined } = { value: undefined };

  const browserTabClosures = new BrowserTabClosures();
  const browserImmersionPolicy = new BrowserImmersionPolicy();
  const browserFocusPolicy = new BrowserFocusPolicy();
  const pendingBrowserReveal = ref<BrowserRevealRequest>();
  const fileOfficeView = ref<OfficeViewContext | null>(null);
  const officeImmersionEpoch = { value: 0 };
  let dockRestored = false;

  function dismissAutomaticImmersion() {
    officeImmersionEpoch.value += 1;
    browserFocusPolicy.manual();
    browserImmersionPolicy.manualExit(current.value, stream.run.value.run_id);
    pendingBrowserReveal.value = undefined;
  }

  function applyStoredTabs(storedTabs: StoredTabs, legacyTenant: string | null) {
    const { tabs, active } = restoreTabs({ ...storedTabs, legacyTenant }, panels.value);
    hubTabs.value = tabs.filter(tab => tab.kind !== "task" || isStudio && tab.agentId === studioAgentId);
    browserSelections.value = storedTabs.browserActive ?? {};
    const visible = current.value ? visibleHubTabs.value : hubTabs.value;
    const preferred = current.value ? browserSelections.value[current.value] : active;
    hubActiveTab.value = visible.find(tab => tab.id === preferred)?.id
      ?? visible.find(tab => tab.id === active)?.id ?? visible[0]?.id ?? null;
  }

  async function restoreDock(loadPanels: () => Promise<void>) {
    if (isDelegatedEmbed) return;
    dockRestored = false;
    try {
      const tabsKey = storeKey(TABS_KEY);
      const legacyTenant = stored.tab ?? (isStudio ? null : localStorage.getItem(TENANT_KEY));
      applyStoredTabs(readStoredTabs(), legacyTenant);
      const initialTabs = hubTabs.value;
      const initialActive = hubActiveTab.value;
      const panelsLoaded = loadPanels();
      // Old panel URLs use the catalog once. Already-migrated docks can accept
      // and persist tab changes immediately, even with a slow panel server.
      if (localStorage.getItem(`${tabsKey}:native-only:v1`) !== "done") await panelsLoaded;
      if (viewClosed.value) return;
      const migrated = await migrateBrowserStorage(localStorage, tabsKey, panels.value, window.location.origin, api.migrateBrowserURLs, legacyTenant);
      if (viewClosed.value) return;
      const backupKey = `${tabsKey}:native-sheets:v2:backup`;
      if (!localStorage.getItem(backupKey)) localStorage.setItem(backupKey, JSON.stringify(migrated));
      dockRestored = true;
      // A task link, browser event or user action may have selected a new tab
      // during migration. Keep those changes, including tabs the user closed.
      if (hubTabs.value === initialTabs && hubActiveTab.value === initialActive) applyStoredTabs(migrated, legacyTenant);
      else persistTabs();
      if (!isStudio) localStorage.removeItem(TENANT_KEY);
    } catch (err) {
      if (!viewClosed.value) showFlash(t("nativeBrowser.migrationFailed", { message: err instanceof Error ? err.message : String(err) }));
    }
  }

  // The right panel opening or closing (ui-details 33): the dock's sheet
  // slides by a transform (components/DockArea.vue) and the conversation
  // follows the same way. Its column is narrower or wider at once — one
  // layout, on the frame of the click — and what is in it glides the half of
  // the difference it has to move, instead of being laid out again on every
  // frame of a width transition. The transcript and the composer move, each
  // on its own: the block that holds them carries the ground they are drawn
  // on, and must not uncover the shell's.
  let dockGlide = 0;
  watch(activeSheet, (now, was) => {
    if (!!now === !!was) return;
    const main = mainEl.value;
    if (!main || phone.value || stillMotion()) return;
    // Before the page is drawn again: the width the conversation had.
    const before = main.getBoundingClientRect().width;
    void nextTick(() => {
      const after = main.getBoundingClientRect().width;
      // Nothing to follow when the sheet lies over the conversation, or covers it whole.
      if (!before || !after || Math.abs(before - after) < 1) return;
      const chat = main.querySelector<HTMLElement>(":scope > .chat");
      if (!chat) return;
      const from = { transform: `translateX(${(before - after) / 2}px)` }, to = { transform: "translateX(0)" };
      // What glides starts outside its column — on a close, half a sheet to
      // the left, which is where the sidebar is — so the column cuts it for
      // as long as it moves. (Not for good: a menu that opens out of the
      // column is not to be cut.)
      const run = ++dockGlide;
      chat.style.overflow = "clip";
      const moving = [...chat.children].flatMap((part) => (part instanceof HTMLElement && typeof part.animate === "function" ? [part.animate([from, to], now ? SLIDE_IN : SLIDE_OUT)] : []));
      const settle = () => { if (run === dockGlide) chat.style.overflow = ""; };
      if (!moving.length) { settle(); return; }
      void Promise.allSettled(moving.map((animation) => animation.finished)).then(settle);
    });
  });

  watch(activeSheet, (v, previous) => {
    if (isDelegatedEmbed) return;
    if (v) localStorage.setItem(storeKey(SHEET_KEY), v);
    else localStorage.removeItem(storeKey(SHEET_KEY));
    // Expanded workspaces are temporary and never carry into another sheet.
    if (v !== previous) hubMaximized.value = false;
  });
  function persistTabs() {
    if (isDelegatedEmbed || !dockRestored) return;
    if (current.value) browserSelections.value[current.value] = hubActiveTab.value;
    // Favicon bytes are transient display metadata supplied by live state.
    // Keeping them out of browser storage avoids accumulating image payloads
    // for every conversation in the persisted tab strip.
    const out: StoredTabs = { open: hubTabs.value.map(({ favicon: _favicon, htmlPreviewId: _htmlPreviewId, websiteOpenRequest: _websiteOpenRequest, ...tab }) => tab.kind === "html" || tab.kind === "website" ? { ...tab, url: undefined } : tab), active: hubActiveTab.value, browserActive: browserSelections.value };
    localStorage.setItem(storeKey(TABS_KEY), JSON.stringify(out));
  }
  watch([hubTabs, hubActiveTab], persistTabs);
  // Rewrite the migrated sheet id now rather than waiting for the first change,
  // so a session that never touches the dock still leaves the new keys behind.
  if (!isDelegatedEmbed) {
    if (activeSheet.value) localStorage.setItem(storeKey(SHEET_KEY), activeSheet.value);
    else localStorage.removeItem(storeKey(SHEET_KEY));
    if (!isStudio) {
      localStorage.removeItem("pogo:files-open");
      localStorage.removeItem("pogo:shell-open");
    }
  }

  // The outer strip is the browser's tab shell. A Sheet binds one Page in the
  // same context; selecting it is an observation, never a tab-switch command.
  const citationFavicons = createCiteFavicons();
  provide(citeFaviconKey, { ...citationFavicons, get: source => stream.switching.value ? undefined : citationFavicons.get(source) });
  let citationIconController: AbortController | undefined;
  watch(current, sid => {
    browserSessionEpoch.value++;
    browserFocusPolicy.reset();
    citationIconController?.abort();
    citationFavicons.clear();
    browserReadySession.value = null;
    browserRestoreError.value = "";
    browserRestoreAttempts.value = 0;
    manuallySelectedRecovery.value = null;
    if (!sid) return;
    const controller = new AbortController(); citationIconController = controller;
    // This metadata read works even when Chromium has expired or is offline.
    const timer = setTimeout(() => controller.abort(), 10000);
    void api.browserIcons(sid, controller.signal).then(result => {
      if (current.value === sid && citationIconController === controller && !controller.signal.aborted && Array.isArray(result.icons)) citationFavicons.hydrate(result.icons);
    }).catch(() => { /* Optional display metadata never blocks conversation reads. */ }).finally(() => clearTimeout(timer));
  }, { flush: "sync" });
  onBeforeUnmount(() => citationIconController?.abort());

  function stopBrowserDiscovery() {
    browserReadEpoch.value++;
    clearTimeout(browserPoll.value);
    browserReadController.value?.abort();
  }

  // A drawer is for getting somewhere: once a panel opens or another
  // conversation is on the page, it has done its job.
  watch([activeSheet, current], () => { if (phone.value) collapsed.value = true; });

  function selectActiveSheet(value: string | null) {
    cancelPendingAnswerFile.value();
    cancelPendingTaskNavigation.value();
    browserFocusPolicy.manual();
    activeSheet.value = value;
  }

  const htmlBrowserCapabilities = new Map<string, HTMLBrowserPreviewRequest>();
  function releaseHTMLBrowserCapability(tabID: string) {
    const request = htmlBrowserCapabilities.get(tabID);
    if (!request) return;
    htmlBrowserCapabilities.delete(tabID);
    void api.revokeHTMLPreview(request.sessionId, request.id).catch(() => {});
  }
  function claimHTMLBrowserCapability(tabID: string, capabilityID: string) {
    const tab = hubTabs.value.find(item => item.id === tabID && item.kind === "html");
    if (!tab || tab.htmlPreviewId !== capabilityID) return;
    htmlBrowserCapabilities.delete(tabID);
    hubTabs.value = hubTabs.value.map(item => {
      if (item.id !== tabID) return item;
      const { url: _url, htmlPreviewId: _htmlPreviewId, ...rest } = item;
      return rest;
    });
  }
  async function openCurrentHTMLPreviewBrowser(request: HTMLBrowserPreviewRequest & { path: string }) {
    let accepted = false;
    try {
      if (viewClosed.value || request.sessionId !== current.value || !/^[a-f0-9]{32}$/.test(request.id)
        || !/^\/api\/html-previews\/[a-f0-9]{64}\//.test(request.url) || !request.path) return;
      browserFocusPolicy.manual();
      const id = HTML_PREFIX + request.sessionId + ':' + request.path;
      const existing = hubTabs.value.find(tab => tab.kind === 'html' && tab.id === id);
      if (!existing) {
        const tab: DockTab = { id, kind: 'html', label: request.path.split('/').pop() || request.path, path: request.path, parentSession: request.sessionId, url: request.url, htmlPreviewId: request.id, closable: true };
        htmlBrowserCapabilities.set(id, request);
        hubTabs.value = openTab(hubTabs.value, tab);
        accepted = true;
      }
      hubAt.value = null; hubActiveTab.value = id; activeSheet.value = 'hub';
    } finally {
      if (!accepted) void api.revokeHTMLPreview(request.sessionId, request.id).catch(() => {});
    }
  }

  watch(() => hubTabs.value.map(tab => tab.id), ids => {
    const live = new Set(ids);
    for (const id of htmlBrowserCapabilities.keys()) if (!live.has(id)) releaseHTMLBrowserCapability(id);
  });

  function renameHubTab(id: string, label: string) {
    const at = hubTabs.value.findIndex((t) => t.id === id);
    if (at >= 0 && label.trim()) hubTabs.value[at].label = label.trim().slice(0, 48);
    // Re-seal the array so the persistence watch sees the rename — an in-place
    // property write never reaches it, and a title is worth keeping.
    hubTabs.value = [...hubTabs.value];
  }

  // A browser tab's committed URL, remembered on the tab: the strip's persisted
  // state then restores the page the tab was actually on across a reload, not
  // the one it was opened with. Panel tabs are skipped — their path is the
  // reverse-proxied prefix they mount from, not a place they travelled to.
  function navigateHubTab(id: string, url: string) {
    const at = hubTabs.value.findIndex((t) => t.id === id);
    if (at < 0 || hubTabs.value[at].kind !== "browser") return;
    if (hubTabs.value[at].url === url) return;
    hubTabs.value[at].url = url;
    delete hubTabs.value[at].browserDraft;
    hubTabs.value = [...hubTabs.value];
  }

  function openManagedWebsite(request: OpenWebServiceRequest) {
    if (isDelegatedEmbed || !current.value || request.sessionId !== current.value || stream.switching.value) return;
    if (request.unitId) { openWebUnit({ unitId: request.unitId, label: request.label, open: request.open }); return; }
    const id = siteTabId(request.sessionId, request.serviceId);
    const tab: DockTab = { id, kind: "website", parentSession: request.sessionId, webServiceId: request.serviceId, label: request.label, closable: true,
      ...(request.open ? { websiteOpenRequest: ++websiteOpenSequence } : {}) };
    hubTabs.value = openTab(hubTabs.value, tab); hubActiveTab.value = id; selectActiveSheet("hub");
  }
  function deletedManagedWebsite(request: { sessionId: string; serviceId: string }) {
    if (isDelegatedEmbed || request.sessionId !== current.value || stream.switching.value) return;
    const link = webServiceLink(location.search);
    if (link.sessionId === request.sessionId && link.serviceId === request.serviceId) {
      const url = new URL(location.href);
      url.searchParams.delete("web_service");
      history.replaceState(history.state, "", url.pathname + url.search + url.hash);
    }
    closeServiceTab(siteTabId(request.sessionId, request.serviceId));
  }
  function closeServiceTab(id: string) {
    if (!hubTabs.value.some(item => item.id === id)) return;
    const { active } = closeTab(visibleHubTabs.value, hubActiveTab.value, id);
    hubTabs.value = hubTabs.value.filter(item => item.id !== id);
    hubActiveTab.value = active;
  }
  // A standing service: the account's, whatever the conversation.
  function openWebUnit(request: { unitId: string; label: string; open?: boolean }) {
    if (isDelegatedEmbed || !isStudio) return;
    const id = unitTabId(request.unitId);
    const tab: DockTab = { id, kind: "website", webUnitId: request.unitId, label: request.label, closable: true, ...(request.open === false ? {} : { websiteOpenRequest: ++websiteOpenSequence }) };
    hubTabs.value = openTab(hubTabs.value, tab); hubActiveTab.value = id; selectActiveSheet("hub");
  }
  const deletedWebUnit = (unitId: string) => closeServiceTab(unitTabId(unitId));
  /**
   * A working copy's private preview (ui-details 57): a tab of the right column's "浏览器与终端", in the
   * conversation it is opened from, beside the files rather than over them. `sid` is the conversation
   * whose workspace holds the copy: this one, or one an Agent works in.
   */
  function openWorkspacePreview(request: { sid: string; serviceId: string; root: string; label: string; name: string }) {
    if (isDelegatedEmbed || !current.value || stream.switching.value || !request.sid || !request.serviceId || !request.root) return;
    const id = workspacePreviewTabId(current.value, request.sid, request.serviceId, request.root);
    const tab: DockTab = { id, kind: "workspace-preview", parentSession: current.value, previewSession: request.sid, previewService: request.serviceId, previewRoot: request.root, previewName: request.name, label: request.label, closable: true };
    hubTabs.value = openTab(hubTabs.value, tab); hubActiveTab.value = id; selectActiveSheet("hub");
  }
  /** A conversation's service became a standing one: the tab that shows it shows the unit in its place. */
  function keptManagedWebsite(request: { sessionId: string; serviceId: string; unitId: string; label: string }) {
    const before = siteTabId(request.sessionId, request.serviceId), id = unitTabId(request.unitId);
    if (!hubTabs.value.some(item => item.id === before)) return;
    const tab: DockTab = { id, kind: "website", webUnitId: request.unitId, label: request.label, closable: true, websiteOpenRequest: ++websiteOpenSequence };
    const active = hubActiveTab.value === before;
    hubTabs.value = hubTabs.value.filter(item => item.id !== id).map(item => item.id === before ? tab : item);
    if (active) hubActiveTab.value = id;
  }

  // External panels registered with -web-panel, fetched once at boot (the set is
  // fixed for the life of the server, like skills).
  const panels = ref<PanelInfo[]>([]);

  // A hash route to open the current panel tenant at, set by a starter card that
  // deep-links into it. Not persisted and cleared as soon as the user switches
  // tenant by hand: it describes one navigation, not a preference.
  const hubAt = ref<string | null>(null);

  return {
    phone, collapsed, sidebarEl, sidebarFullEl, mainEl, immersiveChatId, immersive, workflowFloating, browserImmersive,
    immersiveMotionPhase, immersiveInteracting, browserFullscreen, immersiveTitle, expandSidebar,
    collapseSidebar, activeSheet, internalWorkflowSelection, internalWorkflowSequence, hubMaximized,
    workflowWorkspaceOpen, workflowImmersiveRequested, hubTabs, hubActiveTab, visibleHubTabs, browserSelections,
    browserBusy, browserClosingTabs, browserClosingTabIds, browserMutationBusy, browserContexts,
    browserGenerations, browserReadySession, browserRestoreError, browserRestoring, browserRestoreAttempts,
    browserSessionEpoch, manuallySelectedRecovery, browserReadEpoch, browserReadController, browserPoll,
    browserTabClosures, browserImmersionPolicy, browserFocusPolicy, pendingBrowserReveal, fileOfficeView,
    officeImmersionEpoch, dismissAutomaticImmersion, restoreDock, citationFavicons, stopBrowserDiscovery,
    selectActiveSheet, htmlBrowserCapabilities, claimHTMLBrowserCapability, openCurrentHTMLPreviewBrowser,
    renameHubTab, navigateHubTab, openManagedWebsite, deletedManagedWebsite, openWebUnit, deletedWebUnit, keptManagedWebsite, openWorkspacePreview, panels, hubAt,
  };
}

export type DockApi = ReturnType<typeof useDock>;
