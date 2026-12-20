<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { commitProjectGit, setProjectGitIgnoreDots, projectGitCommitFiles, projectGitHistory, type ProjectGitCommit, projectGitDiff, projectGitState, type ProjectGitChange, type ProjectGitDiff, type ProjectGitScope, type ProjectGitState } from "@/api/projectGit";
import { roomReadOnly } from "@/agent/roomAccess";
import { formatMoment } from "@/agent/timeText";
import { PgButton, PgIconButton, PgMenu, toast, type PgMenuEntry } from "@/components/base";
import { ChevronDown, ChevronLeft, ChevronRight, Folder, List, Refresh } from "@/components/icons/lineIcons";
import ReviewFileLabel from "./review/ReviewFileLabel.vue";
import ProjectGitPatch from "./review/ProjectGitPatch.vue";
import { workspaceChangesTick } from "./changesStore";

const props = defineProps<{ sessionId: string; dir: string; state: ProjectGitState }>();
const emit = defineEmits<{ state: [ProjectGitState] }>();
const { t, locale } = useI18n();
const files = computed(() => props.state.changes ?? []);
const history = ref<ProjectGitCommit[]>([]);
const scope = ref<ProjectGitScope>("combined");
const scopeLabels = { combined: "projectGit.uncommitted", working: "projectGit.working", staged: "projectGit.staged", commit: "projectGit.history" };
const picked = ref("");
const commitFiles = ref<ProjectGitChange[]>([]);
const commitTruncated = ref(false);
const commitBusy = ref(false);
const historyError = ref("");
let historyController: AbortController | undefined;
function resetHistory() {
  historyController?.abort();
  picked.value = "";
  commitFiles.value = [];
  commitTruncated.value = false;
  commitBusy.value = false;
  historyError.value = "";
  closeDiff();
}
const commitEntry = computed(() => history.value.find(item => item.hash === picked.value));
const scopedFiles = computed(() => {
  if (scope.value === "commit") return commitFiles.value;
  if (scope.value === "working") return files.value.filter(file => file.worktree.trim());
  if (scope.value === "staged") return files.value.filter(file => file.index.trim() && file.index !== "?");
  return files.value;
});
const scopeMenu = computed<PgMenuEntry[]>(() => [
  ...(["combined", "working", "staged"] as const).map(key => ({ key, label: t(scopeLabels[key]), checked: key === scope.value })),
  { separator: true }, { key: "commit", label: t(scopeLabels.commit), checked: scope.value === "commit" },
]);
function chooseScope(key: string) {
  if (scope.value === key || !Object.prototype.hasOwnProperty.call(scopeLabels, key)) return;
  resetHistory();
  const wasHistory = scope.value === "commit";
  scope.value = key as ProjectGitScope;
  if (scope.value === "commit") {
    loadController?.abort();
    activity.value = "";
    history.value = props.state.history ?? [];
    void loadHistory();
  } else if (wasHistory) {
    void refresh();
  }
}
async function loadHistory() {
  resetHistory();
  const controller = new AbortController();
  historyController = controller;
  commitBusy.value = true;
  try {
    const result = await projectGitHistory(props.sessionId, props.dir, controller.signal);
    if (!controller.signal.aborted) history.value = result;
  } catch (issue) {
    if (!controller.signal.aborted) historyError.value = issueMessage(issue);
  } finally {
    if (!controller.signal.aborted) commitBusy.value = false;
  }
}
function reloadView() {
  if (scope.value !== "commit") return refresh();
  return picked.value ? inspectCommit(picked.value) : loadHistory();
}
async function inspectCommit(hash: string) {
  resetHistory();
  picked.value = hash;
  const controller = new AbortController();
  historyController = controller;
  commitBusy.value = true;
  try {
    const result = await projectGitCommitFiles(props.sessionId, props.dir, hash, controller.signal);
    if (controller.signal.aborted) return;
    commitFiles.value = result.changes ?? [];
    commitTruncated.value = result.truncated;
  } catch (issue) {
    if (!controller.signal.aborted) historyError.value = issueMessage(issue);
  } finally {
    if (!controller.signal.aborted) commitBusy.value = false;
  }
}
const truncatedList = computed(() => scope.value === "commit" ? commitTruncated.value : !!props.state.truncated);
const totals = computed(() => {
  if (truncatedList.value || !scopedFiles.value.length) return null;
  let added = 0, removed = 0;
  for (const file of scopedFiles.value) {
    const stat = file.stats?.[scope.value];
    if (!stat) return null;
    added += stat.added;
    removed += stat.removed;
  }
  return { added, removed };
});
const stagedPaths = computed(() => new Set(files.value.filter(file => file.index.trim() && file.index !== "?").map(file => file.path)));
const conflicts = computed(() => props.state.hasConflicts || files.value.some(file => file.index === "U" || file.worktree === "U"));
const writable = computed(() => props.state.enabled && props.state.canWrite && !roomReadOnly.value);
const stale = ref(false);
const maySelect = computed(() => writable.value && !!props.state.branch && !!props.state.revision && !props.state.truncated && !conflicts.value && !stale.value);
const selected = ref<string[]>([]);
const message = ref("");
const messageField = ref<HTMLTextAreaElement | null>(null);
const reviewing = ref(false);
const reviewedRevision = ref("");
const activity = ref<"" | "load" | "commit" | "policy">("");
const error = ref("");
const indexWarning = ref("");
let epoch = 0;
let loadController: AbortController | undefined;
let diffController: AbortController | undefined;
const disclosure = ref<{path: string; scope: ProjectGitScope} | null>(null);
const detail = ref<ProjectGitDiff | null>(null);
const diffError = ref("");

