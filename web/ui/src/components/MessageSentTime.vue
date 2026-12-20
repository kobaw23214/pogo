<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { formatMoment, formatSentTime } from "@/agent/timeText";
import { vTip } from "./base/tip";

/**
 * A message's send time, centred above it.
 *
 * `quiet`: the time is not drawn (a group conversation draws one per run of
 * messages, agent/roomTimes.ts). It stays in the page for a screen reader;
 * the message itself shows it to a pointer that rests on it.
 */
const props = defineProps<{ ts?: number; quiet?: boolean }>();
const { locale } = useI18n();
const stamp = computed(() => {
  const ts = props.ts;
  if (ts === undefined) return null;
  const text = formatSentTime(ts, Date.now(), locale.value);
  return text ? { text, datetime: new Date(ts).toISOString(), detail: formatMoment(ts, locale.value) } : null;
});
</script>

<template>
  <time v-if="stamp && quiet" class="pg-sr-only" :datetime="stamp.datetime" data-testid="message-sent-time-quiet">{{ stamp.text }}</time>
  <time v-else-if="stamp" class="message-sent-time" :datetime="stamp.datetime" v-tip="stamp.detail">{{ stamp.text }}</time>
</template>

<style scoped>
.message-sent-time {
  display: block;
  width: fit-content;
  max-width: 100%;
  margin: 0 auto 8px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  font-variant-numeric: tabular-nums;
  text-align: center;
}
</style>
