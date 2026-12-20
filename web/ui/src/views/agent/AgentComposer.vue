<script setup lang="ts">
import { computed } from "vue";
import { vTip } from "@/components/base/tip";
import { todoTiming } from "@/agent/todoTiming";
import AssistantWorkflowActions from "@/components/assistant/AssistantWorkflowActions.vue";
import ApprovalBar from "@/components/ApprovalBar.vue";
import KeptRequests from "@/components/web-services/KeptRequests.vue";
import UserInputBar from "@/components/UserInputBar.vue";
import ConversationInbox from "@/components/ConversationInbox.vue";
import TodoBar from "@/components/TodoBar.vue";
import SlashCommandMenu from "@/components/SlashCommandMenu.vue";
import AssistantApprovals from "@/components/AssistantApprovals.vue";
import AssistantDriverBar from "@/components/assistant/AssistantDriverBar.vue";
import { isDelegatedEmbed } from "@/api/delegated";
import StudioToolPolicyNotice from "@/components/StudioToolPolicyNotice.vue";
import ComputerPicker from "@/views/agent/ComputerPicker.vue";
import ComposerInputCard from "@/views/agent/ComposerInputCard.vue";
import ModelMissingBar from "@/components/ModelMissingBar.vue";
import NotifyOffer from "@/components/NotifyOffer.vue";
import ReturnRecap from "@/components/ReturnRecap.vue";
import GoalBar from "@/components/GoalBar.vue";
import GoalDialog from "@/components/GoalDialog.vue";
import ContextWarnLine from "@/components/ContextWarnLine.vue";
import SideQuestionPanel from "@/components/SideQuestionPanel.vue";
import { useAgentPageContext } from "@/agent/page/context";
import { queueOutsideConversation } from "@/agent/conversationInbox";

// The composer column: the question and confirmation cards, the assistant's bars, the task
// strip and inbox, the room's lend and forward lines, the input card and the hint under it.
const {
  studioAgentId, isStudio, stream, t, locale, sessions, studioToolPending, studioConfigurationError,
  studioConfigurationSyncing, cwd, current, roomMe, currentRoomBrief, roomRole, roomViewer, roomWaiting,
  studioEntryLoading, inboxChanges, inboxErrors, sending, openAttachmentPreview, selectActiveSheet, todoState,
  todos, busy, toggleLentView, decideLent, openRoomAgent, contextReading, ctxHigh, loadMcpMethods,
  refreshStudioConfiguration, mcpMethods, mcpCatalogState, tokenPickerQuery, tokenPickerInput,
  tokenPickerFocused, tokenPickerComposing, suggestionPopover, suggestionMenuId, selectedSuggestionId,
  suggestionPopupStyle, roomForwarded, roomLendable, roomLendOn, roomLendOffered, lentOpen, lentText,
  lentDeciding, roomHint, suggestionItems, suggestionMenuVisible, suggestionHighlight, mcpPickerActive, emptySuggestionMessage,
  selectedSuggestionOption, highlightSuggestion, completeSuggestion, onTokenPickerBlur, startNewSession,
  assistantLayout, assistantModeAvailable, assistantPeek, peekRef, peekAssistantSession, changeInbox, userInputPending, userInputErrors, answerUserInput,
  decide, updateGateClock, onTokenPickerKeydown, approvalBar, assistantApprovals, userInputBar, questionShown, approvalShown,
  composerHint, exchanges, workflowActionsForTurn, onApprovalClosed, focusComposer, compacting, compactSession, timeline, phone,
  sideQuestionOpen, sideQuestionPanel, sideQuestionAvailable,
  goal, goalAvailable, goalDialogOpen, goalDraft, goalBusy, submitGoal, openGoalDialog, goalAct,
  modelUnconnected, isAdmin, computer, dive
} = useAgentPageContext();
// Bound by ref="..." in the template, which the type checker does not count as a use.
void [tokenPickerInput, suggestionPopover, approvalBar, assistantApprovals, userInputBar, sideQuestionPanel];
// With a session open at the right of the assistant window there are two
// boxes on screen, and the larger one is the assistant's: a message typed
// there by habit went to the assistant, which handed it to a new session
// (walk of 2026-11-15, row 7). The line under this box says whose it is.
const hintLine = computed(() => (assistantLayout.value && assistantPeek.value
  ? `${t("assistantMode.hintToAssistant")} · ${composerHint.value}` : composerHint.value));

