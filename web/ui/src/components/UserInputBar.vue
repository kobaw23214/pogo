<script setup lang="ts">
import { computed, nextTick, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import type { PendingUserInput, UserInputQuestion } from "@/api/types";
import { collectUserInputAnswers, emptyUserInputDraft, hasUserInputAnswer, type UserInputDraft } from "@/agent/userInputDraft";
import { announce } from "@/a11y/announce";
import PgButton from "./base/PgButton.vue";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import PlanCard from "./PlanCard.vue";
import ElicitationCard from "./ElicitationCard.vue";
import { isPlanRequest } from "@/agent/planDecision";
import { isElicitRequest } from "@/agent/elicitForm";

// Where the Agent's question is answered: one card above the composer.
//
// Focus (board 45), the same rule as the confirmation card: the card does not
// take focus when it comes up — whoever is typing keeps typing — and it is one
// key away, Shift+Tab from the composer (AgentView calls focus()). The
// question is said once to a screen reader instead. Stepping from one
// question to the next keeps focus in the card, on the new question, because
// by then the reader is already inside it.
//
// The card itself (board 16): as wide as the confirmation card and rounded the
// same; rows of 40, the option's name and then its description on one line,
// its number key at the right end; a box for a question with several answers,
// a circle for one with a single answer; "Other" turns into a text box where
// it stands. Inside the card a number key picks, Enter goes on and Escape
// leaves the question unanswered.

const props = defineProps<{
  requests: PendingUserInput[];
  pending: Record<string, boolean>;
  errors: Record<string, string>;
  /**
   * What is said when a question comes up, if the host says it differently.
   * Above the composer the line names the keys that reach the card from the
   * box; a card that sits elsewhere (another member's Agent in a group chat)
   * says who asks and leaves the keys out, since they would not lead there.
   */
  voice?: (question: string) => string;
}>();
const emit = defineEmits<{
  answer: [{ requestId: string; revision: number; answers: Record<string, string[]> }];
  /** Put aside; decline is an MCP server's request refused (ElicitationCard). */
  skip: [{ requestId: string; revision: number; decline?: boolean }];
}>();

const { t } = useI18n();
const uid = useId();
const active = ref(0);
const selectedRequestId = ref("");
const draft = ref<Record<string, UserInputDraft>>({});
const validationError = ref("");
const root = ref<HTMLElement | null>(null);
const heading = ref<HTMLElement | null>(null);
const customInput = ref<HTMLTextAreaElement | null>(null);
const request = computed(() => props.requests.find(item => item.request_id === selectedRequestId.value));
const question = computed(() => request.value?.questions[active.value]);
const submitting = computed(() => !!request.value && props.pending[request.value.request_id]);
const requestError = computed(() => request.value ? props.errors[request.value.request_id] : undefined);

watch(() => {
  const blocking = props.requests.filter(item => !item.async);
  return (blocking.length ? blocking : props.requests).map(item => item.request_id);
}, ids => {
  if (!ids.includes(selectedRequestId.value)) selectedRequestId.value = ids[0] ?? "";
}, { immediate: true });
watch([() => request.value?.request_id, () => request.value?.revision], () => {
  active.value = 0;
  validationError.value = "";
  draft.value = isElicitRequest(request.value) ? {} : Object.fromEntries(request.value?.questions.map(q => [q.id, emptyUserInputDraft()]) ?? []);
  followInside();
  // A server's form or link says itself when it comes up (ElicitationCard).
  if (isElicitRequest(request.value)) return;
  // A plan waiting for a decision is its own card, said in its own words; the
  // host's question under it is the plan squeezed into a sentence.
  if (isPlanRequest(request.value)) {
    announce(t("planCard.announce", { title: request.value.plan.title || t("planCard.untitled") }), { now: true });
    return;
  }
  const asked = request.value?.questions[0];
  if (asked?.question && props.voice) { announce(props.voice(asked.question), { now: true }); return; }
  // Waiting for an answer is said at once, with how many choices and the keys
  // that reach them (ui-details 46).
  const choices = asked?.options.length ?? 0;
  if (asked?.question) announce(choices
    ? t("a11y.voiceQuestionChoices", { question: asked.question, n: choices }, choices)
    : t("a11y.voiceQuestion", { question: asked.question }), { now: true });
}, { immediate: true });
watch(active, () => { validationError.value = ""; followInside(); });

function focusHeading() {
  nextTick(() => heading.value?.focus({ preventScroll: true }));
}
// The question changed under a reader who is already in the card: focus goes
// to the new one. Anyone who is somewhere else is left where they are.
function followInside() {
  if (typeof document !== "undefined" && root.value?.contains(document.activeElement)) focusHeading();
}
const planCard = ref<{ focus(): boolean } | null>(null);
const elicitCard = ref<{ focus(): boolean } | null>(null);
function decidePlan(answers: Record<string, string[]>) {
  if (request.value && !submitting.value) emit("answer", { requestId: request.value.request_id, revision: request.value.revision, answers });
}
function declineRequest() {
  if (request.value && !submitting.value) emit("skip", { requestId: request.value.request_id, revision: request.value.revision, decline: true });
}
/** Put focus on the question; false when there is none to go to. */
function focus(): boolean {
  if (isPlanRequest(request.value)) return planCard.value?.focus() ?? false;
  if (isElicitRequest(request.value)) return elicitCard.value?.focus() ?? false;
  if (!request.value || !question.value) return false;
  focusHeading();
  return true;
}
defineExpose({ focus });
function currentDraft(q: UserInputQuestion): UserInputDraft {
  return draft.value[q.id] ??= emptyUserInputDraft();
}
function isSelected(q: UserInputQuestion, label: string): boolean {
  return currentDraft(q).selected.includes(label);
}
function choose(q: UserInputQuestion, label: string) {
  const current = currentDraft(q);
  if (q.multi_select) {
    current.selected = current.selected.includes(label) ? current.selected.filter(value => value !== label) : [...current.selected, label];
  } else {
    current.selected = [label];
    current.other = false;
  }
  validationError.value = "";
}
function chooseOther(q: UserInputQuestion) {
  const current = currentDraft(q);
  current.other = q.multi_select ? !current.other : true;
  if (!q.multi_select) current.selected = [];
  validationError.value = "";
  if (current.other) nextTick(() => customInput.value?.focus({ preventScroll: true }));
}
function skip() {
  if (request.value && !submitting.value) emit("skip", { requestId: request.value.request_id, revision: request.value.revision });
}
/** The number keys pick a row (the last one is "Other"), Enter goes on, Escape skips. */
function onKeydown(event: KeyboardEvent) {
  if (event.defaultPrevented || event.isComposing || event.ctrlKey || event.metaKey || event.altKey || !question.value) return;
  const target = event.target as HTMLElement | null;
  const typing = target?.tagName === "TEXTAREA" || target?.tagName === "INPUT" && (target as HTMLInputElement).type === "text";
  if (event.key === "Escape") {
    event.preventDefault();
    skip();
    return;
  }
  if (event.key === "Enter" && !event.shiftKey) {
    // A button answers Enter with its own click.
    if (target?.tagName === "BUTTON") return;
    event.preventDefault();
    continueOrSubmit();
    return;
  }
  if (typing || !/^[1-9]$/.test(event.key)) return;
  const index = Number(event.key) - 1;
  const options = question.value.options;
  if (index < options.length) choose(question.value, options[index]!.label);
  else if (index === options.length) chooseOther(question.value);
  else return;
  event.preventDefault();
}
function continueOrSubmit() {
  if (!request.value || !question.value || submitting.value) return;
  if (!hasUserInputAnswer(currentDraft(question.value))) {
    validationError.value = t("userInput.answerRequired");
    return;
  }
  if (active.value < request.value.questions.length - 1) {
    active.value++;
    return;
  }
  const collected = collectUserInputAnswers(request.value.questions, draft.value);
  if (collected.missing >= 0) {
    active.value = collected.missing;
    validationError.value = t("userInput.answerRequired");
    return;
  }
  emit("answer", { requestId: request.value.request_id, revision: request.value.revision, answers: collected.answers });
}
</script>

<template>
  <!-- A plan the Agent submitted is decided on a card of its own. -->
  <PlanCard v-if="isPlanRequest(request)" ref="planCard" :key="`${request.request_id}:${request.revision}`" :request="request" :pending="submitting" :error="requestError" @decide="decidePlan" @skip="skip" />
  <!-- Keep host confirmations separate from ordinary question drafts. -->
  <ElicitationCard v-else-if="isElicitRequest(request)" ref="elicitCard" :key="`${request.source.kind}:${request.request_id}:${request.revision}`" :request="request" :pending="submitting" :error="requestError" :voice="voice"
    @answer="decidePlan" @decline="declineRequest" @skip="skip" />
  <section v-else-if="request && question" ref="root" class="user-input-bar" :class="{ asynchronous: request.async }" role="region"
    :aria-label="request.async ? t('userInput.asyncTitle') : t('userInput.title')"
    :aria-description="request.async ? t('userInput.asyncHint') : t('userInput.notApproval')"
    data-testid="user-input-bar" @keydown="onKeydown">
    <div class="input-heading">
      <span class="question-mark" aria-hidden="true">?</span>
      <strong class="title">{{ request.async ? t("userInput.asyncTitle") : t("userInput.title") }}</strong>
      <span v-if="request.async" class="async-mode">{{ t("userInput.asyncBadge") }}</span>
      <span v-if="request.questions.length > 1" class="step-count">
        <span>{{ active + 1 }} / {{ request.questions.length }}</span>
        <span class="step-dots" aria-hidden="true"><i v-for="(item, index) in request.questions" :key="item.id" :class="{ on: index === active }" /></span>
      </span>
    </div>
    <div class="question-scroll">
      <fieldset class="question" :disabled="submitting">
        <legend class="sr-only">{{ question.question }}</legend>
        <div class="question-copy">
          <h3 ref="heading" tabindex="-1">{{ question.question }}</h3>
          <span v-if="question.multi_select" class="multiple">{{ t("userInput.multiple") }}</span>
        </div>
        <div class="options" :class="{ multi: question.multi_select }" :role="question.multi_select ? 'group' : 'radiogroup'" :aria-label="question.question">
          <label v-for="(option, index) in question.options" :key="option.label" class="option" :class="{ selected: isSelected(question, option.label) }" :for="`${uid}-${request.request_id}-${question.id}-${index}`">
            <input
              :id="`${uid}-${request.request_id}-${question.id}-${index}`"
              :name="`${uid}-${request.request_id}-${question.id}`"
              :type="question.multi_select ? 'checkbox' : 'radio'"
              :checked="isSelected(question, option.label)"
              :disabled="submitting"
              :aria-keyshortcuts="index < 9 ? String(index + 1) : undefined"
              @change="choose(question, option.label)"
            />
            <span class="choice-indicator" aria-hidden="true"><BlockGlyph v-if="question.multi_select && isSelected(question, option.label)" name="check" /></span>
            <span class="option-copy"><strong>{{ option.label }}</strong><span v-if="option.description" class="option-desc">{{ option.description }}</span></span>
            <kbd v-if="index < 9" class="key" aria-hidden="true">{{ index + 1 }}</kbd>
          </label>
          <!-- "Other": a row like the rest, and once chosen a text box in its place. -->
          <div v-if="currentDraft(question).other" class="option custom-option selected editing">
            <label class="custom-toggle" :for="`${uid}-${request.request_id}-${question.id}-other`">
              <input
                :id="`${uid}-${request.request_id}-${question.id}-other`"
                :name="`${uid}-${request.request_id}-${question.id}`"
                :type="question.multi_select ? 'checkbox' : 'radio'"
                checked
                :disabled="submitting"
                :aria-label="t('userInput.other')"
                @change="chooseOther(question)"
              />
              <span class="choice-indicator" aria-hidden="true"><BlockGlyph v-if="question.multi_select" name="check" /></span>
            </label>
            <textarea
              ref="customInput"
              v-model="currentDraft(question).custom"
              class="custom-input"
              rows="1"
              :maxlength="2000"
              :placeholder="t('userInput.customPlaceholder')"
              :aria-label="t('userInput.customPlaceholder')"
              :disabled="submitting"
              @keydown.escape.prevent="currentDraft(question).other = false"
            />
          </div>
          <label v-else class="option custom-option" :for="`${uid}-${request.request_id}-${question.id}-other`">
            <input
              :id="`${uid}-${request.request_id}-${question.id}-other`"
              :name="`${uid}-${request.request_id}-${question.id}`"
              :type="question.multi_select ? 'checkbox' : 'radio'"
              :checked="false"
              :disabled="submitting"
              :aria-keyshortcuts="question.options.length < 9 ? String(question.options.length + 1) : undefined"
              @change="chooseOther(question)"
            />
            <span class="choice-indicator" aria-hidden="true" />
            <span class="option-copy"><strong>{{ t("userInput.other") }}</strong><span class="option-desc">{{ t("userInput.otherHint") }}</span></span>
            <kbd v-if="question.options.length < 9" class="key" aria-hidden="true">{{ question.options.length + 1 }}</kbd>
          </label>
        </div>
        <p v-if="validationError" class="validation" role="alert">{{ validationError }}</p>
      </fieldset>
    </div>
    <div class="input-footer">
      <button v-if="active > 0" type="button" class="link" :disabled="submitting" @click="active--">{{ t("userInput.back") }}</button>
      <button v-else type="button" class="link skip" :disabled="submitting" @click="skip">{{ t("userInput.skip") }}</button>
      <span class="spacer" />
      <PgButton variant="solid" :loading="submitting" aria-keyshortcuts="Enter" @click="continueOrSubmit">
        {{ submitting ? t("userInput.submitting") : active < request.questions.length - 1 ? t("userInput.next") : t("userInput.submit") }}
        <kbd v-if="!submitting" class="enter" aria-hidden="true">↵</kbd>
      </PgButton>
    </div>
    <p v-if="requestError" class="request-error" role="alert">{{ requestError }}</p>
  </section>
</template>

<style scoped lang="scss">
/* As wide as the confirmation card and drawn the same way (board 16). */
.user-input-bar {
  flex: 0 0 auto;
  display: flex;
  flex-direction: column;
  min-height: 0;
  max-height: min(64dvh, 560px);
  overflow: hidden;
  padding: 16px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-bubble);
  /* A card floating over the conversation, like the confirmation card and the
     composer: the theme's float tokens (a lighter surface and no shadow on a
     dark skin, board 12). */
  background: var(--el-bg-color-overlay);
  box-shadow: var(--pg-shadow-float);
  color: var(--el-text-color-primary);
}
.user-input-bar.asynchronous { box-shadow: var(--el-box-shadow-lighter); }

