<script setup lang="ts">
/**
 * What the usage page shows, drawn from one answer of GET /api/usage and one
 * of GET /api/usage/lines (UsagePage.vue asks; this only draws). Numbers
 * first, the way Claude Code's /usage does it: tokens, calls, model time and
 * what they come to, then a sentence or two on where most of it went, then
 * the same split by Agent, by model and — for an administrator looking at
 * everyone — by account. Last, the providers with quotas and how far each
 * window is used; an administrator sets the quotas there.
 */
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton } from "@/components/base";
// The status words with their dot, as the configuration pages draw them.
import "../settings/configPanels.scss";
import type { UsageLine, UsageLines, UsageReport, UsageWindow } from "@/api/usage";
import { formatClock, formatDuration, formatRelativeTime } from "@/agent/timeText";
import {
  alertWindows,
  cacheShare,
  costCoverage,
  formatCost,
  formatCount,
  formatMetric,
  formatPercentOf,
  formatShare,
  formatTokens,
  groupRows,
  labelOf,
  leading,
  modelKey,
  rowsIn,
  share,
  splitModelKey,
  sumOf,
  tokensOf,
  windowSpan,
  type UsageGroup,
  type UsagePeriod,
} from "@/agent/usageSummary";

const props = defineProps<{
  report: UsageReport;
  lines: UsageLines | null;
  period: UsagePeriod;
  /** One account's id, or undefined for everyone the caller may see. */
  account?: string;
  /** For tests: the moment "since" is written against. */
  now?: number;
}>();
const emit = defineEmits<{ edit: [line: string] }>();

const { t, locale } = useI18n();
const lang = computed(() => String(locale.value));
const admin = computed(() => props.report.admin);

const periodLabel = computed(() => t(`usage.${props.period}`));
const rows = computed(() => rowsIn(props.report.rows, props.report.today, props.period, props.account));
const total = computed(() => sumOf(rows.value));
const byAgent = computed(() => groupRows(rows.value, (row) => row.agent ?? ""));
const byModel = computed(() => groupRows(rows.value, modelKey));
const byAccount = computed(() => groupRows(rows.value, (row) => row.account ?? ""));
const showAccounts = computed(() => admin.value && props.report.accounts_enabled && props.account === undefined && byAccount.value.length > 1);

function agentName(id: string): string {
  if (!id) return t("usage.noAgent");
  const name = labelOf(props.report.agents, id);
  if (name === "") return t("usage.deletedAgent");
  return name ?? id;
}

function accountName(id: string): string {
  if (!id) return t("usage.nobody");
  const name = labelOf(props.report.accounts, id);
  const shown = name === "" ? t("usage.deletedAccount") : name ?? id;
  return id === props.report.self ? t("usage.you", { name: shown }) : shown;
}

function modelName(key: string): string {
  return splitModelKey(key).model || t("usage.unknownModel");
}

/** The heading over the numbers: the period, and whose when it is one account's. */
const totalTitle = computed(() => (props.account === undefined || !admin.value
  ? periodLabel.value
  : t("usage.whose", { name: accountName(props.account), period: periodLabel.value })));

const timeText = computed(() => {
  const ms = total.value.ms;
  return formatDuration(ms, lang.value) || (ms > 0 ? t("usage.underSecond") : "—");
});
const cost = computed(() => costCoverage(total.value));
const costText = computed(() => (cost.value === "none" ? "—" : formatCost(total.value.cost, lang.value)));
const costNote = computed(() => (cost.value === "none"
  ? t("usage.costNone")
  : cost.value === "partial"
    ? t("usage.costPartial", { priced: formatCount(total.value.priced_calls, lang.value), calls: formatCount(total.value.calls, lang.value) })
    : t("usage.costUnit")));

/** "Where it went": up to four short sentences, the biggest part of each split. */
const whyFacts = computed(() => {
  const facts: string[] = [];
  const sum = total.value;
  if (!sum.calls) return facts;
  if (showAccounts.value) {
    const top = leading(byAccount.value, sum);
    if (top) facts.push(t("usage.why.account", { name: accountName(top.key), share: formatShare(top.share, lang.value) }));
  }
  const agent = leading(byAgent.value, sum);
  if (agent) facts.push(t("usage.why.agent", { name: agentName(agent.key), share: formatShare(agent.share, lang.value) }));
  else if (byAgent.value.length === 1 && byAgent.value[0]!.key) facts.push(t("usage.why.onlyAgent", { name: agentName(byAgent.value[0]!.key) }));
  const model = leading(byModel.value, sum);
  if (model) facts.push(t("usage.why.model", { name: modelName(model.key), share: formatShare(model.share, lang.value) }));
  else if (byModel.value.length === 1) facts.push(t("usage.why.onlyModel", { name: modelName(byModel.value[0]!.key) }));
  const cached = cacheShare(sum);
  if (cached !== null && sum.cache_read > 0) facts.push(t("usage.why.cache", { share: formatShare(cached, lang.value) }));
  return facts;
});

