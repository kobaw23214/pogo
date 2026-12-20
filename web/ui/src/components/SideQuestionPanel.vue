<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref } from "vue";
import { useI18n } from "vue-i18n";
import MarkdownView from "@/components/MarkdownView.vue";
import { PgIconButton } from "@/components/base";
import { ChatQuestion, Close, Send, Stop } from "@/components/icons/lineIcons";
import { announce } from "@/agent/announcer";
import { SIDE_QUESTION_MAX, SideQuestionError, askSideQuestion, earlierExchanges, knownSideError, type SideTurn } from "@/agent/sideQuestion";

// A question about the conversation, answered beside it (parity 4; the
// server's half is docs/side-question.md). The thread lives here and nowhere
// else: the transcript does not hold it and the Agent never sees it, a run in
// flight goes on, and closing the panel drops it. Each question brings the
// thread's earlier answers along, since the server keeps none.
const open = defineModel<boolean>({ required: true });
const props = defineProps<{ sessionId: string }>();
const { t } = useI18n();

const turns = ref<SideTurn[]>([]);
const draft = ref("");
const answering = computed(() => turns.value.some((turn) => turn.state === "answering"));
const field = ref<HTMLTextAreaElement | null>(null);
const thread = ref<HTMLElement | null>(null);
let controller: AbortController | null = null;

function focus() {
  field.value?.focus();
}

/** Leaves words in the field to be asked, after any already there. */
function fill(text: string) {
  const words = text.trim();
  if (!words) return;
  draft.value = draft.value.trim() ? `${draft.value.trimEnd()}\n${words}` : words;
  fitField();
}

/**
 * Asks one question. One at a time, as the server takes them: a question
 * that comes while an answer is being written (from the message box) waits in
 * the field instead.
 */
async function ask(text: string) {
  const question = text.trim();
  if (!question) return;
  if (answering.value) {
    if (question !== draft.value.trim()) fill(question);
    return;
  }
  const earlier = earlierExchanges(turns.value);
  turns.value.push({ question, answer: "", state: "answering" });
  const turn = turns.value[turns.value.length - 1]!;
  draft.value = "";
  fitField();
  const mine = (controller = new AbortController());
  void followEnd(true);
  try {
    const res = await askSideQuestion(props.sessionId, question, earlier, {
      signal: mine.signal,
      onText: (piece) => {
        turn.answer += piece;
        void followEnd();
      },
    });
    // The whole answer is the server's word on it; the pieces were a preview.
    if (res.answer?.trim()) turn.answer = res.answer;
    turn.running = !!res.running;
    turn.state = "done";
    announce(t("sideQuestion.answered"));
  } catch (err) {
    if (mine.signal.aborted) {
      turn.state = "stopped";
    } else {
      turn.state = "failed";
      turn.code = err instanceof SideQuestionError ? err.code : "";
      turn.message = err instanceof Error ? err.message : String(err);
    }
  } finally {
    if (controller === mine) controller = null;
    void followEnd();
  }
}

function stop() {
  controller?.abort();
}

function close() {
  open.value = false;
}

function errorText(turn: SideTurn): string {
  const code = knownSideError(turn.code);
  return code ? t(`sideQuestion.errors.${code}`) : t("sideQuestion.errors.other", { message: turn.message || "" });
}

// The thread follows an answer as it is written, unless the reader has
// scrolled up to read something earlier.
async function followEnd(always = false) {
  const el = thread.value;
  const near = always || !el || el.scrollHeight - el.scrollTop - el.clientHeight < 48;
  await nextTick();
  if (near && thread.value) thread.value.scrollTop = thread.value.scrollHeight;
}

