<script setup lang="ts">
import { useI18n } from "vue-i18n";
import type { RuleGroupEffect } from "@/api/types";

/**
 * What a rule group does with a matching command, as a word on a tint (board
 * 67): 拒绝 in the danger colour, 先问 in the warning colour, 允许 in the
 * success colour, a preset's 仍需确认 on the neutral fill. Always the word: the
 * tint alone says nothing to a reader who cannot see it.
 */
defineProps<{ effect: RuleGroupEffect }>();
const { t } = useI18n();
</script>

<template>
  <span class="rule-pill" :data-effect="effect">{{ t(`allowRules.effects.${effect}`) }}</span>
</template>

<style scoped>
.rule-pill {
  display: inline-flex;
  align-items: center;
  flex: none;
  height: 20px;
  padding: 0 7px;
  border-radius: var(--pg-radius-tag);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-aux);
  font-weight: 500;
  white-space: nowrap;
}
.rule-pill[data-effect="deny"] { color: var(--pg-danger-text); background: var(--el-color-danger-light-9); }
.rule-pill[data-effect="ask"] { color: var(--pg-warning-text); background: var(--el-color-warning-light-9); }
.rule-pill[data-effect="allow"] { color: var(--pg-success-text); background: var(--el-color-success-light-9); }
.rule-pill[data-effect="confirm"] { color: var(--el-text-color-regular); background: var(--el-fill-color); }
</style>
