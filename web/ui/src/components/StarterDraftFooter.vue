<script setup lang="ts">
import { useId } from "vue";
import { useI18n } from "vue-i18n";
import { Loading, Plus } from "@/components/icons/lineIcons";

const props = withDefaults(defineProps<{
  hasCards: boolean;
  canSaveDraft?: boolean;
  savingDraft?: boolean;
}>(), { canSaveDraft: undefined });
const emit = defineEmits<{ saveDraft: [] }>();
const { t } = useI18n();
// The tab and dialog can be mounted together; each reason names its own button.
const reasonId = `starter-save-why-${useId()}`;
function saveDraft() {
  if (props.canSaveDraft && !props.savingDraft) emit("saveDraft");
}
</script>

<template>
  <div v-if="hasCards || canSaveDraft !== undefined" class="shortcut-foot">
    <p v-if="hasCards" class="shortcut-hint">{{ t("starterCards.draftHint") }}</p>
    <span v-if="canSaveDraft === false" :id="reasonId" class="save-why">{{ t("starterCards.saveDraftEmpty") }}</span>
    <!-- Keep the unavailable action and its reason reachable by keyboard. -->
    <button
      v-if="canSaveDraft !== undefined"
      type="button"
      class="save-draft"
      data-testid="starter-save-draft"
      :aria-disabled="!canSaveDraft || savingDraft ? 'true' : undefined"
      :aria-describedby="canSaveDraft === false ? reasonId : undefined"
      @click="saveDraft"
    >
      <el-icon aria-hidden="true" :class="{ 'is-loading': savingDraft }"><Loading v-if="savingDraft" /><Plus v-else /></el-icon>
      <span>{{ t("starterCards.saveDraft") }}</span>
    </button>
  </div>
</template>

<style scoped lang="scss">
.shortcut-foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: flex-end;
  gap: 8px 12px;
}

.shortcut-hint {
  flex: 1 1 240px;
  margin: 0;
  font-size: var(--pg-font-note);
  line-height: 1.6;
  text-align: left;
  color: var(--el-text-color-secondary);
}

.save-why {
  font-size: var(--pg-font-note);
  line-height: 1.6;
  color: var(--el-text-color-secondary);
}

.save-draft {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-height: 34px;
  padding: 6px 12px;
  border: 1px solid var(--pg-accent-line);
  border-radius: var(--pg-radius-control);
  background: var(--el-color-primary-light-9);
  color: var(--pg-accent-text);
  font: inherit;
  font-size: var(--pg-font-aux);
  cursor: pointer;

  .el-icon { font-size: var(--pg-font-body); }
  &:hover:not([aria-disabled="true"]) { background: var(--el-color-primary-light-8); }
  &[aria-disabled="true"] { opacity: 0.45; cursor: not-allowed; }
  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: 2px;
  }
}
</style>
