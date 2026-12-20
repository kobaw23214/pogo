<script setup lang="ts">
import { computed, nextTick, ref } from "vue";
import { useResizeObserver } from "@vueuse/core";
import { vTip } from "@/components/base/tip";
import { vToolbar } from "@/a11y/toolbar";
import { usePopoverFocus } from "@/a11y/popoverFocus";
import { shortcutText } from "@/agent/keyboardShortcuts";
import { allowRulesMounted, openAllowRules } from "@/agent/allowRules";
import { ChatQuestion, ChevronRight, Clock, Compass, ComposerLayout, FolderOpened, Grid, Send as SendIcon, Stop, Terminal } from "@/components/icons/lineIcons";
import { Icon } from "@iconify/vue/offline";
import ComposerAttachMenu from "@/components/ComposerAttachMenu.vue";
import type { PgMenuEntry } from "@/components/base";
import DocumentsIcon from "@/components/DocumentsIcon.vue";
import AskTreeNode from "@/components/AskTreeNode.vue";
import ContextMeter from "@/components/ContextMeter.vue";
import { contextUsageWindow } from "@/agent/contextUsage";
import ModelPicker from "@/components/ModelPicker.vue";
import PolicyPicker from "@/components/PolicyPicker.vue";
import { fileIcon } from "@/components/fileIcons";
import { isDelegatedEmbed } from "@/api/delegated";
import { useAgentPageContext } from "@/agent/page/context";
import type { ConversationPolicyMode } from "@/api/types";

// The row along the bottom of the input card (board 05): on the left 添加 (board
// 21's menu: files, a folder — and where references go), the model, when to ask, and the context in
// use; on the right whatever is running in the background (only while there is
// some), the conversation's files (only once there are some), and send — which
// is stop while a run is in flight, with 追发 beside it when there is text to add.
// Its keys (one stop, ← → inside) are v-toolbar's, the a11y lane's.
//
// Phone-wide (board 13) the card is one row: this row keeps only add and
// send, either side of the text, and the model and when-to-ask are rows of
// the add menu (`compact`, decided by the card).
const props = defineProps<{ compact?: boolean }>();
const {
  isStudio, stream, t, canUse, studioCapabilities, studioCapabilitiesError,
  studioModelSyncing, studioModelDeferred, pickerModels, studioModelTip, current, studioEntryLoading, input,
  sending, composerLayout, attachInput, folderInput, attachments, sendableAttachments, busy, policy, gated,
  loadStudioCapabilities, composerComposing, composerToken, composerSkills, composerMcps, composerShortcuts,
  composerOffices, skillInvocation, mcpInvocation, composerInvocationError, composerInvocationWaiting,
  composerWaitingMessage, send, pickAttach, attachFiles, attachAccept, attachFilesDescription, onFolderPicked, compacting,
  compactSession, pickPolicy, switchModel, stop, elementPicks, toggleComposerLayout, studioAgentId,
  currentRoomBrief, personalAssistant, selectActiveSheet, backgroundCount, openTaskCommands,
  openScheduleCenter, attachPop, sessionAttachments, sessionTree, openAttachmentPreview,
  workspaceFileUrl, starterCards, canEditStarters, openStarterCards, sideQuestionAvailable, sideQuestionEmpty, openSideQuestion,
  goal, goalAvailable, goalMenuDisabled, openGoalDialog, drafting, modelInEffect: currentModel, modelUnconnected
} = useAgentPageContext();
// The session's files: opened from the keyboard, focus goes in and comes back (a11y/popoverFocus.ts).
usePopoverFocus(attachPop, ".attach-pop");
// Bound by ref="..." in the template, which the type checker does not count as a use.
void [folderInput];

// The keys, from the one list of shortcuts (board 24), shown in the buttons' tips.
const sendKeys = shortcutText("send");
const stopKeys = shortcutText("stop");

// Something to send: text, a pick, a file, a token.
const hasDraft = computed(() => !!input.value.trim() || elementPicks.value.length > 0 || sendableAttachments.value.length > 0
  || composerShortcuts.value.length > 0 || composerSkills.value.length > 0 || composerMcps.value.length > 0 || composerOffices.value.length > 0);
