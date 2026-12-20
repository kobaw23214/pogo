import { computed, nextTick, watch } from "vue";
import { canRecallRoomRequest, placeRoomLines, removesViewer, ROOM_MESSAGE_MAX_FILES, roomDestination, roomMentions } from "@/agent/rooms";
import { api } from "@/api/client";
import type { RoomAgent } from "@/api/types";
import { navigateStudio } from "@/api/platform";
import { studioPath } from "@/agent/studioContext";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";
import type { AttachmentsApi } from "./useAttachments";
import type { ComposerTokensApi } from "./useComposerTokens";
import type { ComposerReferencesApi } from "./useComposerReferences";
import type { SessionsApi } from "./useSessions";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "stream" | "t" | "showFlash" | "superAgent" | "studioAgentId" | "exchanges" | "sending" | "current" |
    "input" | "composerParts" | "stickToBottom" | "persistComposerDrafts" | "managedChat" | "embedded" |
    "attachments" | "elementPicks" | "composerComposing" | "dismissedSuggestionInput" |
    "composerLayout" | "inlineComposer" | "textareaMentionQuery" | "inputBox"> &
  Pick<RoomApi,
    "roomMe" | "loadCurrentRoom" | "currentRoom" | "roomLogShown" | "roomTimelineEntries" |
    "currentRoomBrief" | "roomNow" | "roomAgentName" | "roomMemberNames" | "roomForwarded" |
    "roomLendOn" | "roomParticipation" | "roomDraft" | "composerLiveText" | "measureMentionLayer" |
    "roomLendable" | "roomViewer" | "roomForwardTo" | "roomTooManyAgents" | "roomDraftEmpty" |
    "roomKeepsChat"> &
  Pick<AttachmentsApi,
    "sendableAttachments"> &
  Pick<ComposerTokensApi,
    "skillInvocation" | "mcpInvocation" | "composerBody" | "updateTextareaSelection" |
    "updateInlineSelection"> &
  Pick<ComposerReferencesApi,
    "updateComposerParts" | "focusComposer"> &
  Pick<SessionsApi,
    "loadSessions" | "createSession" | "open">;

