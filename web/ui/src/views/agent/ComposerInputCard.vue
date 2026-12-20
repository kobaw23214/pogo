<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import MemberAvatar from "@/components/MemberAvatar.vue";
import { Close, Plus } from "@/components/icons/lineIcons";
import ShortcutReference from "@/components/ShortcutReference.vue";
import ElementPageIcon from "@/components/ElementPageIcon.vue";
import OfficeReference from "@/components/OfficeReference.vue";
import ComposerToken from "@/components/ComposerToken.vue";
import AgentMentionIcon from "@/components/AgentMentionIcon.vue";
import InlineComposer from "@/components/InlineComposer.vue";
import { parsePickedCached } from "@/agent/elementPicker";
import { isDelegatedEmbed } from "@/api/delegated";
import StudioEntrySkeleton from "@/components/studio/StudioEntrySkeleton.vue";
import ComposerInputBar from "@/views/agent/ComposerInputBar.vue";
import AttachChip from "@/components/AttachChip.vue";
import { useFileDropZone } from "@/agent/fileDropZone";
import { useTextareaAutosize } from "@/agent/textareaAutosize";
import { computed } from "vue";
import { useAgentPageContext } from "@/agent/page/context";

// The input card: the chips and tokens above the text, the textarea with its mention layer,
// the inline composer, and the row of buttons.
const {
  isStudio, stream, t, canUse, roomViewer, studioEntryLoading, inputBox, inlineComposer,
  composerLayout, composerParts, attachments, previewAttachment, contextReading, loadSkills, loadMcpMethods,
  skillCatalogState, mcpMethods, mcpCatalogState, skillConfigDeferred, composerTokenControl, tokenPickerQuery,
  suggestionMenuId, composerCard, composerFocused, composerComposing, compactSuggestionDescription,
  composerToken, composerReportPreview, composerSkills, composerMcps, composerShortcuts, composerOffices, updateInlineSelection,
  updateTextareaSelection, composerBody, composerSkillDescription, composerTokenLabel,
  composerTokenDescription, composerSkillError, composerMcpError, composerInvocationError,
  composerInvocationWaiting, composerWaitingMessage, roomPlaceholder, roomMentionNames, composerScrollTop,
  mentionLayerStyle, composerMentionSegments, measureMentionLayer, onComposerInput, suggestionMenuVisible,
  selectedSuggestionOption, changeComposerToken, removeComposerToken, assistantLayout, send, attachFiles,
  onPaste, onDrop, folderChipTitle, removeAttachment, elementPicks, updateComposerParts,
  activateComposerReference, composerLabel, composerNextStep, fillNextStep, onInlineKeydown, onKeydown, onChipKey, phone
} = useAgentPageContext();
// Bound by ref="..." in the template, which the type checker does not count as a use.
void [inputBox, inlineComposer, composerTokenControl, composerCard];

// Phone-wide (board 13) the card is one row — add, the text, send — and the
// model and when-to-ask are in the add menu. That needs the add menu: a page
// without attachments keeps the tool row.
const compact = computed(() => phone.value && canUse("attachments"));

// One line that grows with what is typed (board 05). The placeholder and the
// token above the text change what the box holds as much as typing does —
// and so does the card turning into one row.
useTextareaAutosize(inputBox, () => [composerBody.value, composerToken.value?.kind, composerLayout.value, compact.value, composerNextStep.value]);

// The box has no placeholder of its own: empty is empty. The grey text in it,
// when there is any, is the likeliest next message (the first follow-up chip),
// which Tab fills in. A phone has no Tab: the suggestion is a strip above the
// text instead, tapped to fill in. In a room the room's own line stays.
const shownSuggestion = computed(() => phone.value ? "" : composerNextStep.value);
// Said, not shown: the box's name, and the suggestion as its description.
const boxLabel = computed(() => roomPlaceholder.value
  || (assistantLayout.value ? t("agentView.composer.placeholder", { name: t("assistantMode.modeAssistant") }) : composerLabel.value));

// Only someone who can attach gets the frame: a viewer of a room, or a page
// without attachments, is shown nothing a drop would not do.
const dropZone = useFileDropZone(() => canUse("attachments") && !roomViewer.value);
function onDropped(event: DragEvent) {
  dropZone.reset();
  void onDrop(event);
}
</script>

