<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import type { CacheScope, CacheUsage } from "@/api/webDependencies";
import { sayBytes } from "./amounts";
import { amountIn } from "./cacheScope";

/** Which part of the cache (ui-details 62): a radio of each, with how much
 *  there is of it beside it, in the order and with the words of the dialog. */
const props = defineProps<{ cache: CacheUsage; scopes: readonly CacheScope[]; words: string; disabled?: boolean; label: string }>();
const model = defineModel<CacheScope>({ required: true });
const { t, locale } = useI18n();
const rows = computed(() => props.scopes.map((value) => ({ value, label: t(`${props.words}.${value}`), size: sayBytes(t, String(locale.value), amountIn(props.cache, value).bytes) })));
</script>

<template>
  <el-radio-group v-model="model" class="scopes" :disabled="disabled" :aria-label="label">
    <el-radio v-for="row in rows" :key="row.value" :value="row.value" class="scopes__row" :data-scope="row.value">
      <span class="scopes__name">{{ row.label }}</span><span class="scopes__size">{{ row.size }}</span>
    </el-radio>
  </el-radio-group>
</template>

<style scoped>
.scopes {
  display: flex;
  flex-direction: column;
  align-items: stretch;
}

.scopes__row {
  width: 100%;
  height: 28px;
  margin-right: 0;
}

.scopes__row :deep(.el-radio__label) {
  display: flex;
  flex: 1 1 auto;
  justify-content: space-between;
  gap: 12px;
  min-width: 0;
}

.scopes__name {
  color: var(--el-text-color-primary);
}

.scopes__size {
  flex: none;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  font-variant-numeric: tabular-nums;
}
</style>
