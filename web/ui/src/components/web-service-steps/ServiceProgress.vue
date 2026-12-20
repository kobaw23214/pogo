<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import { useI18n } from "vue-i18n";
import type { TimelineCall } from "@/agent/timeline";
import { serviceAction, serviceNameOf } from "@/agent/webServiceSteps";
import BuildSteps from "@/components/web-services/BuildSteps.vue";
import { useStepRun } from "./useStepRun";
import { itemVersionName } from "@/components/web-services/model";

/**
 * How a build, a test or a swap the Agent started goes (ui-details 52, 54):
 * a line a step — the source, building, testing, starting — the one under
 * way breathing, how long at the right. Under the step's row; under the
 * status line while the work is folded. Nothing until the page has heard of
 * the build.
 */
const props = defineProps<{ call: TimelineCall }>();
const { t } = useI18n();
const { run, unitId, panel } = useStepRun(() => props.call);
const now = ref(Date.now());
let clock: ReturnType<typeof setInterval> | undefined;
onMounted(() => { clock = setInterval(() => { now.value = Date.now(); }, 1000); });
onBeforeUnmount(() => clearInterval(clock));
const name = computed(() => props.call.service?.name || serviceNameOf(props.call.service?.id));
// After the person said yes, a proposal goes on to put its version into use: which one, the service says.
const swapping = computed(() => serviceAction(props.call.args) === "propose" && !!run.value);
const version = computed(() => {
  const item = unitId.value && panel ? panel.itemOf(`unit:${unitId.value}`) : undefined;
  return item?.activation?.version ? itemVersionName(item, item.activation.version) : "";
});
</script>

<template>
  <section v-if="run" class="step-progress" data-testid="service-step-progress" :aria-label="t('webServiceSteps.progress.label', { name: name || t('webServiceSteps.verb.other') })">
    <p v-if="swapping && version" class="step-progress-title">{{ t("webServiceSteps.progress.swapping", { n: version }) }}</p>
    <BuildSteps :run="run" :now="now" />
  </section>
</template>

<style scoped>
.step-progress { display: flex; flex-direction: column; min-width: 0; }
.step-progress-title { margin: 0 0 2px; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
</style>