interface TableRow {
  key: string;
  name: string;
  sub?: string;
  tokens: string;
  share: string;
  calls: string;
  time: string;
  cost: string;
}

function tableRows(groups: readonly UsageGroup[], name: (key: string) => string, sub?: (key: string) => string): TableRow[] {
  const whole = tokensOf(total.value);
  return groups.map((g) => ({
    key: g.key,
    name: name(g.key),
    sub: sub?.(g.key) || undefined,
    tokens: formatTokens(tokensOf(g.sum), lang.value),
    share: formatShare(share(tokensOf(g.sum), whole), lang.value),
    calls: formatCount(g.sum.calls, lang.value),
    time: formatDuration(g.sum.ms, lang.value) || "—",
    cost: costCoverage(g.sum) === "none" ? "—" : formatCost(g.sum.cost, lang.value),
  }));
}

const tables = computed(() => {
  const out: { id: string; title: string; column: string; rows: TableRow[] }[] = [];
  if (showAccounts.value) out.push({ id: "accounts", title: t("usage.byAccount"), column: t("usage.col.account"), rows: tableRows(byAccount.value, accountName) });
  out.push({ id: "agents", title: t("usage.byAgent"), column: t("usage.col.agent"), rows: tableRows(byAgent.value, agentName) });
  out.push({ id: "models", title: t("usage.byModel"), column: t("usage.col.model"), rows: tableRows(byModel.value, modelName, (key) => splitModelKey(key).line) });
  return out;
});

// ── The providers ───────────────────────────────────────────────────────────

/** An administrator sees every provider; anyone else the ones with quotas,
 *  which are the only ones the server lists for them. */
const linesAdmin = computed(() => !!props.lines?.admin);
const shownLines = computed<UsageLine[]>(() => (props.lines?.lines ?? []).filter((line) => linesAdmin.value || line.windows.length > 0));
const warnPercent = computed(() => formatPercentOf(props.lines?.warn_percent ?? 80, lang.value));
const alerts = computed(() => alertWindows((props.lines?.lines ?? []).flatMap((line) => line.windows)));
const anyOver = computed(() => alerts.value.some((w) => w.state === "over"));

function spanText(hours: number): string {
  const span = windowSpan(hours);
  return t(span.unit === "days" ? "usage.days" : "usage.hours", { n: span.n }, span.n);
}

function windowLabel(w: UsageWindow): string {
  return t("usage.windowLabel", { span: spanText(w.hours), metric: t(`usage.metric.${w.metric}`) });
}

function windowName(w: UsageWindow): string {
  return t("usage.windowName", { line: w.line, span: spanText(w.hours), metric: t(`usage.metric.${w.metric}`) });
}

function fill(w: UsageWindow): string {
  return `${Math.max(0, Math.min(100, w.percent))}%`;
}

function amounts(w: UsageWindow): string {
  return t("usage.usedOf", { used: formatMetric(w.metric, w.used ?? 0, lang.value), limit: formatMetric(w.metric, w.limit ?? 0, lang.value) });
}

function sinceText(ts: number): string {
  const now = props.now ?? Date.now();
  const sameDay = new Date(ts).toDateString() === new Date(now).toDateString();
  return t("usage.since", { time: sameDay ? formatClock(ts, lang.value) : formatRelativeTime(ts, now, lang.value) });
}

const STATUS_CLASS = { ok: "is-ok", warn: "is-warn", over: "is-bad" } as const;

defineExpose({ alertTitle: computed(() => (anyOver.value
  ? t("usage.alertOver", { n: alerts.value.length }, alerts.value.length)
  : t("usage.alertWarn", { n: alerts.value.length, percent: warnPercent.value }, alerts.value.length))) });
</script>