const workflowActions = computed(() => {
  const sid = current.value;
  if (!sid || assistantLayout.value || isDelegatedEmbed || roomViewer.value || stream.switching.value || stream.displaySessionId.value !== sid) return [];
  const idle = !busy.value && !stream.pendingUser.value.length && !approvalShown.value && !questionShown.value;
  return workflowActionsForTurn(sid, idle ? exchanges.value[exchanges.value.length - 1]?.user?.runId : undefined);
});
// What the task bar counts from: the plan's question, and its last write (board 03).
const todoTimes = computed(() => todoTiming(timeline.value, todoState.value.current));
// The list above the box leaves out what the conversation already shows: the
// question just sent, drawn before the server had it, and the server's copy.
const queueItems = computed(() => queueOutsideConversation(stream.inbox.value, stream.messages.value, stream.pendingUser.value));
</script>

<template>
  <!-- Phone-wide (board 13) a confirmation is a sheet at the foot of the
       window: it takes the column to itself until it is answered. -->
  <!-- A phone shows a confirmation as a sheet over the composer (board 13)
       only to whoever decides it: in a group chat, a member waiting on
       someone else's decision keeps their composer and can go on talking. -->
  <div class="compose-col" :class="{ 'sheet-up': phone && approvalShown && !roomWaiting, 'dive-active': dive.active.value }">
  <!-- In the assistant conversation, the approvals and questions of its
       work items, answered here without opening them. -->
  <!-- A session the assistant handed work to: who follows it, and the
       assistant's follow-ups waiting for the user (step three). -->
  <AssistantDriverBar v-if="isStudio && assistantModeAvailable && !isDelegatedEmbed && !assistantLayout && current" :agent-id="studioAgentId" :enabled="!studioEntryLoading" :session-id="current" />
  <AssistantApprovals v-if="isStudio && assistantModeAvailable && !isDelegatedEmbed" ref="assistantApprovals" :agent-id="studioAgentId" :enabled="!studioEntryLoading"
    :current-session="current" :current-busy="busy" :sessions="sessions" :peek-session="peekRef?.decisionSession" @open="peekAssistantSession" />
  <!-- Auxiliary work stays in a bounded stack. The input is its own
       sibling, so a long plan or queue never covers or scrolls it away. -->
  <div class="compose-support" data-testid="composer-support">
  <!-- Once, coming back: what the conversation did while nobody was watching (parity 1.6). -->
  <ReturnRecap :recap="!stream.switching.value && stream.displaySessionId.value === current ? stream.recap.value : null" :session-id="current" :busy="busy" @closed="onApprovalClosed" />
  <!-- The conversation's goal (parity 8): its state, and pause, go on, change, stop. -->
  <GoalBar v-if="goal && !stream.switching.value && stream.displaySessionId.value === current" :goal="goal" :can-act="goalAvailable" :busy="goalBusy"
    @pause="goalAct('pause')" @resume="goalAct('resume')" @edit="openGoalDialog()" @clear="goalAct('clear')" />
  <GoalDialog v-model="goalDialogOpen" :goal="goal" :draft="goalDraft" :busy="goalBusy" :submit="submitGoal" />
  <!-- Once: after the first long run that ended while the user was away (ui-details 42). -->
  <NotifyOffer :session-id="current" @answered="focusComposer()" />
  <StudioToolPolicyNotice v-if="isStudio && current && !studioEntryLoading" :pending="studioToolPending" :error="studioConfigurationError" :syncing="studioConfigurationSyncing" @retry="refreshStudioConfiguration()" @inspect="selectActiveSheet('skills')" />
  <TodoBar v-if="todos" :key="todoState.currentUserId" :todos="todos" :busy="busy" :started-at="todoTimes.startedAt" :written-at="todoTimes.writtenAt" data-testid="current-task-todo" :data-user-id="todoState.currentUserId" />
  <ConversationInbox
    v-if="!isDelegatedEmbed && !stream.switching.value"
    :items="queueItems"
    :working="busy"
    :me="roomMe"
    :room-role="roomRole"
    :disabled="sending"
    :changing="inboxChanges"
    :errors="inboxErrors"
    @steer="item => changeInbox(item, 'steer')"
    @edit="(item, text, parts, layout) => changeInbox(item, 'edit', text, parts, layout)"
    @open-file="openAttachmentPreview"
    @withdraw="item => changeInbox(item, 'withdraw')"
  />
  </div>
  <Teleport to="body">
    <Transition name="composer-menu">
    <div v-if="!dive.active.value && suggestionMenuVisible" ref="suggestionPopover" class="composer-command-popover" :class="{ 'with-token-search': tokenPickerQuery !== null }" :style="suggestionPopupStyle">
      <div v-if="tokenPickerQuery !== null" class="composer-token-search">
        <input ref="tokenPickerInput" v-model="tokenPickerQuery" data-testid="composer-token-search" :placeholder="t('agentView.commands.searchTokens')" :aria-label="t('agentView.commands.searchTokens')" aria-autocomplete="list" :aria-controls="suggestionItems.length ? suggestionMenuId : undefined" :aria-activedescendant="selectedSuggestionOption" @focus="tokenPickerFocused = true" @blur="onTokenPickerBlur" @keydown="onTokenPickerKeydown" @compositionstart="tokenPickerComposing = true" @compositionend="tokenPickerComposing = false" />
      </div>
      <SlashCommandMenu :id="suggestionMenuId" :items="suggestionItems" :query="suggestionHighlight" :context-percent="contextReading.percent" :selected-id="selectedSuggestionId" data-testid="composer-command-menu" @pick="completeSuggestion" @highlight="highlightSuggestion" />
      <div v-if="tokenPickerQuery !== null && !suggestionItems.length" class="composer-token-empty" role="status">
        {{ emptySuggestionMessage }}
        <button v-if="mcpPickerActive && (mcpCatalogState === 'failed' || mcpCatalogState === 'ready' && !mcpMethods.length)" type="button" @mousedown.prevent @click="loadMcpMethods">{{ t('common.retry') }}</button>
      </div>
    </div>
    </Transition>
  </Teleport>

  <!-- Context warning lives above the composer rather than in the topbar:
       "should I still send this" is decided here, so the warning is too.
       Non-dismissible while it applies: forgetting it is how a turn dies. -->
  <ContextWarnLine v-if="ctxHigh" class="ctx-warn" :percent="contextReading.percent" :busy="busy" :compacting="compacting" @compact="compactSession()" @new-session="startNewSession" />

  <!-- Drop targets the card, not the textarea: a file dragged anywhere
       over the composer lands as a chip. dragover must be prevented for
       drop to fire at all. -->
  <!-- In a room that keeps chat among members, say where this draft
       goes before it is sent: the room, or the Agent. -->
  <div v-if="currentRoomBrief && stream.lentWaits.value.length" class="room-lent" data-testid="room-lent">
    <div v-for="w in stream.lentWaits.value" :key="w.id" class="room-lent-item" :class="{ mine: w.lender === roomMe }">
      <template v-if="w.lender === roomMe">
        <span>{{ t('rooms.lentMine', { server: w.server, tool: w.tool }) }}</span>
        <button type="button" class="link" data-testid="room-lent-view" @click="toggleLentView(w.id)">{{ lentOpen[w.id] ? t('rooms.lentHide') : t('rooms.lentView') }}</button>
        <button type="button" class="link" :disabled="!!lentDeciding" data-testid="room-lent-share" @click="decideLent(w.id, true)">{{ t('rooms.lentShare') }}</button>
        <button type="button" class="link danger" :disabled="!!lentDeciding" data-testid="room-lent-withhold" @click="decideLent(w.id, false)">{{ t('rooms.lentWithhold') }}</button>
        <pre v-if="lentOpen[w.id]" class="room-lent-text" data-testid="room-lent-text">{{ lentText[w.id] }}</pre>
      </template>
      <span v-else>{{ t('rooms.lentOthers', { lender: w.lender, server: w.server }) }}</span>
    </div>
  </div>
  <label v-if="roomLendOffered" class="room-lend" v-tip="t('rooms.lendHint')" data-testid="room-lend">
    <input v-model="roomLendOn" type="checkbox" />
    {{ t('rooms.lendToggle', { servers: roomLendable.join(locale.startsWith('zh') || locale === 'ja' ? '、' : ', ') }) }}
  </label>
  <div v-if="roomHint" class="room-dest" :class="{ agent: roomHint.agent }" role="status" data-testid="room-destination">{{ roomHint.text }}</div>
  <div v-else-if="roomForwarded" class="room-dest agent" role="status" data-testid="room-forwarded">
    {{ t('rooms.forwardedTo', { agent: roomForwarded.name }) }}
    <button type="button" class="link" data-testid="room-forwarded-open" @click="openRoomAgent(roomForwarded)">{{ t('rooms.forwardOpen', { agent: roomForwarded.name }) }}</button>
  </div>
  <!-- A question on the side (parity 4): answered here, kept out of the
       conversation, gone when closed. Above a waiting card, so the card
       stays next to the input. -->
  <SideQuestionPanel v-if="sideQuestionOpen && sideQuestionAvailable && current" :key="current" ref="sideQuestionPanel" v-model="sideQuestionOpen" :session-id="current" />
  <!-- A question or a card waiting for the user sits right above the input,
       and right before it in the element order (ui-details 45): Shift+Tab
       from the input is the card, with nothing in between — not the task
       bar, the inbox or a warning. -->
  <AssistantWorkflowActions v-if="workflowActions.length" :agent-id="studioAgentId" :actions="workflowActions" />
  <UserInputBar v-if="questionShown" ref="userInputBar"
    :key="current!" :requests="stream.live.value.pending_user_inputs" :pending="userInputPending" :errors="userInputErrors"
    @answer="answerUserInput" @skip="answerUserInput" />
  <!-- What the Agent asked for while its owner was away waits here when they are back (board 54, 60（二）H). -->
  <KeptRequests v-if="current && !approvalShown && !questionShown && !roomViewer && !currentRoomBrief && !assistantLayout && !isDelegatedEmbed" :session-id="current" />
  <ApprovalBar v-if="approvalShown"
    ref="approvalBar" :key="current!" keyboard :cwd="cwd" :gates="stream.live.value.pending_gates" :waiting-for="roomWaiting" :no-remember="!!currentRoomBrief" @decide="decide"
    @freeze="id => updateGateClock(id, true)" @thaw="id => updateGateClock(id, false)" @closed="onApprovalClosed" />
  <!-- No model connected yet (board 65): said right above the box, whose
       send is off; the way to the Models page is the stop before it. -->
  <ModelMissingBar v-if="modelUnconnected && !studioEntryLoading" :admin="isAdmin && !isDelegatedEmbed" />
  <ComputerPicker v-if="computer.enabled.value || computer.state.value || dive.active.value" />
  <!-- Keep the normal editor and its draft alive in the original chat.
       Dive submits isolated text, never the composer's draft or attachments. -->
  <ComposerInputCard v-show="!dive.active.value" />
    <!-- The keys, under the box rather than in it (board 05): the
         placeholder says who the message goes to and nothing else. -->
    <p v-if="!dive.active.value && !roomViewer && !studioEntryLoading" class="composer-hint" data-testid="composer-hint">{{ hintLine }}</p>
  </div>
