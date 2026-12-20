<script setup lang="ts">
/**
 * "从信息库添加" (ui-details 47): the library's picker in a 640 dialog. The
 * picker's own bar — what is chosen, Preview, Cancel, Add — is the dialog's
 * footer; the dialog draws no second one.
 */
import { useI18n } from "vue-i18n";
import type { InformationEntry } from "@/api/information";
import InformationLibrary from "./studio/InformationLibrary.vue";
withDefaults(defineProps<{ modelValue: boolean; disabled?: boolean; filesOnly?: boolean; error?: string }>(), { disabled: false, filesOnly: false, error: "" });
const emit = defineEmits<{ "update:modelValue": [value: boolean]; select: [entry: InformationEntry] }>();
const { t } = useI18n();
</script>
<template>
  <el-dialog :model-value="modelValue" :title="t('information.pickerTitle')" width="min(640px, calc(100vw - 28px))" class="information-picker-dialog" append-to-body destroy-on-close :close-on-click-modal="!disabled" :close-on-press-escape="!disabled" :show-close="!disabled" @update:model-value="!disabled && emit('update:modelValue', $event)">
    <p class="information-picker-hint">{{ t(filesOnly ? 'information.filePickerHint' : 'information.pickerHint') }}</p><p v-if="error" class="information-picker-error" role="alert">{{ error }}</p>
    <InformationLibrary picker choose :confirm-label="t('information.add')" :files-only="filesOnly" :active="modelValue" :disabled="disabled" @select="emit('select', $event)" @cancel="emit('update:modelValue', false)" />
  </el-dialog>
</template>
<style scoped>
.information-picker-hint { margin: 0 0 12px; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.information-picker-error { margin: 0 0 12px; color: var(--pg-danger-text); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); overflow-wrap: anywhere; }
</style>
<style>.information-picker-dialog { margin-top: 5dvh; max-height: 90dvh; }</style>