<template>
  <div class="usage-report">
    <!-- A window past the line: said first, in words, with the time it crossed. -->
    <div v-if="alerts.length" class="usage-alert" :class="{ 'is-over': anyOver }" data-testid="usage-alert">
      <p class="usage-alert__title">
        {{ anyOver ? t("usage.alertOver", { n: alerts.length }, alerts.length) : t("usage.alertWarn", { n: alerts.length, percent: warnPercent }, alerts.length) }}
      </p>
      <ul class="usage-alert__list">
        <li v-for="w in alerts" :key="w.id">
          {{ windowName(w) }} · {{ formatPercentOf(w.percent, lang) }}<template v-if="w.since"> · {{ sinceText(w.since) }}</template>
        </li>
      </ul>
    </div>

    <section class="usage-section" aria-labelledby="usage-total-title">
      <h2 id="usage-total-title" class="usage-h">{{ totalTitle }}</h2>
      <div v-if="!rows.length" class="usage-empty" data-testid="usage-empty">
        <p class="usage-empty__title">{{ t("usage.empty") }}</p>
        <p class="usage-note">{{ t("usage.emptyHint") }}</p>
      </div>
      <template v-else>
        <dl class="usage-tiles" data-testid="usage-tiles">
          <div class="usage-tile">
            <dt class="usage-tile__label">{{ t("usage.tile.tokens") }}</dt>
            <dd class="usage-tile__value" data-testid="usage-tokens">{{ formatTokens(tokensOf(total), lang) }}</dd>
            <dd class="usage-tile__note">{{ t("usage.inOut", { input: formatTokens(total.input, lang), output: formatTokens(total.output, lang) }) }}</dd>
          </div>
          <div class="usage-tile">
            <dt class="usage-tile__label">{{ t("usage.tile.calls") }}</dt>
            <dd class="usage-tile__value" data-testid="usage-calls">{{ formatCount(total.calls, lang) }}</dd>
            <dd v-if="total.subagent_calls" class="usage-tile__note">{{ t("usage.subagentCalls", { n: formatCount(total.subagent_calls, lang) }) }}</dd>
          </div>
          <div class="usage-tile">
            <dt class="usage-tile__label">{{ t("usage.tile.time") }}</dt>
            <dd class="usage-tile__value">{{ timeText }}</dd>
          </div>
          <div class="usage-tile">
            <dt class="usage-tile__label">{{ t("usage.tile.cost") }}</dt>
            <dd class="usage-tile__value" data-testid="usage-cost">{{ costText }}</dd>
            <dd class="usage-tile__note" data-testid="usage-cost-note">{{ costNote }}</dd>
          </div>
        </dl>

        <div v-if="whyFacts.length" class="usage-why" data-testid="usage-why">
          <h3 class="usage-why__title">{{ t("usage.whyTitle") }}</h3>
          <ul class="usage-why__list">
            <li v-for="fact in whyFacts" :key="fact">{{ fact }}</li>
          </ul>
        </div>
      </template>
    </section>

    <section v-for="table in rows.length ? tables : []" :key="table.id" class="usage-section" :aria-labelledby="`usage-${table.id}-title`">
      <h2 :id="`usage-${table.id}-title`" class="usage-h">{{ table.title }}</h2>
      <table class="usage-table" :aria-labelledby="`usage-${table.id}-title`" :data-testid="`usage-table-${table.id}`">
        <thead>
          <tr>
            <th scope="col" class="usage-table__name">{{ table.column }}</th>
            <th scope="col" class="num">{{ t("usage.col.tokens") }}</th>
            <th scope="col" class="num">{{ t("usage.col.share") }}</th>
            <th scope="col" class="num">{{ t("usage.col.calls") }}</th>
            <th scope="col" class="num is-extra">{{ t("usage.col.time") }}</th>
            <th scope="col" class="num is-extra">{{ t("usage.col.cost") }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in table.rows" :key="row.key">
            <th scope="row" class="usage-table__name">
              <span class="usage-table__label">{{ row.name }}</span>
              <span v-if="row.sub" class="usage-table__sub">{{ row.sub }}</span>
            </th>
            <td class="num">{{ row.tokens }}</td>
            <td class="num">{{ row.share }}</td>
            <td class="num">{{ row.calls }}</td>
            <td class="num is-extra">{{ row.time }}</td>
            <td class="num is-extra">{{ row.cost }}</td>
          </tr>
        </tbody>
      </table>
    </section>

    <section v-if="shownLines.length || linesAdmin" class="usage-section" aria-labelledby="usage-lines-title" data-testid="usage-lines">
      <h2 id="usage-lines-title" class="usage-h">{{ t("usage.lines.title") }}</h2>
      <p class="usage-note">{{ linesAdmin ? t("usage.lines.descAdmin", { percent: warnPercent }) : t("usage.lines.desc") }}</p>
      <p v-if="!shownLines.length" class="usage-note">{{ t("usage.lines.none") }}</p>
      <ul v-else class="usage-lines">
        <li v-for="line in shownLines" :key="line.line" class="usage-line" :data-line="line.line">
          <div class="usage-line__head">
            <h3 class="usage-line__name">{{ line.line }}</h3>
            <span v-if="linesAdmin && line.configured === false" class="usage-tag">{{ t("usage.lines.gone") }}</span>
            <span class="usage-space" />
            <PgButton
              v-if="linesAdmin && line.configured !== false"
              size="sm"
              :aria-label="t('usage.lines.editFor', { line: line.line })"
              :data-testid="`usage-edit-${line.line}`"
              @click="emit('edit', line.line)"
            >{{ t("usage.lines.edit") }}</PgButton>
          </div>
          <p v-if="!line.windows.length" class="usage-note usage-line__none">{{ t("usage.lines.noQuota") }}</p>
          <ul v-else class="usage-meters">
            <li v-for="w in line.windows" :key="w.id" class="usage-meter" :class="`is-${w.state}`" :data-window="w.id">
              <span class="usage-meter__name">{{ windowLabel(w) }}</span>
              <!-- The bar repeats the figure beside it; the words carry it for a reader. -->
              <span class="usage-meter__bar" aria-hidden="true"><span class="usage-meter__fill" :style="{ width: fill(w) }" /></span>
              <span class="usage-meter__figure">{{ formatPercentOf(w.percent, lang) }}</span>
              <span class="cfg-status usage-meter__state" :class="STATUS_CLASS[w.state]"><span class="cfg-dot" aria-hidden="true" />{{ t(`usage.state.${w.state}`) }}</span>
              <span v-if="w.limit !== undefined || (w.since && w.state !== 'ok')" class="usage-meter__more">
                <template v-if="w.limit !== undefined">{{ amounts(w) }}</template>
                <template v-if="w.limit !== undefined && w.since && w.state !== 'ok'"> · </template>
                <template v-if="w.since && w.state !== 'ok'">{{ sinceText(w.since) }}</template>
              </span>
            </li>
          </ul>
        </li>
      </ul>
    </section>

    <p class="usage-foot">{{ t("usage.serverDay", { zone: report.zone || report.timezone }) }}</p>
  </div>
</template>

<style scoped>
.usage-report {
  max-width: 968px;
}
.usage-section + .usage-section,
.usage-alert + .usage-section {
  margin-top: 28px;
}
.usage-h {
  margin: 0 0 12px;
  font-size: var(--pg-font-body);
  line-height: var(--pg-line-body);
  font-weight: 600;
}
.usage-note {
  margin: 0 0 12px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

/* ── the numbers ── */
.usage-tiles {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 12px;
  margin: 0;
}
.usage-tile {
  min-width: 0;
  padding: 14px 16px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
}
.usage-tile__label {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.usage-tile dd {
  margin: 0;
}
/* A number on its own: proportional figures, the title size. */
.usage-tile .usage-tile__value {
  margin-top: 4px;
  font-size: var(--pg-font-title);
  line-height: var(--pg-line-title);
  font-weight: 600;
  overflow-wrap: anywhere;
}
.usage-tile .usage-tile__note {
  margin-top: 2px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.usage-why {
  margin-top: 16px;
}
.usage-why__title {
  margin: 0 0 6px;
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  font-weight: 600;
}
.usage-why__list {
  margin: 0;
  padding-left: 1.25em;
}
.usage-why__list li + li {
  margin-top: 2px;
}

.usage-empty {
  padding: 20px;
  border: 1px dashed var(--el-border-color);
  border-radius: var(--pg-radius-card);
}
.usage-empty__title {
  margin: 0 0 4px;
  font-weight: 500;
}
.usage-empty .usage-note {
  margin: 0;
}

/* ── the tables (ui-details 06: numbers to the right, a hairline between rows) ── */
.usage-table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--pg-font-ui);
  line-height: 1.375rem;
}
.usage-table th,
.usage-table td {
  padding: 8px 12px;
  border-bottom: 1px solid var(--el-border-color-extra-light);
  text-align: left;
  vertical-align: baseline;
}
.usage-table thead th {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  font-weight: 600;
  border-bottom-color: var(--el-border-color-lighter);
}
.usage-table th:first-child,
.usage-table td:first-child {
  padding-left: 0;
}
.usage-table th:last-child,
.usage-table td:last-child {
  padding-right: 0;
}
.usage-table .num {
  text-align: right;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}
.usage-table tbody th {
  font-weight: 400;
}
.usage-table__name {
  width: 40%;
}
.usage-table__label {
  overflow-wrap: anywhere;
}
.usage-table__sub {
  margin-left: 8px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
}

/* ── the providers ── */
.usage-lines,
.usage-meters,
.usage-alert__list {
  margin: 0;
  padding: 0;
  list-style: none;
}
.usage-line {
  padding: 12px 16px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
}
.usage-line + .usage-line {
  margin-top: 10px;
}
.usage-line__head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 28px;
}
.usage-line__name {
  margin: 0;
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  font-weight: 600;
  overflow-wrap: anywhere;
}
.usage-space {
  flex: 1;
}
.usage-tag {
  padding: 1px 6px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color);
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
}
.usage-line__none {
  margin: 6px 0 0;
}
/* A meter list (one row per window): the name, the bar, the figure and the
   words. The rows share the list's columns, so the bars line up whatever the
   words beside them; they drop under the name where the row is narrow. */
