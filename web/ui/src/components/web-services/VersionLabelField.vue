<script setup lang="ts">
import { computed, useId } from "vue";
import { useI18n } from "vue-i18n";
import { dayLabel, labelProblem, normalLabel } from "./versionLabel";

/**
 * What a version that is being stored is called (versionLabel.ts): filled in
 * with the next one of the day, and written over where it is to be called
 * otherwise. Under it, how versions are called after the day; or, while what is
 * written will not do, why. `latest` is what the highest version there is is
 * called, none for a new service; the server says the last word.
 */
const props = defineProps<{ modelValue: string; latest?: string; disabled?: boolean }>();
const emit = defineEmits<{ "update:modelValue": [value: string] }>();
const { t } = useI18n();
const uid = useId();
const say = (key: string, params: Record<string, unknown> = {}) => t(`webServicePanel.label.${key}`, params);
const problem = computed(() => labelProblem(props.modelValue, props.latest));
/** Today's first, as an example where the field is empty. */
const example = dayLabel();
const said = computed(() => {
  switch (problem.value) {
    case "invalid": return say("invalid");
    case "taken": return say("taken", { label: normalLabel(props.modelValue) });
    case "notHigher": return say("notHigher", { latest: props.latest });
  }
  return say("hint");
});
</script>

<template>
  <div class="version-label">
    <label class="label" :for="`${uid}-label`">{{ say('field') }}</label>
    <el-input :id="`${uid}-label`" :model-value="modelValue" class="input" maxlength="40" :placeholder="example" spellcheck="false" autocomplete="off" :disabled="disabled" :aria-invalid="problem ? 'true' : undefined" :aria-describedby="`${uid}-said`" data-testid="web-service-version-label" @update:model-value="emit('update:modelValue', $event)" />
    <p :id="`${uid}-said`" :class="problem ? 'error' : 'hint'" aria-live="polite" data-testid="web-service-version-label-said">{{ said }}</p>
  </div>
</template>

<style scoped>
.version-label { margin-top: 12px; }
.label { display: block; margin: 0 0 6px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; color: var(--el-text-color-primary); }
.input { max-width: 200px; }
.input :deep(input) { font-family: var(--pg-mono); }
.hint, .error { margin: 6px 0 0; font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.hint { color: var(--el-text-color-secondary); }
.error { color: var(--pg-danger-text); }
</style>
