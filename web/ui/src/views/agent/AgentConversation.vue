<script setup lang="ts">
import { agentDisplayName } from "@/agent/superAssistantName";
import { vTip } from "@/components/base/tip";
import RoomLogLine from "@/components/rooms/RoomLogLine.vue";
import RoomPeerExchange from "@/components/rooms/RoomPeerExchange.vue";
import RoomAgentByline from "@/components/rooms/RoomAgentByline.vue";
import MemberAvatar from "@/components/MemberAvatar.vue";
import MessageSentTime from "@/components/MessageSentTime.vue";
import { canRecallRoomLine, roomContextNote } from "@/agent/rooms";
import { quietRoomTimes } from "@/agent/roomTimes";
import { formatSentTime } from "@/agent/timeText";
import AskFileTree from "@/components/AskFileTree.vue";
import AskUploadCard from "@/components/AskUploadCard.vue";
import TaskNotice from "@/components/TaskNotice.vue";
import ElementCard from "@/components/ElementCard.vue";
import WorkLog from "@/components/WorkLog.vue";
import DescribeCards from "@/components/DescribeCards.vue";
import PgBreathingDot from "@/components/base/PgBreathingDot.vue";
import CompactionCard from "@/components/CompactionCard.vue";
import RunNotice from "@/components/RunNotice.vue";
import AnswerText from "@/components/AnswerText.vue";
import AskEditor from "@/components/AskEditor.vue";
import RewindConfirm from "@/components/RewindConfirm.vue";
import SummarizeConfirm from "@/components/SummarizeConfirm.vue";
import ConversationJumpToLatest from "./ConversationJumpToLatest.vue";
import AllowRulesDialog from "@/components/AllowRulesDialog.vue";
import PgIconButton from "@/components/base/PgIconButton.vue";
import BlockGlyph from "@/components/blocks/BlockGlyph.vue";
import { vToolbar } from "@/a11y/toolbar";
import { latestTurnIndex, type Exchange } from "@/agent/exchanges";
import { justSent, turnKey } from "@/agent/sentHere";
import { callsById, sourceCallKey } from "@/agent/sourceCalls";
import { modelOutputRateLabel } from "@/agent/callTiming";
import { workDirKey } from "@/agent/workDir";
import { stoppedAtStep } from "@/agent/stoppedAt";
import MentionText from "@/components/MentionText.vue";
import OrderedMessageContent from "@/components/OrderedMessageContent.vue";
import { skillMessageBlock } from "@/agent/composerTokens";
import { attachmentsOnTop, sentFiles, wordBlocks } from "@/agent/sentAttachments";
import SkillBlock from "@/components/SkillBlock.vue";
import ReportRequestCard from "@/components/ReportRequestCard.vue";
import { parseReportRequest } from "@/agent/workReport";
import AssistantWorkCards from "@/components/assistant/AssistantWorkCards.vue";
import AssistantPreferences from "@/components/assistant/AssistantPreferences.vue";
import AssistantReplies from "@/components/assistant/AssistantReplies.vue";
import AssistantDelegatedMessage from "@/components/assistant/AssistantDelegatedMessage.vue";
import { delegatedView } from "@/agent/assistantDelegated";
import { Icon } from "@iconify/vue/offline";
import { fileIcon } from "@/components/fileIcons";
import { isTaskNotice } from "@/agent/timeline";
import { noticeOnCard } from "@/components/assistant/workCards";
import StarterCards from "@/components/StarterCards.vue";
import EmptyWelcome from "@/views/agent/EmptyWelcome.vue";
import FollowupChips from "@/components/FollowupChips.vue";
import { parsePickedCached } from "@/agent/elementPicker";
import { isDelegatedEmbed } from "@/api/delegated";
import { navigateStudio } from "@/api/platform";
import StudioEntrySkeleton from "@/components/studio/StudioEntrySkeleton.vue";
import { useAgentPageContext } from "@/agent/page/context";
import { computed, provide } from "vue";
import { runActionsKey } from "@/agent/runActions";
import { answerHeadingBaseKey } from "@/components/answerHeadings";
import { blockRepairScopeKey } from "@/components/blocks/blockRepair";
import ConversationRail from "./ConversationRail.vue";

// The conversation: the transcript (turns, work logs, answers, room lines), the turn rail
// (ConversationRail), and the jump-to-latest button.
const {
  studioAgentId, studioAgent, isStudio, superAgent, dive, stream, t, locale, canUse, unavailableTip, sessions, cwd, current,
  roomMe, askFromOther, currentRoomBrief, roomAgentName, pageAgentMember, studioEntryLoading, scroller, uploadStates, workspaceFileUrl,
  openAttachmentPreview, askTreeHasDir, openSubagentSheet, panels, starters, starterCards, prepareStarterDraft, resetStarterDraft,
  timeline, conversationLoading, busy, followupChips, exchanges,
  executionEvidence, waitingForModel, runStartedAt, liveExchangeId, liveState, serverClockOffset, roomLines,
  roomHasLines, roomHasOlder, roomNow, canRecallPageRequest, canRecallPeerRequest, recallRoomRequestIn,
  openRoomAgent, recallRoomLine, roomLoadingOlder, loadEarlierRoomLines, waiting, isAdmin, loadStarters,
  onStarter, onFollowupPick, skills, roomAgents, roomMentionNames, roomAgentOwners, copiedExchange,
  downloadCurrentMarkdown, copyExchange, onShareExchange, assistantLayout, personalAssistant, answerFileScope,
  assistantReplyWindows, openAssistantWork, peekAssistantSession, peekHTMLPreviewScope, modeSwapShows, compaction, compactionResult, compacting,
  decide, updateGateClock, suggest, onScroll, onConversationScrollIntent,
  convInner,
  fmtTime, copiedAsk, exchangeDescribes, copyAsk, editAsk, rewindAsk,
  rewindTarget, rewindAnchor, rewindPreview, rewindRestoreFiles, rewindBusy, rewindOpen, rewindChanges, confirmRewind,
  summarizeTarget, summarizeKeep, summarizeBusy, summarizeAsk, cancelSummarize, confirmSummarize,
  editingAskId, editSending, editsInPlace, editDraft, startEdit, cancelEdit, sendEdit, regenerate,
  lastRunOutcome, canActOnRun, retryRun, retryNow, stopRun, pickerModels, runActions, cancelResume
} = useAgentPageContext();
// Turns from an exchange to the end: what editing or going back to its
// message replaces (board 20). Compaction markers and harness notices are not turns.
// The failure card's way to the Models page, for an administrator whose
// model service could not be reached (board 65).
function openModelSettings() {
  void navigateStudio("/manage/models");
}