.usage-meters {
  display: grid;
  grid-template-columns: minmax(9em, 14em) minmax(80px, 1fr) max-content max-content;
  column-gap: 12px;
}
.usage-meter {
  display: grid;
  grid-column: 1 / -1;
  grid-template-columns: subgrid;
  align-items: center;
  padding: 8px 0 2px;
}
.usage-meter__name {
  min-width: 0;
  color: var(--el-text-color-regular);
}
.usage-meter__bar {
  position: relative;
  height: 8px;
  overflow: hidden;
  border-radius: var(--pg-radius-full);
  background: var(--el-fill-color);
}
.usage-meter__fill {
  position: absolute;
  inset: 0 auto 0 0;
  border-radius: inherit;
  background: var(--el-text-color-regular);
}
.usage-meter.is-warn .usage-meter__bar {
  background: var(--el-color-warning-light-9);
}
.usage-meter.is-warn .usage-meter__fill {
  background: var(--el-color-warning);
}
.usage-meter.is-over .usage-meter__bar {
  background: var(--el-color-danger-light-9);
}
.usage-meter.is-over .usage-meter__fill {
  background: var(--el-color-danger);
}
.usage-meter__figure {
  text-align: right;
  font-variant-numeric: tabular-nums;
  font-weight: 500;
}
.usage-meter .usage-meter__state {
  margin-left: 0;
}
.usage-meter__more {
  grid-column: 2 / -1;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

/* ── a window past the line ── */
.usage-alert {
  padding: 12px 16px;
  border: 1px solid var(--el-color-warning-light-5, var(--el-border-color));
  border-radius: var(--pg-radius-card);
  background: var(--el-color-warning-light-9);
  color: var(--pg-warning-text);
}
.usage-alert.is-over {
  border-color: var(--el-color-danger-light-5, var(--el-border-color));
  background: var(--el-color-danger-light-9);
  color: var(--pg-danger-text);
}
.usage-alert__title {
  margin: 0 0 4px;
  font-weight: 600;
}
.usage-alert__list {
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.usage-foot {
  margin: 28px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

@media (max-width: 860px) {
  .usage-tiles {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
@media (max-width: 720px) {
  /* The totals keep the time and the amount; a row has room for the rest. */
  .usage-table .is-extra {
    display: none;
  }
  .usage-meters {
    grid-template-columns: minmax(0, 1fr) max-content max-content;
  }
  .usage-meter {
    row-gap: 4px;
  }
  .usage-meter__name,
  .usage-meter__more {
    grid-column: 1 / -1;
  }
}

/* Forced colours paint every background the same: the bar keeps an outline
   and its fill is drawn in the text colour, and the boxes keep their edges. */
@media (forced-colors: active) {
  .usage-meter .usage-meter__bar {
    border: 1px solid CanvasText;
  }
  .usage-meter .usage-meter__fill,
  .usage-meter.is-warn .usage-meter__fill,
  .usage-meter.is-over .usage-meter__fill {
    forced-color-adjust: none;
    background: CanvasText;
  }
  .usage-alert,
  .usage-tile,
  .usage-line {
    border-color: CanvasText;
  }
}
</style>
