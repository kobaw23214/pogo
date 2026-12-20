<script setup lang="ts">
import { computed, defineAsyncComponent, inject, nextTick, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import PgButton from "./base/PgButton.vue";
import PgIconButton from "./base/PgIconButton.vue";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import { fileDownloadURL } from "@/api/client";
import { attachmentWorkspacePath } from "@/agent/officeFiles";
import { workspaceFileTarget } from "@/agent/workspaceFileLinks";
import { workspaceFileNavigationKey, type WorkspaceFileScope } from "@/agent/workspaceFileNavigation";
import { fileKindLabel, resultLayout, turnResultFiles, legacyChangeLines, type ResultFile } from "@/agent/turnResults";
import ChangeDiff from "./ChangeDiff.vue";
import TurnChangeCard from "./review/TurnChangeCard.vue";
import ReviewFileLabel from "./review/ReviewFileLabel.vue";
import type { Exchange } from "@/agent/exchanges";
import { planRefused } from "@/agent/planDecision";
import type { OpenFileTarget } from "./dockSheets";

const HTMLBrowserPane = defineAsyncComponent(() => import("./HTMLBrowserPane.vue"));

/** The answer's deliverables remain directly openable. Older conversations
 * can also show the diffs saved in tool receipts. For recorded turns the
 * adjacent TurnChangeReview owns the verified summary and restore actions. */
const props = defineProps<{ exchange: Exchange; recorded?: boolean; htmlPreviewScope?: WorkspaceFileScope | null }>();
const emit = defineEmits<{ "open-file": [OpenFileTarget] }>();
const { t } = useI18n();
const navigation = inject(workspaceFileNavigationKey, null);
const changesId = `turn-changes-${useId()}`;
const changesOpen = ref(false);
const reviewBody = ref<HTMLElement | null>(null);

const files = computed(() => props.recorded && !props.exchange.user?.turnChangeCount && !props.exchange.user?.turnChangePartial ? [] : turnResultFiles(props.exchange));
const selected = ref("");
const chunks = computed(() => selected.value ? legacyChangeLines(props.exchange, selected.value) : []);
// Steps plan mode turned away (web/policy.go PlanRefusal): not run, so the
// workspace is as it was. Said under the answer when the turn changed
// nothing, because the answer itself may read as if the work were done.
const held = computed(() => props.exchange.turns.reduce((n, turn) => n + turn.calls.filter(call => planRefused(call.result)).length, 0));
const showHeld = computed(() => held.value > 0 && !files.value.length && !props.exchange.user?.turnChangeCount && !props.exchange.user?.turnChangePartial);
const layout = computed(() => resultLayout(props.recorded ? files.value.filter(f => f.status === "added") : files.value));
const pages = computed(() => {
  const scope = props.htmlPreviewScope ?? navigation?.scope();
  return layout.value.pages.map(file => {
    const target = scope ? workspaceFileTarget(file.path, scope, "literal") : null;
    const preview = scope && target ? {
      sessionId: scope.conversationId,
      path: attachmentWorkspacePath(scope.workspace, target.path),
    } : null;
    return { file, preview };
  });
});
const totals = computed(() => files.value.every(f => f.statsKnown) && !props.exchange.user?.turnChangePartial
  ? files.value.reduce((sum, file) => ({ added: sum.added + file.added, removed: sum.removed + file.removed }), { added: 0, removed: 0 })
  : null);
const previewFiles = computed(() => files.value.map(file => ({
  path: file.path, added: file.statsKnown ? file.added : -1, removed: file.statsKnown ? file.removed : -1,
  statusLabel: t(file.status === "added" ? "files.statusAdded" : "files.statusModified"),
})));
watch(() => props.exchange.id, () => { changesOpen.value = false; selected.value = ""; });
function toggleReview() {
  changesOpen.value = !changesOpen.value;
  if (changesOpen.value && !selected.value) selected.value = files.value[0]?.path ?? "";
}
async function reviewFile(path: string) {
  selected.value = path;
  changesOpen.value = true;
  await nextTick();
  reviewBody.value?.querySelector<HTMLButtonElement>('button[aria-expanded="true"]')?.focus();
}
const counted = (file: ResultFile) => file.statsKnown && (file.added > 0 || file.removed > 0);

function kindOf(file: ResultFile): string {
  return fileKindLabel(file.name, key => t(key));
}
function linesOf(file: ResultFile): string {
  return file.statsKnown && file.added ? t("turnResults.lines", { n: file.added }, file.added) : "";
}
/** "Markdown · 5 行 · 新建" */
function describe(file: ResultFile): string {
  return [kindOf(file), linesOf(file), t(file.status === "added" ? "turnResults.created" : "turnResults.modified")].filter(Boolean).join(" · ");
}

/** Where the file can be fetched from, when this conversation's workspace is known. */
function downloadURL(file: ResultFile): string | null {
  const scope = navigation?.scope();
  if (!scope) return null;
  const target = workspaceFileTarget(file.path, scope, "literal");
  return target ? fileDownloadURL(attachmentWorkspacePath(scope.workspace, target.path)) : null;
}
const downloads = computed(() => layout.value.files.map(downloadURL).filter((url): url is string => !!url));

function download(url: string, name: string) {
  const link = document.createElement("a");
  link.href = url;
  link.download = name;
  link.rel = "noopener";
  link.click();
}
function downloadAll() {
  // One link at a time, a moment apart: a browser takes a burst of downloads
  // started together as one and keeps only the first.
  layout.value.files.forEach((file, index) => {
    const url = downloadURL(file);
    if (url) window.setTimeout(() => download(url, file.name), index * 250);
  });
}
function open(file: ResultFile) {
  // A file this round changed opens on the round's change first (first-use list #18); a new one, whole.
  const round = file.status === "modified" ? props.exchange.user?.id : undefined;
  emit("open-file", { path: file.path, name: file.name, ...(round ? { round } : {}) });
}
function openPage(file: ResultFile) {
  const scope = navigation?.scope();
  const target = scope ? workspaceFileTarget(file.path, scope, "literal") : null;
  if (scope && target && navigation?.openHTML) void navigation.openHTML(target, { conversationId: scope.conversationId, cwd: scope.cwd });
  else open(file);
}
</script>

<template>
  <div v-if="layout.kind !== 'none' || layout.pages.length || showHeld" class="turn-results" role="group" :aria-label="t('turnResults.region')">
    <!-- Plan mode held the changes back: nothing in the workspace is different yet. -->
    <div v-if="showHeld" class="changes-line plan-held" data-testid="turn-plan-held">
      <BlockGlyph class="row-glyph" name="book" />
      <span class="plan-held-text">{{ t("turnResults.planHeld", { n: held }, held) }}</span>
    </div>
    <!-- One new file. -->
    <div v-if="layout.kind === 'one'" class="result-card">
      <span class="result-tile"><BlockGlyph name="file" /></span>
      <span class="result-text">
        <span class="result-name">{{ layout.files[0].name }}</span>
        <span class="result-meta">{{ describe(layout.files[0]) }}</span>
      </span>
      <PgButton @click="open(layout.files[0])">{{ t("turnResults.open") }}</PgButton>
      <PgIconButton v-if="downloads.length" :label="t('turnResults.download', { name: layout.files[0].name })" @click="download(downloads[0], layout.files[0].name)">
        <BlockGlyph name="download" />
      </PgIconButton>
    </div>

    <!-- Several: one list. -->
    <div v-else-if="layout.kind === 'list'" class="result-list">
      <div class="list-head">
        <span class="list-title">{{ t("turnResults.title") }}</span>
        <span class="list-count">{{ t("turnResults.count", { n: layout.files.length }, layout.files.length) }}</span>
        <span class="list-spacer" />
        <PgButton v-if="downloads.length" variant="text" size="sm" @click="downloadAll">{{ t("turnResults.downloadAll") }}</PgButton>
      </div>
      <button v-for="file in layout.files" :key="file.path" type="button" class="list-row" @click="open(file)">
        <BlockGlyph class="row-glyph" :name="file.status === 'added' ? 'file' : 'pencil'" />
        <span class="row-name">{{ file.name }}</span>
        <span class="row-meta">
          <template v-if="file.status === 'added'">{{ [t("turnResults.created"), linesOf(file)].filter(Boolean).join(" · ") }}</template>
          <template v-else>{{ t("turnResults.modified") }}<template v-if="counted(file)"> · <span v-if="file.added" class="plus">+{{ file.added }}</span> <span v-if="file.removed" class="minus">−{{ file.removed }}</span></template></template>
        </span>
        <BlockGlyph class="row-chevron" name="chevron-right" />
      </button>
    </div>

    <!-- A page: a card with a preview area. -->
    <div v-for="{ file, preview } in pages" :key="file.path" class="result-page">
      <div class="page-preview">
        <HTMLBrowserPane v-if="preview" :session-id="preview.sessionId" :path="preview.path" :active="false" thumbnail />
        <BlockGlyph v-else name="globe" aria-hidden="true" />
      </div>
      <div class="page-foot">
        <span class="result-text">
          <span class="result-name">{{ file.name }}</span>
          <span class="result-meta">{{ t("turnResults.kind.page") }}<template v-if="preview"> · {{ t("turnResults.readOnlyPreview") }}</template></span>
        </span>
        <PgButton @click="openPage(file)">{{ t("turnResults.openPreview") }}</PgButton>
      </div>
    </div>
    <!-- Older conversations keep their original tool receipts. Inspect them here
         without reading today's file contents or offering an unverified restore. -->
    <TurnChangeCard v-if="!recorded && files.length" :key="exchange.id"
      :heading="exchange.user?.turnChangePartial ? t('turnResults.incomplete') : t('turnResults.cardTitle', { n: files.length }, files.length)"
      :files="previewFiles" :open="changesOpen" :controls="changesOpen ? changesId : undefined" :totals="totals" :totals-hint="t('turnResults.legacy')"
      :state-label="exchange.user?.undone ? t('files.undoneNote') : undefined"
      @review="toggleReview" @select="reviewFile">
      <div :id="changesId" ref="reviewBody" class="changes-files">
        <template v-for="file in files" :key="file.path">
          <button type="button" class="list-row" :aria-expanded="selected === file.path" @click="selected = selected === file.path ? '' : file.path">
            <BlockGlyph class="row-chevron" name="chevron-right" />
            <ReviewFileLabel class="diff-path" :path="file.path" hide-icon />
            <span class="row-meta">{{ t(file.status === 'added' ? 'files.statusAdded' : 'files.statusModified') }}</span>
          </button>
          <template v-if="selected === file.path">
            <ChangeDiff v-for="(chunk, index) in chunks" :key="index" :lines="chunk" :path="file.path" :label="t('files.diffOf', { name: file.path })" />
            <p v-if="!chunks.length" class="legacy-note">{{ t("projectGit.noDiff") }}</p>
          </template>
        </template>
      </div>
    </TurnChangeCard>
  </div>
</template>

<style scoped lang="scss">
.turn-results {
  display: flex;
  flex-direction: column;
  gap: 12px;
  max-width: var(--pg-measure);
  margin-top: 12px;
  /* The answer's own ink: these sit under it, not inside the work above. */
  color: var(--el-text-color-primary);
}

/* One file: 60 high — a 36 tile, the name over what it is, the actions. */
.result-card {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px 12px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
}

.result-tile {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 36px;
  height: 36px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
  font-size: 1.125rem;
}

.result-text {
  flex: 1 1 auto;
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.result-name {
  overflow: hidden;
  font-size: var(--pg-font-ui);
  font-weight: 500;
  line-height: var(--pg-line-aux);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.result-meta {
  overflow: hidden;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Several files: a header of 40 and a row of 44 each. */
.result-list {
  overflow: hidden;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
}

.list-head {
  display: flex;
  align-items: center;
  gap: 8px;
  height: 40px;
  padding: 0 8px 0 14px;
  border-bottom: 1px solid var(--el-border-color-extra-light);
  background: var(--el-fill-color-extra-light);
}

.list-title {
  font-size: var(--pg-font-aux);
  font-weight: 600;
  line-height: var(--pg-line-aux);
}

.list-count {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.list-spacer {
  flex: 1 1 auto;
}

.legacy-note { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); margin: 8px 12px; }

.list-row {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  height: 44px;
  padding: 0 12px 0 14px;
  border: 0;
  background: transparent;
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  text-align: left;
  cursor: pointer;
  transition: background-color var(--pg-transition);

  & + & {
    border-top: 1px solid var(--el-border-color-extra-light);
  }

  &:hover {
    background: var(--el-fill-color-lighter);
    transition-duration: 0s;
  }

  /* The card clips, so the ring is drawn inside the row. */
  &:focus-visible {
    outline-offset: -2px;
  }
}

.row-glyph {
  flex: none;
  font-size: 1rem;
  color: var(--el-text-color-secondary);
}

.row-name {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  font-weight: 500;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.row-meta {
  flex: none;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.row-chevron {
  flex: none;
  font-size: 0.875rem;
  color: var(--el-text-color-secondary);
}

.plus,
.minus {
  font-weight: 500;
  font-variant-numeric: tabular-nums;
}

.plus {
  color: var(--pg-success-text);
}

.minus {
  color: var(--pg-danger-text);
}

.changes-line {
  display: flex;
  align-items: center;
  gap: 10px;
  min-height: 36px;
}

.plan-held-text {
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.changes-files { border-top: 1px solid var(--el-border-color-lighter); }
.changes-files .diff-path { flex: 1; }
.changes-files [aria-expanded="true"] > .row-chevron { transform: rotate(90deg); }
.changes-files :deep(.change-diff .rows) { max-height: min(48vh, 30rem); }

/* A page: 360 wide, a preview area of 150 over its name and the action. */
.result-page {
  width: min(100%, 360px);
  overflow: hidden;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
}

.page-preview {
  display: flex;
  align-items: center;
  justify-content: center;
  height: 150px;
  background: var(--el-fill-color-lighter);
  color: var(--el-text-color-placeholder);
  font-size: 2rem;
}

.page-foot {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 12px;
  border-top: 1px solid var(--el-border-color-extra-light);
}

@media (max-width: 600px) {
  .changes-line {
    flex-wrap: wrap;
  }

  .list-row {
    height: 48px;
  }
}
</style>
