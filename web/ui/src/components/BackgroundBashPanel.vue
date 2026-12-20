<script setup lang="ts">
import { computed, nextTick, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import type { ShellJobRecord } from "@/api/types";
import { shellJobActive, validShellJobRecord } from "@/agent/shellTasks";
import { panelCommands } from "@/agent/taskCommands";
import { formatDuration } from "@/agent/timeText";
import { PgBreathingDot, PgEmpty, PgIconButton, vTip } from "@/components/base";
import { ChevronRight, Close, Delete, FitScreen, FullScreen, List, Refresh } from "@/components/icons/lineIcons";
import LinkButton from "./LinkButton.vue";
import BackgroundBashDetails from "./BackgroundBashDetails.vue";

const props = defineProps<{
  modelValue: boolean;
  sessionId: string | null;
  shellTasks: Record<string, ShellJobRecord>;
  focusCommand?: string;
  maximized?: boolean;
}>();
const emit = defineEmits<{
  "update:modelValue": [value: boolean];
  "update:maximized": [value: boolean];
  "shell-updated": [task: ShellJobRecord];
}>();
const { t, locale } = useI18n();
const panel = ref<HTMLElement | null>(null);
const uid = useId();
const loading = ref(false), loadFailed = ref(false);
const selected = ref("");
const cleared = ref(new Set<string>());
const collapsed = ref(new Set<Group>());
const now = ref(Date.now());
const refreshIndex = ref(0);
const commands = computed(() => props.sessionId ? panelCommands(props.shellTasks) : []);
const groupLabels = {
  active: "backgroundShell.filter_running",
  unsuccessful: "bashPanel.unsuccessful",
  completed: "backgroundShell.state_completed",
  stopped: "backgroundShell.state_cancelled",
};
type Group = keyof typeof groupLabels;
function groupOf(task: ShellJobRecord): Group {
  if (shellJobActive(task.status)) return "active";
  if (task.status === "completed") return "completed";
  return task.status === "cancelled" ? "stopped" : "unsuccessful";
}
const groups = computed(() => {
  const buckets: Record<Group, ShellJobRecord[]> = { active: [], unsuccessful: [], completed: [], stopped: [] };
  for (const task of commands.value) {
    if (!cleared.value.has(task.task_id)) buckets[groupOf(task)].push(task);
  }
  return (Object.keys(groupLabels) as Group[])
    .map(key => ({ key, label: groupLabels[key], tasks: buckets[key] }))
    .filter(group => group.tasks.length);
});
// Key all rows in one list. A finished process moves to a new group without
// remounting its open log, losing its byte offset, or cancelling a pending read.
type ListRow =
  | { key: string; group: Group; kind: "heading"; count: number }
  | { key: string; group: Group; kind: "task"; task: ShellJobRecord };
const rows = computed(() => groups.value.flatMap<ListRow>(group => [
  { key: "group-" + group.key, group: group.key, kind: "heading", count: group.tasks.length },
  ...group.tasks.map(task => ({ key: "task-" + task.task_id, group: group.key, kind: "task" as const, task })),
]));
const canClear = computed(() => groups.value.some(group => group.key !== "active"));
const hasCleared = computed(() => commands.value.some(task => cleared.value.has(task.task_id)));
function storageKey(sid: string) { return "pogo-bash-panel-cleared:" + sid; }
function loadCleared(sid: string | null) {
  try {
    const ids = sid && JSON.parse(localStorage.getItem(storageKey(sid)) || "[]");
    return new Set<string>(Array.isArray(ids) ? ids.filter((id: unknown) => typeof id === "string") : []);
  } catch { return new Set<string>(); }
}
function saveCleared(ids: Set<string>) {
  cleared.value = ids;
  if (!props.sessionId) return;
  try {
    const key = storageKey(props.sessionId);
    if (ids.size) localStorage.setItem(key, JSON.stringify([...ids]));
    else localStorage.removeItem(key);
  } catch { /* List controls still work when storage is unavailable. */ }
}
function clearFinished() {
  // Only ids on this screen. A process that finishes afterwards stays visible.
  const ids = new Set(commands.value.filter(task => !shellJobActive(task.status)).map(task => task.task_id));
  if (ids.has(selected.value)) selected.value = "";
  saveCleared(ids);
}
function toggleGroup(key: Group) {
  if (collapsed.value.has(key)) collapsed.value.delete(key);
  else collapsed.value.add(key);
}
function elapsed(task: ShellJobRecord) {
  const end = shellJobActive(task.status) ? now.value : task.ended_at;
  if (!end || end < task.started_at) return "";
  const seconds = Math.floor((end - task.started_at) / 1000);
  if (seconds >= 3600) return t("bashPanel.hoursMinutesSeconds", {
    h: Math.floor(seconds / 3600), m: Math.floor(seconds / 60) % 60, s: seconds % 60,
  });
  const duration = formatDuration(end - task.started_at, locale.value);
  return duration || "< " + formatDuration(1000, locale.value);
}

watch(() => [props.modelValue, props.sessionId] as const, ([, sid]) => {
  cleared.value = loadCleared(sid);
  selected.value = "";
  collapsed.value = new Set();
}, { immediate: true });
watch(() => [props.modelValue, props.sessionId, refreshIndex.value] as const, async ([visible, sid], _, onCleanup) => {
  loading.value = false;
  loadFailed.value = false;
  if (!visible || !sid) return;
  const request = new AbortController();
  onCleanup(() => request.abort());
  loading.value = true;
  try {
    const { tasks } = await api.shellTasks(sid, request.signal);
    if (request.signal.aborted) return;
    for (const task of tasks) if (validShellJobRecord(task) && task.background) emit("shell-updated", task);
  } catch {
    if (!request.signal.aborted) loadFailed.value = true;
  } finally {
    if (!request.signal.aborted) loading.value = false;
  }
}, { immediate: true });
watch(() => props.modelValue && groups.value.some(group => group.key === "active"), (active, _, onCleanup) => {
  if (!active) return;
  now.value = Date.now();
  const timer = setInterval(() => { now.value = Date.now(); }, 1000);
  onCleanup(() => clearInterval(timer));
}, { immediate: true });

watch(() => {
  const task = props.shellTasks[selected.value];
  return task ? groupOf(task) : undefined;
}, async (next, previous) => {
  if (!previous || !next || previous === next) return;
  collapsed.value.delete(next);
  const previousFocus = panel.value?.ownerDocument.activeElement;
  const row = panel.value?.querySelector<HTMLButtonElement>(`[data-command-id="${CSS.escape(selected.value)}"]`);
  if (!previousFocus || !(previousFocus instanceof HTMLElement) || !row?.parentElement?.contains(previousFocus)) return;
  await nextTick();
  const doc = row.ownerDocument;
  // Moving an existing DOM node can reset focus to the document. The Stop
  // button itself also disappears when the command finishes.
  if (doc.activeElement === doc.body) (previousFocus.isConnected ? previousFocus : row).focus({ preventScroll: true });
});

// The receipt in chat can point to a job that only arrives with the list request.
const requested = computed(() => props.modelValue && props.focusCommand
  ? commands.value.find(task => task.task_id === props.focusCommand)?.task_id : undefined);
watch(requested, async id => {
  if (!id) return;
  const task = props.shellTasks[id];
  if (!task) return;
  if (cleared.value.has(id)) { const ids = new Set(cleared.value); ids.delete(id); saveCleared(ids); }
  collapsed.value.delete(groupOf(task));
  selected.value = id;
  await nextTick();
  const row = panel.value?.querySelector<HTMLButtonElement>(`[data-command-id="${CSS.escape(id)}"]`);
  row?.focus({ preventScroll: true });
  row?.scrollIntoView({ block: "nearest" });
}, { immediate: true });
</script>

<template>
  <section v-if="modelValue" ref="panel" class="bash-panel" data-testid="background-bash-panel" :aria-label="t('bashPanel.title')" @keydown.esc.stop="emit('update:modelValue', false)">
    <header class="bar">
      <h2>{{ t('bashPanel.title') }}</h2>
      <PgIconButton :size="28" :label="t('bashPanel.clear')" :disabled="!canClear" data-testid="bash-clear" @click="clearFinished"><Delete /></PgIconButton>
      <PgIconButton :size="28" :label="t(maximized ? 'agentView.dock.restore' : 'agentView.dock.maximize')" :aria-pressed="!!maximized" data-testid="bash-maximize" @click="emit('update:maximized', !maximized)"><FitScreen v-if="maximized" /><FullScreen v-else /></PgIconButton>
      <PgIconButton :size="28" :label="t('common.close')" data-testid="bash-close" @click="emit('update:modelValue', false)"><Close /></PgIconButton>
    </header>
    <div class="bash-body">
      <div v-if="loadFailed" class="load-error" role="alert">
        {{ t('backgroundShell.loadFailed') }}
        <PgIconButton :label="t('backgroundShell.refresh')" @click="refreshIndex++"><Refresh /></PgIconButton>
      </div>
      <div v-if="!groups.length && !loadFailed && loading" class="empty" role="status"><PgBreathingDot :size="6" /><span>{{ t('backgroundShell.loading') }}</span></div>
      <PgEmpty v-else-if="!groups.length && !loadFailed && !hasCleared" flush class="bash-nothing" role="status" :level="3" :icon="List" :title="t('bashPanel.empty')" :body="t('bashPanel.hint')" />
      <ul v-if="rows.length" class="bash-list">
        <li v-for="row in rows" :key="row.key" v-show="row.kind === 'heading' || !collapsed.has(row.group)"
          :class="row.kind === 'heading' ? 'group' : ['task', { expanded: selected === row.task.task_id }]"
          :aria-describedby="row.kind === 'task' ? uid + row.group : undefined">
          <h3 v-if="row.kind === 'heading'" :id="uid + row.group" class="group-heading" :data-group="row.group">
            <button type="button" :aria-expanded="!collapsed.has(row.group)" @click="toggleGroup(row.group)">
              <ChevronRight class="chevron" :class="{ down: !collapsed.has(row.group) }" />
              {{ t(groupLabels[row.group]) }} <span class="count">{{ row.count }}</span>
            </button>
          </h3>
          <template v-else>
            <button type="button" class="row" :data-command-id="row.task.task_id" :aria-expanded="selected === row.task.task_id" @click="selected = selected === row.task.task_id ? '' : row.task.task_id">
              <ChevronRight class="chevron" :class="{ down: selected === row.task.task_id }" />
              <PgBreathingDot v-if="shellJobActive(row.task.status)" :size="6" :tone="row.task.status === 'queued' ? 'muted' : 'accent'" :label="t('backgroundShell.state_' + row.task.status)" />
              <span v-tip="row.task.description || row.task.command" class="label">{{ row.task.description || row.task.command }}</span>
              <span class="duration">{{ elapsed(row.task) }}</span>
            </button>
            <BackgroundBashDetails v-if="sessionId && selected === row.task.task_id" :key="sessionId" :session-id="sessionId" :task="row.task" @updated="emit('shell-updated', $event)" />
          </template>
        </li>
      </ul>
      <LinkButton v-if="hasCleared" class="restore" @click="saveCleared(new Set())">{{ t('bashPanel.showCleared') }}</LinkButton>
    </div>
  </section>
</template>

<style scoped>
.bash-panel {
  display: flex; flex-direction: column; height: 100%; min-height: 0; min-width: 0;
  background: var(--el-bg-color); color: var(--el-text-color-primary);
}
/* The head every right-side panel has (ui-details 41): 44 high, 12 from the left, 8 from the right,
   a hairline under it, 28-square buttons in the quiet ink until they are pointed at. */
.bar { display: flex; align-items: center; gap: 4px; flex: none; height: 44px; box-sizing: border-box; padding: 0 8px 0 12px; border-bottom: 1px solid var(--el-border-color-extra-light); }
.bar :deep(.pg-iconbtn:not(:hover, .is-active)) { color: var(--el-text-color-secondary); }
.bar h2 { flex: 1; min-width: 0; margin: 0; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 600; }
.bash-body { min-height: 0; overflow: auto; overscroll-behavior: contain; padding: 8px; }
.group:not(:first-child) { margin-block-start: 10px; }
.group-heading { margin: 0; }
.group-heading button, .row {
  display: flex; align-items: center; gap: 7px; box-sizing: border-box; width: 100%; padding: 7px 9px;
  border: 0; border-radius: var(--pg-radius-control); background: transparent; color: inherit;
  font: inherit; text-align: start; cursor: pointer;
}
.group-heading button { width: auto; min-height: 30px; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); font-weight: 500; }
.count, .duration { font-variant-numeric: tabular-nums; }
.bash-list { display: flex; flex-direction: column; gap: 2px; padding: 0; margin: 2px 0 0; list-style: none; }
.task { min-width: 0; border-radius: var(--pg-radius-control); }
.task.expanded { background: var(--el-fill-color-light); }
.group-heading button:hover, .row:hover, .row:focus-visible { background: var(--el-fill-color-light); }
.row { min-height: 38px; padding-inline-start: 12px; font-size: var(--pg-font-ui); }
.label { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.duration, .chevron { color: var(--el-text-color-secondary); }
.duration { flex: none; font-size: var(--pg-font-note); }
.chevron { width: 13px; height: 13px; flex: none; }
.chevron.down { transform: rotate(90deg); }
.empty, .load-error { padding: 16px 8px; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); }
/* The list keeps 8 from the panel's edge; the empty place is 16 from it, as in every panel. */
.bash-nothing { margin: 12px 8px 16px; }
.empty span + span { margin-inline-start: 8px; }
.load-error { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.restore { margin: 8px; }
button:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
@media (max-width: 600px) { .row, .group-heading button { min-height: 44px; } }
</style>
