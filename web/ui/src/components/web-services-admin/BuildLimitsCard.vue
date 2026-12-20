<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import type { PolicyField } from "@/api/webServicesAdmin";
import AdminCard from "./AdminCard.vue";
import LimitSelect from "./LimitSelect.vue";
import type { WebServicesAdminStore } from "./useWebServicesAdmin";

/** What one build may use, and how many an account may have under way
 *  (ui-details 55). Only where the runner builds. */
const props = defineProps<{ store: WebServicesAdminStore }>();
const { t } = useI18n();
const { state, types } = props.store;

const fields = computed<PolicyField[]>(() => [
  "build_cpus", "build_memory_mib", "build_seconds", "build_disk_mib",
  ...(state.value?.limits?.max_builds_per_user === undefined ? [] : ["max_builds_per_user" as const]),
]);
const concurrency = computed(() => state.value?.build_concurrency || types.value?.build_concurrency || 0);
</script>

<template>
  <AdminCard :title="t('webServiceSettings.build.title')" :hint="t('webServiceSettings.build.hint')" data-testid="ws-admin-build">
    <div class="build">
      <div v-for="field in fields" :key="field" class="build__field">
        <span class="build__label">{{ t(`webServiceSettings.build.${field}`) }}</span>
        <LimitSelect :store="store" :field="field" :label="t('webServiceSettings.build.name', { what: t(`webServiceSettings.build.${field}`) })" />
      </div>
    </div>
    <p v-if="concurrency" class="build__note" data-testid="ws-admin-concurrency">{{ t("webServiceSettings.build.concurrency", { n: concurrency }, concurrency) }}</p>
  </AdminCard>
</template>

<style scoped>
.build {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(140px, 1fr));
  gap: 12px;
  align-items: end;
  padding: 2px 16px 16px;
}

.build__field {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
}

.build__label {
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  font-weight: 600;
  line-height: var(--pg-line-aux);
  overflow-wrap: anywhere;
}

.build__note {
  margin: -4px 0 0;
  padding: 0 16px 14px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
</style>
