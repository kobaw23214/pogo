<script setup lang="ts">
import { useI18n } from "vue-i18n";
import { PgButton } from "@/components/base";
import ContextRing from "./ContextRing.vue";

/**
 * The line above the input when the context is nearly full (ui-details 26):
 * one row in place of the banner — the ring, what is about to happen, and
 * the two things to do about it. It stays while it applies; forgetting it is
 * how a turn dies.
 *
 * `automatic` is whether the conversation will be compacted without being
 * asked: the server's default. Without it the line says what the user has to
 * do instead of promising something that will not happen.
 */
withDefaults(defineProps<{ percent: number | null; automatic?: boolean; busy?: boolean; compacting?: boolean }>(), { automatic: true, busy: false, compacting: false });
const emit = defineEmits<{ compact: []; newSession: [] }>();
const { t } = useI18n();
</script>

<template>
  <div class="context-warn" role="status" data-testid="context-warn">
    <ContextRing class="ring" :percent="percent" />
    <span class="text">{{ automatic ? t("contextUsage.warn") : t("contextUsage.warnManual") }}</span>
    <span class="acts">
      <PgButton size="sm" :disabled="busy" :loading="compacting" data-testid="context-warn-compact" @click="emit('compact')">{{ t("contextUsage.compactNow") }}</PgButton>
      <PgButton size="sm" variant="text" data-testid="context-warn-new" @click="emit('newSession')">{{ t("contextUsage.newSession") }}</PgButton>
    </span>
  </div>
</template>

<style scoped>
.context-warn {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px 10px;
  min-height: 40px;
  box-sizing: border-box;
  padding: 5px 8px 5px 12px;
  border: 1px solid color-mix(in srgb, var(--el-color-danger) 45%, transparent);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.ring { color: var(--pg-danger-text); }
.text {
  flex: 1 1 200px;
  min-width: 0;
}
.acts {
  display: inline-flex;
  flex: none;
  align-items: center;
  gap: 4px;
  margin-left: auto;
}
</style>
