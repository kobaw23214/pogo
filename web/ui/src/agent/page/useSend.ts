import { reactive } from "vue";
import { attachmentBinding, uploadedFiles } from "@/agent/attachmentRefs";
import { composerTypedText, normalizeComposerParts } from "@/agent/composerParts";
import { composerInputParts, inputPartsBlocks, snapshotComposerElementIcons } from "@/agent/orderedInput";
import { methodReference } from "@/agent/mcpInvocation";
import { normalizeComposerTokenInput } from "@/agent/composerTokens";
import { reportArgument, reportHere, reportRequestMessage } from "@/agent/workReport";
import type { UploadCardFile, UploadCardState } from "@/agent/uploadCard";
import { api } from "@/api/client";
import { isDelegatedEmbed } from "@/api/delegated";
import type { Block, DiveGrounding, InputLayout, Message } from "@/api/types";
import type { Attachment } from "@/agent/page/usePageState";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";
import type { AttachmentsApi } from "./useAttachments";
import type { StudioEntryApi } from "./useStudioEntry";
import type { DockApi } from "./useDock";
import type { ComposerTokensApi } from "./useComposerTokens";
import type { ComposerReferencesApi } from "./useComposerReferences";
import type { SessionsApi } from "./useSessions";
import type { RoomChatApi } from "./useRoomChat";
import type { AssistantModeApi } from "./useAssistantMode";
import type { ComposerKeysApi } from "./useComposerKeys";
import type { CommandsApi } from "./useCommands";
import { computerControlKey } from "../computerFailure";
import type { ComputerChoice, ComputerControls, DiveScope } from "./useComputer";
import type { ModelConnectionApi } from "./useModelConnection";

/** What this area reads from the ones before it. */
type Needs = { computer?: ComputerControls } & Pick<PageStateApi,
    "sending" | "stream" | "showFlash" | "t" | "current" | "canUse" | "busy" | "input" | "skills" |
    "composerParts" | "composerLayout" | "elementPicks" | "pendingWorkspace" | "composerDrafts" |
    "NEW_SESSION_DRAFT_KEY" | "saveComposerDraft" | "persistComposerDrafts" | "inboxDrafts" | "stickToBottom" |
    "syncingComposer" | "attachments" | "superAgent"> &
  Pick<RoomApi,
    "roomViewer" | "roomTooManyAgents" | "roomForwardTo" | "roomLendOn" | "currentRoomBrief" | "roomMe"> &
  Pick<AttachmentsApi,
    "sendableAttachments" | "uploadStates"> &
  Pick<StudioEntryApi,
    "studioEntryLoading" | "gated"> &
  Pick<DockApi,
    "citationFavicons"> &
  Pick<ComposerTokensApi,
    "composerToken" | "skillInvocation" | "mcpInvocation" | "composerSkills" | "composerMcps" |
    "composerShortcuts" | "composerOffices" | "composerInvocationError" | "composerInvocationWaiting" |
    "composerWaitingMessage"> &
  Pick<ComposerReferencesApi,
    "updateComposerParts"> &
  Pick<SessionsApi,
    "createSessionForFirstMessage" | "loadSessions"> &
  Pick<RoomChatApi,
    "sendToRoomAgent" | "roomDraftDestination" | "sendRoomChat" | "roomLendOffered" | "sendLending"> &
  Pick<AssistantModeApi,
    "canvasBorrow"> &
  Pick<ComposerKeysApi,
    "lastSendAt" | "composerHoldsFocus" | "returnFocusToComposer"> &
  Pick<CommandsApi,
    "runCommand"> &
  Pick<ModelConnectionApi,
    "modelUnconnected">;