.input-heading { display: flex; align-items: center; gap: 10px; min-height: 24px; }
.question-mark { display: grid; place-items: center; flex: none; width: 24px; height: 24px; border-radius: var(--pg-radius-tag); background: var(--pg-float-fill-strong); color: var(--el-text-color-regular); font-size: var(--pg-font-ui); font-weight: 600; line-height: var(--pg-line-ui); }
.title { font-size: var(--pg-font-ui); font-weight: 600; line-height: var(--pg-line-ui); }
.async-mode { margin-left: auto; padding: 0 8px; border-radius: var(--pg-radius-full); background: var(--pg-float-fill-strong); color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); white-space: nowrap; }
.step-count { display: inline-flex; align-items: center; gap: 8px; margin-left: auto; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; }
.async-mode + .step-count { margin-left: 0; }
.step-dots { display: inline-flex; gap: 4px; }
.step-dots i { width: 6px; height: 6px; border-radius: 50%; background: var(--el-border-color); }
.step-dots i.on { background: var(--pg-solid); }

.question-scroll { min-height: 0; margin: 12px -4px 0; padding: 0 4px; overflow-x: hidden; overflow-y: auto; overscroll-behavior: contain; }
.question { min-width: 0; margin: 0; padding: 0; border: 0; }
.question-copy { display: flex; align-items: baseline; flex-wrap: wrap; gap: 4px 8px; margin-bottom: 12px; }
h3 { margin: 0; font-size: var(--pg-font-body); line-height: 1.5rem; font-weight: 600; overflow-wrap: anywhere; outline: none; }
.multiple { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }

