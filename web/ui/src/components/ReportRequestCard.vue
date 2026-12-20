<script setup lang="ts">
// A sent /report request (agent/workReport.ts), drawn as the card it was in
// the box: what it asks for and the days it covers, instead of the tag and
// the sentence the assistant reads. The sentence is the card's tip.
import { vTip } from "@/components/base/tip";
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import CommandTokenIcon from "./CommandTokenIcon.vue";
import "./commandToken.css";
import { reportCardDays, reportCardPeriod, type ReportRequest } from "@/agent/workReport";

const props = defineProps<{ request: ReportRequest }>();
const { t } = useI18n();
const period = computed(() => reportCardPeriod(props.request, t));
const days = computed(() => reportCardDays(props.request));
// Words that named no days are the person's own request: they stay readable.
const words = computed(() => props.request.since ? "" : props.request.words || props.request.text);
</script>

<template>
  <div class="report-request command-token-surface report" data-testid="report-request-card" v-tip="request.text">
    <span class="report-mark" aria-hidden="true"><CommandTokenIcon kind="report" /></span>
    <span class="report-copy">
      <span class="report-title">
        <span class="report-kind">{{ t("superAssistant.reportCardTitle") }}</span>
        <span v-if="period" class="report-period">{{ period }}</span>
      </span>
      <span v-if="days" class="report-days">{{ days }}</span>
      <span v-if="words" class="report-words">{{ words }}</span>
    </span>
  </div>
</template>

<style scoped>
.report-request {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  max-width: 100%;
  margin: 2px 0;
  padding: 8px 14px 8px 8px;
  white-space: normal;
  color: var(--el-text-color-primary);
}
.report-mark {
  display: grid;
  place-items: center;
  flex: none;
  width: 36px;
  height: 36px;
  border-radius: var(--pg-radius-control);
  background: color-mix(in srgb, var(--command-token-color) 16%, transparent);
  color: var(--command-token-color);
}
.report-copy { display: flex; flex-direction: column; min-width: 0; }
.report-title { display: flex; flex-wrap: wrap; align-items: baseline; gap: 0 8px; }
.report-kind { font-weight: 600; }
.report-period { color: var(--command-token-color); font-weight: 600; }
.report-days, .report-words { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: 1.5; }
.report-days { font-variant-numeric: tabular-nums; }
.report-words { overflow-wrap: anywhere; }
</style>
