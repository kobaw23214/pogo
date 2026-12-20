import { computed, nextTick, onBeforeUnmount, onMounted, provide, watch } from "vue";
import { immersiveWorkspaceAvailable, officeRevealStillSelected, type OfficeRevealRequest } from "@/agent/officeImmersion";
import { isAgentWorkflowWorkspace } from "@/agent/agentWorkflowWorkspace";
import { useWebServiceLinkReveal } from "@/agent/useWebServiceLinkReveal";
import { isWebServiceRecord } from "@/api/webServices";
import { failureText } from "@/api/webServiceErrors";
import { unitRecord, webUnitsApi } from "@/api/webUnits";
import { websiteBrowserRequestCurrent, type WebsiteBrowserRequest } from "@/agent/browserPreviewNavigation";
import { setEnsurePaneHook } from "@/agent/browserView";
import { BrowserNewOperations, browserControlMemory, browserOperationRetrySame, browserSheetID, completeBrowserState, installBrowserLease, observeBrowserControl, reconcileBrowserSheets, reconciledBrowserSelection, retireBrowserControls, targetMatches } from "@/agent/browserSheets";
import { setBrowserFocusHook } from "@/agent/browserFocus";
import { safeSourceURL } from "@/agent/citePreview";
import type { NativeBrowserControl, NativeBrowserState } from "@/agent/nativeBrowser";
import { subagentSessions, type SubagentSession } from "@/agent/timeline";
import { citationFileTarget, informationCitationTarget, citeNavigationKey } from "@/agent/citeNavigation";
import { workspaceFileNavigationKey } from "@/agent/workspaceFileNavigation";
import { webArtifactNavigationKey } from "@/agent/webArtifactNavigation";
import { createAnswerFileNavigation } from "@/agent/answerFileNavigation";
import { closeTab, openTab, SUBAGENT_PREFIX, type DockTab, type OpenSheetRequest } from "@/components/dockSheets";
import { api } from "@/api/client";
import { isDelegatedEmbed } from "@/api/delegated";
import type { HTMLBrowserPreviewRequest } from "@/agent/page/useDock";
import type { PageStateApi } from "./usePageState";
import type { AttachmentsApi } from "./useAttachments";
import type { StudioEntryApi } from "./useStudioEntry";
import type { DockApi } from "./useDock";
import type { SessionListApi } from "./useSessionList";
import type { FilePreviewApi } from "./useFilePreview";
import type { TasksApi } from "./useTasks";
import type { AgentViewProps } from "./useAgentPage";

/** What this area reads from the ones before it. */
type Needs = { props: AgentViewProps } &
  Pick<PageStateApi,
    "studioAgentId" | "current" | "stream" | "viewClosed" | "showFlash" | "t" | "unsupported" |
    "timeline" | "immersiveAttention"> &
  Pick<AttachmentsApi,
    "cancelPendingAnswerFile" | "cancelPendingTaskNavigation" | "cancelPendingSentinelNavigation"> &
  Pick<StudioEntryApi,
    "initialWebsiteLink" | "managedWebsites"> &
  Pick<DockApi,
    "activeSheet" | "workflowWorkspaceOpen" | "browserImmersive" | "workflowFloating" | "immersive" |
    "workflowImmersiveRequested" | "pendingBrowserReveal" | "hubTabs" | "hubActiveTab" |
    "immersiveInteracting" | "immersiveMotionPhase" | "browserImmersionPolicy" |
    "dismissAutomaticImmersion" | "visibleHubTabs" | "fileOfficeView" | "hubMaximized" |
    "officeImmersionEpoch" | "browserFocusPolicy" | "hubAt" | "browserReadySession" | "browserContexts" |
    "browserGenerations" | "browserTabClosures" | "citationFavicons" | "manuallySelectedRecovery" |
    "stopBrowserDiscovery" | "browserMutationBusy" | "browserReadEpoch" | "browserReadController" |
    "browserRestoreError" | "browserRestoreAttempts" | "browserRestoring" | "browserPoll" |
    "browserSelections" | "browserSessionEpoch" | "browserBusy" | "browserClosingTabs" |
    "htmlBrowserCapabilities" | "openManagedWebsite"> &
  Pick<SessionListApi,
    "citationWorkspaceReady" | "informationSource" | "answerFileScope" | "openAnswerHTMLPreview"> &
  Pick<FilePreviewApi,
    "openAttachmentPreview"> &
  Pick<TasksApi,
    "requestedTaskSessionId" | "taskResultLink">;