// Files the browser is still preparing (an image being scaled down): they are
// not in the message yet, so sending waits for them and the row says so
// (ui-details 21).
const preparing = computed(() => attachments.value.filter((a) => a.status === "uploading").length);
// The wide row keeps this beside send; the compact card keeps it in +.
const layoutLocked = computed(() => composerComposing.value || composerToken.value?.kind === "command" || composerToken.value?.kind === "report");
const layoutTip = computed(() => t(composerLayout.value === "inline" ? "agentView.composer.refsTopDesc" : "agentView.composer.refsInlineDesc"));
// The model in effect (useModelConnection), and whether it can be changed
// now: for the picker, and for the add menu's rows when the picker is not drawn.
const modelLocked = computed(() => {
  if (busy.value || compacting.value || !canUse("model_selection")) return true;
  // The embedded page's host makes the conversation and takes no model for it.
  if (drafting.value) return isDelegatedEmbed || pickerModels.value.filter((m) => m.configured).length < 2;
  return studioModelSyncing.value || !current.value || (isStudio && (!studioCapabilities.value || pickerModels.value.length < 2));
});
const layoutExtras = computed<PgMenuEntry[]>(() => !props.compact || isDelegatedEmbed ? [] : [{
  key: "layout",
  label: t("agentView.composer.refsInline"),
  description: layoutTip.value,
  checked: composerLayout.value === "inline",
  icon: ComposerLayout,
  disabled: layoutLocked.value,
}]);
function onLayoutToggle(event: MouseEvent) {
  const button = event.currentTarget as HTMLButtonElement;
  const holdingFocus = document.activeElement === button;
  toggleComposerLayout();
  // Switching presentation focuses the new editor. A keyboard user in the
  // toolbar stays on this toggle so the next arrow still moves along the row.
  if (holdingFocus) void nextTick(() => button.focus());
}
// Phone-wide: the two choices the row has no room for, each a group of rows
// with the current one ticked.
const POLICY_MODES: readonly ConversationPolicyMode[] = ["plan", "strict", "standard", "auto"];
const choiceExtras = computed<PgMenuEntry[]>(() => {
  if (!props.compact) return [];
  const rows: PgMenuEntry[] = [];
  // Before a conversation exists the list of models is not known yet; the one
  // in effect is still said, as the wide row's button says it.
  const listed = pickerModels.value.map((m) => ({ id: m.id, usable: m.configured }));
  const shown = listed.length ? listed : currentModel.value ? [{ id: currentModel.value, usable: false }] : [];
  if (shown.length) {
    rows.push({ heading: t("modelPicker.menuLabel") });
    for (const m of shown) rows.push({ key: `model:${m.id}`, label: m.id, checked: m.id === currentModel.value, disabled: modelLocked.value || !m.usable });
  }
  if (!isDelegatedEmbed && !personalAssistant.value) {
    if (rows.length) rows.push({ separator: true });
    rows.push({ heading: t("policyPicker.menuTitle") });
    for (const mode of POLICY_MODES) rows.push({ key: `policy:${mode}`, label: t(`policyPicker.modes.${mode}.label`), checked: policy.value.mode === mode });
    // The saved command rules, as the wide row's level menu offers them (core-permissions).
    if (allowRulesMounted.value > 0) rows.push({ separator: true }, { key: "rules", label: t("allowRules.manage") });
  }
  return rows;
});
// The shortcut cards (detail 45): a row here, beside the other ways of adding
// to a message, where the tab at the column's edge used to be. It opens the
// cards' panel, whose last row saves what is in the box as a card. Offered
// while there are cards to pick, or to whoever may make them.
const starterExtras = computed<PgMenuEntry[]>(() => isDelegatedEmbed || (!starterCards.value.length && !canEditStarters.value) ? [] : [{
  key: "starters",
  label: t("starterCards.shortcuts"),
  description: t(starterCards.value.length ? "starterCards.pickHint" : "starterCards.saveDraft"),
  icon: Grid,
}]);
// The side question (parity 4): beside the shortcut cards, the other row
// here that is not a way of adding to the message. Its key is in the row.
const sideExtras = computed<PgMenuEntry[]>(() => !sideQuestionAvailable.value ? [] : [{
  key: "sideQuestion",
  label: t("sideQuestion.menu"),
  description: t(sideQuestionEmpty.value ? "sideQuestion.menuEmpty" : "sideQuestion.menuDescription"),
  icon: ChatQuestion,
  hint: shortcutText("sideQuestion"),
  disabled: sideQuestionEmpty.value,
}]);
// A goal (parity 8): set one — the message box's words start the dialog —
// or change the one there is. Setting one waits for the round that is going.
const goalExtras = computed<PgMenuEntry[]>(() => {
  if (!goalAvailable.value) return [];
  const g = goal.value;
  const shown = g ? [...g.condition].slice(0, 40).join("") + ([...g.condition].length > 40 ? "…" : "") : "";
  return [{
    key: "goal",
    label: t(g ? "goal.menuEdit" : "goal.menuSet"),
    description: g ? t("goal.menuEditDesc", { condition: shown }) : t(goalMenuDisabled.value ? "goal.busy" : "goal.menuSetDesc"),
    icon: Compass,
    disabled: goalMenuDisabled.value,
  }];
});
const addExtras = computed<PgMenuEntry[]>(() => {
  const first = [...starterExtras.value, ...sideExtras.value, ...goalExtras.value, ...layoutExtras.value], rest = choiceExtras.value;
  if (isStudio && studioAgentId && !isDelegatedEmbed && canUse("schedules")) {
    first.push({ key: "automations", label: t("tasks.automations"), icon: Clock });
  }
  return first.length && rest.length ? [...first, { separator: true }, ...rest] : [...first, ...rest];
});
function onAddExtra(key: string) {
  if (key === "starters") void openStarterCards();
  else if (key === "sideQuestion") void openSideQuestion();
  else if (key === "automations") openScheduleCenter();
  else if (key === "goal") openGoalDialog();
  else if (key === "layout") toggleComposerLayout();
  else if (key.startsWith("model:")) void switchModel(key.slice(6));
  else if (key.startsWith("policy:")) void pickPolicy(key.slice(7) as ConversationPolicyMode);
  else if (key === "rules") openAllowRules();
}
const sendDisabled = computed(() => studioEntryLoading.value || stream.switching.value || sending.value || preparing.value > 0 || !!composerInvocationError.value
  || composerInvocationWaiting.value || (isDelegatedEmbed && (busy.value || gated.value || !canUse("conversation"))) || !hasDraft.value
  || modelUnconnected.value);
