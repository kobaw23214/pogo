<script setup lang="ts">
import { computed, inject, nextTick, onBeforeUnmount, onMounted, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { vTip } from "./base/tip";
import { workspaceChangesTick } from "./changesStore";
import { api } from "@/api/client";
import type { TurnChangeDiff, TurnChangeFile, TurnChanges } from "@/api/types";
import { parseUnifiedPatch } from "@/agent/displayDiff";
import { rewindTurnFilesKey, redoTurnFilesKey } from "@/agent/turnResults";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import PgButton from "./base/PgButton.vue";
import ChangeDiff from "./ChangeDiff.vue";
import ReviewSubmitBar from "./review/ReviewSubmitBar.vue";
import ReviewFileLabel from "./review/ReviewFileLabel.vue";
import TurnChangeCard from "./review/TurnChangeCard.vue";
import TurnChangeImage from "./review/TurnChangeImage.vue";
import PgIconButton from "./base/PgIconButton.vue";
import { ChevronLeft, ChevronRight, Search, Undo } from "@/components/icons/lineIcons";

const props = defineProps<{
  sessionId: string; messageId: string; count: number; partial?: boolean;
  writable?: boolean; undone?: boolean; restorable?: boolean;
}>();
const { t } = useI18n();
const restore = inject(rewindTurnFilesKey, null);
const redo = inject(redoTurnFilesKey, null);
const id = useId();
const root = ref<HTMLElement | null>(null);
const recentDiffs = new Map<string, TurnChangeDiff>();
const opened = ref(false);
const list = ref<TurnChanges | null>(null);
const listError = ref(false);
const listStale = ref(false);
const selected = ref("");
const diff = ref<TurnChangeDiff | null>(null);
const diffError = ref(false);
const changedLocally = ref<"undo" | "redo" | null>(null);
const restoredPaths = ref(new Set<string>());
// Which of the card's actions is under way, from the press to its result — the
// question it asks first included: the whole turn taken back ("turn"), put
// back ("redo"), or one file (its path, after "file:"). The button pressed
// shows it is working and stays focusable (PgButton's loading); the others
// are off. Disabled, it could not take focus back when the question closed:
// focus was left on the page, and the page's own mending (a11y/regions.ts)
// then put it on the first control of the area, far from the row.
const acting = ref<string | null>(null);
const fileAction = (path: string) => `file:${path}`;
let listRequest: AbortController | undefined;
let diffRequest: AbortController | undefined;
let loading: Promise<void> | undefined;
let scopeVersion = 0;
let mounted = false;
let inViewport = false;
let openFirstWhenReady = false;
const isUndone = computed(() => changedLocally.value ? changedLocally.value === "undo" : props.undone);
const files = computed(() => list.value?.files ?? []);
const query = ref("");
const pagePath = ref("");
const filtered = computed(() => {
  const needle = query.value.trim().toLocaleLowerCase();
  return needle ? files.value.filter(f => f.path.toLocaleLowerCase().includes(needle)) : files.value;
});
const paged = computed(() => files.value.length >= 24 && !query.value.trim());
const pageIndex = computed(() => Math.max(0, files.value.findIndex(f => f.path === pagePath.value)));
const visible = computed(() => paged.value ? files.value.slice(pageIndex.value, pageIndex.value + 1) : filtered.value);
const incomplete = computed(() => !!props.partial || !!list.value?.truncated);
const totals = computed(() => {
  if (!list.value?.available || incomplete.value || !files.value.length || files.value.length !== props.count ||
    files.value.some(f => f.added < 0 || f.removed < 0)) return null;
  return files.value.reduce((sum, f) => ({ added: sum.added + f.added, removed: sum.removed + f.removed }), { added: 0, removed: 0 });
});
const heading = computed(() => incomplete.value ? t("turnResults.incomplete") : t("turnResults.reviewCount", { n: props.count }, props.count));
const fullUndo = computed(() => props.writable && restore && !isUndone.value && !incomplete.value && !restoredPaths.value.size &&
  !listStale.value && list.value?.available && files.value.length > 0 && files.value.length === props.count && files.value.every(f => f.canUndo));
const canRedo = computed(() => props.writable && redo && isUndone.value && (props.undone ? props.restorable : changedLocally.value === "undo"));
const hasObserved = computed(() => files.value.some(f => f.source === "workspace"));
const lines = computed(() => diff.value?.patch ? parseUnifiedPatch(diff.value.patch) : []);
const statusLabels = { A: "files.statusAdded", M: "files.statusModified", D: "files.statusDeleted" } as const;
const summaryFiles = computed(() => files.value.map(file => ({
  path: file.path, added: file.added, removed: file.removed,
  statusLabel: t(statusLabels[file.status]),
  note: file.source === "workspace" ? t("turnResults.observed") : undefined,
})));
const summaryHeading = computed(() => !incomplete.value && list.value?.available && files.value.length === props.count && !hasObserved.value
  ? t("turnResults.cardTitle", { n: props.count }, props.count) : heading.value);
const summaryState = computed(() => {
  if (isUndone.value) return t("files.undoneShort");
  if (opened.value) return;
  if (listError.value) return t("turnResults.reviewLoadFailed");
  if (list.value && !list.value.available) return t("turnResults.noSnapshot");
});

function resetDiff() {
  diffRequest?.abort();
  selected.value = "";
  diff.value = null;
  diffError.value = false;
}
async function restoreFocus(target: string) {
  await nextTick();
  if (typeof document === "undefined" || !root.value || (document.activeElement !== document.body && !root.value.contains(document.activeElement))) return;
  (root.value.querySelector<HTMLElement>(target) || root.value.querySelector<HTMLElement>('[data-testid="turn-review-toggle"]'))?.focus();
}
function cancel() {
  listRequest?.abort();
  loading = undefined;
  resetDiff();
}
onBeforeUnmount(() => { scopeVersion++; opened.value = false; cancel(); });

function load(force = false): Promise<void> {
  if (!force && list.value && !listStale.value) return Promise.resolve();
  if (loading) return loading;
  // A failed refresh must not leave the previous restore eligibility active.
  if (force) listStale.value = true;
  const request = new AbortController();
  listRequest = request;
  listError.value = false;
  loading = api.turnChanges(props.sessionId, props.messageId, request.signal)
    .then(result => {
      if (request.signal.aborted) return;
      list.value = result;
      listStale.value = false;
      if (restoredPaths.value.size) {
        const next = new Set(restoredPaths.value);
        for (const file of result.files) if (file.canUndo) next.delete(file.path);
        restoredPaths.value = next;
      }
    })
    .catch(() => { if (!request.signal.aborted) listError.value = true; })
    .finally(() => { if (listRequest === request) loading = undefined; });
  return loading;
}
function toggle() {
  opened.value = !opened.value;
  openFirstWhenReady = opened.value;
  if (opened.value) {
    pagePath.value = "";
    query.value = "";
    void load(listError.value);
  }
  else resetDiff();
}
watch(() => [props.sessionId, props.messageId, props.count, props.partial], () => {
  scopeVersion++;
  openFirstWhenReady = false;
  cancel();
  list.value = null;
  listStale.value = false;
  pagePath.value = "";
  query.value = "";
  recentDiffs.clear();
  listError.value = false;
  changedLocally.value = null;
  acting.value = null;
  restoredPaths.value = new Set();
  opened.value = false;
  if (mounted && inViewport && (props.count > 0 || props.partial)) void load();
}, { immediate: true });
onMounted(() => {
  mounted = true;
});
watch(root, (element, _, onCleanup) => {
  inViewport = false;
  if (!element) return;
  if (typeof IntersectionObserver === "undefined") {
    inViewport = true;
    void load();
    return;
  }
  const observer = new IntersectionObserver(entries => {
    if (root.value !== element) return;
    inViewport = entries.some(entry => entry.isIntersecting);
    if (inViewport) void load();
  }, { rootMargin: "160px" });
  observer.observe(element);
  onCleanup(() => observer.disconnect());
}, { flush: "post" });
watch(workspaceChangesTick, () => {
  listRequest?.abort();
  loading = undefined;
  listStale.value = true;
  if (opened.value || inViewport) {
    void load(true);
  }
});
watch(() => [props.undone, props.restorable], () => {
  changedLocally.value = null;
  restoredPaths.value = new Set();
});

// Read images straight from the turn snapshot. A large photo can exceed the
// patch budget before the text diff even marks it as binary.
function isPhoto(path: string) {
  return /\.(?:jpe?g|jfif|png|gif|webp|bmp|ico|avif)$/i.test(path);
}
async function loadDiff(path: string) {
  resetDiff();
  pagePath.value = path;
  selected.value = path;
  if (isPhoto(path)) return;
  const cached = recentDiffs.get(path);
  if (cached) { diff.value = cached; return; }
  const request = new AbortController();
  diffRequest = request;
  try {
    const result = await api.turnChangeDiff(props.sessionId, props.messageId, path, request.signal);
    if (!request.signal.aborted) {
      diff.value = result;
      // Keep a few recent patches while the reader moves between rows.
      if (recentDiffs.size >= 3) recentDiffs.delete(recentDiffs.keys().next().value!);
      recentDiffs.set(path, result);
    }
  } catch {
    if (!request.signal.aborted) diffError.value = true;
  }
}
watch([paged, opened, list], ([oneAtATime, isOpen, record], [wasPaged, wasOpen]) => {
  if (!isOpen || !record || listStale.value || listError.value) return;
  const showFirst = openFirstWhenReady || (oneAtATime && (!wasPaged || !wasOpen));
  openFirstWhenReady = false;
  const first = visible.value[0];
  if (showFirst && !selected.value && record.available && first) void loadDiff(first.path);
});
function movePage(offset: number) {
  const next = files.value[pageIndex.value + offset];
  if (next) void loadDiff(next.path);
}
async function reveal(path: string) {
  const version = scopeVersion;
  openFirstWhenReady = false;
  if (!list.value || listStale.value) await load();
  if (version !== scopeVersion || !files.value.some(f => f.path === path)) return;
  opened.value = true;
  if (!filtered.value.some(f => f.path === path)) query.value = "";
  const loaded = loadDiff(path);
  void restoreFocus('[data-selected="true"] .file-head');
  await loaded;
  if (version !== scopeVersion || selected.value !== path) return;
  root.value?.querySelector?.<HTMLElement>('[data-selected="true"]')?.scrollIntoView?.({ block: "nearest" });
}

async function undo(file?: TurnChangeFile) {
  const version = scopeVersion;
  const { sessionId, messageId } = props;
  if (!restore || acting.value || listStale.value || !props.writable || isUndone.value) return;
  if (file ? !file.canUndo || restoredPaths.value.has(file.path) : !fullUndo.value) return;
  acting.value = file ? fileAction(file.path) : "turn";
  try {
    const ok = await restore(messageId, file ? [file.path] : files.value.map(f => f.path), { sessionId, singleFile: !!file });
    if (ok && version === scopeVersion) {
      if (file) restoredPaths.value = new Set([...restoredPaths.value, file.path]);
      else changedLocally.value = "undo";
      void restoreFocus(file ? '[data-selected="true"] .file-head' : '[data-testid="turn-redo"]');
    } else if (!ok && version === scopeVersion && (opened.value || inViewport)) {
      void load(true);
    }
  } finally { if (version === scopeVersion) acting.value = null; }
}
async function redoFiles() {
  if (!redo || !canRedo.value || acting.value) return;
  const version = scopeVersion;
  const { sessionId, messageId } = props;
  acting.value = "redo";
  try {
    if (await redo(messageId, sessionId) && version === scopeVersion) {
      changedLocally.value = "redo";
      void restoreFocus('[data-testid="turn-undo"]');
    }
  } finally { if (version === scopeVersion) acting.value = null; }
}
</script>

<template>
  <div v-if="count > 0 || partial" ref="root" class="turn-review" :class="{ opened }">
    <TurnChangeCard :key="JSON.stringify([sessionId, messageId])" :heading="summaryHeading" :files="summaryFiles" :open="opened" :totals="totals"
      :controls="opened ? id : undefined" :loading="!list && !listError"
      :state-label="summaryState" @review="toggle" @select="reveal">
      <template #actions>
        <PgButton v-if="canRedo" data-testid="turn-redo" variant="text" size="sm" :loading="acting === 'redo'" :disabled="!!acting && acting !== 'redo'" @click="redoFiles">{{ t('turnResults.redo') }}</PgButton>
        <PgButton v-else-if="fullUndo && (!opened || !query.trim())" data-testid="turn-undo" variant="text" size="sm" :loading="acting === 'turn'" :disabled="!!acting && acting !== 'turn'"
          :aria-label="t('turnResults.undo')" @click="undo()">
          {{ t('turnResults.undoShort') }} <Undo v-if="acting !== 'turn'" class="undo-icon" aria-hidden="true" />
        </PgButton>
      </template>
    </TurnChangeCard>
    <div v-if="opened" :id="id" class="review-body">
      <div v-if="listError" class="notice" role="alert">{{ t('turnResults.reviewLoadFailed') }} <PgButton size="sm" @click="load(true)">{{ t('files.retry') }}</PgButton></div>
      <div v-else-if="!list" class="placeholder" role="status" :aria-label="t('common.loading')"><i></i><i></i></div>
      <p v-else-if="!list.available" class="notice">{{ t('turnResults.noSnapshot') }}</p>
      <template v-else>
        <div v-if="files.length > 1" class="file-tools">
          <label class="search-field">
            <Search aria-hidden="true" />
            <input type="search" :value="query" :aria-label="t('files.search')" :placeholder="t('files.search')" @input="query = ($event.target as HTMLInputElement).value" @keydown.esc.stop="query = ''" />
          </label>
          <div v-if="paged" class="pager">
            <PgIconButton :size="28" :icon-size="14" :label="t('turnResults.prevFile')" :disabled="pageIndex === 0" @click="movePage(-1)"><ChevronLeft /></PgIconButton>
            <span aria-live="polite">{{ pageIndex + 1 }} / {{ files.length }}</span>
            <PgIconButton :size="28" :icon-size="14" :label="t('turnResults.nextFile')" :disabled="pageIndex === files.length - 1" @click="movePage(1)"><ChevronRight /></PgIconButton>
          </div>
          <span v-else-if="query.trim()" class="match-count" aria-live="polite">{{ filtered.length }} / {{ files.length }}</span>
        </div>
        <p v-if="query.trim() && !visible.length" class="notice" role="status">{{ t('quickOpen.noMatch') }}</p>
        <div v-for="(file, index) in visible" :key="file.path" class="file-row" :data-selected="selected === file.path">
          <button type="button" class="file-head" :aria-controls="selected === file.path ? id + '-' + index : undefined" :aria-expanded="selected === file.path" @click="selected === file.path ? resetDiff() : loadDiff(file.path)">
            <BlockGlyph class="chevron" name="chevron-right" />
            <ReviewFileLabel :path="file.path" />
            <small v-if="file.source === 'workspace'" class="kind" v-tip="t('turnResults.observedHint')">{{ t('turnResults.observed') }}</small>
            <span class="kind">{{ t(statusLabels[file.status]) }}</span>
            <span v-if="file.added > 0" class="plus">+{{ file.added }}</span><span v-if="file.removed > 0" class="minus">−{{ file.removed }}</span>
          </button>
          <div v-if="selected === file.path" :id="id + '-' + index" class="file-detail">
            <div v-if="isPhoto(file.path)" class="image-versions">
              <TurnChangeImage v-if="file.status !== 'A'" :session-id="sessionId" :message-id="messageId" :path="file.path" side="before" :compare="file.status === 'M'" />
              <TurnChangeImage v-if="file.status !== 'D'" :session-id="sessionId" :message-id="messageId" :path="file.path" side="after" :compare="file.status === 'M'" />
            </div>
            <div v-else-if="diffError" class="notice" role="alert">{{ t('turnResults.reviewLoadFailed') }} <PgButton size="sm" @click="loadDiff(file.path)">{{ t('files.retry') }}</PgButton></div>
            <div v-else-if="!diff" class="placeholder" role="status" :aria-label="t('common.loading')"><i></i><i></i></div>
            <template v-else>
              <ChangeDiff v-if="lines.length" :path="file.path" :lines="lines" :label="t('files.diffOf', { name: file.path })" :review="writable ? { sessionId, path: file.path, turnId: messageId } : null" />
              <p v-else-if="!diff.truncated" class="notice">{{ t(diff.binary ? 'projectGit.binary' : 'projectGit.noDiff') }}</p>
              <p v-if="diff.truncated" class="notice">{{ t('projectGit.truncated') }}</p>
            </template>
            <div v-if="(file.source === 'tool' && writable && !isUndone && !file.canUndo) || restoredPaths.has(file.path) || (file.canUndo && writable && restore && !isUndone && (files.length > 1 || incomplete))" class="file-foot">
              <span v-if="restoredPaths.has(file.path)" role="status">{{ t('turnResults.fileRestored') }}</span>
              <span v-else-if="!file.canUndo && !isUndone">{{ t('turnResults.reviewOnly') }}</span>
              <PgButton v-else-if="file.canUndo && !isUndone && writable && restore" variant="text" size="sm" :loading="acting === fileAction(file.path)" :disabled="(!!acting && acting !== fileAction(file.path)) || listStale" @click="undo(file)">{{ t('review.revertFile') }}</PgButton>
            </div>
          </div>
        </div>
        <p v-if="hasObserved" class="notice">{{ t('turnResults.observedHint') }}</p>
        <p v-if="incomplete" class="notice">{{ t(files.length ? 'turnResults.listLimited' : 'turnResults.noneCaptured') }}</p>
        <ReviewSubmitBar v-if="writable" :session-id="sessionId" :turn-id="messageId" />
      </template>
    </div>
  </div>
</template>

<style scoped>
.turn-review { margin-block: 10px; min-width: 0; max-width: min(46rem, var(--pg-measure)); color: var(--el-text-color-primary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.turn-review.opened > :first-child { border-end-start-radius: 0; border-end-end-radius: 0; }
.turn-review > .review-body { overflow: hidden; border: 1px solid var(--el-border-color-lighter); border-top: 0; border-radius: 0 0 var(--pg-radius-card) var(--pg-radius-card); background: var(--el-bg-color); }
.undo-icon { width: 14px; height: 14px; flex: none; }
.file-head { display: flex; align-items: center; gap: 8px; width: 100%; min-height: 34px; padding: 5px 10px; border: 0; color: inherit; background: transparent; font: inherit; text-align: start; cursor: pointer; font-variant-numeric: tabular-nums; }
.file-head:hover { background: var(--el-fill-color-extra-light); }
.file-head:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.kind { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); }
.chevron { flex: none; color: var(--el-text-color-secondary); }
.chevron { font-size: var(--pg-font-note); }
[aria-expanded=true] > .chevron { transform: rotate(90deg); }
.file-row, .review-body { border-top: 1px solid var(--el-border-color-lighter); }
.review-body > .file-row:first-child { border-top: 0; }
.pager, .file-tools, .search-field { display: flex; align-items: center; gap: 6px; }
.pager, .match-count { flex: none; font-variant-numeric: tabular-nums; font-size: var(--pg-font-note); }
.file-tools { justify-content: space-between; flex-wrap: wrap; gap: 4px 12px; padding: 4px 10px; color: var(--el-text-color-secondary); }
.search-field { flex: 1; min-width: min(9rem, 100%); }
.search-field svg { width: 14px; height: 14px; flex: none; }
.search-field input { width: 100%; min-width: 0; padding: 5px 2px; background: transparent; border: 0; color: var(--el-text-color-primary); font: inherit; }
.search-field input:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -1px; }
.pager { gap: 3px; white-space: nowrap; }
.file-head :deep(.review-file-label) { flex: 1; }
.kind, .plus, .minus { flex: none; }
.plus { color: var(--pg-success-text); } .minus { color: var(--pg-danger-text); }
.notice, .file-foot { margin: 0; padding: 8px 12px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); }
.file-foot { display: flex; flex-wrap: wrap; align-items: center; justify-content: flex-end; gap: 8px; }
.file-detail { border-top: 1px solid var(--el-border-color-extra-light); }
.image-versions { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(15rem, 100%), 1fr)); gap: 10px; padding: 10px; }
.file-detail :deep(.change-diff .rows) { max-height: min(48vh, 30rem); }
.placeholder { padding: 12px; }
.placeholder i { display: block; width: 50%; height: 7px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color); animation: var(--pg-skeleton); }
.placeholder i + i { width: 32%; margin-top: 8px; }
@media (pointer: coarse) {
  .file-head, .search-field input { min-height: 44px; }
  .search-field input { font-size: max(16px, 1em); }
  .pager :deep(button) { min-width: 44px; min-height: 44px; }
}
@media (prefers-reduced-motion: reduce) { .placeholder i { animation: none; } }
</style>
