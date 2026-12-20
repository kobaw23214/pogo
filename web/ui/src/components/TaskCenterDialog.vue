<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { ChevronLeft, Clock, Close } from "@/components/icons/lineIcons";
import { api } from "@/api/client";
import { taskCenterApi, type BackgroundTask, type BackgroundTaskRun, type TaskInbox } from "@/api/taskCenterApi";
import { isUnread, runFound, withOpened } from "@/agent/resultInbox";
import type { ModelInfo, ScheduleJob, ScheduleRunRecord, ScheduleRunsInfo } from "@/api/types";
import { isPendingTaskRun, runResultIdentity, taskCenterNeedsAttention } from "@/agent/taskCenterPresentation";
import { inputPartsBlocks } from "@/agent/orderedInput";
import { formatMoment, formatRelativeTime } from "@/agent/timeText";
import { jobTiming, latestRun, recentRuns, runAction, taskLine, type RunAction } from "@/agent/taskRows";
import { formatUpcoming, runLineWords, scheduleWords, taskLineWords } from "@/agent/taskWords";
import { PgBreathingDot, PgButton, PgIconButton, vTip } from "@/components/base";
import LinkButton from "./LinkButton.vue";
import PanelPills from "./PanelPills.vue";
import OrderedMessageContent from "./OrderedMessageContent.vue";
import TaskEditor, { type ScheduleAgentOption } from "./TaskEditor.vue";
import ConfirmDialog from "./ConfirmDialog.vue";
import DocUpdateDialog from "./DocUpdateDialog.vue";

const props = withDefaults(defineProps<{ modelValue: boolean; agentId?: string; agentName?: string; sessionId?: string | null; agents?: ScheduleAgentOption[]; models?: ModelInfo[]; initialResultSessionId?: string; isAdmin?: boolean; }>(), { agentId: "", agentName: "", sessionId: "", agents: () => [], models: () => [], initialResultSessionId: "", isAdmin: false });
const emit = defineEmits<{ "update:modelValue": [boolean]; attention: [boolean]; "open-task": [taskId: string, label: string, agentId: string, sessionId?: string]; "open-sentinel": [sentinelId: string, label: string, agentId: string, parentSessionId?: string]; saved: [job: ScheduleJob] }>();
const { t, locale } = useI18n();