const large = computed(() => scopedFiles.value.length > 30 || truncatedList.value ||
  (totals.value && totals.value.added + totals.value.removed > 1600));
const currentIndex = computed(() => disclosure.value ? scopedFiles.value.findIndex(f => f.path === disclosure.value?.path) : -1);
const singleFile = computed(() => large.value && currentIndex.value >= 0);
const visible = computed(() => singleFile.value ? scopedFiles.value.slice(currentIndex.value, currentIndex.value + 1) : scopedFiles.value);
function stepFile(offset: number) {
  const next = scopedFiles.value[currentIndex.value + offset];
  if (next) void openDiff(next.path, scope.value);
}
function changeCode(file: ProjectGitChange) {
  if (scope.value === "staged") return file.index;
  if (scope.value === "working") return file.worktree;
  if (file.index === "U" || file.worktree === "U") return "U";
  if (file.worktree === "?") return "?";
  return file.combined?.trim() || file.index.trim() || file.worktree.trim();
}
function closeDiff() {
  diffController?.abort();
  disclosure.value = null;
  detail.value = null;
  diffError.value = "";
}
function resetSelection() {
  selected.value = [];
  reviewing.value = false;
  reviewedRevision.value = "";
  closeDiff();
}
function resetScope() {
  resetHistory();
  scope.value = "combined";
  epoch++;
  loadController?.abort();
  activity.value = "";
  error.value = "";
  indexWarning.value = "";
  message.value = "";
  stale.value = false;
  resetSelection();
}
watch(() => [props.sessionId, props.dir], resetScope, {flush: "sync"});
watch(() => props.state.revision, () => {
  resetSelection();
  if (picked.value && !commitEntry.value) resetHistory();
}, {flush: "sync"});
watch(workspaceChangesTick, () => {
  if (activity.value === "commit" || activity.value === "policy") return;
  if (scope.value !== "commit") void refresh();
  else if (!picked.value) void loadHistory();
});
onMounted(refresh);
onBeforeUnmount(resetScope);

