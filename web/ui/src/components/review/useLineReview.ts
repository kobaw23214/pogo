import { computed, inject, nextTick, ref, type Ref } from "vue";
import { useI18n } from "vue-i18n";
import {
  COMMENTS_MAX, addReviewComment, anchorKey, removeReviewComment, reviewActionsKey, reviewComments, updateReviewComment,
  type ReviewAnchor, type ReviewComment,
} from "@/agent/reviewComments";
import { toast } from "@/components/base";

/** Whose comments a difference takes: the conversation, and the file as the conversation names it. */
export interface ReviewTarget {
  sessionId: string;
  path: string;
  turnId?: string;
}

/** A line a comment can be written on: its place in this view, and which line of the file it is. */
export interface ReviewSlot {
  key: string;
  side: ReviewAnchor["side"];
  line: number;
  text: string;
}

/**
 * Comments on the lines of one difference (parity list #5): which lines carry
 * which comments, the one box that can be open, and the keyboard's way along
 * the lines. A difference with no target (or on a page that cannot send, such
 * as a room or a shared page) offers none.
 *
 * Keyboard: one line's "+" is in the tab order; ↑ ↓ Home End move between the
 * lines' buttons, Enter or Space opens the box, Esc in the box returns to the
 * line, and so do adding, saving and removing.
 */
export function useLineReview(
  root: Ref<HTMLElement | null>,
  target: () => ReviewTarget | null | undefined,
  slots: () => readonly ReviewSlot[],
) {
  const { t } = useI18n();
  const actions = inject(reviewActionsKey, null);
  const reviewOn = computed(() => !!target() && !!actions?.canComment.value);

  const byAnchor = computed(() => {
    const map = new Map<string, ReviewComment[]>();
    const tg = target();
    if (!tg) return map;
    for (const c of reviewComments(tg.sessionId)) {
      if (c.path !== tg.path.replace(/^\.\//, "")) continue;
      const k = anchorKey(c);
      map.set(k, [...(map.get(k) ?? []), c]);
    }
    return map;
  });
  const anchorOf = (slot: ReviewSlot): ReviewAnchor => ({ turnId: target()?.turnId, path: target()?.path ?? "", side: slot.side, line: slot.line, text: slot.text });
  const commentsAt = (slot: ReviewSlot) => byAnchor.value.get(anchorKey(anchorOf(slot))) ?? [];

  const order = computed(() => slots().map((s) => s.key));
  /** The line whose button is in the tab order: the last one moved to, else the first. */
  const rover = ref<string | null>(null);
  const tabStop = computed(() => (rover.value && order.value.includes(rover.value) ? rover.value : order.value[0] ?? null));
  /** The line last pointed at, tapped or moved to: its button shows even without the pointer over it. */
  const picked = ref<string | null>(null);
  /** The box: on which line, for a new comment (id null) or rewriting one. */
  const editor = ref<{ slot: string; id: string | null } | null>(null);

  function focusSlot(key: string) {
    void nextTick(() => root.value?.querySelector<HTMLElement>(`[data-review-slot="${key}"]`)?.focus());
  }
  function pick(key: string) {
    rover.value = key;
    picked.value = key;
  }
  function move(event: KeyboardEvent, key: string) {
    const list = order.value;
    const at = list.indexOf(key);
    if (at < 0) return;
    const next = event.key === "ArrowDown" ? Math.min(list.length - 1, at + 1)
      : event.key === "ArrowUp" ? Math.max(0, at - 1)
      : event.key === "Home" ? 0
      : event.key === "End" ? list.length - 1
      : -1;
    if (next < 0) return;
    event.preventDefault();
    pick(list[next]);
    focusSlot(list[next]);
  }
  function open(key: string) {
    pick(key);
    editor.value = { slot: key, id: null };
  }
  function edit(key: string, id: string) {
    pick(key);
    editor.value = { slot: key, id };
  }
  function close() {
    const key = editor.value?.slot;
    editor.value = null;
    if (key) focusSlot(key);
  }
  function save(slot: ReviewSlot, body: string) {
    const tg = target();
    const box = editor.value;
    if (!tg || !box) return;
    if (box.id) updateReviewComment(tg.sessionId, box.id, body);
    else if (!addReviewComment(tg.sessionId, anchorOf(slot), body)) {
      toast(t("review.tooMany", { n: COMMENTS_MAX }), { tone: "error" });
      return;
    }
    close();
  }
  function remove(key: string, id: string) {
    const tg = target();
    if (!tg) return;
    removeReviewComment(tg.sessionId, id);
    if (editor.value?.id === id) editor.value = null;
    focusSlot(key);
  }
  /** Whether a line has a thread under it: comments, or the box. */
  const threadShown = (slot: ReviewSlot) => reviewOn.value && (editor.value?.slot === slot.key || commentsAt(slot).length > 0);
  const editorAt = (slot: ReviewSlot) => (editor.value?.slot === slot.key ? { id: editor.value.id } : null);

  return { reviewOn, commentsAt, tabStop, picked, pick, move, open, edit, close, save, remove, threadShown, editorAt };
}