type View = "tasks" | "runs";
type Page = "list" | "task" | "run" | "editor";
const tasks = ref<BackgroundTask[]>([]), runs = ref<BackgroundTaskRun[]>([]), jobs = ref(new Map<string, ScheduleJob>());
/** What of the results the account has not looked at yet (agent/resultInbox.ts); null until read, or when it cannot be. */
const inbox = ref<TaskInbox | null>(null);
const view = ref<View>("tasks"), page = ref<Page>("list");
const loading = ref(false), loaded = ref(false), loadError = ref(""), queueError = ref(""), actionError = ref(""), actionId = ref("");
const selectedTaskId = ref(""), selectedRunId = ref("");
const selectedSchedule = ref<ScheduleJob | null>(null), olderRuns = ref<ScheduleRunsInfo | null>(null), detailLoading = ref(false), detailError = ref("");
const editing = ref<ScheduleJob | null>(null), editorVersion = ref(0);
const editor = ref<InstanceType<typeof TaskEditor> | null>(null), confirm = ref<InstanceType<typeof ConfirmDialog> | null>(null);
const root = ref<HTMLElement | null>(null);
/** For the ids that tie a row's name to the line under it. */
const uid = useId();
const now = ref(Date.now());
let disposed = false, loadSequence = 0, detailSequence = 0, editorSequence = 0, resultSequence = 0;
let pollTimer: ReturnType<typeof setTimeout> | undefined, clockTimer: ReturnType<typeof setInterval> | undefined, loadAbort: AbortController | undefined;
/** The row a detail page was opened from, so Back returns focus to it. */
let returnTo = "";
/** An id inside a quoted attribute selector. */
const quoted = (value: string) => value.replace(/["\\]/g, "\\$&");
const taskRowSelector = (id: string) => `[data-task-id="${quoted(id)}"]`;

const context = () => JSON.stringify([props.agentId, props.sessionId]);
const belongs = (item: { agent_id: string; workflow_id?: string; source?: string }) => !!props.agentId && item.agent_id === props.agentId && !item.workflow_id && (item.source === "schedule" || item.source === "sentinel");
const editorOpen = computed(() => page.value === "editor");
const selectedTask = computed(() => tasks.value.find(task => task.id === selectedTaskId.value && belongs(task)) || null);
const selectedRun = computed(() => runs.value.find(run => run.id === selectedRunId.value && belongs(run)) || null);
const attention = computed(() => taskCenterNeedsAttention(tasks.value, runs.value) || !!queueError.value);
const orderedTasks = computed(() => [...tasks.value].sort((a, b) => Number(b.attention) - Number(a.attention) || Number(b.enabled) - Number(a.enabled) || a.title.localeCompare(b.title, locale.value)));
const runList = computed(() => recentRuns(runs.value));
const selectedTaskRuns = computed(() => runs.value.filter(run => run.task_id === selectedTask.value?.id).sort((a, b) => b.created_at - a.created_at));
const selectedInterruptedRun = computed(() => {
  const latest = selectedTask.value && latestRun(selectedTask.value.id, runs.value);
  return latest?.status === "interrupted" ? latest : null;
});
const selectedBlocks = computed(() => selectedSchedule.value ? inputPartsBlocks(selectedSchedule.value.parts?.length ? selectedSchedule.value.parts : [{ type: "text", text: selectedSchedule.value.prompt }]) : []);
const unreadRuns = computed(() => runs.value.filter(run => isUnread(run, inbox.value)));
const unreadIds = computed(() => new Set(unreadRuns.value.map(run => run.id)));
const unreadTasks = computed(() => new Set(unreadRuns.value.map(run => run.task_id)));
const pills = computed(() => [
  { value: "tasks" as const, label: t("tasks.automations"), count: loaded.value ? tasks.value.length : undefined },
  // The runs pill counts what is news: the results not looked at yet.
  { value: "runs" as const, label: t("tasks.tabRuns"), count: unreadRuns.value.length || undefined },
]);
// Keeping a document current (docs/work-report.md, phase seven): a task this
// panel makes, from the conversation on screen.
const docUpdateOpen = ref(false);
const notice = ref("");
function onDocUpdateCreated(_job: ScheduleJob, note: string) {
  notice.value = note;
  view.value = "tasks";
  void load(true);
}
/** The account's inbox; anything that stops it, even before a request, leaves the rows as they are. */
async function readInbox(signal: AbortSignal): Promise<TaskInbox> { return taskCenterApi.inbox(signal); }
/** A run was opened: it is no longer news, here and on the server. */
function markOpened(run: BackgroundTaskRun) {
  if (!inbox.value || !unreadIds.value.has(run.id)) return;
  inbox.value = withOpened(inbox.value, run.id);
  void taskCenterApi.inboxOpened(run.id).then(next => { if (!disposed) inbox.value = next; }, () => {});
}
/** All of the Agent's results were looked at. */
async function markAllRead() {
  if (!props.agentId || !unreadRuns.value.length) return;
  try { const next = await taskCenterApi.inboxSeen(props.agentId); if (!disposed) inbox.value = next; }
  catch (error) { if (!disposed) actionError.value = textError(error); }
}
const live = computed(() => runs.value.some(run => run.status === "running" && !run.waiting_human));

const textError = (value: unknown) => value instanceof Error ? value.message : String(value);
const jobOf = (task: BackgroundTask) => task.source === "schedule" ? jobs.value.get(task.source_id) ?? null : null;
const scheduleOf = (task: BackgroundTask) => { const timing = jobTiming(jobOf(task)); return timing ? scheduleWords(timing, locale.value) : ""; };
const lineOf = (task: BackgroundTask) => {
  const line = taskLineWords(taskLine(task, runs.value, jobOf(task)), scheduleOf(task), task.description, now.value, locale.value);
  return jobOf(task)?.continue_session_id ? { ...line, text: `${line.text} · ${t("tasks.inOriginalConversation")}` } : line;
};
const runLine = (run: BackgroundTaskRun) => runLineWords(run, now.value, locale.value);
/** A run's line in the run records, where a waiting run has its tag beside the line. */
const runRecordLine = (run: BackgroundTaskRun) => runLineWords(run, now.value, locale.value, runActionOf(run) === "confirm");
const runActionOf = (run: BackgroundTaskRun): RunAction => runAction(run, canOpenRunResult(run));
const editable = (task: BackgroundTask) => belongs(task) && task.source === "schedule" && task.executor === "agent" && task.can_manage && !task.running_count && !task.queued_count && !runs.value.some(run => run.task_id === task.id && isPendingTaskRun(run));
const canRunNow = (task: BackgroundTask) => editable(task) && latestRun(task.id, runs.value)?.status !== "interrupted" && !["expired", "unavailable", "blocked"].includes(task.state);
const canToggle = (task: BackgroundTask) => task.can_manage && (task.enabled || task.state !== "expired");
const date = (value: string | number | null | undefined) => {
  const ts = typeof value === "number" ? value : value ? Date.parse(value) : NaN;
  return Number.isFinite(ts) && !(typeof value === "string" && value.startsWith("0001-")) ? formatMoment(ts, locale.value) : "—";
};
function triggerText(run: BackgroundTaskRun) { return t(`tasks.${run.trigger === "manual" ? "triggerManual" : run.trigger === "retry" ? "triggerRetry" : run.trigger === "restart" ? "triggerRestart" : run.source === "sentinel" ? "triggerCondition" : "triggerSchedule"}`); }

function schedulePoll() {
  clearTimeout(pollTimer); if (disposed || !props.modelValue) return;
  pollTimer = setTimeout(async () => { await load(true); schedulePoll(); }, runs.value.some(isPendingTaskRun) ? 2500 : 12000);
}
// A running row counts its seconds; nothing ticks when nothing runs.
watch(() => props.modelValue && live.value, (ticking) => {
  clearInterval(clockTimer);
  if (ticking) clockTimer = setInterval(() => { now.value = Date.now(); }, 1000);
}, { immediate: true });

async function load(silent = false) {
  const ticket = ++loadSequence, origin = context(); loadAbort?.abort(); loadAbort = new AbortController();
  if (!props.agentId) { tasks.value = []; runs.value = []; loading.value = false; loadError.value = t("tasks.needsAgent"); return; }
  if (!silent) loading.value = true; loadError.value = "";
  try {
    const [result, schedules, seen] = await Promise.all([
      taskCenterApi.list(props.agentId, loadAbort.signal),
      // How often each task runs; the rows can do without it.
      api.scheduleJobs({ scope: "agent", agent_id: props.agentId }).catch(() => null),
      // What is news; the rows can do without that too.
      readInbox(loadAbort.signal).catch(() => null),
    ]);
    if (disposed || ticket !== loadSequence || origin !== context() || !props.modelValue) return;
    tasks.value = (result.tasks || []).filter(belongs); runs.value = (result.runs || []).filter(belongs); queueError.value = result.queue_error || "";
    if (schedules) jobs.value = new Map((schedules.jobs || []).filter(job => job.agent_id === props.agentId && !job.workflow_id).map(job => [job.id, job]));
    if (seen) inbox.value = seen;
    now.value = Date.now(); loaded.value = true;
    if (page.value === "task" && !selectedTask.value) page.value = "list";
    if (page.value === "run" && !selectedRun.value) page.value = "list";
    emit("attention", attention.value);
  } catch (error) { if (!disposed && ticket === loadSequence && origin === context() && props.modelValue && (error as Error)?.name !== "AbortError") loadError.value = textError(error); }
  finally { if (!disposed && ticket === loadSequence && origin === context()) loading.value = false; }
}
async function loadTaskDetail(task: BackgroundTask) {
  const ticket = ++detailSequence, origin = context(); selectedSchedule.value = null; olderRuns.value = null; detailError.value = "";
  if (!belongs(task) || task.source !== "schedule" || task.executor !== "agent") { detailLoading.value = false; return; }
  detailLoading.value = true;
  const current = () => !disposed && origin === context() && ticket === detailSequence && props.modelValue && selectedTaskId.value === task.id;
  try {
    const result = await api.scheduleJob(task.source_id); if (!current()) return;
    if (result.job.id !== task.source_id || result.job.agent_id !== props.agentId || result.job.workflow_id) { detailError.value = t("tasks.scopeChanged"); return; }
    selectedSchedule.value = result.job;
    try { const history = await api.scheduleRuns(task.source_id); if (current()) olderRuns.value = history; } catch (error) { if (current()) detailError.value = textError(error); }
  } catch (error) { if (current()) detailError.value = textError(error); }
  finally { if (current()) detailLoading.value = false; }
}

/** Moves focus to what a page opens on, or back to the row a page was opened from. */
async function focusPage(target: string) {
  await nextTick();
  root.value?.querySelector<HTMLElement>(target)?.focus({ preventScroll: false });
}
/** After an action, a button that is now off has dropped focus to the page:
 *  put it on the page's title so the keyboard stays in the panel. */
async function keepFocus() {
  await nextTick();
  if (typeof document === "undefined" || root.value?.contains(document.activeElement)) return;
  root.value?.querySelector<HTMLElement>(page.value === "list" ? ".tc-pills [aria-selected='true']" : ".tc-page-title")?.focus();
}
function openTask(task: BackgroundTask) {
  if (!belongs(task)) return;
  returnTo = `[data-task-id="${quoted(task.id)}"]`;
  selectedTaskId.value = task.id; actionError.value = ""; page.value = "task";
  void loadTaskDetail(task); void focusPage(".tc-page-title");
}
function openRun(run: BackgroundTaskRun, from = "") {
  if (!belongs(run)) return;
  markOpened(run);
  returnTo = from || `[data-run-id="${quoted(run.id)}"]`;
  selectedRunId.value = run.id; actionError.value = ""; page.value = "run";
  void focusPage(".tc-page-title");
}
function backToList() {
  const target = returnTo; actionError.value = "";
  page.value = "list";
  void focusPage(target || ".tc-pills [aria-selected='true']");
}
function switchView(next: View) { view.value = next; page.value = "list"; actionError.value = ""; returnTo = ""; }
function showRunTask(run: BackgroundTaskRun) { const task = tasks.value.find(item => item.id === run.task_id); if (task) { view.value = "tasks"; openTask(task); } }

async function confirmEditorLeave() { return !editorOpen.value || !editor.value || await editor.value.confirmLeave(); }
async function openEdit(task: BackgroundTask) {
  if (!editable(task) || actionId.value) return; const origin = context(), ticket = ++editorSequence;
  if (!await confirmEditorLeave() || disposed || origin !== context() || ticket !== editorSequence || !props.modelValue) return;
  actionId.value = task.id; actionError.value = "";
  try {
    const result = await api.scheduleJob(task.source_id);
    if (disposed || origin !== context() || ticket !== editorSequence || !props.modelValue) return;
    if (result.job.id !== task.source_id || result.job.agent_id !== props.agentId || result.job.workflow_id) { actionError.value = t("tasks.scopeChanged"); return; }
    returnTo = "[data-testid='task-edit']";
    editing.value = result.job; editorVersion.value++; page.value = "editor";
  } catch (error) { if (!disposed && origin === context()) actionError.value = textError(error); }
  finally { if (!disposed && origin === context()) actionId.value = ""; }
}
function closeEditor() {
  page.value = editing.value && selectedTask.value ? "task" : "list";
  editing.value = null;
  void focusPage(returnTo || ".tc-pills [aria-selected='true']");
}
async function saved(job: ScheduleJob) {
  if (disposed || !props.modelValue || job.agent_id !== props.agentId || job.workflow_id) return;
  emit("saved", job); view.value = "tasks"; selectedTaskId.value = `schedule:${job.id}`; editing.value = null;
  await load(true);
  if (selectedTask.value) { page.value = "task"; returnTo = `[data-task-id="${quoted(selectedTask.value.id)}"]`; await loadTaskDetail(selectedTask.value); void focusPage(".tc-page-title"); }
  else page.value = "list";
}
async function mutateTask(task: BackgroundTask, action: "pause" | "resume" | "run" | "remove") {
  if (disposed || !props.modelValue || !belongs(task) || !task.can_manage || actionId.value || action === "run" && !canRunNow(task) || action === "remove" && !editable(task) || action === "resume" && !canToggle(task)) return;
  const origin = context();
  if (action === "remove" && !await confirm.value?.ask({ title: t("tasks.removeTitle", { name: task.title }), body: t("tasks.removeBody"), confirmText: t("tasks.removeConfirm"), cancelText: t("tasks.cancel"), danger: true })) return;
  if (disposed || origin !== context() || !props.modelValue) return; actionId.value = task.id; actionError.value = "";
  try {
    if (action === "run") await api.scheduleRunNow(task.source_id); else if (action === "remove") await api.scheduleDeleteJob(task.source_id); else await taskCenterApi.setEnabled(task.source, task.source_id, action === "resume");
    if (disposed || origin !== context() || !props.modelValue) return;
    await load(true);
    if (action === "remove") { returnTo = ""; backToList(); }
    else void keepFocus();
    schedulePoll();
  } catch (error) { if (!disposed && origin === context()) actionError.value = textError(error); }
  finally { if (!disposed && origin === context()) actionId.value = ""; }
}
async function mutateRun(run: BackgroundTaskRun, action: "cancel" | "retry") {
  if (disposed || !props.modelValue || !belongs(run) || actionId.value || (action === "cancel" ? !run.can_cancel || run.cancel_requested : !run.can_retry)) return;
  const origin = context(), queued = run.status === "queued";
  const key = action === "retry" ? "retry" : queued ? "cancelQueued" : "stop";
  const approved = await confirm.value?.ask({ title: t(`tasks.${key}Title`), body: t(`tasks.${key}Body`), confirmText: t(`tasks.${key}Confirm`), cancelText: t("tasks.cancel"), danger: action === "cancel" });
  if (!approved || disposed || origin !== context() || !props.modelValue) return; actionId.value = run.id; actionError.value = "";
  try { if (action === "cancel") await taskCenterApi.cancel(run.id, run.revision); else await taskCenterApi.retry(run.id, run.revision); if (!disposed && origin === context() && props.modelValue) { await load(true); schedulePoll(); void keepFocus(); } }
  catch (error) { if (!disposed && origin === context()) actionError.value = textError(error); }
  finally { if (!disposed && origin === context()) actionId.value = ""; }
}
/** The retry on a task's row: the run that did not go through, again. */
function retryLatest(task: BackgroundTask) { const run = latestRun(task.id, runs.value); if (run) void mutateRun(run, "retry"); }
function sentinelIdentity(item: BackgroundTask | BackgroundTaskRun): string | null {
  if (!belongs(item) || item.source !== "sentinel") return null;
  const id = item.source_id || item.sentinel_id || "";
  if (typeof id !== "string" || !/^[a-zA-Z0-9_-]{1,160}$/.test(id) || item.sentinel_id && item.sentinel_id !== id) return null;
  return id;
}
function canOpenRunResult(run: BackgroundTaskRun): boolean {
  return !disposed && props.modelValue && belongs(run) && (run.source === "sentinel" ? !!sentinelIdentity(run) : !!runResultIdentity(run));
}
function canOpenTaskResult(task: BackgroundTask): boolean {
  if (disposed || !props.modelValue || !belongs(task)) return false;
  return task.source === "sentinel" ? !!sentinelIdentity(task) : !!(task.result_url || selectedSchedule.value?.session_id || selectedTaskRuns.value.some(canOpenRunResult));
}
function openRunResult(run: BackgroundTaskRun) {
  if (disposed || !props.modelValue || !belongs(run)) return;
  markOpened(run);
  if (run.source === "sentinel") {
    const id = sentinelIdentity(run); if (!id) return;
    const task = tasks.value.find(item => belongs(item) && item.source === "sentinel" && sentinelIdentity(item) === id);
    emit("open-sentinel", id, run.title, run.agent_id, run.parent_session_id || task?.parent_session_id);
    return;
  }
  const result = runResultIdentity(run); if (!result) return;
  void openSessionResult(result.id, run.title, result.agentId, run.task_id);
}
/** The live run of a task, for "看进度" and "去确认" on its row. */
function openTaskRun(task: BackgroundTask) {
  const run = runs.value.filter(item => item.task_id === task.id && isPendingTaskRun(item)).sort((a, b) => b.created_at - a.created_at)[0];
  if (run && canOpenRunResult(run)) openRunResult(run); else openTaskResult(task);
}
function openTaskResult(task: BackgroundTask) {
  if (disposed || !props.modelValue || !belongs(task)) return;
  if (task.source === "sentinel") {
    const id = sentinelIdentity(task); if (id) emit("open-sentinel", id, task.title, task.agent_id, task.parent_session_id);
    return;
  }
  const recent = selectedTaskRuns.value.find(canOpenRunResult) ?? runs.value.filter(run => run.task_id === task.id).sort((a, b) => b.created_at - a.created_at).find(canOpenRunResult);
  if (recent) { openRunResult(recent); return; }
  const job = jobOf(task);
  const result = runResultIdentity({ agent_id: task.agent_id, workflow_id: task.workflow_id, result_url: task.result_url, session_id: selectedSchedule.value?.id === task.source_id ? selectedSchedule.value.session_id : job?.running_session_id || job?.session_id });
  if (result) void openSessionResult(result.id, task.title, result.agentId, task.id);
}
function openOlderResult(run: ScheduleRunRecord) { if (selectedTask.value && belongs(selectedTask.value) && run.session_id) void openSessionResult(run.session_id, selectedTask.value.title, props.agentId, selectedTask.value.id); }
async function openSessionResult(id: string, title: string, agentId: string, taskId?: string) {
  if (disposed || !props.modelValue || !props.agentId || agentId !== props.agentId || !/^[A-Za-z0-9_-]{1,160}$/.test(id)) return;
  const origin = context(), ticket = ++resultSequence;
  const validTask = (value: unknown): value is string => typeof value === "string" && /^schedule:[A-Za-z0-9][A-Za-z0-9._-]{0,39}$/.test(value);
  if (validTask(taskId)) { emit("open-task", taskId, title, agentId, id); return; }
  // A legacy result-only deep link carries no task id. Recover it from the
  // authenticated host response instead of inferring it from a title or URL.
  try {
    const result = await api.session(id);
    if (disposed || !props.modelValue || origin !== context() || ticket !== resultSequence) return;
    const identity = result.background_task;
    if (result.session_id !== id || !identity || identity.source !== "schedule" || identity.agent_id !== props.agentId ||
        !validTask(identity.task_id) || identity.task_id !== `schedule:${identity.source_id}`) { actionError.value = t("tasks.scopeChanged"); return; }
    emit("open-task", identity.task_id, title, agentId, id);
  } catch { if (!disposed && props.modelValue && origin === context() && ticket === resultSequence) actionError.value = t("taskSessionResult.unavailable"); }
}
async function close() { const origin = context(); if (!await confirmEditorLeave() || disposed || origin !== context()) return; page.value = "list"; emit("update:modelValue", false); }
function onKey(event: KeyboardEvent) {
  // Esc steps back a page; the list's Esc is the dock's.
  if (event.key !== "Escape" || event.defaultPrevented || page.value === "list" || page.value === "editor") return;
  event.preventDefault(); event.stopPropagation(); backToList();
}

watch(() => [props.modelValue, props.agentId, props.sessionId] as const, ([open]) => {
  loadSequence++; detailSequence++; editorSequence++; resultSequence++; clearTimeout(pollTimer); loadAbort?.abort();
  tasks.value = []; runs.value = []; jobs.value = new Map(); loaded.value = false; selectedTaskId.value = ""; selectedRunId.value = ""; selectedSchedule.value = null; olderRuns.value = null;
  loading.value = false; detailLoading.value = false; loadError.value = ""; queueError.value = ""; actionError.value = ""; actionId.value = ""; page.value = "list";
  editing.value = null;
  if (open && props.initialResultSessionId) void openSessionResult(props.initialResultSessionId, "", props.agentId);
  if (open) void load().then(schedulePoll);
}, { immediate: true });
watch(() => props.initialResultSessionId, id => {
  if (!props.modelValue || disposed) return;
  if (id) void openSessionResult(id, "", props.agentId);
});
onBeforeUnmount(() => { disposed = true; loadSequence++; detailSequence++; editorSequence++; resultSequence++; loadAbort?.abort(); clearTimeout(pollTimer); clearInterval(clockTimer); });
</script>

<template>
  <section v-show="modelValue" ref="root" class="task-center-sheet" data-testid="task-center" :aria-label="t('tasks.automations')" @keydown="onKey">
    <!-- The editor is a page of its own, with its own top bar. -->
    <TaskEditor
      v-if="editorOpen && editing"
      :key="editorVersion"
      ref="editor"
      :item="editing"
      :agent-id="agentId"
      :agent-name="agentName"
      :session-id="sessionId"
      :agents="agents"
      :models="models"
      @saved="saved"
      @close="closeEditor"
      @dismiss="close"
    />

    <template v-else>
      <header class="tc-bar">
        <template v-if="page === 'list'">
          <PanelPills id="tasks" v-model="view" class="tc-pills" :pills="pills" :label="t('tasks.tabsLabel')" @update:model-value="switchView" />
          <span class="tc-bar-gap" />
          <PgButton v-tip="sessionId ? undefined : t('tasks.docUpdateNeedsConversation')" size="sm" variant="outline" :disabled="!sessionId" data-testid="doc-update-open" @click="docUpdateOpen = true">{{ t("tasks.docUpdateOpen") }}</PgButton>
        </template>
        <template v-else>
          <PgIconButton :size="28" :label="t('tasks.back')" data-testid="task-back" @click="backToList"><ChevronLeft /></PgIconButton>
          <span class="tc-bar-title">{{ page === 'task' ? selectedTask?.title : t('tasks.oneRun') }}</span>
        </template>
        <PgIconButton :size="28" :label="t('tasks.close')" data-testid="task-close" @click="close"><Close /></PgIconButton>
      </header>

      <div v-if="loadError || queueError" class="tc-banner" role="alert">
        <span>{{ loadError ? t('tasks.loadFailed', { reason: loadError }) : t('tasks.queueFailed', { reason: queueError }) }}</span>
        <LinkButton danger @click="load()">{{ t('tasks.retryLoad') }}</LinkButton>
      </div>
      <p v-if="actionError" class="tc-banner" role="alert">{{ actionError }}</p>
      <p v-else-if="notice && page === 'list'" class="tc-notice" role="status" data-testid="doc-update-notice">{{ notice }}</p>
      <!-- ── the list of tasks ── -->
      <div v-if="page === 'list' && view === 'tasks'" id="tasks-panel-tasks" class="tc-scroll" role="tabpanel" aria-labelledby="tasks-tab-tasks">
        <div v-if="loading && !loaded" class="tc-skeleton" role="status" :aria-label="t('tasks.loading')">
          <div v-for="n in 3" :key="n" class="tc-skeleton-row"><span /><span /></div>
        </div>
        <div v-else-if="loaded && !tasks.length" class="tc-empty" data-testid="task-empty">
          <span class="tc-empty-sign" aria-hidden="true"><Clock /></span>
          <h2>{{ t('tasks.automationsEmpty') }}</h2>
          <p>{{ t('tasks.emptyBody') }}</p>
        </div>
        <ul v-else class="tc-rows" data-testid="task-list">
          <li v-for="task in orderedTasks" :key="task.id" class="tc-row tc-task" :class="{ 'is-off': !task.enabled }">
            <!-- The name is the row's way in, stretched over the row; what can
                 be done about the second line sits right after its words. -->
            <div class="tc-row-text">
              <span class="tc-row-name">
                <button type="button" class="tc-row-main" :data-task-id="task.id" :aria-describedby="`${uid}-task-${task.id}`" @click="openTask(task)"><span class="tc-name-text">{{ task.title }}</span></button>
                <span v-if="unreadTasks.has(task.id)" class="tc-unread" role="img" :aria-label="t('tasks.unreadLabel')" data-testid="task-unread" />
                <span v-if="task.trigger === 'condition'" class="tc-tag">{{ t('tasks.listenTag') }}</span>
              </span>
              <span class="tc-row-line" :class="`is-${lineOf(task).tone}`">
                <PgBreathingDot v-if="lineOf(task).tone === 'live'" :size="8" />
                <span :id="`${uid}-task-${task.id}`" class="tc-line-text">{{ lineOf(task).text }}</span>
                <LinkButton v-if="lineOf(task).action === 'progress' || lineOf(task).action === 'confirm'" class="tc-row-act" @click="openTaskRun(task)">{{ t(lineOf(task).action === 'confirm' ? 'tasks.actConfirm' : 'tasks.actProgress') }}</LinkButton>
                <LinkButton v-else-if="lineOf(task).action === 'retry'" class="tc-row-act" :disabled="!!actionId" @click="retryLatest(task)">{{ t('tasks.actRetry') }}</LinkButton>
              </span>
            </div>
            <el-switch
              class="tc-switch"
              :model-value="task.enabled"
              :disabled="!canToggle(task) || !!actionId"
              :aria-label="t('tasks.enable', { name: task.title })"
              :data-testid="`task-toggle-${task.id}`"
              @change="mutateTask(task, task.enabled ? 'pause' : 'resume')"
            />
          </li>
        </ul>
      </div>

      <!-- ── the run records ── -->
      <div v-else-if="page === 'list' && view === 'runs'" id="tasks-panel-runs" class="tc-scroll" role="tabpanel" aria-labelledby="tasks-tab-runs">
        <div v-if="loading && !loaded" class="tc-skeleton" role="status" :aria-label="t('tasks.loading')">
          <div v-for="n in 3" :key="n" class="tc-skeleton-row"><span /><span /></div>
        </div>
        <div v-else-if="loaded && !runs.length" class="tc-empty is-small">
          <h2>{{ t('tasks.emptyRunsTitle') }}</h2>
          <p>{{ t('tasks.emptyRunsBody') }}</p>
        </div>
        <template v-else>
          <!-- What is news (agent/resultInbox.ts): a dot and a heavier name until it is opened. -->
          <div v-if="unreadRuns.length" class="tc-runs-head">
            <LinkButton data-testid="task-mark-all-read" @click="markAllRead">{{ t('tasks.markAllRead') }}</LinkButton>
          </div>
          <ul class="tc-rows" data-testid="task-run-list">
            <li v-for="run in runList.shown" :key="run.id" class="tc-row tc-run" :class="{ 'is-unread': unreadIds.has(run.id) }" :data-unread="unreadIds.has(run.id) || undefined">
              <div class="tc-row-text">
                <span class="tc-row-name">
                  <span v-if="unreadIds.has(run.id)" class="tc-unread" role="img" :aria-label="t('tasks.unreadLabel')" />
                  <button v-tip="date(run.started_at ?? run.created_at)" type="button" class="tc-row-main" :data-run-id="run.id" :aria-describedby="`${uid}-run-${run.id}`" @click="openRun(run)"><span class="tc-name-text">{{ run.title }}</span></button>
                  <span v-if="runFound(run)" class="tc-tag is-found" data-testid="task-run-found">{{ t('tasks.found') }}</span>
                </span>
                <span class="tc-row-line" :class="`is-${runRecordLine(run).tone}`">
                  <PgBreathingDot v-if="runRecordLine(run).tone === 'live'" :size="8" />
                  <span :id="`${uid}-run-${run.id}`" class="tc-line-text">{{ runRecordLine(run).text }}</span>
                </span>
              </div>
              <button v-if="runActionOf(run) === 'confirm'" type="button" class="tc-chip is-waiting" @click="openRunResult(run)">{{ t('tasks.waiting') }}</button>
              <PgButton v-else-if="runActionOf(run) === 'retry'" size="sm" class="tc-row-act" :disabled="!!actionId" @click="mutateRun(run, 'retry')">{{ t('tasks.actRetry') }}</PgButton>
              <LinkButton v-else-if="runActionOf(run) === 'progress'" class="tc-row-act" accent @click="openRunResult(run)">{{ t('tasks.actProgress') }}</LinkButton>
              <LinkButton v-else-if="runActionOf(run) === 'open'" class="tc-row-act" accent @click="openRunResult(run)">{{ t('tasks.actOpen') }}</LinkButton>
            </li>
          </ul>
          <p v-if="runList.hidden" class="tc-foot">{{ t('tasks.runsLimit', { n: runList.shown.length }) }}</p>
        </template>
      </div>

      <!-- ── one task ── -->
      <div v-else-if="page === 'task' && selectedTask" class="tc-scroll tc-page" data-testid="task-detail">
        <h2 class="tc-page-title" tabindex="-1">{{ selectedTask.title }}</h2>
        <p class="tc-row-line tc-page-line" :class="`is-${lineOf(selectedTask).tone}`">
          <PgBreathingDot v-if="lineOf(selectedTask).tone === 'live'" :size="6" />
          <span>{{ lineOf(selectedTask).text }}</span>
        </p>
        <div class="tc-actions">
          <PgButton v-if="selectedTask.source === 'schedule' && selectedTask.executor === 'agent'" variant="solid" :disabled="!!actionId || !canRunNow(selectedTask)" data-testid="task-run-now" @click="mutateTask(selectedTask, 'run')">{{ t('tasks.runNow') }}</PgButton>
          <PgButton v-if="selectedTask.source === 'schedule'" :disabled="!editable(selectedTask) || !!actionId" data-testid="task-edit" @click="openEdit(selectedTask)">{{ t('tasks.edit') }}</PgButton>
          <PgButton :disabled="!!actionId || !canToggle(selectedTask)" data-testid="task-toggle" @click="mutateTask(selectedTask, selectedTask.enabled ? 'pause' : 'resume')">{{ t(selectedTask.enabled ? 'tasks.pause' : 'tasks.resume') }}</PgButton>
          <LinkButton v-if="canOpenTaskResult(selectedTask)" data-testid="task-open-result" @click="openTaskResult(selectedTask)">{{ t(selectedTask.source === 'sentinel' ? 'tasks.sentinelSession' : 'tasks.actOpen') }}</LinkButton>
        </div>
        <p v-if="selectedInterruptedRun" class="tc-note is-warning" data-testid="task-review-note">
          {{ t('tasks.interruptedHint') }}
          <LinkButton data-testid="task-review-last-run" @click="openRun(selectedInterruptedRun, `[data-testid='task-review-last-run']`)">{{ t('tasks.reviewLast') }}</LinkButton>
        </p>
        <p v-else-if="selectedTask.source === 'schedule' && !editable(selectedTask)" class="tc-note">{{ t('tasks.busyHint') }}</p>
        <p v-if="detailError" class="tc-note is-danger" role="alert">{{ detailError }} <LinkButton danger @click="loadTaskDetail(selectedTask)">{{ t('tasks.retryLoad') }}</LinkButton></p>

        <section class="tc-section">
          <h3>{{ t('tasks.what') }}</h3>
          <div v-if="selectedSchedule" class="tc-prose"><OrderedMessageContent :blocks="selectedBlocks" :parse-skill="false" /></div>
          <p v-else-if="detailLoading" class="tc-muted">{{ t('tasks.loading') }}</p>
          <p v-else class="tc-prose">{{ selectedTask.description || '—' }}</p>
        </section>
        <dl class="tc-facts">
          <div><dt>{{ t('tasks.when') }}</dt><dd>{{ scheduleOf(selectedTask) || (selectedTask.trigger === 'condition' ? (selectedTask.description || t('tasks.whenConditionMet')) : '—') }}</dd></div>
          <div v-if="selectedTask.trigger === 'time'"><dt>{{ t('tasks.nextRun') }}</dt><dd>{{ selectedTask.next_run ? formatUpcoming(Date.parse(selectedTask.next_run), now, locale) : t('tasks.noNext') }}</dd></div>
          <div data-testid="task-expires-at"><dt>{{ t('tasks.expires') }}</dt><dd>{{ selectedTask.expires_at ? date(selectedTask.expires_at) : t('tasks.neverExpires') }}</dd></div>
        </dl>
        <section class="tc-section">
          <h3>{{ t('tasks.recentRuns') }}</h3>
          <p v-if="!selectedTaskRuns.length" class="tc-muted">{{ t('tasks.noRuns') }}</p>
          <ul v-else class="tc-rows is-inset">
            <li v-for="run in selectedTaskRuns.slice(0, 10)" :key="run.id" class="tc-row tc-run">
              <button type="button" class="tc-row-main" :data-run-id="run.id" @click="openRun(run, taskRowSelector(selectedTask.id))">
                <span class="tc-row-line" :class="`is-${runLine(run).tone}`"><PgBreathingDot v-if="runLine(run).tone === 'live'" :size="6" /><span class="tc-line-text">{{ runLine(run).text }}</span></span>
              </button>
            </li>
          </ul>
        </section>
        <details v-if="selectedTask.source === 'schedule' && olderRuns?.runs.length" class="tc-more">
          <summary>{{ t('tasks.olderRuns') }}</summary>
          <p class="tc-muted">{{ t('tasks.olderRunsHint') }}</p>
          <div v-for="(run, index) in olderRuns.runs" :key="`${run.ts}-${index}`" class="tc-old">
            <span>{{ formatRelativeTime(Date.parse(run.ts), now, locale) }}</span>
            <LinkButton v-if="run.session_id" @click="openOlderResult(run)">{{ t('tasks.actOpen') }}</LinkButton>
            <p v-if="run.summary || run.error">{{ run.summary || run.error }}</p>
          </div>
        </details>
        <details class="tc-more"><summary>{{ t('tasks.details') }}</summary><p class="tc-muted">{{ t('tasks.taskId', { id: selectedTask.id }) }}</p></details>
        <div v-if="selectedTask.source === 'schedule' && selectedTask.can_manage" class="tc-danger-row">
          <PgButton danger variant="text" :disabled="!!actionId || !editable(selectedTask)" @click="mutateTask(selectedTask, 'remove')">{{ t('tasks.remove') }}</PgButton>
        </div>
      </div>

      <!-- ── one run ── -->
      <div v-else-if="page === 'run' && selectedRun" class="tc-scroll tc-page" data-testid="run-detail">
        <h2 class="tc-page-title" tabindex="-1">{{ selectedRun.title }}</h2>
        <p class="tc-row-line tc-page-line" :class="`is-${runLine(selectedRun).tone}`">
          <PgBreathingDot v-if="runLine(selectedRun).tone === 'live'" :size="6" />
          <span>{{ runLine(selectedRun).text }}</span>
        </p>
        <p class="tc-muted">{{ triggerText(selectedRun) }}<template v-if="selectedRun.attempt > 1"> · {{ t('tasks.attempt', { n: selectedRun.attempt }) }}</template></p>
        <div class="tc-actions">
          <PgButton v-if="canOpenRunResult(selectedRun)" variant="solid" data-testid="run-open-result" @click="openRunResult(selectedRun)">{{ t(selectedRun.waiting_human ? 'tasks.actConfirm' : isPendingTaskRun(selectedRun) ? 'tasks.actProgress' : 'tasks.actOpen') }}</PgButton>
          <PgButton v-if="selectedRun.can_cancel" danger :disabled="!!actionId || selectedRun.cancel_requested" data-testid="task-cancel-run" @click="mutateRun(selectedRun, 'cancel')">{{ t(selectedRun.status === 'queued' ? 'tasks.cancelQueued' : 'tasks.stop') }}</PgButton>
          <PgButton v-if="selectedRun.can_retry" :disabled="!!actionId" data-testid="task-retry-run" @click="mutateRun(selectedRun, 'retry')">{{ t('tasks.actRetry') }}</PgButton>
          <LinkButton data-testid="run-task" @click="showRunTask(selectedRun)">{{ t('tasks.openTask') }}</LinkButton>
        </div>
        <p v-if="selectedRun.waiting_human" class="tc-note is-warning">{{ t('tasks.confirmHint') }}</p>
        <p v-if="selectedRun.cancel_requested && selectedRun.status === 'running'" class="tc-note" role="status">{{ t('tasks.stoppingHint') }}</p>
        <dl class="tc-facts">
          <div><dt>{{ t('tasks.queuedAt') }}</dt><dd>{{ date(selectedRun.created_at) }}</dd></div>
          <div v-if="selectedRun.started_at"><dt>{{ t('tasks.startedAt') }}</dt><dd>{{ date(selectedRun.started_at) }}</dd></div>
          <div v-if="selectedRun.finished_at"><dt>{{ t('tasks.finishedAt') }}</dt><dd>{{ date(selectedRun.finished_at) }}</dd></div>
        </dl>
        <section class="tc-section">
          <h3>{{ t('tasks.result') }}</h3>
          <p v-if="selectedRun.error" class="tc-prose is-danger">{{ selectedRun.error }}</p>
          <p class="tc-prose">{{ selectedRun.summary || t(isPendingTaskRun(selectedRun) ? 'tasks.pendingResult' : 'tasks.noResult') }}</p>
        </section>
        <details class="tc-more"><summary>{{ t('tasks.details') }}</summary><p class="tc-muted">{{ t('tasks.runId', { id: selectedRun.id }) }}</p><p v-if="selectedRun.end_reason" class="tc-muted">{{ selectedRun.end_reason }}</p></details>
      </div>
    </template>
  </section>
  <ConfirmDialog ref="confirm" />
  <DocUpdateDialog v-model="docUpdateOpen" :agent-id="agentId" :session-id="sessionId || ''" @created="onDocUpdateCreated" />
</template>

<style scoped>
.task-center-sheet {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-width: 0;
  min-height: 0;
  overflow: hidden;
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
}

/* The panel's top bar, 44 high (ui-details 25): pills on the left, the one
   action and the way out on the right. */
.tc-bar {
  flex: none;
  display: flex;
  align-items: center;
  gap: 4px;
  height: 44px;
  padding: 0 8px 0 12px;
  border-bottom: 1px solid var(--el-border-color-extra-light);
}
.tc-bar-gap { flex: 1 1 auto; }
/* The bar's own sizes (board 40): a 14 plus four from its word, and the two
   icon buttons in the quiet ink until they are pointed at. */
.tc-bar :deep(.pg-btn) { gap: 4px; }
.tc-bar :deep(.pg-btn__icon) { font-size: 0.875rem; }
.tc-bar :deep(.pg-iconbtn:not(:hover)) { color: var(--el-text-color-secondary); }
.tc-bar-title {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  font-weight: 500;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.tc-notice {
  margin: 0;
  padding: 8px 16px;
  background: var(--el-color-primary-light-9);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.tc-banner {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 0;
  padding: 8px 16px;
  background: var(--el-color-danger-light-9);
  color: var(--pg-danger-text);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  overflow-wrap: anywhere;
}

.tc-scroll {
  flex: 1 1 auto;
  min-height: 0;
  overflow: auto;
  overscroll-behavior: contain;
}

/* ── rows: a task 64 high, a run 56, a hairline between two ── */
.tc-rows {
  margin: 0;
  padding: 0;
  list-style: none;
}
.tc-row {
  position: relative;
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 64px;
  padding: 0 16px;
}
.tc-row + .tc-row { border-top: 1px solid var(--el-border-color-extra-light); }
.tc-row.tc-run { min-height: 56px; }
.tc-row:hover { background: var(--el-fill-color-lighter); }
.tc-row-text {
  flex: 1 1 auto;
  display: flex;
  flex-direction: column;
  min-width: 0;
}
.tc-row-name {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  font-weight: 500;
}
.tc-run .tc-row-name { font-weight: 400; }
/* The name is the row's one way in; it is stretched over the whole row (as an
   Agent's card stretches its name), so the link in the second line and the
   switch stay controls of their own, above it. */
.tc-row-main {
  min-width: 0;
  overflow: hidden;
  padding: 0;
  border: 0;
  background: none;
  color: inherit;
  font: inherit;
  text-align: left;
  text-overflow: ellipsis;
  white-space: nowrap;
  cursor: pointer;
}
.tc-row-main::after { content: ""; position: absolute; inset: 0; }
.tc-row-main:focus-visible { outline: 0; }
.tc-row:has(.tc-row-main:focus-visible) { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.tc-name-text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.tc-row.is-off .tc-row-main { color: var(--el-text-color-secondary); }
/* A result not looked at yet: a dot in the primary color, and the run's name
   at the weight a task's has. */
.tc-unread {
  flex: none;
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--el-color-primary);
}
.tc-run.is-unread .tc-row-name { font-weight: 500; }
.tc-runs-head {
  display: flex;
  justify-content: flex-end;
  padding: 4px 16px 0;
}
.tc-tag.is-found {
  background: var(--el-color-primary-light-9);
  color: var(--pg-accent-text);
}
.tc-tag {
  flex: none;
  padding: 1px 6px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  font-weight: 400;
  line-height: var(--pg-line-note);
}
.tc-row-line {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
.tc-row-line.is-live { color: var(--pg-accent-text); }
.tc-row-line.is-danger { color: var(--pg-danger-text); }
.tc-row-line.is-warning { color: var(--pg-warning-text); }
.tc-line-text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
/* What is on a row besides its name sits above the stretched name. */
.tc-row-act, .tc-switch, .tc-chip { position: relative; z-index: 1; flex: none; }
/* In the second line the action is part of the sentence: the line's size, the
   regular ink, six more than the line's own gap after the words. */
.tc-row-line .tc-row-act {
  height: var(--pg-line-note);
  margin-left: 6px;
  padding: 0;
  font-size: inherit;
  line-height: inherit;
}
.tc-chip {
  padding: 1px 6px;
  border: 0;
  border-radius: var(--pg-radius-tag);
  font: inherit;
  font-size: var(--pg-font-note);
  font-weight: 500;
  line-height: var(--pg-line-note);
  cursor: pointer;
}
.tc-chip.is-waiting {
  background: var(--pg-accent-wash);
  color: var(--pg-accent-text);
}
.tc-chip.is-waiting:hover { background: var(--el-color-primary-light-8); }
.tc-foot {
  display: flex;
  align-items: center;
  min-height: 40px;
  margin: 0;
  padding: 0 16px;
  border-top: 1px solid var(--el-border-color-extra-light);
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
/* The runs of one task, on its page: one line each, the size of the page's text. */
.tc-rows.is-inset .tc-row { min-height: 44px; padding: 0; }
.tc-rows.is-inset .tc-row-main {
  flex: 1 1 auto;
  align-self: stretch;
  display: flex;
  align-items: center;
  padding: 8px 0;
}
.tc-page-line, .tc-rows.is-inset .tc-row-line { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }

/* ── loading, empty ── */
.tc-skeleton { padding: 4px 0; }
.tc-skeleton-row {
  display: flex;
  flex-direction: column;
  justify-content: center;
  gap: 8px;
  height: 64px;
  padding: 0 16px;
  border-bottom: 1px solid var(--el-border-color-extra-light);
}
.tc-skeleton-row span {
  display: block;
  height: 10px;
  width: 40%;
  border-radius: 4px;
  background: var(--el-fill-color-light);
}
.tc-skeleton-row span + span { width: 64%; }
.tc-empty {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  padding: 24px;
}
.tc-empty-sign {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
}
.tc-empty-sign :deep(svg) { width: 16px; height: 16px; }
.tc-empty h2 {
  margin: 12px 0 0;
  font-size: var(--pg-font-ui);
  font-weight: 600;
  line-height: var(--pg-line-ui);
}
.tc-empty.is-small h2 { margin-top: 0; }
.tc-empty p {
  margin: 4px 0 0;
  color: var(--el-text-color-regular);
}
/* ── a page: one task, one run ── */
.tc-page { padding: 16px; }
.tc-page-title {
  margin: 0;
  font-size: var(--pg-font-body);
  font-weight: 600;
  line-height: 1.5rem;
  overflow-wrap: anywhere;
}
.tc-page-title:focus-visible { outline-offset: 4px; }
.tc-page-line { margin: 4px 0 0; }
.tc-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-top: 16px;
}
.tc-note {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 8px;
  margin: 12px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.tc-note.is-warning { color: var(--pg-warning-text); }
.tc-note.is-danger { color: var(--pg-danger-text); }
.tc-section {
  margin-top: 20px;
  padding-top: 16px;
  border-top: 1px solid var(--el-border-color-extra-light);
}
.tc-section h3 {
  margin: 0 0 8px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  font-weight: 500;
  line-height: var(--pg-line-aux);
}
.tc-prose {
  margin: 0;
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.tc-prose.is-danger { margin-bottom: 8px; color: var(--pg-danger-text); }
.tc-muted {
  margin: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  overflow-wrap: anywhere;
}
.tc-facts {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 20px 0 0;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.tc-facts > div {
  display: grid;
  grid-template-columns: 96px minmax(0, 1fr);
  gap: 12px;
}
.tc-facts dt { color: var(--el-text-color-secondary); }
.tc-facts dd { margin: 0; overflow-wrap: anywhere; }
.tc-more {
  margin-top: 16px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.tc-more summary { cursor: pointer; width: max-content; }
.tc-old {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 12px;
  padding: 8px 0;
  border-bottom: 1px solid var(--el-border-color-extra-light);
}
.tc-old p { flex: 1 0 100%; margin: 0; color: var(--el-text-color-regular); white-space: pre-wrap; overflow-wrap: anywhere; }
.tc-danger-row { margin-top: 20px; }

@media (max-width: 600px) {
  .tc-row { min-height: 72px; }
  .tc-row.tc-run { min-height: 64px; }
  /* The chip keeps its words' size, and its focus ring hugs them; an invisible
     margin makes the target 44 high without moving the line. (A link in the
     line does the same by itself: LinkButton.) */
  .tc-chip::before {
    content: "";
    position: absolute;
    inset: -12px -6px;
  }
  .tc-actions :deep(.pg-btn) { height: 44px; }
}
</style>