<template>
  <div ref="composerCard" class="input-card" :class="{ 'entry-loading': studioEntryLoading, 'room-viewing': roomViewer, dropping: dropZone.over.value, compact }" :aria-busy="studioEntryLoading || undefined" :inert="studioEntryLoading || stream.switching.value || undefined" @dragenter="dropZone.onEnter" @dragover.prevent="dropZone.onOver" @dragleave="dropZone.onLeave" @drop.prevent="onDropped">
    <!-- Files held over the input (ui-details 21): the card, and nothing else
         on the page, becomes a dashed frame saying what letting go will do. -->
    <button v-if="phone && composerNextStep" type="button" class="next-step-strip" data-testid="next-step-strip" :aria-label="t('agentView.composer.nextStepFill', { text: composerNextStep })" @click="fillNextStep">
      <span class="next-step-text">{{ composerNextStep }}</span>
      <span class="next-step-act" aria-hidden="true">{{ t('agentView.composer.nextStepTap') }}</span>
    </button>
    <div v-if="dropZone.over.value" class="drop-veil" aria-hidden="true" data-testid="attach-drop">
      <Plus width="16" height="16" />
      <span>{{ dropZone.count.value ? t("attach.drop", { n: dropZone.count.value }, dropZone.count.value) : t("attach.dropAny") }}</span>
    </div>
      <StudioEntrySkeleton v-if="studioEntryLoading" area="composer" class="composer-entry" />
      <!-- Attachments live in the card for the same reason the picked
           elements do: what will be sent sits in the box it will be sent
           from. Each is a small card (AttachChip, ui-details 21); one the
           browser refused says why on its red edge. Backspace on the empty
           composer removes the last one. -->
      <p v-if="roomViewer" class="room-viewer-note" role="note" data-testid="room-viewer-note">{{ t('rooms.viewerNote') }}</p>
      <div v-if="composerLayout === 'top' && attachments.length" class="attach-chips" data-testid="attach-chips">
        <AttachChip
          v-for="a in attachments"
          :key="a.key"
          :name="a.name"
          :kind="a.kind"
          :preview="a.preview"
          :status="a.status"
          :note="a.note"
          :tip="a.folder ? folderChipTitle(a) : a.status === 'error' ? a.error : a.name"
          :count="a.folder ? (a.status === 'uploading' ? `${a.folder.done}/${a.folder.total}` : String(a.folder.total)) : undefined"
          :opens="a.status === 'ready'"
          removable
          @open="previewAttachment(a)"
          @remove="removeAttachment(a.key)"
        />
      </div>
      <!-- Picked elements live INSIDE the composer card — the Slack/ChatGPT
           attachment reading: what will be sent sits in the box it will be
           sent from, and the card's focus ring frames chips and textarea as
           one thing. Backspace on the empty textarea removes the last chip;
           a focused chip removes itself. -->
      <div v-if="composerLayout === 'top' && elementPicks.length" class="element-chips">
        <el-tooltip
          v-for="(p, i) in elementPicks"
          :key="p.key"
          :content="p.preview || p.label"
          placement="top"
          :show-after="150"
          popper-class="echip-tip"
        >
          <span
            class="echip"
            :class="{ 'has-data': p.hasData }"
            tabindex="0"
            :aria-label="`${p.pageTitle ? p.pageTitle + ' ' : ''}${p.label}`"
            @keydown="onChipKey($event, i)"
          >
            <ElementPageIcon class="echip-icon" :url="p.pageURL || parsePickedCached(p.block).cards[0]?.url" :icon="p.icon" />
            <!-- The data badge: this pick brings the page's own numbers. -->
            <svg v-if="p.hasData" class="echip-data" width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" aria-hidden="true">
              <path d="M18 20V10M12 20V4M6 20v-6" />
            </svg>
            <span class="echip-page">{{ p.pageTitle || p.label }}</span>
            <span v-if="p.pageTitle && p.label !== p.pageTitle" class="echip-sep">·</span>
            <span v-if="p.pageTitle && p.label !== p.pageTitle" class="echip-label">{{ p.label }}</span>
            <button
              class="echip-x"
              :aria-label="t('common.close')"
              v-tip="t('common.close')"
              @click="elementPicks.splice(i, 1)"
            >
              <el-icon><Close /></el-icon>
            </button>
          </span>
        </el-tooltip>
      </div>
      <div v-if="composerLayout === 'top' && composerSkills.length" class="composer-token-row">
        <ComposerToken v-for="part in composerSkills" :key="part.id" kind="skill" :name="part.name" :label="part.label" :type-label="t('agentView.commands.skillTokenLabel')" :description="composerSkillDescription(part.name)" :disabled="isDelegatedEmbed" @change="activateComposerReference(part)" @remove="updateComposerParts(composerParts.filter(item => item.type === 'text' || item.id !== part.id))" />
      </div>
      <div v-if="composerLayout === 'top' && composerMcps.length" class="composer-token-row">
        <ComposerToken v-for="part in composerMcps" :key="part.id" kind="mcp" :method="part" :name="part.label" :label="part.label" :type-label="t(part.plugin_id ? 'pluginCenter.title' : 'agentView.commands.mcpTokenLabel')" :description="mcpMethods.find(method => method.server === part.server && method.name === part.name)?.description || ''" :disabled="isDelegatedEmbed" @change="activateComposerReference(part)" @remove="updateComposerParts(composerParts.filter(item => item.type === 'text' || item.id !== part.id))" />
      </div>
      <div v-if="composerLayout === 'top' && composerShortcuts.length" class="composer-shortcut-row">
        <span v-for="part in composerShortcuts" :key="part.id" class="composer-shortcut-chip">
          <ShortcutReference :title="part.title" :content="part.text" :icon="part.icon" :language="part.language" :parts="part.parts" />
          <button type="button" :aria-label="t('shortcuts.removeReference', { title: part.title })" @click="updateComposerParts(composerParts.filter(item => item.type === 'text' || item.id !== part.id))">×</button>
        </span>
      </div>
      <div v-if="composerLayout === 'top' && composerOffices.length" class="composer-shortcut-row">
        <span v-for="part in composerOffices" :key="part.id" class="composer-shortcut-chip">
          <OfficeReference :office="part.office" />
          <button type="button" :aria-label="t('shortcuts.removeReference', { title: part.office.title })" @click="updateComposerParts(composerParts.filter(item => item.type === 'text' || item.id !== part.id))">×</button>
        </span>
      </div>
      <div v-if="composerToken" class="composer-token-row">
        <ComposerToken ref="composerTokenControl" :kind="composerToken.kind" :method="composerToken.mcp" :context-percent="contextReading.percent" :name="composerToken.kind === 'command' || composerToken.kind === 'report' ? composerToken.name.slice(1) : composerToken.name" :label="composerTokenLabel" :type-label="t(composerToken.mcp?.plugin_id ? 'pluginCenter.title' : composerToken.kind === 'mcp' ? 'agentView.commands.mcpTokenLabel' : composerToken.kind === 'skill' ? 'agentView.commands.skillTokenLabel' : 'agentView.commands.commandTokenLabel')" :description="composerTokenDescription" :disabled="isDelegatedEmbed" @change="changeComposerToken" @remove="removeComposerToken" />
      </div>
      <div v-if="composerToken?.kind === 'command'" class="composer-command-context">{{ compactSuggestionDescription }}</div>
      <!-- The report card's line: what it will ask for, its days written out (agent/workReport.ts). -->
      <div v-else-if="composerToken?.kind === 'report'" class="composer-command-context" data-testid="report-preview">{{ composerReportPreview }}</div>
      <!-- What describes either box: the suggestion, with its key. -->
      <span v-if="shownSuggestion" :id="`${suggestionMenuId}-next`" class="pg-sr-only" data-testid="next-step-desc">{{ t('agentView.composer.nextStepDesc', { text: shownSuggestion }) }}</span>
      <InlineComposer
        v-if="composerLayout === 'inline' && composerToken?.kind !== 'command' && composerToken?.kind !== 'report'"
        ref="inlineComposer"
        :model-value="composerParts"
        :placeholder="shownSuggestion || roomPlaceholder || t('agentView.composer.inlinePlaceholder')"
        :aria-label="t('agentView.composer.inlineMode')"
        :aria-describedby="shownSuggestion ? `${suggestionMenuId}-next` : undefined"
        :mentions="roomMentionNames"
        @update:model-value="updateComposerParts"
        @selection-change="updateInlineSelection"
        @submit="send"
        @keydown="onInlineKeydown"
        @focus="composerFocused = true"
        @blur="composerFocused = false"
        @compositionstart="composerComposing = true"
        @compositionend="composerComposing = false"
        @paste-files="attachFiles"
        @drop-files="attachFiles"
        @activate-reference="activateComposerReference"
      />
      <div v-else class="composer-input-wrap">
      <div v-if="composerMentionSegments" class="composer-mention-layer" aria-hidden="true" data-testid="composer-mention-layer">
        <div class="cml-text" :style="{ ...mentionLayerStyle, transform: `translateY(${-composerScrollTop}px)` }"><template v-for="(seg, i) in composerMentionSegments" :key="i"><span v-if="seg.kind" class="cml-pill" :class="seg.kind"><template v-if="seg.member"><span class="cml-name" data-testid="composer-mention-face">@{{ seg.member }}<span class="cml-badge"><span class="cml-spark" data-testid="composer-mention-spark"><AgentMentionIcon /></span><span class="cml-face-img"><MemberAvatar :name="seg.member" /></span></span></span>{{ seg.text.slice(1 + seg.member.length) }}</template><template v-else><span v-if="seg.kind === 'agent'" class="cml-at">@<span class="cml-glyph"><AgentMentionIcon /></span></span><template v-else>@</template>{{ seg.text.slice(1) }}</template></span><template v-else>{{ seg.text }}</template></template>&#8203;</div>
      </div>
      <textarea
            ref="inputBox"
            v-model="composerBody"
            data-testid="composer-input"
            aria-autocomplete="list"
            :aria-haspopup="suggestionMenuVisible ? 'listbox' : undefined"
            :aria-controls="suggestionMenuVisible && tokenPickerQuery === null ? suggestionMenuId : undefined"
            :aria-activedescendant="tokenPickerQuery === null ? selectedSuggestionOption : undefined"
            :aria-label="boxLabel"
            :aria-describedby="[composerInvocationError || composerInvocationWaiting ? `${suggestionMenuId}-status` : '', shownSuggestion ? `${suggestionMenuId}-next` : ''].filter(Boolean).join(' ') || undefined"
            :placeholder="
              composerToken?.kind === 'command' ? t('agentView.commands.compactFocusPlaceholder') : composerToken?.kind === 'report' ? t('superAssistant.reportPlaceholder') : composerToken?.kind === 'mcp' ? t(composerToken.mcp?.plugin_id ? 'agentView.commands.pluginTaskPlaceholder' : 'agentView.commands.mcpTaskPlaceholder') : composerToken?.kind === 'skill' ? t('agentView.commands.skillTaskPlaceholder')
                : shownSuggestion || roomPlaceholder || undefined
            "
            rows="1"
            @focus="composerFocused = true; updateTextareaSelection()"
            @input="onComposerInput"
            @scroll="measureMentionLayer"
            @select="updateTextareaSelection"
            @click="updateTextareaSelection"
            @keyup="updateTextareaSelection"
            @blur="composerFocused = false"
            @compositionstart="composerComposing = true"
            @compositionend="composerComposing = false"
            @keydown="onKeydown"
            @paste="onPaste"
          />
      </div>
      <div v-if="(composerInvocationError && !suggestionMenuVisible) || composerInvocationWaiting" :id="`${suggestionMenuId}-status`" class="composer-token-status" :class="{ invalid: !!composerInvocationError }" data-testid="composer-token-status" :role="composerInvocationError ? 'alert' : 'status'">
        <span>{{ composerInvocationError || composerWaitingMessage }}</span>
        <button v-if="composerSkillError && skillCatalogState === 'failed'" type="button" @click="loadSkills">{{ t('common.retry') }}</button>
        <button v-else-if="composerMcpError && (mcpCatalogState === 'failed' || mcpCatalogState === 'ready' && !mcpMethods.length)" type="button" @click="loadMcpMethods">{{ t('common.retry') }}</button>
      </div>
      <div v-if="isStudio && skillConfigDeferred" class="composer-token-status" role="status" data-testid="studio-skill-deferred">{{ t('agentView.commands.skillConfigDeferred') }}</div>
      <ComposerInputBar :compact="compact" />
    </div>
