<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";

/**
 * Which models an Agent may use, and which one starts a session. The ticked
 * ones can be switched to in a session; exactly one of them is the default.
 * One of the others can be the backup: a run stopped at a provider's usage
 * limit switches to it and goes on (web/resume_later.go).
 */
export interface ModelRow {
  id: string;
  provider: string;
  available: boolean;
  selected: boolean;
  /** Cannot gain a tick: unavailable and not already chosen. */
  locked: boolean;
}
const props = defineProps<{ rows: ModelRow[]; defaultModel: string; fallbackModel?: string; saving: boolean }>();
const emit = defineEmits<{ toggle: [id: string]; "update:defaultModel": [id: string]; "update:fallbackModel": [id: string] }>();
const { t } = useI18n();

/** What the backup can be: the ticked models other than the default. */
const choices = computed(() => props.rows.filter((row) => row.selected && row.id !== props.defaultModel));
const label = (row: ModelRow) => (row.provider ? `${row.provider} · ${row.id}` : row.id);
</script>

<template>
  <div class="models">
    <p v-if="!rows.length" class="note" role="note">{{ t("agentEditor.models.empty") }}</p>
    <template v-else>
      <p class="hint">{{ t("agentEditor.models.hint") }}</p>
      <ul class="rows">
        <li v-for="row in rows" :key="row.id" class="row" :class="{ off: !row.available }">
          <label class="pick">
            <input type="checkbox" :checked="row.selected" :disabled="row.locked || saving" @change="emit('toggle', row.id)" />
            <span class="model-name">{{ label(row) }}</span>
            <span v-if="!row.available" class="tag bad">{{ t("agentEditor.models.unavailable") }}</span>
          </label>
          <label class="default" :class="{ on: defaultModel === row.id }">
            <input
              type="radio"
              name="agent-default-model"
              :checked="defaultModel === row.id"
              :disabled="!row.selected || saving"
              :aria-label="t('agentEditor.models.setDefault', { model: row.id })"
              @change="emit('update:defaultModel', row.id)"
            />
            {{ t("agentEditor.models.default") }}
          </label>
        </li>
      </ul>

      <!-- The backup (parity item 1): a native select, since the editor is a
           modal <dialog> and a floating list would open beneath it. -->
      <div class="fallback">
        <label for="agent-fallback-model" class="fallback-label">{{ t("agentEditor.models.fallback") }}</label>
        <p id="agent-fallback-hint" class="hint fallback-hint">
          {{ choices.length ? t("agentEditor.models.fallbackHint") : t("agentEditor.models.fallbackNeedTwo") }}
        </p>
        <select
          id="agent-fallback-model"
          class="fallback-select"
          :value="choices.some((row) => row.id === fallbackModel) ? fallbackModel : ''"
          :disabled="!choices.length || saving"
          aria-describedby="agent-fallback-hint"
          data-testid="agent-fallback-model"
          @change="emit('update:fallbackModel', ($event.target as HTMLSelectElement).value)"
        >
          <option value="">{{ t("agentEditor.models.fallbackNone") }}</option>
          <option v-for="row in choices" :key="row.id" :value="row.id">{{ label(row) }}</option>
        </select>
      </div>
    </template>
  </div>
</template>

<style scoped>
.hint, .note { margin: 0 0 10px; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.rows { margin: 0; padding: 0; list-style: none; }
.row { display: flex; align-items: center; gap: 12px; min-height: 36px; }
.row + .row { border-top: 1px solid var(--el-border-color-lighter); }
.pick { display: flex; flex: 1; align-items: center; gap: 8px; min-width: 0; font-size: var(--pg-font-ui); cursor: pointer; }
.model-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.row.off .model-name { color: var(--el-text-color-secondary); }
.default { display: inline-flex; flex: none; align-items: center; gap: 6px; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); cursor: pointer; }
.default.on { color: var(--el-text-color-primary); font-weight: 500; }
.tag { flex: none; padding: 1px 6px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color); font-size: var(--pg-font-note); }
.tag.bad { color: var(--pg-danger-text); }
input[type="checkbox"], input[type="radio"] { flex: none; width: 16px; height: 16px; margin: 0; accent-color: var(--el-text-color-primary); }

/* The form row of board 27: the label, its purpose right under it, the control. */
.fallback { display: flex; flex-direction: column; margin-top: 16px; padding-top: 12px; border-top: 1px solid var(--el-border-color-lighter); }
.fallback-label { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; }
.fallback-hint { margin: 2px 0 8px; font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.fallback-select {
  max-width: 360px;
  height: 36px;
  padding: 0 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-ui);
  transition: border-color var(--pg-dur-fast) var(--pg-ease);
}
.fallback-select:hover:not(:disabled) { border-color: var(--el-text-color-secondary); }
.fallback-select:focus { border-color: var(--el-text-color-primary); }
.fallback-select:disabled { color: var(--el-text-color-secondary); cursor: not-allowed; }
</style>
