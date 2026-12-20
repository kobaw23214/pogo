<script setup lang="ts">
import { computed, watch } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton } from "@/components/base";
import LinkButton from "@/components/LinkButton.vue";
import { announce } from "@/a11y/announce";
import type { FirstStep, FirstStepId, FirstStepsView } from "@/agent/firstSteps";
import { Check as CheckIcon, Warning } from "@/components/icons/lineIcons";

/**
 * The card at the top of "My Agents" on a first visit (ui-details 43).
 *
 * Not a tour: three things to do, the next one with its button, each ticked
 * once it is done. What it shows is decided by agent/firstSteps.ts; this is
 * the drawing. An ordinary account in a workspace with no model gets the
 * other card instead — it says whom to ask, and lets the page be read again.
 */
const props = defineProps<{ view: FirstStepsView }>();
const emit = defineEmits<{
  /** The button of the step that is next. */
  act: [FirstStepId];
  dismiss: [];
  /** "Check again" on the card that has no steps to offer. */
  retry: [];
}>();
const { t } = useI18n();

const steps = computed(() => (props.view.kind === "steps" ? props.view.steps : []));
const progress = computed(() =>
  props.view.kind === "steps" ? t("firstSteps.progress", { total: props.view.total, done: props.view.done }, props.view.done) : "",
);

function detail(step: FirstStep): string {
  if (step.id === "model") {
    if (step.done) return t("firstSteps.modelDone", { provider: step.provider || step.subject, model: step.subject });
    return t(step.placeholder ? "firstSteps.modelPlaceholder" : "firstSteps.modelTodo");
  }
  if (step.id === "agent") return step.done ? t("firstSteps.agentDone", { name: step.subject }) : t("firstSteps.agentTodo");
  return step.done ? "" : t("firstSteps.messageTodo");
}

// A step done is said once, politely (board 65): most are done on another
// page — the model is connected under Models — so what this card showed last
// time is remembered for the life of the page, and a step done since is
// announced when the card comes back.
watch(
  () => steps.value.map((step, index) => ({ id: step.id, n: index + 1, done: step.done })),
  (now) => {
    const before = seenDone;
    seenDone = new Set(now.filter((step) => step.done).map((step) => step.id));
    if (!before) return;
    for (const step of now) {
      if (step.done && !before.has(step.id)) announce(t("firstSteps.stepDone", { n: step.n, name: t(`firstSteps.${step.id}`) }));
    }
  },
  { immediate: true },
);
</script>

<script lang="ts">
/** The steps done when the card was last drawn; null before it has been. */
let seenDone: Set<string> | null = null;
</script>

<template>
  <section v-if="view.kind === 'steps'" class="first-steps" aria-labelledby="first-steps-title" data-testid="first-steps">
    <h2 id="first-steps-title">{{ t("firstSteps.title") }}</h2>
    <p class="progress" role="status">{{ progress }}</p>
    <ol class="steps">
      <li v-for="step in steps" :key="step.id" class="step" :class="{ 'is-done': step.done, 'is-current': step.current }" :aria-current="step.current ? 'step' : undefined">
        <span class="mark" aria-hidden="true">
          <CheckIcon v-if="step.done" width="12" height="12" />
        </span>
        <span class="text">
          <span class="name"><span class="sr-only">{{ t(step.done ? "firstSteps.done" : "firstSteps.todo") }}: </span>{{ t(`firstSteps.${step.id}`) }}<span v-if="step.id === 'model'" class="only">{{ t("firstSteps.adminOnly") }}</span></span>
          <span v-if="detail(step)" class="detail">{{ detail(step) }}</span>
        </span>
        <PgButton v-if="step.current" class="go" variant="solid" :data-testid="`first-steps-${step.id}`" @click="emit('act', step.id)">{{ t(`firstSteps.${step.id}Action`) }}</PgButton>
      </li>
    </ol>
    <LinkButton class="dismiss" data-testid="first-steps-dismiss" @click="emit('dismiss')">{{ t("firstSteps.dismiss") }}</LinkButton>
  </section>

  <section v-else-if="view.kind === 'blocked'" class="first-steps is-blocked" aria-labelledby="first-steps-blocked" data-testid="first-steps-blocked">
    <span class="sign" aria-hidden="true">
      <Warning width="16" height="16" />
    </span>
    <h2 id="first-steps-blocked">{{ t("firstSteps.blockedTitle") }}</h2>
    <p class="body">{{ t("firstSteps.blockedBody") }}</p>
    <PgButton class="retry" data-testid="first-steps-retry" @click="emit('retry')">{{ t("firstSteps.blockedRetry") }}</PgButton>
  </section>