function turnsFrom(index: number): number {
  return exchanges.value.slice(index).filter(ex => ex.user && !isTaskNotice(ex.user)).length;
}

// A /report request is drawn as its card (agent/workReport.ts): read once per
// message text, not on every render of a long conversation.
const reportRequests = new Map<string, ReturnType<typeof parseReportRequest>>();
function reportRequestOf(text: string) {
  if (!text.startsWith("<work-report")) return null;
  if (!reportRequests.has(text)) reportRequests.set(text, parseReportRequest(text));
  return reportRequests.get(text) ?? null;
}

// A group conversation draws one send time per run of messages, not one per
// message (agent/roomTimes.ts). The page's order: the lines before the first
// request, then each request of this page's Agent followed by the lines after
// it. A line counts when it would draw a time: a member's chat message, or a
// request to another of the room's Agents.
const quietTimes = computed(() => {
  const lines = roomLines.value;
  if (!lines) return new Set<string>();
  const timed = (user: Exchange["user"]) => (user && !user.retry && !isTaskNotice(user) && !delegatedView(user) ? user.ts : undefined);
  const stamp = (line: (typeof lines.lead)[number]) => ({
    key: line.id,
    ts: line.kind === "peer" ? timed(line.exchange.user) : line.kind === "chat" && !line.recalled ? line.ts : undefined,
  });
  const stamps: { key: string; ts?: number }[] = lines.lead.map(stamp);
  exchanges.value.forEach((ex, index) => {
    stamps.push({ key: `own:${ex.id}`, ts: timed(ex.user) });
    for (const line of lines.after[index] ?? []) stamps.push(stamp(line));
  });
  return quietRoomTimes(stamps);
});
const rewindTurns = computed(() => {
  const index = exchanges.value.findIndex(ex => ex.user?.id === rewindTarget.value?.id);
  return index < 0 ? 1 : turnsFrom(index);
});
// The two headings of a turn: "你：帮我评估一下这个工作区…" and "Pogo的回答".
const agentName = computed(() => agentDisplayName(studioAgent.value, t) || "Pogo");
function askHeading(user: NonNullable<Exchange["user"]>): string {
  const words = (parsePickedCached(user.text).display || user.text).replace(/\s+/g, " ").trim();
  const text = words.length > 40 ? `${words.slice(0, 40)}…` : words;
  return askFromOther(user) && user.author ? t("askActions.turnAskFrom", { name: user.author.name, text }) : t("askActions.turnAsk", { text });
}
// The newest turn. A marker left where the conversation was tidied comes after
// it in the list, and must not take away what the newest answer has: its row
// of actions, and the line about how its run ended.
const latestTurn = computed(() => latestTurnIndex(exchanges.value));
// A question that has only just been sent from this page rises from the box
// (board 32); agent/sentHere.ts says which, and keeps the bubble and the
// server's copy one element (turnKey).
const sentJustNow = (ex: Exchange, index: number) => justSent(ex, index, latestTurn.value, Date.now());
// Between conversations the one before stays on screen, faded and inert, until
// the next one's snapshot replaces it. Not when the page has already drawn the
// next one's first question (useSend; a switch clears whatever bubbles the one
// before had): that is the new conversation, sent from here, not the old.
const holdingPrevious = computed(() => stream.switching.value && !stream.pendingUser.value.length);
// A held transcript must never resolve its reports against the next workspace.
const assistantReportScope = computed(() => !isDelegatedEmbed && !currentRoomBrief.value &&
  (assistantLayout.value || personalAssistant.value) && stream.displaySessionId.value === current.value
  ? answerFileScope() : null);
// The answer's time, model, and measured output rate.
function answerMeta(ex: Exchange): string {
  const at = ex.endedAt ?? ex.answer?.ts;
  const call = ex.answer?.call;
  const rate = currentRoomBrief.value ? "" : modelOutputRateLabel(call, locale.value);
  return [at ? fmtTime(at) : "", call?.model ?? "", rate].filter(Boolean).join(" · ");
}
// The run's own lines inside a turn (the slow-wait status line) act through this.
provide(runActionsKey, runActions);
// The folder this conversation works in: a failed step names files by their place in it.
provide(workDirKey, computed(() => sessions.value.find((s) => s.id === current.value)?.cwd ?? ""));
// Each turn is an h2 to a screen reader, so its answer's headings start at h3.
provide(answerHeadingBaseKey, 3);
// What a source's call read, for any exchange's answer (agent/sourceCalls.ts).
const conversationCalls = computed(() => callsById(exchanges.value.flatMap(ex => ex.turns)));
provide(sourceCallKey, (callId: string) => conversationCalls.value.get(callId));
// A chart, diagram, formula or table in an answer here that does not draw is
// written again on the server (components/blocks/blockRepair.ts), under the
// conversation whose answers are on screen: while a switch still shows the
// one before, its blocks are still that one's. An embed's requests go through
// its host, which has no such route.
if (!isDelegatedEmbed) provide(blockRepairScopeKey, { sessionId: () => stream.displaySessionId.value });
// Bound by ref="..." in the template, which the type checker does not count as a use.
void [scroller, convInner];
</script>

