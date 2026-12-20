import { computed, onBeforeUnmount, provide, ref, watch } from "vue";
import { shellJobActive } from "@/agent/shellTasks";
import { openTaskCommandsKey } from "@/agent/taskCommands";
import { taskCenterApi } from "@/api/taskCenterApi";
import { openTab, type DockTab } from "@/components/dockSheets";
import { api } from "@/api/client";
import { navigateStudio } from "@/api/platform";
import { isDelegatedEmbed } from "@/api/delegated";
import type { PageStateApi } from "./usePageState";
import type { AttachmentsApi } from "./useAttachments";
import type { DockApi } from "./useDock";
import type { FilePreviewApi } from "./useFilePreview";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "studioAgentId" | "canUse" | "current" | "stream" | "showFlash" | "t" | "viewClosed" | "isStudio" | "conversationPath"> &
  Pick<AttachmentsApi,
    "cancelPendingTaskNavigation" | "cancelPendingAnswerFile" | "cancelPendingSentinelNavigation"> &
  Pick<DockApi,
    "activeSheet" | "stopBrowserDiscovery" | "browserFocusPolicy" | "hubTabs" |
    "hubActiveTab" | "hubAt"> &
  Pick<FilePreviewApi,
    "openAttachmentPreview">;

// Background tasks and sentinels: the schedule center, task results, and going to them.
export function useTasks(page: Needs) {
  const {
    studioAgentId, canUse, current, stream, showFlash, t, viewClosed,
    isStudio, conversationPath, cancelPendingTaskNavigation, cancelPendingAnswerFile,
    cancelPendingSentinelNavigation, activeSheet, stopBrowserDiscovery,
    browserFocusPolicy, hubTabs, hubActiveTab, hubAt, openAttachmentPreview
  } = page;

  const scheduleOpen = computed({
    get: () => activeSheet.value === "automations",
    set: (open: boolean) => {
      if (open) activeSheet.value = "automations";
      else if (activeSheet.value === "automations") activeSheet.value = null;
    },
  });
  const bashPanelOpen = computed({
    get: () => activeSheet.value === "tasks",
    set: (open: boolean) => {
      if (open) activeSheet.value = "tasks";
      else if (activeSheet.value === "tasks") activeSheet.value = null;
    },
  });
  const bashPanelMaximized = ref(false);
  watch(bashPanelOpen, open => { if (!open) bashPanelMaximized.value = false; });
  const bashSessionId = computed(() => !stream.switching.value && current.value === stream.displaySessionId.value ? current.value : null);
  const backgroundTasks = computed(() => bashSessionId.value ? stream.shellTasks.value : {});
  const backgroundCount = computed(() => Object.values(backgroundTasks.value).filter(task => task.background && shellJobActive(task.status)).length);
  const taskEntryEpoch = { value: 0 };
  const taskOpening = ref(false);
  const taskNavigationEpoch = { value: 0 };
  const taskNavigationController: { value: AbortController | undefined } = { value: undefined };
  function openScheduleCenter() {
    if (!studioAgentId || !canUse("schedules")) return;
    cancelPendingTaskNavigation.value();
    browserFocusPolicy.manual();
    scheduleOpen.value = true;
  }

  const taskCommandFocus = ref("");
  watch(bashSessionId, () => { taskCommandFocus.value = ""; }, { flush: "sync" });
  function openTaskCommands(taskId?: string): boolean {
    if (!bashSessionId.value || isDelegatedEmbed) return false;
    cancelPendingTaskNavigation.value();
    browserFocusPolicy.manual();
    const sid = bashSessionId.value;
    taskCommandFocus.value = "";
    bashPanelOpen.value = true;
    queueMicrotask(() => { if (bashSessionId.value === sid) taskCommandFocus.value = taskId ?? "*"; });
    return true;
  }
  if (!isDelegatedEmbed) provide(openTaskCommandsKey, openTaskCommands);

  function requestedTaskSessionId(): string | null {
    const id = new URLSearchParams(location.search).get("task_session")?.trim();
    return id && /^[A-Za-z0-9_-]{1,160}$/.test(id) ? id : null;
  }
  function taskResultLink(id?: string) {
    if (!isStudio) return;
    const url = new URL(conversationPath(current.value), location.origin);
    if (id) url.searchParams.set("task_session", id);
    history.replaceState(null, "", url.pathname + url.search);
  }

  function cancelTaskNavigation() { ++taskNavigationEpoch.value; ++taskEntryEpoch.value; taskNavigationController.value?.abort(); taskNavigationController.value = undefined; taskOpening.value = false; }
  cancelPendingTaskNavigation.value = cancelTaskNavigation;
  onBeforeUnmount(cancelTaskNavigation);
  function revealTaskTab(tab: DockTab, sessionId?: string) {
    stopBrowserDiscovery(); browserFocusPolicy.manual();
    hubTabs.value = openTab(hubTabs.value, tab); hubActiveTab.value = tab.id; hubAt.value = null;
    activeSheet.value = "hub"; scheduleOpen.value = false;
    taskResultLink(sessionId);
  }
  async function openTaskSheet(taskId: string, label = "", agentId = studioAgentId, requestedSession?: string) {
    if (!isStudio || isDelegatedEmbed || viewClosed.value || agentId !== studioAgentId || !agentId) return;
    const match = /^schedule:([A-Za-z0-9][A-Za-z0-9._-]{0,39})$/.exec(taskId);
    if (!match || requestedSession !== undefined && !/^[A-Za-z0-9_-]{1,160}$/.test(requestedSession)) return;
    cancelTaskNavigation(); cancelPendingAnswerFile.value();
    const mine = taskNavigationEpoch.value, controller = new AbortController(); taskNavigationController.value = controller; taskOpening.value = true;
    const valid = () => !viewClosed.value && !controller.signal.aborted && mine === taskNavigationEpoch.value;
    const sourceId = match[1]; let sessionId = requestedSession, title = label;
    try {
      if (!sessionId) {
        const result = await taskCenterApi.list(agentId, controller.signal); if (!valid()) return;
        const task = result.tasks.find(item => item.id === taskId && item.source === "schedule" && item.source_id === sourceId && item.agent_id === agentId);
        if (task && (task.executor !== "agent" || task.workflow_id)) { openScheduleCenter(); return; }
        const retained = result.runs.filter(run => run.task_id === taskId && run.source === "schedule" && run.source_id === sourceId && run.agent_id === agentId && !run.workflow_id)
          .sort((a, b) => Number(b.status === "running" || b.waiting_human) - Number(a.status === "running" || a.waiting_human) || b.created_at - a.created_at)[0];
        sessionId = retained?.session_id || task?.session_id;
        title = task?.title || retained?.title || title;
        if (!sessionId) {
          if (!task && !retained) throw new Error("Task identity unavailable");
          if (task) {
            const definition = await api.scheduleJob(sourceId); if (!valid()) return;
            if (definition.job.id !== sourceId || definition.job.agent_id !== agentId || definition.job.workflow_id) throw new Error("Task scope changed");
            title = definition.job.title || title;
          }
        }
      }
      if (sessionId) {
        const result = await api.session(sessionId, controller.signal); if (!valid()) return;
        const role = result.background_task;
        if (result.session_id === sessionId && !role && !result.sentinel && !result.agent_workflow) {
          // A task may have resumed an ordinary conversation. The same-Agent
          // capabilities endpoint verifies its binding before opening its chat.
          await api.studioSessionCapabilities(agentId, sessionId); if (!valid()) return;
          await navigateStudio(conversationPath(sessionId));
          return;
        }
        if (result.session_id !== sessionId || role?.source !== "schedule" || role.agent_id !== agentId || role.source_id !== sourceId || role.task_id !== taskId) throw new Error("Task execution scope changed");
      }
      if (!valid()) return;
      revealTaskTab({ id: `task:${agentId}:${taskId}`, kind: "task", taskId, taskSource: "schedule", taskSourceId: sourceId, agentId,
        ...(sessionId ? { taskRunSession: sessionId } : {}), label: title || t("backgroundAccess.fallback"), closable: true }, sessionId);
    } catch (error) { if (valid() && (error as Error)?.name !== "AbortError") showFlash(t("backgroundAccess.unavailable"), "error"); }
    finally { if (mine === taskNavigationEpoch.value) { taskOpening.value = false; taskNavigationController.value = undefined; } }
  }
  const sentinelNavigationEpoch = { value: 0 };
  const sentinelNavigationController: { value: AbortController | null } = { value: null };
  cancelPendingSentinelNavigation.value = () => {
    ++sentinelNavigationEpoch.value;
    sentinelNavigationController.value?.abort();
    sentinelNavigationController.value = null;
  };
  watch(current, () => cancelPendingSentinelNavigation.value(), { flush: "sync" });
  onBeforeUnmount(() => cancelPendingSentinelNavigation.value());

  function openSentinelFile(file: { path: string; name: string; lineStart?: number; lineEnd?: number; sourceSessionId?: string; parentSessionId?: string }) {
    if (!file.parentSessionId || current.value !== file.parentSessionId || stream.switching.value) return;
    openAttachmentPreview(file);
  }

  return {
    scheduleOpen, bashPanelOpen, bashPanelMaximized, bashSessionId, backgroundTasks, backgroundCount,
    taskEntryEpoch, taskOpening, taskNavigationEpoch, taskNavigationController,
    openScheduleCenter, taskCommandFocus, openTaskCommands, requestedTaskSessionId, taskResultLink, cancelTaskNavigation, openTaskSheet,
    sentinelNavigationEpoch, sentinelNavigationController, openSentinelFile,
  };
}

export type TasksApi = ReturnType<typeof useTasks>;
