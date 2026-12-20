<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { Close } from "@/components/icons/lineIcons";
import ShortcutReference from "@/components/ShortcutReference.vue";
import InformationEntryDialog from "@/components/InformationEntryDialog.vue";
import StarterCardsDialog from "@/components/StarterCardsDialog.vue";
import OfficeReference from "@/components/OfficeReference.vue";
import CodeBlock from "@/components/CodeBlock.vue";
import ChipVideoPreview from "@/components/ChipVideoPreview.vue";
import { Icon } from "@iconify/vue/offline";
import { sessionIcon } from "@/components/fileIcons";
import { ref } from "vue";
import { sessionDisplayName } from "@/agent/superAssistantName";
import { useAgentPageContext } from "@/agent/page/context";
import AgentShortcuts from "./AgentShortcuts.vue";

// The page's dialogs: information entry, shortcut preview, starter cards, delete
// confirmation, attachment and Office previews, and the command palette with
// the keyboard shortcut list (AgentShortcuts). Going back to a message is
// asked beside its button (components/RewindConfirm.vue, board 20).
const {
  VueOfficeExcel, studioAgentId, studioAgent, isStudio, t, chipPreview, chipPreviewOpen, closeChipPreview, panels, starters,
  starterCards, starterDialogOpen, starterCardsDialog, prepareStarterDraft, canEditStarters, informationSource,
  canSaveStarterDraft, savingStarterDraft, saveCurrentStarterDraft,
  loadStarters, saveStudioStarters, onShortcutPick, resetStarterDraft, onStarterDialogClosed, officePreview, shortcutPreview,
  updateShortcutPreview, deleteTarget, deleteBusy, deleteOpen, confirmDelete
} = useAgentPageContext();
// The delete confirmation opens on Cancel.
const deleteCancel = ref<{ $el?: HTMLElement; ref?: HTMLElement } | null>(null);
function focusDeleteCancel() {
  const el = deleteCancel.value?.$el ?? deleteCancel.value?.ref;
  (el instanceof HTMLElement ? el : null)?.focus({ preventScroll: true });
}
// Bound by ref="..." in the template, which the type checker does not count as a use.
void [starterCardsDialog];
</script>

<template>
  <AgentShortcuts />
  <InformationEntryDialog v-if="informationSource" :model-value="true" :entry-id="informationSource.id" :version="informationSource.version" @update:model-value="value => { if (!value) informationSource = null; }" />
  <el-dialog :model-value="!!shortcutPreview" :title="shortcutPreview?.title" width="min(660px, calc(100vw - 32px))" append-to-body @update:model-value="updateShortcutPreview">
    <ShortcutReference v-if="shortcutPreview" :title="shortcutPreview.title" :content="shortcutPreview.content" :icon="shortcutPreview.icon" :language="shortcutPreview.language" :parts="shortcutPreview.parts" details-only />
  </el-dialog>
  <StarterCardsDialog
    :agent-id="studioAgentId || undefined"
    fullscreen
    ref="starterCardsDialog"
    v-model="starterDialogOpen"
    :cards="starterCards"
    :set="starters"
    :read-only="!canEditStarters"
    :on-save="isStudio && canEditStarters ? saveStudioStarters : undefined"
    :prepare-draft="prepareStarterDraft"
    :max-cards="isStudio ? 0 : undefined"
    :panels="isStudio ? undefined : panels"
    :can-save-draft="canEditStarters ? canSaveStarterDraft : undefined"
    :saving-draft="savingStarterDraft"
    @pick="onShortcutPick"
    @saved="loadStarters"
    @closed="onStarterDialogClosed"
    @reset-draft="resetStarterDraft"
    @save-draft="saveCurrentStarterDraft"
  />

  <!-- The shared confirm-dialog design: icon + title + consequence, the
       object in a quote block, cancel ghost + solid destructive CTA. -->
  <!-- Never wider than the window (it was 440 on a 390 phone), and it opens
       with focus on Cancel: what it asks cannot be undone (board 27). -->
  <el-dialog
    v-model="deleteOpen"
    :title="deleteTarget?.room ? t('roomMembers.dissolveTitle') : t('agentView.deleteDialog.title')"
    width="min(440px, calc(100vw - 32px))"
    class="confirm-dialog"
    :show-close="false"
    :close-on-click-modal="!deleteBusy"
    @opened="focusDeleteCancel"
  >
    <div class="rewind-body">
      <div class="rw-head">
        <span class="rw-icon"><Icon :icon="sessionIcon" /></span>
        <div class="rw-headtext">
          <h3>{{ deleteTarget?.room ? t("roomMembers.dissolveTitle") : t("agentView.deleteDialog.title") }}</h3>
          <p>{{ deleteTarget?.room ? t("roomMembers.dissolveConfirm") : t("agentView.deleteDialog.desc") }}</p>
        </div>
        <button class="rw-x" v-tip="t('common.cancel')" :disabled="deleteBusy" @click="deleteOpen = false">
          <el-icon><Close /></el-icon>
        </button>
      </div>

      <div v-if="deleteTarget" class="rw-quote" v-tip="sessionDisplayName(studioAgent, deleteTarget.title, t)">
        {{ sessionDisplayName(studioAgent, deleteTarget.title, t) || t("agentView.deleteDialog.untitled") }}
      </div>
    </div>
    <template #footer>
      <div class="rw-foot">
        <el-button ref="deleteCancel" :disabled="deleteBusy" @click="deleteOpen = false">{{ t("common.cancel") }}</el-button>
        <el-button type="danger" :loading="deleteBusy" @click="confirmDelete">{{ deleteTarget?.room ? t("roomMembers.dissolveDo") : t("common.delete") }}</el-button>
      </div>
    </template>
  </el-dialog>

  <!-- Keep the chip preview in place so scoped styles reach the dialog.
       The v-if unmounts playback with the dialog. -->
  <el-dialog
    v-model="chipPreviewOpen"
    width="min(880px, calc(100vw - 32px))"
    class="chip-preview-dialog"
    :show-close="false"
    :title="chipPreview?.name ?? ''"
  >
    <div v-if="chipPreview" class="chip-preview">
      <div class="chip-preview-bar">
        <span class="chip-preview-name" v-tip="chipPreview.name">{{ chipPreview.name }}</span>
        <button class="chip-preview-x" v-tip="t('common.close')" :aria-label="t('common.close')" @click="closeChipPreview">
          <el-icon><Close /></el-icon>
        </button>
      </div>
      <div class="chip-preview-body">
        <ChipVideoPreview v-if="chipPreview.video" :source="chipPreview.video" :name="chipPreview.name" />
        <div v-else-if="chipPreview.ext !== 'pdf' && chipPreview.url" class="chip-preview-image">
          <img :src="chipPreview.url" :alt="chipPreview.name" />
        </div>
        <iframe v-else-if="chipPreview.url" class="chip-preview-frame" :src="chipPreview.url" :title="chipPreview.name" />
        <VueOfficeExcel v-else-if="chipPreview.bytes" :src="chipPreview.bytes" class="chip-preview-sheet" />
        <CodeBlock
          v-else-if="chipPreview.text !== undefined"
          :code="chipPreview.text"
          :lang="chipPreview.ext"
          line-numbers
          :collapsed-height="520"
          :expanded-height="100000"
        />
        <div v-else class="chip-preview-note">{{ t("agentView.attach.previewUnsupported") }}</div>
      </div>
    </div>
  </el-dialog>

  <el-dialog :model-value="!!officePreview" :title="officePreview?.title" width="min(620px, calc(100vw - 32px))" append-to-body @update:model-value="(visible: boolean) => { if (!visible) officePreview = null; }">
    <OfficeReference v-if="officePreview" :office="officePreview" details-only />
  </el-dialog>
