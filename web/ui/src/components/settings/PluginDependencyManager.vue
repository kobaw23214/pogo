<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef } from "vue";
import { useI18n } from "vue-i18n";
import { pluginRequest } from "@/api/client";
import { PgButton } from "@/components/base";
import StudioEntrySkeleton from "@/components/studio/StudioEntrySkeleton.vue";
import PluginDependencyList from "./PluginDependencyList.vue";
import PluginRegistry from "./PluginRegistry.vue";
import { inventoryRows, type DependencyInventory, type Registry } from "./pluginDependencies";

const { t } = useI18n();
const registry = defineModel<Registry>({ required: true });
const data = shallowRef<DependencyInventory>();
const query = ref("");
const error = ref("");
const loading = ref(false);
const controller = new AbortController();
const rows = computed(() => data.value ? inventoryRows(data.value) : []);
const filtered = computed(() => {
  const term = query.value.trim().toLowerCase();
  if (!term) return rows.value;
  return rows.value.filter(row => [row.name, row.kind, row.version, ...row.users ?? []]
    .some(value => value.toLowerCase().includes(term)));
});

async function load() {
  loading.value = true;
  error.value = "";
  try {
    data.value = await pluginRequest<DependencyInventory>("dependencies", undefined, controller.signal);
  } catch (err) {
    error.value = err instanceof Error ? err.message : String(err);
  } finally {
    loading.value = false;
  }
}

onMounted(load);
onUnmounted(() => controller.abort());
</script>

<template>
  <div class="inventory">
    <PluginRegistry v-model="registry" />
    <div class="search">
      <el-input v-model="query" clearable :placeholder="t('pluginCenter.search')" :aria-label="t('pluginCenter.search')" />
      <PgButton :loading="loading" @click="load">{{ t("pluginCenter.refresh") }}</PgButton>
    </div>
    <p v-if="error" role="alert">{{ error }}</p>
    <StudioEntrySkeleton v-if="!data && loading" area="form" />
    <template v-if="data">
      <template v-for="plugin in data.plugins" :key="plugin.id">
        <p v-if="plugin.error" role="alert">{{ plugin.id }} · {{ plugin.error }}</p>
      </template>
      <PluginDependencyList v-if="filtered.length" :rows="filtered" />
      <p v-else>{{ t("pluginCenter.noMatches") }}</p>
    </template>
  </div>
</template>

<style scoped>
.inventory { display: grid; gap: 16px; grid-template-columns: minmax(0,1fr); }
.search { display: flex; gap: 8px; }
p { margin: 0; font-size: var(--pg-font-aux); color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
p[role="alert"] { color: var(--pg-danger-text); }
</style>
