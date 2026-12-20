<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from "vue";
import { useI18n } from "vue-i18n";
import { formatSize } from "@/agent/fileRows";
import { formatClock, formatMoment, formatSentTime } from "@/agent/timeText";
import type { EgressLog, EgressLogEntry } from "@/api/webEgress";
import { failureText } from "@/api/webServiceErrors";
import { PgButton, vTip } from "@/components/base";
import { LOG_REASONS, logResult, logTarget, logTone, type LogResult } from "./egress";

/**
 * What a service reached outside, and what it was kept from (docs/design/web-services-egress.md §6):
 * the sums of the last 24 hours, then a line a minute and a target, newest first. Read once it is shown,
 * which is when it is opened: on a service's 配置, and on a row of the settings' card.
 *
 * As the egress gateway logs them: the sums go by whole hours from the hour a day back, so they are said
 * to be the last 24 hours and no more; a line of a connection kept open has a count of 0 in the minutes after
 * its first, and says only what it moved; one that was allowed and did not get through was not turned away.
 */
const props = defineProps<{ read: (signal: AbortSignal) => Promise<EgressLog> }>();
const { t, locale } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}, count?: number) => count === undefined ? t(`webServicePanel.${key}`, params) : t(`webServicePanel.${key}`, params, count);

/** As many lines as are shown before the rest is asked for. */
const FIRST = 50;
const log = shallowRef<EgressLog | null>(null), error = ref(""), loading = ref(false), all = ref(false);
let controller: AbortController | undefined;
async function load() {
  controller?.abort();
  const abort = new AbortController();
  controller = abort; loading.value = true; error.value = "";
  try { const answer = await props.read(abort.signal); if (!abort.signal.aborted) log.value = answer; }
  catch (cause) { if (!abort.signal.aborted) error.value = failureText(cause); }
  finally { if (controller === abort) loading.value = false; }
}
onMounted(() => { void load(); });
onBeforeUnmount(() => controller?.abort());

const now = () => Date.now();
const size = (bytes: number) => formatSize(bytes, locale.value);
const summary = computed(() => {
  const sums = log.value?.summary;
  return sums ? say("reach.log.day", { allowed: sums.allowed, denied: sums.denied, sent: size(sums.bytes_out), received: size(sums.bytes_in) }) : "";
});
/** "允许", "仍在传输", "允许了，但没连上", "拦下：不在名单里". */
function resultText(result: LogResult): string {
  if (result.kind === "allowed" || result.kind === "ongoing") return say(`reach.log.${result.kind}`);
  if (result.kind === "notThrough") return say(`reach.log.notThrough.${result.reason}`);
  const denied = say("reach.log.denied");
  if (!result.reason) return denied;
  const why = (LOG_REASONS as readonly string[]).includes(result.reason) ? say(`reach.log.reason.${result.reason}`) : result.reason;
  return `${denied}${say("colon")}${why}`;
}
const entries = computed(() => log.value?.entries ?? []);
const rows = computed(() => (all.value ? entries.value : entries.value.slice(0, FIRST)).map((entry, index) => {
  const at = Date.parse(entry.at), target = logTarget(entry);
  // Today's minutes by their clock; older ones say their day as well.
  const today = new Date(at).toDateString() === new Date(now()).toDateString();
  const bytes = [entry.bytes_out ? say("reach.log.sent", { size: size(entry.bytes_out) }) : "", entry.bytes_in ? say("reach.log.received", { size: size(entry.bytes_in) }) : ""].filter(Boolean).join(" · ");
  return {
    key: `${index}:${entry.at}:${entry.kind}:${target.name}:${target.address}`, entry, tone: logTone(entry), ...target,
    when: today ? formatClock(at, locale.value) : formatSentTime(at, now(), locale.value), moment: formatMoment(at, locale.value),
    // A count of 0 is a connection that went on: it is not said to have been made again.
    count: entry.count > 0 ? entry.count : 0, result: resultText(logResult(entry)), bytes,
  };
}));
const dns = (entry: EgressLogEntry) => entry.kind === "dns";
</script>