// The field grows with what is typed, up to a few lines.
function fitField() {
  void nextTick(() => {
    const el = field.value;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${Math.min(el.scrollHeight, 120)}px`;
  });
}

function onFieldKeydown(e: KeyboardEvent) {
  if (e.isComposing || e.keyCode === 229) return;
  // Enter asks, and so does the page's own key for a side question
  // (⌘⇧Enter), which would otherwise take the message box's text instead.
  // Shift+Enter is a new line.
  if (e.key === "Enter" && !e.altKey && (!e.shiftKey || e.metaKey || e.ctrlKey)) {
    e.preventDefault();
    e.stopPropagation();
    void ask(draft.value);
    return;
  }
  // Esc closes this, and stops nothing else: not the run, not a panel.
  if (e.key === "Escape") {
    e.preventDefault();
    e.stopPropagation();
    close();
  }
}

onBeforeUnmount(() => controller?.abort());

defineExpose({ ask, fill, focus });
</script>

<template>
  <section class="side-q" role="region" :aria-label="t('sideQuestion.title')" data-testid="side-question" @keydown.esc.stop.prevent="close">
    <header class="side-q-head">
      <el-icon class="side-q-icon" aria-hidden="true"><ChatQuestion /></el-icon>
      <span class="side-q-title">{{ t("sideQuestion.title") }}</span>
      <span class="side-q-note">{{ t("sideQuestion.note") }}</span>
      <PgIconButton class="side-q-close" :label="t('sideQuestion.close')" :size="28" shortcut="Esc" data-testid="side-question-close" @click="close"><Close /></PgIconButton>
    </header>
    <div ref="thread" class="side-q-thread">
      <div v-if="!turns.length" class="side-q-empty">
        <p>{{ t("sideQuestion.empty") }}</p>
        <button type="button" class="side-q-quick" data-testid="side-question-quick" @click="ask(t('sideQuestion.quick'))">{{ t("sideQuestion.quick") }}</button>
      </div>
      <article
        v-for="(turn, i) in turns"
        :key="i"
        class="side-q-turn"
        :aria-busy="turn.state === 'answering'"
        data-testid="side-question-turn"
        :data-state="turn.state"
      >
        <p class="side-q-question"><span class="sr-only">{{ t("sideQuestion.you") }}</span>{{ turn.question }}</p>
        <div class="side-q-answer" data-testid="side-question-answer">
          <span class="sr-only">{{ t("sideQuestion.answer") }}</span>
          <MarkdownView v-if="turn.answer" :source="turn.answer" :streaming="turn.state === 'answering'" passive :heading-base="4" />
          <p v-else-if="turn.state === 'answering'" class="side-q-wait">{{ t("sideQuestion.answering") }}</p>
          <p v-if="turn.state === 'failed'" class="side-q-error" role="alert" data-testid="side-question-error">{{ errorText(turn) }}</p>
          <p v-else-if="turn.state === 'stopped'" class="side-q-meta">{{ t("sideQuestion.stopped") }}</p>
          <p v-else-if="turn.state === 'done' && turn.running" class="side-q-meta">{{ t("sideQuestion.running") }}</p>
        </div>
      </article>
    </div>
    <form class="side-q-form" @submit.prevent="ask(draft)">
      <textarea
        ref="field"
        v-model="draft"
        class="side-q-field"
        rows="1"
        :maxlength="SIDE_QUESTION_MAX"
        :placeholder="t('sideQuestion.placeholder')"
        :aria-label="t('sideQuestion.placeholder')"
        data-testid="side-question-input"
        @input="fitField"
        @keydown="onFieldKeydown"
      />
      <PgIconButton v-if="answering" :label="t('sideQuestion.stop')" data-testid="side-question-stop" @click="stop"><Stop /></PgIconButton>
      <PgIconButton v-else :label="t('sideQuestion.ask')" :disabled="!draft.trim()" shortcut="Enter" data-testid="side-question-ask" @click="ask(draft)"><Send /></PgIconButton>
    </form>
  </section>
</template>

<style scoped lang="scss">
/* Beside the conversation, above the message box: a card of its own, so it
   is not read as part of the conversation. */
.side-q {
  display: flex;
  flex-direction: column;
  margin: 0 0 8px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
  box-shadow: 0 2px 8px rgb(0 0 0 / 5%);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  color: var(--el-text-color-primary);
}

.side-q-head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  padding: 6px 6px 6px 14px;
  border-bottom: 1px solid var(--el-border-color-lighter);
}
.side-q-icon {
  flex: none;
  font-size: 1rem;
  color: var(--pg-accent-text);
}
.side-q-title {
  flex: none;
  font-weight: 500;
}
/* What it is not: one line, cut at the end when the column is narrow. */
.side-q-note {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--el-text-color-secondary);
}
.side-q-close {
  flex: none;
  margin-left: auto;
}

.side-q-thread {
  display: flex;
  flex-direction: column;
  gap: 12px;
  max-height: 38vh;
  max-height: 38dvh;
  overflow-y: auto;
  padding: 12px 14px;
  overscroll-behavior: contain;
}

.side-q-empty {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 8px;
  color: var(--el-text-color-secondary);

  p { margin: 0; }
}
/* The one-click question: a chip, as the follow-up suggestions are. */
.side-q-quick {
  padding: 4px 12px;
  border: 1px solid var(--pg-accent-line);
  border-radius: var(--pg-radius-tag);
  background: var(--el-color-primary-light-9);
  color: var(--pg-accent-text);
  font: inherit;
  cursor: pointer;

  &:hover { background: var(--el-color-primary-light-8); }
  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: 2px;
  }
}

.side-q-turn {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
}
/* The question on the right, as the person's own words are in the conversation. */
.side-q-question {
  align-self: flex-end;
  max-width: 85%;
  margin: 0;
  padding: 4px 10px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color);
  overflow-wrap: anywhere;
  white-space: pre-wrap;
}
.side-q-answer {
  min-width: 0;
  overflow-wrap: anywhere;

  :deep(p) { margin: 0 0 6px; }
  :deep(p:last-child) { margin-bottom: 0; }
}
.side-q-wait,
.side-q-meta {
  margin: 0;
  color: var(--el-text-color-secondary);
}
.side-q-meta { margin-top: 4px; font-size: 0.75rem; }
.side-q-error {
  margin: 0;
  color: var(--pg-danger-text);
}

.side-q-form {
  display: flex;
  align-items: flex-end;
  gap: 6px;
  padding: 6px 6px 6px 14px;
  border-top: 1px solid var(--el-border-color-lighter);
}
.side-q-field {
  flex: 1 1 auto;
  min-width: 0;
  min-height: 28px;
  max-height: 120px;
  padding: 4px 0;
  border: 0;
  outline: none;
  resize: none;
  background: transparent;
  color: inherit;
  font: inherit;
  line-height: 1.25rem;

  &::placeholder { color: var(--el-text-color-placeholder); }
}
.side-q-form:focus-within {
  box-shadow: inset 0 0 0 1px var(--el-color-primary-light-5);
  border-bottom-left-radius: var(--pg-radius-card);
  border-bottom-right-radius: var(--pg-radius-card);
}

.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip: rect(0, 0, 0, 0);
  white-space: nowrap;
  border: 0;
}
</style>
