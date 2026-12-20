<script setup lang="ts">
import { webServicesPanelKey } from "@/components/web-services/panelKey";
import { computed, inject } from "vue";
import { useI18n } from "vue-i18n";
import { formatDuration, type TimelineCall } from "@/agent/timeline";
import { briefOf, serviceAction, serviceError, webServiceFailed } from "@/agent/webServiceSteps";
import CodeBlock from "@/components/CodeBlock.vue";
import StepMissing from "./StepMissing.vue";
import { excerptLines, excerptPieces } from "./stepWords";

/**
 * A Web service's step, opened (ui-details 54). A build or a test that did
 * not pass: the lines that say why, on the quiet fill, and that the task goes
 * on; one that passed: what each step took. A log: what it printed. Anything
 * else: the reply as the Agent read it.
 */
const props = defineProps<{ call: TimelineCall }>();
const { t } = useI18n();
// The panel's place for what this names (ui-details 54); none where the page has no panel.
const show = inject(webServicesPanelKey, null)?.reveal ?? null;
const action = computed(() => serviceAction(props.call.args));
const reply = computed(() => (props.call.result?.details ?? {}) as Record<string, unknown>);
const refused = computed(() => !!serviceError(props.call));
const brief = computed(() => refused.value ? undefined : briefOf(reply.value.build));
const failed = computed(() => webServiceFailed(props.call));
/** A build that did not get its dependencies says which, instead of what the tools printed of it (ui-details 60, F2). */
const missing = computed(() => !!brief.value && brief.value.state !== "succeeded" && !!brief.value.missing?.length);
const lines = computed(() => brief.value && brief.value.state !== "succeeded" && !missing.value ? excerptLines(brief.value.excerpt) : []);
/** A preview that did not start: the lines its build or start printed, as a build's are shown. */
const previewLines = computed(() => {
  if (refused.value || brief.value || typeof reply.value.preview_id !== "string" || reply.value.state !== "failed") return [];
  const excerpt = ((reply.value.error ?? {}) as { details?: { excerpt?: unknown } }).details?.excerpt;
  return typeof excerpt === "string" ? excerptLines(excerpt) : [];
});
const printed = computed(() => !refused.value && typeof reply.value.text === "string" ? reply.value.text : "");
const message = computed(() => action.value === "propose" ? String((props.call.args as { message?: unknown } | undefined)?.message ?? "").trim() : "");
const stepWord = (kind: string, name: string) => ["source", "build", "test", "start"].includes(kind) ? t(`webServicePanel.build.step.${kind}`) : name;
const steps = computed(() => (brief.value?.steps ?? []).filter(step => step.state !== "pending").map(step => ({
  ...step, word: stepWord(step.kind, step.name), time: step.seconds ? formatDuration(step.seconds * 1000) : "",
  state: t(`webServicePanel.build.stepState.${["running", "succeeded", "failed", "cancelled", "skipped"].includes(step.state) ? step.state : "pending"}`),
})));
const unitId = computed(() => props.call.service?.id?.startsWith("wu_") ? props.call.service.id : "");
function output() {
  if (show && unitId.value && brief.value) show({ kind: "unit", id: unitId.value, tab: "versions", output: brief.value.build_id });
}
</script>

<template>
  <div class="service-details" data-testid="service-step-details">
    <pre v-if="refused" class="service-raw">{{ call.result?.text ?? "" }}</pre>
    <template v-else-if="brief">
      <p v-if="message" class="service-message"><span class="service-label">{{ t("webServiceSteps.details.message") }}</span>{{ message }}</p>
      <!-- Board 54: the lines that failed, mono 12/18 on the lightest fill; the word for an error in red. -->
      <pre v-if="lines.length" class="service-excerpt" tabindex="0" :aria-label="t('webServiceSteps.details.excerpt')"><span v-for="(line, index) in lines" :key="index" class="service-line"><template v-for="(piece, at) in excerptPieces(line)" :key="at"><b v-if="piece.bad">{{ piece.text }}</b><template v-else>{{ piece.text }}</template></template></span></pre>
      <StepMissing v-if="missing" :brief="brief" :unit-id="unitId" />
      <p v-else-if="failed && (action === 'build' || action === 'test')" class="service-note">{{ t(brief.tests?.failed ? "webServiceSteps.note.testsGoOn" : "webServiceSteps.note.goesOn") }}</p>
      <ol v-else-if="steps.length" class="service-steps" :aria-label="t('webServiceSteps.details.steps')">
        <li v-for="step in steps" :key="step.step" :class="`is-${step.kind}`"><span class="service-step-name">{{ step.word }}</span><span class="pg-sr-only">{{ step.state }}</span><span class="service-gap" /><span class="service-time">{{ step.time }}</span></li>
      </ol>
      <button v-if="show && unitId" type="button" class="service-link" data-testid="service-step-output" @click="output">{{ t("webServiceSteps.details.output") }}</button>
    </template>
    <template v-else-if="previewLines.length">
      <pre class="service-excerpt" tabindex="0" :aria-label="t('webServiceSteps.details.excerpt')"><span v-for="(line, index) in previewLines" :key="index" class="service-line"><template v-for="(piece, at) in excerptPieces(line)" :key="at"><b v-if="piece.bad">{{ piece.text }}</b><template v-else>{{ piece.text }}</template></template></span></pre>
      <p class="service-note">{{ t("webServiceSteps.details.previewGoesOn") }}</p>
    </template>
    <pre v-else-if="printed" class="service-log" tabindex="0">{{ printed }}</pre>
    <template v-else>
      <p v-if="message" class="service-message"><span class="service-label">{{ t("webServiceSteps.details.message") }}</span>{{ message }}</p>
      <CodeBlock :code="call.result?.text ?? ''" />
    </template>
  </div>
</template>

<style scoped>
.service-details { display: flex; flex-direction: column; gap: 8px; min-width: 0; }
.service-excerpt, .service-log, .service-raw { margin: 0; padding: 10px 12px; overflow: auto; border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); color: var(--el-text-color-regular); font: var(--pg-font-note)/var(--pg-line-note) var(--pg-mono); }
.service-excerpt:focus-visible, .service-log:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
.service-line { display: block; white-space: pre; min-height: 1.125rem; }
.service-excerpt b { color: var(--pg-danger-text); font-weight: 600; }
.service-log, .service-raw { max-height: 300px; white-space: pre-wrap; overflow-wrap: anywhere; }
.service-note { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.service-message { margin: 0; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); overflow-wrap: anywhere; }
.service-label { margin-right: 8px; color: var(--el-text-color-secondary); }
.service-steps { display: flex; flex-direction: column; margin: 0; padding: 0; list-style: none; }
.service-steps li { display: flex; align-items: center; gap: 8px; min-height: 24px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.service-step-name { color: var(--el-text-color-regular); }
.service-gap { flex: 1 1 auto; }
.service-time { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); font-variant-numeric: tabular-nums; white-space: nowrap; }
.service-link { align-self: flex-start; min-height: 24px; margin-left: -6px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: transparent; color: var(--pg-activity-link, var(--pg-link-color)); font: inherit; font-size: var(--pg-font-note); line-height: var(--pg-line-note); cursor: pointer; }
.service-link:hover { background: var(--el-fill-color-light); }
.service-link:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
@media (max-width: 600px) { .service-link { min-height: 44px; } }
</style>