<template>
  <div class="log" data-testid="web-service-reach-log">
    <p v-if="!log && !error" class="note" role="status">{{ say('loading') }}</p>
    <div v-else-if="!log" class="failed">
      <span class="note bad" role="alert">{{ say('reach.log.failed', { reason: error }) }}</span>
      <PgButton size="sm" :loading="loading" @click="load">{{ say('retry') }}</PgButton>
    </div>
    <template v-else>
      <p v-if="!log.available" class="note warn" data-testid="web-service-reach-log-unavailable">{{ say('reach.log.unavailable') }}</p>
      <template v-else>
        <p class="summary" data-testid="web-service-reach-log-summary">{{ summary }}</p>
        <p v-if="!entries.length" class="note">{{ say('reach.log.none') }}</p>
        <ul v-else class="rows" :aria-label="say('reach.log.list')">
          <li v-for="row in rows" :key="row.key" class="entry" :class="`is-${row.tone}`" data-testid="web-service-reach-log-row">
            <span class="first">
              <time v-tip="row.moment" class="when" :datetime="row.entry.at">{{ row.when }}</time>
              <span class="target">
                <span v-if="row.name" class="name">{{ row.name }}</span>
                <span v-if="row.address" class="address">{{ row.address }}</span>
                <span v-if="dns(row.entry)" class="tag">{{ say('reach.log.dns') }}</span>
              </span>
              <span v-if="row.count" class="count"><span aria-hidden="true">×{{ row.count }}</span><span class="pg-sr-only">{{ say('reach.log.times', { n: row.count }, row.count) }}</span></span>
            </span>
            <span class="second">
              <span class="result">{{ row.result }}</span>
              <span v-if="row.bytes" class="bytes">{{ row.bytes }}</span>
            </span>
          </li>
        </ul>
        <PgButton v-if="!all && entries.length > FIRST" variant="text" size="sm" class="all" data-testid="web-service-reach-log-all" @click="all = true">{{ say('reach.log.all', { n: entries.length }, entries.length) }}</PgButton>
      </template>
    </template>
  </div>
</template>

<style scoped>
.log { display: flex; flex-direction: column; min-width: 0; font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.note { margin: 6px 0 0; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.note.warn { color: var(--pg-warning-text); }
.note.bad { color: var(--pg-danger-text); }
.failed { display: flex; align-items: center; gap: 8px; margin-top: 6px; }
.failed .note { flex: 1 1 auto; min-width: 0; margin: 0; }
.summary { margin: 6px 0 4px; color: var(--el-text-color-regular); overflow-wrap: anywhere; font-variant-numeric: tabular-nums; }
.rows { margin: 0; padding: 0; list-style: none; }
.entry { display: flex; flex-direction: column; gap: 2px; padding: 6px 0; border-bottom: 1px solid var(--el-border-color-extra-light); min-width: 0; }
.entry:last-child { border-bottom: 0; }
.first, .second { display: flex; align-items: baseline; gap: 8px; min-width: 0; }
.when { flex: 0 0 auto; min-width: 44px; color: var(--el-text-color-secondary); font-variant-numeric: tabular-nums; white-space: nowrap; }
.target { flex: 1 1 auto; display: flex; align-items: baseline; gap: 6px; min-width: 0; font-family: var(--pg-mono); color: var(--el-text-color-primary); }
.name, .address { flex: 0 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.address { color: var(--el-text-color-secondary); }
.tag { flex: none; padding: 0 5px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color-light); color: var(--el-text-color-regular); font-family: inherit; font-size: var(--pg-font-note); }
.count { flex: none; color: var(--el-text-color-secondary); font-variant-numeric: tabular-nums; white-space: nowrap; }
.second { flex-wrap: wrap; row-gap: 0; padding-left: 52px; }
.result { min-width: 0; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.is-bad .result { color: var(--pg-danger-text); }
.is-warn .result { color: var(--pg-warning-text); }
.bytes { color: var(--el-text-color-secondary); font-variant-numeric: tabular-nums; white-space: nowrap; }
.all { align-self: flex-start; margin-top: 4px; }
@media (max-width: 599px) {
  .second { padding-left: 0; }
  .all { min-height: 44px; }
}
</style>
