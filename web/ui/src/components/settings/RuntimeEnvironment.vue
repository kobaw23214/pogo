<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import type { RuntimeEnvironmentInfo } from "@/api/types";
import { PgButton, PgSegmented, toast } from "@/components/base";
import { ChevronLeft, ChevronRight, Package, Refresh, Search, Terminal } from "@/components/icons/lineIcons";
import StudioEntrySkeleton from "@/components/studio/StudioEntrySkeleton.vue";
import { groupInstallations, installationStatus, searchInventory, type RuntimeKind, type RuntimeStatus } from "./runtimeInventory";

const { t, locale } = useI18n();
const label = (key: string) => t("runtimeEnvironment." + key);
const data = shallowRef<RuntimeEnvironmentInfo>();
const controller = new AbortController();
const loading = ref(true);
const failed = ref(false);
const query = ref("");
const kind = ref<RuntimeKind>("all");
const container = ref("all");
const status = ref<RuntimeStatus>("all");
const page = ref(1);
const pageSize = 20;

const kinds = computed(() => [
  { value: "all", label: label("all") },
  { value: "command", label: label("tools"), icon: Terminal },
  { value: "python", label: label("python"), icon: Package },
] as const);
const inventory = computed(() => groupInstallations(data.value?.entries ?? []));
const containers = computed(() => [...new Set(inventory.value.map(row => row.container))]);
const filtered = computed(() => searchInventory(inventory.value, query.value, kind.value, container.value, status.value, label));
const pages = computed(() => Math.max(1, Math.ceil(filtered.value.length / pageSize)));
const rows = computed(() => filtered.value.slice((page.value - 1) * pageSize, page.value * pageSize));
const checked = computed(() => data.value && new Date(data.value.checked_at).toLocaleString(locale.value, { hour12: false }));
watch([kind, container, status, query], () => { page.value = 1; });
watch(pages, count => { page.value = Math.min(page.value, count); });

function reset() {
  query.value = "";
  kind.value = container.value = status.value = "all";
}

async function load(refresh: boolean) {
  if (refresh && loading.value) return;
  loading.value = true;
  failed.value = false;
  try {
    const result = await (refresh ? api.refreshRuntimeEnvironment : api.runtimeEnvironment)(controller.signal);
    if (controller.signal.aborted) return;
    data.value = result;
    if (!result.entries.some(entry => entry.container === container.value)) container.value = "all";
    if (refresh) toast(label("refreshed"));
  } catch {
    if (!controller.signal.aborted) failed.value = true;
  } finally {
    loading.value = false;
  }
}

onMounted(() => load(false));
onUnmounted(() => controller.abort());
</script>