function toggle(path: string) {
  if (!maySelect.value || reviewing.value || activity.value) return;
  selected.value = selected.value.includes(path) ? selected.value.filter(item => item !== path) : [...selected.value, path];
}
function isOpen(path: string, scope: ProjectGitScope) {
  return disclosure.value?.path === path && disclosure.value.scope === scope;
}
function issueMessage(issue: unknown) {
  if (issue && typeof issue === "object" && "code" in issue) {
    if (issue.code === "stage_required") return t("projectGit.stageRequired");
    if (issue.code === "unmerged") return t("projectGit.conflicts");
    if (issue.code === "conflict") return t("projectGit.changed");
    if (issue.code === "detached") return t("projectGit.checkoutRequired");
    if (issue.code === "in_progress") return t("projectGit.finishOperation");
  }
  return issue instanceof Error && issue.message ? issue.message : t("projectGit.failed");
}
async function openDiff(path: string, scope: ProjectGitScope) {
  if (isOpen(path, scope)) { closeDiff(); return; }
  closeDiff();
  disclosure.value = {path, scope};
  const controller = new AbortController();
  diffController = controller;
  try {
    const result = await projectGitDiff(props.sessionId, props.dir, path, scope, controller.signal, scope === "commit" ? picked.value : props.state.revision, scope === "commit" ? picked.value : undefined);
    if (!controller.signal.aborted) detail.value = result;
  } catch (issue) {
    if (!controller.signal.aborted) diffError.value = issueMessage(issue);
  }
}
async function refresh() {
  if (activity.value === "commit" || activity.value === "policy") return;
  const scopeEpoch = epoch;
  loadController?.abort();
  const controller = new AbortController();
  loadController = controller;
  activity.value = "load";
  error.value = "";
  try {
    const state = await projectGitState(props.sessionId, props.dir, controller.signal);
    if (scopeEpoch !== epoch || controller.signal.aborted) return;
    stale.value = false;
    emit("state", state);
  } catch (issue) {
    if (scopeEpoch === epoch && !controller.signal.aborted) { error.value = issueMessage(issue); stale.value = true; }
  } finally {
    if (scopeEpoch === epoch && !controller.signal.aborted) activity.value = "";
  }
}
async function changeIgnoreDots(event: Event) {
  const checkbox = event.currentTarget as HTMLInputElement;
  const next = checkbox.checked;
  checkbox.checked = !!props.state.ignoreDotDirectories;
  if (!writable.value || activity.value || reviewing.value) return;
  const scopeEpoch = epoch;
  activity.value = "policy";
  error.value = "";
  try {
    const state = await setProjectGitIgnoreDots(props.sessionId, props.dir, next);
    if (epoch === scopeEpoch) {
      stale.value = false;
      emit("state", state);
    }
  } catch (issue) {
    if (epoch === scopeEpoch) error.value = issueMessage(issue);
  } finally {
    if (epoch === scopeEpoch) activity.value = "";
  }
}
function review() {
  if (!maySelect.value || !selected.value.length || activity.value) return;
  reviewedRevision.value = props.state.revision!;
  reviewing.value = true;
  if (!message.value && !props.state.head) message.value = t("projectGit.initial");
  closeDiff();
  void nextTick(() => messageField.value?.focus());
}
async function commit() {
  if (!reviewing.value || !maySelect.value || !selected.value.length || !message.value.trim() || reviewedRevision.value !== props.state.revision || activity.value) return;
  const scopeEpoch = epoch;
  activity.value = "commit";
  error.value = "";
  let needsRefresh = false;
  try {
    const state = await commitProjectGit(props.sessionId, props.dir, [...selected.value], message.value.trim(), reviewedRevision.value);
    if (scopeEpoch !== epoch) return;
    resetSelection();
    message.value = "";
    emit("state", state);
    indexWarning.value = state.warning === "index_refresh_failed" ? state.committedHash?.slice(0, 8) || "" : "";
    needsRefresh = !state.revision;
    toast(t("projectGit.committed"));
  } catch (issue) {
    if (scopeEpoch === epoch) {
      error.value = issueMessage(issue);
      stale.value = !(issue && typeof issue === "object" && "status" in issue) || issue.status === 409;
      resetSelection();
    }
  } finally {
    if (scopeEpoch === epoch) activity.value = "";
  }
  if (scopeEpoch === epoch && needsRefresh) await refresh();
}
function selectedScope(path: string): ProjectGitScope {
  return stagedPaths.value.has(path) ? "staged" : "working";
}
function statusLabel(code: string) {
  switch (code) {
    case "?": return t("projectGit.untracked");
    case "A": return t("files.statusAdded");
    case "M": return t("files.statusModified");
    case "D": return t("files.statusDeleted");
    default: return code;
  }
}
</script>

