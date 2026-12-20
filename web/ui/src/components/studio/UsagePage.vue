<script setup lang="ts">
/**
 * The usage page (parity item 7; the server is web/usage_api.go): the
 * toolbar, the two requests, and the quota dialog. What it shows is
 * UsageReport.vue.
 *
 * One request covers the month (requestSpan); today, the last 7 days and the
 * last 30 are cut from it by the server's own today, and an administrator
 * narrows to one account the same way, without asking again.
 */
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton, PgIconButton, PgSegmented } from "@/components/base";
import { Refresh } from "@/components/icons/lineIcons";
import StudioToolbar from "./StudioToolbar.vue";
import StudioEntrySkeleton from "./StudioEntrySkeleton.vue";
import UsageQuotaDialog from "./UsageQuotaDialog.vue";
import UsageReportView from "./UsageReport.vue";
import UsageActivity from "./UsageActivity.vue";
import { usageApi, type UsageLines, type UsageReport } from "@/api/usage";
import { startActivityStream } from "@/agent/activityStream";
import { announce } from "@/agent/announcer";
import { setUsageLines, usageAlerts } from "@/agent/usageAlerts";
import { localDay, requestSpan, type UsagePeriod } from "@/agent/usageSummary";
import { promptLink } from "@/agent/promptLink";
import { REPORT_COMMAND } from "@/agent/workReport";
import { navigateStudio } from "@/api/platform";
import { superAssistantApi } from "@/api/superAssistant";

const { t } = useI18n();

const report = ref<UsageReport | null>(null);
const lines = ref<UsageLines | null>(null);
const loading = ref(false);
const failure = ref("");
let controller: AbortController | null = null;

/** What a failed read means, in the page's words. */
function explain(error: unknown): string {
  const status = (error as { status?: number }).status;
  if (status === 503) return t("usage.unavailable");
  if (status === 403) return t("usage.forbidden");
  return t("usage.loadFailed", { msg: error instanceof Error ? error.message : String(error) });
}

function adoptLines(next: UsageLines) {
  lines.value = next;
  setUsageLines(next);
}

/** Reads both answers; `said` when the person asked, so a reader hears it is done. */
async function load(said = false) {
  controller?.abort();
  const mine = (controller = new AbortController());
  loading.value = true;
  failure.value = "";
  const span = requestSpan(localDay());
  try {
    const [read, quota] = await Promise.all([
      usageApi.read(span.from, span.to, mine.signal),
      // The quotas are a part of the page, not a reason to show none of it.
      usageApi.lines(mine.signal).catch(() => null),
    ]);
    if (mine.signal.aborted) return;
    report.value = read;
    if (quota) adoptLines(quota);
    listen(read);
    if (said) announce(t("usage.refreshed"));
  } catch (error) {
    if (mine.signal.aborted) return;
    failure.value = explain(error);
  } finally {
    if (controller === mine) loading.value = false;
  }
}

const view = ref<{ alertTitle: string } | null>(null);

/** A nudge on an administrator's activity stream: a window went past the line. */
async function reloadLines() {
  const before = new Set(usageAlerts.value.map((w) => `${w.id}|${w.state}`));
  try {
    adoptLines(await usageApi.lines());
  } catch {
    return;
  }
  if (usageAlerts.value.some((w) => !before.has(`${w.id}|${w.state}`)) && view.value) announce(view.value.alertTitle);
}

let stream: ReturnType<typeof startActivityStream> | null = null;
/**
 * Only administrators are nudged when a quota crosses the line, and only a
 * server with accounts has the activity stream (one without answers 404,
 * which the browser writes to its console): so it is opened for them alone.
 */
function listen(read: UsageReport) {
  if (stream || !read.admin || !read.accounts_enabled) return;
  stream = startActivityStream((nudge) => {
    if (nudge.kind === "usage") void reloadLines();
  });
}
onMounted(() => {
  void load();
});
onBeforeUnmount(() => {
  controller?.abort();
  stream?.stop();
});

const period = ref<UsagePeriod>("week");
const periodOptions = computed(() => [
  { value: "today" as const, label: t("usage.today") },
  { value: "week" as const, label: t("usage.week") },
  { value: "month" as const, label: t("usage.month") },
]);

