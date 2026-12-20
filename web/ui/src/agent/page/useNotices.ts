import { onBeforeUnmount, watch, watchEffect } from "vue";
import { api } from "@/api/client";
import { taskCenterApi } from "@/api/taskCenterApi";
import { isDelegatedEmbed } from "@/api/delegated";
import { createMentionWatch, createTaskWatch } from "@/agent/awayNews";
import { webUnitsApi } from "@/api/webUnits";
import { createServiceWatch } from "@/components/web-services/serviceNews";
import { createAwayWatch } from "@/agent/awayWatch";
import { lastAnswerText, notifier, notifyAllowed, pageInFront, syncNotifyPermission } from "@/agent/notifications";
import { useRunNotices } from "@/agent/useRunNotices";
import { sessionDisplayName } from "@/agent/superAssistantName";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";
import type { SessionsApi } from "./useSessions";
import type { EntryNavigationApi } from "./useEntryNavigation";
import type { WebPanelApi } from "./useWebPanel";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi, "stream" | "sessions" | "busyIds" | "current" | "exchanges" | "isStudio" | "studioAgentId" | "studioAgent" | "t">
  & Pick<RoomApi, "pageAgentTitle" | "roomMe" | "roomsAvailable" | "roomActivity">
  & Pick<SessionsApi, "open">
  & Pick<EntryNavigationApi, "openTaskResultEntry">
  & Pick<WebPanelApi, "webPanel">;

/**
 * Notifications on the conversation page (ui-details 42): the conversation on
 * screen through its live stream (useRunNotices), the runs that were going
 * once the tab is hidden (awayWatch), and a click on a notification bringing
 * its conversation back. Whether anything is sent is the user's switch in the
 * preferences; this only watches. An embedded page sends nothing: the page
 * around it is the one the user looks at.
 */
