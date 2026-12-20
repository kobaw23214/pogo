<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton } from "@/components/base";
import { usageApi, type UsageActivityRow } from "@/api/usage";
import { activityActive, activityCsv, activitySpan, activityTotal } from "@/agent/usageActivity";
import type { UsagePeriod } from "@/agent/usageSummary";

/**
 * What each account did over the usage page's period, for an administrator on
 * a server with accounts (docs/work-report.md, phase five; web/usage_activity.go):
 * numbers only, the accounts that did something first, and the table as a
 * CSV file for whoever the week's numbers go to.
 */
const props = defineProps<{
  period: UsagePeriod;
  /** The server's own today: the period ends on it. */
  today: string;
  /** The page's own id for the signed-in account, to say "you". */
  self: string;
}>();
const { t, locale } = useI18n();

const rows = ref<UsageActivityRow[]>([]);
const loading = ref(false);
const failure = ref("");
let controller: AbortController | undefined;

async function load() {
  controller?.abort();
  const mine = (controller = new AbortController());
  loading.value = true;
  failure.value = "";
  const span = activitySpan(props.today, props.period);
  try {
    const got = await usageApi.activity(span.from, span.to, mine.signal);
    if (!mine.signal.aborted) rows.value = got.rows ?? [];
  } catch (error) {
    if (!mine.signal.aborted) failure.value = t("usage.activity.failed", { error: (error as Error).message });
  } finally {
    if (controller === mine) loading.value = false;
  }
}
watch(() => [props.period, props.today], load, { immediate: true });
onBeforeUnmount(() => controller?.abort());

// The accounts that did something first, the most model calls first; the rest by name.
const shown = computed(() => [...rows.value].sort((a, b) => Number(activityActive(b)) - Number(activityActive(a)) || b.calls - a.calls));
const total = computed(() => activityTotal(rows.value));

function nameOf(row: UsageActivityRow): string {
  const name = !row.account ? t("usage.nobody") : row.name || t("usage.deletedAccount");
  return row.account === props.self && row.account ? t("usage.you", { name }) : name;
}
const number = (n: number) => n.toLocaleString(locale.value);
const cost = (row: UsageActivityRow) => (row.priced_calls ? row.cost.toFixed(2) : "—");
const withPart = (n: number, part: number) => (part ? t("usage.activity.part", { n: number(n), part: number(part) }) : number(n));

function download() {
  const header = ["account", "csvConversations", "csvStarted", "agents", "csvRuns", "csvRunsFailed", "csvVersions", "csvVersionsFailed", "calls", "csvTokens", "cost"]
    .map((key) => t(`usage.activity.${key}`));
  const span = activitySpan(props.today, props.period);
  const blob = new Blob([activityCsv(shown.value, header, nameOf, t("usage.activity.total"))], { type: "text/csv;charset=utf-8" });
  const a = document.createElement("a");
  a.href = URL.createObjectURL(blob);
  a.download = `pogo-activity-${span.from}-${span.to}.csv`;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(a.href), 0);
}
</script>

<template>
  <section class="activity" aria-labelledby="usage-activity-title" data-testid="usage-activity">
    <div class="activity__head">
      <h2 id="usage-activity-title" class="activity__h">{{ t("usage.activity.title") }}</h2>
      <span class="activity__space" />
      <PgButton size="sm" :disabled="!rows.length" data-testid="usage-activity-download" @click="download">{{ t("usage.activity.download") }}</PgButton>
    </div>
    <p class="activity__note">{{ t("usage.activity.note") }}</p>
    <p v-if="failure" class="activity__note is-error" role="alert">{{ failure }}</p>
    <table v-else-if="rows.length" class="activity__table" :aria-busy="loading || undefined" data-testid="usage-activity-table">
      <thead>
        <tr>
          <th scope="col">{{ t("usage.activity.account") }}</th>
          <th scope="col" class="num">{{ t("usage.activity.conversations") }}</th>
          <th scope="col" class="num">{{ t("usage.activity.agents") }}</th>
          <th scope="col" class="num">{{ t("usage.activity.runs") }}</th>
          <th scope="col" class="num">{{ t("usage.activity.versions") }}</th>
          <th scope="col" class="num">{{ t("usage.activity.calls") }}</th>
          <th scope="col" class="num is-extra">{{ t("usage.activity.tokens") }}</th>
          <th scope="col" class="num is-extra">{{ t("usage.activity.cost") }}</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="row in shown" :key="row.account" :class="{ 'is-idle': !activityActive(row) }" :data-account="row.account">
          <th scope="row" class="activity__name">{{ nameOf(row) }}</th>
          <td class="num">{{ withPart(row.conversations, row.started) }}</td>
          <td class="num">{{ number(row.agents) }}</td>
          <td class="num">{{ withPart(row.task_runs, row.task_failed) }}</td>
          <td class="num">{{ withPart(row.web_versions, row.web_failed) }}</td>
          <td class="num">{{ number(row.calls) }}</td>
          <td class="num is-extra">{{ number(row.tokens) }}</td>
          <td class="num is-extra">{{ cost(row) }}</td>
        </tr>
      </tbody>
      <tfoot>
        <tr>
          <th scope="row" class="activity__name">{{ t("usage.activity.total") }}</th>
          <td class="num">{{ withPart(total.conversations, total.started) }}</td>
          <td class="num">{{ number(total.agents) }}</td>
          <td class="num">{{ withPart(total.task_runs, total.task_failed) }}</td>
          <td class="num">{{ withPart(total.web_versions, total.web_failed) }}</td>
          <td class="num">{{ number(total.calls) }}</td>
          <td class="num is-extra">{{ number(total.tokens) }}</td>
          <td class="num is-extra">{{ cost(total) }}</td>
        </tr>
      </tfoot>
    </table>
  </section>
</template>

<style scoped>
/* The usage page's tables (ui-details 06): numbers to the right, a hairline between rows. */
.activity {
  max-width: 968px;
  margin-top: 28px;
}
.activity__head {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 4px;
}
.activity__h {
  margin: 0;
  font-size: var(--pg-font-body);
  line-height: var(--pg-line-body);
  font-weight: 600;
}
.activity__space {
  flex: 1;
}
.activity__note {
  margin: 0 0 12px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.activity__note.is-error {
  color: var(--pg-danger-text);
}
.activity__table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--pg-font-ui);
  line-height: 1.375rem;
}
.activity__table th,
.activity__table td {
  padding: 8px 12px;
  border-bottom: 1px solid var(--el-border-color-extra-light);
  text-align: left;
  vertical-align: baseline;
}
.activity__table thead th {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  font-weight: 600;
  border-bottom-color: var(--el-border-color-lighter);
}
.activity__table th:first-child,
.activity__table td:first-child {
  padding-left: 0;
}
.activity__table th:last-child,
.activity__table td:last-child {
  padding-right: 0;
}
.activity__table .num {
  text-align: right;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}
.activity__table tbody th {
  font-weight: 400;
}
.activity__table tfoot th,
.activity__table tfoot td {
  font-weight: 600;
  border-bottom: 0;
}
.activity__name {
  overflow-wrap: anywhere;
}
.activity__table tr.is-idle {
  color: var(--el-text-color-secondary);
}
@media (max-width: 599px) {
  .activity__table .is-extra {
    display: none;
  }
}
</style>
