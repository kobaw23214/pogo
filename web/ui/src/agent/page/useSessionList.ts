import { computed, nextTick, onBeforeUnmount, ref, watch, type Ref } from "vue";
import { scrollMotion } from "@/agent/reducedMotion";
import { attachmentWorkspacePath } from "@/agent/officeFiles";
import { listedSessions, workflowDecisionIds } from "@/agent/assistantMode";
import { sessionDisplayName } from "@/agent/superAssistantName";
import { finishedElsewhere, rowStatus, viewGroups, waitingSessions, type RowStatus, type SessionGroup, type SessionGroupKey, type SidebarView } from "@/agent/sessionGroups";
import type { WorkspaceFileScope } from "@/agent/workspaceFileNavigation";
import type { WorkspaceFileTarget } from "@/agent/workspaceFileLinks";
import { baseName as dirBaseName } from "@/agent/fmtRel";
import { applySearchHighlight, clearSearchHighlight } from "@/agent/searchHighlight";
import { api } from "@/api/client";
import { platformApi } from "@/api/platform";
import { isDelegatedEmbed } from "@/api/delegated";
import type { SessionHit, RoomSearchHit, SessionInfo } from "@/api/types";
import type { AssistantStatusSource } from "@/agent/assistantStatus";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";
import type { DockApi } from "./useDock";
import type { RailApi } from "./useRail";

// ── The session list (board 07) ─────────────────────────────────────────────
// One row per conversation, grouped by when it was last active (今天 / 昨天 /
// 过去 7 天 / 更早, pinned ones on top), and one status on the right of each
// row. It used to be grouped by workspace directory, which in Studio is named
// after the Agent's internal id — the groups read "ag_21922ca…" — and a second
// "recent" strip listed every session again underneath.
/** What this area reads from the ones before it. */
type Needs = { assistantStatus: AssistantStatusSource } & Pick<PageStateApi,
    "cwd" | "sessions" | "current" | "t" | "storeKey" | "stream" | "canUse" | "isStudio" |
    "studioAgentId" | "studioAgent" | "scroller" | "stickToBottom" | "timeline" | "busyIds" | "isBusy" | "isWaitingRemote" |
    "resumeAtOf" | "pendingWorkspace" | "showFlash"> &
  Pick<RoomApi,
    "roomsAvailable" | "roomHasOlder" | "loadEarlierRoomLines" | "roomRequests" | "roomBadge"> &
  Pick<DockApi,
    "openCurrentHTMLPreviewBrowser"> &
  Pick<RailApi,
    "convInner">;