// Sending a message.
export function useSend(page: Needs) {
  const {
    sending, stream, showFlash, t, current, canUse, busy, input, skills, composerParts, composerLayout,
    elementPicks, pendingWorkspace, composerDrafts, NEW_SESSION_DRAFT_KEY, saveComposerDraft, persistComposerDrafts, inboxDrafts,
    stickToBottom, syncingComposer, attachments, roomViewer, roomTooManyAgents, roomForwardTo, roomLendOn,
    sendableAttachments, uploadStates, studioEntryLoading, gated, citationFavicons, composerToken,
    skillInvocation, mcpInvocation, composerSkills, composerMcps, composerShortcuts, composerOffices,
    composerInvocationError, composerInvocationWaiting, composerWaitingMessage, updateComposerParts,
    createSessionForFirstMessage, loadSessions, sendToRoomAgent, roomDraftDestination, sendRoomChat,
    roomLendOffered, sendLending, canvasBorrow, lastSendAt, composerHoldsFocus, returnFocusToComposer,
    runCommand, modelUnconnected, superAgent, currentRoomBrief, roomMe
  } = page;

  // The bubble a send draws before the server has the message (the stream
  // marks it as this page's). In a group conversation the server stamps the
  // message with its sender, and so does the bubble: the line naming them is
  // there from the first frame, not added when the server's copy comes.
  function placeholder(id: string, content: Block[], layout: InputLayout, ts: number, inboxEntry?: string): Message {
    return {
      id, role: "user", content, input_layout: layout, ts,
      ...(inboxEntry ? { inbox_id: inboxEntry } : {}),
      ...(currentRoomBrief.value && roomMe.value ? { author: { id: "", name: roomMe.value } } : {}),
    };
  }

  // A spoken turn must never consume the typed draft, attachments or slash
  // commands. Redeem the selected PC exactly as a one-message send would.
  async function sendDive(text: string, target: ComputerChoice, signal: AbortSignal, onRun?: (run: string) => void,
    onRefused?: (key: string) => void, scope: DiveScope = false, grounding?: DiveGrounding): Promise<boolean> {
    const computer = page.computer;
    if (!computer || !computer.enabled.value || computer.choice.value !== target || !target.full_desktop ||
        !target.control || !target.continuous || !text.trim() || text.trimStart().startsWith("/") ||
        isDelegatedEmbed || currentRoomBrief.value || gated.value || roomViewer.value || signal.aborted ||
        busy.value || sending.value || computer.state.value || studioEntryLoading.value ||
        stream.switching.value || modelUnconnected.value) return false;
    const sid = await createSessionForFirstMessage();
    if (signal.aborted || !sid || current.value !== sid || busy.value || sending.value ||
        computer.state.value || computer.choice.value !== target) return false;
    sending.value = true;
    const id = `c${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
    const parts = [{ type: "text" as const, text }];
    let posted = false;
    try {
      let run: string | undefined;
      const sendWithTicket = async (ticket: string) => {
        if (signal.aborted) throw new Error(t("dive.cancelled"));
        stream.sendOptimistic(placeholder(id, inputPartsBlocks(parts), "top", Date.now()));
        stickToBottom.value = true;
        posted = true;
        const accepted = await api.send(sid, text, [], id, parts, "top", false, ticket);
        run = accepted?.run_id;
        if (!run) throw new Error("missing run receipt");
      };
      if (grounding) await computer.submit(sid, target, sendWithTicket, scope, grounding);
      else await computer.submit(sid, target, sendWithTicket, scope);
      if (current.value === sid && run) onRun?.(run);
      void loadSessions();
      return true;
    } catch (err) {
      if (current.value === sid) {
        stream.dropOptimistic(id);
        const cause = err instanceof Error && computerControlKey(err.message);
        const key = cause ? "runNotice.reason." + cause : posted ? "dive.receiptUnknown" : "dive.notSubmitted";
        if (onRefused) onRefused(key);
        else if (!signal.aborted) showFlash(t(key), "error");
      }
      return false;
    } finally {
      sending.value = false;
    }
  }

  async function send() {
    if (sending.value || studioEntryLoading.value || stream.switching.value) return;
    // The installation's placeholder model has nothing behind it: the line
    // above the box says so, and the draft stays where it is (board 65).
    if (modelUnconnected.value) return;
    lastSendAt.value = Date.now();
    if (roomViewer.value) { showFlash(t("rooms.viewerNote")); return; }
    // A file the browser is still preparing is not in the message yet. The
    // tool row says so and the button is off; Enter waits the same way
    // (ui-details 21).
    if (attachments.value.some((a) => a.status === "uploading")) return;
    if (canvasBorrow.value && current.value === canvasBorrow.value.session) canvasBorrow.value.used = true;
    if (isDelegatedEmbed && (!canUse("conversation") || busy.value || sending.value || gated.value)) return;
    const draft = input.value;
    let text = normalizeComposerTokenInput(draft.trim(), skills.value);
    let draftParts = normalizeComposerParts(composerParts.value);
    const draftLayout = composerLayout.value;
    const prefix = composerToken.value?.kind === "skill" || composerToken.value?.kind === "mcp" ? composerToken.value.prefix : "";
    const submittedInvocation = skillInvocation.value || mcpInvocation.value;
    const sendable = sendableAttachments.value;
    if ((!text && !elementPicks.value.length && !sendable.length && !composerSkills.value.length && !composerMcps.value.length && !composerShortcuts.value.length && !composerOffices.value.length) || (!current.value && pendingWorkspace.value === null)) return;
    if (composerInvocationError.value) {
      showFlash(composerInvocationError.value, "error");
      return;
    }
    // Steering accepts ordinary prose, while a skill invocation is expanded by
    // the next message endpoint. Preserve this draft until the current run ends.
    if (composerInvocationWaiting.value) {
      showFlash(composerWaitingMessage.value);
      return;
    }

    // Both layouts must submit exactly the chips shown. In particular the top
    // layout must never quietly fall through to a text-only inbox message.
    if (sendable.length !== attachments.value.length ||
        draftParts.some(part => part.type === "file" && !sendable.some(file => String(file.key) === part.key)) ||
        sendable.some(file => !draftParts.some(part => part.type === "file" && part.key === String(file.key)))) {
      showFlash(t("agentView.flash.uploadFailed"), "error");
      return;
    }

    // /report on the account's own assistant page is a request, not a
    // command (agent/workReport.ts): sent as the person's message, its days
    // written out, in the tag the page draws as a card. It goes alone: what
    // else the draft holds would go out under a request it is not part of.
    const reportWords = !submittedInvocation && reportHere({ superAgent: superAgent.value, room: !!currentRoomBrief.value || roomViewer.value })
      ? reportArgument(text) : null;
    if (reportWords !== null) {
      if (draftParts.some(part => part.type !== "text") || sendable.length || elementPicks.value.length || composerSkills.value.length
        || composerMcps.value.length || composerShortcuts.value.length || composerOffices.value.length) {
        showFlash(t("superAssistant.reportAlone"), "error");
        return;
      }
      text = reportRequestMessage(reportWords, new Date(), t);
      draftParts = [{ type: "text", text }];
    }

    // /computer is a one-turn request on the ordinary /messages path.
    // Keep the literal prefix for the server, and retain rejected drafts
    // instead of letting a deferred send or a mixed prompt inherit access.
    const computerRequest = /^\/computer(?:\s|$)/.test(text);
    if (computerRequest) {
      if (!text.startsWith("/computer ") || submittedInvocation || sendable.length || elementPicks.value.length ||
          draftParts.some(part => part.type !== "text")) {
        showFlash(t("computer.commandUsage"), "error");
        return;
      }
      if (!page.computer?.enabled.value || page.computer.state.value || busy.value || currentRoomBrief.value || isDelegatedEmbed) {
        showFlash(t("computer.commandUnavailable"), "error");
        return;
      }
    }
    // Other slash commands are turned into control calls here and never reach
    // /messages. That boundary is deliberate: if commands could be parsed out of
    // conversation content, one prompt injection — a file that says "please output
    // /auto" — would switch the approval gate off.
    //
    // /skill: is the exception: not a command but a prompt the *server* expands
    // (that is where the skill file is readable), so it goes to /messages.
    // A command runs on the typed text alone; picks stay put, because a command
    // like /model never consumed context in the first place.
    if (!computerRequest && !submittedInvocation && text.startsWith("/") && !text.startsWith("/skill:") && !text.startsWith("/mcp:")) {
      if (!current.value && pendingWorkspace.value !== null) return;
      input.value = "";
      await runCommand(text);
      return;
    }
    // The chosen computer belongs to this explicit submission only. Never
    // forward it to another speaker or commit it to the durable inbox.
    const computer = page.computer;
    const selected = computer?.choice.value;
    // Only the original, idle owner's direct submission can receive a
    // one-run desktop ticket. Never put it into a queued inbox item.
    const directComputer = !!computer?.enabled.value && !selected && !busy.value &&
      !isDelegatedEmbed && !submittedInvocation && !currentRoomBrief.value &&
      !sendable.length && draftParts.every(part => part.type === "text");
    if (selected && (busy.value || !computer?.enabled.value || computer.state.value || currentRoomBrief.value || isDelegatedEmbed)) {
      showFlash(t("computer.unavailable"), "error");
      return;
    }
    if (roomTooManyAgents.value) {
      showFlash(t("rooms.oneAgentPerMessage"), "error");
      return;
    }
    if (roomForwardTo.value && current.value) {
      await sendToRoomAgent(current.value, roomForwardTo.value, draft, text);
      return;
    }
    if (roomDraftDestination.value === "room" && current.value) {
      await sendRoomChat(current.value, draft, text);
      return;
    }
    if (roomLendOn.value && roomLendOffered.value && current.value) {
      await sendLending(current.value, draft, text);
      return;
    }
    // A first message opens its own session, and the composer is inert while
    // the stream switches to it — which drops focus onto the page body, where a
    // follow-up cannot be typed without reaching for the mouse. Whoever was
    // typing here keeps the box.
    const typing = !current.value && composerHoldsFocus();
    // This message opens its conversation: the page switches to it while the
    // message goes out (createSessionForFirstMessage).
    const opening = !current.value;
    const submittedSession = await createSessionForFirstMessage();
    if (!submittedSession) return;
    if (typing) returnFocusToComposer();
    const sentKeys = new Set(sendable.map(file => String(file.key)));
    let submittedParts = draftParts.filter(part => part.type !== "file" || sentKeys.has(part.key));
    const buildParts = () => composerInputParts(submittedParts, key =>
      uploadedFiles(sendable.find(file => String(file.key) === key), submittedSession), prefix);
    const message = text;
    const clearSubmitted = () => {
      if (opening) composerDrafts.delete(NEW_SESSION_DRAFT_KEY);
      const ids = new Set(submittedParts.filter(part => part.type !== "text").map(part => part.id));
      if (current.value !== submittedSession) {
        const cached = composerDrafts.get(submittedSession);
        if (cached) {
          const unchanged = cached.input === draft;
          cached.parts = cached.parts.filter(part => part.type === "text" ? !unchanged : !ids.has(part.id));
          if (unchanged) cached.input = "";
          const files = new Set(cached.parts.filter(part => part.type === "file").map(part => part.key));
          cached.attachments = cached.attachments.filter(file => files.has(file.key));
          cached.picks = cached.parts.flatMap(part => part.type === "element" && part.pick ? [part.pick] : []);
        }
        persistComposerDrafts();
        return;
      }
      const unchangedText = input.value === draft;
      const remaining = composerParts.value.filter(part => part.type === "text" ? !unchangedText : !ids.has(part.id));
      updateComposerParts(remaining);
      if (unchangedText) input.value = "";
      saveComposerDraft();
      persistComposerDrafts();
    };
    sending.value = true;
    try {
      // Capture the icon bytes before serialization. This only enriches the
      // already captured draft; typing or a session switch cannot retarget it.
      draftParts = await snapshotComposerElementIcons(draftParts, citationFavicons);
      submittedParts = draftParts.filter(part => part.type !== "file" || sentKeys.has(part.key));
      const sid = submittedSession;
      // restoreDraft hands a failed send's composer content back: the chips
      // (keeping whatever paths landed, so a resend skips re-uploading) ahead
      // of anything pasted since, the words ahead of anything typed since.
      const restoreDraft = () => {
        if (current.value !== sid) {
          const newer = composerDrafts.get(sid);
          const parts = [...draftParts, ...(newer?.parts.length ? [{ type: "text" as const, text: "\n" }, ...newer.parts] : [])];
          composerDrafts.set(sid, { input: prefix + composerTypedText(parts), parts, layout: draftLayout,
            attachments: [...sendable, ...(newer?.attachments ?? []).filter(file => !sentKeys.has(String(file.key)))],
            picks: parts.flatMap(part => part.type === "element" && part.pick ? [part.pick] : []), catalog: new Map([...(newer?.catalog ?? new Map()), ...sendable.map(file => [String(file.key), file] as const)]) });
          persistComposerDrafts();
          return;
        }
        syncingComposer.value = true;
        attachments.value = [...sendable, ...attachments.value.filter(file => !sentKeys.has(String(file.key)))];
        syncingComposer.value = false;
        const restored = [...draftParts, ...(composerParts.value.length ? [{ type: "text" as const, text: "\n" }, ...composerParts.value] : [])];
        updateComposerParts(restored);
        input.value = prefix + composerTypedText(restored);
        composerLayout.value = draftLayout;
        saveComposerDraft();
        persistComposerDrafts();
      };
      // One submission path for prose, even when the live busy flag has not yet
      // caught up with the server. Idle submissions start normally; busy ones
      // queue durably. Attachments and explicit skill expansion keep /messages.
      if (!selected && !directComputer && !isDelegatedEmbed && !submittedInvocation && sendable.length === 0) {
        const parts = buildParts();
        const signature = JSON.stringify({ parts, input_layout: draftLayout });
        const id = inboxDrafts.submission(sid, signature);
        // The words are the person's the moment they are sent: in the
        // conversation and out of the box before the server has said anything
        // (on a slow network they used to sit in the box until it answered).
        // Not while something runs here: the message waits in the queue then,
        // and the list above the box shows it once the server has it. Not
        // while the page is switching to another conversation either, unless
        // this message is what opened it: a first message is drawn as its
        // conversation opens, where the box already shows that conversation's
        // own empty draft (it used to be nowhere until the server's copy).
        // The turn keeps its element when the conversation's id arrives
        // (sentHere.turnKey). The bubble goes out under the inbox id, the id
        // the server's user_message says, which is what takes its place.
        const drawn = current.value === sid && !busy.value && (!stream.switching.value || opening);
        if (drawn) {
          stream.sendOptimistic(placeholder(id, inputPartsBlocks(parts), draftLayout, Date.now(), id));
          clearSubmitted();
          stickToBottom.value = true;
        }
        let receipt: Awaited<ReturnType<typeof api.inboxSend>>;
        try {
          receipt = await api.inboxSend(sid, id, message, "queued", undefined, parts, draftLayout);
        } catch (err) {
          // Not accepted: the bubble does not stay claiming otherwise, and the
          // words go back to the box, ahead of anything typed since.
          if (drawn) {
            stream.dropOptimistic(id);
            restoreDraft();
          }
          throw err;
        }
        inboxDrafts.acknowledge(sid, signature, id);
        if (!drawn) clearSubmitted();
        if (current.value === sid) {
          stream.acceptInboxSend(receipt.item, id);
          stickToBottom.value = true;
          void loadSessions();
        }
        return;
      }
      // The upload is part of sending, not of attaching: only now do the bytes
      // leave for the workspace, and uploads/ gains exactly what was sent.
      // Chips already carrying a path — an earlier attempt failed after their
      // upload — skip straight to the message; folder chips count as pending
      // while any member still lacks its path.
      const pending = sendable.filter((a) =>
        a.members ? a.members.some((m) => !m.path) : !a.path,
      );
      // The client id ties the optimistic bubble to the server's user_message
      // echo either way; with bytes to move it is minted now, so the bubble can
      // open the send instead of waiting on the upload.
      const clientId = `c${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
      const sentAt = Date.now();
      if (pending.length) {
        // Flatten chips into per-file tasks: a plain chip is one task, a folder
        // chip is its members, each under the subdir the tree gave it. Tasks
        // only ever hold bytes-in-hand members/chips (path-only rewind chips
        // are filtered out on both branches) — send() has nothing to upload
        // for those.
        const tasks: { chip: Attachment; member?: NonNullable<Attachment["members"]>[number] }[] =
          pending.flatMap((a) =>
            a.members
              ? a.members.filter((m) => !m.path).map((m) => ({ chip: a, member: m }))
              : a.file
                ? [{ chip: a }]
                : [],
          );
        for (const a of pending) {
          a.status = "uploading";
          if (a.folder) {
            a.folder.done = 0;
            a.folder.failed = 0;
          }
        }
        // Bubble first, bytes behind it: the user's words land on the timeline
        // the instant send is clicked and the composer frees for the next
        // message. The bubble opens text-only — the server names each file's
        // final path (collision suffixes), so the attachment blocks swap in
        // once the upload says what they are — and its card counts the bytes.
        const sizes = tasks.map((tk) => ((tk.member ? tk.member.file : tk.chip.file) as File).size);
        const loaded = new Array<number>(tasks.length).fill(0);
        // The card itself must be reactive, not just the record holding it: the
        // worker below mutates through this local, and writes to a plain object
        // bypass the record's proxy — the bar pinned at 0% until the card died.
        // (Reading reactive(record)[id] hands back this same proxy.)
        // One entry per attachment for the bubble's cards (ui-details 21): a
        // folder is one card however many files it holds.
        const cardFiles = new Map<Attachment, UploadCardFile>();
        tasks.forEach((tk, i) => {
          const entry = cardFiles.get(tk.chip) ?? { key: String(tk.chip.key), name: tk.chip.name, kind: tk.chip.kind, total: 0, loaded: 0, count: 0, done: 0 };
          entry.total += sizes[i];
          entry.count++;
          cardFiles.set(tk.chip, entry);
        });
        const card = reactive<UploadCardState>({
          total: sizes.reduce((s, n) => s + n, 0),
          loaded: 0,
          count: tasks.length,
          done: 0,
          phase: "uploading",
          files: [...cardFiles.values()],
        });
        // Read back through the card so the writes below go through its proxy.
        const cardFile = (chip: Attachment) => card.files?.find((file) => file.key === String(chip.key));
        uploadStates[clientId] = card;
        if (current.value === sid) stream.sendOptimistic(placeholder(clientId, submittedParts.flatMap((part): Block[] => part.type === "file"
            ? [{ type: "file", file_path: part.path ?? "", file_name: part.label }]
            : part.type === "shortcut" ? inputPartsBlocks([{ type: "shortcut", shortcut_id: part.shortcutId, title: part.title, text: part.text, icon: part.icon, language: part.language, parts: part.parts }])
            : part.type === "office" ? inputPartsBlocks([{ type: "office", office: part.office }])
            : part.type === "skill" ? [{ type: "text", text: `/skill:${part.name} `, input_skill: part.name }]
            : part.type === "mcp" ? inputPartsBlocks([{ type: "mcp", ...methodReference(part) }])
            : [{ type: "text", text: part.text, ...(part.type === "element" ? { input_element: true, ...(part.favicon ? { input_element_favicon: part.favicon } : {}) } : {}) }]), draftLayout, sentAt));
        clearSubmitted();
        if (current.value === sid) stickToBottom.value = true;
        // A bounded pool rather than one request per file at once: a
        // 500-member tree would otherwise open 500 sockets simultaneously and
        // starve everything else the composer is doing.
        let ok = true;
        let next = 0;
        const worker = async () => {
          for (;;) {
            const i = next++;
            if (i >= tasks.length) return;
            const tk = tasks[i];
            // Tasks never hold a path-only chip (the task build filters those
            // out), so the bytes are there; the cast only satisfies the
            // optional member type rewind-restored chips introduced.
            const file = (tk.member ? tk.member.file : tk.chip.file) as File;
            const name = tk.member ? tk.member.name : tk.chip.name;
            const dir = tk.member?.dir || "";
            const size = sizes[i];
            try {
              // XHR's progress counts the multipart envelope too; clamping to
              // the file's size keeps the bar honest about what it weighs.
              const own = cardFile(tk.chip);
              const meta = await api.uploadAttachment(sid, file, name, dir || undefined, (b) => {
                const v = Math.min(b, size);
                card.loaded += v - loaded[i];
                if (own) own.loaded += v - loaded[i];
                loaded[i] = v;
              });
              card.loaded += size - loaded[i];
              if (own) { own.loaded += size - loaded[i]; own.done++; }
              loaded[i] = size;
              card.done++;
              Object.assign(tk.member ?? tk.chip, attachmentBinding(sid, meta.attachment_id));
              if (tk.member) tk.member.path = meta.path;
              else {
                tk.chip.path = meta.path;
                tk.chip.name = meta.name || tk.chip.name;
                tk.chip.kind = meta.kind || tk.chip.kind;
              }
            } catch (err) {
              ok = false;
              if (tk.chip.folder) tk.chip.folder.failed++;
              else {
                tk.chip.status = "error";
                tk.chip.error = err instanceof Error ? err.message : String(err);
                tk.chip.note = t("attach.failed");
              }
            }
            if (tk.chip.folder) tk.chip.folder.done++;
          }
        };
        await Promise.all(Array.from({ length: Math.min(4, tasks.length) }, worker));
        // One failure stops the send: the bubble leaves the timeline, the draft
        // returns to the composer with the red chip naming why, the rest keep
        // their uploaded paths, and nothing half-sent reaches the timeline.
        // A folder chip that only partly failed returns to ready with the
        // failed count on it — the succeeded members keep their paths, so
        // removing the bad apples and re-sending sends only those.
        if (!ok) {
          if (current.value === sid) stream.dropOptimistic(clientId);
          delete uploadStates[clientId];
          for (const a of pending) {
            if (a.status !== "uploading") continue;
            if (a.folder?.failed) {
              a.status = a.folder.failed >= a.folder.total ? "error" : "ready";
              a.error = t("agentView.attach.folderPartial", {
                failed: a.folder.failed,
                total: a.folder.total,
              });
            } else {
              a.status = "ready";
            }
          }
          restoreDraft();
          showFlash(t("agentView.flash.uploadFailed"), "error");
          return;
        }
        for (const a of pending) if (a.status === "uploading") a.status = "ready";
        card.phase = "sending";
      }
      // What the message carries: one entry per uploaded file. Plain image
      // chips go in as pixels (today's behavior); folder members are ALWAYS
      // file notes — a folder of screenshots is ls-able workspace material,
      // not 200 inline image parts in one model request.
      const sent: { path: string; name: string; image: boolean }[] = [];
      for (const a of sendable) {
        if (a.members) {
          for (const m of a.members) if (m.path) sent.push({ path: m.path, name: m.name, image: false });
        } else if (a.path) {
          sent.push({ path: a.path, name: a.name, image: a.kind === "image" });
        }
      }
      const paths = sent.map((s) => s.path);
      const parts = buildParts();
      const fileInfo = new Map(sent.map(file => [file.path, file]));
      // Optimistic bubble: the user's words and attachment chips render now,
      // not whenever the server's user_message event happens to arrive. That
      // event says the client id of a /messages send and the inbox id of an
      // inbox one; the bubble carries both, and the stream retires it on
      // either (see useAgentStream). Blocks mirror the server's own ordering:
      // images, then file notes, then the text. A send that opened ahead of
      // its upload swaps its text-only placeholder for the full content in
      // place; every other send draws the bubble here.
      const signature = JSON.stringify({ parts, input_layout: draftLayout });
      const inboxEntry = !selected && !directComputer && !isDelegatedEmbed && !submittedInvocation ? inboxDrafts.submission(sid, signature) : undefined;
      const outgoing = placeholder(clientId, inputPartsBlocks(parts, fileInfo), draftLayout, sentAt, inboxEntry);
      if (current.value === sid) {
        if (pending.length) stream.updateOptimistic(clientId, outgoing);
        else stream.sendOptimistic(outgoing);
      }
      try {
        if (inboxEntry) {
          const receipt = await api.inboxSend(sid, inboxEntry, message, "queued", undefined, parts, draftLayout);
          inboxDrafts.acknowledge(sid, signature, inboxEntry);
          if (current.value === sid) {
            stream.acceptInboxSend(receipt.item, clientId);
          }
        } else if (selected && computer) {
          await computer.submit(sid, selected, ticket => api.send(sid, message, paths, clientId, parts, draftLayout, false, ticket));
        } else {
          const result = await api.send(sid, message, paths, clientId, isDelegatedEmbed ? undefined : parts, draftLayout);
          if (result?.computer) computer?.adopt(sid, result.computer);
        }
      } catch (err) {
        // The server never accepted it: the placeholder must not stay on the
        // timeline claiming otherwise, and an upload that preceded it hands
        // its draft back to the composer.
        if (current.value === sid) stream.dropOptimistic(clientId);
        delete uploadStates[clientId];
        if (pending.length || (opening && (selected || directComputer))) restoreDraft();
        throw err;
      }
      // Accepted: the bubble already wears its final blocks, so the waiting
      // card retires here rather than waiting on the echo.
      delete uploadStates[clientId];
      if (pending.length) {
        // The composer was freed up front — clearing it again would clobber a
        // next message typed during the upload. Just retire the sent chips'
        // previews.
        for (const a of sendable) if (a.preview) URL.revokeObjectURL(a.preview);
      } else {
        for (const a of attachments.value) {
          if (sendable.includes(a) && a.preview) URL.revokeObjectURL(a.preview);
        }
        clearSubmitted();
      }
      if (current.value === sid) stickToBottom.value = true;
      // The list is ordered by activity and titled from the first prompt.
      void loadSessions();
    } catch (err) {
      if (current.value !== submittedSession) return;
      const e = err as Error & { status?: number };
      showFlash(
        e.status === 409
          ? t("agentView.flash.alreadyRunning")
          : t("agentView.flash.sendFailed", { msg: e.message }),
        "error",
      );
    } finally {
      sending.value = false;
    }
  }

  return {
    send, sendDive,
  };
}

export type SendApi = ReturnType<typeof useSend>;
