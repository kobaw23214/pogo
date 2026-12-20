<script setup lang="ts">
import { computed, inject, nextTick, provide, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import AnswerText from "./AnswerText.vue";
import PgButton from "./base/PgButton.vue";
import PgMenu from "./base/PgMenu.vue";
import type { PgMenuItem } from "./base/menu";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import { answerHeadingBaseKey } from "./answerHeadings";
import { blockRepairScopeKey } from "./blocks/blockRepair";
import type { PendingUserInput, PolicyMode } from "@/api/types";
import { approveAnswer, defaultPlanLevel, MAX_PLAN_LENGTH, PLAN_LEVELS, planLevelsOffered, planPolicyKey, reviseAnswer } from "@/agent/planDecision";

/**
 * A plan the Agent submitted, waiting for a decision (core-finish "一之二").
 * It sits where a question would, above the composer, but it is not a
 * question: the plan is shown as it was written, and there are two things to
 * do with it.
 *
 *   ▤ 计划 · 补上测试入口
 *   ┌─────────────────────────────────────────────┐
 *   │ (the plan, as Markdown; scrolls when long)  │
 *   └─────────────────────────────────────────────┘
 *   同意之后才会动手。
 *   先不决定        [同意后：只问命令 ⌄] [要求修改] [同意 ↵]
 *
 * 同意 continues in the level shown — the one the conversation was in before
 * plan mode unless another is picked. 要求修改 opens a box; what is written
 * goes back to the Agent, which submits the plan again. Approving is only
 * ever the button: nothing typed counts as a yes. Enter approves (outside the
 * box), Esc decides later.
 *
 * 编辑计划 (parity 2.1) turns the plan into its own text to change in place;
 * approved, the changed version is the plan — what the Agent is told to carry
 * out (web/plan.go planTextID). "还原" puts the Agent's version back.
 */
const props = defineProps<{
  request: PendingUserInput & { plan: { title?: string; plan: string } };
  pending?: boolean;
  error?: string;
}>();
const emit = defineEmits<{ decide: [answers: Record<string, string[]>]; skip: [] }>();
const { t } = useI18n();
const uid = useId();
const policy = inject(planPolicyKey, null);
// Under the card's own name (an h3), the plan's top heading is an h4.
provide(answerHeadingBaseKey, 4);
// A plan waiting for a decision is not yet a text the conversation keeps, and
// the person may have changed it: a chart or a diagram in it is mended here
// only, never sent to be written again (blocks/blockRepair.ts).
provide(blockRepairScopeKey, null);

const box = ref<HTMLTextAreaElement | null>(null);
const editBox = ref<HTMLTextAreaElement | null>(null);
const editButton = ref<{ $el?: HTMLElement } | null>(null);
const reviseButton = ref<{ $el?: HTMLElement } | null>(null);
const approveButton = ref<{ $el?: HTMLElement } | null>(null);
const revising = ref(false);
// The plan as the person is making it: the Agent's until they change it.
const editing = ref(false);
const draft = ref(props.request.plan.plan);
const edited = computed(() => !!draft.value.trim() && draft.value.trim() !== props.request.plan.plan.trim());
const shown = computed(() => (edited.value ? draft.value : props.request.plan.plan));
const feedback = ref("");
const levelsOffered = computed(() => planLevelsOffered(props.request));
const picked = ref<PolicyMode | null>(null);
const level = computed<PolicyMode>(() => picked.value ?? defaultPlanLevel(policy?.value));
const levelItems = computed<PgMenuItem[]>(() => PLAN_LEVELS.map(mode => ({
  key: mode, label: t(`policyPicker.modes.${mode}.label`), description: t(`policyPicker.modes.${mode}.desc`), checked: mode === level.value,
})));

function approve() {
  if (props.pending) return;
  emit("decide", approveAnswer(levelsOffered.value ? level.value : null, edited.value ? draft.value : undefined));
}
function startEditing() {
  revising.value = false;
  editing.value = true;
  void nextTick(() => editBox.value?.focus());
}
function stopEditing() {
  editing.value = false;
  // A text emptied out is no plan: what was there stays.
  if (!draft.value.trim()) draft.value = props.request.plan.plan;
  void nextTick(() => editButton.value?.$el?.focus());
}
function restore() {
  draft.value = props.request.plan.plan;
  editing.value = false;
  void nextTick(() => editButton.value?.$el?.focus());
}
function startRevising() {
  if (editing.value) stopEditing();
  revising.value = true;
  void nextTick(() => box.value?.focus());
}
// The box closed without sending — 取消 or Esc: the button that opened it
// takes focus back, rather than the page (the 取消 pressed is gone with it).
function stopRevising() {
  revising.value = false;
  void nextTick(() => reviseButton.value?.$el?.focus());
}
function sendRevision() {
  if (props.pending || !feedback.value.trim()) return;
  emit("decide", reviseAnswer(feedback.value));
}
function onKeydown(event: KeyboardEvent) {
  const target = event.target as HTMLElement | null;
  if (event.key === "Escape") {
    event.preventDefault();
    if (editing.value) stopEditing();
    else if (revising.value) stopRevising();
    else if (!props.pending) emit("skip");
    return;
  }
  if (event.key !== "Enter" || event.isComposing || event.keyCode === 229) return;
  if (target?.tagName === "TEXTAREA") {
    // In a box Enter is a new line. Ctrl/⌘+Enter sends the notes back, or
    // finishes editing the plan: it never approves it.
    if (event.metaKey || event.ctrlKey) {
      event.preventDefault();
      if (target === editBox.value) stopEditing();
      else sendRevision();
    }
    return;
  }
  // A focused button or menu row answers Enter itself.
  if (target?.closest("button, [role=menu], a")) return;
  event.preventDefault();
  approve();
}

/**
 * Put focus on the card (Shift+Tab from the composer); false when there is
 * nothing to go to. Like the confirmation card it lands on the answer, where
 * the ring shows it: 同意, which Enter takes anyway — or, with a box open, the
 * box being written in. The card's name is read on the way in (the region).
 */
function focus(): boolean {
  const target = editing.value ? editBox.value : revising.value ? box.value : approveButton.value?.$el;
  if (!target) return false;
  target.focus({ preventScroll: true });
  return true;
}
defineExpose({ focus });
</script>

<template>
  <section class="plan-card" role="region" :aria-labelledby="`${uid}-title`" data-testid="plan-card" @keydown="onKeydown">
    <header class="plan-head">
      <span class="plan-mark" aria-hidden="true"><BlockGlyph name="book" /></span>
      <h3 :id="`${uid}-title`" class="plan-name">
        <span class="plan-label">{{ t("planCard.label") }}</span>
        <span v-if="request.plan.title" class="plan-title">{{ request.plan.title }}</span>
      </h3>
      <span class="spacer" />
      <PgButton ref="editButton" size="sm" variant="text" :disabled="pending" :aria-pressed="editing" data-testid="plan-edit" @click="editing ? stopEditing() : startEditing()">
        <BlockGlyph :name="editing ? 'check' : 'pencil'" />{{ editing ? t("planCard.editDone") : t("planCard.edit") }}
      </PgButton>
    </header>
    <textarea
      v-if="editing"
      ref="editBox"
      v-model="draft"
      class="plan-edit"
      :maxlength="MAX_PLAN_LENGTH"
      :aria-label="t('planCard.editLabel')"
      :disabled="pending"
      spellcheck="false"
      data-testid="plan-edit-box"
    />
    <!-- Focusable so the keyboard can scroll a long plan. -->
    <div v-else class="plan-body" tabindex="0" role="group" :aria-label="request.plan.title || t('planCard.label')">
      <AnswerText :source="shown" />
    </div>
    <p v-if="edited" class="plan-hint plan-edited" data-testid="plan-edited">
      <span>{{ t("planCard.edited") }} · {{ t("planCard.editHint") }}</span>
      <button type="button" class="link" :disabled="pending" data-testid="plan-restore" @click="restore">{{ t("planCard.restore") }}</button>
    </p>
    <p v-else class="plan-hint">{{ t("planCard.hint") }}</p>
    <textarea
      v-if="revising"
      ref="box"
      v-model="feedback"
      class="plan-revise"
      rows="3"
      maxlength="2000"
      :placeholder="t('planCard.revisePlaceholder')"
      :aria-label="t('planCard.revise')"
      :disabled="pending"
      data-testid="plan-revise-box"
    />
    <footer class="plan-foot">
      <button type="button" class="link" :disabled="pending" data-testid="plan-skip" @click="emit('skip')">{{ t("planCard.skip") }}</button>
      <span class="spacer" />
      <template v-if="revising">
        <PgButton size="sm" :disabled="pending" data-testid="plan-revise-cancel" @click="stopRevising">{{ t("planCard.cancel") }}</PgButton>
        <PgButton size="sm" variant="solid" :loading="pending" :disabled="!feedback.trim()" data-testid="plan-send-revision" @click="sendRevision">{{ t("planCard.sendRevision") }}</PgButton>
      </template>
      <template v-else>
        <PgMenu v-if="levelsOffered" :items="levelItems" :label="t('planCard.levels')" placement="top-end" :width="300" @select="(key: string) => (picked = key as PolicyMode)">
          <template #trigger="{ props: trigger }">
            <PgButton v-bind="trigger" size="sm" variant="text" :disabled="pending" data-testid="plan-level">
              {{ t("planCard.then", { level: t(`policyPicker.modes.${level}.label`) }) }}<BlockGlyph class="caret" name="chevron-down" />
            </PgButton>
          </template>
        </PgMenu>
        <PgButton ref="reviseButton" size="sm" :disabled="pending" data-testid="plan-revise" @click="startRevising">{{ t("planCard.revise") }}</PgButton>
        <PgButton ref="approveButton" size="sm" variant="solid" :loading="pending" data-testid="plan-approve" @click="approve">
          {{ t("planCard.approve") }}<kbd v-if="!pending" class="enter" aria-hidden="true">↵</kbd>
        </PgButton>
      </template>
    </footer>
    <p v-if="error" class="plan-error" role="alert">{{ error }}</p>
  </section>
</template>

<style scoped lang="scss">
/* Drawn like the question card it stands in for (board 16). */
.plan-card {
  flex: 0 0 auto;
  display: flex;
  flex-direction: column;
  min-height: 0;
  /* A long plan scrolls inside; the composer under the card stays on screen. */
  max-height: min(44dvh, 440px);
  padding: 16px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-bubble);
  background: var(--el-bg-color);
  box-shadow: var(--el-box-shadow-light);
  color: var(--el-text-color-primary);
}
.plan-head { flex: none; display: flex; align-items: center; gap: 8px; min-height: 24px; }
.plan-mark { flex: none; display: grid; place-items: center; width: 24px; height: 24px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color-light); color: var(--el-text-color-regular); font-size: 0.875rem; }
.plan-name { display: flex; align-items: baseline; gap: 8px; min-width: 0; margin: 0; font-size: var(--pg-font-ui); font-weight: 600; line-height: var(--pg-line-ui); }
.plan-label { flex: none; }
.plan-title { min-width: 0; overflow: hidden; color: var(--el-text-color-regular); font-weight: 500; text-overflow: ellipsis; white-space: nowrap; }
.plan-body {
  flex: 1 1 auto;
  min-height: 72px;
  margin-top: 12px;
  padding: 12px 14px;
  overflow-y: auto;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  background: var(--el-fill-color-extra-light);
  font-size: var(--pg-font-ui);
}
.plan-body:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
/* The link to a heading belongs to a page that scrolls to it; a card has none
   — nor a Tab stop after each of its headings (recheck N9). */