// Off because no model is connected: the button's name says so (board 65).
const sendLabel = computed(() => modelUnconnected.value ? t("modelMissing.sendOff") : t("common.send"));
// While a run is in flight, text can still go: it joins the run (the inbox).
const followUp = computed(() => busy.value && !isDelegatedEmbed && !skillInvocation.value && !mcpInvocation.value && hasDraft.value);
// The note beside 追发 is shown whole or not at all (board 44: nothing cut in
// the middle of a word). It keeps its place in the row while hidden, so
// hiding it moves nothing and the measure does not flip back and forth.
const followNote = ref<HTMLElement | null>(null);
const noteCut = ref(false);
useResizeObserver(followNote, () => {
  const el = followNote.value;
  noteCut.value = !!el && el.scrollWidth > el.clientWidth + 1;
});
</script>

<template>
  <!-- One stop, ← → inside (ui-details 45; a11y/toolbar.ts). -->
  <div class="input-bar" :class="{ compact }" role="toolbar" :aria-label="t('a11y.composerTools')" v-toolbar>
    <!-- 添加 (boards 05 and 21): files and a folder, plus the choices that
         move into the menu on a compact card. -->
    <ComposerAttachMenu v-if="canUse('attachments') || addExtras.length" :hide-attachments="!canUse('attachments')" :extras="addExtras" :label="compact || !canUse('attachments') ? t('agentView.composer.addMore') : undefined" :files-description="attachFilesDescription" @pick="pickAttach" @extra="onAddExtra" />
    <!-- Not in the one-row card: there the add menu holds the two choices,
         and the context in use is a panel away. -->
    <template v-if="!compact">
    <ModelPicker
      :models="pickerModels"
      :current="currentModel"
      :disabled="modelLocked"
      :disabled-tip="drafting ? t('uiCoverage.app.singleModel') : isStudio ? studioModelTip : undefined"
      @change="switchModel"
    />
    <button v-if="isStudio && studioCapabilitiesError" class="studio-model-retry" v-tip="studioCapabilitiesError" @click="loadStudioCapabilities">
      {{ t('uiCoverage.app.retryModels') }}
    </button>
    <span v-if="stream.run.value.model_config_pending ?? (isStudio && studioModelDeferred)" class="studio-model-sync-note" role="status" data-testid="studio-model-deferred">{{ t('agentView.modelSync.deferred') }}</span>
    <PolicyPicker
      v-if="!isDelegatedEmbed && !personalAssistant"
      :mode="policy.mode"
      :remaining="policy.remaining_turns"
      @change="pickPolicy"
    />
    <ContextMeter
      :session-id="current"
      :used="stream.contextTokens.value"
      :estimated="stream.contextEstimated.value"
      :window="contextUsageWindow(stream.run.value)"
      :overhead="stream.overheadTokens.value"
      :overhead-breakdown="stream.overheadBreakdown.value"
      :messages="stream.messages.value"
      :results="stream.results.value"
      :context-messages="stream.contextPrompt.value?.messages"
      :latest-compaction="stream.compactions.value[stream.compactions.value.length - 1] ?? null"
      :clear-trigger="stream.clearTrigger.value"
      :usage="stream.usage.value"
      :disabled="busy || isDelegatedEmbed"
      :compacting="compacting"
      @compact="compactSession"
    />
    <!-- Typed during a run, the placeholder that said so is gone: the row says it (board 05). -->
    <span v-if="followUp" ref="followNote" class="follow-note" :class="{ cut: noteCut }" data-testid="follow-up-note">{{ t("agentView.composer.followUpNote") }}</span>
    </template>
    <div class="spacer" />
    <span v-if="preparing && !compact" class="attach-wait" role="status" data-testid="attach-wait">{{ t("attach.preparing", { n: preparing }, preparing) }}</span>
    <!-- Session activity and attachments with content to open. -->
    <div v-if="!compact" class="tool-extras">
      <button
        v-if="currentRoomBrief"
        type="button"
        class="tool-chip room-shared-chip"
        v-tip="t('roomMembers.sharedFolderHint')"
        data-testid="room-shared-folder"
        @click="selectActiveSheet('files')"
      >
        <el-icon><FolderOpened /></el-icon>
        <span class="tool-chip-label">{{ t("roomMembers.sharedFolder") }}</span>
      </button>
      <button
        v-if="!isDelegatedEmbed && backgroundCount"
        type="button"
        class="tool-chip"
        :aria-label="t('bashPanel.activeCount', { n: backgroundCount }, backgroundCount)"
        @click="openTaskCommands()"
      >
        <el-icon><Terminal /></el-icon>
        <span>{{ t("bashPanel.activeCount", { n: backgroundCount }, backgroundCount) }}</span>
      </button>
      <!-- The files sent in this conversation, once there are any. -->
      <el-popover
        v-if="sessionAttachments.length"
        v-model:visible="attachPop"
        placement="top-end"
        :width="340"
        :show-after="150"
        popper-class="attach-pop"
      >
        <template #reference>
          <button
            type="button"
            class="tool-chip"
            v-tip="t('agentView.attach.workspaceTitle')"
            :aria-label="t('agentView.attach.workspaceTitle')"
          >
            <DocumentsIcon />
            <span class="tool-chip-label">{{ t("agentView.attach.workspaceShort") }}</span>
            <span :key="sessionAttachments.length" class="tool-chip-count">{{ sessionAttachments.length }}</span>
          </button>
        </template>
        <div class="attach-pop-list">
          <p class="attach-pop-head">
            <span>{{ t("agentView.attach.workspaceTitle") }}</span>
            <span class="attach-pop-count">{{ sessionAttachments.length }}</span>
          </p>
          <!-- Folder uploads render as the folders they were: the same tree
               rows the sent bubbles use. Loose-file-only sessions keep the
               thumbnail rows below. -->
          <template v-if="sessionTree.hasDir">
            <AskTreeNode
              v-for="n in sessionTree.roots"
              :key="`${n.dir ? 'd' : 'f'}:${n.path}`"
              :node="n"
              @open="openAttachmentPreview"
            />
          </template>
          <template v-else>
            <button
              v-for="a in sessionAttachments"
              :key="a.path"
              class="attach-pop-row"
              v-tip="t('agentView.attach.open')"
              @click="openAttachmentPreview(a)"
            >
              <img v-if="a.image" class="attach-pop-thumb" :src="workspaceFileUrl(a.path)" alt="" loading="lazy" />
              <span v-else class="attach-pop-tile"><Icon class="attach-pop-kind" :icon="fileIcon(a.name)" /></span>
              <span class="attach-pop-name">{{ a.name }}</span>
              <el-icon class="attach-pop-go"><ChevronRight /></el-icon>
            </button>
          </template>
        </div>
      </el-popover>
    </div>
    <!-- The file door's input: the accept list is the server's attachment allowlist. -->
    <input
      v-if="canUse('attachments')"
      ref="attachInput"
      type="file"
      :accept="attachAccept"
      multiple
      hidden
      @change="attachFiles(($event.target as HTMLInputElement).files!); attachInput && (attachInput.value = '')"
    />
    <!-- The folder door: a separate input, because webkitdirectory makes a
         picker folder-only; set imperatively (see onMounted in the page). -->
    <input v-if="canUse('attachments')" ref="folderInput" type="file" multiple hidden @change="onFolderPicked" />
    <!-- Where cards go (top / in line with the text): left of every send
         control, so 发送 and stop stay side by side mid-run. -->
    <button
      v-if="!compact && !isDelegatedEmbed"
      type="button"
      class="tool-btn"
      data-testid="composer-layout-toggle"
      :aria-pressed="composerLayout === 'inline'"
      :aria-label="t('agentView.composer.refsInline')"
      v-tip="layoutTip"
      :disabled="layoutLocked"
      @mousedown.prevent
      @click="onLayoutToggle"
    ><ComposerLayout :width="18" :height="18" /></button>
    <!-- Mid-run, text joins the run instead of waiting for it (board 05). -->
    <button v-if="followUp" type="button" class="follow-up" :disabled="sendDisabled" v-tip="t('conversationInbox.sendTitle')" @click="send">
      <span>{{ t("conversationInbox.sendLabel") }}</span>
      <kbd v-if="!compact" aria-hidden="true">↵</kbd>
    </button>
    <button v-if="busy" type="button" class="send-btn stop" v-tip="{ text: t('agentView.composer.stop'), shortcut: stopKeys }" :aria-label="t('agentView.composer.stop')" @click="stop">
      <Stop :width="compact ? 16 : 14" :height="compact ? 16 : 14" />
    </button>
    <button
      v-else
      type="button"
      class="send-btn"
      :class="{ ready: hasDraft }"
      :disabled="sendDisabled"
      v-tip="preparing ? t('attach.preparing', { n: preparing }, preparing) : composerInvocationWaiting ? composerWaitingMessage : { text: sendLabel, shortcut: sendKeys }"
      :aria-label="sendLabel"
      @click="send"
    >
      <SendIcon :width="compact ? 20 : 18" :height="compact ? 20 : 18" />
    </button>
  </div>
