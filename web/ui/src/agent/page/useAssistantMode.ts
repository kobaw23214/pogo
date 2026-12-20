import { computed, nextTick, onBeforeUnmount, ref, watch } from "vue";
import type { ComposerShortcutPart } from "@/agent/composerParts";
import { canvasReturn, canvasSession, entryView, hasActiveWork, isAssistantConversation, latestOrdinarySession, sessionDisplayTitle, sessionWorkflowActions, waitingCount, type AssistantView, type CanvasBorrow } from "@/agent/assistantMode";
import { createModeSlide, type ModeSlideDirection } from "@/agent/modeSlideMotion";
import type { AssistantStatusSource } from "@/agent/assistantStatus";
import { platformApi } from "@/api/platform";
import type { PageStateApi } from "./usePageState";
import type { DockApi } from "./useDock";
import type { HubApi } from "./useHub";
import type { SessionsApi } from "./useSessions";
import type { StudioEntryApi } from "./useStudioEntry";
import type { EntryNavigationApi } from "./useEntryNavigation";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "studioAgentId" | "managedChat" | "superAgent" | "draftPolicyDefault" | "current" | "pendingWorkspace" |
    "draftPolicyChosen" | "draftPolicyMode" | "sessions" | "exchanges" | "viewClosed" | "t" | "stream" |
    "scroller" | "showFlash"> &
  { assistantStatus: AssistantStatusSource } &
  Pick<StudioEntryApi,
    "studioEntryResolving"> &
  Pick<DockApi,
    "workflowImmersiveRequested"> &
  Pick<HubApi,
    "floatingConversationActive" | "workflowCanvasActive"> &
  Pick<SessionsApi,
    "loadSessions" | "open" | "createSession"> &
  Pick<EntryNavigationApi,
    "openAssistantSession">;