<template>
  <div v-show="!dive.active.value" class="conv-wrap">
    <div ref="scroller" class="conversation" :aria-busy="studioEntryLoading || stream.switching.value || undefined" @scroll.passive="onScroll" @wheel.passive="onConversationScrollIntent"
      @touchmove.passive="onConversationScrollIntent" @keydown="onConversationScrollIntent" @pointerdown="onConversationScrollIntent">
      <!-- Mid-switch between assistant and session mode, the area belongs
           to the next conversation: blank while it loads, a skeleton only
           if that takes a while. -->
      <StudioEntrySkeleton v-if="conversationLoading || modeSwapShows === 'skeleton'" area="conversation" />
      <div v-else-if="modeSwapShows === 'blank'" class="conv-pending" aria-hidden="true" />
      <!-- Keep the old conversation readable as context, but inert, until
           the new snapshot replaces it. Entry never guesses emptiness. -->
      <div v-else ref="convInner" class="conv-inner" :class="{ switching: holdingPrevious }" :inert="holdingPrevious || undefined">
        <!-- The empty state is where a deployment says what it is for. With
             no skill-provided cards this is the original one-line hint, so
             a plain pogo looks exactly as before. -->
        <!-- In the assistant conversation its own welcome is the empty state
             (AssistantWelcome, laid over this column by AgentView); the
             Agent's header and starters here would sit under it. -->
        <template v-if="!timeline.length && !stream.compactions.value.length && !roomHasLines && !assistantLayout">
          <!-- The card grid is always mounted now: with no cards at all
               it still carries the add/import/sample toolbar, which is the
               way back from an emptied set. -->
          <!-- Agent starters edit in place for the Agent's owner: saves
               PATCH the Agent definition (saveStudioStarters), anyone else
               keeps the read-only grid. No panels prop — the Agent
               wire shape has no panel action, so the dialog's panel kind
               stays disabled. -->
          <!-- A member's own Agent in a room: what the room is for, not
               the starters of its owner's private window. -->
          <div v-if="isStudio && superAgent && currentRoomBrief" class="studio-starters room-agent-empty" data-testid="room-agent-empty">
            <p class="room-agent-empty-title">{{ t("roomMembers.emptyTitle") }}</p>
            <p class="room-agent-empty-hint">{{ t("roomMembers.emptyHint") }}</p>
          </div>
          <!-- An Agent's empty conversation (board 09): who it is and what it
               is for; its suggestions follow the composer (EmptySuggestions),
               and editing them happens in the starter dialog. -->
          <EmptyWelcome v-else-if="isStudio" />
          <StarterCards
            :prepare-draft="prepareStarterDraft"
            v-else
            :read-only="!isAdmin"
            :heading="starters?.heading"
            :cards="starterCards"
            :fallback="t('agentView.empty.hint')"
            :set="starters"
            :panels="panels"
            @pick="onStarter"
            @saved="loadStarters"
            @reset-draft="resetStarterDraft"
          />
        </template>
        <!-- A group conversation's room log: older pages on demand, then
             the lines that came before the first exchange. -->
        <template v-if="roomLines || roomHasOlder">
          <button v-if="roomHasOlder" type="button" class="room-more" :disabled="roomLoadingOlder" data-testid="room-load-earlier" @click="loadEarlierRoomLines">{{ t('rooms.loadEarlier') }}</button>
          <template v-for="line in roomLines?.lead ?? []" :key="line.id"><RoomPeerExchange v-if="line.kind === 'peer'" :peer="line.peer" :exchange="line.exchange" :me="roomMe" :mentions="roomMentionNames" :can-recall="canRecallPeerRequest(line)" :quiet-time="quietTimes.has(line.id)" @recall="recallRoomRequestIn(line.peer.sessionId, line.exchange.user?.id)" /><RoomLogLine v-else :entry="line" :me="roomMe" :can-recall="canRecallRoomLine(line, roomMe, roomNow)" :quiet-time="quietTimes.has(line.id)" :owners="roomAgentOwners" :file-url="workspaceFileUrl" @recall="recallRoomLine" @open-file="openAttachmentPreview" @open-agent="(id: string) => openRoomAgent(roomAgents.find((a) => a.agent_id === id) ?? null)" /></template>
        </template>
        <!-- One box per turn: off screen it is skipped (content-visibility,
             see .turn below), which is what keeps a 200-turn conversation
             smooth on a slow machine. -->
        <div v-for="(ex, exIndex) in exchanges" :key="turnKey(ex, stream.displaySessionId.value)" class="turn">
          <CompactionCard
            v-if="ex.compaction"
            state="done"
            :started-at="ex.compaction.started_at ?? ex.compaction.ts"
            :finished-at="ex.compaction.finished_at ?? ex.compaction.ts"
            :instructions="ex.compaction.instructions"
            :result="compactionResult(ex.compaction)"
            :summary="ex.compaction.summary"
            :before-tokens="ex.compaction.before_tokens"
            :after-tokens="ex.compaction.after_tokens"
          />
          <template v-else>
          <!-- Each turn is two headings to a screen reader (ui-details 46):
               who asked what, and whose answer follows; the page's name is
               the h1 above. Not drawn. -->
          <h2 v-if="ex.user && !isTaskNotice(ex.user)" class="pg-sr-only">{{ ex.user.retry ? t("runNotice.retried") : askHeading(ex.user) }}</h2>
          <!-- The page's "retry" after a failed run (walkthrough 13): it sent
               "继续", which the model reads as before; the person never typed
               it, so it is one quiet line, not their bubble — and not a
               question in the rail (.ask), nor something to copy or edit. -->
          <p v-if="ex.user?.retry" class="ask-retry" data-testid="ask-retry" :data-mid="ex.user.id">
            <BlockGlyph name="refresh" />{{ t("runNotice.retried") }}
          </p>
          <!-- In the assistant's layout a session's "run ended" notice is
               left out when the work's card is on screen: the card shows how
               it ended and the answer (ui-details 28). -->
          <div v-if="ex.user && !ex.user.retry && !(assistantLayout && isTaskNotice(ex.user) && noticeOnCard(studioAgentId, ex.user.text))" class="ask" :class="{ 'ask--other': askFromOther(ex.user), 'ask--sent': sentJustNow(ex, exIndex) }" :data-mid="ex.user.id">
            <MessageSentTime v-if="!isTaskNotice(ex.user) && !delegatedView(ex.user)" :ts="ex.user.ts" :quiet="quietTimes.has(`own:${ex.id}`)" />
            <!-- A background subagent's completion arrives as a harness-made
                 user message: not something the user wrote, so no bubble and
                 no copy/edit/rewind actions — a structured card instead. -->
            <TaskNotice
              v-if="isTaskNotice(ex.user)"
              :text="ex.user.text"
              @open-sheet="openSubagentSheet"
            />
            <!-- A brief or follow-up the assistant delivered on the user's
                 behalf: signed, never the user's own bubble. -->
            <AssistantDelegatedMessage v-else-if="delegatedView(ex.user)" :message="delegatedView(ex.user)!.message" :references="delegatedView(ex.user)!.references" :notes="delegatedView(ex.user)!.notes" @open-file="openAttachmentPreview" />
            <!-- An ordinary message: the prose, with any picked elements as
                 cards in the bubble instead of the raw <page-element> blocks
                 the model receives. The blocks stay in the message; the
                 bubble shows the exhibit. Attachments render as thumbnails
                 (images) and type-icon cards (files) above the text — and a
                 folder upload as the collapsible tree it was picked as. -->
            <!-- Editing in place (board 20): the bubble becomes the box. -->
            <AskEditor
              v-else-if="editingAskId === ex.user.id"
              :text="editDraft(ex.user)"
              :turns="turnsFrom(exIndex)"
              :sending="editSending"
              @cancel="cancelEdit"
              @send="(text: string) => sendEdit(ex.user!, text)"
            />
            <div v-else class="ask-line">
            <span v-if="askFromOther(ex.user)" class="ask-face" aria-hidden="true" data-testid="ask-face"><MemberAvatar :name="ex.user.author!.name" /></span>
            <!-- Focusable by a tap or a click, not by Tab: on a touch screen that is how the row of actions under it is asked for. -->
            <div class="ask-bubble" tabindex="-1" v-tip="quietTimes.has(`own:${ex.id}`) && ex.user.ts !== undefined ? formatSentTime(ex.user.ts, Date.now(), locale) || null : null">
              <div v-if="ex.user.author" class="ask-author" data-testid="ask-author">{{ ex.user.author.name === roomMe ? t('rooms.you') : ex.user.author.name }}</div>
              <div v-if="ex.user.roomContext" class="ask-room-context" data-testid="ask-room-context">{{ roomContextNote(ex.user.roomContext, t) }}</div>
              <!-- Attachments above the words (ui-details 21): pictures as
                   thumbnails, files as small cards — or, while they are
                   still going up, each as a card with how far it has got.
                   A message written with references inside its text (the
                   inline input) keeps each where it was put instead. -->
              <template v-if="attachmentsOnTop(ex.user)">
              <div
                v-if="ex.user.images?.length || (sentFiles(ex.user.files).length && !askTreeHasDir(sentFiles(ex.user.files)))"
                class="ask-images"
              >
                <!-- A picture the model is no longer sent (images_retired): dimmed,
                     with a word on it; the tip says why. It still opens. -->
                <el-image
                  v-for="ref in ex.user.images"
                  :key="ref"
                  class="ask-image"
                  :class="{ retired: stream.retiredImages.value.has(ref) }"
                  :data-retired="stream.retiredImages.value.has(ref) ? t('agentView.attach.retired') : undefined"
                  v-tip="stream.retiredImages.value.has(ref) ? t('agentView.attach.retiredTip') : null"
                  :src="workspaceFileUrl(ref)"
                  :preview-src-list="(ex.user.images ?? []).map((r) => workspaceFileUrl(r))"
                  :alt="t('agentView.attach.alt')"
                  fit="cover"
                  loading="lazy"
                  preview-teleported
                  hide-on-click-modal
                />
                <template v-if="!askTreeHasDir(sentFiles(ex.user.files))">
                  <button
                    v-for="f in sentFiles(ex.user.files)"
                    :key="f.path"
                    class="ask-file"
                    v-tip="t('agentView.attach.open')"
                    @click="openAttachmentPreview({ path: f.path, name: f.name })"
                  >
                    <Icon class="ask-file-icon" :icon="fileIcon(f.name)" />
                    <span class="ask-file-name">{{ f.name }}</span>
                  </button>
                </template>
              </div>
              <AskFileTree
                v-if="askTreeHasDir(sentFiles(ex.user.files))"
                :files="sentFiles(ex.user.files)"
                @open="openAttachmentPreview"
              />
              <AskUploadCard v-if="uploadStates[ex.user.id]" :state="uploadStates[ex.user.id]" />
              </template>
              <OrderedMessageContent v-if="ex.user.orderedContent" :blocks="attachmentsOnTop(ex.user) ? wordBlocks(ex.user.orderedContent) : ex.user.orderedContent" :mentions="roomMentionNames" @open-file="openAttachmentPreview" />
              <!-- A /report request: the card it was in the box (agent/workReport.ts). -->
              <ReportRequestCard v-else-if="reportRequestOf(ex.user.text)" :request="reportRequestOf(ex.user.text)!" />
              <template v-else>
              <template v-for="block in [skillMessageBlock(ex.user.text)]" :key="ex.user.id">
                <SkillBlock v-if="block" :block="block">
                  <template #task>
                    <template v-if="parsePickedCached(block.trailing).display">{{ parsePickedCached(block.trailing).display }}</template>
                    <ElementCard v-for="(c, ci) in parsePickedCached(block.trailing).cards" :key="ci" :card="c" />
                  </template>
                </SkillBlock>
                <template v-else>
                  <MentionText v-if="roomMentionNames && parsePickedCached(ex.user.text).display" :text="parsePickedCached(ex.user.text).display" :agents="roomMentionNames.agents" :members="roomMentionNames.members" />
                  <template v-else-if="parsePickedCached(ex.user.text).display">{{ parsePickedCached(ex.user.text).display }}</template>
                  <ElementCard v-for="(c, ci) in parsePickedCached(ex.user.text).cards" :key="ci" :card="c" />
                </template>
              </template>
              </template>
              <AskUploadCard v-if="!attachmentsOnTop(ex.user) && uploadStates[ex.user.id]" :state="uploadStates[ex.user.id]" />
              <!-- The task list is not repeated here: the current one sits
                   above the composer (TodoBar), and an earlier message's is
                   in that exchange's work. -->
            </div>
            </div>
            <!-- The action row serves every message the user typed — a
                 /skill invocation included: its raw text copies, edits and
                 goes back exactly like a bubble's. Only harness-made notices
                 stay out. Board 20: the 28 × 28 buttons, each
                 named, shown while the message is pointed at or focused; one
                 stop in the tab order, the arrows move along it. -->
            <div v-if="!isTaskNotice(ex.user) && !delegatedView(ex.user) && editingAskId !== ex.user.id" v-toolbar class="ask-meta" role="toolbar" :aria-label="t('askActions.rowLabel')">
              <PgIconButton class="ask-act" :size="28" :label="copiedAsk === ex.user.id ? t('askActions.copied') : t('askActions.copy')" @click="copyAsk(ex.user.id, ex.user.text, ex.user.orderedContent)">
                <BlockGlyph :name="copiedAsk === ex.user.id ? 'check' : 'copy'" />
              </PgIconButton>
              <PgIconButton class="ask-act" :size="28" :label="t('askActions.edit')" data-testid="ask-edit" @click="askFromOther(ex.user) ? editAsk(ex.user.text) : startEdit(ex.user)">
                <BlockGlyph name="pencil" />
              </PgIconButton>
              <button
                v-if="canRecallPageRequest(ex)"
                type="button"
                class="ask-recall"
                data-testid="room-request-recall"
                @click="recallRoomRequestIn(current, ex.user.id)"
              >{{ t('rooms.recall') }}</button>
              <!-- Disabled mid-run rather than hidden: a control that vanishes
                   exactly when it cannot act reads as a bug, a greyed one as
                   "wait for the run". -->
              <PgIconButton
                class="ask-act"
                :size="28"
                :label="t('askActions.rewind')"
                :tip="isDelegatedEmbed ? unavailableTip : undefined"
                :disabled="busy || isDelegatedEmbed || !!ex.user.local?.pending"
                data-testid="ask-rewind"
                @click="rewindAsk(ex.user, ($event.currentTarget ?? $event.target) as HTMLElement)"
              >
                <BlockGlyph name="undo" />
              </PgIconButton>
            </div>
          </div>
          <!-- Step one of an image turn on a text-only model: the vision
               helper's per-image descriptions. It lives in the work area —
               ahead of the work log or the turn cards — because it was the
               run's job, never part of the question. -->
          <DescribeCards
            v-if="exchangeDescribes(ex).length"
            :items="exchangeDescribes(ex)"
            :url-for="workspaceFileUrl"
          />
          <h2 v-if="ex.user && !isTaskNotice(ex.user) && (ex.answer || ex.turns.length)" class="pg-sr-only">{{ t("askActions.turnAnswer", { name: agentName }) }}</h2>
          <!-- In a group conversation every member brings an Agent: this page's
               own answers say whose they are and whom they answer, as the
               other Agents' do (ui-details 29). -->
          <RoomAgentByline
            v-if="currentRoomBrief && ex.user && !isTaskNotice(ex.user) && (ex.answer || ex.turns.length || ex.id === liveExchangeId)"
            class="room-own-byline"
            :agent="roomAgentName"
            :member="pageAgentMember"
            :answering="ex.user.author?.name ?? roomMe"
            :me="roomMe"
            :ts="ex.user.ts"
            :model-output="ex.finished ? ex.answer?.call : undefined"
          />
          <!-- The answer's side of a turn, as one element: the work, how the
               run went, and the row of actions under it. It draws no box of
               its own (display: contents); it is there so "the answer is
               pointed at" is a rule about a parent and its descendants. As
               siblings in the flat list of turns, that rule (.worklog:hover +
               .ex-actions) had every later row re-matched each time the
               pointer's target changed — on every frame of a scroll over a
               long conversation. -->
          <div class="turn-answer">
          <!-- One stable activity host for both running and completed work.
               Completion changes status only; it never remounts the process. -->
          <WorkLog
            :exchange="ex"
            :assistant-report-scope="assistantReportScope"
            :review-session="isDelegatedEmbed ? undefined : stream.displaySessionId.value"
            :review-read-only="stream.displaySessionId.value !== current"
            :run-active="busy"
            :active="ex.id === liveExchangeId"
            :latest="exIndex === latestTurn"
            :live="ex.id === liveExchangeId ? liveState : undefined"
            :run-started-at="runStartedAt"
            :waiting-for-model="ex.id === liveExchangeId && waitingForModel"
            :retrying="ex.id === liveExchangeId && !!stream.retry.value"
            :end-reason="executionEvidence.endReasons.get(ex.id)"
            :server-offset="serverClockOffset"
            :skills="skills"
            :cwd="cwd"
            @suggest="suggest"
            @decide="decide"
            @freeze="(id: string) => updateGateClock(id, true)"
            @thaw="(id: string) => updateGateClock(id, false)"
            @open-sheet="openSubagentSheet"
            @open-file="openAttachmentPreview"
          />
          <!-- Stopped by the person: what was written stays above "已停止"
               (board 14). The server did not keep it, so this is the page's
               own copy, until the next run or a reload — and a block in it
               is mended here only, never sent to be written again. -->
          <AnswerText
            v-if="exIndex === latestTurn && stream.stoppedText.value && lastRunOutcome?.kind === 'stopped'"
            class="stopped-text"
            :source="stream.stoppedText.value"
            unsaved
            data-testid="stopped-text"
          />
          <!-- How the run went, at the end of the turn it happened in (board 17):
               a retry line while it retries, a card when it did not finish,
               "Stopped" when someone stopped it. -->
          <RunNotice
            v-if="exIndex === latestTurn && lastRunOutcome"
            :outcome="lastRunOutcome"
            :models="pickerModels"
            :current-model="stream.run.value.model"
            :can-act="canActOnRun"
            :step="stoppedAtStep(ex)"
            :resume="stream.run.value.resume ?? null"
            :resume-failed="stream.resumeFailure.value"
            :model-settings="isAdmin && !isDelegatedEmbed"
            @open-model-settings="openModelSettings"
            @stop="stopRun"
            @retry="retryRun()"
            @retry-now="retryNow"
            @retry-with="retryRun"
            @cancel-resume="cancelResume"
          />
          <AssistantWorkCards v-if="assistantLayout" :exchange="ex" :agent-id="studioAgentId" :enabled="!studioEntryLoading" :sessions="sessions" :preview-scope="peekHTMLPreviewScope" @open="openAssistantWork" />
          <AssistantPreferences v-if="assistantLayout" :exchange="ex" :agent-id="studioAgentId" />
          <!-- The exchange's actions, once per question and only after the
               run settles: copy and share both take the whole reply — every
               turn's text — never one turn of it. A task-notification
               "exchange" was opened by the harness, not asked by anyone, so
               it gets neither. Board 20: the same 28 × 28 buttons, then when
               and by which model; the newest answer's row is always there,
               an earlier one's shows while it is pointed at or focused. -->
          <div
            v-if="ex.finished && ex.answer && ex.user && !isTaskNotice(ex.user)"
            v-toolbar
            class="ex-actions"
            :class="{ latest: exIndex === latestTurn }"
            role="toolbar"
            :aria-label="t('askActions.answerRowLabel')"
          >
            <PgIconButton class="act" :size="28" :label="copiedExchange === ex.id ? t('askActions.copied') : t('askActions.answerCopy')" @click.stop="copyExchange(ex)">
              <BlockGlyph :name="copiedExchange === ex.id ? 'check' : 'copy'" />
            </PgIconButton>
            <PgIconButton class="act" :size="28" :label="t('askActions.download')" :disabled="!current" @click.stop="downloadCurrentMarkdown">
              <BlockGlyph name="download" />
            </PgIconButton>
            <PgIconButton v-if="canUse('sharing')" class="act" :size="28" :label="t('askActions.share')" @click.stop="onShareExchange(ex)">
              <BlockGlyph name="share" />
            </PgIconButton>
            <!-- Answering again replaces the turn; only the newest one, whose
                 replacement loses nothing after it. -->
            <PgIconButton
              v-if="exIndex === latestTurn && !askFromOther(ex.user) && editsInPlace(ex.user)"
              class="act"
              :size="28"
              :label="t('askActions.regenerate')"
              :disabled="busy || isDelegatedEmbed || editSending"
              data-testid="answer-regenerate"
              @click.stop="regenerate(ex.user)"
            >
              <BlockGlyph name="refresh" />
            </PgIconButton>
            <span v-if="answerMeta(ex)" class="ex-meta">{{ answerMeta(ex) }}</span>
          </div>
          </div>
          </template>
          <!-- Sessions' replies that arrived after this exchange and
               before the next one; the host records them without waking
               the assistant. -->
          <AssistantReplies v-if="assistantLayout && assistantReplyWindows.has(ex.id)" :agent-id="studioAgentId" :enabled="!studioEntryLoading"
            :sessions="sessions" :preview-scope="peekHTMLPreviewScope" :from="assistantReplyWindows.get(ex.id)!.from" :to="assistantReplyWindows.get(ex.id)!.to" @open="peekAssistantSession" />
          <!-- Room chat written after this exchange began: talk around
               the work sits under it, in the order it was said. -->
          <template v-if="roomLines">
            <template v-for="line in roomLines.after[exIndex] ?? []" :key="line.id"><RoomPeerExchange v-if="line.kind === 'peer'" :peer="line.peer" :exchange="line.exchange" :me="roomMe" :mentions="roomMentionNames" :can-recall="canRecallPeerRequest(line)" :quiet-time="quietTimes.has(line.id)" @recall="recallRoomRequestIn(line.peer.sessionId, line.exchange.user?.id)" /><RoomLogLine v-else :entry="line" :me="roomMe" :can-recall="canRecallRoomLine(line, roomMe, roomNow)" :quiet-time="quietTimes.has(line.id)" :owners="roomAgentOwners" :file-url="workspaceFileUrl" @recall="recallRoomLine" @open-file="openAttachmentPreview" @open-agent="(id: string) => openRoomAgent(roomAgents.find((a) => a.agent_id === id) ?? null)" /></template>
          </template>
        </div>
        <CompactionCard
          v-if="compaction && compaction.sessionId === current && compaction.state !== 'done'"
          :key="`${compaction.sessionId}:${compaction.startedAt}`"
          :state="compaction.state"
          :started-at="compaction.startedAt"
          :finished-at="compaction.finishedAt"
          :instructions="compaction.instructions"
          :result="compaction.result"
          :message="compaction.message"
          :summary="compaction.summary"
        />
        <!-- A compaction this page did not start: the threshold's ("正在整理
             前面的对话"), or one asked for from another page. From the
             stream, so a page opened half way shows it too; when it ends the
             card goes, and a success leaves its own marker above. -->
        <CompactionCard
          v-else-if="stream.compactRun.value && !stream.switching.value"
          :key="`run:${stream.compactRun.value.started_at}`"
          state="running"
          :auto="stream.compactRun.value.auto"
          :idle="stream.compactRun.value.idle"
          :started-at="stream.compactRun.value.started_at"
          data-testid="compaction-running"
        />
        <!-- The gap between sending and the first token, and the same gap
             between turns: the run is active but nothing new is on screen
             yet. Tools and gate cards are their own feedback. -->
        <div v-if="waiting && !liveExchangeId" class="waiting">
          <PgBreathingDot :size="6" />
          {{ t("workLog.live.connecting") }}
        </div>
        <!-- Next-step chips, after the answer they follow from. Generated
             by the server when its event names this turn, else a skill's
             rule match; see agent/followupPick.ts for the precedence and
             why silence is the default. -->
        <FollowupChips v-if="followupChips.length" :chips="followupChips" @pick="onFollowupPick" />
        <!-- The allow rules saved with "以后都允许", for this Agent. -->
        <AllowRulesDialog v-if="studioAgentId" :agent-id="studioAgentId" />
        <!-- Going back to a message, asked beside its button (board 20). -->
        <RewindConfirm
          v-if="rewindTarget"
          v-model:restore-files="rewindRestoreFiles"
          :anchor="rewindAnchor"
          :turns="rewindTurns"
          :changes="rewindPreview ? rewindChanges : null"
          :busy="rewindBusy"
          :summarize="!currentRoomBrief"
          :summarize-held="compacting || !!stream.compactRun.value"
          @cancel="rewindOpen = false"
          @confirm="confirmRewind"
          @summarize="summarizeAsk"
        />
        <!-- The same button's other two answers: keep the conversation and
             have one side of the message summarised (docs/compact-at.md). -->
        <SummarizeConfirm
          v-if="summarizeTarget"
          v-model:keep="summarizeKeep"
          :anchor="rewindAnchor"
          :scope="summarizeTarget.scope"
          :busy="summarizeBusy"
          @cancel="cancelSummarize"
          @confirm="confirmSummarize"
        />
      </div>
    </div>

    <!-- The turn rail lives in a component of its own (ConversationRail.vue):
         its fill and active dot change with every scroll event, and here they
         re-rendered the whole transcript each time. -->
    <ConversationRail />

    <!-- Back to the newest words, while the reader has scrolled away from
         them: a pill at the bottom centre of the column, which also says a
         run is still going and for how long (board 02). One click scrolls
         home and follow resumes through onScroll. -->
    <!-- Whether the reader is following the end changes as they scroll, so
         it is read in a component of its own: read here, every change
         re-rendered all the turns above (a 100 ms stall at the start and
         end of every scroll through a long conversation on a slow machine). -->
    <ConversationJumpToLatest />
  </div>
