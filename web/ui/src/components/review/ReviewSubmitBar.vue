<script setup lang="ts">
import { computed, inject } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton, confirmAction, toast } from "@/components/base";
import {
  removeReviewedDrafts, reviewActionsKey, reviewComments, reviewMessage, sendingReview, type ReviewComment,
} from "@/agent/reviewComments";

/**
 * The comments written on a conversation's changes and not yet sent (parity
 * list #5): how many, sending them as one message, or dropping them. Drawn at
 * the foot of the changes tab and of a preview showing a round's change; both
 * read the same comments, wherever they were written.
 */
const props = defineProps<{ sessionId: string | null | undefined; turnId?: string }>();
const { t } = useI18n();
const actions = inject(reviewActionsKey, null);

const comments = computed(() => reviewComments(props.sessionId).filter(comment => comment.turnId === props.turnId));
const count = computed(() => comments.value.length);
const shown = computed(() => !!props.sessionId && !!actions?.canComment.value && count.value > 0);
const sending = computed(() => !!props.sessionId && sendingReview.has(props.sessionId));

/** One message: the file, the line, the line itself and the comment, for each. */
function messageOf(list: readonly ReviewComment[]): string {
  return reviewMessage(list, {
    head: (n) => t("review.messageHead", { n }, n),
    at: (c) => (c.side === "old"
      ? t("review.messageAtRemoved", { path: c.path, line: c.line })
      : t("review.messageAt", { path: c.path, line: c.line })),
    emptyLine: t("review.emptyLine"),
  });
}

async function submit() {
  const sid = props.sessionId;
  if (!sid || !actions || sending.value || !count.value) return;
  const list = [...comments.value];
  sendingReview.add(sid);
  try {
    if (!await actions.submit(sid, messageOf(list))) return;
    // Only what went: a comment written while this was sending waits for the next time.
    removeReviewedDrafts(sid, list);
    toast(t("review.sent", { n: list.length }, list.length));
  } finally {
    sendingReview.delete(sid);
  }
}

async function discard() {
  const sid = props.sessionId;
  if (!sid || !count.value) return;
  const drafts = [...comments.value];
  const n = drafts.length;
  const sure = await confirmAction({
    title: t("review.discardTitle", { n }, n),
    body: t("review.discardBody"),
    confirm: t("review.discardConfirm"),
    cancel: t("common.cancel"),
    danger: true,
  });
  if (sure) removeReviewedDrafts(sid, drafts);
}
</script>

<template>
  <div v-if="shown" class="review-bar" data-testid="review-bar">
    <span class="review-count" role="status">{{ t("review.pending", { n: count }, count) }}</span>
    <span class="review-actions">
      <PgButton size="sm" variant="text" :disabled="sending" data-testid="review-discard" @click="discard">{{ t("review.discard") }}</PgButton>
      <PgButton size="sm" :loading="sending" data-testid="review-submit" @click="submit">{{ t("review.submit") }}</PgButton>
    </span>
  </div>
</template>

<style scoped>
.review-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px 12px;
  min-height: 48px;
  box-sizing: border-box;
  padding: 7px 12px;
  border-top: 1px solid var(--el-border-color-extra-light);
  background: var(--el-bg-color);
}
.review-count {
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-note);
  font-weight: 500;
  line-height: var(--pg-line-note);
}
.review-actions {
  display: inline-flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-left: auto;
}
</style>