</template>

<style scoped lang="scss">
@use "@/styles/conversation-composer" as composer;

.studio-model-sync-note { font-size: 0.75rem; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.studio-model-retry {
  border: 0;
  border-radius: var(--pg-radius-tag);
  padding: 6px 8px;
  background: var(--el-fill-color-light);
  color: var(--pg-danger-text);
  font: inherit;
  font-size: 0.75rem;
  cursor: pointer;

  &:focus-visible { outline: 2px solid var(--el-color-primary); }
}

/* The controls sit eight from the card's edge, closer than the text does, and
   four apart. One line, 32 high, ten under the text (board 05: the text area
   ends four below its last line and the row starts six below that); it never
   wraps. */
.input-bar {
  @include composer.input-bar;
}

.spacer {
  flex: 1;
}

/* Why send is waiting, said in the row itself (board 21). It gives way before
   any control does: one line, cut short when the card is narrow. */
.attach-wait {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  color: var(--el-text-color-secondary);
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* The attach menu's plus is the row's first icon: 18 (boards 05 and 35), and
   under the pointer it takes the same pale ground as the buttons beside it. */
.input-bar :deep(.attach-add svg) {
  width: 18px;
  height: 18px;
}

.input-bar :deep(.attach-add) {
  transition: background var(--pg-transition), color var(--pg-transition);
}

.input-bar :deep(.attach-add:hover) {
  background: var(--el-fill-color-light);
}

/* 添加: an icon with its name in the tip, like the board's "+". */
.tool-btn {
  @include composer.tool-button;
}

/* What typing during a run does, beside the controls: one line that gives way
   before any control does. */
.follow-note {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  padding-left: 4px;
  font-size: 0.75rem;
  line-height: 1.125rem;
  color: var(--el-text-color-secondary);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.follow-note.cut {
  visibility: hidden;
}

/* What runs in the background and what this conversation has sent: chips that
   exist only while there is something to count. */
.tool-extras {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;

  &:empty {
    display: none;
  }
}

.tool-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 28px;
  padding: 0 10px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-control);
  /* The card's own ground shows through. */
  background: transparent;
  color: var(--el-text-color-regular);
  font: inherit;
  font-size: 0.8125rem;
  line-height: 1.25rem;
  white-space: nowrap;
  cursor: pointer;

  > svg,
  > .el-icon {
    flex: none;
    width: 14px;
    height: 14px;
    font-size: 0.875rem;
    color: var(--el-text-color-secondary);
  }

  &:hover {
    background: var(--el-fill-color-light);
  }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: 1px;
  }
}