</template>

<style scoped lang="scss">
.room-agent-empty {
  display: grid;
  gap: 8px;
  justify-items: center;
  max-width: 560px;
  margin: 12vh auto 0;
  text-align: center;
}
.room-agent-empty-title {
  margin: 0;
  font-size: 1.25rem;
  font-weight: 600;
  color: var(--el-text-color-primary);
}
.room-agent-empty-hint {
  margin: 0;
  font-size: var(--pg-font-ui);
  line-height: 1.8;
  color: var(--el-text-color-secondary);
}

/* What the Agent read alongside a request: the room chat since its last run. */
.ask-room-context {
  margin-bottom: 4px;
  font-size: var(--pg-font-note);
  color: var(--el-text-color-secondary);
}

.room-more {
  display: block;
  margin: 8px auto;
  padding: 2px 10px;
  border: 0;
  border-radius: var(--pg-radius-card);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-secondary);
  font: inherit;
  font-size: 0.75rem;
  cursor: pointer;
}
.room-more:hover:not(:disabled) {
  color: var(--pg-accent-text);
}
.room-more:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 2px;
}

/* Who wrote a member's message, inside its bubble. */
.ask-author {
  margin-bottom: 2px;
  font-size: var(--pg-font-note);
  font-weight: 600;
  color: var(--el-text-color-secondary);
}

