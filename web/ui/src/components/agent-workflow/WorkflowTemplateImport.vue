<script setup lang="ts">
import { computed, onScopeDispose, ref, shallowRef, watch } from "vue";
import { useI18n } from "vue-i18n";
import { readWorkflowTemplate, type WorkflowTemplateFile } from "@/agent/agentWorkflowTemplate";
import { PgButton } from "@/components/base";

const props = defineProps<{ modelValue: boolean; busy?: boolean; error?: string }>();
const emit = defineEmits<{ "update:modelValue": [value: boolean]; import: [json: string] }>();
const { t } = useI18n();
const input = ref<HTMLInputElement | null>(null);
const fileName = ref("");
const template = shallowRef<WorkflowTemplateFile | null>(null);
const errorKey = ref("");
const reading = ref(false);
const submitted = ref(false);
let readSequence = 0;

const workflow = computed(() => template.value?.preview.workflow);
const startMode = computed(() => workflow.value?.start_mode === "dataflow" ? "dataflow" : "manual");
const approval = computed(() => {
  const policy = workflow.value?.tool_approval_mode;
  return policy === "strict" || policy === "auto" ? policy : "standard";
});

function reset() {
  ++readSequence;
  template.value = null;
  fileName.value = "";
  errorKey.value = "";
  reading.value = false;
  submitted.value = false;
  if (input.value) input.value.value = "";
}

watch(() => props.modelValue, reset, { flush: "sync" });
onScopeDispose(reset);

function updateOpen(open: boolean) {
  if (!props.busy) emit("update:modelValue", open);
}

async function chooseFile(event: Event) {
  const picker = event.target as HTMLInputElement;
  const file = picker.files?.[0];
  picker.value = "";
  if (!file || props.busy || !props.modelValue) return;
  reset();
  fileName.value = file.name;
  reading.value = true;
  const sequence = readSequence;
  try {
    const parsed = await readWorkflowTemplate(file);
    if (props.modelValue && sequence === readSequence) template.value = parsed;
  } catch (error) {
    if (props.modelValue && sequence === readSequence) {
      const key = error instanceof Error ? error.message : "";
      errorKey.value = [
        "agentWorkflowTemplate.invalidFile",
        "agentWorkflowTemplate.unsupportedVersion",
        "agentWorkflowTemplate.fileTooLarge",
      ].includes(key) ? key : "agentWorkflowTemplate.invalidFile";
    }
  } finally {
    if (sequence === readSequence) reading.value = false;
  }
}

function confirmImport() {
  if (!props.modelValue || props.busy || reading.value || !template.value) return;
  submitted.value = true;
  emit("import", template.value.json);
}
</script>

<template>
  <el-dialog
    :model-value="modelValue"
    :title="t('agentWorkflowTemplate.import')"
    width="min(520px, 92vw)"
    append-to-body
    :close-on-click-modal="false"
    :close-on-press-escape="!busy"
    :show-close="!busy"
    @update:model-value="updateOpen"
  >
    <div class="template-import">
      <div class="template-import-picker">
        <input
          ref="input"
          type="file"
          accept="application/json,.json"
          hidden
          :disabled="busy"
          data-testid="workflow-template-file"
          @change="chooseFile"
        />
        <PgButton :disabled="busy" @click="input?.click()">{{ t('agentWorkflowTemplate.chooseFile') }}</PgButton>
        <span v-if="fileName" class="template-import-file">{{ fileName }}</span>
      </div>
      <p v-if="reading" role="status">{{ t('common.loading') }}</p>
      <template v-if="workflow">
        <div class="template-import-preview" data-testid="workflow-template-preview">
          <strong>{{ workflow.name }}</strong>
          <div>{{ t('agentWorkflow.stepCount', { n: workflow.steps.length }) }} · {{ t('mcpEvents.startNode.' + startMode) }}</div>
          <div>{{ t('agentWorkflowTemplate.approval', { mode: t('policyPicker.modes.' + approval + '.label') }) }}</div>
        </div>
        <p>{{ t('agentWorkflowTemplate.reviewImported') }}</p>
        <p v-if="startMode === 'dataflow'">{{ t('agentWorkflowTemplate.bindEvents') }}</p>
      </template>
      <p v-if="errorKey || submitted && error" class="template-import-error" role="alert">{{ errorKey ? t(errorKey) : error }}</p>
    </div>
    <template #footer>
      <div class="template-import-actions">
        <PgButton :disabled="busy" @click="updateOpen(false)">{{ t('common.cancel') }}</PgButton>
        <PgButton
          variant="solid"
          :loading="busy"
          :disabled="!template || reading"
          data-testid="workflow-template-confirm"
          @click="confirmImport"
        >{{ t('agentWorkflowTemplate.createDraft') }}</PgButton>
      </div>
    </template>
  </el-dialog>
</template>

<style scoped>
.template-import { display: grid; gap: 12px; }
.template-import :is(p, strong) { margin: 0; }
.template-import-picker, .template-import-actions { display: flex; align-items: center; gap: 8px; }
.template-import-file, .template-import-preview strong { overflow-wrap: anywhere; }
.template-import-file { min-width: 0; }
.template-import-preview {
  display: grid; gap: 4px; padding: 12px; border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control); background: var(--el-fill-color-light);
}
.template-import-preview strong { color: var(--el-text-color-primary); }
.template-import-error { color: var(--pg-danger-text); }
.template-import-actions { flex-wrap: wrap; justify-content: flex-end; }
</style>