// The hub and the floating conversation: workflow and website conversations, browser tabs,
// and answer-file navigation.
export function useHub(page: Needs) {
  const {
    props, studioAgentId, current, stream, viewClosed, showFlash, t, unsupported, timeline, immersiveAttention,
    cancelPendingAnswerFile, cancelPendingTaskNavigation, cancelPendingSentinelNavigation, initialWebsiteLink,
    managedWebsites, activeSheet, workflowWorkspaceOpen, browserImmersive, workflowFloating, immersive,
    workflowImmersiveRequested, pendingBrowserReveal, hubTabs, hubActiveTab, immersiveInteracting,
    immersiveMotionPhase, browserImmersionPolicy, dismissAutomaticImmersion, visibleHubTabs, fileOfficeView,
    hubMaximized, officeImmersionEpoch, browserFocusPolicy, hubAt, browserReadySession, browserContexts,
    browserGenerations, browserTabClosures, citationFavicons, manuallySelectedRecovery, stopBrowserDiscovery,
    browserMutationBusy, browserReadEpoch, browserReadController, browserRestoreError, browserRestoreAttempts,
    browserRestoring, browserPoll, browserSelections, browserSessionEpoch, browserBusy, browserClosingTabs,
    htmlBrowserCapabilities, openManagedWebsite, citationWorkspaceReady, informationSource, answerFileScope,
    openAnswerHTMLPreview, openAttachmentPreview, requestedTaskSessionId, taskResultLink
  } = page;

  const workflowCanvasActive = computed(() => isAgentWorkflowWorkspace(activeSheet.value, workflowWorkspaceOpen.value, studioAgentId, browserImmersive.value, workflowWorkspaceOpen.value));
  const floatingConversationActive = computed(() => browserImmersive.value || workflowCanvasActive.value);
  const activeConversation = computed(() => workflowCanvasActive.value ? workflowFloating : immersive);
  const chatMinimized = computed(() => activeConversation.value.minimized.value);
  const chatVisible = computed(() => activeConversation.value.chatVisible.value);
  const restoreVisible = computed(() => activeConversation.value.restoreVisible.value);
  const chatAnimating = computed(() => activeConversation.value.chatAnimating.value);
  const chatMotionPhase = computed(() => activeConversation.value.chatMotionPhase.value);
  const chatManipulating = computed(() => activeConversation.value.manipulating.value);
  const floatingChatStyle = computed(() => activeConversation.value.style.value);
  const workflowConversationOpen = computed(() => workflowCanvasActive.value && workflowFloating.active.value && !workflowFloating.minimized.value);

  function restoreFloatingConversation(focus = false) {
    if (floatingConversationActive.value) void activeConversation.value.restore(focus);
  }
  const websiteLinkRevealed = useWebServiceLinkReveal(initialWebsiteLink, () => ({
    sessionId: current.value, displaySessionId: stream.displaySessionId.value, switching: stream.switching.value, widget: managedWebsites.value,
  }));
  watch(workflowCanvasActive, active => {
    if (active) workflowFloating.enter({ startMinimized: !immersiveAttention.value });
    else if (workflowFloating.active.value || workflowFloating.motionPhase.value === "entering") workflowFloating.exit(false);
  });
  watch(current, () => { workflowImmersiveRequested.value = false; workflowFloating.exit(false); });
  watch(() => props.studioAgentId, () => { workflowWorkspaceOpen.value = false; workflowImmersiveRequested.value = false; workflowFloating.exit(false); });

  let pendingBrowserNew: BrowserNewOperations | undefined;

  watch([pendingBrowserReveal, hubTabs, hubActiveTab, activeSheet, current, immersiveInteracting, browserImmersive, immersiveMotionPhase, () => stream.run.value.run_id], () => {
    const request = pendingBrowserReveal.value;
    if (!request) return;
    if (viewClosed.value || !browserImmersionPolicy.isAllowed(request, current.value, stream.run.value.run_id)) {
      pendingBrowserReveal.value = undefined;
      if (!browserImmersive.value && immersiveMotionPhase.value === "entering") immersive.exit(false);
      return;
    }
    if (browserImmersive.value) { pendingBrowserReveal.value = undefined; return; }
    if (activeSheet.value !== "hub") { dismissAutomaticImmersion(); return; }
    // Let pointer capture and IME composition finish before moving their surface.
    if (immersiveInteracting.value) return;
    if (immersiveMotionPhase.value === "entering") return;
    const selected = visibleHubTabs.value.find(tab => tab.id === hubActiveTab.value);
    const browser = selected?.kind === "browser" && selected.browserBinding && !selected.browserUnavailable ? selected
      : visibleHubTabs.value.find(tab => tab.kind === "browser" && tab.browserBinding && !tab.browserUnavailable);
    // The tool can start before discovery has bound a real Page. Wait for that
    // binding rather than presenting an empty immersive workspace.
    if (!browser) return;
    hubActiveTab.value = browser.id;
    toggleImmersive(true);
  }, { flush: "post" });

  function toggleImmersive(value: boolean) {
    if (!value) { immersive.exit(); return; }
    if (!immersiveWorkspaceAvailable(activeSheet.value, visibleHubTabs.value, hubActiveTab.value, fileOfficeView.value, current.value)) return;
    hubMaximized.value = false;
    immersive.enter();
  }
  async function officeOpened(request: OfficeRevealRequest) {
    const epoch = officeImmersionEpoch.value;
    // The same existing preview/iframe stays in its sheet. Wait for the selected
    // sheet props to settle without reacting again to saves or status polling.
    await nextTick();
    if (epoch !== officeImmersionEpoch.value || viewClosed.value || !officeRevealStillSelected(request, current.value, activeSheet.value, hubActiveTab.value, visibleHubTabs.value, fileOfficeView.value)) return;
    pendingBrowserReveal.value = undefined;
    toggleImmersive(true);
  }
  watch([activeSheet, hubActiveTab, hubTabs, fileOfficeView, immersiveMotionPhase], () => {
    if ((browserImmersive.value || immersiveMotionPhase.value === "entering") && !immersiveWorkspaceAvailable(activeSheet.value, visibleHubTabs.value, hubActiveTab.value, fileOfficeView.value, current.value)) {
      dismissAutomaticImmersion();
      immersive.exit(false);
    }
  });
  async function toggleBrowserFullscreen() {
    if (!(await immersive.toggleFullscreen())) showFlash(t("immersiveBrowser.fullscreenFailed"));
  }

  // A subagent card's anchor opens (or focuses) the run's tab and surfaces the
  // hub. The same anchor twice must not stack tabs — openTab dedups by id.
  function openSubagentSheet(req: OpenSheetRequest) {
    if (isDelegatedEmbed) return unsupported();
    browserFocusPolicy.manual();
    const id = SUBAGENT_PREFIX + req.childSession;
    hubTabs.value = openTab(hubTabs.value, {
      id,
      label: req.label,
      kind: "subagent",
      childSession: req.childSession,
      ...(current.value ? { agentId: req.agentId, parentSession: current.value } : {}),
      closable: true,
    });
    hubActiveTab.value = id;
    hubAt.value = null;
    activeSheet.value = "hub";
  }

  function reconcileBrowserState(state: NativeBrowserState, sid = current.value, removeMissing = false) {
    if (!sid || current.value !== sid || !completeBrowserState(state)) return false;
    const contextRef = state.context_ref!;
    // Only an ordered full discovery may replace a context; late hidden Pane
    // events cannot adopt an old context after a session switch or reconnect.
    if (!removeMissing && (browserReadySession.value !== sid || browserContexts.get(sid) !== contextRef)) return false;
    const known = browserGenerations.get(sid);
    if (known?.context === contextRef && state.generation !== undefined && state.generation < known.generation) return false;
    const filtered = browserTabClosures.filterState(sid, state, removeMissing);
    if (!filtered?.context_ref) return false;
    state = filtered;
    if (removeMissing) retireBrowserControls(sid, contextRef!);
    citationFavicons.observe(state.tabs);
    if (state.generation !== undefined) browserGenerations.set(sid, { context: contextRef, generation: state.generation });
    browserContexts.set(sid, contextRef!);
    observeBrowserControl(sid, state);
    hubTabs.value = reconcileBrowserSheets(hubTabs.value, sid, state, t("nativeBrowser.newTabPageTitle"), removeMissing);
    const focus = !immersiveInteracting.value && removeMissing ? browserFocusPolicy.selection(hubTabs.value, sid, state) : undefined;
    hubActiveTab.value = focus ?? reconciledBrowserSelection(hubTabs.value, hubActiveTab.value, sid, state, manuallySelectedRecovery.value === hubActiveTab.value);
    if (focus) { hubAt.value = null; manuallySelectedRecovery.value = null; activeSheet.value = "hub"; }
    return true;
  }
  async function discoverBrowser() {
    stopBrowserDiscovery();
    const sid = current.value;
    const selected = hubTabs.value.find(tab => tab.id === hubActiveTab.value);
    if (!sid || isDelegatedEmbed || activeSheet.value !== "hub" || selected?.kind === "task" || selected?.kind === "sentinel" || document.hidden || viewClosed.value || browserMutationBusy.value) return;
    const epoch = browserReadEpoch.value;
    const controller = new AbortController(); browserReadController.value = controller;
    const timeout = setTimeout(() => controller.abort(), 15000);
    try {
      const state = await api.browserState(sid, controller.signal);
      if (epoch !== browserReadEpoch.value || current.value !== sid) return;
      if (state.backend !== "native") throw new Error("Browser service unavailable");
      if (!reconcileBrowserState(state, sid, true)) throw new Error("Incomplete browser discovery");
      browserReadySession.value = sid;
      browserRestoreError.value = "";
      browserRestoreAttempts.value = 0;
    } catch {
      if (epoch === browserReadEpoch.value && current.value === sid && browserRestoring.value) {
        browserRestoreAttempts.value++;
        if (browserRestoreAttempts.value >= 3) browserRestoreError.value = t("nativeBrowser.restoreFailed");
      }
    }
    finally {
      clearTimeout(timeout);
      if (epoch === browserReadEpoch.value && current.value === sid && activeSheet.value === "hub" && !viewClosed.value && !browserRestoreError.value) browserPoll.value = setTimeout(() => void discoverBrowser(), 2000);
    }
  }
  function recoverBrowser() {
    browserReadySession.value = null;
    browserRestoreError.value = "";
    browserRestoreAttempts.value = 0;
    if (!browserMutationBusy.value) void discoverBrowser();
  }
  function selectHubTab(id: string) {
    cancelPendingAnswerFile.value();
    cancelPendingTaskNavigation.value();
    browserFocusPolicy.manual();
    manuallySelectedRecovery.value = hubTabs.value.find(tab => tab.id === id)?.browserUnavailable ? id : null;
    hubActiveTab.value = id;
    hubAt.value = null;
    void discoverBrowser();
  }
  watch(current, (sid, previous) => {
    if (previous) browserSelections.value[previous] = hubActiveTab.value;
    stopBrowserDiscovery();
    const retained = visibleHubTabs.value.find(tab => tab.id === hubActiveTab.value && (tab.kind === "task" || tab.kind === "sentinel"));
    const wanted = sid ? browserSelections.value[sid] : null;
    hubActiveTab.value = retained?.id ?? visibleHubTabs.value.find(tab => tab.id === wanted)?.id ?? visibleHubTabs.value[0]?.id ?? null;
    void discoverBrowser();
  });
  watch(activeSheet, () => { void discoverBrowser(); });
  const browserVisibilityChanged = () => { void discoverBrowser(); };
  onMounted(() => document.addEventListener("visibilitychange", browserVisibilityChanged));
  onBeforeUnmount(() => { stopBrowserDiscovery(); document.removeEventListener("visibilitychange", browserVisibilityChanged); });

  async function addHubTab(tab: DockTab): Promise<DockTab | undefined> {
    cancelPendingTaskNavigation.value();
    cancelPendingAnswerFile.value();
    browserFocusPolicy.manual();
    if (tab.kind !== "browser") { hubTabs.value = openTab(hubTabs.value, tab); hubActiveTab.value = tab.id; return; }
    const sid = current.value;
    const sessionEpoch = browserSessionEpoch.value;
    if (!sid) { showFlash(t("nativeBrowser.noSession")); return; }
    if (browserMutationBusy.value) return;
    browserBusy.value = true;
    stopBrowserDiscovery();
    let operationContext: string | undefined;
    try {
      const state = await api.browserState(sid);
      if (current.value !== sid || sessionEpoch !== browserSessionEpoch.value) return;
      if (state.backend !== "native" || !state.context_ref) throw new Error(state.backend !== "native" ? state.error : t("nativeBrowser.unavailable"));
      if (!reconcileBrowserState(state, sid, true)) throw new Error(t("nativeBrowser.restoreFailed"));
      browserReadySession.value = sid;
      browserRestoreError.value = "";
      operationContext = state.context_ref;
      pendingBrowserNew ??= new BrowserNewOperations(sessionStorage);
      const result = await api.browserTabs(sid, { action: "new", context_ref: operationContext, op_id: pendingBrowserNew.get(sid, operationContext) });
      pendingBrowserNew.complete(sid, operationContext);
      if (current.value !== sid || sessionEpoch !== browserSessionEpoch.value) return;
      if (result.context_ref !== operationContext || result.state.context_ref !== operationContext || !completeBrowserState(result.state)
        || !result.state.tabs.some(page => page.id === result.tab_id) || result.state.viewed_tab !== result.tab_id
        || result.state.control !== "human" || !result.lease_token || !Number.isInteger(result.state.control_epoch)) throw new Error(t("nativeBrowser.restoreFailed"));
      // The explicit + response grants only its newly created Page. A delayed
      // receipt cannot overwrite a newer Agent claim or human takeover.
      installBrowserLease(sid, result.context_ref, result.tab_id, result.state.control_epoch, result.lease_token);
      if (!reconcileBrowserState(result.state, sid, true)) throw new Error(t("nativeBrowser.restoreFailed"));
      const binding = { sessionId: sid, context_ref: result.context_ref, tab_id: result.tab_id };
      let created = hubTabs.value.find(item => item.browserBinding?.sessionId === sid && item.browserBinding.context_ref === binding.context_ref && item.browserBinding.tab_id === binding.tab_id);
      if (!created) { created = { ...tab, id: browserSheetID(), browserBinding: binding, url: "about:blank" }; hubTabs.value = [...hubTabs.value, created]; }
      // A starter/bookmark only fills an address draft, never navigates on restore.
      if (tab.url) created.browserDraft = tab.url;
      hubActiveTab.value = created.id;
      return created;
    } catch (err) {
      if (!browserOperationRetrySame(err) && operationContext) pendingBrowserNew?.complete(sid, operationContext);
      if (current.value === sid && sessionEpoch === browserSessionEpoch.value) showFlash(t("nativeBrowser.sheetCreateFailed", { message: err instanceof Error ? err.message : String(err) }), "error");
    } finally { browserBusy.value = false; void discoverBrowser(); }
  }

  async function reopenBrowserTab(id: string, rawURL: string) {
    const previous = hubTabs.value.find(tab => tab.id === id);
    const url = safeSourceURL({ locator: rawURL });
    if (!current.value || !url || !previous?.browserUnavailable || previous.browserBinding?.sessionId !== current.value || browserMutationBusy.value) return;
    const opened = await openBrowserURL(url);
    if (opened) {
      hubTabs.value = hubTabs.value.filter(tab => tab.id !== id);
      hubActiveTab.value = opened.id;
      manuallySelectedRecovery.value = null;
    }
  }

  // Both browser recovery and explicit HTML preview opening create one real Page
  // and navigate it once using that Page's current human lease.
  async function openBrowserURL(url: string): Promise<DockTab | undefined> {
    const sid = current.value;
    const sessionEpoch = browserSessionEpoch.value;
    if (!sid || browserMutationBusy.value) return;
    // Explicit user intent creates a fresh Page. Never restore an old lease or
    // replay the old task; navigation below is dispatched exactly once.
    const opened = await addHubTab({ id: browserSheetID(), kind: "browser", label: t("nativeBrowser.newTabPageTitle"), closable: true });
    const binding = opened?.browserBinding;
    if (!opened || !binding || current.value !== sid || sessionEpoch !== browserSessionEpoch.value) return;
    const closedOrClosing = () => browserClosingTabs.has(JSON.stringify([binding.sessionId, binding.context_ref, binding.tab_id])) || browserTabClosures.isClosed(binding);
    if (closedOrClosing()) return;
    browserBusy.value = true;
    stopBrowserDiscovery();
    try {
      const remembered = browserControlMemory(sid, binding.context_ref, binding.tab_id);
      const token = remembered.token, epoch = remembered.epoch;
      let control: NativeBrowserControl;
      if (token) {
        // Creating the replacement Page already granted this window its lease.
        // Read only its current generation instead of taking over it again.
        const observed = await api.browserState(sid, undefined, { context_ref: binding.context_ref, tab_id: binding.tab_id });
        if (current.value !== sid || sessionEpoch !== browserSessionEpoch.value || closedOrClosing()) return;
        if (observed.backend !== "native" || !targetMatches(observed, binding) || observed.control !== "human" || observed.control_epoch !== epoch
          || remembered.token !== token || remembered.epoch !== epoch) throw new Error(t("nativeBrowser.restoreFailed"));
        control = { ...observed, lease_token: token };
      } else {
        control = await api.browserControl(sid, "human", binding);
      }
      if (current.value !== sid || sessionEpoch !== browserSessionEpoch.value || closedOrClosing()) return;
      if (!targetMatches(control, binding) || control.control !== "human" || !control.lease_token || !Number.isSafeInteger(control.generation) || control.generation! < 1
        || !Number.isSafeInteger(control.control_epoch) || control.control_epoch! < 0) throw new Error(t("nativeBrowser.restoreFailed"));
      if (!installBrowserLease(sid, binding.context_ref, binding.tab_id, control.control_epoch, control.lease_token)) throw new Error(t("nativeBrowser.restoreFailed"));
      const next = await api.browserInput(sid, { type: "navigate", url }, control.lease_token, { ...binding, generation: control.generation! });
      // Explicit closure wins over a late navigation receipt. It must neither
      // restore focus to that Page nor turn its cancellation into a load error.
      if (current.value !== sid || sessionEpoch !== browserSessionEpoch.value || closedOrClosing()) return;
      if (!targetMatches(next, binding) || !reconcileBrowserState(next, sid)) throw new Error(t("nativeBrowser.restoreFailed"));
      return opened;
    } catch {
      if (current.value === sid && sessionEpoch === browserSessionEpoch.value && !closedOrClosing()) showFlash(t("nativeBrowser.restoreFailed"), "error");
    } finally { browserBusy.value = false; void discoverBrowser(); }
  }

  async function openHTMLPreviewBrowser(request: HTMLBrowserPreviewRequest) {
    let accepted = false;
    try {
      const url = new URL(request.url);
      // Only the authenticated file preview's dedicated capability is handed to
      // this route. It never accepts an app credential or an arbitrary local file.
      if (!/^[a-f0-9]{32}$/.test(request.id) || !['http:', 'https:'].includes(url.protocol) || url.username || url.password || url.search || url.hash
        || !/^\/api\/html-previews\/[a-f0-9]{64}\//.test(url.pathname) || request.sessionId !== current.value || viewClosed.value) return;
      const opened = await openBrowserURL(url.href);
      if (!opened || current.value !== request.sessionId || viewClosed.value) return;
      htmlBrowserCapabilities.set(opened.id, request);
      accepted = true;
      hubActiveTab.value = opened.id;
      activeSheet.value = 'hub';
    } catch (error) {
      if (request.sessionId === current.value && !viewClosed.value) showFlash(error instanceof Error ? error.message : String(error), 'error');
    } finally {
      // A stale session, cancelled create, or failed navigation must not leak a
      // second live capability. Successful Pages own theirs until close/expiry.
      if (!accepted) void api.revokeHTMLPreview(request.sessionId, request.id).catch(() => {});
    }
  }
  async function openWebsiteBrowser(request: WebsiteBrowserRequest) {
    const sid = current.value, epoch = browserSessionEpoch.value;
    const valid = () => !viewClosed.value && !isDelegatedEmbed && sid === current.value && epoch === browserSessionEpoch.value && websiteBrowserRequestCurrent(request, current.value, hubTabs.value);
    if (!valid() || browserMutationBusy.value) return;
    try {
      // Recheck status, not open: the existing lifecycle URL remains stable and
      // a native view must never start or renew a service as a side effect.
      const record = request.unitId ? unitRecord(await webUnitsApi.get(request.unitId)) : await api.webService(request.sessionId, request.serviceId);
      if (!valid() || !isWebServiceRecord(record) || !request.unitId && record.service_id !== request.serviceId || record.state !== "ready" || Date.parse(record.lease_expires_at) <= Date.now()) return;
      const opened = await openBrowserURL(request.url);
      if (opened && valid()) { hubActiveTab.value = opened.id; activeSheet.value = "hub"; }
    } catch (error) {
      if (valid()) showFlash(failureText(error), "error");
    }
  }

  if (!isDelegatedEmbed) {
    const disposeBrowserFocus = setBrowserFocusHook(request => {
      if (viewClosed.value || request.sessionId !== current.value) return;
      browserFocusPolicy.observe(request);
      if (request.phase === "complete") void discoverBrowser();
    });
    onBeforeUnmount(disposeBrowserFocus);
    const disposeBrowserReveal = setEnsurePaneHook(request => {
      if (viewClosed.value || request.sessionId !== current.value || request.runId !== stream.run.value.run_id || !browserImmersionPolicy.request(request)) return;
      // The first live browser step requests immersion. Discovery binds the
      // actual Page before the layout moves; no extra browser action is sent.
      hubAt.value = null;
      pendingBrowserReveal.value = request;
      const alreadyOpen = activeSheet.value === "hub";
      activeSheet.value = "hub";
      if (alreadyOpen) void discoverBrowser();
    });
    onBeforeUnmount(disposeBrowserReveal);
  }

  async function closeHubTab(id: string) {
    cancelPendingAnswerFile.value();
    browserFocusPolicy.manual();
    const sessionEpoch = browserSessionEpoch.value;
    const tab = hubTabs.value.find(item => item.id === id);
    if (!tab) return;
    const removeClosedTab = () => {
      const clearTaskLink = tab.kind === "task" && (hubActiveTab.value === id || tab.taskRunSession === requestedTaskSessionId());
      const { tabs, active } = closeTab(visibleHubTabs.value, hubActiveTab.value, id);
      hubTabs.value = hubTabs.value.filter(item => item.id !== id);
      hubActiveTab.value = tabs.find(item => item.id === active)?.id ?? tabs[0]?.id ?? null;
      if (clearTaskLink) taskResultLink();
    };
    const binding = tab.browserBinding;
    if (binding && !tab.browserUnavailable) {
      if (binding.sessionId !== current.value) return;
      // A stale context binding can be removed locally; never redirect a close
      // to a new context's coincidentally reused tN identifier.
      if (browserContexts.get(binding.sessionId) === binding.context_ref) {
        // Closing a Page can interrupt its navigation, including a restore that
        // still holds browserBusy. Keep its flight separate from create/restore.
        const closing = JSON.stringify([binding.sessionId, binding.context_ref, binding.tab_id]);
        if (browserClosingTabs.has(closing)) return;
        browserClosingTabs.set(closing, binding.sessionId); stopBrowserDiscovery();
        try {
          const state = await browserTabClosures.close(binding, api);
          if (current.value !== binding.sessionId || sessionEpoch !== browserSessionEpoch.value) return;
          // A retried operation can return its original cached snapshot. Only
          // fresh discovery may remove unrelated pages from the strip.
          if (state) reconcileBrowserState(state, binding.sessionId);
          // Retire the pane before clearing its closing state. A normal socket
          // close can arrive while the server is still cleaning up this Page.
          removeClosedTab();
        } catch (err) {
          if (current.value === binding.sessionId && sessionEpoch === browserSessionEpoch.value) showFlash(t("nativeBrowser.sheetCloseFailed", { message: err instanceof Error ? err.message : String(err) }), "error");
        } finally { browserClosingTabs.delete(closing); void discoverBrowser(); }
        return;
      } else if (!browserContexts.has(binding.sessionId)) { void discoverBrowser(); showFlash(t("nativeBrowser.connecting")); return; }
    }
    removeClosedTab();
  }

  // Which delegations are still running, off the conversation's own timeline:
  // the strip's status dots and each sheet's polling both read this.
  const liveTabs = computed(() => {
    const out: Record<string, SubagentSession> = {};
    for (const [id, child] of Object.entries(subagentSessions(timeline.value))) {
      out[SUBAGENT_PREFIX + id] = child;
    }
    return out;
  });

  provide(citeNavigationKey, {
    canOpen: (source) => !isDelegatedEmbed && !!current.value && (informationCitationTarget(source) !== null || citationWorkspaceReady.value && citationFileTarget(source) !== null),
    open: (source) => {
      if (isDelegatedEmbed || !current.value || stream.switching.value) return;
      const information = informationCitationTarget(source);
      if (information) { informationSource.value = information; return; }
      if (!citationWorkspaceReady.value) return;
      const target = citationFileTarget(source);
      if (target) openAttachmentPreview({ ...target, citation: true });
    },
  });

  const answerFileNavigation = createAnswerFileNavigation({
    scope: answerFileScope,
    resolve: api.resolveSessionFileLink,
    openFile: openAttachmentPreview,
    failureMessage: () => t("workspaceFiles.resolveFailed"),
  });
  const answerFileChoice = answerFileNavigation.choice;
  cancelPendingAnswerFile.value = () => { answerFileNavigation.cancel(); cancelPendingSentinelNavigation.value(); cancelPendingTaskNavigation.value(); };
  provide(workspaceFileNavigationKey, { scope: answerFileScope, open: answerFileNavigation.open, openHTML: openAnswerHTMLPreview });
  provide(webArtifactNavigationKey, {
    scope: () => !isDelegatedEmbed && !viewClosed.value && !stream.switching.value && current.value && stream.displaySessionId.value === current.value ? { sessionId: current.value } : null,
    openDock: openManagedWebsite,
    openBrowser: async request => {
      // Reuse the existing website navigation and its status/ownership recheck.
      // The inline pane obtained this lifecycle URL from the authenticated API.
      openManagedWebsite({ sessionId: request.sessionId, serviceId: request.serviceId, label: request.title, open: false, unitId: request.unitId });
      await openWebsiteBrowser(request);
    },
  });
  watch(() => {
    const scope = answerFileScope();
    return scope ? JSON.stringify([scope.conversationId, scope.cwd, scope.workspace, scope.root]) : "";
  }, () => answerFileNavigation.cancel(), { flush: "sync" });
  onBeforeUnmount(answerFileNavigation.cancel);

  return {
    workflowCanvasActive, floatingConversationActive, activeConversation, chatMinimized, chatVisible,
    restoreVisible, chatAnimating, chatMotionPhase, chatManipulating, floatingChatStyle,
    workflowConversationOpen, restoreFloatingConversation, websiteLinkRevealed, toggleImmersive, officeOpened,
    toggleBrowserFullscreen, openSubagentSheet, reconcileBrowserState, recoverBrowser, selectHubTab, addHubTab,
    reopenBrowserTab, openHTMLPreviewBrowser, openWebsiteBrowser, closeHubTab, liveTabs, answerFileNavigation,
    answerFileChoice,
  };
}

export type HubApi = ReturnType<typeof useHub>;