</template>

<style scoped lang="scss">
@use "@/styles/conversation-composer" as composer;

.compose-col > .input-card { flex: 0 0 auto; }

/* With no hint line under it (a viewer, the entry skeleton) the card keeps its
   own space from the window's edge. */
.compose-col > .input-card:last-child { margin-bottom: 16px; }

.composer-shortcut-row { display:flex; flex-wrap:wrap; gap:6px; margin:0 0 10px; }
.composer-shortcut-chip { display:inline-flex; align-items:center; max-width:100%; }
.composer-shortcut-chip > button { border:0; background:none; color:var(--el-text-color-secondary); cursor:pointer; font-size:1.0625rem; padding:3px; }

/* The composer's @mention layer (see composerMentionSegments): over the
   textarea, same metrics, transparent text, only the pills painted. */
.composer-input-wrap {
  position: relative;
}
.composer-mention-layer {
  position: absolute;
  inset: 0;
  overflow: hidden;
  pointer-events: none;
  z-index: 1;
}
.cml-text {
  box-sizing: content-box;
  white-space: pre-wrap;
  overflow-wrap: break-word;
  color: transparent;
}
.cml-pill {
  border-radius: var(--pg-radius-tag);
}
.cml-pill.agent {
  background: color-mix(in srgb, var(--el-color-primary) 16%, transparent);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--el-color-primary) 16%, transparent);
}
.cml-pill.member {
  background: color-mix(in srgb, var(--el-text-color-primary) 9%, transparent);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--el-text-color-primary) 9%, transparent);
}
.cml-at {
  position: relative;
}
/* Opaque, so the textarea's own "@" underneath does not show through; tinted
   like the pill around it. */