// The session list in the sidebar: project groups, recent sessions, search, and locating a
// session or room; the current workspace.
export function useSessionList(page: Needs) {
  const {
    cwd, sessions, current, t, storeKey, stream, canUse, isStudio, studioAgentId, studioAgent, scroller, stickToBottom,
    timeline, busyIds, isBusy, isWaitingRemote, resumeAtOf, pendingWorkspace, showFlash, roomsAvailable, roomHasOlder, loadEarlierRoomLines, roomRequests,
    roomBadge, openCurrentHTMLPreviewBrowser, convInner
  } = page;

  // A session's workspace relative to the server root; "" means the root
  // itself, which gets no chip — the common case stays quiet.
  function wsOf(s: SessionInfo): string {
    // A group conversation's files live under its room's root, which the file
    // requests name (setRoomContext); its workspace is relative to that root.
    if (s.room) return s.room.workspace;
    if (!s.cwd || !cwd.value) return "";
    const prefix = cwd.value.endsWith("/") ? cwd.value : cwd.value + "/";
    return s.cwd.startsWith(prefix) ? s.cwd.slice(prefix.length) : "";
  }

  // Waiting for you: a run another session reported held up (the activity
  // poll), or the one on screen with a confirmation or a question that stops
  // it, or a room with requests for you to decide.
  const waitingHere = computed(() => {
    const live = stream.live.value;
    return live.pending_gates.length > 0 || live.pending_user_inputs.some((request) => !request.async);
  });
  const workflowWaits = computed(() => new Set(page.assistantStatus.items.value
    .filter(item => workflowDecisionIds(item.workflow_actions).length > 0)
    .map(item => item.worker_session_id)));
  function isWaiting(s: SessionInfo): boolean {
    if (workflowWaits.value.has(s.id) || isWaitingRemote(s.id) || roomRequests(s) > 0) return true;
    return s.id === stream.displaySessionId.value && waitingHere.value;
  }

  // A result that arrived while you were looking at another conversation: the
  // row gets a dot and a bold title until it is opened. Remembered per Agent,
  // so a reload does not forget what you have not seen.
  const UNSEEN_KEY = "pogo:unseen-results";
  const readUnseen = (): Set<string> => {
    try { return new Set(JSON.parse(localStorage.getItem(storeKey(UNSEEN_KEY)) ?? "[]") as string[]); } catch { return new Set(); }
  };
  const unseenResults = ref(readUnseen());
  watch(unseenResults, (v) => { try { localStorage.setItem(storeKey(UNSEEN_KEY), JSON.stringify([...v])); } catch { /* private mode */ } }, { deep: true });
  watch(busyIds, (after, before) => {
    const ended = finishedElsewhere(before ?? {}, after, current.value);
    if (ended.length) unseenResults.value = new Set([...unseenResults.value, ...ended]);
  });
  watch(current, (id) => {
    if (id && unseenResults.value.has(id)) {
      const next = new Set(unseenResults.value);
      next.delete(id);
      unseenResults.value = next;
    }
  });

  // Stopped at a step nobody confirmed (the list's "unconfirmed"), as the list
  // last said — unless the conversation was seen running since it was read:
  // the run that started cleared it on the server, and the list is read again
  // only now and then.
  const listedAt = ref(0);
  watch(sessions, () => { listedAt.value = Date.now(); });
  const seenRunning = ref<Record<string, number>>({});
  watch(busyIds, (now) => {
    const at = Date.now();
    const ids = Object.keys(now).filter((id) => now[id]);
    if (ids.length) seenRunning.value = { ...seenRunning.value, ...Object.fromEntries(ids.map((id) => [id, at])) };
  });
  function isStopped(s: SessionInfo): boolean {
    return !!s.unconfirmed && !isBusy(s.id) && (seenRunning.value[s.id] ?? 0) < listedAt.value;
  }
  /** Waiting for the person (parity 10): a decision holding a run up, or a run stopped at a step nobody confirmed. */
  const needsYou = (s: SessionInfo) => isWaiting(s) || isStopped(s);

  // A conversation written in again comes back out of the archive: a run
  // starting in the one on screen takes it out.
  watch(() => (current.value && isBusy(current.value) ? current.value : ""), (sid) => {
    const row = sid ? sessions.value.find((s) => s.id === sid) : undefined;
    if (!row?.archived || isDelegatedEmbed) return;
    api.updateSession(sid, { archived: false }).then(() => {
      sessions.value = sessions.value.map((s) => (s.id === sid ? { ...s, archived: false } : s));
    }).catch(() => { /* it stays in the archive, where its menu takes it out */ });
  });

  // What the list shows: every conversation not put away, the ones waiting
  // for the person (the entry at the top), or the archive (the line at the
  // bottom). Starting a new conversation goes back to the whole list, where
  // its row will be.
  const sidebarView = ref<SidebarView>("all");
  watch(current, (id) => { if (id === null) sidebarView.value = "all"; });
  // Assistant conversations live in assistant mode; group conversations are
  // listed only on a group conversation's page, and then alone (listedSessions).
  const listed = computed(() => listedSessions(sessions.value, current.value));
  const waitingCount = computed(() => waitingSessions(listed.value, needsYou).length);
  const archivedCount = computed(() => listed.value.filter((s) => s.archived).length);
  const sessionGroups = computed<SessionGroup[]>(() => {
    const waiting = new Set(listed.value.filter(isWaiting).map((s) => s.id));
    return viewGroups(sidebarView.value, listed.value, Date.now(), (id) => waiting.has(id), needsYou);
  });
  const GROUP_LABELS: Record<SessionGroupKey, string> = {
    pinned: "agentView.sidebar.pinned", today: "agentView.sidebar.groupToday", yesterday: "agentView.sidebar.groupYesterday",
    week: "agentView.sidebar.groupWeek", earlier: "agentView.sidebar.groupEarlier",
    waiting: "agentView.sidebar.waitingForMe", archived: "agentView.sidebar.archived",
  };
  const groupLabel = (key: SessionGroupKey) => t(GROUP_LABELS[key]);

  function statusOf(s: SessionInfo): RowStatus {
    return rowStatus({
      waiting: isWaiting(s), running: isBusy(s.id), stopped: isStopped(s), resuming: resumeAtOf(s.id) !== undefined,
      unread: !!roomBadge(s), fresh: unseenResults.value.has(s.id),
    });
  }

  // The open session's workspace, root-relative ("" = the root): the file
  // panel scopes its tree and the changes view's workspace scope to it.
  const currentWorkspace = computed(() => {
    const s = sessions.value.find((x) => x.id === current.value);
    return s ? wsOf(s) : "";
  });

  // The top bar's workspace (board 08): the folder the conversation works in,
  // by name; the full path is one click away. A new conversation's is the one
  // it will be created in. In Studio that folder is named after the Agent's
  // internal id, which means nothing to anyone: the chip says "workspace".
  const workspacePath = computed(() => {
    const s = sessions.value.find((x) => x.id === current.value);
    if (s?.room) return "";
    if (s?.cwd) return s.cwd;
    // A new conversation of a Studio Agent is created in the Agent's own
    // folder, the one its other conversations live in.
    if (!s && isStudio) {
      const sibling = sessions.value.find((x) => x.cwd && !x.room);
      if (sibling?.cwd) return sibling.cwd;
    }
    const root = (cwd.value || "").replace(/\/$/, "");
    const rel = pendingWorkspace.value ?? "";
    return root && rel ? `${root}/${rel}` : root;
  });
  const workspaceLabel = computed(() => {
    const name = workspacePath.value ? dirBaseName(workspacePath.value) : "";
    if (!name) return "";
    return name === studioAgentId || /^ag_[0-9a-f]{8,}$/i.test(name) ? t("agentView.topbar.workspace") : name;
  });

  async function copyWorkspacePath() {
    try {
      await navigator.clipboard.writeText(workspacePath.value);
      showFlash(t("agentView.topbar.pathCopied"));
    } catch {
      // No clipboard on an insecure origin: the popover's path stays selectable.
    }
  }

  // Citation locators are relative to their session, so never fall back to the
  // server root while that session's workspace is still unknown or outside it.
  const citationWorkspaceReady = computed(() => {
    const s = sessions.value.find((x) => x.id === current.value);
    if (!s?.cwd || !cwd.value) return false;
    const root = cwd.value.replace(/\/$/, "");
    return s.cwd.replace(/\/$/, "") === root || currentWorkspace.value !== "";
  });
  const informationSource = ref<{ id: string; version: number } | null>(null);

  function workspaceFileScope(session: SessionInfo | undefined): WorkspaceFileScope | null {
    if (!session?.cwd || !cwd.value || !canUse("attachments")) return null;
    const workspace = wsOf(session);
    if (!workspace && session.cwd.replace(/\/$/, "") !== cwd.value.replace(/\/$/, "")) return null;
    return { conversationId: session.id, cwd: session.cwd, workspace, root: cwd.value };
  }

  function answerFileScope(): WorkspaceFileScope | null {
    return stream.switching.value ? null : workspaceFileScope(sessions.value.find(item => item.id === current.value));
  }

  function peekHTMLPreviewScope(sessionId: string): WorkspaceFileScope | null {
    // Room workspaces require their own request scope. A Peek can show a
    // different session from the main conversation, so use its catalog row.
    const session = sessions.value.find(item => item.id === sessionId);
    return isDelegatedEmbed || session?.room ? null : workspaceFileScope(session);
  }

  async function openAnswerHTMLPreview(target: WorkspaceFileTarget, origin: Pick<WorkspaceFileScope, "conversationId" | "cwd">) {
    const scope = answerFileScope();
    if (!scope || scope.conversationId !== origin.conversationId || scope.cwd !== origin.cwd || !/\.html?$/i.test(target.path)) return;
    const fullPath = attachmentWorkspacePath(scope.workspace, target.path);
    const preview = await api.createHTMLPreview(scope.conversationId, fullPath);
    await openCurrentHTMLPreviewBrowser({ url: preview.url, id: preview.id, sessionId: scope.conversationId, path: fullPath });
  }

  // The sidebar's search box: full-text across every saved transcript, answered
  // server-side by the session index. Debounced with the codebase's plain-timer
  // pattern; a sequence number drops stale responses, so a slow earlier query
  // cannot overwrite a newer one's results. A null hits list is the box's "no
  // query" state — an empty array is "queried, nothing matched".
  const sessionQuery = ref("");
  const sessionHits = ref<SessionHit[] | null>(null);
  // What members said in this Agent's rooms, searched beside the titles: chat
  // lines live in each room's log, not in the transcripts the titles stand for.
  const roomHits = ref<RoomSearchHit[]>([]);
  // Studio's search of what was said is under way: "nothing matched" waits for it.
  const sessionSearching = ref(false);
  // The server refused the words as too many to search (a code, not a
  // failure): the box says so in place of "nothing matched".
  const sessionQueryTooLong = ref(false);
  let searchSeq = 0;
  let searchTimer: ReturnType<typeof setTimeout> | undefined;

  watch(sessionQuery, (q) => {
    clearTimeout(searchTimer);
    const seq = ++searchSeq;
    const trimmed = q.trim();
    roomHits.value = [];
    sessionSearching.value = false;
    sessionQueryTooLong.value = false;
    if (!trimmed) {
      sessionHits.value = null;
      return;
    }
    if (isDelegatedEmbed || isStudio) {
      // Titles first, at once, over the list this page shows: the group
      // conversations on a room's page, the rest elsewhere. Then, in Studio,
      // what was said: the server searches the caller's own conversations
      // with this Agent (never anyone else's, never another Agent's) and the
      // hits it quotes join below the title matches — each a name and the
      // sentence that matched, a click away from that message. What members
      // said in a room is found further down, as group chat messages.
      const query = trimmed.toLocaleLowerCase();
      const listed = listedSessions(sessions.value, current.value);
      const titled = listed.filter((s) => sessionDisplayName(studioAgent.value, s.title, t).toLocaleLowerCase().includes(query)).map((s): SessionHit => ({ ...s, score: 0 }));
      sessionHits.value = titled;
      if (!isStudio) return;
      sessionSearching.value = true;
      searchTimer = setTimeout(() => {
        // Each answer shows as it comes: a slow room search never holds back
        // what was said in the conversations, nor the other way round.
        void platformApi.sessionSearch(studioAgentId, trimmed).then(
          (res) => { if (seq === searchSeq) sessionHits.value = mergeContentHits(titled, res.hits, listed); },
          // A failed content search leaves the title matches standing on their own.
          (e: unknown) => { if (seq === searchSeq) sessionQueryTooLong.value = queryTooLong(e); },
        ).finally(() => { if (seq === searchSeq) sessionSearching.value = false; });
        if (roomsAvailable.value) {
          void api.roomSearch(trimmed, studioAgentId).then((hits) => { if (seq === searchSeq) roomHits.value = hits; }, () => {});
        }
      }, 250);
      return;
    }
    searchTimer = setTimeout(async () => {
      try {
        const res = await api.sessionSearch(trimmed);
        if (seq === searchSeq) sessionHits.value = res.hits;
      } catch (e) {
        if (seq === searchSeq) {
          sessionHits.value = [];
          sessionQueryTooLong.value = queryTooLong(e);
        }
      }
    }, 250);
  });

  function queryTooLong(e: unknown): boolean {
    return (e as { code?: unknown } | null)?.code === "search_query_too_long";
  }

  // Title matches keep their place at the top, and take the quotes when what
  // was said matched too; the conversations found only by what was said
  // follow, best match first. A hit names a conversation of this page's list
  // or is left out: the page shows the list's own row for it (live title,
  // busy state), and a conversation the list does not show is not this
  // page's to open.
  function mergeContentHits(titled: SessionHit[], content: SessionHit[], listed: SessionInfo[]): SessionHit[] {
    const rows = new Map(listed.map((s) => [s.id, s]));
    const quotes = new Map(content.filter((h) => rows.has(h.id) && h.blocks?.length).map((h) => [h.id, h]));
    const top = titled.map((h) => (quotes.has(h.id) ? { ...h, blocks: quotes.get(h.id)!.blocks } : h));
    const named = new Set(titled.map((h) => h.id));
    const rest = [...quotes.values()].filter((h) => !named.has(h.id)).map((h) => ({ ...rows.get(h.id)!, score: h.score, blocks: h.blocks }));
    return [...top, ...rest];
  }

  // A hit's project, for the same "which workspace was this" cue the recents
  // strip gives — a search crosses projects by design, the project groups don't.
  function hitProject(h: SessionHit): string {
    // In Studio every session shares the Agent's workspace, named after its
    // internal id: there is nothing to tell apart, and the id means nothing.
    return h.cwd && !isStudio ? dirBaseName(h.cwd) : "";
  }

  // Splits text into plain and matched runs for the current query, so titles
  // and snippets can paint their keywords with <mark> without v-html. Matching
  // is case-insensitive per whitespace-separated term, mirroring the backend's
  // trigram/LIKE behaviour.
  function hiParts(text: string): { t: string; m: boolean }[] {
    const terms = sessionQuery.value
      .trim()
      .split(/\s+/)
      .filter(Boolean)
      .map((x) => x.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"));
    if (!terms.length || !text) return [{ t: text, m: false }];
    const re = new RegExp(`(${terms.join("|")})`, "gi");
    const out: { t: string; m: boolean }[] = [];
    // split with one capture group alternates plain/match, matches at odd idx.
    text.split(re).forEach((p, i) => {
      if (p) out.push({ t: p, m: i % 2 === 1 });
    });
    return out;
  }

  // A room chat hit: open the room and bring the line into view, reading
  // further back in its log when the line is older than what is loaded.
  const pendingRoomLocate = ref<{ sid: string; seq: number } | null>(null);

  async function doLocateRoom() {
    const p = pendingRoomLocate.value;
    if (!p) return;
    // The room's log arrives after the conversation opens; give it a moment,
    // then page back until the line is loaded.
    for (let i = 0; i < 40 && pendingRoomLocate.value === p; i++) {
      if (current.value !== p.sid) return;
      const el = convInner.value?.querySelector<HTMLElement>(`[data-room-seq="${p.seq}"]`);
      if (el && scroller.value) {
        pendingRoomLocate.value = null;
        stickToBottom.value = false;
        const body = scroller.value;
        const top = el.getBoundingClientRect().top - body.getBoundingClientRect().top + body.scrollTop;
        body.scrollTo({ top: Math.max(0, top - 80), behavior: scrollMotion() });
        el.classList.add("room-line-found");
        setTimeout(() => el.classList.remove("room-line-found"), 2400);
        return;
      }
      const oldest = stream.roomLog.value[0]?.seq;
      if (!stream.switching.value && oldest && oldest > p.seq && roomHasOlder.value) await loadEarlierRoomLines();
      else await new Promise((resolve) => setTimeout(resolve, 150));
    }
    if (pendingRoomLocate.value === p) pendingRoomLocate.value = null;
  }
  watch(() => stream.switching.value, (sw) => {
    if (!sw && pendingRoomLocate.value) void nextTick(doLocateRoom);
  });

  // ── Search-hit locating ────────────────────────────────────────────────────
  // A block's anchor is a verbatim cut of one message's text, so finding the
  // message is a substring test over the loaded conversation — no id plumbing
  // between the transcript and the stream. The jump itself waits for the
  // session's snapshot when the click crossed sessions: open() only starts the
  // stream, and doLocate runs once switching flips back to false.
  const pendingLocate = ref<{ sid: string; anchor: string } | null>(null);

  // A reveal signal only fires its WorkLog watchers on a CHANGE of value, and
  // nothing ever resets them — so a second locate into the same fold, after the
  // reader re-folded it by hand, would set the id the ref already holds, no
  // watcher would run, and the jump would land on a still-collapsed fold. An
  // unchanged id therefore goes through a "" reset first, re-arming the fire.
  function revealSignal(signal: Ref<string>, id: string) {
    if (!id) return;
    if (signal.value !== id) {
      signal.value = id;
      return;
    }
    signal.value = "";
    void nextTick(() => {
      signal.value = id;
    });
  }

  // Prose stays visible in ActivityList. This also handles hidden legacy anchors
  // and process targets without depending on the old animated fold markup.
  function isFoldedAway(el: HTMLElement): boolean {
    return el.getClientRects().length === 0;
  }

  // While the search box holds a query the open conversation keeps every
  // occurrence painted; clearing the box is what ends it. Ranges die with the
  // nodes they point at, so the paint is reapplied (debounced) whenever the
  // conversation re-renders.
  let hlTimer: ReturnType<typeof setTimeout> | undefined;
  watch([sessionQuery, timeline, () => stream.liveVersion.value, current], () => {
    clearTimeout(hlTimer);
    hlTimer = setTimeout(() => {
      if (!sessionQuery.value.trim()) clearSearchHighlight();
      else applySearchHighlight(convInner.value, sessionQuery.value);
    }, 200);
  });
  onBeforeUnmount(() => {
    clearTimeout(hlTimer);
    clearSearchHighlight();
  });

  return {
    wsOf, sessionGroups, groupLabel, statusOf, unseenResults, sidebarView, waitingCount, archivedCount,
    currentWorkspace, workspacePath, workspaceLabel, copyWorkspacePath, citationWorkspaceReady, informationSource, answerFileScope, peekHTMLPreviewScope, openAnswerHTMLPreview,
    sessionQuery, sessionHits, roomHits, sessionSearching, sessionQueryTooLong, hitProject, hiParts, pendingRoomLocate, doLocateRoom, pendingLocate,
    revealSignal, isFoldedAway,
  };
}

export type SessionListApi = ReturnType<typeof useSessionList>;
