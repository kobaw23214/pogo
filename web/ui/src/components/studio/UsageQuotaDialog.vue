<script setup lang="ts">
/**
 * One line's quotas, for an administrator (PUT /api/usage/quotas): a few
 * windows, each "at most this much in any N hours", counted in calls, tokens
 * or the amount the model prices come to. The server keeps one table for all
 * lines and replaces it whole, so a save sends the other lines' quotas as
 * they are with this line's new ones.
 *
 * The rules are checked here first, in the page's language; the server checks
 * them again. Reaching a quota only warns: nothing is stopped.
 */
import { computed, nextTick, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton, PgIconButton, toast } from "@/components/base";
import { Close, Plus } from "@/components/icons/lineIcons";
import { usageApi, type UsageLines, type UsageMetric, type UsageQuota } from "@/api/usage";
import { formatPercentOf } from "@/agent/usageSummary";
import { announce } from "@/agent/announcer";

const props = defineProps<{ line: string; lines: UsageLines }>();
const open = defineModel<boolean>({ required: true });
const emit = defineEmits<{ saved: [UsageLines] }>();
const { t, locale } = useI18n();

/** The server's cap on the whole table (usageMaxQuotas in web/usage_ledger.go). */
const MAX_QUOTAS = 64;
/** The lengths offered by name; anything else is written in hours. */
const PRESETS = [5, 24, 168, 720] as const;
const METRICS: readonly UsageMetric[] = ["requests", "tokens", "cost"];

interface Row {
  key: number;
  /** A preset's hours, or "custom". */
  preset: string;
  hours: string;
  metric: UsageMetric;
  limit: string;
}

let nextKey = 1;
const rows = ref<Row[]>([]);
const tried = ref(false);
const saving = ref(false);
const serverError = ref("");
const body = ref<HTMLElement | null>(null);

const maxHours = computed(() => props.lines.max_window_hours || 744);

function rowFrom(q: { hours: number; metric: UsageMetric; limit?: number }): Row {
  const preset = (PRESETS as readonly number[]).includes(q.hours) ? String(q.hours) : "custom";
  return { key: nextKey++, preset, hours: String(q.hours), metric: q.metric, limit: q.limit === undefined ? "" : String(q.limit) };
}

watch(open, (now) => {
  if (!now) return;
  const windows = props.lines.lines.find((l) => l.line === props.line)?.windows ?? [];
  rows.value = windows.map(rowFrom);
  tried.value = false;
  serverError.value = "";
}, { immediate: true });

const presetOptions = computed(() => [
  ...PRESETS.map((hours) => ({ value: String(hours), label: hours % 24 === 0 ? t("usage.days", { n: hours / 24 }, hours / 24) : t("usage.hours", { n: hours }, hours) })),
  { value: "custom", label: t("usage.quota.custom") },
]);
const metricOptions = computed(() => METRICS.map((m) => ({ value: m, label: t(`usage.metric.${m}`) })));

function hoursOf(row: Row): number {
  return row.preset === "custom" ? Number(row.hours) : Number(row.preset);
}

/** The other lines' quotas, sent back unchanged. */
const others = computed<UsageQuota[]>(() => props.lines.lines
  .filter((l) => l.line !== props.line)
  .flatMap((l) => l.windows.filter((w) => w.limit !== undefined).map((w) => ({ line: w.line, hours: w.hours, metric: w.metric, limit: w.limit! }))));

type Problem = "hours" | "limit" | "duplicate";

/** What is wrong with each row, by key; a row that is fine has no entry. */
const problems = computed(() => {
  const out = new Map<number, Problem>();
  const seen = new Set<string>();
  for (const row of rows.value) {
    const hours = hoursOf(row);
    const limit = Number(row.limit);
    if (!Number.isInteger(hours) || hours < 1 || hours > maxHours.value) out.set(row.key, "hours");
    else if (row.limit.trim() === "" || !Number.isFinite(limit) || limit <= 0) out.set(row.key, "limit");
    else if (seen.has(`${hours}/${row.metric}`)) out.set(row.key, "duplicate");
    seen.add(`${hours}/${row.metric}`);
  }
  return out;
});
const tooMany = computed(() => others.value.length + rows.value.length > MAX_QUOTAS);

