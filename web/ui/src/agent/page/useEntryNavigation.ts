import { nextTick } from "vue";
import { validAgentWorkflowId } from "@/agent/agentWorkflowNavigation";
import { sentinelDeepLink, sentinelTab } from "@/agent/sentinelNavigation";
import { sentinelSessionsApi } from "@/api/sentinelSessions";
import { openTab } from "@/components/dockSheets";
import { api } from "@/api/client";
import { isDelegatedEmbed } from "@/api/delegated";
import { navigateStudio } from "@/api/platform";
import { STUDIO_LAST_SESSION, chooseBootSession, requestedSessionId, studioPath } from "@/agent/studioContext";
import type { PageStateApi } from "./usePageState";
import type { AttachmentsApi } from "./useAttachments";
import type { StudioEntryApi } from "./useStudioEntry";
import type { DockApi } from "./useDock";
import type { ComposerReferencesApi } from "./useComposerReferences";
import type { TasksApi } from "./useTasks";
import type { HubApi } from "./useHub";
import type { SessionsApi } from "./useSessions";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "sessions" | "showFlash" | "t" | "pendingWorkspace" | "current" | "storeKey" | "isStudio" |
    "viewClosed" | "studioAgentId"> &
  Pick<AttachmentsApi,
    "cancelPendingAnswerFile"> &
  Pick<StudioEntryApi,
    "initialWebsiteLink" | "isAdmin"> &
  Pick<DockApi,
    "activeSheet" | "workflowFloating" | "browserFocusPolicy" | "hubTabs" | "hubActiveTab" | "hubAt" |
    "internalWorkflowSelection" | "internalWorkflowSequence"> &
  Pick<ComposerReferencesApi,
    "focusComposer"> &
  Pick<TasksApi,
    "cancelTaskNavigation" | "taskEntryEpoch" | "taskNavigationEpoch" | "taskNavigationController" |
    "taskOpening" | "openTaskSheet" | "sentinelNavigationEpoch" | "sentinelNavigationController" |
    "scheduleOpen"> &
  Pick<HubApi,
    "workflowCanvasActive"> &
  Pick<SessionsApi,
    "open" | "loadSessions">;