.cml-glyph {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  background: linear-gradient(color-mix(in srgb, var(--el-color-primary) 16%, transparent), color-mix(in srgb, var(--el-color-primary) 16%, transparent)) var(--el-bg-color);
  color: var(--pg-accent-text);
  font-size: 0.9em;
}

/* A member's own Agent: their face over their name, centred in an opaque box
   exactly as wide as the name, so the textarea's own characters (and the caret
   positions after them) stay where they are. */
.cml-name {
  position: relative;
}
/* One opaque badge over "@<name>", exactly as wide as those characters (the
   textarea's own text and caret positions stay put): the Agent's spark on a
   tile of its own, then the member's face — as the @ menu draws the row. A
   name too short to hold both keeps the face. */
.cml-badge {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  padding: 0 1px;
  border-radius: var(--pg-radius-tag);
  background: linear-gradient(color-mix(in srgb, var(--el-color-primary) 16%, transparent), color-mix(in srgb, var(--el-color-primary) 16%, transparent)) var(--el-bg-color);
  container-type: inline-size;
}
/* In pixels, like the container queries below: a container query's em is not
   the composer text's em in every browser. At full size the two icons stand a
   little taller than the text and need 40px, which "@admin" or "@test1"
   give. */
.cml-spark {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 18px;
  height: 18px;
  border-radius: var(--pg-radius-tag);
  font-size: var(--pg-font-note);
  background: var(--pg-accent-text);
  color: var(--el-bg-color);
  box-shadow: 0 1px 2px color-mix(in srgb, var(--el-color-primary) 40%, transparent);
}
.cml-face-img {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 19px;
  height: 19px;
  margin-left: 3px;
  max-width: 100%;
  border-radius: 50%;
  overflow: hidden;
  background: var(--el-fill-color);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  font-weight: 600;
  line-height: 1;
}
.cml-face-img :deep(img) {
  width: 100%;
  height: 100%;
  object-fit: cover;
}
/* A shorter name ("@alice", "@bob") holds both a size or two smaller; only a
   name of a character or so keeps the face alone. */