<template>
  <section class="project-git" :aria-label="t('projectGit.tab')">
    <header class="summary">
      <div class="scope-line">
        <PgMenu :items="scopeMenu" :label="t('projectGit.changes')" @select="chooseScope">
          <template #trigger="{ props: trigger }">
            <button v-bind="trigger" type="button" class="scope-trigger" :disabled="reviewing || activity === 'commit'">
              {{ t(scopeLabels[scope]) }} <ChevronDown aria-hidden="true" />
            </button>
          </template>
        </PgMenu>
        <span v-if="totals && !reviewing" class="stat"><span>+{{ totals.added.toLocaleString(locale) }}</span><span>−{{ totals.removed.toLocaleString(locale) }}</span></span>
      </div>
      <PgIconButton :size="28" :label="t('files.refresh')" :disabled="!!activity || commitBusy" @click="reloadView"><Refresh /></PgIconButton>
    </header>
    <div class="repo-location" v-tip="t('projectGit.scopeHint')">
      <Folder aria-hidden="true" /><span class="folder-name">{{ state.folder === '.' ? t('projectGit.rootFolder') : state.folder }}</span>
      <code v-if="state.revision">{{ state.branch || t('projectGit.detached') }}</code>
    </div>
    <p v-if="error && scope !== 'commit'" class="issue" role="alert">{{ error }}</p>
    <p v-if="indexWarning" class="issue" role="alert">{{ t('projectGit.indexWarning', { hash: indexWarning }) }}</p>
    <details v-if="state.enabled && typeof state.ignoreDotDirectories === 'boolean'" class="git-policy">
      <summary>{{ t('projectGit.ignoreSettings') }}</summary>
      <label><input type="checkbox" :checked="state.ignoreDotDirectories" :disabled="!writable || !!activity || reviewing" @change="changeIgnoreDots" />{{ t('projectGit.ignoreDots') }}</label>
    </details>
    <details v-if="state.trackedSystemFiles?.length" class="git-policy paths">
      <summary>{{ t('projectGit.systemTracked', { count: state.trackedSystemFiles.length }) }}</summary>
      <p>{{ t('projectGit.trackedExplanation') }}</p>
      <ul><li v-for="path in state.trackedSystemFiles" :key="path"><code>{{ path }}</code></li></ul>
    </details>
    <details v-if="state.possibleLegacyUploads?.length" class="git-policy paths">
      <summary>{{ t('projectGit.unclassifiedUploads', { count: state.possibleLegacyUploads.length }) }}</summary>
      <p>{{ t('projectGit.unclassifiedExplanation') }}</p>
      <ul><li v-for="path in state.possibleLegacyUploads" :key="path"><code>{{ path }}</code></li></ul>
    </details>
    <p v-if="state.protectedTracked && !state.trackedSystemFiles?.length" class="hint">{{ t('projectGit.protectedHint') }}</p>
    <p v-if="stale && !error && scope !== 'commit'" class="hint" role="status">{{ t('projectGit.changed') }}</p>
    <p v-if="state.unavailable && scope !== 'commit'" class="hint">{{ t(state.unavailable === 'too_large' ? 'projectGit.reviewLimit' : 'projectGit.unsupportedHint') }}</p>
    <div v-else-if="scope !== 'commit' && !state.revision && !error" class="pending" role="status" :aria-label="t('common.loading')"><span v-for="n in 3" :key="n" aria-hidden="true" /></div>
    <template v-if="scope === 'commit' || (state.revision && !state.unavailable)">
      <section v-if="scope === 'commit' && !picked" class="history">
        <p v-if="historyError" class="issue" role="alert">{{ historyError }} <PgButton size="sm" @click="loadHistory">{{ t('projectGit.retry') }}</PgButton></p>
        <div v-else-if="commitBusy && !history.length" class="pending" role="status" :aria-label="t('common.loading')"><span v-for="n in 3" :key="n" aria-hidden="true" /></div>
        <p v-else-if="!history.length" class="empty">{{ t('projectGit.noHistory') }}</p>
        <ol v-else><li v-for="item in history" :key="item.hash">
          <button type="button" class="commit-row" @click="inspectCommit(item.hash)">
            <strong>{{ item.subject }}</strong>
            <span class="meta"><code>{{ item.hash.slice(0, 8) }}</code><span>{{ item.author }}</span><time :datetime="item.date">{{ formatMoment(Date.parse(item.date), locale) }}</time></span>
            <ChevronRight class="trail" aria-hidden="true" />
          </button>
        </li></ol>
      </section>
      <template v-else-if="!reviewing">
        <div v-if="commitEntry && scope === 'commit'" class="commit-heading">
          <PgIconButton :size="28" :label="t('projectGit.history')" @click="loadHistory"><ChevronLeft /></PgIconButton>
          <div><strong>{{ commitEntry.subject }}</strong><div class="meta"><code>{{ commitEntry.hash.slice(0,8) }}</code><span>{{ commitEntry.author }}</span></div></div>
        </div>
        <p v-if="historyError" class="issue" role="alert">{{ historyError }} <PgButton size="sm" @click="inspectCommit(picked)">{{ t('projectGit.retry') }}</PgButton></p>
        <div v-else-if="commitBusy" class="pending" role="status" :aria-label="t('common.loading')"><span v-for="n in 3" :key="n" aria-hidden="true" /></div>
        <template v-else>
          <p v-if="truncatedList" class="notice" role="status">{{ t(scope === 'commit' ? 'projectGit.historyLimit' : 'projectGit.truncatedFiles') }}</p>
          <p v-else-if="scope !== 'commit' && conflicts" class="notice">{{ t('projectGit.conflicts') }}</p>
          <p v-else-if="scope !== 'commit' && stagedPaths.size && writable" class="hint">{{ t('projectGit.stagedHint') }}</p>
          <p v-if="scope !== 'commit' && !state.head && scopedFiles.length && writable" class="hint">{{ t('projectGit.firstHint') }}</p>
          <p v-if="!scopedFiles.length" class="empty">{{ t('projectGit.cleanScope') }}</p>
          <div v-else class="changes-body">
            <div class="files-heading">
              <span>{{ t('projectGit.fileCount', {n: scopedFiles.length.toLocaleString(locale)}) }}</span>
              <span v-if="large" class="large-tag">{{ t('projectGit.large') }}</span>
              <div v-if="singleFile" class="pager">
                <PgIconButton :size="28" :label="t('projectGit.fileList')" @click="closeDiff"><List /></PgIconButton>
                <PgIconButton :size="28" :label="t('projectGit.previousFile')" :disabled="currentIndex <= 0" @click="stepFile(-1)"><ChevronLeft /></PgIconButton>
                <span aria-live="polite">{{ currentIndex + 1 }} / {{ scopedFiles.length }}</span>
                <PgIconButton :size="28" :label="t('projectGit.nextFile')" :disabled="currentIndex >= scopedFiles.length - 1" @click="stepFile(1)"><ChevronRight /></PgIconButton>
              </div>
            </div>
            <ul class="file-list">
              <li v-for="file in visible" :key="file.path" :class="{open: isOpen(file.path,scope)}">
                <div class="file-row">
                  <input v-if="scope !== 'commit' && writable && (scope !== 'working' || !stagedPaths.has(file.path))" type="checkbox" :checked="selected.includes(file.path)" :disabled="!maySelect || !!activity" :aria-label="t('projectGit.selectPath', {path:file.path})" @change="toggle(file.path)" />
                  <button class="file-toggle" type="button" :aria-label="file.path" :aria-expanded="isOpen(file.path,scope)" @click="openDiff(file.path,scope)">
                    <ChevronRight class="caret" :class="{turned:isOpen(file.path,scope)}" aria-hidden="true" />
                    <ReviewFileLabel :path="file.path" />
                    <span v-if="file.stats?.[scope]" class="stat"><span>+{{ file.stats[scope]!.added }}</span><span>−{{ file.stats[scope]!.removed }}</span></span>
                    <span class="status" v-tip="statusLabel(changeCode(file))" :aria-label="statusLabel(changeCode(file))">{{ changeCode(file) }}</span>
                  </button>
                </div>
                <ProjectGitPatch v-if="isOpen(file.path,scope)" :path="file.path" :detail="detail" :error="diffError" />
              </li>
            </ul>
          </div>
          <div v-if="scope !== 'commit' && writable && (scopedFiles.length || selected.length)" class="actions">
            <span>{{ t('projectGit.selection', {n:selected.length}) }}</span>
            <PgButton size="sm" :disabled="!maySelect || !selected.length || !!activity" @click="review">{{ t(state.head ? 'projectGit.review' : 'projectGit.initial') }}</PgButton>
          </div>
        </template>
      </template>
      <form v-else class="commit-form" @submit.prevent="commit">
        <h3>{{ t(state.head ? 'projectGit.review' : 'projectGit.initial') }}</h3>
        <p class="hint">{{ t('projectGit.localOnly') }}</p>
        <ul class="review-paths">
          <li v-for="path in selected" :key="path">
            <button type="button" class="file-toggle" :aria-expanded="isOpen(path,selectedScope(path))" @click="openDiff(path,selectedScope(path))">
              <ChevronRight class="caret" :class="{turned:isOpen(path,selectedScope(path))}" aria-hidden="true" />
              <ReviewFileLabel :path="path" /><span v-if="stagedPaths.has(path)" class="badge">{{ t('projectGit.staged') }}</span>
            </button>
            <ProjectGitPatch v-if="isOpen(path,selectedScope(path))" :path="path" :detail="detail" :error="diffError" />
          </li>
        </ul>
        <label>{{ t('projectGit.commitMessage') }}<textarea ref="messageField" v-model="message" rows="3" maxlength="4096" :disabled="activity === 'commit'" required /></label>
        <div class="actions">
          <PgButton size="sm" :disabled="!!activity" @click="reviewing = false; closeDiff()">{{ t('common.cancel') }}</PgButton>
          <PgButton type="submit" variant="solid" size="sm" :loading="activity === 'commit'" :disabled="!maySelect || !message.trim() || !!activity">{{ t('projectGit.commit') }}</PgButton>
        </div>
      </form>
    </template>
  </section>