.plan-body :deep(.heading-anchor) { display: none; }
.plan-hint { flex: none; margin: 10px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.plan-revise {
  flex: none;
  box-sizing: border-box;
  width: 100%;
  margin-top: 8px;
  padding: 8px 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  resize: vertical;
}
/* A field in focus, as every other: its border a step darker and the ring (board 27). */
.plan-revise:focus { outline: none; border-color: var(--el-border-color-hover); box-shadow: var(--pg-ring); }
/* The plan as text to change, where the plan was: the same room, the Markdown as written. */
.plan-edit {
  flex: 1 1 auto;
  box-sizing: border-box;
  width: 100%;
  min-height: 160px;
  margin-top: 12px;
  padding: 12px 14px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: var(--pg-font-aux) / var(--pg-line-aux) var(--pg-mono);
  resize: vertical;
}
.plan-edit:focus { outline: none; border-color: var(--el-border-color-hover); box-shadow: var(--pg-ring); }
.plan-head .spacer { flex: 1 1 auto; }
.plan-edited { display: flex; flex-wrap: wrap; align-items: baseline; gap: 4px 12px; }
.plan-edited .link { height: auto; font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.plan-foot { flex: none; display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-top: 12px; }
.spacer { flex: 1 1 auto; }
/* In a narrow card the footer takes two rows; the two answers keep to the right of theirs. */
@media (max-width: 600px) { .plan-foot { justify-content: flex-end; } }
.link {
  height: 28px;
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--el-text-color-secondary);
  font: inherit;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  text-decoration: underline;
  text-underline-offset: 3px;
  cursor: pointer;

  &:hover { color: var(--el-text-color-primary); }
  &:disabled { cursor: default; color: var(--el-text-color-placeholder); }
}
.caret { margin-left: 4px; font-size: 0.875rem; }
.enter { margin-left: 6px; padding: 0 4px; border-radius: 4px; background: color-mix(in srgb, var(--pg-on-solid) 18%, transparent); font-family: inherit; font-size: var(--pg-font-note); line-height: 1.125rem; }
.plan-error { flex: none; margin: 8px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
</style>
