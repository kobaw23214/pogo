import { agentDisplayName } from "@/agent/superAssistantName";
import { computed, nextTick, onBeforeUnmount, provide, ref, watch } from "vue";
import { roomPeerItems, useRoomPeers, type RoomPeerItem } from "@/agent/roomPeers";
import { canRecallRoomRequest, decidesForRun, ROOM_AGENT_ALIAS, roomKeepsChatIn, roomMentionCandidates, roomMentions, roomMentionSpans, roomNamedAgents, roomRecallNotice, waitingLine } from "@/agent/rooms";
import { ROOM_GATE_POLICY } from "@/agent/roomGate";
import type { RoomLogEntry, RoomView } from "@/api/types";
import type { ComposerSuggestion } from "@/agent/composerSuggestions";
import { api, setRoomContext } from "@/api/client";
import { roomReadOnly, roomShared } from "@/agent/roomAccess";
import { isDelegatedEmbed } from "@/api/delegated";
import type { RoomAgent, SessionInfo } from "@/api/types";
import type { PageStateApi } from "./usePageState";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "sessions" | "current" | "stream" | "t" | "isStudio" | "studioAgentId" | "showFlash" |
    "stickToBottom" | "studioAgent" | "input" | "attachments" | "composerParts" | "composerLayout" |
    "inputBox" | "tokenPickerQuery" | "inlineMentionQuery" | "textareaMentionQuery">;