</template>
<style scoped>
.project-git { min-width: 0; color: var(--el-text-color-primary); font-size: var(--pg-font-aux); }
h3, p, ul, ol { margin: 0; }
h3 { font-size: var(--pg-font-ui); }
ul, ol { list-style: none; padding: 0; }
.summary, .scope-line, .repo-location, .files-heading, .pager, .file-row, .file-toggle, .actions, .meta, .commit-heading { display: flex; align-items: center; min-width: 0; }
.summary { position: sticky; top: 0; z-index: 2; justify-content: space-between; gap: 4px; padding: 6px 9px; border-bottom: 1px solid var(--el-border-color-lighter); background: var(--el-bg-color); }
.scope-line { gap: 8px; flex-wrap: wrap; }
.scope-trigger { display: inline-flex; align-items: center; gap: 5px; min-height: 29px; padding: 3px 9px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-full); background: var(--el-fill-color-light); color: inherit; font: inherit; font-weight: 600; cursor: pointer; }
.scope-trigger:disabled { cursor: default; opacity: .65; }
.scope-trigger svg, .repo-location svg, .trail, .caret { flex: none; width: 14px; height: 14px; }
.repo-location { gap: 6px; padding: 8px 12px; color: var(--el-text-color-secondary); }
.folder-name, .repo-location code { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.repo-location code { max-width: 52%; padding-inline: 6px; border-inline-start: 1px solid var(--el-border-color); }
code, pre, .stat, .status { font-family: var(--el-font-family-mono, monospace); }
.hint, .empty, .notice, .issue { padding: 7px 12px; color: var(--el-text-color-secondary); line-height: 1.5; overflow-wrap: anywhere; }
.empty { padding-block: 18px; }
.issue { color: var(--pg-danger-text); }
.notice { margin: 2px 9px 7px; border-inline-start: 2px solid var(--el-color-warning); background: var(--el-fill-color-light); }
.files-heading { flex-wrap: wrap; gap: 5px 8px; padding: 5px 12px; min-height: 25px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); }
.large-tag, .badge { background: var(--el-fill-color); padding: 2px 6px; border-radius: var(--pg-radius-tag); font-size: var(--pg-font-note); }
.pager { margin-inline-start: auto; gap: 2px; font-variant-numeric: tabular-nums; }
.file-list > li, .history li { border-block-start: 1px solid var(--el-border-color-lighter); }
.file-row { padding-inline-start: 9px; }
.file-row:hover, .file-list > .open > .file-row, .commit-row:hover { background: var(--el-fill-color-light); }
.file-row input { flex: none; margin: 0 3px 0 0; accent-color: var(--el-color-primary); }
.file-toggle, .commit-row { color: inherit; text-align: start; font: inherit; background: transparent; border: 0; cursor: pointer; }
.file-toggle { flex: 1; gap: 5px; min-height: 35px; padding: 5px 10px 5px 0; }
.file-toggle :deep(.review-file-label) { flex: 1; }
.caret, .trail { color: var(--el-text-color-secondary); }
.turned { transform: rotate(90deg); }
.stat { display: inline-flex; align-items: center; gap: 4px; flex: none; white-space: nowrap; font-variant-numeric: tabular-nums; }
.stat span:first-child { color: var(--pg-success-text); }
.stat span:last-child { color: var(--pg-danger-text); }
.status { flex: none; text-align: center; width: 1.1em; font-size: var(--pg-font-note); color: var(--el-text-color-secondary); }
.actions { position: sticky; bottom: 0; z-index: 1; justify-content: space-between; flex-wrap: wrap; gap: 7px; border-block-start: 1px solid var(--el-border-color-lighter); padding: 8px 10px; background: var(--el-bg-color); color: var(--el-text-color-secondary); }
.commit-row { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: 3px 5px; width: 100%; padding: 9px 12px; }
.commit-row strong, .commit-heading strong { overflow-wrap: anywhere; }
.meta { flex-wrap: wrap; gap: 4px 8px; font-size: var(--pg-font-note); color: var(--el-text-color-secondary); }
.commit-row .meta { grid-column: 1; }
.trail { grid-column: 2; grid-row: 1 / 3; align-self: center; }
.commit-heading { gap: 4px; padding: 4px 8px; }
.commit-form { display: grid; gap: 10px; padding: 8px 12px; }
.commit-form .hint { padding: 0; }
.commit-form label { display: grid; gap: 5px; }
textarea { resize: vertical; box-sizing: border-box; width: 100%; padding: 7px; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-control); color: inherit; background: var(--el-bg-color); font: inherit; }
.review-paths { max-height: 50vh; overflow: auto; }
.review-paths .file-toggle { width: 100%; }
.pending { display: grid; gap: 9px; padding: 10px 12px; }
.pending span { height: 10px; width: 64%; background: var(--el-fill-color); border-radius: 4px; animation: var(--pg-skeleton); }
.pending span:nth-child(2) { width: 82%; }
.pending span:nth-child(3) { width: 48%; }
@media (prefers-reduced-motion: reduce) { .pending span { animation: none; } }
.project-git :is(button,input,textarea,pre):focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.git-policy { margin: 4px 12px; font-size: var(--pg-font-aux); color: var(--el-text-color-secondary); }
.git-policy summary { cursor: pointer; padding: 4px 0; }
.git-policy summary:hover, .git-policy[open] summary { color: var(--el-text-color-primary); }
.git-policy label { display: flex; align-items: center; gap: 6px; padding: 5px 0; }
.git-policy p { margin: 3px 0; }
.git-policy ul { max-height: 12rem; overflow: auto; margin: 5px 0; padding: 0; list-style: none; }
.git-policy li { padding: 3px 0; overflow-wrap: anywhere; }
</style>