/* Rows of 40: the mark, the name and then its description, the number key.
   A chosen row is on the lighter fill, and pointing at a row shows the same;
   a chosen row pointed at goes one step further. */
.options { display: grid; gap: 4px; }
.option { position: relative; display: flex; align-items: center; gap: 10px; min-width: 0; min-height: 40px; padding: 8px 10px; border-radius: var(--pg-radius-control); cursor: pointer; transition: background-color var(--pg-transition); }
.option:hover { background: var(--pg-float-fill); transition-duration: 0s; }
.option.selected { background: var(--pg-float-fill); }
.option.selected:hover { background: var(--pg-float-fill-strong); }
.option:focus-within { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.option.editing:focus-within { outline: none; }
.option input { position: absolute; width: 1px; height: 1px; opacity: 0; pointer-events: none; }
.option-copy { display: flex; align-items: baseline; flex-wrap: wrap; gap: 0 10px; flex: 1 1 auto; min-width: 0; }
.option-copy strong { font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 500; overflow-wrap: anywhere; }
.option-desc { color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); white-space: pre-wrap; overflow-wrap: anywhere; }

/* A circle for one answer, a box for several: what the control does, drawn. */
.choice-indicator { position: relative; display: grid; place-items: center; flex: none; width: 16px; height: 16px; border: 1.5px solid var(--pg-control-edge); border-radius: 50%; background: var(--el-bg-color); color: var(--pg-on-solid); font-size: 0.75rem; }
.multi .choice-indicator { border-radius: 4px; }
.selected .choice-indicator { border: 5px solid var(--pg-solid); }
.multi .selected .choice-indicator { border: 0; background: var(--pg-solid); }
.key { flex: none; box-sizing: border-box; min-width: 20px; height: 20px; padding: 0 5px; border: 1px solid var(--el-border-color-light); border-radius: 4px; color: var(--el-text-color-secondary); font-family: inherit; font-size: var(--pg-font-note); line-height: 1.125rem; text-align: center; font-variant-numeric: tabular-nums; }
.selected .key { background: var(--el-bg-color); }