</template>

<style scoped lang="scss">
/* Where the draft goes in a room that keeps chat among members. */
.room-dest {
  margin: 0 0 4px;
  padding: 0 4px;
  font-size: 0.75rem;
  color: var(--el-text-color-secondary);
}
.room-dest.agent {
  color: var(--pg-accent-text);
}
.room-lent {
  margin: 0 0 6px;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.room-lent-item {
  padding: 6px 10px;
  border: 1px dashed var(--el-border-color);
  border-radius: var(--pg-radius-control);
  font-size: 0.75rem;
  color: var(--el-text-color-secondary);
}
.room-lent-item.mine {
  border-color: var(--el-color-warning-light-5);
  color: var(--el-text-color-regular);
}
.room-lent-item .link {
  margin-left: 8px;
  padding: 0;
  border: 0;
  background: transparent;
  font: inherit;
  color: var(--pg-accent-text);
  cursor: pointer;
}
.room-lent-item .link.danger {
  color: var(--pg-danger-text);
}
.room-lent-text {
  margin: 6px 0 0;
  max-height: 240px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-word;
  font-size: 0.75rem;
}
.room-lend {
  display: flex;
  align-items: center;
  gap: 6px;
  margin: 0 0 4px;
  padding: 0 4px;
  font-size: 0.75rem;
  color: var(--el-text-color-regular);
  cursor: pointer;
}
.room-dest .link {
  margin-left: 8px;
  padding: 0;
  border: 0;
  background: transparent;
  font: inherit;
  color: var(--pg-accent-text);
  text-decoration: underline;
  cursor: pointer;
}

/* Everything in this column is capped at the composer's measure and centred on
   the transcript: the card is 48 wider than the text, and
   its own padding puts what is typed in it back on the text's edge (board 04).
   The padding is the column's outer margin: children are width:100%, so an
   inset on them instead would overflow by its own width in the half-width
   browser layout — margin on the container, never on the children. */
.compose-col {
  display: flex;
  flex: 0 1 auto;
  flex-direction: column;
  align-items: center;
  min-width: 0;
  min-height: 0;
  // The cap is for what is stacked above the hint line (a question, a
  // confirmation, the task strip, the card); the line itself is allowed on
  // top of it. Counted inside the cap, it pushed itself out of the window
  // whenever a four-option question was up at 900 high.
  max-height: calc(68% + 28px);
  box-sizing: border-box;
  padding: 0 25px;
  // Eight between what is stacked here (board 03: the task bar sits eight
  // above the input card).
  gap: 8px;

  > * {
    width: 100%;
    max-width: var(--pg-measure-wide);
    box-sizing: border-box;
  }

  // The support stack's padding lies outside the measure.
  > .compose-support {
    width: calc(100% + 4px);
    max-width: calc(var(--pg-measure-wide) + 4px);
  }
}

// A single in-flow workspace in place of the timeline and standard editor.
// The same panel stays anchored when the empty chat receives its first turn.
.chat > .compose-col.dive-active {
  flex: 1 1 auto;
  max-height: 100%;
  padding: 0;
  gap: 0;
}
.chat > .compose-col.dive-active > .computer-bar {
  max-width: none;
  min-height: 0;
}

/* The empty page (board 09): everything sits in the text's own column,
   including the input card, until there is a conversation to continue. */
.chat.welcome > .compose-col > * {
  max-width: var(--pg-measure);
}

.chat.welcome > .compose-col > .compose-support {
  max-width: calc(var(--pg-measure) + 4px);
}

.compose-support {
  display: flex;
  flex: 0 1 auto;
  flex-direction: column;
  min-height: 0;
  max-height: min(34dvh, 300px);
  gap: 8px;
  // Two of padding so a focus ring inside is not cut by the scroll box, taken
  // back by the margin: what is stacked here keeps the input card's own edges
  // and the column's own spacing (board 03 draws the task bar exactly as wide
  // as the card). No reserved scrollbar gutter for the same reason — the
  // stack scrolls only when the window is too short for it.
  margin: -2px;
  padding: 2px;
  overflow-y: auto;
  overscroll-behavior: contain;
  // A tiny floating chat can exhaust both child minima. This outer scroll is
  // the fallback that keeps every control reachable without overlapping input.
  &:empty { display: none; }
  // Six rows of 36 before the list scrolls (board 03 draws four, all in view);
  // less in a short window, so the stack still fits its own cap.
  > .todo-bar { flex: 0 0 auto; width: 100%; margin: 0; --todo-list-max-height: min(24dvh, 216px); }
  > .conversation-inbox { flex: 1 1 auto; width: 100%; margin: 0; }
}
// With messages waiting, the stack keeps one line in a short window (a 1440
// window at 200% zoom is 450 high): without a floor a confirmation took all
// the room and drew over 立即引导 / 编辑 / 撤回. A waiting message's buttons
// scroll into this line when they take focus; the card gives up the rest.
.compose-support:has(> .conversation-inbox) { min-height: 3.25rem; }
// In a window that short the conversation above gives up its share first: the
// card, the waiting messages and the input card all stay whole, and the
// conversation keeps the line that says what it waits for.
@media (max-height: 560px) {
  .compose-col { max-height: calc(100% - 48px); }
}
.compose-col > .ctx-warn { flex: 0 0 auto; margin: 0; }

/* A question taller than what is left gives up its own height — its options
   scroll inside it — before the input card is pushed out of the window. At
   800 high a four-option question used to hide the send button. The
   confirmation card does the same from its own rules (ApprovalBar). */
.compose-col > .user-input-bar { flex-shrink: 1; min-height: 180px; }

.composer-command-popover { position: fixed; z-index: 2100; min-width: 0; }
/* The menu over the box arrives as menus do (ui-details 33), on the fast
   step: it fades in rising the 4px a small thing moves — it is as wide as the
   box, so it does not grow from a corner as a narrow menu does — and leaves
   by fading. Typing on only narrows the list; it does not arrive again. */
.composer-menu-enter-active { transition: opacity var(--pg-dur-fast) var(--pg-ease), translate var(--pg-dur-fast) var(--pg-ease); }
.composer-menu-leave-active { pointer-events: none; transition: opacity var(--pg-dur-fast) var(--pg-ease); }
.composer-menu-enter-from { opacity: 0; translate: 0 4px; }
.composer-menu-leave-to { opacity: 0; }

.composer-token-search { padding: 10px 12px; border: 1px solid var(--el-border-color-lighter); border-bottom: 0; border-radius: var(--pg-radius-bubble) var(--pg-radius-bubble) 0 0; background: var(--el-bg-color-overlay); }
.composer-token-search input { width: 100%; box-sizing: border-box; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-control); padding: 7px 9px; background: var(--el-bg-color); color: var(--el-text-color-primary); font: inherit; font-size: 0.875rem; }
.composer-token-search input::placeholder { color: var(--el-text-color-placeholder); }
.with-token-search :deep(.slash-command-menu) { border-top: 0; border-top-left-radius: 0; border-top-right-radius: 0; max-height: min(360px, 45dvh, calc(var(--composer-menu-height, 360px) - 60px)); }
.composer-token-empty { padding: 10px 12px; border: 1px solid var(--el-border-color-lighter); border-radius: 0 0 var(--pg-radius-bubble) var(--pg-radius-bubble); background: var(--el-bg-color-overlay); color: var(--el-text-color-secondary); font-size: 0.75rem; }
@media (max-width: 480px) { .composer-token-search { border-radius: var(--pg-radius-bubble) var(--pg-radius-bubble) 0 0; } .composer-token-search input { font-size: 1rem; } }