function problemText(problem: Problem | undefined): string {
  if (problem === "hours") return t("usage.quota.hoursBad", { max: maxHours.value });
  if (problem === "limit") return t("usage.quota.limitBad");
  if (problem === "duplicate") return t("usage.quota.duplicate");
  return "";
}
/** A row's problem, once a save has been tried (ui-details 27: not while typing the first time). */
const problemOf = (row: Row): Problem | undefined => (tried.value ? problems.value.get(row.key) : undefined);
const errorOf = (row: Row) => problemText(problemOf(row));

function controlIn(key: number, which: string): HTMLElement | null {
  return body.value?.querySelector<HTMLElement>(`[data-row="${key}"] [data-control="${which}"] input, [data-row="${key}"] input[data-control="${which}"]`) ?? null;
}

async function add() {
  const used = new Set(rows.value.map((r) => `${hoursOf(r)}/${r.metric}`));
  const hours = PRESETS.find((h) => !used.has(`${h}/requests`)) ?? 5;
  const row: Row = { key: nextKey++, preset: String(hours), hours: String(hours), metric: "requests", limit: "" };
  rows.value.push(row);
  await nextTick();
  controlIn(row.key, "limit")?.focus();
}

async function remove(index: number) {
  rows.value.splice(index, 1);
  await nextTick();
  // Focus stays in the list: the row that took this one's place, or the way to add one.
  const next = rows.value[index] ?? rows.value[index - 1];
  const target = next ? body.value?.querySelector<HTMLElement>(`[data-row="${next.key}"] .usage-quota__remove`) : body.value?.querySelector<HTMLElement>(".usage-quota__add");
  target?.focus();
}

async function save() {
  tried.value = true;
  serverError.value = "";
  const index = rows.value.findIndex((row) => problems.value.has(row.key));
  if (index >= 0 || tooMany.value) {
    await nextTick();
    const bad = rows.value[index];
    if (bad) {
      const problem = problems.value.get(bad.key);
      const which = problem === "limit" ? "limit" : problem === "duplicate" ? "metric" : bad.preset === "custom" ? "hours" : "window";
      controlIn(bad.key, which)?.focus();
      // A select does not carry the line under it to a reader: say it.
      announce(t("usage.quota.rowProblem", { n: index + 1, problem: problemText(problem) }), { now: true });
    }
    return;
  }
  saving.value = true;
  try {
    const mine = rows.value.map((row) => ({ line: props.line, hours: hoursOf(row), metric: row.metric, limit: Number(row.limit) }));
    const next = await usageApi.setQuotas([...others.value, ...mine]);
    emit("saved", next);
    toast(t("usage.quota.saved", { line: props.line }), { tone: "success" });
    open.value = false;
  } catch (error) {
    serverError.value = t("usage.quota.saveFailed", { msg: error instanceof Error ? error.message : String(error) });
  } finally {
    saving.value = false;
  }
}

const warnPercent = computed(() => formatPercentOf(props.lines.warn_percent || 80, String(locale.value)));
</script>