// The assistant mode: its status, peeking into a delegated session, and switching between
// the assistant and the conversation.
export function useAssistantMode(page: Needs) {
  const {
    studioAgentId, managedChat, superAgent, draftPolicyDefault, current, pendingWorkspace, draftPolicyChosen,
    draftPolicyMode, sessions, exchanges, viewClosed, t, stream, scroller, showFlash, assistantStatus, studioEntryResolving,
    workflowImmersiveRequested, floatingConversationActive, workflowCanvasActive, loadSessions, open,
    createSession, openAssistantSession
  } = page;

  // Assistant mode (docs/assistant-mode-p0.md): the Agent's Router conversation
  // as one window, with the Agent's sessions on its right in place of the
  // session list. It is the default way into a managed Agent; session mode is
  // the classic list.
  // "我的助理" is an assistant already, with its one conversation: the server
  // refuses every assistant-mode route for it (web/super_assistant.go
  // superAppGuard), on its own page and on a room page where it is a member's
  // Agent. So nothing here asks, offers the switch or shows its cards there.
  const assistantModeAvailable = computed(() => !superAgent.value);
  draftPolicyDefault.value = () => assistantStatus.approvalMode.value || "standard";
  watch(() => assistantStatus.approvalMode.value, mode => {
    // The status arrived after the draft opened: show where it will start.
    if (mode && !current.value && pendingWorkspace.value !== null && !draftPolicyChosen.value) draftPolicyMode.value = mode;
  });
  const assistantLayout = computed(() => !floatingConversationActive.value &&
    isAssistantConversation(managedChat, sessions.value, current.value, assistantStatus.router.value));
  const assistantWaiting = computed(() => waitingCount(assistantStatus.items.value));
  function workflowActionsForTurn(sessionId: string, idleTurn?: string) {
    return sessionWorkflowActions(assistantStatus.items.value, sessionId, idleTurn);
  }
  const assistantActive = computed(() => hasActiveWork(assistantStatus.items.value));
  const assistantSwitching = ref(false);
  /** Which of the two the page is in. Until it has opened on one it is in
   * neither, and what is picked meanwhile is where it opens. */
  const modeKnown = computed(() => !studioEntryResolving.value || !!current.value);
  const modePicked = ref<AssistantView | null>(null);
  const modeShown = computed<AssistantView | null>(() =>
    modeKnown.value ? (assistantLayout.value ? "assistant" : "session") : modePicked.value);
  watch(modeKnown, (known) => {
    const picked = modePicked.value;
    if (!known || !picked) return;
    modePicked.value = null;
    // Nothing was opened: an error, or the page's gate.
    if (viewClosed.value || (!current.value && pendingWorkspace.value === null)) return;
    if (modeShown.value === picked) rememberView(picked);
    else void switchMode(picked); // it was picked on the way to the other
  });
  // The right column lists the Agent's sessions: reload the list when a work item
  // names a session it has not seen yet (a new Worker) or moves on, so titles,
  // times and counts follow what the assistant is doing in them.
  watch(() => assistantStatus.items.value.map(item => `${item.id}:${item.worker_session_id}:${item.state}:${item.runs ?? 0}`).join("|"), (key, previous) => {
    if (assistantLayout.value && previous !== undefined && key !== previous) void loadSessions();
  });
  /** Where sessions' replies go in the assistant conversation: after the
   * exchange that was the latest when they arrived, before the next one. The
   * first timed exchange also takes anything earlier; untimed ones take none. */
  const assistantReplyWindows = computed(() => {
    const windows = new Map<string, { from?: number; to?: number }>();
    if (!assistantLayout.value) return windows;
    const list = exchanges.value;
    const starts = list.map(ex => ex.startedAt ?? ex.user?.ts);
    const first = starts.findIndex(start => start !== undefined);
    list.forEach((ex, i) => {
      if (starts[i] === undefined) return;
      const to = starts.slice(i + 1).find(start => start !== undefined);
      windows.set(ex.id, { from: i === first ? undefined : starts[i], to });
    });
    return windows;
  });

  /** The assistant conversation shown reaches back to its first timed
   * exchange: work items archived since then belong to it, and the status
   * fetches them for its cards and replies. */
  watch(() => {
    if (!assistantLayout.value) return undefined;
    for (const ex of exchanges.value) {
      const at = ex.startedAt ?? ex.user?.ts;
      if (at !== undefined) return at;
    }
    return undefined;
  }, since => assistantStatus.wantArchive(since), { immediate: true });

  /** Opens the Agent's Router, creating it on first use; false when it cannot,
   * or when it is no longer wanted by the time it is there. */
  async function enterAssistant(wanted = () => true): Promise<boolean> {
    if (!managedChat || !studioAgentId || viewClosed.value) return false;
    // The Router is known and listed: open it now, so the switch (and the
    // slide around it) does not wait on a round trip.
    const known = assistantStatus.router.value;
    if (known && sessions.value.some((s) => s.id === known)) {
      open(known);
      return current.value === known;
    }
    try {
      const result = await platformApi.assistant.ensure(studioAgentId);
      const sid = result?.router_session_id ?? "";
      if (viewClosed.value || !/^[A-Za-z0-9_-]{1,160}$/.test(sid)) return false;
      assistantStatus.setRouter(sid);
      if (!wanted()) return false;
      await openAssistantSession(sid);
      return current.value === sid;
    } catch {
      return false;
    }
  }

  /**
   * The way in when the address names no conversation: where this account
   * last chose to work with the Agent, the assistant when it never chose —
   * and before either, what the user picks while that is being asked.
   * The choice is the server's to remember (web/approval.go), so another
   * device follows. False when nothing was opened.
   */
  async function enterRemembered(): Promise<boolean> {
    if (!managedChat || !studioAgentId || viewClosed.value) return false;
    // "我的助理" has no second way in to remember: what the page did before.
    if (!assistantModeAvailable.value) return enterAssistant();
    let view: AssistantView = "assistant";
    try {
      view = entryView((await platformApi.assistant.status(studioAgentId)).view);
    } catch {
      // Not answered: the assistant, as when nothing is on record.
    }
    if (viewClosed.value) return false;
    const assistant = () => (modePicked.value ?? view) === "assistant";
    if (assistant() && (await enterAssistant(assistant))) return true;
    if (assistant() || viewClosed.value) return false;
    const sid = latestOrdinarySession(sessions.value);
    if (sid) open(sid);
    else await createSession();
    return true;
  }
  /** Tells the server which of the two the user switched to. */
  function rememberView(mode: AssistantView) {
    if (!managedChat || !studioAgentId || !assistantModeAvailable.value) return;
    void platformApi.assistant.rememberView(studioAgentId, mode).catch(() => { /* asked again at the next switch */ });
  }

  /** A work item card opens the session the item runs in; an item started a
   * moment ago may not be in the last poll yet. */
  async function openAssistantWork(id: string) {
    const find = () => assistantStatus.history.value.find(entry => entry.id === id);
    if (!find()) await assistantStatus.refresh();
    if (!find()) await assistantStatus.fetchArchived([id]);
    const sid = find()?.worker_session_id;
    if (sid && !viewClosed.value) peekAssistantSession(sid);
  }

  /** The session shown beside the assistant conversation (step two of
   * docs/assistant-mode-p0.md): rows, hand-offs, replies and approvals open it
   * here; "open in session mode" leaves for the full session view. */
  const assistantPeek = ref<string | null>(null);
  const peekRef = ref<{ insert(text: string): void; insertShortcut(part: ComposerShortcutPart): void; decisionSession: string | null } | null>(null);
  /** The open peek's composer, when one is open: in assistant mode the
   * assistant conversation is read-only, so a shortcut or a panel's request
   * meant for a session goes to the session the user is looking at. */
  const peekComposer = () => (assistantLayout.value && assistantPeek.value ? peekRef.value : null);
  function peekAssistantSession(sid: string) {
    if (!/^[A-Za-z0-9_-]{1,160}$/.test(sid) || viewClosed.value) return;
    assistantPeek.value = sid;
    // A session the assistant just opened may not be listed yet: its title
    // follows once the list reloads.
    if (!sessions.value.some((s) => s.id === sid)) void loadSessions();
  }
  function expandAssistantPeek(sid: string) {
    assistantPeek.value = null;
    void modeSlide.run("to-session", () => openAssistantSession(sid));
  }
  // The peeked session is a group conversation: drawn the way this page draws
  // one (the viewer's requests right, others' left with their faces, the
  // room's chat lines in between).
  const assistantPeekRoom = computed(() => !!assistantPeek.value && !!sessions.value.find((s) => s.id === assistantPeek.value)?.room);
  const assistantPeekTitle = computed(() => {
    const sid = assistantPeek.value;
    if (!sid) return "";
    const listed = sessions.value.find((s) => s.id === sid)?.title ?? "";
    const work = assistantStatus.history.value.find((item) => item.worker_session_id === sid);
    return sessionDisplayTitle(listed) || work?.title || t("assistantMode.untitled");
  });
  watch(assistantLayout, (on) => { if (!on) assistantPeek.value = null; });

  /** Assistant ⇄ session: the conversation slides toward the mode it goes to
   * while the switch, and with it the next conversation's loading, runs at once
   * (agent/modeSlideMotion.ts). */
  const modeSliding = ref(false);
  /** Mid-switch, the conversation area belongs to the next conversation: blank
   * while it loads, a skeleton only after 300ms, so a quick load never flashes
   * the previous conversation, a skeleton or the empty welcome. */
  const modeSwap = ref(false);
  const modeSwapSlow = ref(false);
  let modeSwapTimer: ReturnType<typeof setTimeout> | undefined;
  function setModeSwap(on: boolean) {
    clearTimeout(modeSwapTimer);
    modeSwap.value = on;
    modeSwapSlow.value = false;
    if (on) modeSwapTimer = setTimeout(() => { modeSwapSlow.value = true; }, 300);
  }
  watch(() => stream.switching.value, (on) => { if (!on && modeSwap.value && !modeSliding.value) setModeSwap(false); });
  /** From the swap on, the column that comes with the new mode (the session
   * list going to sessions, the assistant's column going back) eases in from
   * its own side; the leaving column never moves. */
  const modeArriving = ref<ModeSlideDirection | null>(null);
  const modeSlide = createModeSlide({
    target: () => scroller.value,
    moving: (value) => {
      modeSliding.value = value;
      if (!value) modeArriving.value = null;
      if (!value && !stream.switching.value) setModeSwap(false);
    },
    swapping: (direction) => {
      modeArriving.value = direction;
      setModeSwap(true);
    },
  });
  onBeforeUnmount(() => { modeSlide.cancel(); clearTimeout(modeSwapTimer); });
  /** Mid-switch and still loading: what the conversation area shows instead. */
  const modeSwapShows = computed<"skeleton" | "blank" | null>(() => {
    if (!modeSwap.value || !stream.switching.value) return null;
    return modeSwapSlow.value ? "skeleton" : "blank";
  });

  /** `chosen`: the user picked the mode themself (the switch, the palette, the
   * sidebar's card), which is what the next visit goes by; a notification
   * bringing the page back to the assistant is not that. */
  async function switchMode(mode: AssistantView, chosen = true) {
    if (!modeKnown.value) { modePicked.value = mode; return; }
    if (assistantSwitching.value) return;
    assistantSwitching.value = true;
    try {
      await modeSlide.run(mode === "assistant" ? "to-assistant" : "to-session", async () => {
        if (mode === "assistant") {
          if (!(await enterAssistant())) { showFlash(t("assistantMode.unavailable"), "error"); return; }
          if (chosen) rememberView(mode);
          return;
        }
        const sid = latestOrdinarySession(sessions.value);
        if (sid) open(sid);
        else await createSession();
        if (chosen) rememberView(mode);
      });
    } finally {
      assistantSwitching.value = false;
    }
  }

  /** In assistant mode the conversation over the workflow canvas is a session,
   * never the read-only assistant conversation: the one open in the peek, else
   * the one session mode would open (a new one when the Agent has none).
   * Closing the canvas comes back to the assistant, with that session in the
   * peek when it was there before or the user wrote to it meanwhile. */
  const canvasBorrow: { value: CanvasBorrow | null } = { value: null };
  async function requestWorkflowImmersive(on: boolean) {
    if (!on || !assistantLayout.value || !current.value || viewClosed.value) {
      workflowImmersiveRequested.value = on;
      return;
    }
    const router = current.value;
    const peek = assistantPeek.value;
    const sid = canvasSession(peek, sessions.value);
    if (sid && !sessions.value.some((s) => s.id === sid)) await loadSessions();
    if (viewClosed.value || current.value !== router) return;
    if (sid) open(sid);
    else await createSession();
    if (viewClosed.value) return;
    if (!current.value || current.value === router) {
      workflowImmersiveRequested.value = true; // no session to borrow: as before
      return;
    }
    const borrow: CanvasBorrow = { router, session: current.value, peek: !!peek, used: false };
    canvasBorrow.value = borrow;
    // Let the switch settle first: the dock drops a canvas request when its
    // session changes.
    await nextTick();
    if (canvasBorrow.value === borrow && current.value === borrow.session) workflowImmersiveRequested.value = true;
  }
  watch(workflowCanvasActive, (active, was) => {
    if (active || !was || !canvasBorrow.value) return;
    const back = canvasReturn(canvasBorrow.value, current.value, sessions.value);
    canvasBorrow.value = null;
    if (viewClosed.value || !back) return;
    open(back.router);
    if (back.peek) assistantPeek.value = back.peek;
  });

  return {
    assistantStatus, assistantModeAvailable, assistantLayout, modeShown, assistantWaiting, assistantActive, workflowActionsForTurn, assistantSwitching,
    assistantReplyWindows, enterAssistant, enterRemembered, openAssistantWork, assistantPeek, peekRef, peekComposer,
    peekAssistantSession, expandAssistantPeek, assistantPeekRoom, assistantPeekTitle, modeSliding, modeArriving,
    modeSwapShows, switchMode, canvasBorrow, requestWorkflowImmersive,
  };
}

export type AssistantModeApi = ReturnType<typeof useAssistantMode>;
