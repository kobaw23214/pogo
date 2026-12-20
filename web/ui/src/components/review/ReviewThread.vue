<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton, PgIconButton } from "@/components/base";
import { Delete, Edit } from "@/components/icons/lineIcons";
import type { ReviewComment } from "@/agent/reviewComments";

/**
 * The comments written on one line of a difference, under that line, and the
 * box to write one (parity list #5). They wait on the page until the panel's
 * "提交 N 条评论" sends them all as one message. The thread stays in view
 * when the lines scroll sideways: it is the width of the frame, not of the
 * longest line.
 */
const props = defineProps<{
  comments: readonly ReviewComment[];
  /** The box, when open: for a new comment (id null) or in place of the one being rewritten. */
  editor: { id: string | null } | null;
  /** Where the line is ("第 12 行"), for the box's name. */
  where: string;
}>();
const emit = defineEmits<{ save: [string]; cancel: []; edit: [string]; remove: [string] }>();
const { t } = useI18n();

/** The comments in order, with the box where it is open: in place of the one being rewritten, or after them all. */
const entries = computed(() => [
  ...props.comments.map((c) => ({ key: c.id, comment: c as ReviewComment | null })),
  ...(props.editor && props.editor.id === null ? [{ key: "new", comment: null }] : []),
]);
const boxed = (comment: ReviewComment | null) => (comment ? props.editor?.id === comment.id : true);

const draft = ref("");
const box = ref<HTMLTextAreaElement | null>(null);

function openBox() {
  const id = props.editor?.id;
  draft.value = id ? props.comments.find((c) => c.id === id)?.body ?? "" : "";
  void nextTick(() => box.value?.focus());
}
onMounted(() => { if (props.editor) openBox(); });
watch(() => props.editor && `${props.editor.id}`, (now) => { if (now) openBox(); });

function save() {
  if (!draft.value.trim()) return;
  emit("save", draft.value);
}
function onKey(event: KeyboardEvent) {
  // ⌘/Ctrl+Enter keeps it; Enter alone is a new line of the comment's own.
  if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) {
    event.preventDefault();
    save();
  }
}
</script>

<template>
  <div class="review-thread" data-testid="review-thread">
    <template v-for="entry in entries" :key="entry.key">
      <div v-if="!boxed(entry.comment)" class="review-comment" data-testid="review-comment">
        <p class="review-body">{{ entry.comment!.body }}</p>
        <span class="review-tools">
          <PgIconButton :size="28" :icon-size="14" :label="t('review.edit')" @click="emit('edit', entry.comment!.id)"><Edit /></PgIconButton>
          <PgIconButton :size="28" :icon-size="14" :label="t('review.remove')" @click="emit('remove', entry.comment!.id)"><Delete /></PgIconButton>
        </span>
      </div>
      <form v-else class="review-editor" data-testid="review-editor" @submit.prevent="save" @keydown.esc.stop.prevent="emit('cancel')">
        <textarea
          :ref="(el) => { box = el as HTMLTextAreaElement | null; }"
          v-model="draft"
          class="review-box"
          rows="3"
          :aria-label="t('review.boxLabel', { where })"
          :placeholder="t('review.placeholder')"
          @keydown="onKey"
        />
        <span class="review-editor-actions">
          <PgButton size="sm" variant="text" @click="emit('cancel')">{{ t("common.cancel") }}</PgButton>
          <PgButton size="sm" type="submit" :disabled="!draft.trim()" data-testid="review-save">{{ entry.comment ? t("review.saveEdit") : t("review.add") }}</PgButton>
        </span>
      </form>
    </template>
  </div>
</template>

<style scoped>
/* Under the line, as wide as the frame: it does not scroll away with long lines.
   Its words start where the line's own text does (the number and the sign before it). */
.review-thread {
  position: sticky;
  left: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
  box-sizing: border-box;
  padding: 8px 12px 8px var(--review-thread-indent, 56px);
  border-top: 1px solid var(--el-border-color-extra-light);
  border-bottom: 1px solid var(--el-border-color-extra-light);
  background: var(--el-fill-color-extra-light);
  color: var(--el-text-color-primary);
  font-family: var(--el-font-family);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  white-space: normal;
}
.review-comment {
  display: flex;
  align-items: flex-start;
  gap: 4px;
  padding: 4px 4px 4px 12px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
}
.review-body {
  flex: 1 1 auto;
  min-width: 0;
  margin: 4px 0;
  overflow-wrap: anywhere;
  white-space: pre-wrap;
}
.review-tools {
  display: inline-flex;
  flex: none;
}
.review-editor {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.review-box {
  box-sizing: border-box;
  width: 100%;
  min-height: 64px;
  padding: 8px 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
  resize: vertical;
}
.review-box::placeholder { color: var(--el-text-color-placeholder); }
.review-box:focus-visible {
  border-color: var(--el-color-primary);
  outline: 2px solid var(--el-color-primary);
  outline-offset: -1px;
}
.review-editor-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
@media (max-width: 480px) {
  .review-thread { padding-left: 12px; }
}
</style>