// A group conversation (room): who is in it, its log and requests, lending an Agent, and the
// composer's @mentions.
export function useRoom(page: Needs) {
  const {
    sessions, current, stream, t, isStudio, studioAgentId, showFlash, stickToBottom, studioAgent, input,
    attachments, composerParts, composerLayout, inputBox, tokenPickerQuery, inlineMentionQuery,
    textareaMentionQuery
  } = page;

  // ── Group conversations ────────────────────────────────────────────────────
  // A session row with `room` is a group conversation: several accounts steer
  // this Agent together. The bar above the transcript shows who is in it and
  // who the run works for; approvals and queued messages belong to their
  // people; file requests name the room so its own root resolves.
  const roomMe = ref("");
  // In a room, a request someone else sent sits on the left with their face,
  // IM style, in a bubble of its own; the viewer's own stay on the right.
  function askFromOther(user: { author?: { name: string } | null }): boolean {
    return !!user.author && !!roomMe.value && user.author.name !== roomMe.value;
  }
  const roomsAvailable = ref(false);
  const creatingRoom = ref(false);
  const currentRoom = ref<RoomView | null>(null);
  const currentRoomBrief = computed(() => sessions.value.find((s) => s.id === current.value)?.room ?? null);
  // The room as the bar shows it, once it is this conversation's: it is fetched
  // again on every room event, so its roles are fresher than the session list's.
  const currentRoomLoaded = computed(() => (currentRoom.value && currentRoom.value.id === currentRoomBrief.value?.id ? currentRoom.value : null));
  const roomRole = computed(() => (currentRoomBrief.value ? currentRoomLoaded.value?.my_role || currentRoomBrief.value.my_role : ""));
  // A viewer reads the room and sends nothing: the composer gives way to a line
  // saying so, and the panels beside the conversation leave out their editors.
  const roomViewer = computed(() => roomRole.value === "viewer");
  watch(roomViewer, (viewing) => { roomReadOnly.value = viewing; }, { immediate: true });
  // The members share the conversation's browser, sign-ins and all: its panel
  // says so.
  watch(() => !!currentRoomBrief.value, (inRoom) => { roomShared.value = inRoom; }, { immediate: true });
  onBeforeUnmount(() => { roomReadOnly.value = false; roomShared.value = false; });
  const roomDecides = computed(() => decidesForRun(roomRole.value, stream.run.value.driver, roomMe.value));
  const roomWaiting = computed(() => {
    if (!currentRoomBrief.value || roomDecides.value) return "";
    const driver = stream.run.value.driver;
    // Until the member list arrives, the person's own role is still known: it
    // settles the line when the run is their own.
    const own = driver && driver.name === roomMe.value && roomRole.value ? [{ username: roomMe.value, role: roomRole.value }] : undefined;
    return waitingLine(driver, t, currentRoomLoaded.value?.members ?? own);
  });
  provide(ROOM_GATE_POLICY, computed(() => ({ waitingFor: roomWaiting.value, noRemember: !!currentRoomBrief.value })));
  if (isStudio) {
    void api.authStatus().then((status) => {
      roomMe.value = status.user ?? "";
      roomsAvailable.value = status.password && !!status.user;
    }).catch(() => {});
  }
  let roomLoad = 0;
  async function loadCurrentRoom() {
    const brief = currentRoomBrief.value;
    const mine = ++roomLoad;
    if (!brief) {
      currentRoom.value = null;
      return;
    }
    try {
      const room = await api.room(brief.id);
      if (mine === roomLoad) currentRoom.value = room;
    } catch {
      if (mine === roomLoad) currentRoom.value = null;
    }
  }
  watch(() => currentRoomBrief.value?.id ?? "", (roomId) => {
    setRoomContext(roomId || null);
    void loadCurrentRoom();
  }, { immediate: true });

  // Starting a group conversation from one of the person's own conversations
  // with this Agent: the dialog offers to bring its latest words and some of
  // its files along (room_from.go decides what may come).
  const roomFrom = ref<{ sessionId: string; title: string } | null>(null);
  function startRoomFrom(s: SessionInfo) {
    roomFrom.value = { sessionId: s.id, title: s.title || "" };
    creatingRoom.value = true;
  }
  watch(creatingRoom, (open) => { if (!open) roomFrom.value = null; });

  // ── Group conversations: the room log in the conversation ──────────────────
  // Chat lines and the room's history sit among the exchanges by time; the
  // sidebar counts what each member has not read. Unread state rides the
  // activity poll below (null until its first answer: the list rows' own
  // counts stand in until then).
  const roomActivity = ref<Record<string, { unread: number; mentioned?: boolean; requests?: number }> | null>(null);

  /** Accounts waiting to join a room the person owns. */
  function roomRequests(s: SessionInfo): number {
    return s.room ? roomActivity.value?.[s.id]?.requests ?? 0 : 0;
  }
  // The bar lists the requests themselves; the poll only counts them. When the
  // count for the open room moves, read the room again.
  watch(() => (current.value ? roomActivity.value?.[current.value]?.requests ?? 0 : 0), (waiting) => {
    const room = currentRoomLoaded.value;
    if (room && room.my_role === "owner" && waiting !== (room.requests?.length ?? 0)) void loadCurrentRoom();
  });
  const roomLogShown = computed(() => !!currentRoomBrief.value && stream.displaySessionId.value === current.value);
  // The room's other Agents, each followed through its own conversation, so
  // their work shows on this page in full and live, as the member who asked
  // sees it (agent/roomPeers.ts).
  const roomPeers = useRoomPeers(() => ({ visible: roomLogShown.value && !isDelegatedEmbed, agents: currentRoom.value?.agents ?? [], pageAgentId: studioAgentId }));
  // Their exchanges sit among the room's lines by when they began; an Agent's
  // answer marks stand in for its work only until its conversation is here.
  const roomTimelineEntries = computed<Array<RoomLogEntry | RoomPeerItem>>(() => {
    const loaded = new Set(roomPeers.value.filter((p) => !!p.stream.snapshot.value).map((p) => p.agentId));
    const log = stream.roomLog.value.filter((e) => !(e.kind === "answer" && !!e.agent && loaded.has(e.agent.id)));
    return [...log, ...roomPeerItems(roomPeers.value)].sort((a, b) => a.ts - b.ts);
  });

  const roomHasLines = computed(() => roomLogShown.value && (stream.roomLog.value.some((e) => e.kind !== "answer") || roomTimelineEntries.value.some((e) => e.kind === "peer")));
  const roomHasOlder = computed(() => roomLogShown.value && (stream.roomLog.value[0]?.seq ?? 1) > 1);
  // Taking a message back is offered on the message itself, for ten minutes:
  // one's own room line, and one's own request to an Agent while it is that
  // Agent's newest (taking it back takes its work and answer back too). The
  // clock only needs to be as fine as the offer's disappearance, and only runs
  // inside a room.
  const roomNow = ref(Date.now());

  function canRecallPeerRequest(item: RoomPeerItem): boolean {
    const all = item.peer.exchanges.value;
    let newest: string | null = null;
    for (let i = all.length - 1; i >= 0 && newest === null; i--) newest = all[i]!.user?.id ?? null;
    return canRecallRoomRequest(item.exchange.user, roomMe.value, roomNow.value, !!item.exchange.user && item.exchange.user.id === newest);
  }
  async function recallRoomRequestIn(sid: string | null, messageId: string | undefined) {
    if (!sid || !messageId) return;
    try {
      // The line itself turns into "你撤回了一条消息": no banner to say it again.
      await api.recallRoomRequest(sid, messageId);
    } catch (e) {
      showFlash(t("rooms.recallFailed", { error: e instanceof Error ? e.message : String(e) }), "error");
    }
  }
  let roomClock: ReturnType<typeof setInterval> | undefined;
  watch(() => !!currentRoomBrief.value, (inRoom) => {
    clearInterval(roomClock);
    roomClock = inRoom ? setInterval(() => { roomNow.value = Date.now(); }, 10_000) : undefined;
  }, { immediate: true });
  function roomBadge(s: SessionInfo): { unread: number; mentioned: boolean } | null {
    if (!s.room) return null;
    // The open room the reader is following is being read right now.
    if (s.id === current.value && stickToBottom.value && !document.hidden) return null;
    const state = roomActivity.value ? roomActivity.value[s.id] : { unread: s.room.unread ?? 0, mentioned: s.room.mentioned };
    return state && state.unread > 0 ? { unread: state.unread, mentioned: !!state.mentioned } : null;
  }

  async function toggleLentView(id: string) {
    const sid = current.value;
    if (!sid) return;
    if (lentOpen.value[id]) {
      lentOpen.value = { ...lentOpen.value, [id]: false };
      return;
    }
    try {
      const out = await api.lentResult(sid, id);
      lentText.value = { ...lentText.value, [id]: (out.is_error ? t("rooms.lentToolError") + "\n" : "") + out.text };
      lentOpen.value = { ...lentOpen.value, [id]: true };
    } catch (e) {
      showFlash(t("rooms.lentLoadFailed", { error: e instanceof Error ? e.message : String(e) }), "error");
    }
  }

  async function decideLent(id: string, share: boolean) {
    const sid = current.value;
    if (!sid || lentDeciding.value) return;
    lentDeciding.value = id;
    try {
      await api.decideLent(sid, id, share);
      const { [id]: _drop, ...rest } = lentText.value;
      lentText.value = rest;
    } catch (e) {
      showFlash(t("rooms.lentDecideFailed", { error: e instanceof Error ? e.message : String(e) }), "error");
    } finally {
      lentDeciding.value = "";
    }
  }

  async function recallRoomLine(id: string) {
    const sid = current.value;
    if (!sid) return;
    try {
      const out = await api.recallRoomMessage(sid, id);
      if (current.value === sid) stream.acceptRoomEntries([out.entry]);
      // The line turns into "你撤回了一条消息" by itself. A banner adds what
      // the line cannot: a copy the Agent was already shown stays in its
      // context, and what became of the files.
      if (out.seen_by_agent || out.files_removed || out.files_kept) showFlash(roomRecallNotice(out, t));
    } catch (e) {
      showFlash(t("rooms.recallFailed", { error: e instanceof Error ? e.message : String(e) }), "error");
    }
  }

  const roomLoadingOlder = ref(false);
  async function loadEarlierRoomLines() {
    const sid = current.value;
    const oldest = stream.roomLog.value[0]?.seq;
    if (!sid || !oldest || roomLoadingOlder.value) return;
    roomLoadingOlder.value = true;
    try {
      const entries = await api.roomLog(sid, oldest, 100);
      if (current.value === sid) stream.acceptRoomEntries(entries);
    } catch (e) {
      showFlash(t("rooms.actionFailed", { error: e instanceof Error ? e.message : String(e) }), "error");
    } finally {
      roomLoadingOlder.value = false;
    }
  }

  // Reading: a room counts as read up to its newest line once the reader is at
  // the bottom of the open conversation in a visible tab. Reports are batched
  // and only move forward.
  let roomReadTimer: ReturnType<typeof setTimeout> | undefined;
  const roomReadSent = new Map<string, number>();
  function scheduleRoomRead() {
    clearTimeout(roomReadTimer);
    const brief = currentRoomBrief.value;
    const newest = stream.roomLog.value[stream.roomLog.value.length - 1]?.seq ?? 0;
    if (!brief || !newest || !roomLogShown.value || !stickToBottom.value || document.hidden) return;
    if ((roomReadSent.get(brief.id) ?? 0) >= newest) return;
    roomReadTimer = setTimeout(async () => {
      try {
        const seq = await api.markRoomRead(brief.id, newest);
        roomReadSent.set(brief.id, Math.max(seq, roomReadSent.get(brief.id) ?? 0));
        const sid = sessions.value.find((s) => s.room?.id === brief.id)?.id;
        if (sid && roomActivity.value?.[sid] && seq >= newest) {
          const next = { ...roomActivity.value };
          delete next[sid];
          roomActivity.value = next;
        }
        const row = sessions.value.find((s) => s.id === sid);
        if (row?.room && seq >= newest) row.room = { ...row.room, unread: 0, mentioned: false };
      } catch {
        // The next look at the room tries again.
      }
    }, 800);
  }
  watch([() => stream.roomLog.value, stickToBottom, roomLogShown], scheduleRoomRead);
  const onRoomVisible = () => scheduleRoomRead();
  document.addEventListener("visibilitychange", onRoomVisible);
  onBeforeUnmount(() => {
    clearInterval(roomClock);
    clearTimeout(roomReadTimer);
    document.removeEventListener("visibilitychange", onRoomVisible);
  });

  // ── Group conversations: where a draft goes ────────────────────────────────
  // A room that keeps chat among members ("mention") hands the Agent only a
  // draft that names it, or one carrying what only a request can (files,
  // Skills, references); any other draft is a chat line in the room log. A room
  // that hands the Agent everything ("every") behaves like phase one.
  // This page's Agent: in a room with several, the one whose conversation this
  // is, not the one the room was created with.
  const roomAgentName = computed(() => currentRoom.value?.agents?.find((a) => a.agent_id === studioAgentId)?.name || currentRoom.value?.agent_name || ROOM_AGENT_ALIAS);
  // The page's Agent as the header names it: in a room, its name there (a
  // member's own Agent is "<name>的Agent"); elsewhere the Agent's own.
  const pageAgentTitle = computed(() => (currentRoom.value ? currentRoom.value.agents?.find((a) => a.agent_id === studioAgentId)?.name : "") || agentDisplayName(studioAgent.value, t) || "");
  const roomMemberNames = computed(() => currentRoom.value?.members.map((m) => m.username) ?? []);
  const roomParticipation = computed(() => currentRoom.value?.participation ?? currentRoomBrief.value?.participation);
  const roomDraft = computed(() => currentRoomBrief.value ? roomMentions(input.value, roomAgentName.value, roomMemberNames.value, roomMe.value) : null);

  const roomDraftEmpty = computed(() => !input.value.trim() && !attachments.value.length && composerParts.value.every((part) => part.type === "text"));

  const roomKeepsChat = computed(() => !!currentRoomBrief.value && roomKeepsChatIn(roomParticipation.value));
  const roomPlaceholder = computed(() => !roomKeepsChat.value ? ""
    : roomAgents.value.some((a) => a.member) ? t("roomMembers.composerPlaceholder") : t("rooms.composerPlaceholder", { agent: roomAgentName.value }));
  // A room with several Agents: a draft that names another of them goes to
  // that Agent's conversation; one that names two is sent nowhere until split
  // (room_agents.go).
  const roomAgents = computed(() => currentRoom.value?.agents ?? []);
  // A room's Agent and member names: its @mentions are drawn as pills in the
  // composer (both layouts) and in the requests already sent (MentionText).
  const roomMentionNames = computed(() => currentRoom.value
    ? { agents: [...new Set([roomAgentName.value, ...roomAgents.value.map((a) => a.name)].filter(Boolean))], members: roomMemberNames.value, owners: roomAgentOwnersByName.value }
    : null);
  // A member's own Agent ("<name>的Agent"), by its name and by its id: whose it
  // is, so its name can show the member's face (MemberAgentLabel).
  const roomAgentOwnersByName = computed<Record<string, string>>(() => Object.fromEntries(roomAgents.value.filter((a) => a.member).map((a) => [a.name, a.member!])));
  const roomAgentOwners = computed<Record<string, string>>(() => Object.fromEntries(roomAgents.value.filter((a) => a.member).map((a) => [a.agent_id, a.member!])));
  const pageAgentMember = computed(() => (currentRoom.value ? roomAgents.value.find((a) => a.agent_id === studioAgentId)?.member : undefined));
  // The plain textarea cannot style a run of its text, so a layer over it,
  // laid out with the same metrics and passing every pointer event through,
  // draws the pills: a tint under each mention and, for an Agent, the spark
  // over its "@". The textarea keeps drawing every character itself (input
  // methods, selection and caret untouched); the layer is decoration only.
  const composerLiveText = ref("");
  const composerScrollTop = ref(0);
  const mentionLayerStyle = ref<Record<string, string>>({});

  const composerMentionSegments = computed(() => {
    const names = roomMentionNames.value;
    if (!names || composerLayout.value !== "top") return null;
    const text = composerLiveText.value;
    const spans = roomMentionSpans(text, names.agents, names.members);
    if (!spans.length) return null;
    const out: Array<{ text: string; kind?: "agent" | "member"; member?: string }> = [];
    const owners = roomAgentOwnersByName.value;
    let at = 0;
    for (const span of spans) {
      if (span.start > at) out.push({ text: text.slice(at, span.start) });
      const mention = text.slice(span.start, span.end);
      // A member's own Agent ("@<name>的Agent"): the layer draws the member's
      // face over their name, the way MemberAgentLabel names it everywhere else.
      const member = span.kind === "agent" ? owners[mention.slice(1)] : undefined;
      out.push({ text: mention, kind: span.kind, ...(member && mention.startsWith(`@${member}`) ? { member } : {}) });
      at = span.end;
    }
    if (at < text.length) out.push({ text: text.slice(at) });
    return out;
  });
  function measureMentionLayer() {
    const el = inputBox.value;
    if (!el) return;
    const cs = getComputedStyle(el);
    mentionLayerStyle.value = {
      width: `${el.clientWidth}px`, fontFamily: cs.fontFamily, fontSize: cs.fontSize, fontWeight: cs.fontWeight, fontStyle: cs.fontStyle,
      lineHeight: cs.lineHeight, letterSpacing: cs.letterSpacing, wordSpacing: cs.wordSpacing, tabSize: cs.tabSize,
      paddingTop: cs.paddingTop, paddingRight: cs.paddingRight, paddingBottom: cs.paddingBottom, paddingLeft: cs.paddingLeft,
    };
    composerScrollTop.value = el.scrollTop;
  }

  watch(composerMentionSegments, (segments) => { if (segments) void nextTick(measureMentionLayer); });
  watch(inputBox, (el, _old, onCleanup) => {
    if (!el || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measureMentionLayer);
    observer.observe(el);
    onCleanup(() => observer.disconnect());
  });
  const roomDraftAgents = computed(() => currentRoomBrief.value && roomAgents.value.length > 1 ? roomNamedAgents(input.value, roomAgents.value, studioAgentId) : []);
  const roomTooManyAgents = computed(() => roomDraftAgents.value.length > 1);
  const roomForwardTo = computed(() => {
    const ids = roomDraftAgents.value;
    if (ids.length !== 1 || ids[0] === studioAgentId) return null;
    return roomAgents.value.find((a) => a.agent_id === ids[0]) ?? null;
  });
  // Where the last forwarded draft went, for a way to follow it there.
  const roomForwarded = ref<RoomAgent | null>(null);
  // Lending the viewer's own MCP credentials to one request (room_lend.go):
  // offered when this page's Agent uses a server they have a token for and the
  // draft is a request for it.
  const roomLendable = computed(() => roomAgents.value.find((a) => a.agent_id === studioAgentId)?.lendable ?? []);
  const roomLendOn = ref(false);

  // Results held for their lender: what the viewer opened of their own.
  const lentOpen = ref<Record<string, boolean>>({});
  const lentText = ref<Record<string, string>>({});
  const lentDeciding = ref("");

  const roomMentionItems = computed<ComposerSuggestion[] | null>(() => {
    if (!currentRoom.value || tokenPickerQuery.value !== null) return null;
    const query = composerLayout.value === "inline" ? inlineMentionQuery.value : textareaMentionQuery.value;
    if (!query) return null;
    // Once members bring their own Agents, an Agent picked when an older room
    // was made (no member's) is not offered: it still holds the room's history,
    // and someone who types its name still reaches it.
    const memberAgents = roomAgents.value.some((a) => a.member);
    // Nor is an Agent whose member keeps it from the viewer (room settings,
    // "who can @ my Agent").
    const others = roomAgents.value.filter((a) => a.agent_id !== studioAgentId && !a.no_mention && (a.member || !memberAgents)).map((a) => a.name);
    // The same holds on such an Agent's own page of the room.
    const pageRoomAgent = roomAgents.value.find((a) => a.agent_id === studioAgentId);
    const pageAgent = (memberAgents && !pageRoomAgent?.member) || pageRoomAgent?.no_mention ? "" : roomAgentName.value;
    const owners = roomAgentOwnersByName.value;
    const rank = (item: ComposerSuggestion) => item.mentionKind === "member" ? 2 : item.mentionMine ? 0 : 1;
    // What a row says after its name (ui-details 23): of the viewer's own
    // Agent, what it can see; of someone else's, whose it is; of a person,
    // their place in the room and whether they are here now. An Agent from an
    // older room, which nobody brought, is still "handed the request".
    const roles = new Map(currentRoom.value.members.map((m) => [m.username, m.role]));
    const agentHint = (name: string) => {
      const owner = owners[name];
      if (!owner) return t("rooms.mentionAgent");
      return owner === roomMe.value ? t("rooms.mentionMineHint") : t("rooms.mentionOthersHint", { name: owner });
    };
    const memberHint = (name: string, online: boolean) => {
      const role = roles.get(name);
      return [role ? t(`rooms.${role}`) : "", online ? t("rooms.online") : ""].filter(Boolean).join(" · ");
    };
    return roomMentionCandidates(query.text.slice(1), pageAgent, roomMemberNames.value, roomMe.value, stream.present.value, others).map((c): ComposerSuggestion => ({
      id: `mention-${c.kind}-${encodeURIComponent(c.name)}`,
      kind: "mention",
      mentionKind: c.kind,
      ...(c.kind === "agent" && owners[c.name] ? { mentionMember: owners[c.name] } : {}),
      ...(c.kind === "agent" && !!roomMe.value && owners[c.name] === roomMe.value ? { mentionMine: true } : {}),
      label: c.name,
      value: `@${c.name} `,
      description: c.kind === "agent" ? agentHint(c.name) : memberHint(c.name, c.online),
    // The menu lists the viewer's own Agent, other people's Agents, then
    // members; arrow keys walk the same order.
    })).sort((a, b) => rank(a) - rank(b));
  });

  return {
    roomMe, askFromOther, roomsAvailable, creatingRoom, currentRoom, currentRoomBrief, roomRole, roomViewer,
    roomDecides, roomWaiting, loadCurrentRoom, roomFrom, startRoomFrom, roomActivity, roomRequests, roomLogShown,
    roomTimelineEntries, roomHasLines, roomHasOlder, roomNow, canRecallPeerRequest, recallRoomRequestIn,
    roomBadge, toggleLentView, decideLent, recallRoomLine, roomLoadingOlder, loadEarlierRoomLines, roomAgentName,
    pageAgentTitle, roomMemberNames, roomParticipation, roomDraft, roomDraftEmpty, roomKeepsChat,
    roomPlaceholder, roomAgents, roomMentionNames, roomAgentOwners, pageAgentMember, composerLiveText,
    composerScrollTop, mentionLayerStyle, composerMentionSegments, measureMentionLayer, roomTooManyAgents,
    roomForwardTo, roomForwarded, roomLendable, roomLendOn, lentOpen, lentText, lentDeciding, roomMentionItems,
  };
}

export type RoomApi = ReturnType<typeof useRoom>;
