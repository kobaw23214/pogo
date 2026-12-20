<script setup lang="ts">
import { computed, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import type { PlanDecisionDetails } from "@/api/types";
import AnswerText from "../AnswerText.vue";
import BlockGlyph from "../blocks/BlockGlyph.vue";

/**
 * A plan that was decided, as one line in the work (core-finish "一之二"):
 *
 *   ✓ 已同意计划  补上测试入口      之后：只问命令        查看计划 ⌄
 *   ↩ 没有同意计划  补上测试入口                          查看计划 ⌄
 *     你的意见：先别动 README
 *   ◷ 先不决定  补上测试入口                              查看计划 ⌄
 *
 * The plan itself opens underneath, as it was written. Put aside is the
 * person's own "先不决定": the plan stays where it can be read again.
 */
const props = defineProps<{ details: PlanDecisionDetails }>();
const { t, te } = useI18n();
const planId = `plan-${useId()}`;
const open = ref(false);
const approved = computed(() => props.details.status === "approved");
const putAside = computed(() => props.details.status === "undecided");
const level = computed(() => {
  const mode = props.details.mode;
  return approved.value && mode && te(`policyPicker.modes.${mode}.label`) ? t(`policyPicker.modes.${mode}.label`) : "";
});
</script>

<template>
  <section class="plan-result" :class="approved ? 'approved' : putAside ? 'put-aside' : 'rejected'" data-testid="plan-result" :data-status="details.status">
    <div class="plan-line">
      <BlockGlyph class="plan-mark" :name="approved ? 'check' : putAside ? 'clock' : 'undo'" />
      <span class="plan-what">{{ approved ? t("planCard.approved") : putAside ? t("planCard.skip") : t("planCard.rejected") }}</span>
      <span v-if="details.title" class="plan-title">{{ details.title }}</span>
      <span v-if="approved && details.edited" class="plan-level" data-testid="plan-result-edited">{{ t("planCard.editedMark") }}</span>
      <span v-if="level" class="plan-level">{{ t("planCard.approvedThen", { level }) }}</span>
      <span class="spacer" />
      <button type="button" class="plan-toggle" :aria-expanded="open" :aria-controls="planId" @click="open = !open">
        {{ open ? t("planCard.hide") : t("planCard.show") }}<BlockGlyph :name="open ? 'chevron-up' : 'chevron-down'" />
      </button>
    </div>
    <p v-if="!approved && details.feedback" class="plan-feedback">{{ t("planCard.feedback", { text: details.feedback }) }}</p>
    <div v-if="open" :id="planId" class="plan-text"><AnswerText :source="details.plan" passive /></div>
  </section>
</template>

<style scoped lang="scss">
.plan-result { display: grid; gap: 4px; min-width: 0; }
.plan-line { display: flex; align-items: center; flex-wrap: wrap; gap: 4px 8px; min-height: 32px; }
.plan-mark { flex: none; font-size: 0.875rem; color: var(--el-text-color-secondary); }
.approved .plan-mark { color: var(--pg-success-text); }
.plan-what { color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.plan-title { min-width: 0; overflow: hidden; color: var(--el-text-color-primary); font-size: var(--pg-font-aux); font-weight: 500; line-height: var(--pg-line-aux); text-overflow: ellipsis; white-space: nowrap; }
.plan-level { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); white-space: nowrap; }
.spacer { flex: 1 1 auto; }
.plan-toggle {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 28px;
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--el-text-color-secondary);
  font: inherit;
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  cursor: pointer;

  &:hover { color: var(--el-text-color-primary); }
  .block-glyph { font-size: 0.875rem; }
}
.plan-feedback { margin: 0 0 0 22px; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); overflow-wrap: anywhere; white-space: pre-wrap; }
.plan-text { margin: 4px 0 4px 22px; padding: 12px 14px; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-card); background: var(--el-fill-color-extra-light); font-size: var(--pg-font-ui); }
/* The plan as it was decided: no link after each heading, as on its card (recheck N9). */
.plan-text :deep(.heading-anchor) { display: none; }
</style>
