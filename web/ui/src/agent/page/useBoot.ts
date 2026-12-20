import { nextTick, onBeforeUnmount, onMounted, watch } from "vue";
import { joinedRoomSince } from "@/agent/rooms";
import { requestedSentinelId } from "@/agent/sentinelNavigation";
import { api } from "@/api/client";
import { ACTIVITY_POLL_WHEN_PUSHED_MS, startActivityStream } from "@/agent/activityStream";
import { publishActivityNudge } from "@/agent/activityNudges";
import { tellUsageAlerts } from "@/agent/usageAlerts";
import { isDelegatedEmbed, getDelegatedUi } from "@/api/delegated";
import { STUDIO_LAST_SESSION, chooseBootSession, requestedSessionId } from "@/agent/studioContext";
import { takeLocateOnOpen } from "@/agent/homeSessions";
import { planIntent } from "@/agent/composerIntent";
import { requestedPrompt, withPrompt, withoutPrompt } from "@/agent/promptLink";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";
import type { AttachmentsApi } from "./useAttachments";
import type { StudioEntryApi } from "./useStudioEntry";
import type { DockApi } from "./useDock";
import type { CatalogsApi } from "./useCatalogs";
import type { ComposerReferencesApi } from "./useComposerReferences";
import type { TasksApi } from "./useTasks";
import type { SessionsApi } from "./useSessions";
import type { EntryNavigationApi } from "./useEntryNavigation";
import type { AssistantModeApi } from "./useAssistantMode";
import type { StartersApi } from "./useStarters";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "activityStream" | "nudgeTimer" | "adoptActivity" | "adoptWaiting" | "adoptResuming" | "sessions" | "isStudio" | "studioToolPending" |
    "busy" | "current" | "stream" | "studioConfigurationSyncing" | "viewClosed" | "delegatedUiError" |
    "delegatedUi" | "models" | "unavailableTip" | "cwd" | "pendingWorkspace" | "studioError" |
    "storeKey" | "showFlash" | "t" | "conversationPath" | "input" | "superAgent" | "bindComposerDrafts"> &
  Pick<RoomApi,
    "roomsAvailable" | "roomActivity"> &
  Pick<AttachmentsApi,
    "folderInput" | "attachAllowed" | "attachGroups" | "attachMaxMB"> &
  Pick<StudioEntryApi,
    "studioEntryResolving" | "studioEntry" | "authMode" | "tokenRejected" | "loadStudioAgent" |
    "adoptAuthStatus" | "gated" | "entered"> &
  Pick<DockApi,
    "restoreDock"> &
  Pick<CatalogsApi,
    "refreshStudioConfiguration" | "loadModels" | "loadSkills" | "loadMcpMethods" | "loadPanels"> &
  Pick<ComposerReferencesApi,
    "focusComposer"> &
  Pick<TasksApi,
    "requestedTaskSessionId"> &
  Pick<SessionsApi,
    "loadSessions" | "open" | "locateBlock" | "createSession" | "onSkillsChanged"> &
  Pick<EntryNavigationApi,
    "openManagedWebsiteEntry" | "openTaskResultEntry" | "openLegacySentinelEntry" |
    "openSentinelSession"> &
  Pick<AssistantModeApi,
    "enterRemembered"> &
  Pick<StartersApi,
    "loadStarters">;