// Arriving from elsewhere: task results, sentinel sessions, the assistant's sessions and
// website entries.
export function useEntryNavigation(page: Needs) {
  const {
    sessions, showFlash, t, pendingWorkspace, current, storeKey, isStudio, viewClosed, studioAgentId,
    cancelPendingAnswerFile, initialWebsiteLink, isAdmin, activeSheet, workflowFloating, browserFocusPolicy,
    hubTabs, hubActiveTab, hubAt, internalWorkflowSelection, internalWorkflowSequence, focusComposer,
    cancelTaskNavigation, taskEntryEpoch, taskNavigationEpoch, taskNavigationController, taskOpening,
    openTaskSheet, sentinelNavigationEpoch, sentinelNavigationController, scheduleOpen, workflowCanvasActive,
    open, loadSessions
  } = page;

  function setWorkflowConversationOpen(open: boolean) {
    if (!workflowCanvasActive.value) {
      if (open && activeSheet.value === "workflows") void nextTick(focusComposer);
      return;
    }
    if (open) void workflowFloating.restore();
    else workflowFloating.minimize();
  }

  function openManagedWebsiteEntry() {
    if (!initialWebsiteLink.present) return false;
    if (!initialWebsiteLink.sessionId || !initialWebsiteLink.serviceId || !sessions.value.some(s => s.id === initialWebsiteLink.sessionId)) {
      showFlash(t("webServices.notFound"), "error"); return true;
    }
    pendingWorkspace.value = null; open(initialWebsiteLink.sessionId); return true;
  }

  function restoreOrdinaryTaskContext(excluded: string) {
    // A task link never creates or adopts an ordinary conversation. Keep the
    // current chat, then this Agent's remembered/most recent normal chat.
    if (current.value && current.value !== excluded && sessions.value.some(session => session.id === current.value)) return;
    const remembered = localStorage.getItem(storeKey(STUDIO_LAST_SESSION));
    const ordinary = sessions.value.filter(session => session.id !== excluded).sort((a, b) => (b.updated ?? 0) - (a.updated ?? 0));
    const requested = requestedSessionId(location.search);
    const fallback = chooseBootSession(ordinary, requested === excluded ? null : requested, remembered === excluded ? null : remembered);
    if (fallback && fallback !== excluded) open(fallback);
  }
  // Assistant mode: the Router and its Workers are ordinary conversations of this
  // Agent, created by the host — refresh the Agent-scoped list before opening one
  // it has not listed yet; open() still refuses anything outside that list.
  async function openAssistantSession(sid: string) {
    if (!isStudio || viewClosed.value || !/^[A-Za-z0-9_-]{1,160}$/.test(sid)) return;
    if (!sessions.value.some((s) => s.id === sid) && !(await loadSessions())) return;
    if (viewClosed.value) return;
    if (!sessions.value.some((s) => s.id === sid)) { showFlash(t("assistantMode.unavailable"), "error"); return; }
    open(sid);
  }

  async function openTaskResultEntry(sid: string) {
    if (!isStudio || viewClosed.value || !/^[A-Za-z0-9_-]{1,160}$/.test(sid)) return;
    restoreOrdinaryTaskContext(sid);
    cancelTaskNavigation();
    const mine = ++taskEntryEpoch.value, navigation = taskNavigationEpoch.value, controller = new AbortController();
    taskNavigationController.value = controller; taskOpening.value = true;
    const valid = () => !viewClosed.value && !controller.signal.aborted && mine === taskEntryEpoch.value && navigation === taskNavigationEpoch.value;
    try {
      const result = await api.session(sid, controller.signal); if (!valid()) return;
      const role = result.background_task;
      if (result.session_id === sid && !role && !result.sentinel && !result.agent_workflow) {
        if (!await loadSessions() || !valid()) return;
        if (!sessions.value.some(session => session.id === sid)) throw new Error("Task conversation scope changed");
        scheduleOpen.value = false;
        open(sid);
        return;
      }
      if (result.session_id !== sid || role?.source !== "schedule" || role.agent_id !== studioAgentId || role.task_id !== `schedule:${role.source_id}`) throw new Error("Task execution scope changed");
      await openTaskSheet(role.task_id, "", role.agent_id, sid);
    } catch { if (valid()) showFlash(t("backgroundAccess.unavailable"), "error"); }
    finally { if (navigation === taskNavigationEpoch.value) { taskOpening.value = false; taskNavigationController.value = undefined; } }
  }

  async function openSentinelSession(watchId: string, _label = "", agentId = studioAgentId, _parentHint?: string) {
    if (isDelegatedEmbed || !/^[A-Za-z0-9_-]{1,160}$/.test(watchId) || !agentId) return;
    cancelPendingAnswerFile.value();
    const mine = sentinelNavigationEpoch.value;
    const from = current.value;
    const controller = new AbortController();
    sentinelNavigationController.value = controller;
    scheduleOpen.value = false;
    try {
      const detail = await sentinelSessionsApi.detail(watchId, controller.signal);
      if (viewClosed.value || controller.signal.aborted || mine !== sentinelNavigationEpoch.value || current.value !== from) return;
      const watch = detail.watch;
      if (watch.id !== watchId || !sentinelTab(watch, agentId)) throw new Error("Invalid Sentinel binding");
      if (isStudio && agentId !== studioAgentId) {
        await navigateStudio(sentinelDeepLink(studioPath(agentId, watch.parent_session_id, { managedChat: isAdmin.value }), watchId));
        return;
      }
      await loadSessions();
      if (viewClosed.value || controller.signal.aborted || mine !== sentinelNavigationEpoch.value || current.value !== from) return;
      const parent = watch.parent_session_id;
      const available = !!parent && sessions.value.some(session => session.id === parent);
      const tab = sentinelTab(watch, agentId, available);
      if (!tab) return;
      // The parent switch and sheet reveal are one synchronous navigation.
      // No ordinary chat is opened for the retained worker itself.
      if (available && parent !== current.value) open(parent!);
      browserFocusPolicy.manual();
      hubTabs.value = openTab(hubTabs.value, tab);
      hubActiveTab.value = tab.id;
      hubAt.value = null;
      activeSheet.value = "hub";
    } catch {
      if (!controller.signal.aborted && mine === sentinelNavigationEpoch.value) showFlash(t("sentinelSessions.unavailable"), "error");
    } finally {
      if (mine === sentinelNavigationEpoch.value) sentinelNavigationController.value = null;
    }
  }

  async function openLegacySentinelEntry(sid: string | null): Promise<boolean> {
    // The ordinary catalog already excludes workflow, schedule and Sentinel
    // workers. Only a legacy link missing from it needs a separate snapshot.
    if (!isStudio || !sid || sessions.value.some(session => session.id === sid)) return false;
    const from = current.value, mine = ++taskEntryEpoch.value;
    try {
      const result = await api.session(sid);
      if (viewClosed.value || mine !== taskEntryEpoch.value || current.value !== from) return true;
      if (result.agent_workflow) {
        restoreOrdinaryTaskContext(sid);
        const identity = result.agent_workflow;
        if (result.session_id !== sid || identity.agent_id !== studioAgentId || !validAgentWorkflowId(identity.workflow_id) || !validAgentWorkflowId(identity.run_id)) {
          showFlash(t("agentWorkflow.scopeChanged"), "error");
          return true;
        }
        internalWorkflowSelection.value = { workflowId: identity.workflow_id, runId: identity.run_id, sequence: ++internalWorkflowSequence.value };
        activeSheet.value = "workflows";
        return true;
      }
      if (result.background_task) {
        restoreOrdinaryTaskContext(sid);
        const identity = result.background_task;
        if (result.session_id !== sid || identity.source !== "schedule" || identity.agent_id !== studioAgentId || !identity.source_id || identity.task_id !== `schedule:${identity.source_id}`) {
          showFlash(t("taskSessionResult.scopeChanged"), "error");
          return true;
        }
        await openTaskResultEntry(sid);
        return true;
      }
      const link = result.sentinel;
      if (viewClosed.value || !link || link.agent_id !== studioAgentId || !/^[A-Za-z0-9_-]{1,160}$/.test(link.watch_id)) return false;
      const parent = link.parent_session_id && sessions.value.find(session => session.id === link.parent_session_id);
      const fallback = parent || sessions.value[0];
      if (fallback) open(fallback.id);
      await openSentinelSession(link.watch_id, link.title, link.agent_id, link.parent_session_id);
      return true;
    } catch { return false; }
  }

  return {
    setWorkflowConversationOpen, openManagedWebsiteEntry, openAssistantSession, openTaskResultEntry,
    openSentinelSession, openLegacySentinelEntry,
  };
}

export type EntryNavigationApi = ReturnType<typeof useEntryNavigation>;
