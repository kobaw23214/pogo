<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import type { ToolResult, UserInputQuestion } from "@/api/types";
import { vTip } from "@/components/base/tip";
import BlockGlyph from "../blocks/BlockGlyph.vue";

const props = defineProps<{ args: unknown; result?: ToolResult }>();
const { t } = useI18n();
const questions = computed<UserInputQuestion[]>(() => {
  const source = props.result?.details && typeof props.result.details === "object" ? props.result.details : props.args;
  if (!source || typeof source !== "object" || !("questions" in source) || !Array.isArray(source.questions)) return [];
  return source.questions as UserInputQuestion[];
});
const answers = computed<Record<string, string[]>>(() => {
  const source = props.result?.details && typeof props.result.details === "object" ? props.result.details : undefined;
  if (!source || !("answers" in source) || !source.answers || typeof source.answers !== "object") return {};
  return source.answers as Record<string, string[]>;
});
/** Every answer given, in question order, with the question it answers. */
const answered = computed(() => questions.value.flatMap(question =>
  (answers.value[question.id] ?? []).map((answer, index) => ({ key: `${question.id}:${index}`, question: question.question, answer }))));
const status = computed(() => {
  const details = props.result?.details;
  return details && typeof details === "object" && "status" in details && typeof details.status === "string" ? details.status : "";
});
const asynchronous = computed(() => {
  const details = props.result?.details;
  return !!(details && typeof details === "object" && "async" in details && details.async === true);
});
</script>

<template>
  <!-- Answered (board 16): one line in the conversation — "你的选择" and what
       was chosen, each answer a tag that names its question on hover. -->
  <section v-if="questions.length" class="user-input-result" :aria-label="t('toolCall.names.request_user_input')">
    <div v-if="answered.length" class="answered-line">
      <BlockGlyph class="answered-mark" name="check" />
      <span class="answer-label">{{ t("userInput.answered") }}</span>
      <span v-for="item in answered" :key="item.key" v-tip="item.question" class="answer" :aria-label="`${item.question} ${item.answer}`">{{ item.answer }}</span>
    </div>
    <template v-for="question in questions" :key="question.id">
      <p v-if="!answers[question.id]?.length && (!result || status === 'pending')" class="not-answered">{{ question.question }} · {{ asynchronous ? t("userInput.asyncWaiting") : t("userInput.waiting") }}</p>
      <p v-else-if="!answers[question.id]?.length" class="not-answered">{{ question.question }} · {{ t("userInput.notAnswered") }}</p>
    </template>
  </section>
</template>

<style scoped lang="scss">
.user-input-result { display: grid; gap: 4px; min-width: 0; }
.answered-line { display: flex; align-items: center; flex-wrap: wrap; gap: 6px 8px; min-height: 32px; }
.answered-mark { flex: none; font-size: 0.875rem; color: var(--pg-success-text); }
.answer-label { color: var(--el-text-color-regular); font-size: var(--pg-font-aux); font-weight: 500; line-height: var(--pg-line-aux); }
.answer { padding: 0 8px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-tag); background: var(--el-bg-color); color: var(--el-text-color-primary); font-size: var(--pg-font-aux); line-height: 1.375rem; white-space: pre-wrap; overflow-wrap: anywhere; }
.not-answered { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
</style>
