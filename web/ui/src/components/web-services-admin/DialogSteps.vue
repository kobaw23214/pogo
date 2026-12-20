<script setup lang="ts">
import { useI18n } from "vue-i18n";
import { Check } from "@/components/icons/lineIcons";

/** The steps of a dialog that goes through some (ui-details 63, 64): each with
 *  its number, a tick once it is done, the one it is at filled, and lines
 *  between them. A screen reader hears where it is: "step 2 of 3: check". */
const props = defineProps<{ steps: readonly string[]; current: number }>();
const { t } = useI18n();
const where = () => t("webServiceSettings.steps.where", { n: props.current + 1, of: props.steps.length, name: props.steps[props.current] ?? "" });
</script>

<template>
  <ol class="steps" :aria-label="where()" data-testid="ws-admin-steps">
    <li v-for="(name, i) in steps" :key="name" class="step" :class="{ 'is-done': i < current, 'is-now': i === current }" :aria-current="i === current ? 'step' : undefined">
      <span class="step__mark" aria-hidden="true"><Check v-if="i < current" /><template v-else>{{ i + 1 }}</template></span>
      <span class="step__name">{{ name }}</span>
    </li>
  </ol>
</template>

<style scoped>
.steps {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 0 0 16px;
  padding: 0;
  list-style: none;
  counter-reset: none;
}

.step {
  display: flex;
  flex: 1 1 auto;
  align-items: center;
  gap: 6px;
  min-width: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.step:last-child {
  flex: none;
}

/* The line to the next step. */
.step:not(:last-child)::after {
  content: "";
  flex: 1 1 auto;
  min-width: 12px;
  height: 1px;
  margin-left: 6px;
  background: var(--el-border-color);
}

.step__mark {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 18px;
  height: 18px;
  border: 1px solid var(--el-border-color-darker);
  border-radius: 50%;
  font-size: 0.6875rem;
  font-variant-numeric: tabular-nums;
}

.step__mark svg {
  width: 11px;
  height: 11px;
}

.step__name {
  flex: none;
  white-space: nowrap;
}

.step.is-now {
  color: var(--el-text-color-primary);
  font-weight: 600;
}

.step.is-now .step__mark {
  border-color: var(--pg-solid);
  background: var(--pg-solid);
  color: var(--pg-on-solid);
}

.step.is-done .step__mark {
  border-color: var(--el-color-success-light-7);
  background: var(--el-color-success-light-9);
  color: var(--pg-success-text);
}
</style>
