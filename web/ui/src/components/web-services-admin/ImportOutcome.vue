<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import type { ImportResult } from "@/api/webDependencies";
import { Check, Warning } from "@/components/icons/lineIcons";
import { importLines } from "./importWords";

/** What became of an import (ui-details 63 ③): first whether it was taken and
 *  where it went, then a line of each outcome, what builds may miss, and that
 *  builds can use it now. `base`: it went into the base library. */
const props = defineProps<{ result: ImportResult; base?: boolean }>();
const { t, locale } = useI18n();
const say = (key: string) => t(`webServiceSettings.cache.importing.${key}`);
const lines = computed(() => importLines(t, String(locale.value), props.result, props.base));
</script>

<template>
  <div class="outcome" role="status" data-testid="ws-admin-cache-import-result">
    <p class="outcome__head"><Check class="outcome__mark" aria-hidden="true" />{{ say(base ? "doneBase" : "doneCache") }}</p>
    <ul class="outcome__lines">
      <li v-for="line in lines" :key="line.text" :class="{ 'is-warn': !line.ok }">
        <component :is="line.ok ? Check : Warning" class="mark" aria-hidden="true" /><span>{{ line.text }}</span>
      </li>
    </ul>
    <p class="outcome__next">{{ say(base ? "usableBase" : "usableCache") }}</p>
  </div>
</template>

<style scoped>
.outcome {
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.outcome__head {
  display: flex;
  align-items: center;
  gap: 10px;
  margin: 0 0 12px;
  font-size: var(--pg-font-ui);
  font-weight: 600;
  line-height: var(--pg-line-ui);
}

.outcome__mark {
  flex: none;
  width: 16px;
  height: 16px;
  color: var(--pg-success-text);
}

.outcome__lines {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.outcome__lines li {
  display: flex;
  align-items: flex-start;
  gap: 8px;
}

.outcome__lines span {
  min-width: 0;
  overflow-wrap: anywhere;
}

.mark {
  flex: none;
  width: 14px;
  height: 14px;
  margin-top: 3px;
  color: var(--pg-success-text);
}

.outcome__lines li.is-warn {
  color: var(--pg-warning-text);
}

.outcome__lines li.is-warn .mark {
  color: var(--pg-warning-text);
}

.outcome__next {
  margin: 12px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
</style>
