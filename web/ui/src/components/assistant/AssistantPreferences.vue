<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import type { Exchange } from "@/agent/exchanges";
import { preferenceOfCall, type PreferenceChange } from "@/agent/assistantMode";

// The preferences the assistant saved or deleted in one exchange
// (docs/assistant-mode-p0.md), shown under its answer like the hand-off rows:
// what it will keep in mind is never only in its words. The 记忆与偏好 page
// lists every preference, where the user can delete it.
const props = defineProps<{ exchange: Exchange; agentId: string }>();
const { t } = useI18n();

const rows = computed<PreferenceChange[]>(() => {
  const seen = new Map<string, PreferenceChange>();
  for (const call of props.exchange.turns.flatMap(turn => turn.calls)) {
    const change = preferenceOfCall(call);
    if (change) seen.set(change.id, change); // the last change of an id wins
  }
  return [...seen.values()];
});

</script>

<template>
  <div v-if="rows.length" class="assistant-prefs" data-testid="assistant-preferences">
    <div v-for="row in rows" :key="row.id" class="apr" :class="`apr-${row.action}`" :data-pref-id="row.id">
      <div class="apr-head">
        <span class="apr-icon" aria-hidden="true">✎</span>
        <span class="apr-verb">{{ row.action === "save" ? t("assistantMode.prefSaved") : t("assistantMode.prefDeleted") }}</span>
        <span class="apr-title">{{ t("assistantMode.sessionName", { name: row.title }) }}</span>
      </div>
      <p v-if="row.text" class="apr-text">{{ row.text }}</p>
    </div>
  </div>
</template>

<style scoped>
.assistant-prefs{display:flex;flex-direction:column;gap:6px;margin:8px 0 2px}
.apr{display:flex;flex-direction:column;gap:4px;max-width:560px;padding:8px 13px;border:1px dashed var(--el-border-color);border-radius:var(--pg-radius-card);background:var(--el-bg-color);font-size:0.8125rem}
.apr-head{display:flex;align-items:center;gap:7px;flex-wrap:wrap;font-size:var(--pg-font-aux)}
.apr-icon{color:var(--pg-accent-text)}
.apr-delete .apr-icon{color:var(--el-text-color-secondary)}
.apr-verb{color:var(--el-text-color-regular)}
.apr-title{font-weight:600;color:var(--el-text-color-primary);min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;max-width:320px}
.apr-text{margin:0;color:var(--el-text-color-secondary);line-height:1.6;white-space:pre-wrap;overflow-wrap:anywhere}
</style>
