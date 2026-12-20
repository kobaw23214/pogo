<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import type { NetworkService } from "@/api/webServicesAdmin";
import { PgButton } from "@/components/base";

/** Which services would be stopped, and whose, before they are. Focus starts on 取消. */
const props = defineProps<{ open: boolean; services: readonly NetworkService[] }>();
const emit = defineEmits<{ close: []; confirm: [] }>();
const { t } = useI18n();
const say = (key: string) => t(`webServiceSettings.maintenance.${key}`);
const shown = computed({ get: () => props.open, set: (on) => { if (!on) emit("close"); } });
const cancel = ref<InstanceType<typeof PgButton> | null>(null);

const about = (row: NetworkService) => [say(row.unit ? "standing" : "inSession"), row.account ?? ""].filter(Boolean).join(" · ");
</script>

<template>
  <el-dialog v-model="shown" :title="t('webServiceSettings.maintenance.confirmTitle', { n: services.length }, services.length)" width="min(456px, calc(100vw - 32px))" append-to-body :show-close="false" data-testid="ws-admin-network-dialog" @opened="cancel?.$el?.focus()">
    <p class="body">{{ say("confirmBody") }}</p>
    <ul class="list" tabindex="0" :aria-label="say('list')" data-testid="ws-admin-network-list">
      <li v-for="row in services" :key="row.service_id"><span class="name">{{ row.name }}</span><span class="about">{{ about(row) }}</span></li>
    </ul>
    <template #footer>
      <PgButton ref="cancel" @click="emit('close')">{{ t("common.cancel") }}</PgButton>
      <PgButton danger data-testid="ws-admin-network-yes" @click="emit('confirm')">{{ say("yes") }}</PgButton>
    </template>
  </el-dialog>
</template>

<style scoped>
.body {
  margin: 0;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
}

.list {
  max-height: 40vh;
  margin: 12px 0 0;
  padding: 0;
  overflow-y: auto;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  list-style: none;
}

.list li {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  justify-content: space-between;
  gap: 0 12px;
  padding: 8px 12px;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.list li + li {
  border-top: 1px solid var(--el-border-color-extra-light);
}

.name {
  min-width: 0;
  color: var(--el-text-color-primary);
  font-weight: 500;
  overflow-wrap: anywhere;
}

.about {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
}
</style>