<template>
  <el-dialog
    v-model="open"
    :title="t('usage.quota.title', { line })"
    width="min(600px, calc(100vw - 32px))"
    append-to-body
    :close-on-click-modal="false"
    class="usage-quota-dialog"
    data-testid="usage-quota-dialog"
  >
    <div ref="body" class="usage-quota pg-form">
      <p class="usage-quota__intro">{{ t("usage.quota.intro", { percent: warnPercent }) }}</p>
      <p class="usage-quota__intro">{{ t("usage.quota.costHint") }}</p>

      <p v-if="!rows.length" class="usage-quota__empty">{{ t("usage.quota.empty") }}</p>
      <template v-else>
        <!-- The column names, for the eye; each control carries its own. -->
        <div class="usage-quota__row usage-quota__heads" aria-hidden="true">
          <span>{{ t("usage.quota.window") }}</span>
          <span>{{ t("usage.quota.metric") }}</span>
          <span>{{ t("usage.quota.limit") }}</span>
        </div>
        <div
          v-for="(row, index) in rows"
          :key="row.key"
          class="usage-quota__item"
          role="group"
          :aria-label="t('usage.quota.rowLabel', { n: index + 1 })"
          :data-row="row.key"
        >
          <div class="usage-quota__row">
            <div class="usage-quota__window">
              <el-select v-model="row.preset" data-control="window" :aria-label="t('usage.quota.window')">
                <el-option v-for="o in presetOptions" :key="o.value" :value="o.value" :label="o.label" />
              </el-select>
              <el-input
                v-if="row.preset === 'custom'"
                v-model="row.hours"
                data-control="hours"
                type="number"
                inputmode="numeric"
                min="1"
                :max="maxHours"
                :aria-label="t('usage.quota.hoursLabel')"
                :aria-invalid="problemOf(row) === 'hours'"
                :aria-describedby="problemOf(row) === 'hours' ? `usage-quota-error-${row.key}` : undefined"
              >
                <template #suffix>{{ t("usage.quota.hoursUnit") }}</template>
              </el-input>
            </div>
            <el-select v-model="row.metric" data-control="metric" :aria-label="t('usage.quota.metric')">
              <el-option v-for="o in metricOptions" :key="o.value" :value="o.value" :label="o.label" />
            </el-select>
            <el-input
              v-model="row.limit"
              data-control="limit"
              type="number"
              inputmode="decimal"
              min="0"
              :aria-label="t('usage.quota.limit')"
              :aria-invalid="problemOf(row) === 'limit'"
              :aria-describedby="problemOf(row) === 'limit' ? `usage-quota-error-${row.key}` : undefined"
            />
            <PgIconButton class="usage-quota__remove" :label="t('usage.quota.remove', { n: index + 1 })" @click="remove(index)"><Close /></PgIconButton>
          </div>
          <p v-if="errorOf(row)" :id="`usage-quota-error-${row.key}`" class="usage-quota__error">{{ errorOf(row) }}</p>
        </div>
      </template>

      <PgButton class="usage-quota__add" variant="text" size="sm" data-testid="usage-quota-add" @click="add">
        <template #icon><Plus /></template>{{ t("usage.quota.add") }}
      </PgButton>

      <p v-if="tried && tooMany" class="usage-quota__error" role="alert">{{ t("usage.quota.tooMany", { max: MAX_QUOTAS }) }}</p>
      <p v-if="serverError" class="usage-quota__error" role="alert">{{ serverError }}</p>
    </div>

    <template #footer>
      <el-button :disabled="saving" @click="open = false">{{ t("common.cancel") }}</el-button>
      <el-button type="primary" :loading="saving" data-testid="usage-quota-save" @click="save">{{ t("usage.quota.save") }}</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.usage-quota {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.usage-quota__intro,
.usage-quota__empty {
  margin: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.usage-quota__intro + .usage-quota__intro {
  margin-top: -4px;
}
.usage-quota__empty {
  margin-top: 8px;
}
.usage-quota__row {
  display: grid;
  grid-template-columns: minmax(0, 1.3fr) minmax(0, 1fr) minmax(0, 1fr) 32px;
  align-items: center;
  gap: 8px;
}
.usage-quota__heads {
  margin-top: 8px;
  grid-template-columns: minmax(0, 1.3fr) minmax(0, 1fr) minmax(0, 1fr) 32px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  font-weight: 600;
}
.usage-quota__window {
  display: flex;
  gap: 6px;
  min-width: 0;
}
.usage-quota__window > * {
  flex: 1 1 0;
  min-width: 0;
}
.usage-quota__error {
  margin: 4px 0 0;
  color: var(--pg-danger-text);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
.usage-quota__add {
  align-self: flex-start;
  margin-top: 4px;
}

@media (max-width: 560px) {
  .usage-quota__heads {
    display: none;
  }
  .usage-quota__row {
    grid-template-columns: minmax(0, 1fr) 32px;
  }
  .usage-quota__row > :not(.usage-quota__remove) {
    grid-column: 1;
  }
  .usage-quota__remove {
    grid-column: 2;
    grid-row: 1;
  }
  .usage-quota__item + .usage-quota__item {
    margin-top: 8px;
    padding-top: 8px;
    border-top: 1px solid var(--el-border-color-extra-light);
  }
}
</style>