.main.assistant-layout .studio-starters {
  display: none;
}
/* Assistant ⇄ session: the conversation is captured on its own for the view
   transition (agent/modeSlideMotion.css). */
.shell.mode-sliding .conversation {
  view-transition-name: assistant-conv;
}
.conv-pending {
  min-height: 100%;
}

.conversation {
  flex: 1;
  overflow-y: auto;
  padding: 20px 28px 28px;
}

/* The jump-to-bottom pill: centered over the conversation's bottom edge —
   Codex's centered pill and ZCode's composer-docked round button both land on
   this spot. Visible exactly while auto-follow is disengaged; the surface is
   the composer's own grammar (solid card, hairline, soft shadow) so it reads
   as chrome, not as conversation content. */
/* Preserve the transcript's visual context during a session switch. Never
   animate layout or hide it completely while the next snapshot is pending. */
.conv-inner {
  /* The chat container supplies 80% of its width, capped at 1200 (board 04).
     The scroller keeps the full column, so widening the text does not move
     the rail or the scrollbar away from the conversation's edge. */
  max-width: var(--pg-measure);
  margin: 0 auto;
  animation: conversation-reveal var(--pg-dur-mid) var(--pg-ease);
  transition:
    opacity var(--pg-dur-fast) var(--pg-ease), filter var(--pg-dur-fast) var(--pg-ease);

  &.switching {
    opacity: 0.42;
    filter: blur(1px);
  }
}
@keyframes conversation-reveal {
  from { opacity: 0.6; }
  to { opacity: 1; }
}
@media (prefers-reduced-motion: reduce) {
  .conv-inner {
    animation: none;
    transition: none;

    &.switching {
      filter: none;
    }
  }
}