</template>

<style scoped lang="scss">
.chip-preview {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

.chip-preview-bar {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 8px 10px;
  border-bottom: 1px solid var(--el-border-color-lighter);
}

.chip-preview-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 0.8125rem;
  color: var(--el-text-color-primary);
}

.chip-preview-x {
  display: inline-flex;
  border: 0;
  background: transparent;
  padding: 4px;
  border-radius: 4px;
  color: var(--el-text-color-secondary);
  cursor: pointer;

  &:hover {
    background: var(--el-fill-color);
  }
}

.chip-preview-body {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: 10px;
  display: flex;
  flex-direction: column;
}

.chip-preview-image {
  display: flex;
  justify-content: center;

  img {
    max-width: 100%;
    max-height: 100%;
    border-radius: var(--pg-radius-tag);
  }
}

.chip-preview-frame {
  flex: 1 1 0;
  border: 0;
  border-radius: var(--pg-radius-tag);
  min-width: 0;
}

.chip-preview-sheet {
  flex: 1 1 0;
  min-height: 0;
}

.chip-preview-note {
  padding: 24px 12px;
  text-align: center;
  font-size: 0.75rem;
  color: var(--el-text-color-secondary);
}

.rewind-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.rw-head {
  display: flex;
  align-items: flex-start;
  gap: 12px;
}

.rw-icon {
  flex: 0 0 auto;
  width: 34px;
  height: 34px;
  border-radius: 50%;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 1.0625rem;
  background: var(--el-color-danger-light-9);
  color: var(--pg-danger-text);
}

.rw-headtext {
  flex: 1;
  min-width: 0;

  h3 {
    margin: 2px 0 4px;
    font-size: 0.9375rem;
    font-weight: 600;
    color: var(--el-text-color-primary);
  }

  p {
    margin: 0;
    font-size: 0.75rem;
    line-height: 1.5;
    color: var(--el-text-color-secondary);
  }
}

.rw-x {
  flex: 0 0 auto;
  border: none;
  background: none;
  padding: 4px;
  border-radius: var(--pg-radius-tag);
  cursor: pointer;
  color: var(--el-text-color-secondary);

  &:hover {
    background: var(--el-fill-color);
    color: var(--el-text-color-primary);
  }

  &:disabled {
    opacity: 0.5;
    cursor: default;
  }
}

.rw-quote {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  background: var(--el-fill-color);
  border-radius: var(--pg-radius-card);
  padding: 8px 12px;
  font-size: 0.75rem;
  line-height: 1.5;
  color: var(--el-text-color-regular);

  .qicon {
    flex: 0 0 auto;
    margin-top: 2px;
    font-size: 0.875rem;
    color: var(--el-text-color-secondary);
  }

  .qtext {
    min-width: 0;
    display: -webkit-box;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
    word-break: break-all;
  }
}

.rw-foot {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
</style>
