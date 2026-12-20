<script setup lang="ts">
import { computed, inject, nextTick, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { vTip } from "@/components/base/tip";
import { PgButton, PgIconButton } from "@/components/base";
import PgSpinner from "@/components/base/PgSpinner.vue";
import { ChevronDown, ChevronUp, DocumentChecked } from "@/components/icons/lineIcons";
import { codeReviewKey, dismissedFindings, findingMessage, openFindings, reviewActive } from "@/agent/codeReview";
import { reviewActionsKey } from "@/agent/reviewComments";
import { formatRelativeTime } from "@/agent/timeText";
import type { CodeReviewFinding } from "@/api/types";

/**
 * "评审这次改动" in the changes panel (core-permissions, web/code_review.go):
 * the button, the review waiting or under way, and its findings — each with
 * how serious it is, where, what is wrong and what it rests on — walked
 * through one after another in the changes below ("在改动里看", the arrows),
 * sent back to the conversation as a message ("修这一条") or dismissed.
 *
 *   评审发现 2 条 · 3 分钟前评审                 ↑ 1/2 ↓  重新评审
 *   ┌ 严重  calc.py 第 3 行
 *   │ 空列表时会除以零
 *   │ 依据：average([]) 走到 total / 0
 *   └ 在改动里看   修这一条   忽略
 */
const props = defineProps<{
  /** The conversation has changed files: there is something to review. */
  hasChanges: boolean;
  /** Shows a finding in the changes below; says what became of it. */
  locate: (finding: CodeReviewFinding) => Promise<"shown" | "not-in-diff" | "not-changed">;
}>();
const emit = defineEmits<{ preview: [path: string] }>();
const { t, locale } = useI18n();
const ctx = inject(codeReviewKey, null);
const actions = inject(reviewActionsKey, null);
const uid = useId();
const root = ref<HTMLElement | null>(null);

const review = computed(() => ctx?.review.value ?? null);
const idle = computed(() => !review.value && !ctx?.refusal.value);
const active = computed(() => reviewActive(review.value));
const done = computed(() => review.value?.state === "done");
const open = computed(() => openFindings(review.value));
const dismissed = computed(() => dismissedFindings(review.value));
const canSend = computed(() => !!actions?.canComment.value && !!ctx?.sessionId.value);
const shown = computed(() => !!ctx?.available.value && (props.hasChanges || !!review.value || !!ctx?.refusal.value));

/** The finding being looked at, as an index into the open ones. */
const at = ref(-1);
const showDismissed = ref(false);
/** What became of showing a finding, by id: "" shown, else why it could not be. */
const located = ref<Record<string, "" | "not-in-diff" | "not-changed">>({});
/** What a screen reader is told, once. */
const said = ref("");
const busy = ref<Record<string, boolean>>({});

const headline = computed(() => {
  const r = review.value;
  if (!r || r.state === "cancelled") return t("codeReview.action");
  if (r.state === "done") return open.value.length || dismissed.value.length
    ? t("codeReview.found", { n: r.findings?.length ?? 0 }, r.findings?.length ?? 0)
    : t("codeReview.foundNone");
  return t("codeReview.region");
});
const when = computed(() => done.value && review.value?.finished_at ? t("codeReview.reviewedAt", { time: formatRelativeTime(review.value.finished_at, Date.now(), locale.value) }) : "");
const failure = computed(() => {
  const r = review.value;
  if (r?.state !== "failed") return "";
  const known = ["timeout", "unparsable", "model_error", "interrupted"].includes(r.code ?? "");
  return t("codeReview.failed", { reason: known ? t(`codeReview.reasons.${r.code}`) : r.error || r.code || "" });
});
const progress = computed(() => {
  const r = review.value;
  if (r?.state === "queued") return t("codeReview.queued");
  if (r?.state === "running") return t("codeReview.running", { n: r.files }, r.files);
  return "";
});

// A new review starts the walk over; one that finishes is said.
watch(() => review.value?.id, () => { at.value = -1; located.value = {}; showDismissed.value = false; });
watch(() => review.value?.state, (state, before) => {
  if (state === "done" && before && before !== "done") said.value = headline.value;
  else if (state === "queued" || state === "running") said.value = progress.value;
  else if (state === "failed") said.value = failure.value;
  else if (state === "cancelled" && before) said.value = t("codeReview.stopped");
});

const sev = (f: CodeReviewFinding) => t(`codeReview.severity.${f.severity}`);
function atOf(f: CodeReviewFinding): string {
  if (!f.line) return f.file;
  return f.end_line && f.end_line > f.line
    ? t("codeReview.atLines", { file: f.file, line: f.line, end: f.end_line })
    : t("codeReview.atLine", { file: f.file, line: f.line });
}

async function start() {
  if (!ctx) return;
  await ctx.start();
}

async function show(index: number) {
  const f = open.value[index];
  if (!f) return;
  at.value = index;
  const result = await props.locate(f);
  if (open.value[at.value]?.id !== f.id) return;
  located.value = { ...located.value, [f.id]: result === "shown" ? "" : result };
  said.value = result === "shown" ? t("codeReview.shownAt", { at: atOf(f) }) : notFound(f, result);
}
function step(by: number) {
  const n = open.value.length;
  if (!n) return;
  void show(at.value < 0 ? (by > 0 ? 0 : n - 1) : (at.value + by + n) % n);
}
function notFound(f: CodeReviewFinding, why: "not-in-diff" | "not-changed"): string {
  return why === "not-changed" ? t("codeReview.notChanged", { file: f.file }) : t("codeReview.notInDiff", { at: atOf(f) });
}

/** Focus after a finding leaves the list: the one now in its place, else the one before, else the heading. */
function refocus(index: number) {
  void nextTick(() => {
    const items = root.value?.querySelectorAll<HTMLElement>("[data-testid='code-review-finding'] [data-finding-show]");
    const target = items?.length ? items[Math.min(index, items.length - 1)] : root.value?.querySelector<HTMLElement>(".cr-title");
    target?.focus();
  });
}

// Each action names the conversation of its click (sid): "修这一条" marks its
// finding only once the message has gone, by when the page may show another.
async function fix(f: CodeReviewFinding) {
  const sid = ctx?.sessionId.value;
  if (!ctx || !sid || !actions || busy.value[f.id]) return;
  busy.value = { ...busy.value, [f.id]: true };
  try {
    const text = findingMessage(f, {
      head: (where, severity, title) => t("codeReview.fixMessage", { at: where, severity, title }),
      evidence: (evidence) => t("codeReview.fixEvidence", { evidence }),
      at: atOf,
      severity: sev,
    });
    if (await actions.submit(sid, text)) await ctx.setFinding(sid, f.id, "sent");
  } finally {
    const { [f.id]: _done, ...rest } = busy.value;
    busy.value = rest;
  }
}

async function dismiss(f: CodeReviewFinding) {
  const sid = ctx?.sessionId.value;
  if (!ctx || !sid) return;
  const index = open.value.findIndex((x) => x.id === f.id);
  // The list and the focus are moved only on the conversation still shown.
  if (await ctx.setFinding(sid, f.id, "dismissed") && ctx.sessionId.value === sid) {
    if (at.value >= open.value.length) at.value = open.value.length - 1;
    refocus(index);
  }
}

async function restore(f: CodeReviewFinding) {
  const sid = ctx?.sessionId.value;
  if (ctx && sid) await ctx.setFinding(sid, f.id, "open");
}
</script>

<template>
  <section v-if="shown" ref="root" class="cr" :class="{ idle }" :aria-label="idle ? t('codeReview.region') : undefined" :aria-labelledby="idle ? undefined : `${uid}-head`" data-testid="code-review">
    <div class="cr-head">
      <h3 v-if="!idle" :id="`${uid}-head`" class="cr-title" tabindex="-1">{{ headline }}</h3>
      <span v-if="when" class="cr-when">{{ when }}</span>
      <span v-if="!idle" class="cr-spacer" />
      <template v-if="done && open.length > 1">
        <PgIconButton :size="28" :icon-size="14" :label="t('codeReview.prev')" data-testid="code-review-prev" @click="step(-1)"><ChevronUp /></PgIconButton>
        <span v-if="at >= 0" class="cr-pos">{{ t("codeReview.position", { n: at + 1, total: open.length }) }}</span>
        <PgIconButton :size="28" :icon-size="14" :label="t('codeReview.next')" data-testid="code-review-next" @click="step(1)"><ChevronDown /></PgIconButton>
      </template>
      <PgButton v-if="active" size="sm" data-testid="code-review-stop" @click="ctx?.cancel()">{{ t("codeReview.stop") }}</PgButton>
      <PgButton v-else v-tip="idle ? t('codeReview.intro') : undefined" size="sm" :aria-description="idle ? t('codeReview.intro') : undefined" :variant="idle ? 'text' : 'outline'" :disabled="!hasChanges" data-testid="code-review-start" @click="start"><template v-if="idle" #icon><DocumentChecked /></template>{{ review && review.state !== "cancelled" ? t("codeReview.again") : t("codeReview.action") }}</PgButton>
    </div>

    <p v-if="review?.state === 'cancelled'" class="cr-note">{{ review?.state === "cancelled" ? t("codeReview.stopped") : t("codeReview.intro") }}</p>
    <p v-if="active" class="cr-progress" data-testid="code-review-progress"><PgSpinner :size="13" />{{ progress }}</p>
    <p v-if="failure" class="cr-note bad">{{ failure }}</p>
    <p v-if="ctx?.refusal.value" class="cr-note bad" role="alert">{{ ctx.refusal.value }}</p>

    <template v-if="done && review">
      <p v-if="review.summary" class="cr-summary">{{ review.summary }}</p>
      <p v-if="review.stale" class="cr-note warn">{{ t("codeReview.stale") }}</p>
      <ol v-if="open.length" class="cr-list" :aria-labelledby="`${uid}-head`">
        <li v-for="(f, i) in open" :key="f.id" class="cr-item" :class="{ current: i === at }" :aria-current="i === at ? 'true' : undefined" :data-finding="f.id" data-testid="code-review-finding">
          <div class="cr-where">
            <span class="cr-sev" :class="f.severity">{{ sev(f) }}</span>
            <span class="cr-at">{{ atOf(f) }}</span>
          </div>
          <p class="cr-what">{{ f.title }}</p>
          <p v-if="f.evidence" class="cr-evidence">{{ t("codeReview.evidence", { text: f.evidence }) }}</p>
          <p v-if="located[f.id]" class="cr-note" data-testid="code-review-not-found">
            {{ notFound(f, located[f.id] as "not-in-diff" | "not-changed") }}
            <button type="button" class="link" @click="emit('preview', f.file)">{{ t("codeReview.viewFile") }}</button>
          </p>
          <div class="cr-actions">
            <PgButton size="sm" variant="text" data-finding-show data-testid="code-review-show" @click="show(i)">{{ t("codeReview.show") }}</PgButton>
            <span v-if="f.state === 'sent'" class="cr-sent" data-testid="code-review-sent">{{ t("codeReview.sent") }}</span>
            <PgButton v-else-if="canSend" size="sm" :loading="busy[f.id]" data-testid="code-review-fix" @click="fix(f)">{{ t("codeReview.fix") }}</PgButton>
            <PgButton size="sm" variant="text" data-testid="code-review-dismiss" @click="dismiss(f)">{{ t("codeReview.dismiss") }}</PgButton>
          </div>
        </li>
      </ol>
      <div v-if="dismissed.length" class="cr-dismissed">
        <button type="button" class="link" :aria-expanded="showDismissed" data-testid="code-review-dismissed" @click="showDismissed = !showDismissed">
          {{ t("codeReview.dismissedCount", { n: dismissed.length }, dismissed.length) }} · {{ showDismissed ? t("codeReview.hideDismissed") : t("codeReview.showDismissed") }}
        </button>
        <ul v-if="showDismissed" class="cr-gone">
          <li v-for="f in dismissed" :key="f.id">
            <span class="cr-sev" :class="f.severity">{{ sev(f) }}</span>
            <span class="cr-at">{{ atOf(f) }}</span>
            <span class="cr-gone-what">{{ f.title }}</span>
            <PgButton size="sm" variant="text" @click="restore(f)">{{ t("codeReview.restore") }}</PgButton>
          </li>
        </ul>
      </div>
    </template>
    <!-- Kept in the page while empty, so that what it says is read out. -->
    <p class="cr-said" role="status">{{ said }}</p>
  </section>
</template>

<style scoped lang="scss">
.cr {
  display: grid;
  gap: 8px;
  margin: 0 0 12px;
  padding: 10px 12px 12px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  min-width: 0;
}
.cr.idle { padding: 0; border: 0; margin: 0; flex: none; }
.cr-head { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 8px; min-width: 0; }
.cr-title { margin: 0; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 600; }
.cr-title:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; border-radius: 3px; }
.cr-when, .cr-pos { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; white-space: nowrap; }
.cr-spacer { flex: 1 1 auto; }
.cr-note, .cr-summary, .cr-progress { margin: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.cr-summary { color: var(--el-text-color-regular); }
.cr-note.bad { color: var(--pg-danger-text); }
.cr-note.warn { color: var(--pg-warning-text); }
.cr-progress { display: flex; align-items: center; gap: 8px; }
.cr-list { display: grid; gap: 6px; margin: 0; padding: 0; list-style: none; }
.cr-item {
  display: grid;
  gap: 4px;
  padding: 8px 10px;
  border: 1px solid var(--el-border-color-extra-light);
  border-radius: var(--pg-radius-control);
  min-width: 0;
}
.cr-item.current { border-color: var(--el-border-color); background: var(--el-fill-color-lighter); box-shadow: inset 3px 0 0 var(--el-color-primary); }
.cr-where { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; min-width: 0; }
.cr-sev {
  flex: none;
  padding: 0 6px;
  border-radius: var(--pg-radius-tag);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  font-weight: 600;
  &.high { color: var(--pg-danger-text); background: var(--el-color-danger-light-9); }
  &.medium { color: var(--pg-warning-text); background: var(--el-color-warning-light-9); }
  &.low { color: var(--el-text-color-secondary); background: var(--el-fill-color-light); }
}
.cr-at { min-width: 0; font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-note); color: var(--el-text-color-regular); overflow-wrap: anywhere; }
.cr-what { margin: 0; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); overflow-wrap: anywhere; }
.cr-evidence { margin: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); color: var(--el-text-color-secondary); overflow-wrap: anywhere; white-space: pre-wrap; }
.cr-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; }
.cr-sent { color: var(--pg-success-text); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.cr-dismissed { display: grid; gap: 4px; }
.cr-gone { display: grid; gap: 4px; margin: 0; padding: 0; list-style: none; }
.cr-gone li { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.cr-gone-what { min-width: 0; overflow-wrap: anywhere; }
button.link { padding: 2px 0; border: 0; border-radius: 3px; background: transparent; color: var(--pg-activity-link, var(--pg-link-color)); font: inherit; font-size: var(--pg-font-aux); cursor: pointer; text-align: left; }
button.link:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
/* Kept in the page while it has nothing to say, so that what it says is read out; it never takes room. */
.cr-said { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); white-space: nowrap; margin: 0; }
@media (forced-colors: active) {
  .cr-sev { border: 1px solid CanvasText; }
  .cr-item.current { outline: 2px solid Highlight; outline-offset: -2px; }
}
</style>