/* Thirty-two between one exchange and the next. Under a question the status
   line starts sixteen down (board 14) and the folded work twenty (board 04,
   the line's own four on top of this) — the same text line in both, so
   nothing moves when a run ends. */
/* A retried turn (walkthrough 13): where the person's bubble would be, one
   quiet line saying what they did. */
.ask-retry {
  display: flex;
  justify-content: flex-end;
  align-items: center;
  gap: 6px;
  margin: 24px 0 12px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.ask {
  position: relative;
  margin: 32px 0 16px;
  display: flex;
  flex-direction: column;
  align-items: flex-end;
}

/* Just sent, it rises 8px from the direction of the box and fades in, on the
   mid step (board 32; a card or a bubble travels 8). It used to be there in
   one frame. With "reduce motion" the one global rule lands it at once. */
.ask--sent {
  animation: ask-sent var(--pg-dur-mid) var(--pg-ease) backwards;
}
@keyframes ask-sent {
  from { opacity: 0; transform: translateY(8px); }
}

/* Long conversations (programme goal 3): a turn off screen is not styled,
   laid out, painted or hit-tested — content-visibility — and keeps the size it
   had when last drawn (before it has ever been drawn, a guess near the usual
   turn). It stays in the document: find-in-page, the search's jump, selecting
   and copying across turns, the keyboard and a screen reader reach it as
   before, and drawing it is the browser's business the moment it is near.
   Two things the containment brings with it are put back. Margins at a turn's
   edges no longer meet the next turn's, so the last element's bottom margin
   is dropped and the gap between turns stays the question's own. And what a
   turn draws a little outside its box — a step line's hover ground, a focus
   ring, the question's hover row while no answer follows yet — is painted up
   to 40px out instead of clipped. */
.turn {
  content-visibility: auto;
  contain-intrinsic-block-size: auto 420px;
  overflow-clip-margin: 40px;
}

.turn:not(:last-child) > :last-child:not(.turn-answer),
.turn:not(:last-child) > .turn-answer:last-child > :last-child {
  margin-bottom: 0;
}

/* A block shown full-window where the Fullscreen API is refused is
   position: fixed, which a contained turn would hold to its own box. */
.turn:has(.is-fullscreen) {
  content-visibility: visible;
  contain: none;
}

.conv-inner > .turn:first-child > .ask:first-child,
.conv-inner > .turn:first-child > h2:first-child + .ask {
  margin-top: 8px;
}

/* Board 04: the question in the same column as the answer, at the right —
   16/26 on the light fill, radius 16, never wider than 640. */
.ask-bubble {
  max-width: min(640px, 100%);
  padding: 10px 16px;
  /* A quiet tile, not a coloured one. Warm rather than grey, so it sits on the
     same paper as the rest of the interface — a neutral grey tile on a warm
     page reads as a screenshot pasted in. */
  background: var(--el-fill-color-light);
  color: var(--el-text-color-primary);
  border-radius: var(--pg-radius-bubble);
  font-size: 1rem;
  line-height: 1.625rem;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  word-break: break-word;
}

/* Sent attachments: thumbnails in a row above the words, click-to-enlarge via
   el-image's built-in viewer. 96px keeps a bubble with three screenshots
   conversation-shaped rather than gallery-shaped. */
.ask-images {
  display: flex;
  flex-wrap: wrap;
  /* A file's card sits on the thumbnails' baseline, as the board draws it. */
  align-items: flex-end;
  gap: 6px;
  margin-bottom: 6px;
}

/* Board 21: a sent picture is a rounded thumbnail. The board draws radius 10,
   which is not a step of the scale; a picture this size takes the card's 12. */
.ask-image {
  width: 96px;
  height: 96px;
  border-radius: var(--pg-radius-card);
  border: 1px solid var(--el-border-color-extra-light);
  cursor: zoom-in;
}

.ask-image.retired {
  position: relative;
}
.ask-image.retired :deep(img) {
  opacity: 0.45;
}
.ask-image.retired::after {
  content: attr(data-retired);
  position: absolute;
  left: 4px;
  bottom: 4px;
  padding: 0 6px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-bg-color);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  line-height: 1.125rem;
}

