<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton } from "@/components/base";
import { usePhoneLayout } from "@/agent/phoneLayout";

/**
 * Deleting a workflow (ui-details 27): the two ways, each saying what it does.
 * 删除并保留历史 moves it to 已移除 with its runs and artifacts; 彻底删除 takes
 * the history with it and cannot be undone, so it is the red outline, never
 * the solid. Focus starts on 取消, and Esc or a click outside is 取消 too.
 * Phone-wide the dialog rises from the bottom, its buttons one under another,
 * 取消 last (ui-details 66).
 */
const props = defineProps<{ name: string | null }>();
const emit = defineEmits<{ keep: []; purge: []; close: [] }>();
const { t } = useI18n();
const phone = usePhoneLayout();
const cancel = ref<InstanceType<typeof PgButton> | null>(null);
const open = computed({ get: () => props.name !== null, set: value => { if (!value) emit("close"); } });
</script>

<template>
  <el-dialog v-model="open" :title="t('agentWorkflow.deleteNamed', { name: name ?? '' })" width="min(480px, calc(100vw - 32px))" append-to-body class="pg-sheet" modal-class="pg-sheet-modal" :show-close="false" data-testid="workflow-delete-dialog" @opened="cancel?.$el?.focus()">
    <dl class="choices">
      <div>
        <dt>{{ t('agentWorkflow.deleteConfirm') }}</dt>
        <dd>{{ t('agentWorkflow.deleteKeepHint') }}</dd>
      </div>
      <div class="purge">
        <dt>{{ t('agentWorkflow.purge') }}</dt>
        <dd>{{ t('agentWorkflow.deletePurgeHint') }}</dd>
      </div>
    </dl>
    <template #footer>
      <template v-if="phone">
        <PgButton variant="solid" data-testid="workflow-delete-keep" @click="emit('keep')">{{ t('agentWorkflow.deleteConfirm') }}</PgButton>
        <PgButton danger data-testid="workflow-delete-purge" @click="emit('purge')">{{ t('agentWorkflow.purge') }}</PgButton>
        <PgButton ref="cancel" variant="text" @click="emit('close')">{{ t('common.cancel') }}</PgButton>
      </template>
      <template v-else>
        <PgButton ref="cancel" @click="emit('close')">{{ t('common.cancel') }}</PgButton>
        <PgButton danger data-testid="workflow-delete-purge" @click="emit('purge')">{{ t('agentWorkflow.purge') }}</PgButton>
        <PgButton variant="solid" data-testid="workflow-delete-keep" @click="emit('keep')">{{ t('agentWorkflow.deleteConfirm') }}</PgButton>
      </template>
    </template>
  </el-dialog>
</template>

<style scoped>
.choices { display: grid; gap: 12px; margin: 0; }
.choices dt { margin: 0 0 2px; color: var(--el-text-color-primary); font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 600; }
.choices dd { margin: 0; color: var(--el-text-color-regular); font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); overflow-wrap: anywhere; }
.choices .purge dt { color: var(--pg-danger-text); }
</style>