@container (width < 40px) {
  .cml-spark {
    width: 16px;
    height: 16px;
    border-radius: 4px;
    font-size: var(--pg-font-note);
  }
  .cml-face-img {
    width: 17px;
    height: 17px;
    margin-left: 2px;
  }
}
@container (width < 35px) {
  .cml-spark {
    width: 14px;
    height: 14px;
    font-size: var(--pg-font-note);
  }
  .cml-face-img {
    width: 15px;
    height: 15px;
    margin-left: 1px;
    font-size: var(--pg-font-note);
  }
}
@container (width < 30px) {
  .cml-spark {
    display: none;
  }
  .cml-face-img {
    width: 16px;
    height: 16px;
    margin-left: 0;
  }
}

/* Picked elements: one chip per pick, living inside the composer card. The
   shape is the Material 3 input-chip reading — a compact rounded *rectangle*
   (8px on a ~24px body), not a pill: M3 itself dropped the stadium for input
   chips, and a pill this wide reads as a slender bar rather than a tag. The
   hover tooltip previews what the model will receive (identity + data/text). */
/* The floating session-files button: a compact chip hovering off the composer
   card's top-right corner. Upright rounded rectangle — the earlier sheared
   (parallelogram) tab traded legibility for style: a 15px stroke glyph inside
   a 26px skewed box read as a smudge, and every hover/active/pop frame had to
   carry the skew correction. Now: icon + label + inline count, the
   "Filters · 3" reading — the count lives inside the button as a pill, not
   floating beside it as a corner dot. */