</template>

<style scoped>
.first-steps {
  display: flex;
  flex-direction: column;
  width: min(560px, 100%);
  padding: 20px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-bubble);
  background: var(--el-bg-color);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
}

h2 {
  margin: 0;
  font-size: var(--pg-font-body);
  font-weight: 600;
  line-height: 1.5rem;
}

.progress {
  margin: 4px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.steps {
  display: flex;
  flex-direction: column;
  margin: 12px 0 0;
  padding: 0;
  list-style: none;
}

.step {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 56px;
  padding: 8px 0;
  box-sizing: border-box;
  border-top: 1px solid var(--el-border-color-extra-light);
}

/* An empty ring is a step still to do: ink for the next one, the control
   edge for the ones after it. A filled one, with a tick, is done. */
.mark {
  flex: 0 0 20px;
  display: flex;
  align-items: center;
  justify-content: center;
  height: 20px;
  box-sizing: border-box;
  border: 1.5px solid var(--pg-control-edge);
  border-radius: 50%;
  color: var(--el-bg-color);
}
.step.is-current .mark {
  border-color: var(--el-text-color-primary);
}
.step.is-done .mark {
  border-color: var(--el-color-success);
  background: var(--el-color-success);
}

/* Its basis is nothing, so on a phone, where the row wraps to put the button
   underneath, long words never wrap away from their ring. */
.text {
  flex: 1 1 0;
  display: flex;
  flex-direction: column;
  min-width: 0;
}
.name {
  color: var(--el-text-color-regular);
}
.step.is-current .name {
  color: var(--el-text-color-primary);
  font-weight: 500;
}
.step.is-done .name {
  color: var(--el-text-color-secondary);
}
/* "Only administrators see this": a quiet tag after the step's name, in words
   (board 65), so whoever shares a screen knows the step is not theirs. */
.only {
  display: inline-block;
  margin-left: 8px;
  padding: 0 6px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  font-weight: 400;
  line-height: 1.25rem;
  vertical-align: 1px;
  white-space: nowrap;
}
.detail {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
}

.dismiss {
  align-self: flex-start;
  margin: 8px 0 0 -4px;
}

.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip-path: inset(50%);
  white-space: nowrap;
}

/* ── no model, and not this account's to connect ── */
.first-steps.is-blocked {
  width: min(384px, 100%);
  align-items: flex-start;
}
.sign {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  border-radius: var(--pg-radius-control);
  background: var(--el-color-warning-light-9);
  color: var(--pg-warning-text);
}
.is-blocked h2 {
  margin-top: 12px;
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
}
.body {
  margin: 4px 0 0;
  color: var(--el-text-color-regular);
}
.retry {
  margin-top: 16px;
}

/* A phone: the button goes under the words it belongs to, at full width. */
@media (max-width: 600px) {
  .first-steps {
    padding: 16px;
  }
  .step {
    flex-wrap: wrap;
  }
  .step .go {
    flex: 1 0 100%;
    height: 44px;
    margin: 4px 0 4px 32px;
    max-width: calc(100% - 32px);
  }
  .retry {
    height: 44px;
  }
}
</style>
