<script setup lang="ts">
import { computed, inject, useId } from "vue";
import { useI18n } from "vue-i18n";
import { formatClock, formatSentTime } from "@/agent/timeText";
import type { ServiceTrouble } from "@/agent/timeline";
import { PgMenu, type PgMenuEntry } from "@/components/base";
import { Fail, More, Warning } from "@/components/icons/lineIcons";
import { webServicesPanelKey } from "./web-services/panelKey";
import { troubleHeadline, troubleLines } from "./web-services/troubleWords";

/**
 * Something went wrong with a standing service, and Pogo asked its Agent to
 * look into it (web/web_units_wake.go): the note the run starts from, as its
 * owner reads it (ui-details 61 C). Not their words, so not a bubble: a band
 * as wide as the text, under a line with the time. What happened and when;
 * why, with the numbers; who asked the Agent and what it will not do while
 * nobody is there; and the ways to the service and to the switch. Only a
 * restore that was cut short is red: the service is stopped, and only its
 * owner can put it right. The note's own words are the model's.
 */
const props = defineProps<{ trouble: ServiceTrouble }>();
const { t, locale } = useI18n();
const panel = inject(webServicesPanelKey, null);
const titleId = useId();

const restore = computed(() => props.trouble.event === "restore-interrupted");
const facts = computed(() => ({ event: props.trouble.event, version: props.trouble.version, running: props.trouble.running, reason: props.trouble.reason }));
const what = computed(() => { void locale.value; return troubleHeadline(facts.value); });
const lines = computed(() => { void locale.value; return troubleLines(facts.value); });
const name = computed(() => props.trouble.name || props.trouble.unit);
const at = computed(() => { const ts = props.trouble.at ? Date.parse(props.trouble.at) : NaN; return Number.isFinite(ts) ? ts : null; });
/** The line above it: 今天 03:12. */
const day = computed(() => at.value === null ? "" : formatSentTime(at.value, Date.now(), locale.value));
const clock = computed(() => at.value === null ? "" : formatClock(at.value, locale.value));
/** Who asked, and what the Agent does about what only its owner may do. */
const who = computed(() => {
  const agent = panel?.agentName.value || "Agent";
  const { byOwner, present } = props.trouble;
  if (restore.value) return t("webServicePanel.trouble.calledRestore", { agent });
  if (byOwner) return t(present ? "webServicePanel.trouble.askedHere" : "webServicePanel.trouble.askedAway", { agent });
  return t(present ? "webServicePanel.trouble.calledHere" : "webServicePanel.trouble.calledAway", { agent });
});
/** In the panel: the service, and the switch of asking its Agent. */
const ways = computed<PgMenuEntry[]>(() => [
  { key: "panel", label: t("webServicePanel.trouble.inPanel") },
  { key: "settings", label: t("webServicePanel.trouble.settings") },
]);
function go(way: string) {
  panel?.reveal({ kind: "unit", id: props.trouble.unit, tab: way === "settings" ? "config" : "overview" });
}
</script>

<template>
  <div class="trouble" data-testid="service-trouble" :data-event="trouble.event">
    <p v-if="day" class="day"><span>{{ day }}</span></p>
    <section class="svc" :class="{ restore }" :aria-label="t('webServicePanel.trouble.region')">
      <span class="icon" aria-hidden="true"><Fail v-if="restore" /><Warning v-else /></span>
      <div class="body">
        <div class="head">
          <h2 :id="titleId" class="title"><span class="name">{{ name }}</span> {{ what }}</h2>
          <time v-if="clock" class="time" :datetime="trouble.at">{{ clock }}</time>
          <span v-if="panel" class="more">
            <PgMenu :items="ways" :label="t('webServicePanel.trouble.more')" placement="bottom-end" @select="go">
              <template #trigger="{ props: bind }"><button v-bind="bind" type="button" class="more-button" :aria-label="t('webServicePanel.trouble.more')"><More aria-hidden="true" /></button></template>
            </PgMenu>
          </span>
        </div>
        <p class="why"><span v-for="(line, i) in lines" :key="i" class="line">{{ line }}</span></p>
        <p class="who">{{ who }}</p>
        <div v-if="panel" class="ways">
          <button type="button" class="way" :aria-label="t('webServicePanel.trouble.inPanelLabel', { name })" data-testid="service-trouble-panel" @click="go('panel')">{{ t('webServicePanel.trouble.inPanel') }}</button>
          <button type="button" class="way" :aria-label="t('webServicePanel.trouble.settingsLabel', { name })" data-testid="service-trouble-settings" @click="go('settings')">{{ t('webServicePanel.trouble.settings') }}</button>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.trouble { align-self: stretch; display: flex; flex-direction: column; gap: 8px; margin: 4px 0; }
/* The line with the time: what Pogo says is set off from what was said before. */
.day { display: flex; align-items: center; gap: 12px; margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.day::before, .day::after { content: ""; flex: 1 1 auto; height: 1px; background: var(--el-border-color-lighter); }
.svc { display: flex; gap: 10px; padding: 12px 14px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-card); background: var(--el-fill-color-extra-light); }
.icon { flex: none; display: inline-flex; align-items: center; justify-content: center; width: 28px; height: 28px; border-radius: var(--pg-radius-control); background: color-mix(in srgb, var(--pg-warning-text) 10%, transparent); color: var(--pg-warning-text); }
.svc.restore .icon { background: color-mix(in srgb, var(--pg-danger-text) 9%, transparent); color: var(--pg-danger-text); }
.icon svg { width: 16px; height: 16px; }
.body { flex: 1 1 auto; display: flex; flex-direction: column; min-width: 0; }
.head { display: flex; align-items: flex-start; gap: 8px; min-width: 0; }
.title { flex: 1 1 auto; min-width: 0; margin: 0; color: var(--el-text-color-primary); font-size: var(--pg-font-body); line-height: 1.375rem; font-weight: 600; overflow-wrap: anywhere; }
.time { flex: none; margin-top: 3px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; }
.more { display: none; }
.why { display: flex; flex-direction: column; margin: 2px 0 0; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); overflow-wrap: anywhere; }
.who { margin: 6px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.ways { display: flex; flex-wrap: wrap; gap: 4px; margin: 8px 0 0 -6px; }
.way { display: inline-flex; align-items: center; min-height: 24px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: transparent; color: var(--pg-accent-text); font: inherit; font-size: var(--pg-font-note); line-height: var(--pg-line-note); cursor: pointer; }
.way:hover { background: var(--pg-accent-wash); }
.way:focus-visible, .more-button:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.more-button { display: inline-flex; align-items: center; justify-content: center; width: 44px; height: 44px; margin: -12px -14px -12px -4px; border: 0; border-radius: var(--pg-radius-control); background: transparent; color: var(--el-text-color-secondary); cursor: pointer; }
.more-button svg { width: 16px; height: 16px; }
@media (max-width: 599px) {
  /* A phone (61): what happened and why; the ways go into "…", a finger's size. */
  .who, .ways, .why .line + .line { display: none; }
  .more { display: inline-flex; }
}
</style>