.input-card {
  position: relative;

  // Keep the real composer's dimensions while its session/model are unknown.
  // Hiding its children also prevents default model labels flashing at entry.
  &.entry-loading > :not(.composer-entry) {
    visibility: hidden;
  }
  // A room's viewer keeps what the card lets one look at (background tasks,
  // websites, the conversation's files, now in the tool row) and reads a line
  // where the editor would be: there is nothing here for a viewer to send.
  &.room-viewing > :not(.input-bar):not(.room-viewer-note) {
    display: none;
  }
  > .room-viewer-note {
    margin: 6px 0 4px;
    font-size: 0.8125rem;
    line-height: 1.6;
    color: var(--el-text-color-secondary);
  }
  > .composer-entry {
    position: absolute;
    inset: 14px 12px 10px;
    pointer-events: none;
  }
}

/* Attachments: a row of small cards above the picks (AttachChip draws each).
   Two rows at most; more scroll inside the row rather than push the text. */
.attach-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-bottom: 8px;
  max-height: 62px;
  overflow-y: auto;
}

/* Files held over the card: the card is the drop target, and says so. The
   veil covers what is in the card rather than moving it, so nothing jumps
   when the drag leaves; it takes no pointer events, so the drag keeps
   talking to the card underneath. */
.input-card.dropping {
  border-style: dashed;
  border-color: var(--el-text-color-secondary);
}
.drop-veil {
  position: absolute;
  inset: 0;
  z-index: 3;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  border-radius: inherit;
  background: var(--el-bg-color-overlay);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  pointer-events: none;
}

.element-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-bottom: 8px;
  /* Two rows are the ceiling before the chip area scrolls on its own — the
     composer must not be pushed off-screen by its own attachments. */
  max-height: 64px;
  overflow-y: auto;
}

.echip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  max-width: 220px;
  padding: 2px 4px 2px 8px;
  font-size: 0.75rem;
  line-height: 1.25rem;
  color: var(--el-text-color-regular);
  background: var(--pg-float-fill);
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-control);
  cursor: default;
  transition:
    background var(--pg-transition),
    border-color var(--pg-transition);

  /* States as tint layers (the M3 recipe: deepen the same surface, never swap
     it): hover one step, the pressed moment one more. */
  &:hover {
    background: var(--el-fill-color);
    border-color: var(--el-color-primary-light-5);
  }

  &:active {
    background: var(--el-fill-color-dark);
    border-color: var(--el-color-primary-light-3);
  }

  /* Focusable on purpose: Backspace/Delete on a focused chip removes it, and
     the ring is what says "this chip, not the composer, has the keys". */
  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: 1px;
  }

  &.has-data {
    border-color: color-mix(in srgb, var(--el-color-success) 45%, var(--el-border-color-lighter));
  }
}

