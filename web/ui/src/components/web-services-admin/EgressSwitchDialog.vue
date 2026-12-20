<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import type { EgressAdminService } from "@/api/webEgress";
import { PgButton } from "@/components/base";

/**
 * Turning the main switch for Web services reaching outside, and which services that restarts, and whose,
 * before it does. Focus starts on 取消.
 */
const props = defineProps<{ open: boolean; on: boolean; services: readonly EgressAdminService[] }>();
const emit = defineEmits<{ close: []; confirm: [] }>();
const { t } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}, count?: number) => count === undefined ? t(`webServiceSettings.reach.${key}`, params) : t(`webServiceSettings.reach.${key}`, params, count);
const shown = computed({ get: () => props.open, set: (value) => { if (!value) emit("close"); } });
const cancel = ref<InstanceType<typeof PgButton> | null>(null);
const n = computed(() => props.services.length);
const body = computed(() => (n.value ? say(props.on ? "confirmOnBody" : "confirmOffBody", { n: n.value }, n.value) : say(props.on ? "confirmOnNone" : "confirmOffNone")));
</script>

<template>
  <el-dialog v-model="shown" :title="say(on ? 'confirmOn' : 'confirmOff')" width="min(456px, calc(100vw - 32px))" append-to-body :show-close="false" data-testid="ws-admin-reach-confirm" @opened="cancel?.$el?.focus()">
    <p class="body">{{ body }}</p>
    <ul v-if="services.length" class="list" tabindex="0" :aria-label="say('list')" data-testid="ws-admin-reach-confirm-list">
      <li v-for="row in services" :key="row.service_id"><span class="name">{{ row.name }}</span><span v-if="row.account" class="about">{{ row.account }}</span></li>
    </ul>
    <template #footer>
      <PgButton ref="cancel" @click="emit('close')">{{ t("common.cancel") }}</PgButton>
      <PgButton :variant="on ? 'solid' : 'outline'" :danger="!on" data-testid="ws-admin-reach-confirm-yes" @click="emit('confirm')">{{ say(on ? "turnOn" : "turnOff") }}</PgButton>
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
