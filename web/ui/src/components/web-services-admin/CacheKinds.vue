<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import type { CacheScope, CacheUsage, RepositoryKind } from "@/api/webDependencies";
import { sayBytes } from "./amounts";
import { kindsIn } from "./cacheScope";

/** Which kinds of what is kept: a box for each, with how much there is of it
 *  in the part of the cache that is meant (all of it unless said). */
const props = defineProps<{ cache: CacheUsage; modelValue: RepositoryKind[]; disabled?: boolean; scope?: CacheScope }>();
const emit = defineEmits<{ "update:modelValue": [kinds: RepositoryKind[]] }>();
const { t, locale } = useI18n();

const rows = computed(() => kindsIn(props.cache, props.scope ?? "all").map((row) => ({
  kind: row.kind,
  name: t(`webServiceSettings.repos.name.${row.kind}`),
  size: row.entries ? sayBytes(t, String(locale.value), row.bytes) : t("webServiceSettings.cache.nothing"),
  empty: !row.entries,
})));
function toggle(kind: RepositoryKind, on: boolean) {
  emit("update:modelValue", rows.value.map((row) => row.kind).filter((other) => (other === kind ? on : props.modelValue.includes(other))));
}
</script>

<template>
  <ul class="kinds" :aria-label="t('webServiceSettings.cache.kinds')">
    <li v-for="row in rows" :key="row.kind">
      <el-checkbox :model-value="modelValue.includes(row.kind)" :disabled="disabled || row.empty" :data-kind="row.kind" @update:model-value="toggle(row.kind, !!$event)">{{ row.name }}</el-checkbox>
      <span class="kinds__size">{{ row.size }}</span>
    </li>
  </ul>
</template>

<style scoped>
/* Two to a row (62), each with how much there is of it. */
.kinds {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 2px 24px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.kinds li {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 32px;
}

.kinds__size {
  flex: none;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  font-variant-numeric: tabular-nums;
}
</style>