// Sending in a room: chat lines, requests to a member's Agent, lending, mention completion.
export function useRoomChat(page: Needs) {
  const {
    stream, t, showFlash, superAgent, studioAgentId, exchanges, sending, current, input, composerParts,
    stickToBottom, persistComposerDrafts, managedChat, embedded, attachments, elementPicks, composerComposing,
    dismissedSuggestionInput, composerLayout, inlineComposer, textareaMentionQuery, inputBox, roomMe,
    loadCurrentRoom, currentRoom, roomLogShown, roomTimelineEntries, currentRoomBrief, roomNow, roomAgentName,
    roomMemberNames, roomForwarded, roomLendOn, roomParticipation, roomDraft, composerLiveText,
    measureMentionLayer, roomLendable, roomViewer, roomForwardTo, roomTooManyAgents, roomDraftEmpty,
    roomKeepsChat, sendableAttachments, skillInvocation, mcpInvocation, composerBody, updateTextareaSelection,
    updateInlineSelection, updateComposerParts, focusComposer, loadSessions, createSession, open
  } = page;

  watch(() => stream.roomEvent.value, (change) => {
    if (!change) return;
    // The room log draws what happened as a line in the conversation; the bar
    // only needs the room's new shape.
    if (removesViewer(change.event, roomMe.value)) { void leaveCurrentRoom(); return; }
    void loadCurrentRoom();
    // The session list carries the room's name, its head count and the
    // person's role in it; a room event is what makes that copy stale.
    void loadSessions();
  });
  // A room nobody has spoken in yet: the one thing to do there is say the
  // first line, so the box takes the keyboard when the page arrives with focus
  // nowhere, as a new conversation's does. A room with history is left alone:
  // its reader may have come to read, and on a phone the keyboard would cover
  // half of it.
  const roomsGreeted = new Set<string>();
  watch(() => currentRoom.value, (room) => {
    if (!room || roomsGreeted.has(room.id)) return;
    roomsGreeted.add(room.id);
    if ((room.talks ?? 0) > 0 || roomViewer.value) return;
    void nextTick(() => {
      const active = typeof document === "undefined" ? null : document.activeElement;
      if (!active || active === document.body) focusComposer();
    });
  });
  async function leaveCurrentRoom(notice = t("rooms.removedNotice")) {
    // The server is about to end (or has ended) this stream; stop the page
    // reconnecting into a 404 before anything else.
    stream.disconnect();
    showFlash(notice);
    currentRoom.value = null;
    // A member's own Agent has no conversation outside its rooms: back to the
    // group chat module.
    if (superAgent.value) {
      void navigateStudio("/manage/rooms");
      return;
    }
    await loadSessions();
    await createSession();
  }
  async function openCreatedRoom(out: { session_id: string; agent_id?: string }) {
    // A new room is made around its creator's own Agent: its page, unless that
    // is this one.
    if (out.agent_id && out.agent_id !== studioAgentId) {
      void navigateStudio(studioPath(out.agent_id, out.session_id));
      return;
    }
    await loadSessions();
    open(out.session_id);
  }

  const roomLines = computed(() => roomLogShown.value && roomTimelineEntries.value.length
    ? placeRoomLines(exchanges.value.map((ex) => ex.startedAt), roomTimelineEntries.value, studioAgentId) : null);
  const newestPageRequest = computed(() => {
    for (let i = exchanges.value.length - 1; i >= 0; i--) {
      const user = exchanges.value[i]!.user;
      if (user) return user.id;
    }
    return null;
  });
  function canRecallPageRequest(ex: { user?: { id: string; ts?: number; author?: { name: string } | null } }): boolean {
    return !!currentRoomBrief.value && !!ex.user && canRecallRoomRequest(ex.user, roomMe.value, roomNow.value, ex.user.id === newestPageRequest.value);
  }

  async function sendRoomChat(sid: string, draft: string, text: string) {
    const files = roomDraftFiles.value;
    if (files.length > ROOM_MESSAGE_MAX_FILES) {
      showFlash(t("rooms.tooManyFiles", { n: ROOM_MESSAGE_MAX_FILES }), "error");
      return;
    }
    const { members } = roomMentions(text, roomAgentName.value, roomMemberNames.value, roomMe.value);
    const sentKeys = new Set(files.map((a) => String(a.key)));
    sending.value = true;
    try {
      // As with a request, the bytes leave for the room's workspace only now.
      // A chip that already has a path was uploaded by an attempt that failed
      // afterwards, and is not uploaded twice.
      const paths: string[] = [];
      for (const a of files) {
        if (!a.path) {
          a.status = "uploading";
          try {
            a.path = (await api.uploadAttachment(sid, a.file as Blob, a.name)).path;
          } finally {
            a.status = "ready";
          }
        }
        paths.push(a.path);
      }
      const entry = await api.postRoomMessage(sid, text, members, paths);
      if (current.value === sid) {
        stream.acceptRoomEntries([entry]);
        // Whatever was typed or attached while the line was on its way stays.
        const unchanged = input.value === draft;
        updateComposerParts(composerParts.value.filter((part) => part.type === "file" ? !sentKeys.has(part.key) : part.type === "text" ? !unchanged : true));
        stickToBottom.value = true;
      }
      persistComposerDrafts();
    } catch (e) {
      showFlash(t("rooms.sendFailed", { error: e instanceof Error ? e.message : String(e) }), "error");
    } finally {
      sending.value = false;
    }
  }

  // A request for another of the room's Agents: its words and files go to that
  // Agent's conversation (the workspace is the room's, so a file uploaded here
  // is the same file there), and this page says where it went.
  async function sendToRoomAgent(sid: string, target: RoomAgent, draft: string, text: string) {
    const files = roomDraftFiles.value;
    const sentKeys = new Set(files.map((a) => String(a.key)));
    sending.value = true;
    try {
      const paths: string[] = [];
      for (const a of files) {
        if (!a.path) {
          a.status = "uploading";
          try {
            a.path = (await api.uploadAttachment(sid, a.file as Blob, a.name)).path;
          } finally {
            a.status = "ready";
          }
        }
        paths.push(a.path);
      }
      await api.send(target.session_id, text, paths);
      roomForwarded.value = target;
      if (current.value === sid) {
        const unchanged = input.value === draft;
        updateComposerParts(composerParts.value.filter((part) => part.type === "file" ? !sentKeys.has(part.key) : part.type === "text" ? !unchanged : true));
      }
      persistComposerDrafts();
    } catch (e) {
      showFlash(t("rooms.sendFailed", { error: e instanceof Error ? e.message : String(e) }), "error");
    } finally {
      sending.value = false;
    }
  }

  // A request that lends the sender's own credentials: words and files, sent
  // through the request endpoint with the offer, which starts the run at once
  // (a busy Agent says so rather than queueing it, since an offer is for the
  // run it starts).
  async function sendLending(sid: string, draft: string, text: string) {
    const files = roomDraftFiles.value;
    const sentKeys = new Set(files.map((a) => String(a.key)));
    sending.value = true;
    try {
      const paths: string[] = [];
      for (const a of files) {
        if (!a.path) {
          a.status = "uploading";
          try {
            a.path = (await api.uploadAttachment(sid, a.file as Blob, a.name)).path;
          } finally {
            a.status = "ready";
          }
        }
        paths.push(a.path);
      }
      await api.sendLending(sid, text, paths);
      roomLendOn.value = false;
      if (current.value === sid) {
        const unchanged = input.value === draft;
        updateComposerParts(composerParts.value.filter((part) => part.type === "file" ? !sentKeys.has(part.key) : part.type === "text" ? !unchanged : true));
        stickToBottom.value = true;
      }
      persistComposerDrafts();
    } catch (e) {
      showFlash(t("rooms.sendFailed", { error: e instanceof Error ? e.message : String(e) }), "error");
    } finally {
      sending.value = false;
    }
  }

  function openRoomAgent(a: RoomAgent | null) {
    if (!a) return;
    roomForwarded.value = null;
    if (a.agent_id === studioAgentId) {
      if (a.session_id !== current.value) open(a.session_id);
      return;
    }
    // A member's own Agent has its page on the plain chat surface.
    void navigateStudio(studioPath(a.agent_id, a.session_id, a.member ? {} : { managedChat, embedded }));
  }

  // Chat carries words, images and plain files. A folder, a picked page
  // element, a Skill, an MCP method, a shortcut or an Office reference makes the
  // draft a request. A chip that failed to prepare rides nowhere and decides
  // nothing.
  const roomDraftFiles = computed(() => sendableAttachments.value.filter((a) => !a.members));
  const roomDraftChatOnly = computed(() => composerParts.value.every((part) => part.type === "text" || part.type === "file")
    && attachments.value.every((a) => a.status === "error" || (!a.members && !!(a.file || a.path)))
    && !elementPicks.value.length && !skillInvocation.value && !mcpInvocation.value);
  const roomDraftDestination = computed(() => currentRoomBrief.value ? roomDestination(roomParticipation.value, !!roomDraft.value?.agent, roomDraftChatOnly.value) : "agent");
  watch(composerBody, (value) => { if (!composerComposing.value) composerLiveText.value = value; }, { immediate: true });
  function onComposerInput(event: Event) {
    // "已交给 bob的Agent" says where the last request went, until the next
    // thing is written: it lingered under every later message.
    roomForwarded.value = null;
    // The raw value, IME composition included: v-model waits for it to end.
    composerLiveText.value = (event.target as HTMLTextAreaElement).value;
    measureMentionLayer();
    updateTextareaSelection();
  }
  const roomLendOffered = computed(() => !!currentRoomBrief.value && roomLendable.value.length > 0 && !roomViewer.value
    && !roomForwardTo.value && !roomTooManyAgents.value && !roomDraftEmpty.value && roomDraftDestination.value === "agent");
  const roomHint = computed(() => {
    if (roomDraftEmpty.value || !currentRoomBrief.value) return null;
    if (roomTooManyAgents.value) return { agent: true, text: t("rooms.oneAgentPerMessage") };
    // An Agent whose member keeps it from the viewer: the server refuses the
    // message, so say so before it is sent.
    if (roomForwardTo.value?.no_mention) return { agent: true, text: t("rooms.agentClosedHint", { agent: roomForwardTo.value.name, member: roomForwardTo.value.member ?? "" }) };
    if (roomForwardTo.value) return { agent: true, text: t("rooms.toOtherAgent", { agent: roomForwardTo.value.name }) };
    if (!roomKeepsChat.value) return null;
    // A message that stays in the room needs no hint (the placeholder says it).
    if (roomDraftDestination.value === "room") return null;
    return { agent: true, text: roomDraft.value?.agent ? t("rooms.toAgent") : t("rooms.toAgentFiles") };
  });
  function completeRoomMention(value: string) {
    dismissedSuggestionInput.value = null;
    if (composerLayout.value === "inline") {
      inlineComposer.value?.completeMention(value);
      void nextTick(updateInlineSelection);
      return;
    }
    const query = textareaMentionQuery.value;
    if (!query) return;
    composerBody.value = composerBody.value.slice(0, query.from) + value + composerBody.value.slice(query.to);
    const caret = query.from + value.length;
    void nextTick(() => { focusComposer(); inputBox.value?.setSelectionRange(caret, caret); updateTextareaSelection(); });
  }

  return {
    leaveCurrentRoom, openCreatedRoom, roomLines, canRecallPageRequest, sendRoomChat, sendToRoomAgent,
    sendLending, openRoomAgent, roomDraftDestination, onComposerInput, roomLendOffered, roomHint,
    completeRoomMention,
  };
}

export type RoomChatApi = ReturnType<typeof useRoomChat>;
