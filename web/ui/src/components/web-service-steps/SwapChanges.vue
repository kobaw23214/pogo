<script setup lang="ts">
import { webServicesPanelKey } from "@/components/web-services/panelKey";
import { computed, inject } from "vue";
import { useI18n } from "vue-i18n";
import { counted } from "@/agent/webServiceSteps";
import { testName } from "./stepWords";
import { versionName } from "@/components/web-services/versionLabel";

/**
 * What a proposed version changes, opened on its card (ui-details 54): the
 * files, compared with the version in use, and the tests that did not pass;
 * the whole of it is the version in the panel.
 */
const props = defineProps<{ args: unknown }>();
const { t } = useI18n();
// The panel's place for what this names (ui-details 54); none where the page has no panel.
const show = inject(webServicesPanelKey, null)?.reveal ?? null;
type Fields = Record<string, unknown>;
const fields = computed(() => (props.args && typeof props.args === "object" ? props.args : {}) as Fields);
const number = (value: unknown) => typeof value === "number" && Number.isFinite(value) && value >= 0 ? value : 0;
const n = computed(() => number(fields.value.service_version));
const current = computed(() => number(fields.value.current_version));
const base = computed(() => number(fields.value.based_on));
/** What they are called (versionLabel.ts): the card says, one from before labels gives only the numbers. */
const named = (label: unknown, n: number) => typeof label === "string" && label ? label : versionName(undefined, n);
const nLabel = computed(() => named(fields.value.service_version_label, n.value));
const currentLabel = computed(() => named(fields.value.current_version_label, current.value));
const baseLabel = computed(() => named(fields.value.based_on_label, base.value));
const changes = computed(() => (Array.isArray(fields.value.changes) ? fields.value.changes : [])
  .filter((change): change is { path: string; status: string } => !!change && typeof change === "object" && typeof (change as Fields).path === "string")
  .map(change => ({ path: change.path, status: ["added", "modified", "deleted"].includes(change.status) ? change.status : "modified" })));
const total = computed(() => { const files = (fields.value.files ?? {}) as Fields; return number(files.added) + number(files.modified) + number(files.deleted); });
const more = computed(() => Math.max(0, total.value - changes.value.length));
const tests = computed(() => (fields.value.tests && typeof fields.value.tests === "object" ? fields.value.tests : undefined) as Fields | undefined);
const failures = computed(() => (Array.isArray(tests.value?.failures) ? tests.value!.failures as Fields[] : []).filter(failure => typeof failure?.name === "string")
  .map(failure => ({ name: testName({ name: String(failure.name), ...(typeof failure.suite === "string" ? { suite: failure.suite } : {}) }), message: typeof failure.message === "string" ? failure.message : "" })));
const unitId = computed(() => typeof fields.value.service_id === "string" && fields.value.service_id.startsWith("wu_") ? fields.value.service_id : "");
// Made from a version that was never put into use: the changes add up to more than this one's.
const stacked = computed(() => !!current.value && !!base.value && base.value !== current.value);
function inPanel() {
  if (show && unitId.value && n.value) show({ kind: "unit", id: unitId.value, tab: "versions", version: n.value });
}
</script>

<template>
  <div class="swap-changes" data-testid="swap-changes" tabindex="0" role="region" :aria-label="t('webServiceSteps.card.seeChanges')">
    <p class="swap-what">{{ current ? t("webServiceSteps.details.changes", { n: currentLabel }) : t("webServiceSteps.details.changesPlain") }}</p>
    <ul class="swap-files">
      <li v-for="change in changes" :key="change.path" :class="`is-${change.status}`"><span class="swap-status">{{ t(`webServiceSteps.card.${change.status}`) }}</span><span class="swap-path">{{ change.path }}</span></li>
      <li v-if="more" class="swap-more">{{ counted("card.moreFiles", more) }}</li>
    </ul>
    <p v-if="stacked" class="swap-note">{{ t("webServiceSteps.card.basedOn", { base: baseLabel, current: currentLabel }) }}</p>
    <template v-if="failures.length">
      <p class="swap-what">{{ t("webServiceSteps.card.failing") }}</p>
      <ul class="swap-files">
        <li v-for="(failure, index) in failures" :key="index" class="is-failed"><span class="swap-path">{{ failure.name }}</span><span v-if="failure.message" class="swap-why">{{ failure.message }}</span></li>
      </ul>
    </template>
    <button v-if="show && unitId && n" type="button" class="swap-link" @click="inPanel">{{ t("webServiceSteps.card.seeVersion", { n: nLabel }) }}</button>
  </div>
</template>

<style scoped>
/* On the card's well, as a command or a change is (board 01): scrolls inside its own frame. */
.swap-changes { display: flex; flex-direction: column; gap: 6px; margin-top: 12px; padding: 10px 12px; max-height: 220px; overflow-y: auto; border-radius: var(--pg-radius-card); background: var(--pg-float-well); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.swap-what { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.swap-files { display: flex; flex-direction: column; gap: 2px; margin: 0; padding: 0; list-style: none; }
.swap-files li { display: flex; flex-wrap: wrap; align-items: baseline; gap: 0 10px; min-width: 0; }
.swap-status { flex: none; min-width: 2.5em; font-size: var(--pg-font-note); line-height: var(--pg-line-note); color: var(--el-text-color-secondary); }
.is-added .swap-status { color: var(--pg-success-text); }
.is-deleted .swap-status { color: var(--pg-danger-text); }
.swap-path { min-width: 0; font-family: var(--pg-mono); overflow-wrap: anywhere; }
.swap-why { flex-basis: 100%; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.swap-more, .swap-note { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.swap-note { margin: 0; overflow-wrap: anywhere; }
.swap-link { align-self: flex-start; min-height: 24px; margin-left: -6px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: transparent; color: var(--pg-accent-text); font: inherit; font-size: var(--pg-font-note); line-height: var(--pg-line-note); cursor: pointer; }
.swap-link:hover { background: var(--pg-float-fill); }
.swap-link:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.swap-changes:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
@media (max-width: 600px) { .swap-link { min-height: 44px; } }
</style>
