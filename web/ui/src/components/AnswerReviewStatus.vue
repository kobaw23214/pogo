<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import type { AnswerReview } from "@/api/types";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import { formatDuration } from "@/agent/timeText";
import PgBreathingDot from "./base/PgBreathingDot.vue";
import PgButton from "./base/PgButton.vue";

/**
 * One quiet line about an answer's citations (board 19).
 *
 * Two different things use it. A review that ran — a wrong citation sent the
 * answer back once — reports that it is running and how it ended. And a note:
 * the answer read material and cites none of it. The note is not a review and
 * nothing is running; the answer is exactly what was written, and the line
 * offers to have the citations added. The offer puts a request in the
 * composer rather than sending it — nothing here speaks for the user.
 */
const props = defineProps<{
  review: AnswerReview;
  serverOffset?: number | null;
  /** Whether "add citations" can be offered: the newest answer, with no run going. */
  actionable?: boolean;
  /** How many places the answer cites, for "已核对 4 处引用" (board 19). */
  cited?: number;
}>();
const emit = defineEmits<{ add: [] }>();
const { t } = useI18n();
const now = ref(Date.now());
let timer: ReturnType<typeof setInterval> | undefined;
let mounted = false;
const running = computed(() => props.review.state === "running");
const missing = computed(() => props.review.state === "missing");
const label = computed(() => {
  if (props.review.state === "completed" && props.review.kind !== "quote" && props.cited) return t("sourceList.checked", { n: props.cited }, props.cited);
  // A note that says where: how many places restate what was read. Notes
  // written before that was counted keep their words.
  const places = props.review.places;
  if (missing.value && places) return t("answerReview.citation.missingPlaces", { n: places }, places);
  const kind = props.review.kind === "quote" ? "quote" : "citation";
  const state = props.review.state === "fallback" && props.review.reason === "timeout" ? "timeout" : props.review.state;
  return t(`answerReview.${kind}.${state}`);
});
const elapsed = computed(() => {
  if (missing.value) return "";
  const review = props.review;
  const ms = running.value ? now.value + (props.serverOffset ?? 0) - review.started_at :
    review.duration_ms ?? ((review.finished_at ?? review.started_at) - review.started_at);
  return formatDuration(Math.max(0, ms));
});
function updateTimer() {
  if (timer !== undefined) clearInterval(timer);
  timer = undefined;
  now.value = Date.now();
  if (mounted && running.value) timer = setInterval(() => { now.value = Date.now(); }, 1000);
}
watch(() => [props.review.state, props.review.started_at], updateTimer);
onMounted(() => { mounted = true; updateTimer(); });
onBeforeUnmount(() => { mounted = false; if (timer !== undefined) clearInterval(timer); });
</script>

<template>
  <div class="answer-review" :class="review.state" :data-state="review.state" data-testid="answer-review-status">
    <PgBreathingDot v-if="running" class="review-dot" :size="8" />
    <BlockGlyph v-else class="review-icon" :name="review.state === 'completed' ? 'check' : 'warning'" />
    <span class="review-label">{{ label }}</span>
    <PgButton v-if="missing && actionable" variant="text" size="sm" data-testid="answer-review-add" @click="emit('add')">{{ t("answerReview.addCitations") }}</PgButton>
    <span v-if="elapsed" class="review-elapsed" aria-hidden="true">{{ elapsed }}</span>
  </div>
</template>

<style scoped lang="scss">
/* One line of small print after the answer (board 19): 12/18 in the quieter
   ink, a tick when the citations held, amber when something needs the
   reader — and then the words are a step heavier. */
.answer-review {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 8px;
  min-height: 32px;
  margin: 4px 0 8px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
.answer-review.running { color: var(--pg-accent-text); }
/* The note (missing) is advice about an answer that stands as written, not an
   outcome that went wrong: it keeps the quieter ink, with the warning glyph to
   say what it is. */
.answer-review.fallback,
.answer-review.cancelled { color: var(--pg-warning-text); }
.review-dot { margin: 0 3px; }
.review-icon { flex: none; font-size: 0.875rem; }
.completed .review-icon { color: var(--pg-success-text); }
.review-label { min-width: 0; }
.fallback .review-label { font-weight: 500; }
/* "补上引用": a link-like action in the body ink, not a button box. */
.answer-review .pg-btn {
  height: 28px;
  padding: 0 2px;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  text-decoration: underline;
  text-underline-offset: 3px;
}
.review-elapsed { font-variant-numeric: tabular-nums; white-space: nowrap; opacity: .8; }
</style>
