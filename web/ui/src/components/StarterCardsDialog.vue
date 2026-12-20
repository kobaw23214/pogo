<script setup lang="ts">
import { useI18n } from "vue-i18n";
import { nextTick, ref, watch } from "vue";
import type { PanelInfo, StarterCard, Starters } from "@/api/types";
import StarterCards from "@/components/StarterCards.vue";
import StarterDraftFooter from "@/components/StarterDraftFooter.vue";
import { cloneStarterDraft, type PrepareStarterDraft, type StarterDraft } from "@/components/starterCardDraft";

const open = defineModel<boolean>({ required: true });
const props = withDefaults(defineProps<{
  cards: StarterCard[];
  set?: Starters | null;
  panels?: PanelInfo[];
  readOnly?: boolean;
  onSave?: (cards: StarterCard[]) => Promise<void>;
  prepareDraft?: PrepareStarterDraft;
  maxCards?: number;
  agentId?: string;
  fullscreen?: boolean;
  /**
   * The panel's last row (detail 45): saving what is in the message box as a
   * card, which a tab at the column's edge used to do. Undefined where cards
   * are not this person's to make; false while the box has nothing to save.
   */
  canSaveDraft?: boolean;
  savingDraft?: boolean;
}>(), { readOnly: true, canSaveDraft: undefined });
const emit = defineEmits<{ pick: [StarterCard]; saved: []; closed: []; saveDraft: []; resetDraft: [] }>();
const { t } = useI18n();
const editor = ref<InstanceType<typeof StarterCards>>();
let pendingAdd: { draft?: StarterDraft } | undefined;
function applyPendingAdd() {
  if (!editor.value || !pendingAdd) return;
  const draft = pendingAdd.draft;
  pendingAdd = undefined;
  editor.value.openAdd(draft);
}
async function openAdd(draft?: StarterDraft) {
  if (props.readOnly) return;
  pendingAdd = { draft: draft ? cloneStarterDraft(draft) : undefined };
  open.value = true;
  await nextTick();
  applyPendingAdd();
}
watch(editor, applyPendingAdd);
defineExpose({ openAdd });
</script>

<template>
  <el-dialog
    v-model="open"
    :title="t('starterCards.shortcuts')"
    width="min(960px, calc(100vw - 32px))"
    :fullscreen="fullscreen"
    class="starter-dialog"
    data-testid="starter-dialog"
    append-to-body
    destroy-on-close
    @closed="emit('closed')"
  >
    <div class="shortcut-content">
      <StarterCards
        ref="editor"
        :cards="cards"
        :set="set"
        :panels="panels"
        :read-only="readOnly"
        :on-save="onSave"
        :prepare-draft="prepareDraft"
        :max-cards="maxCards"
        :agent-id="agentId"
        :fallback="t(cards.length ? 'starterCards.pickHint' : 'starterCards.emptyShortcuts')"
        show-downloads
        @pick="emit('pick', $event)"
        @saved="emit('saved')"
        @reset-draft="emit('resetDraft')"
      />
    </div>
    <template v-if="cards.length || canSaveDraft !== undefined" #footer>
      <StarterDraftFooter
        :has-cards="!!cards.length"
        :can-save-draft="canSaveDraft"
        :saving-draft="savingDraft"
        @save-draft="emit('saveDraft')"
      />
    </template>
  </el-dialog>
</template>

<style scoped lang="scss">
.shortcut-content {
  max-height: 68vh;
  max-height: 68dvh;
  overflow-y: auto;
  padding: 8px;
}
</style>

<style lang="scss">
.starter-dialog {
  display: flex;
  flex-direction: column;
  margin-top: 4vh;
  margin-top: 4dvh;
  max-height: 92vh;
  max-height: 92dvh;
  border-radius: var(--pg-radius-bubble);

  .el-dialog__body { min-height: 0; overflow: hidden; }
  .el-dialog__footer { flex: 0 0 auto; }
}
.starter-dialog.is-fullscreen { margin:0; max-height:100dvh; border-radius:0; .el-dialog__body { flex:1; } .shortcut-content { max-height:none; height:100%; max-width:1320px; margin:auto; padding:20px 24px; box-sizing:border-box; } }
/* The last row lines up with the cards' column, not the window's edges. */
.starter-dialog.is-fullscreen .shortcut-foot { max-width:1320px; margin:0 auto; padding:0 24px; box-sizing:border-box; }
@media (max-width: 560px) {
  .starter-dialog { margin-top: 12px; max-height: calc(100dvh - 24px); }
}
</style>
