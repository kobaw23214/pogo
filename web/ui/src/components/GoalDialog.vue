<script setup lang="ts">
import { computed, nextTick, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import PgButton from "./base/PgButton.vue";
import PgField from "./base/PgField.vue";
import type { Goal } from "@/api/types";
import type { GoalBudget } from "@/api/client";
import { GOAL_LIMITS, goalFormErrors, wholeNumber } from "@/agent/goal";
import { formatCount } from "@/agent/usageSummary";

/**
 * Setting a goal, or changing the one there is (parity 8, web/goal.go):
 * when the work is done — the sentence goes as the conversation's message —
 * and a budget, rounds or tokens, at least one. What is wrong is said under
 * the field it is about, before anything is sent; what the server refuses is
 * said under the form.
 */
const props = defineProps<{
  modelValue: boolean;
  /** The goal being changed; none sets a new one. */
  goal?: Goal | null;
  /** What the condition starts as when setting: the message box's words. */
  draft?: string;
  busy?: boolean;
  submit: (condition: string, budget: GoalBudget) => Promise<string>;
}>();
const emit = defineEmits<{ "update:modelValue": [boolean] }>();
const { t, locale } = useI18n();

const open = computed({ get: () => props.modelValue, set: (v: boolean) => emit("update:modelValue", v) });
const condition = ref("");
const rounds = ref("");
const tokens = ref("");
const tried = ref(false);
const refused = ref("");
const box = ref<{ focus?: () => void } | null>(null);

watch(open, (now) => {
  if (!now) return;
  const goal = props.goal;
  condition.value = goal?.condition ?? props.draft ?? "";
  rounds.value = goal ? (goal.budget.rounds ? String(goal.budget.rounds) : "") : "5";
  tokens.value = goal?.budget.tokens ? String(goal.budget.tokens) : "";
  tried.value = false;
  refused.value = "";
}, { immediate: true });
// Into the condition once the dialog is open and drawn (before that there is nothing to focus).
function focusCondition() { void nextTick(() => box.value?.focus?.()); }

const errors = computed(() => goalFormErrors(condition.value, rounds.value, tokens.value, t, n => formatCount(n, locale.value)));
const conditionError = computed(() => errors.value.condition);
const budgetError = computed(() => errors.value.budget);

async function send() {
  tried.value = true;
  refused.value = "";
  if (conditionError.value || budgetError.value || props.busy) return;
  const budget: GoalBudget = {};
  if (wholeNumber(rounds.value) > 0) budget.rounds = wholeNumber(rounds.value);
  if (wholeNumber(tokens.value) > 0) budget.tokens = wholeNumber(tokens.value);
  refused.value = await props.submit(condition.value.trim(), budget);
}
function onKeydown(event: KeyboardEvent) {
  // Ctrl/⌘+Enter sends from the condition; Enter alone is a new line there.
  if (event.key === "Enter" && (event.metaKey || event.ctrlKey) && !event.isComposing) {
    event.preventDefault();
    void send();
  }
}
</script>

<template>
  <el-dialog v-model="open" :title="t(goal ? 'goal.editTitle' : 'goal.setTitle')" width="min(560px, calc(100vw - 32px))" append-to-body class="goal-dialog" @opened="focusCondition">
    <form class="goal-form" data-testid="goal-dialog" novalidate @submit.prevent="send" @keydown="onKeydown">
      <p class="goal-hint">{{ t("goal.hint") }}</p>
      <PgField :label="t('goal.conditionLabel')" :error="tried ? conditionError : ''">
        <template #default="{ id, describedby, invalid }">
          <el-input :id="id" ref="box" v-model="condition" type="textarea" :autosize="{ minRows: 3, maxRows: 8 }" :maxlength="GOAL_LIMITS.condition"
            :placeholder="t('goal.conditionPlaceholder')" :aria-describedby="describedby" :aria-invalid="invalid" data-testid="goal-condition" />
        </template>
      </PgField>
      <PgField :label="t('goal.budgetLabel')" :error="tried ? budgetError : ''" group>
        <template #default="{ describedby, invalid }">
          <div class="goal-budget">
            <label class="goal-budget-item">
              <span class="goal-budget-name">{{ t("goal.roundsLabel") }}</span>
              <el-input v-model="rounds" inputmode="numeric" :aria-describedby="describedby" :aria-invalid="invalid" data-testid="goal-rounds" />
            </label>
            <label class="goal-budget-item">
              <span class="goal-budget-name">{{ t("goal.tokensLabel") }}</span>
              <el-input v-model="tokens" inputmode="numeric" :aria-describedby="describedby" :aria-invalid="invalid" data-testid="goal-tokens" />
            </label>
          </div>
        </template>
      </PgField>
      <p v-if="refused" class="goal-refused" role="alert" data-testid="goal-refused">{{ refused }}</p>
      <div class="goal-form-actions">
        <PgButton :disabled="busy" @click="open = false">{{ t("common.cancel") }}</PgButton>
        <PgButton type="submit" variant="solid" :loading="busy" data-testid="goal-submit">{{ t(goal ? "goal.submitEdit" : "goal.submitSet") }}</PgButton>
      </div>
    </form>
  </el-dialog>
</template>

<style scoped>
.goal-form { display: flex; flex-direction: column; gap: 16px; }
.goal-hint { margin: 0; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.goal-budget { display: flex; flex-wrap: wrap; gap: 8px 16px; }
.goal-budget-item { display: flex; flex: 1 1 200px; flex-direction: column; gap: 4px; min-width: 0; }
.goal-budget-name { color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.goal-refused { margin: 0; color: var(--pg-danger-text); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.goal-form-actions { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 8px; }
@media (max-width: 599px) {
  .goal-form-actions :deep(.pg-btn) { min-height: 44px; }
}
</style>
