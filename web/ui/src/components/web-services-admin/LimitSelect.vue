<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import type { PolicyField } from "@/api/webServicesAdmin";
import { sayAmount } from "./amounts";
import type { LimitStore } from "./policyDraft";

/** The list of one number of the policy. Numbers are chosen, never typed
 *  (ui-details 55); the one in force is always in the list. */
const props = defineProps<{ store: LimitStore; field: string; label: string; /** 28 high, in a row of a table. */ inRow?: boolean; /** The words of a number that is not one of the policy's. */ words?: (value: number) => string; /** Held back by something beside its own store. */ disabled?: boolean }>();
const { t, locale } = useI18n();
const options = computed(() => props.store.choices(props.field));
const say = (value: number) => (props.words ? props.words(value) : sayAmount(t, String(locale.value), props.field as PolicyField, value));
</script>

<template>
  <el-select
    class="limit-select"
    :class="{ 'is-in-row': inRow }"
    :model-value="store.valueOf(field)"
    :aria-label="label"
    :disabled="disabled || store.saving.value"
    :data-testid="`ws-admin-${field}`"
    @update:model-value="store.set(field, Number($event))"
  >
    <el-option v-for="option in options" :key="option.value" :value="option.value" :label="say(option.value)" :disabled="option.disabled">
      <span class="limit-select__option">
        <span>{{ say(option.value) }}</span>
        <!-- The space is for whoever hears it; the line keeps them apart for the eye. -->
        <template v-if="option.isDefault">{{ " " }}<span class="limit-select__note">{{ t("webServiceSettings.defaultMark") }}</span></template>
      </span>
    </el-option>
  </el-select>
</template>

<style scoped>
.limit-select {
  width: 100%;
  min-width: 0;
}

.limit-select.is-in-row {
  width: 112px;
}

/* Units are words where there is no character for them. */
.limit-select.is-in-row:not(:lang(zh), :lang(ja), :lang(ko)) {
  width: 138px;
}

.limit-select :deep(.el-select__wrapper) {
  min-height: 2rem;
  padding: 4px 10px;
  gap: 8px;
  border-radius: var(--pg-radius-control);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.limit-select.is-in-row :deep(.el-select__wrapper) {
  min-height: 1.75rem;
  padding-block: 2px;
}

@media (max-width: 720px) {
  .limit-select :deep(.el-select__wrapper),
  .limit-select.is-in-row :deep(.el-select__wrapper) {
    min-height: 2.25rem;
  }
}

/* The chosen option is a value, in ink, not a placeholder. */
.limit-select :deep(.el-select__placeholder:not(.is-transparent)) {
  color: var(--el-text-color-primary);
}

.limit-select :deep(.el-select__caret) {
  color: var(--el-text-color-secondary);
}

.limit-select__option {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
}

.limit-select__note {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
}
</style>