/* A file attachment in a bubble: the type icon and the name, the same small
   card it was in the input (board 21: 28 high, radius 8, the page's own
   white on the bubble's fill). It opens the file as a preview tab in the
   dock's browser area. */
.ask-file {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 28px;
  box-sizing: border-box;
  padding: 0 10px 0 8px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  color: var(--el-text-color-primary);
  cursor: pointer;

  &:hover {
    border-color: var(--el-border-color);
  }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: 2px;
  }
}

.ask-file-icon {
  width: 16px;
  height: 16px;
  flex: none;
}

.ask-file-name {
  max-width: 180px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Board 20. A message's row — its time and four 28 × 28 buttons — shows
   while the message is pointed at or holds focus; on a touch screen, where
   nothing is pointed at, it is always there. An answer's row is the same
   buttons, then when and by which model: the newest answer's is always
   there, an earlier one's shows while it, or the work above it, is pointed
   at or focused. */
/* The row of actions under a question (board 20): 28 high, 4 below the
   bubble. Where a pointer can hover it shows on hover and focus only, so it
   floats over the sixteen below the bubble instead of holding 32 open for
   itself — on a small surface of its own, since what it floats over may be
   the first line of the answer. Out of sight it lets the pointer through. */
.ask-meta {
  position: absolute;
  top: 100%;
  right: 0;
  z-index: 2;
  isolation: isolate;
  display: flex;
  align-items: center;
  gap: 2px;
  min-height: 28px;
  /* Part of the row's own box, so the pointer can cross from the bubble. */
  padding: 4px 0 0;
  pointer-events: none;

  &::before {
    content: "";
    position: absolute;
    inset: 4px -6px 0;
    z-index: -1;
    border-radius: var(--pg-radius-control);
    background: var(--el-bg-color);
    opacity: 0;
    transition: opacity var(--pg-transition);
  }
}
/* Shown while the question is pointed at, or holds the focus: its row's own
   buttons by keyboard, or the bubble itself after a tap — which is how a
   touch screen, with no hover, asks for it (board 13 draws no row under a
   question at rest either). */
.ask:hover > .ask-meta,
.ask:focus-within > .ask-meta {
  pointer-events: auto;

  &::before {
    opacity: 1;
  }
}
.ask-bubble:focus {
  outline: none;
}
.ask-meta > *,
.ex-actions > * {
  opacity: 0;
  transition: opacity var(--pg-transition);
}
.ask:hover .ask-meta > *,
.ask:focus-within .ask-meta > *,
.ex-actions.latest > *,
.ex-actions:focus-within > *,
.ex-actions:hover > *,
.turn-answer:hover > .ex-actions > * {
  opacity: 1;
}
/* The floating question actions share the live clock's space. Fade only
   that turn's clock while its row is shown, keeping its layout and readable
   status intact. No row (for example while editing) means no clock fade. */
.turn:has(> .ask:hover > .ask-meta, > .ask:focus-within > .ask-meta) :deep(.livework-timer) {
  opacity: 0;
}
@media (prefers-reduced-motion: reduce) {
  .ask-meta::before,
  .ask-meta > * {
    transition: none;
  }
}
/* See the template: no box, only a parent for the rule above. */
.turn-answer {
  display: contents;
}
/* With no hover, an answer's actions are simply there. */
@media (hover: none) {
  .ex-actions > * {
    opacity: 1;
  }
}
/* A phone (ui-details 13): the question no wider than 300, and every action
   44 square under a finger with its icon at 18. */
@media (max-width: 600px) {
  .ask-bubble {
    max-width: min(300px, 100%);
  }

  .ex-actions {
    gap: 0;
    margin-top: 8px;
  }

  .ex-actions :deep(.pg-iconbtn),
  .ask-meta :deep(.pg-iconbtn) {
    width: 44px;
    height: 44px;
    border-radius: var(--pg-radius-card);
  }

  /* The button sets its icon's size itself, so the icon is sized here directly. */
  .ex-actions :deep(.pg-iconbtn svg),
  .ask-meta :deep(.pg-iconbtn svg) {
    width: 18px;
    height: 18px;
  }

  .ask-meta {
    gap: 0;
  }

  /* When and by which model is a line for a pointer to ask for; a phone's row is the actions (board 13). */
  .ex-meta {
    display: none;
  }
}
.ask-act,
.act {
  color: var(--el-text-color-secondary);

  &:hover {
    color: var(--el-text-color-primary);
  }

  &:disabled {
    color: var(--el-text-color-placeholder);
    cursor: default;
  }
}
/* Taking one's own room request back: a word, not an icon (going back to it
   already uses the arrow). */
.ask-recall {
  height: 28px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-secondary);
  font: inherit;
  font-size: var(--pg-font-note);
  cursor: pointer;

  &:hover {
    background: var(--el-fill-color-light);
    color: var(--el-text-color-primary);
  }
}
.ex-actions {
  display: flex;
  align-items: center;
  gap: 2px;
  min-height: 28px;
  margin: 2px 0 6px;
}
.ex-meta {
  margin-left: 8px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

/* A room request from someone else: on the left, their face beside a bubble
   of its own — the page's background instead of the tile the viewer's own
   words sit on — so whose words these are reads before what they say. */
.ask-line {
  display: flex;
  align-items: flex-start;
  justify-content: flex-end;
  gap: 8px;
  width: 100%;
}
.ask--other {
  align-items: flex-start;
}
.ask--other .ask-line {
  justify-content: flex-start;
}
.ask-face {
  flex: none;
  width: 32px;
  height: 32px;
  margin-top: 2px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
  background: var(--el-fill-color);
  color: var(--el-text-color-regular);
  font-size: 0.8125rem;
  font-weight: 600;
}
/* …the same bubble as any other member's line in the room (ui-details 29):
   the lighter fill, the face of 28 beside it, the name on the line above. */
.ask--other .ask-line {
  gap: 10px;
}
.ask--other .ask-face {
  width: 28px;
  height: 28px;
  margin-top: 20px;
  font-size: var(--pg-font-note);
}
.ask--other .ask-bubble {
  position: relative;
  margin-top: 20px;
  background: var(--el-fill-color-lighter);
}
.ask--other .ask-author {
  position: absolute;
  left: 0;
  bottom: 100%;
  margin: 0 0 2px;
  white-space: nowrap;
  line-height: 1.125rem;
  font-weight: 500;
  color: var(--el-text-color-regular);
}
.ask--other .ask-meta {
  right: auto;
  left: 0;
  padding-left: 38px;

  &::before {
    left: 32px;
  }
}
/* Your own words in a room need no "you" over them: they are at the right. */
.ask:not(.ask--other) .ask-author {
  display: none;
}
.room-own-byline {
  margin: 20px 0 0;
}

/* A pill rather than a bare line: this is the only thing on screen during the gap
   before the first token, and a floating grey sentence in the middle of the
   transcript reads as an answer that failed to render. */
.waiting {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  margin: 10px 0;
  padding: 5px 12px;
  border-radius: var(--pg-radius-full);
  background: var(--el-fill-color-lighter);
  font-size: 0.75rem;
  color: var(--el-text-color-secondary);
}

.shell:is(.browser-immersive, .workflow-workspace) {
  > .main.floating-chat {
    .conversation { padding: 14px 18px 10px; }
  }
}

/* The empty page (board 09): the welcome sits in the middle of the column with
   the composer under it, so the conversation gives up the height it would
   otherwise take. */
.chat.welcome .conversation {
  flex: none;
  overflow: visible;
  padding-bottom: 20px;
}
</style>
