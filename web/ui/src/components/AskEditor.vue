<script setup lang="ts">
import { nextTick, onMounted, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import PgButton from "./base/PgButton.vue";

/**
 * A sent message, edited where it stands (board 20): the bubble becomes a box
 * with the text in it, a line saying what sending will replace, and Cancel
 * and Send. Enter sends, Shift+Enter starts a new line, Esc puts the bubble
 * back as it was.
 *
 *   ┌───────────────────────────────────────────────┐
 *   │ 帮我评估一下这个工作区，只看测试|              │
 *   │ 发送后，这条之后的 2 轮对话会被替换  [取消] [发送 ↵] │
 *   └───────────────────────────────────────────────┘
 */
const props = defineProps<{
  text: string;
  /** Turns that sending replaces: this one and every one after it. */
  turns: number;
  sending?: boolean;
}>();
const emit = defineEmits<{ cancel: []; send: [text: string] }>();
const { t } = useI18n();
const hintId = `ask-editor-${useId()}`;
const draft = ref(props.text);
const box = ref<HTMLTextAreaElement | null>(null);

function grow() {
  const el = box.value;
  if (!el) return;
  el.style.height = "auto";
  el.style.height = `${Math.min(el.scrollHeight, 320)}px`;
}
onMounted(async () => {
  await nextTick();
  grow();
  const el = box.value;
  if (!el) return;
  el.focus({ preventScroll: true });
  el.setSelectionRange(el.value.length, el.value.length);
});

function send() {
  const text = draft.value.trim();
  if (!text || props.sending) return;
  emit("send", text);
}
function onKeydown(event: KeyboardEvent) {
  if (event.key === "Escape") {
    event.preventDefault();
    emit("cancel");
    return;
  }
  // An input method's Enter picks a candidate; it is not a send.
  if (event.key === "Enter" && !event.shiftKey && !event.isComposing && event.keyCode !== 229) {
    event.preventDefault();
    send();
  }
}
</script>

<template>
  <form class="ask-editor" data-testid="ask-editor" @submit.prevent="send">
    <textarea
      ref="box"
      v-model="draft"
      class="ask-editor-box"
      rows="1"
      :aria-label="t('askActions.editLabel')"
      :aria-describedby="hintId"
      :disabled="sending"
      @input="grow"
      @keydown="onKeydown"
    />
    <div class="ask-editor-foot">
      <span :id="hintId" class="ask-editor-hint">{{ t("askActions.editHint", { n: turns }, turns) }}</span>
      <PgButton size="sm" :disabled="sending" @click="emit('cancel')">{{ t("askActions.cancel") }}</PgButton>
      <PgButton size="sm" variant="solid" type="submit" :loading="sending" :disabled="!draft.trim()" data-testid="ask-editor-send">
        {{ t("askActions.send") }}<kbd class="enter" aria-hidden="true">↵</kbd>
      </PgButton>
    </div>
  </form>
</template>

<style scoped>
.ask-editor {
  width: min(100%, 560px);
  margin-left: auto;
  /* The bubble's own box, as a field in focus (board 20): a field's border and the ring. */
  padding: 10px 12px 10px 16px;
  border: 1px solid var(--el-border-color-hover);
  border-radius: var(--pg-radius-bubble);
  background: var(--el-bg-color);
  box-shadow: var(--pg-ring);
}
.ask-editor-box {
  display: block;
  width: 100%;
  min-height: 26px;
  padding: 0;
  border: 0;
  outline: none;
  resize: none;
  background: transparent;
  color: var(--el-text-color-primary);
  font: inherit;
  /* The bubble's 16/26, so the words do not move when it turns into this. */
  font-size: 1rem;
  line-height: 1.625rem;
}
.ask-editor-foot {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 10px;
}
.ask-editor-hint {
  flex: 1 1 auto;
  min-width: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
.enter {
  padding: 0 5px;
  border-radius: 4px;
  background: color-mix(in srgb, var(--pg-on-solid) 16%, transparent);
  font-family: inherit;
  font-size: var(--pg-font-note);
  line-height: 1.125rem;
}
</style>