export function useNotices(page: Needs) {
  if (isDelegatedEmbed) return {};
  const { stream, sessions, busyIds, current, exchanges, pageAgentTitle, open, isStudio, studioAgentId, studioAgent, t, roomMe, roomsAvailable, roomActivity, openTaskResultEntry, webPanel } = page;

  const agentName = () => pageAgentTitle.value || "Pogo";
  const titleOf = (sid: string) => sessionDisplayName(studioAgent.value, sessions.value.find((s) => s.id === sid)?.title ?? "", t);

  // The tab says which Agent this is: "代码讲解 · pogo" (board 42). What waits
  // on the user is written over it by the one owner of the title's prefix
  // (activityAttention.ts), which follows this as it changes.
  const stopTitle = watchEffect(() => { document.title = pageAgentTitle.value ? `${pageAgentTitle.value} · pogo` : "pogo"; });
  onBeforeUnmount(() => { stopTitle(); document.title = "pogo"; });

  const onScreen = useRunNotices({
    sessionId: () => stream.displaySessionId.value,
    switching: () => stream.switching.value,
    active: () => stream.run.value.active,
    runId: () => stream.run.value.run_id,
    endReason: () => stream.run.value.end_reason,
    error: () => stream.run.value.error,
    agentName,
    title: () => titleOf(stream.displaySessionId.value ?? ""),
    lastAnswer: () => lastAnswerText(stream.messages.value),
    // The same measure the work log's "已工作 34 秒" shows: prompt to last message.
    took: () => {
      const last = exchanges.value[exchanges.value.length - 1];
      return last?.startedAt !== undefined && last.endedAt !== undefined && last.endedAt >= last.startedAt ? last.endedAt - last.startedAt : undefined;
    },
    approvals: () => stream.live.value.pending_gates.map((gate) => ({ id: gate.gate_id, tool: gate.tool, args: gate.args })),
    questions: () => stream.live.value.pending_user_inputs.map((input) => ({ id: input.request_id, detail: input.questions?.[0]?.question ?? input.source?.message })),
    // A conversation of the list is opened as one; anything else a notice
    // names is a background task's result, which has its own way in. A Web
    // service's notice that names no conversation opens the service in the
    // panel, or the list of them (ui-details 58).
    open: (sid, service) => {
      if (!sid && service) { webPanel.reveal(service === "list" ? { kind: "list" } : { kind: "unit", id: service, tab: "overview" }); return; }
      if (!sid || sid === current.value) return;
      if (sessions.value.some((s) => s.id === sid)) open(sid);
      else void openTaskResultEntry(sid);
    },
  });

  const away = createAwayWatch({
    running: () => Object.keys(busyIds.value).filter((id) => busyIds.value[id]),
    // Asked only while this page will notify by itself: notify=1 keeps the
    // account's webhook quiet meanwhile (web/notify_webhook.go).
    ask: async (ids, signal) => (await api.sessionRuns(ids, signal, true)).runs ?? {},
    agentName,
    title: titleOf,
    known: (sid) => onScreen.known(sid),
    push: (notice) => { notifier.push(notice); },
    wanted: () => { syncNotifyPermission(); return notifyAllowed("finished") || notifyAllowed("waiting"); },
    now: () => Date.now(),
    later: (run, ms) => setTimeout(run, ms),
    cancel: (handle) => clearTimeout(handle as ReturnType<typeof setTimeout>),
  });
  const timers = {
    later: (run: () => void, ms: number) => setTimeout(run, ms),
    cancel: (handle: unknown) => clearTimeout(handle as ReturnType<typeof setTimeout>),
  };
  // Someone naming the user in a group conversation. Visible, the page's own
  // activity poll brings the news and it is handed on below; hidden, that
  // poll stops and the watch asks for itself.
  const mentions = createMentionWatch({
    rooms: async () => (await api.sessionsActivity()).rooms ?? {},
    lines: (sid) => api.roomLog(sid, undefined, 30),
    me: () => roomMe.value,
    title: titleOf,
    push: (notice) => { notifier.push(notice); },
    wanted: () => { syncNotifyPermission(); return roomsAvailable.value && notifyAllowed("mention"); },
    inFront: pageInFront,
    ...timers,
  });
  watch(roomActivity, (rooms) => { void mentions.observe(rooms); });
  // A background task's run ending, for whoever turned that kind on: asked
  // for while the page is not being looked at, hidden or behind another window.
  const tasks = createTaskWatch({
    runs: async (signal) => (await taskCenterApi.list(studioAgentId, signal)).runs ?? [],
    agentName,
    push: (notice) => { notifier.push(notice); },
    wanted: () => { syncNotifyPermission(); return isStudio && !!studioAgentId && notifyAllowed("task"); },
    ...timers,
  });
  // A standing service of this Agent's that stopped by itself, ran out of
  // time or went back a version: the account's webhook tells it when either
  // of the two kinds it tells is on, and so does this. Looked at, the panel
  // and its button in the rail say it.
  const services = createServiceWatch({
    notices: async (signal) => (await webUnitsApi.notices(studioAgentId ?? "", signal)).notices ?? [],
    push: (notice) => { notifier.push(notice); },
    wanted: () => { syncNotifyPermission(); return isStudio && !!studioAgentId && (notifyAllowed("finished") || notifyAllowed("waiting")); },
    kind: () => (notifyAllowed("finished") ? "finished" : "waiting"),
    agent: agentName,
    ...timers,
  });
  const onVisibility = () => {
    if (document.visibilityState === "hidden") { away.leave(); mentions.leave(); } else { away.back(); mentions.back(); }
    onAttention();
  };
  const onAttention = () => { if (pageInFront()) { tasks.back(); services.back(); } else { tasks.leave(); services.leave(); } };
  document.addEventListener("visibilitychange", onVisibility);
  window.addEventListener("blur", onAttention);
  window.addEventListener("focus", onAttention);
  onBeforeUnmount(() => {
    document.removeEventListener("visibilitychange", onVisibility);
    window.removeEventListener("blur", onAttention);
    window.removeEventListener("focus", onAttention);
    away.dispose();
    mentions.dispose();
    tasks.dispose();
    services.dispose();
  });
  return {};
}
