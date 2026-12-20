<script setup lang="ts">
import { webServicesPanelKey } from "@/components/web-services/panelKey";
import { computed, inject } from "vue";
import { useI18n } from "vue-i18n";
import { formatDuration, type TimelineCall } from "@/agent/timeline";
import { briefOf, counted, serviceNameOf } from "@/agent/webServiceSteps";
import { Fail } from "@/components/icons/lineIcons";
import { testName } from "./stepWords";

/**
 * The tests of a build that did not all pass (ui-details 54): a block under
 * the step, with how many passed, how many did not and how long it took, then
 * one line a test that did not pass — its name, and why in a sentence. Tests
 * that all passed are the step's row and nothing more.
 */
const props = defineProps<{ call: TimelineCall }>();
const { t } = useI18n();
// The panel's place for what this names (ui-details 54); none where the page has no panel.
const show = inject(webServicesPanelKey, null)?.reveal ?? null;
const brief = computed(() => briefOf((props.call.result?.details as { build?: unknown } | undefined)?.build));
const tests = computed(() => brief.value?.tests);
const name = computed(() => props.call.service?.name || serviceNameOf(props.call.service?.id));
const seconds = computed(() => {
  const value = tests.value?.seconds ?? brief.value?.seconds;
  return value ? formatDuration(value * 1000) : "";
});
const unitId = computed(() => props.call.service?.id?.startsWith("wu_") ? props.call.service.id : "");
// The whole of what it printed is the build's output in the panel.
function output() {
  if (show && unitId.value && brief.value) show({ kind: "unit", id: unitId.value, tab: "versions", output: brief.value.build_id });
}
</script>

<template>
  <section v-if="tests" class="test-block" data-testid="service-step-tests" :aria-label="t('webServiceSteps.tests.label', { passed: tests.passed, failed: tests.failed })">
    <header class="test-head">
      <span class="test-title">{{ name ? t("webServiceSteps.tests.title", { name }) : t("webServiceSteps.tests.titlePlain") }}</span>
      <span class="test-gap" />
      <span v-if="tests.passed" class="test-passed">{{ t("webServiceSteps.tests.passed", { n: tests.passed }) }}</span>
      <span v-if="tests.failed" class="test-failed">{{ t("webServiceSteps.tests.failed", { n: tests.failed }) }}</span>
      <span v-if="tests.skipped" class="test-time">{{ t("webServiceSteps.tests.skipped", { n: tests.skipped }) }}</span>
      <span v-if="seconds" class="test-time">{{ seconds }}</span>
    </header>
    <ul class="test-rows">
      <li v-for="(failure, index) in tests.failures" :key="index" class="test-row">
        <Fail class="test-mark" />
        <span class="test-text">
          <span class="test-name">{{ testName(failure) }}</span>
          <span v-if="failure.message" class="test-why">{{ failure.message }}</span>
        </span>
      </li>
      <li v-if="tests.failures_omitted" class="test-row test-more">{{ counted("tests.omitted", tests.failures_omitted) }}</li>
    </ul>
    <footer v-if="show && unitId" class="test-foot">
      <button type="button" class="test-link" data-testid="service-step-tests-output" @click="output">{{ t("webServiceSteps.tests.output") }}</button>
    </footer>
  </section>
</template>

<style scoped>
/* Board 54: a frame of its own, radius 12; a head 40 high on the lightest fill, a line a test, a foot 36 high. */
.test-block { min-width: 0; overflow: hidden; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-card); background: var(--el-bg-color); }
.test-head { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; min-height: 40px; padding: 0 14px; box-sizing: border-box; border-bottom: 1px solid var(--el-border-color-extra-light); background: var(--el-fill-color-extra-light); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-variant-numeric: tabular-nums; }
.test-title { min-width: 0; font-weight: 600; color: var(--el-text-color-primary); overflow-wrap: anywhere; }
.test-gap { flex: 1 1 auto; }
.test-passed { color: var(--pg-success-text); white-space: nowrap; }
.test-failed { color: var(--pg-danger-text); font-weight: 600; white-space: nowrap; }
.test-time { color: var(--el-text-color-secondary); white-space: nowrap; }
.test-rows { margin: 0; padding: 0; list-style: none; }
.test-row { display: flex; gap: 8px; padding: 8px 14px; border-bottom: 1px solid var(--el-border-color-extra-light); }
.test-row:last-child { border-bottom: 0; }
.test-mark { flex: none; width: 16px; height: 16px; margin-top: 2px; color: var(--pg-danger-text); }
.test-text { display: flex; flex-direction: column; flex: 1 1 auto; min-width: 0; }
.test-name { font-family: var(--pg-mono); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); color: var(--el-text-color-primary); overflow-wrap: anywhere; }
.test-why { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.test-more { padding-left: 38px; font-size: var(--pg-font-note); line-height: var(--pg-line-note); color: var(--el-text-color-secondary); }
.test-foot { display: flex; align-items: center; min-height: 36px; padding: 0 10px; box-sizing: border-box; border-top: 1px solid var(--el-border-color-extra-light); }
.test-link { min-height: 24px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: transparent; color: var(--el-text-color-regular); font: inherit; font-size: var(--pg-font-note); line-height: var(--pg-line-note); cursor: pointer; }
.test-link:hover { background: var(--el-fill-color-light); }
.test-link:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
/* Under a finger the link is 44 high (ui-details 13). */
@media (max-width: 600px) { .test-foot { min-height: 44px; } .test-link { min-height: 44px; } }
</style>