.echip-icon {
  flex: 0 0 auto;
  width: 12px;
  height: 12px;
  color: var(--el-text-color-secondary);
}

/* The data badge rides after the favicon: same slot, different colour, so the
   scan order stays "which page → does it carry numbers → which element". */
.echip-data {
  flex: 0 0 auto;
  color: var(--pg-success-text);
}

/* The page identity leads: it is the question the chip exists to answer, and
   the element after the dot is the qualifier. */
.echip-page {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 600;
}

.echip-sep {
  color: var(--el-text-color-secondary);
}

.echip-label {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--el-font-family-mono, monospace);
}

.echip-x {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 16px;
  padding: 0;
  border: 0;
  border-radius: 50%;
  background: transparent;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  cursor: pointer;

  &:hover {
    background: var(--el-fill-color);
    color: var(--el-text-color-primary);
  }
}

.composer-token-row { display: flex; margin: 2px 0 9px; min-width: 0; }
.composer-command-context { margin-bottom: 6px; color: var(--el-text-color-secondary); font-size: 0.75rem; line-height: 1.5; overflow-wrap: anywhere; font-variant-numeric: tabular-nums; }
.composer-token-status { display: flex; flex-wrap: wrap; align-items: center; gap: 5px 8px; margin: 6px 0 0; color: var(--el-text-color-secondary); font-size: 0.75rem; line-height: 1.5; overflow-wrap: anywhere; }
.composer-token-status.invalid { color: var(--pg-danger-text); }
.composer-token-status button { padding: 2px 6px; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-tag); background: var(--el-bg-color); color: var(--el-text-color-regular); font: inherit; cursor: pointer; }

/* The composer card floats directly in the layout — no wrapping strip around
   it (that padded wrapper was the "parent rectangle"). The gap is the card's
   own margin; one focus ring around the whole card instead of one around
   just the textarea. */
.input-card {
  @include composer.input-card;

  /* The reference-order editor is the same box in another mode: the same
     type, one line to start with, the same cap. */
  @include composer.inline-document;
}

/* Phone-wide (board 13): one row in a card 56 high — add, the text, send —
   each button a 44px target. The tool row's box is dissolved (display:
   contents) so that its two buttons stand either side of the text; whatever
   else the card holds (files, picked elements, a token) takes a full line
   above them. The text still grows upward; the buttons stay on its last line. */
/* The suggestion on a phone (no Tab there): a strip above the text, tapped to
   fill it in. The text is the suggestion itself, cut to one line. */
.next-step-strip {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 40px;
  margin: 0 0 4px;
  padding: 0 12px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: var(--pg-float-fill);
  color: var(--el-text-color-regular);
  font: inherit;
  font-size: 0.8125rem;
  text-align: start;
  cursor: pointer;

  .next-step-text {
    flex: 1 1 auto;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .next-step-act {
    flex: none;
    color: var(--pg-accent-text);
    font-weight: 500;
  }
}

.input-card.compact {
  flex-direction: row;
  flex-wrap: wrap;
  align-items: flex-end;
  column-gap: 2px;
  padding: 5px;

  > * {
    flex: 0 0 100%;
    box-sizing: border-box;
    min-width: 0;
  }

  > .attach-chips,
  > .element-chips,
  > .composer-token-row,
  > .composer-shortcut-row,
  > .composer-command-context,
  > .composer-token-status {
    margin: 6px 8px;
  }

  > .composer-input-wrap,
  > .inline-composer {
    flex: 1 1 0;
    order: 2;
  }

  textarea {
    padding: 9px 8px;
  }

  :deep(.inline-composer .inline-composer-document) {
    padding: 9px 8px;
  }
}

.shell:is(.browser-immersive, .workflow-workspace) {
  > .main.floating-chat {
    .input-card { margin: 0; width: 100%; box-sizing: border-box; border-radius: var(--pg-radius-card); }
    .input-card textarea { min-height: 56px; max-height: 140px; }
  }
}
</style>