/* One line under the box, eight below it and fourteen above the window's
   edge (board 00): what the keys do. 12/18, secondary. */
.composer-hint {
  flex: 0 0 auto;
  margin: 0 0 14px;
  padding: 0 16px;
  font-size: 0.75rem;
  line-height: 1.125rem;
  color: var(--el-text-color-secondary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* Phone-wide (board 13): twelve from the window's sides, fourteen from its
   foot; no key hints — there are no keys. */
@media (max-width: 599px) {
  .chat > .compose-col {
    padding: 8px 12px 14px;
  }

  .composer-hint {
    display: none;
  }

  /* A confirmation waiting: the sheet alone, edge to edge (GateCard draws it). */
  .chat > .compose-col.sheet-up {
    padding: 0;
  }

  /* The box's measure keeps twelve from the window's sides here; the sheet
     is not the box and takes the whole width. */
  .chat > .compose-col.sheet-up > .approval-bar {
    max-width: none;
  }

  .compose-col.sheet-up > :not(.approval-bar):not(.computer-bar.live) {
    display: none;
  }
}

/* A short window (450 high, a 1440 window at 200% zoom) keeps four of the
   fourteen under the line, so the line itself stays in the window. */
@media (max-height: 560px) {
  .composer-hint { margin-bottom: 4px; }
}

.shell:is(.browser-immersive, .workflow-workspace) {
  > .main.floating-chat {
    .compose-support { max-height: min(28dvh, 240px); }
    .compose-support > .todo-bar { --todo-list-max-height: min(10dvh, 64px); }
    .compose-support:has(.conversation-inbox) > .todo-bar { --todo-list-max-height: 48px; }
    .ctx-warn { margin: 0; }
  }
}
</style>