// Starting the page: delegated pages, the activity stream, and the first load of a
// conversation.
export function useBoot(page: Needs) {
  const {
    activityStream, nudgeTimer, adoptActivity, adoptWaiting, adoptResuming, sessions, isStudio, studioToolPending, busy, current, stream,
    studioConfigurationSyncing, viewClosed, delegatedUiError, delegatedUi, models, unavailableTip, cwd,
    pendingWorkspace, studioError, storeKey, showFlash, t, conversationPath, roomsAvailable, roomActivity,
    folderInput, attachAllowed, attachGroups, attachMaxMB, studioEntryResolving, studioEntry, authMode, tokenRejected,
    loadStudioAgent, adoptAuthStatus, gated, entered, restoreDock, refreshStudioConfiguration, loadModels,
    loadSkills, loadMcpMethods, loadPanels, requestedTaskSessionId, loadSessions, open,
    locateBlock, createSession, onSkillsChanged, openManagedWebsiteEntry, openTaskResultEntry, openLegacySentinelEntry,
    openSentinelSession, enterRemembered, loadStarters, input, superAgent, focusComposer
  } = page;

  // The session a page opens on: the one its address names, and when the
  // Agents page left word to land on what a search found in it
  // (agent/homeSessions.ts), on that sentence, as a pick in the sidebar's
  // search does.
  function openChosen(sid: string) {
    const found = takeLocateOnOpen(sid);
    if (found) locateBlock({ id: sid, path: "", title: "", messages: 0, score: 0 }, { text: "", anchor: found.anchor });
    else open(sid);
  }

  let delegatedBootEpoch = 0;

  // The group conversations the previous activity poll named, for noticing one
  // the person has just been let into.
  let roomActivitySeen: Set<string> | null = null;

  // Pushed: a nudge from the account's activity stream sends the page to look
  // at once; the poll below only backs it up while the stream is connected.
  let lastActivityAt = 0;
  let activityRequest: AbortController | undefined;
  watch(roomsAvailable, (on) => {
    if (!on || activityStream.value || isDelegatedEmbed) return;
    activityStream.value = startActivityStream((n) => {
      publishActivityNudge(n);
      // One of the account's Web services: its panel looks for itself.
      if (n.kind === "web_unit") return;
      // A provider's quota went past the warning line (only administrators
      // are told): say so, with the way to the usage page. Nothing else changed.
      if (n.kind === "usage") {
        void tellUsageAlerts();
        return;
      }
      // Out of a room, or a room renamed: the list itself changed, which the
      // activity counts do not show.
      if (n.what === "removed" || n.what === "renamed") void loadSessions();
      clearTimeout(nudgeTimer.value);
      nudgeTimer.value = setTimeout(() => void refreshActivity(), 150);
    });
  }, { immediate: true });
  async function refreshActivity() {
    // Not from a page standing at its gate: every poll would be a refusal.
    if (isDelegatedEmbed || !entered.value || activityRequest) return;
    lastActivityAt = Date.now();
    const request = activityRequest = new AbortController();
    const timeout = setTimeout(() => request.abort(), 15_000);
    try {
      const activity = await api.sessionsActivity(request.signal);
      if (viewClosed.value || request.signal.aborted) return;
      adoptActivity(activity.busy);
      adoptWaiting(activity.waiting ?? []);
      adoptResuming(activity.resuming ?? {}, activity.resume_kinds ?? {});
      roomActivity.value = activity.rooms ?? {};
      // Let into a room since the last poll (invited, or a request approved):
      // it is in nobody's list yet, so read the list again.
      const named = Object.keys(roomActivity.value);
      if (joinedRoomSince(roomActivitySeen, named, new Set(sessions.value.map((s) => s.id)))) void loadSessions();
      roomActivitySeen = new Set(named);
      // A background child can outlive its parent's busy indicator. Retry only
      // while a capability update is explicitly deferred, without changing the draft.
      if (isStudio && studioToolPending.value && !busy.value && !stream.switching.value && !studioConfigurationSyncing.value) void refreshStudioConfiguration();
    } catch {
      // Non-fatal: the indicators simply lag one cycle.
    } finally {
      clearTimeout(timeout);
      activityRequest = undefined;
    }
  }

  // Slow on purpose: everything the user does themselves lands through the two
  // sources above; this only chases other tabs' work. Hidden tabs do not poll.
  const activityTimer = window.setInterval(() => {
    if (isDelegatedEmbed || document.hidden) return;
    if (activityStream.value?.connected.value && Date.now() - lastActivityAt < ACTIVITY_POLL_WHEN_PUSHED_MS) return;
    void refreshActivity();
  }, 4000);
  const onActivityVisible = () => {
    if (!isDelegatedEmbed && !document.hidden) void refreshActivity();
  };
  document.addEventListener("visibilitychange", onActivityVisible);
  onBeforeUnmount(() => {
    window.clearInterval(activityTimer);
    activityRequest?.abort();
    window.removeEventListener("pogo-skills-changed", onSkillsChanged);
    document.removeEventListener("visibilitychange", onActivityVisible);
    viewClosed.value = true;
    delegatedBootEpoch++;
    // Studio unmounts on the way back to /manage (the classic "/" workbench
    // lives as long as the app, which is why this used to be embed-only):
    // leaving the stream open would keep a dead SSE fetch running against the
    // Agent's session.
    if (isDelegatedEmbed || isStudio) stream.disconnect();
  });

  async function loadDelegatedPage() {
    const epoch = ++delegatedBootEpoch;
    studioEntryResolving.value = true;
    studioEntry.reset();
    authMode.value = "delegated";
    tokenRejected.value = false;
    delegatedUiError.value = null;
    delegatedUi.value = null;
    try {
      const ui = await getDelegatedUi();
      if (viewClosed.value || epoch !== delegatedBootEpoch) return;
      delegatedUi.value = ui;
      models.value = ui.models.models;
      if (!ui.capabilities.conversation) throw new Error(unavailableTip.value);
      const res = await api.sessions();
      if (viewClosed.value || epoch !== delegatedBootEpoch) return;
      sessions.value = res.sessions;
      cwd.value = res.cwd;
      adoptActivity(res.sessions.filter((s) => s.busy).map((s) => s.id));
      if (pendingWorkspace.value === null && sessions.value.length > 0) open(sessions.value[0].id);
      else if (sessions.value.length === 0 && pendingWorkspace.value === null) await createSession();
      else studioEntry.finishWithoutSession();
    } catch (err) {
      if (!viewClosed.value && epoch === delegatedBootEpoch) delegatedUiError.value = (err as Error).message;
    } finally {
      if (!viewClosed.value && epoch === delegatedBootEpoch) studioEntryResolving.value = false;
    }
  }

  // The Studio error page's retry: repeat the boot steps that could have been
  // the failure — the Agent fetch, the ordinary loaders, the session pick.
  // Everything here is idempotent (loaders overwrite; open() no-ops on an
  // unchanged session), so a retry after a transient error just lands where a
  // fresh load would have.
  async function retryStudio() {
    if (!isStudio || viewClosed.value) return;
    studioEntryResolving.value = true;
    studioEntry.reset();
    studioError.value = null;
    try {
      await loadConversation();
    } finally {
      studioEntryResolving.value = false;
    }
  }

  async function initializeConversation() {
    if (isDelegatedEmbed) {
      await loadDelegatedPage();
      return;
    }
    window.addEventListener("pogo-skills-changed", onSkillsChanged);
    // webkitdirectory is a prefixed attribute, so it is set on the element
    // rather than bound in the template; presence is what the browser reads.
    folderInput.value?.setAttribute("webkitdirectory", "");
    folderInput.value?.setAttribute("directory", "");
    // Who is signed in comes first: a page nobody is signed in on stops at its
    // gate here, having asked for nothing the server would refuse.
    try {
      const status = await api.authStatus();
      adoptAuthStatus(status);
      if (!gated.value && !viewClosed.value) page.bindComposerDrafts(status.user || "");
    } catch {
      authMode.value = "token";
    }
    if (gated.value || viewClosed.value) return;
    await loadConversation();
  }

  async function loadConversation() {
    if (isStudio && !(await loadStudioAgent())) return;
    // Only the scoped session catalog determines which conversation can open.
    // Fetch it first so optional catalogs cannot take its HTTP connection.
    if (!await loadSessions() || viewClosed.value || tokenRejected.value) return;
    void restoreDock(loadPanels);
    await selectConversation();
    if (viewClosed.value) return;
    void loadModels();
    void loadStarters();
    // A selected Studio session loads its own effective tools on connection.
    if (!isStudio || !current.value) {
      void loadSkills();
      void loadMcpMethods();
    }
    // The attachment allowlist the door check and the picker's accept attribute
    // read. Seeded with the server's default so both work before (or without)
    // the fetch; the server stays the authority and re-reads it per upload.
    api.getAttachmentPolicy().then(
      (p) => {
        attachAllowed.value = new Set(p.allowed_exts);
        if (p.groups?.length) attachGroups.value = p.groups;
        attachMaxMB.value = p.max_mb;
      },
      () => {},
    );
    // The red dot's first reading; the 60s poll keeps it honest from here.
  }

  async function selectConversation() {
    // A link with words for the box (agent/promptLink.ts): an ordinary Agent's
    // go in a new conversation unless the link names one; the account's own
    // assistant has one conversation, and they go there.
    const prompt = isStudio ? requestedPrompt(location.search) : null;
    if (isStudio) {
      if (openManagedWebsiteEntry()) { studioEntry.finishWithoutSession(); return; }
      const requestedTaskResult = requestedTaskSessionId();
      if (requestedTaskResult) {
        await openTaskResultEntry(requestedTaskResult);
        studioEntry.finishWithoutSession();
        return;
      }
      // Deep link (?c=) → this Agent's remembered session → the list's first
      // row. A candidate absent from THIS Agent's list is ignored (never adopt
      // another Agent's memory), and a requested one that failed validation is
      // said out loud instead of silently opening an unrelated conversation.
      // A link that names one of this Agent's conversations is a request to
      // open it. A "new conversation" draft left open earlier outranks the
      // remembered conversation, not a link: without this, opening a group
      // conversation from the list landed on the blank draft.
      if (pendingWorkspace.value !== null && sessions.value.some((s) => s.id === requestedSessionId(location.search))) pendingWorkspace.value = null;
      if (pendingWorkspace.value === null) {
        const requested = requestedSessionId(location.search);
        const remembered = localStorage.getItem(storeKey(STUDIO_LAST_SESSION));
        if (await openLegacySentinelEntry(requested || remembered)) {
          studioEntry.finishWithoutSession();
          return;
        }
        const sid = chooseBootSession(sessions.value, requested, remembered);
        if (requested && requested !== sid) {
          showFlash(
            t("uiCoverage.app.foreignConversation"),
            "error",
          );
          if (!sid) history.replaceState(null, "", conversationPath());
        }
        // Where this account last chose to work with the Agent — its assistant
        // when it never chose — is the way in; a link to one conversation
        // still opens that conversation.
        if (!requested && prompt !== null && !superAgent.value) await createSession();
        else if (!requested && (await enterRemembered())) { /* opened the Router, or the latest conversation */ }
        else if (sid) openChosen(sid);
        else await createSession();
      } else studioEntry.finishWithoutSession();
      const sentinel = requestedSentinelId(location.search);
      if (sentinel) {
        await openSentinelSession(sentinel);
        studioEntry.finishWithoutSession();
      }
    } else if (pendingWorkspace.value === null && sessions.value.length > 0) open(sessions.value[0].id);
    else if (sessions.value.length === 0 && pendingWorkspace.value === null) await createSession();
    if (prompt !== null) putLinkPromptInBox(prompt);
  }

  // The link's words go in the box, after the person's own draft and never in
  // its place, and are never sent: the person reads them and presses Enter.
  // They leave the address so a reload does not put them in again.
  function putLinkPromptInBox(text: string) {
    history.replaceState(history.state, "", withoutPrompt(location.href));
    if (viewClosed.value || (!current.value && pendingWorkspace.value === null)) return;
    const plan = planIntent({ text });
    if (plan.kind === "rejected") {
      showFlash(t("promptLink.refused"), "error");
      return;
    }
    const next = withPrompt(input.value, plan.text);
    input.value = next.text;
    showFlash(t(next.appended ? "promptLink.appended" : "promptLink.filled"));
    void nextTick(() => focusComposer());
  }

  onMounted(async () => {
    try {
      await initializeConversation();
    } finally {
      // The entry can now display the selected session once its snapshot arrives.
      studioEntryResolving.value = false;
    }
  });

  return {
    loadDelegatedPage, retryStudio,
  };
}

export type BootApi = ReturnType<typeof useBoot>;