/* "Other", chosen: the row is a text box now. */
.option.editing, .option.editing:hover { padding: 0 0 0 10px; border: 1px solid var(--el-border-color-hover); background: var(--el-bg-color); box-shadow: var(--pg-ring); cursor: text; }
.custom-toggle { display: flex; align-items: center; cursor: pointer; }
.custom-input { flex: 1 1 auto; min-width: 0; min-height: 38px; padding: 8px 10px 8px 0; resize: none; border: 0; outline: none; background: transparent; color: var(--el-text-color-primary); font: inherit; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); field-sizing: content; max-height: 140px; }

.input-footer { display: flex; align-items: center; gap: 8px; margin-top: 12px; }
.spacer { flex: 1 1 auto; }
.link { height: 32px; padding: 0 4px; border: 0; background: transparent; color: var(--el-text-color-regular); font: inherit; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); cursor: pointer; }
.link:hover:not(:disabled) { color: var(--el-text-color-primary); }
.link:disabled { opacity: .55; cursor: wait; }
.enter { margin-left: 2px; padding: 0 5px; border-radius: 4px; background: color-mix(in srgb, var(--pg-on-solid) 16%, transparent); font-family: inherit; font-size: var(--pg-font-note); line-height: 1.125rem; }
.validation, .request-error { margin: 8px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.sr-only { position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px; overflow: hidden; clip: rect(0, 0, 0, 0); white-space: nowrap; border: 0; }
@media (max-width: 560px) { .key { display: none; } .option { min-height: 44px; } }
</style>