<template>
  <section class="runtime" data-testid="runtime-environment" :aria-label="label('title')" :aria-busy="loading">
    <header>
      <div>
        <h2>{{ label("title") }}</h2>
        <p>{{ label("description") }}</p>
      </div>
      <PgButton data-testid="runtime-refresh" :loading="loading" @click="load(true)">
        <template #icon><Refresh /></template>
        {{ label(loading ? "refreshing" : "refresh") }}
      </PgButton>
    </header>
    <p v-if="failed" class="error" role="alert">{{ label("failed") }}</p>
    <StudioEntrySkeleton v-if="loading && !data" area="form" />
    <template v-if="data">
      <p v-if="data.plugin_status === 'offline' || data.plugin_status === 'partial'" class="warning" role="status">
        {{ label(data.plugin_status) }}
      </p>
      <div class="toolbar">
        <PgSegmented v-model="kind" :options="kinds" :label="label('title')" />
        <time :datetime="data.checked_at">{{ t("runtimeEnvironment.updated", { time: checked }) }}</time>
      </div>
      <div class="filters">
        <el-input v-model="query" clearable :prefix-icon="Search" :aria-label="label('search')" :placeholder="label('search')" />
        <el-select v-model="container" :aria-label="label('container')">
          <el-option value="all" :label="label('containers')" />
          <el-option v-for="name in containers" :key="name" :value="name" :label="name" />
        </el-select>
        <el-select v-model="status" :aria-label="label('status')">
          <el-option value="all" :label="label('statuses')" />
          <el-option v-for="key in ['installed','missing','available']" :key="key" :value="key" :label="label(key)" />
        </el-select>
      </div>
      <div class="results">
        <span role="status">{{ t("runtimeEnvironment.count", { total: filtered.length }) }}</span>
        <div v-if="pages > 1" class="pager">
          <PgButton variant="text" size="sm" :disabled="page === 1" :aria-label="label('previous')" @click="page--">
            <template #icon><ChevronLeft /></template>
          </PgButton>
          <span aria-live="polite">{{ t("runtimeEnvironment.page", { page, pages }) }}</span>
          <PgButton variant="text" size="sm" :disabled="page === pages" :aria-label="label('next')" @click="page++">
            <template #icon><ChevronRight /></template>
          </PgButton>
        </div>
      </div>
      <div v-if="!rows.length" class="empty">
        <p>{{ label("noMatches") }}</p>
        <PgButton size="sm" @click="reset">{{ label("reset") }}</PgButton>
      </div>
      <table v-else :aria-label="label('title')">
        <thead>
          <tr>
            <th v-for="key in ['name','version','status','container','mode']" :key="key" scope="col">{{ label(key) }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in rows" :key="[row.kind,row.container,row.name,row.version].join(':')">
            <th scope="row">
              <div class="name">
                <component :is="row.kind === 'python' ? Package : Terminal" :aria-label="label(row.kind === 'python' ? 'python' : 'tools')" />
                <code>{{ row.name }}</code>
              </div>
            </th>
            <td :data-label="label('version')">
              <code v-if="row.version || row.available_version">{{ row.version || row.available_version }}</code>
              <span v-else class="muted">{{ row.installed ? label("unknown") : "—" }}</span>
            </td>
            <td>
              <span class="state" :class="installationStatus(row)">{{ label(installationStatus(row)) }}</span>
              <small v-if="row.private">{{ label("private") }}</small>
            </td>
            <td :data-label="label('container')"><code>{{ row.container }}</code></td>
            <td :data-label="label('mode')">
              <span v-if="row.mode" class="mode" :class="row.mode">{{ label(row.mode) }}</span>
              <span v-else class="muted">—</span>
            </td>
          </tr>
        </tbody>
      </table>
    </template>
  </section>
</template>

<style scoped>
.runtime {
  box-sizing: border-box; container-type: inline-size; max-width: 1104px; padding: 20px 24px 32px;
  color: var(--el-text-color-primary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux);
}
header, .toolbar, .results, .pager, .name, .state { display: flex; align-items: center; gap: 8px; }
header, .toolbar, .results { justify-content: space-between; }
header { gap: 16px; }
h2 { margin: 0 0 4px; font-size: var(--pg-font-ui); font-weight: 600; }
p, time, .results, .muted, small { margin: 0; color: var(--el-text-color-secondary); }
.error, .warning { margin-top: 12px; color: var(--pg-warning-text); }
.error { color: var(--pg-danger-text); }
.toolbar { flex-wrap: wrap; margin: 20px 0 12px; }
.filters { display: grid; grid-template-columns: minmax(0,1fr) 13rem 9rem; gap: 10px; }
.results { min-height: 28px; margin: 8px 0; font-variant-numeric: tabular-nums; }
.pager { gap: 4px; }
.empty { display: grid; justify-items: center; gap: 12px; padding: 44px 0; }
table {
  width: 100%; table-layout: fixed; border-spacing: 0; border-radius: var(--pg-radius-control);
  border: 1px solid var(--el-border-color-light); overflow: hidden; overflow-wrap: anywhere;
}
th, td { padding: 12px; text-align: start; font-weight: 400; }
thead th { background: var(--el-fill-color-light); color: var(--el-text-color-regular); padding-block: 9px; }
thead th:first-child { width: 25%; }
thead th:nth-child(2) { width: 21%; }
thead th:nth-child(4) { width: 24%; }
tbody tr > * { border-top: 1px solid var(--el-border-color-lighter); }
tbody tr:hover { background: var(--el-fill-color-lighter); }
td, .name svg { color: var(--el-text-color-regular); }
.name svg { width: 16px; height: 16px; flex: none; }
code { font: inherit; font-family: var(--pg-mono); user-select: text; }
th code { font-weight: 550; }
.state { gap: 6px; color: var(--el-text-color-secondary); }
.state::before { content: ""; flex: none; width: 6px; height: 6px; border-radius: var(--pg-radius-full); background: currentColor; }
.installed { color: var(--pg-success-text); }
.available, .http { color: var(--pg-warning-text); }
.mode { background: var(--el-fill-color); border-radius: var(--pg-radius-tag); padding: 2px 6px; }
small { display: block; margin-inline-start: 12px; font-size: var(--pg-font-note); }
@container (max-width: 760px) {
  .filters { grid-template-columns: minmax(0, 3fr) minmax(0, 2fr); }
  .filters > :first-child { grid-column: 1 / -1; }
  table, tbody { display: block; }
  thead { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
  tbody tr { display: grid; grid-template-columns: 1fr auto; padding: 12px; gap: 6px; }
  tbody tr + tr { border-top: 1px solid var(--el-border-color-light); }
  tbody tr > * { padding: 0; border: none; }
  td:nth-child(3) { grid-area: 1 / 2; }
  td[data-label] { grid-column: 1 / -1; display: flex; align-items: baseline; justify-content: space-between; gap: 12px; }
  td[data-label]::before { content: attr(data-label); color: var(--el-text-color-secondary); flex: none; }
}
@container (max-width: 440px) {
  header { align-items: flex-start; gap: 8px; }
  .toolbar { margin-top: 12px; }
  .filters { gap: 8px; }
}
@media (max-width: 720px) { .runtime { padding: 16px 14px; } }
</style>
