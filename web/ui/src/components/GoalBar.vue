<script setup lang="ts">
import { computed, useId } from "vue";
import { useI18n } from "vue-i18n";
import PgButton from "./base/PgButton.vue";
import type { Goal } from "@/api/types";
import { goalView } from "@/agent/goal";
import { Target } from "@/components/icons/lineIcons";

/**
 * The conversation's goal, above the message box (parity 8, web/goal.go):
 *
 *   ◎ 目标  tests/ 下的测试全部通过
 *     进行中 · 第 3/10 轮 · 12.3万 / 50万 token
 *     还差：test_parse 还没跑过
 *                                              暂停  修改  停止
 *
 * What it is doing — or why it waits, or that it is met — is the first word
 * of the second line, in words; the colour of the mark only repeats it. The
 * judge's latest word is the third line: what is still missing, or why the
 * goal is met.
 */
const props = defineProps<{
  goal: Goal;
  /** Whether this reader may act on it: not a group's viewer, not an embedded page. */
  canAct?: boolean;
  busy?: boolean;
}>();
const emit = defineEmits<{ pause: []; resume: []; edit: []; clear: [] }>();
const { t, locale } = useI18n();
const titleId = `goal-${useId()}`;
const view = computed(() => goalView(props.goal, t, locale.value));
</script>

<template>
  <section class="goal-bar" :class="`is-${view.state}`" :aria-labelledby="titleId" data-testid="goal-bar" :data-state="view.state" :data-reason="goal.reason || undefined">
    <div class="goal-head">
      <Target class="goal-mark" />
      <h3 :id="titleId" class="goal-title"><span class="goal-label">{{ t("goal.label") }}</span><span class="goal-condition" data-testid="goal-condition-text">{{ goal.condition }}</span></h3>
    </div>
    <p class="goal-status" aria-live="polite" data-testid="goal-status"><strong class="goal-state">{{ t(view.stateKey) }}</strong><span class="goal-dot" aria-hidden="true">·</span><span>{{ view.rounds }}</span><span class="goal-dot" aria-hidden="true">·</span><span>{{ view.tokens }}</span></p>
    <p v-if="view.judged" class="goal-judged" data-testid="goal-judged">{{ t(view.judged.key, { text: view.judged.text }) }}</p>
    <div v-if="canAct" class="goal-actions">
      <PgButton v-if="view.canPause" size="sm" :disabled="busy" data-testid="goal-pause" @click="emit('pause')">{{ t("goal.pause") }}</PgButton>
      <PgButton v-if="view.canResume" size="sm" variant="solid" :disabled="busy" data-testid="goal-resume" @click="emit('resume')">{{ t("goal.resume") }}</PgButton>
      <PgButton size="sm" :variant="view.needsBudget ? 'solid' : 'outline'" :disabled="busy" data-testid="goal-edit" @click="emit('edit')">{{ t("goal.edit") }}</PgButton>
      <PgButton size="sm" variant="text" :disabled="busy" data-testid="goal-clear" @click="emit('clear')">{{ t(view.state === "met" ? "goal.dismiss" : "goal.clear") }}</PgButton>
    </div>
  </section>
</template>

<style scoped>
/* One block in the stack above the message box; its edge carries the state
   in forced colours too (a border, not only a fill). */
.goal-bar { display: grid; gap: 4px; padding: 10px 12px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-card); background: var(--el-bg-color); color: var(--el-text-color-primary); }
.goal-bar.is-met { border-color: var(--el-color-success-light-5); }
.goal-bar.is-paused { border-color: var(--el-border-color); }
.goal-head { display: flex; align-items: flex-start; gap: 8px; min-width: 0; }
.goal-mark { flex: none; width: 1rem; height: 1rem; margin-top: 0.15em; color: var(--el-text-color-secondary); }
.is-active .goal-mark { color: var(--pg-accent-text); }
.is-met .goal-mark { color: var(--pg-success-text); }
.goal-title { display: flex; flex-wrap: wrap; align-items: baseline; gap: 4px 8px; min-width: 0; margin: 0; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 600; }
.goal-label { flex: none; }
/* The condition can be long: two lines here, the whole of it in 修改. */
.goal-condition { display: -webkit-box; min-width: 0; overflow: hidden; -webkit-box-orient: vertical; -webkit-line-clamp: 2; color: var(--el-text-color-regular); font-weight: 400; overflow-wrap: anywhere; }
.goal-status, .goal-judged { margin: 0 0 0 24px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.goal-status { display: flex; flex-wrap: wrap; gap: 0 6px; color: var(--el-text-color-secondary); font-variant-numeric: tabular-nums; }
.goal-state { color: var(--el-text-color-primary); font-weight: 600; }
.is-met .goal-state { color: var(--pg-success-text); }
.goal-judged { color: var(--el-text-color-regular); overflow-wrap: anywhere; }
.goal-actions { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 8px; margin-top: 4px; }
@media (max-width: 599px) {
  .goal-status, .goal-judged { margin-left: 0; }
  .goal-actions :deep(.pg-btn) { min-height: 44px; }
}
</style>