/** Everyone, or one account: an administrator's filter on a server with accounts. */
const EVERYONE = "\u0001everyone";
const person = ref(EVERYONE);
const people = computed(() => {
  const r = report.value;
  if (!r?.admin || !r.accounts_enabled) return [];
  return r.accounts.map((a) => {
    const shown = !a.id ? t("usage.nobody") : a.name || t("usage.deletedAccount");
    return { value: a.id, label: a.id === r.self ? t("usage.you", { name: shown }) : shown };
  });
});

// The person's own work report for the period on screen (docs/work-report.md):
// their assistant opens with "/report <period>" in its box, to send or not.
// It is theirs whoever's usage an administrator is looking at.
const REPORT_PERIOD: Record<UsagePeriod, string> = { today: "today", week: "7d", month: "30d" };
const reportOpening = ref(false);
async function openReport() {
  if (reportOpening.value) return;
  reportOpening.value = true;
  try {
    const { agent_id, session_id } = await superAssistantApi.ensure();
    await navigateStudio(promptLink(agent_id, `${REPORT_COMMAND} ${REPORT_PERIOD[period.value]}`, session_id));
  } catch (error) {
    failure.value = t("superAssistant.openFailed", { error: (error as Error).message });
  } finally {
    reportOpening.value = false;
  }
}

const editing = ref("");
const editorOpen = ref(false);
function editLine(line: string) {
  editing.value = line;
  editorOpen.value = true;
}
</script>

<template>
  <div class="usage" data-testid="usage-page">
    <StudioToolbar>
      <PgSegmented v-model="period" :options="periodOptions" :label="t('usage.period')" data-testid="usage-period" />
      <el-select v-if="people.length > 1" v-model="person" class="usage-person" :aria-label="t('usage.person')" data-testid="usage-person">
        <el-option :value="EVERYONE" :label="t('usage.everyone')" />
        <el-option v-for="p in people" :key="p.value" :value="p.value" :label="p.label" />
      </el-select>
      <template #end>
        <PgButton size="sm" variant="outline" :loading="reportOpening" data-testid="usage-report" @click="openReport">{{ t("usage.reportLink") }}</PgButton>
        <PgIconButton :label="t('usage.refresh')" :disabled="loading" data-testid="usage-refresh" @click="load(true)"><Refresh /></PgIconButton>
      </template>
    </StudioToolbar>

    <div class="usage-body">
      <div v-if="!report && loading" role="status" :aria-label="t('common.loading')" aria-busy="true">
        <StudioEntrySkeleton area="settings" />
      </div>
      <div v-else-if="!report && failure" class="usage-failed">
        <p class="usage-failed__text" role="alert">{{ failure }}</p>
        <PgButton size="sm" @click="load(true)">{{ t("common.retry") }}</PgButton>
      </div>
      <template v-else-if="report">
        <p v-if="failure" class="usage-failed__text" role="alert">{{ failure }}</p>
        <UsageReportView
          ref="view"
          :report="report"
          :lines="lines"
          :period="period"
          :account="person === EVERYONE ? undefined : person"
          @edit="editLine"
        />
        <!-- What each account did, for an administrator: numbers only (docs/work-report.md, phase five). -->
        <UsageActivity v-if="report.admin && report.accounts_enabled" :period="period" :today="report.today" :self="report.self" />
      </template>
    </div>

    <UsageQuotaDialog v-if="lines?.admin" v-model="editorOpen" :line="editing" :lines="lines" @saved="adoptLines" />
  </div>
</template>

<style scoped>
.usage {
  display: flex;
  flex-direction: column;
  min-height: 0;
}
.usage-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 20px 24px 40px;
}
.usage-person {
  width: 200px;
}
.usage-failed {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 10px;
}
.usage-failed__text {
  margin: 0 0 12px;
  color: var(--pg-danger-text);
}
@media (max-width: 720px) {
  .usage-body {
    padding: 16px 16px 32px;
  }
  .usage-person {
    width: 100%;
  }
}
</style>
