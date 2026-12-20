<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import type { DependencyRow } from "./pluginDependencies";

const { t } = useI18n();
const props = defineProps<{ rows: DependencyRow[] }>();
const groups = computed(() => (["system", "sdk", "npm"] as const)
  .map(kind => ({ kind, items: props.rows.filter(row => row.kind === kind) }))
  .filter(group => group.items.length));
</script>

<template>
  <div class="dependency-list">
    <section v-for="group in groups" :key="group.kind">
      <h3>{{ group.kind === "system" ? t("pluginCenter.system") : group.kind === "sdk" ? "DSH SDK" : "npm" }}
        <span class="sub">{{ group.items.length }}</span>
      </h3>
      <ul>
        <li v-for="(item, index) in group.items" :key="index">
          <div class="package">
            <code>{{ item.name }}</code>
            <span v-if="item.version">{{ item.version }}</span>
            <span v-if="item.range && item.range !== item.version && item.range !== '*'" class="sub">{{ item.range }}</span>
          </div>
          <span class="cfg-status" :class="item.status === 'missing' ? 'is-bad' : item.status === 'download' || item.status === 'install' ? 'is-warn' : 'is-ok'">
            <span class="cfg-dot" />{{ t('pluginCenter.dependencyStatus.' + item.status) }}
          </span>
          <p v-if="item.users?.length" class="sub">{{ t("pluginCenter.usedBy", { names: item.users.join(", ") }) }}</p>
          <p v-if="item.detail" class="sub">{{ item.detail }}</p>
        </li>
      </ul>
    </section>
  </div>
</template>

<style scoped>
.dependency-list { display: grid; gap: 14px; overflow-wrap: anywhere; }
h3 {
  display: flex; align-items: baseline; gap: 8px;
  color: var(--el-text-color-primary); font-size: var(--pg-font-ui); font-weight: 550;
  margin: 0 0 6px;
}
ul {
  list-style: none; padding: 0; margin: 0;
  border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-control);
}
li {
  display: flex; align-items: baseline; flex-wrap: wrap; gap: 3px 10px; padding: 8px 12px;
  font-size: var(--pg-font-aux); line-height: var(--pg-line-aux);
}
li + li { border-top: 1px solid var(--el-border-color-extra-light); }
.package { display: flex; align-items: baseline; flex-wrap: wrap; gap: 2px 8px; flex: 1 1 9rem; min-width: 0; }
.package code { font-family: var(--pg-mono); color: var(--el-text-color-primary); }
.cfg-status { margin: 0; }
.sub { font-weight: 400; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); }
p.sub { margin: 0; flex-basis: 100%; }
</style>