.tool-chip-count {
  font-variant-numeric: tabular-nums;
  color: var(--el-text-color-secondary);
}

/* 追发: text typed during a run joins it; Enter does the same. Board 05: 32
   high, twelve in, 13/20 medium, and the key in a small frame eight from the
   word. The board rounds it and the square beside it by 10; the radius scale
   (board 11) has no 10, and a control takes 8. */
.follow-up {
  @include composer.follow-up-button;
}

/* Send is a 32px square (board 05): a pale fill with the arrow in the card's
   own colour while there is nothing to send, the skin's solid once there is.
   While a run is in flight the same place is stop. Four more than the row's
   gap keep it eight from whatever is on its left. */
.send-btn {
  @include composer.send-button;
}

/* A narrow card (board 05: under 560): every control keeps its icon and gives
   up its name, so the row never wraps and nothing sits on top of anything
   else. The names stay available to hover and to assistive technology. */
@container composer (max-width: 560px) {
  .input-bar :deep(.policy-btn .caret),
  .input-bar :deep(.picker-btn .caret),
  .input-bar .follow-note {
    display: none;
  }

  /* Out of sight, still the button's name (walkthrough 21): display: none
     took the model and the mode out of what a screen reader is told, and the
     buttons were read as nameless. */
  .input-bar :deep(.policy-btn .name),
  .input-bar :deep(.picker-btn .name),
  .input-bar .tool-chip-label {
    position: absolute;
    width: 1px;
    height: 1px;
    padding: 0;
    margin: -1px;
    overflow: hidden;
    clip: rect(0 0 0 0);
    white-space: nowrap;
    border: 0;
  }

  /* An icon alone is a 32px square with a 16px icon in it. */
  .input-bar :deep(.policy-btn),
  .input-bar :deep(.picker-btn) {
    justify-content: center;
    width: 32px;
    height: 32px;
    padding: 0;
  }

  .input-bar :deep(.policy-btn .lead),
  .input-bar :deep(.picker-btn .lead) {
    width: 16px;
    height: 16px;
  }
}

/* Phone-wide (board 13): the row's box is dissolved into the card, which lays
   add, the text and send out on one line (ComposerInputCard). Add comes
   before the text, send (and 追发, while there is one) after it; each is a
   44px target with a 20px icon and the card's own corner. */
.input-bar.compact {
  display: contents;

  .spacer {
    display: none;
  }

  :deep(.pg-menu-anchor) {
    display: flex;
    flex: none;
    order: 1;
  }

  :deep(.attach-add) {
    width: 44px;
    height: 44px;
    border-radius: var(--pg-radius-bubble);
  }

  :deep(.attach-add svg) {
    width: 20px;
    height: 20px;
  }

  .tool-btn {
    order: 1;
    width: 44px;
    height: 44px;
  }

  .follow-up {
    order: 3;
    height: 44px;
    border-radius: var(--pg-radius-bubble);
  }

  .send-btn {
    order: 4;
    @include composer.compact-send-button;
  }
}

/* A room's viewer reads a note where the editor would be, and keeps only what
   can be looked at: the chips. */
.input-card.room-viewing .input-bar > :not(.tool-extras):not(.spacer) {
  display: none;
}
</style>
