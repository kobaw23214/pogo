<script setup lang="ts">
import { registerStudioNavigationGuard } from "@/agent/studioNavigation";
import { vTip } from "@/components/base/tip";
import WorkflowDiagnostics from "@/components/WorkflowDiagnostics.vue";
import { computed, h, inject, nextTick, onBeforeUnmount, onMounted, provide, ref, shallowRef, watch } from "vue";
import { useI18n } from "vue-i18n";
import { ElMessageBox } from "element-plus";
import { agentWorkflowsApi, type AgentWorkflowCapabilities, type AgentWorkflowDefinition, type AgentWorkflowDiagnostic, type AgentWorkflowResponse, type AgentWorkflowRun, type AgentWorkflowStepRun } from "@/api/agentWorkflows";
import { localizeHostError } from "@/api/hostErrorCopy";
import { downloadWorkflowTemplate } from "@/agent/agentWorkflowTemplate";
import { mcpEvents } from "@/api/mcpEvents";
import { noteAssistantWorkChanged } from "@/agent/assistantStatus";
import { validAgentWorkflowId, type AgentWorkflowLocation } from "@/agent/agentWorkflowNavigation";
import { agentWorkflowUpdatesKey } from "@/agent/agentWorkflowUpdates";
import { useAgentWorkflowActivity } from "@/agent/useAgentWorkflowActivity";
import { agentWorkflowRunStatusKey } from "@/agent/useAgentWorkflowRunStatus";
import { workflowNodeActivities } from "@/agent/agentWorkflowActivity";
import { useAgentWorkflowResources } from "@/agent/useAgentWorkflowResources";
import { workflowInputDefaults, workflowSelectedFiles } from "@/agent/agentWorkflowInputs";
import { cloneWorkflowDefinition, workflowStartMode, workflowToolApprovalMode } from "@/agent/agentWorkflowEditor";
import { workspaceFileNavigationKey } from "@/agent/workspaceFileNavigation";
import { invalidateTree } from "./fileTreeStore";
import { randomUUID } from "@/utils/uuid";
import MarkdownView from "./MarkdownView.vue";
import TaskSessionResult from "./TaskSessionResult.vue";
import WorkflowListenerStatus from "./agent-workflow/WorkflowListenerStatus.vue";
import WorkflowEventBindings from "./agent-workflow/WorkflowEventBindings.vue";
import AgentWorkflowEditor from "./agent-workflow/AgentWorkflowEditor.vue";
import AgentWorkflowRunHistory from "./agent-workflow/AgentWorkflowRunHistory.vue";
import { confirmAction, PgEmpty, PgIconButton, PgMenu, type PgMenuEntry } from "@/components/base";
import { Chat, Check, ChevronLeft, ChevronRight, Clock, Close, Delete, DocumentChecked, Download, FitScreen, FullScreen, More, Play, Plus, Refresh, Sliders, Stop as StopIcon, Upload, Workflow } from "@/components/icons/lineIcons";
import TaskContextRing from "./TaskContextRing.vue";
import type { TaskContextReading, TaskContextScope } from "@/agent/taskContextUsage";
import AgentWorkflowRunInputs from "./agent-workflow/AgentWorkflowRunInputs.vue";
import AgentWorkflowRunBadge from "./agent-workflow/AgentWorkflowRunBadge.vue";
import WorkflowTemplateImport from "./agent-workflow/WorkflowTemplateImport.vue";
import WorkflowDeleteDialog from "./agent-workflow/WorkflowDeleteDialog.vue";

const props = defineProps<{ agentId?: string; sessionId: string | null; visible: boolean; conversationOpen?: boolean; immersive?: boolean; selection?: AgentWorkflowLocation & { sequence: number }; toolRevision?: number; standalone?: { agentName: string; workflowId?: string; embedded: boolean } }>();
const emit = defineEmits<{ intent: [string]; close: []; conversation: [boolean]; workspace: [boolean]; immersive: [boolean] }>();
const { t, locale } = useI18n();
// Standalone runs use the server's Agent workspace, without attaching or
// creating a conversation. Dock runs retain the original session requirement.
const hasRunSource = computed(() => !!props.standalone || !!props.sessionId);
const pinned = computed(() => props.standalone?.workflowId);
const liveUpdate = inject(agentWorkflowUpdatesKey, ref(null));
const runOverview = inject(agentWorkflowRunStatusKey, null);
const statusCopy = computed(() => ({
  viewActive: t("uiCoverage.workflow.viewActive"),
  activeRuns: t("uiCoverage.workflow.activeRuns"),
  activeCount: t("uiCoverage.workflow.activeCount"),
  completed: t("uiCoverage.workflow.completed"),
  nodes: t("uiCoverage.workflow.nodes"),
  waiting: t("uiCoverage.workflow.waiting"),
  syncing: t("uiCoverage.workflow.syncing"),
  preparing: t("uiCoverage.workflow.preparing"),
  loading: t("uiCoverage.workflow.loading"),
  denied: t("uiCoverage.workflow.denied"),
}));
provide(workspaceFileNavigationKey, { scope: () => null, open: () => {} });
const workflows = ref<AgentWorkflowDefinition[]>([]), workflow = ref<AgentWorkflowDefinition | null>(null);
const showDeleted = ref(false), deletingFlowId = ref(""), listReady = ref(false);
const readError = ref("");
const visibleWorkflows = computed(() => workflows.value
  .filter(item => showDeleted.value ? item.deleted || item.archived : !item.deleted && !item.archived)
  .sort((a, b) => (b.updated_at || 0) - (a.updated_at || 0) || a.name.localeCompare(b.name, locale.value)));
const runs = ref<AgentWorkflowRun[]>([]), run = ref<AgentWorkflowRun | null>(null);
const nodeContextReadings = ref<Record<string, TaskContextReading>>({});
const capabilities = ref<AgentWorkflowCapabilities>({}), diagnostics = ref<AgentWorkflowDiagnostic[]>([]);
const workflowId = ref(""), runId = ref(""), error = ref(""), notice = ref(""), loading = ref(false), busy = ref(false), showProcess = ref(false), controlOpen = ref(false), pendingOpen = ref(false);
const feedback = ref(""), inputOpen = ref(false), inputs = ref<Record<string, string>>({}), files = ref("");
const dataflow = computed(() => workflow.value && workflowStartMode(workflow.value) === "dataflow");
const preparedRun = ref<{ action: "trial" | "run_saved"; definition: AgentWorkflowDefinition; sessionId: string | null; scope: string; epoch: number; navigation: number } | null>(null);
const inputFields = computed(() => preparedRun.value?.definition.inputs || []);
const runInputNotice = computed(() => containsAgent(preparedRun.value?.definition) ? "agentWorkflow.realRun" : "agentWorkflow.codeRun");
const runInputApprovalMode = computed(() => preparedRun.value && workflowToolApprovalMode(preparedRun.value.definition));
const selectedStepId = ref(""), confirmationFeedback = ref<Record<string, string>>({});
const nodeProcessOpen = ref(false), nodeProcessStepId = ref(""), activityAuthEpoch = ref(0);
const artifactOpen = ref(false), artifactText = ref(""), artifactPath = ref("");
const editor = ref<{ prepareClose(): Promise<boolean>; focusStep(id: string): void; closeInspector?(): void; save?(): Promise<void>; state?(): { dirty: boolean; saving: boolean; canSave: boolean } } | null>(null), editorDirty = ref(false);
const editorStatus = computed(() => editor.value?.state?.() || { dirty: editorDirty.value, saving: false, canSave: false });
const eventsOpen = ref(false);
const controlLauncher = ref<HTMLButtonElement | null>(null);
const historyPanel = ref<HTMLElement | null>(null);
const viewingSnapshot = computed(() => !!runId.value);
// Older servers expose the enabled version's mode through the account target.
const legacyEnabledVersion = computed(() => {
  const flow = workflow.value;
  return props.visible && !viewingSnapshot.value && flow?.id === workflowId.value && flow.enabled_version &&
    !flow.enabled_start_mode && flow.enabled_version !== flow.definition_hash ? flow.enabled_version : "";
});
const legacyPublishedDataflow = ref(false);
watch([legacyEnabledVersion, () => props.agentId, workflowId, activityAuthEpoch], async ([version, agent, id], _, cleanup) => {
  let current = true;
  cleanup(() => { current = false; });
  legacyPublishedDataflow.value = false;
  if (!version || !agent || !id) return;
  try {
    const target = await mcpEvents.target(agent, id);
    if (current) legacyPublishedDataflow.value = target.version_id === version && target.start_mode === "dataflow";
  } catch {
    // An unavailable target leaves the current draft's own controls usable.
  }
}, { immediate: true, flush: "sync" });
const publishedDataflow = computed(() => {
  const flow = workflow.value;
  if (!flow?.enabled_version) return false;
  if (flow.enabled_start_mode) return flow.enabled_start_mode === "dataflow";
  return flow.enabled_version === flow.definition_hash ? !!dataflow.value : legacyPublishedDataflow.value;
});
const showListener = computed(() => !viewingSnapshot.value && (dataflow.value === true || publishedDataflow.value));
const editorKey = computed(() => `${workflowId.value}:${runId.value || 'current'}`);
const viewportHeight = ref(typeof window === "undefined" ? 800 : window.innerHeight || 800);
const viewportWidth = ref(typeof window === "undefined" ? 1280 : window.innerWidth || 1280);
const compactToolbar = computed(() => viewportWidth.value <= 640);
const sheetFrame = ref<HTMLElement | null>(null), floatingHeader = ref<HTMLElement | null>(null), topInset = ref(88);
let frameObserver: ResizeObserver | undefined;
const processHeight = computed(() => Math.min(420, Math.max(190, Math.round(viewportHeight.value * 0.38))));
const bottomInset = computed(() => showProcess.value && run.value ? processHeight.value + (viewportWidth.value <= 900 ? 116 : 76) : run.value && viewportWidth.value <= 720 ? 108 : 64);
function resizeWorkspace() {
  viewportHeight.value = sheetFrame.value?.clientHeight || window.innerHeight || 800;
  viewportWidth.value = sheetFrame.value?.clientWidth || window.innerWidth || 1280;
  if (workflowId.value && floatingHeader.value) topInset.value = floatingHeader.value.offsetTop + floatingHeader.value.offsetHeight + 16;
}
function toggleConversation() {
  controlOpen.value = false;
  if (!props.conversationOpen) showProcess.value = false;
  emit("conversation", !props.immersive || !props.conversationOpen);
}
function toggleProcess() {
  controlOpen.value = false;
  showProcess.value = !showProcess.value;
  if (showProcess.value) {
    editor.value?.closeInspector?.(); nodeProcessOpen.value = false; nodeProcessStepId.value = "";
    if (!processSessionId.value) selectedStepId.value = (processSteps.value.find(step => step.status === "running") || [...processSteps.value].reverse().find(step => step.status !== "ended") || processSteps.value[processSteps.value.length - 1])?.id || "";
    emit("conversation", false);
  }
}
function workflowSettings() { controlOpen.value = false; emit("conversation", false); editor.value?.focusStep("__input"); }
function workspaceEscape(event: KeyboardEvent) {
  if (event.defaultPrevented) return;
  if (controlOpen.value) { closeControl(); event.preventDefault(); event.stopPropagation(); }
  else if (pendingOpen.value) { pendingOpen.value = false; event.preventDefault(); event.stopPropagation(); }
  else if (showProcess.value) { showProcess.value = false; event.preventDefault(); event.stopPropagation(); }
}
const createOpen = ref(false), createName = ref(""), createTask = ref(""), createOutput = ref(""), createStepId = ref("");
const templateImportOpen = ref(false);
const operationKeys = new Map<string, string>();
let disposed = false, epoch = 0, authEpoch = 0, request = 0, navigation = 0, selectionSeen = -1;
let abort: AbortController | undefined, timer: ReturnType<typeof setTimeout> | undefined;
const scope = () => JSON.stringify([props.agentId, authEpoch]);
const current = (key: string, mine: number) => !disposed && props.visible && scope() === key && epoch === mine;
const bound = () => validAgentWorkflowId(props.agentId);
const canEdit = computed(() => capabilities.value.edit === true && !workflow.value?.archived && !workflow.value?.deleted);
const templatesSupported = computed(() => (capabilities.value.template_version ?? 0) >= 1);
const canRun = computed(() => capabilities.value.run === true && !workflow.value?.archived && !workflow.value?.deleted);
const showTrialAction = computed(() => canRun.value && !viewingSnapshot.value && !editorDirty.value);
const selectedTrialDraft = computed(() => {
  const location = props.selection, draft = workflow.value, trial = run.value;
  if (!location?.reviewTrial || !draft || !trial || location.workflowId !== draft.id || location.runId !== trial.id ||
      runs.value[0]?.id !== trial.id || trial.workflow_id !== draft.id || trial.agent_id !== props.agentId || trial.status !== "completed" ||
      !trial.trial || trial.node_test || draft.archived || draft.deleted || draft.enabled_version ||
      draft.id !== trial.definition.id || draft.revision !== trial.definition.revision ||
      !draft.definition_hash || draft.definition_hash !== trial.definition.definition_hash) return null;
  return draft;
});
const active = computed(() => !!run.value && ["queued", "running", "waiting_confirmation"].includes(run.value.status));
const canRetry = computed(() => canRun.value && !!run.value && ["failed", "cancelled", "interrupted"].includes(run.value.status));
// A stopped run can also go on in place from the node where it stopped
// (taskqueue.Store.AWResume). Which node that is, and whether there is one,
// the server says by the rules the resume itself follows (resume_from), so the
// confirmation never names a node other than the one that runs again.
const resumeFrom = computed(() => {
  const value = run.value, id = value?.resume_from;
  return id ? value!.definition.steps.find(step => step.id === id) : undefined;
});
const canResume = computed(() => canRetry.value && !!resumeFrom.value);
// What an interrupted run can do next, said as the buttons on screen allow.
const interruptedHint = computed(() => t(canResume.value ? "agentWorkflow.interruptedHint" : canRetry.value ? "agentWorkflow.interruptedHintRetry" : "agentWorkflow.interruptedHintCheck"));
const flowActivity = (id: string) => runOverview?.byWorkflow.value[id];
const currentFlowActivity = computed(() => flowActivity(workflowId.value));
const pickerWorkflowId = ref("");
const pickerRuns = computed(() => pickerWorkflowId.value
  ? runOverview?.snapshot.value?.filter(item => item.workflow_id === pickerWorkflowId.value) || []
  : []);
const runTimeFormat = computed(() => new Intl.DateTimeFormat(locale.value, { dateStyle: "medium", timeStyle: "medium" }));
function hasActiveRuns(id: string) {
  return !!flowActivity(id)?.active || id === workflowId.value && runs.value.some(item => ["queued", "running", "waiting_confirmation"].includes(item.status));
}
function canDelete(flow: AgentWorkflowDefinition) {
  return capabilities.value.edit === true && !flow.deleted && !busy.value && !deletingFlowId.value && !hasActiveRuns(flow.id);
}
/** 彻底删除: the workflow goes with its history. A deleted one can still go this way. */
function canPurge(flow: AgentWorkflowDefinition) {
  return capabilities.value.edit === true && !busy.value && !deletingFlowId.value && !hasActiveRuns(flow.id);
}
/** What 全部彻底删除 takes: the removed list less any workflow with a run still going. */
const purgeTargets = computed(() => showDeleted.value ? visibleWorkflows.value.filter(flow => !hasActiveRuns(flow.id)) : []);
/** The removed list's controls wait for the list and for whatever is under way. */
const removedIdle = computed(() => listReady.value && capabilities.value.edit === true && !busy.value && !deletingFlowId.value);
type RunState = { id: string; workflow_id: string; status: string; cancel_requested?: boolean; updated_at?: number };
/** The workflow's runs that have not ended. The status poll and the history
 * refresh each hold a copy of a run; the later copy is the one believed. */
function unfinishedRuns(id: string) {
  const known = new Map<string, RunState>();
  const note = (item: RunState) => {
    const seen = known.get(item.id);
    if (item.workflow_id === id && (!seen || (item.updated_at || 0) >= (seen.updated_at || 0))) known.set(item.id, item);
  };
  for (const item of runOverview?.snapshot.value || []) note(item);
  if (id === workflowId.value) for (const item of runs.value) note(item);
  return [...known.values()].filter(item => ["queued", "running", "waiting_confirmation"].includes(item.status));
}
// While a run is unfinished the workflow cannot be deleted, so Delete's place
// offers to stop the runs instead: the same row, until the last one has ended.
const stoppableRuns = computed(() => workflow.value ? unfinishedRuns(workflow.value.id).filter(item => !item.cancel_requested) : []);
const stopRequested = computed(() => !!workflow.value && !stoppableRuns.value.length && unfinishedRuns(workflow.value.id).length > 0);
async function setDeletedView(value: boolean) {
  if (busy.value || deletingFlowId.value) return;
  showDeleted.value = value; listReady.value = false; error.value = ""; readError.value = ""; notice.value = "";
  await refresh();
}
function overviewStatus(value: { waiting: number; running: number; queued: number; cancelling: number; preferred?: { status: string; cancel_requested: boolean } }) {
  if (value.preferred) return value.preferred.cancel_requested ? 'cancelling' : value.preferred.status;
  return value.waiting ? 'waiting_confirmation' : value.running ? 'running' : value.queued ? 'queued' : 'cancelling';
}
const selectedRunStatus = computed(() => active.value && run.value?.cancel_requested ? 'cancelling' : run.value?.status || 'pending');
const currentRunNodes = computed(() => {
  const value = run.value;
  if (!value || !active.value || value.cancel_requested) return [];
  return value.definition.steps.filter(step => value.steps?.some(result => result.step_id === step.id && ['running', 'waiting_confirmation', 'waiting'].includes(result.status)));
});
const currentRunSummary = computed(() => {
  const value = run.value;
  if (!value) return '';
  const names = currentRunNodes.value.map(step => step.title || step.id);
  if (names.length) return names.join(' · ');
  if (active.value) return value.cancel_requested ? t('agentWorkflow.cancelling') : statusCopy.value.preparing;
  const completed = value.steps?.filter(step => step.status === 'completed').length || 0;
  return `${statusCopy.value.completed} ${completed}/${value.definition.steps.length} ${statusCopy.value.nodes}`;
});
function openActiveRun(id = workflowId.value) {
  const activity = flowActivity(id);
  if (!activity) return;
  if (activity.active === 1) void chooseWorkflow(id, activity.preferred.id);
  else pickerWorkflowId.value = id;
}
function selectActiveRun(id: string) {
  const target = pickerRuns.value.find(item => item.id === id);
  if (!target) return;
  pickerWorkflowId.value = "";
  void chooseWorkflow(target.workflow_id, target.id);
}
function focusCurrentRun() {
  const step = currentRunNodes.value.find(item => item.kind === 'confirm') || currentRunNodes.value[0];
  if (step) focusStep(step.id);
  else openControl();
}
function containsAgent(value?: AgentWorkflowDefinition | null) {
  return value?.steps.some(step => step.kind === 'agent' || step.kind === 'iteration' && step.iteration?.body.kind === 'agent' || step.kind === 'loop' && step.loop?.body.kind === 'agent') === true;
}
const workflowActions = computed<PgMenuEntry[]>(() => {
  const flow = workflow.value;
  if (!flow) return [];
  const items: PgMenuEntry[] = [
    { key: "settings", label: t("agentWorkflow.settings"), icon: Sliders },
  ];
  if (!viewingSnapshot.value && canEdit.value) {
    if (!props.standalone) items.push({ key: "edit", label: t("agentWorkflow.edit"), icon: Chat, disabled: editorDirty.value || busy.value });
    items.push({ key: "validate", label: t("agentWorkflow.validate"), icon: DocumentChecked, disabled: editorDirty.value || busy.value });
  }
  if (templatesSupported.value && !viewingSnapshot.value && capabilities.value.read && !flow.deleted) {
    items.push({
      key: "export-template", label: t("agentWorkflowTemplate.export"), icon: Download,
      disabled: editorDirty.value || busy.value,
      description: editorDirty.value ? t("agentWorkflow.saveBeforeAction") : undefined,
    });
  }
  if (showTrialAction.value) items.push({ key: "trial", label: t("mcpEvents.trial"), disabled: busy.value || !hasRunSource.value });
  if (capabilities.value.run && !viewingSnapshot.value && !flow.deleted && !flow.archived) items.push({ key: "events", label: t("mcpEvents.title") });
  if (!props.standalone && compactToolbar.value) items.push(
    { key: "conversation", label: t("agentWorkflow.conversation"), icon: Chat },
    { key: "immersive", label: t(props.immersive ? "agentWorkflow.exitImmersive" : "agentWorkflow.enterImmersive"), icon: props.immersive ? FitScreen : FullScreen },
  );
  items.push({ key: "refresh", label: t("agentWorkflow.refresh"), icon: Refresh, disabled: loading.value });
  if (!viewingSnapshot.value && capabilities.value.edit && !flow.deleted && (!pinned.value || hasActiveRuns(flow.id))) {
    items.push({ separator: true }, hasActiveRuns(flow.id) ? {
      key: "stop", label: t(stopRequested.value ? "agentWorkflow.stopping" : "agentWorkflow.stopRuns"), icon: StopIcon,
      disabled: !stoppableRuns.value.length || capabilities.value.run !== true || busy.value,
    } : {
      key: "delete", label: t("agentWorkflow.delete"), icon: Delete, danger: true, disabled: !canDelete(flow),
    });
  } else if (!viewingSnapshot.value && capabilities.value.edit && flow.deleted && !pinned.value) {
    // A deleted workflow kept its history; this is where that history goes too.
    items.push({ separator: true }, { key: "purge", label: t("agentWorkflow.purge"), icon: Delete, danger: true, disabled: !canPurge(flow) });
  }
  return items;
});
async function workflowAction(command: string) {
  if (!workflowActions.value.some(action => "key" in action && action.key === command && !action.disabled)) return;
  switch (command) {
    case "settings": workflowSettings(); break;
    case "trial": prepareRun("trial"); break;
    case "conversation": toggleConversation(); break;
    case "immersive": emit("immersive", !props.immersive); break;
    case "events": eventsOpen.value = true; break;
    case "edit": editInConversation(); break;
    case "validate": await validate(); break;
    case "export-template": await exportTemplate(); break;
    case "refresh": await refresh(); break;
    case "delete": await deleteWorkflow(); break;
    case "purge": if (workflow.value) await purgeWorkflow(workflow.value); break;
    case "stop": await stopRuns(); break;
  }
}
const waitingSteps = computed(() => {
  const value = run.value;
  if (!value || !active.value || value.cancel_requested) return [];
  if (value.definition.graph) return value.definition.steps.filter(step => step.kind === "confirm" && value.steps?.some(result => result.step_id === step.id && result.status === "waiting_confirmation"));
  const step = value.status === "waiting_confirmation" ? value.definition.steps[value.current_step ?? 0] : undefined;
  return step ? [step] : [];
});
const waitingStep = computed(() => waitingSteps.value[0]);
const hasNodeSessions = computed(() => !!run.value && (!!run.value.definition.graph || !!run.value.resources || run.value.definition.steps.some(step => ['code', 'iteration', 'loop'].includes(step.kind))));
const resourceCatalog = useAgentWorkflowResources(() => ({ agentId: props.agentId, sessionId: props.sessionId, visible: props.visible, authEpoch: activityAuthEpoch.value, revision: props.toolRevision }));
const processSteps = computed(() => (hasNodeSessions.value ? run.value!.definition.steps : []).flatMap(step => {
  const result = run.value?.steps?.find(item => item.step_id === step.id);
  // Conversations of attempts before "continue from where it stopped" started
  // the step again: listed after the current attempt's, which is the one
  // chosen unless one of them is (processStep).
  const earlier = (result?.earlier_session_ids || []).map((sessionId, i) => ({
    id: `${step.id}:earlier:${i}`, parentStepId: step.id, title: `${step.title || step.id} · ${t('agentWorkflow.earlierConversation', { n: i + 1 })}`,
    sessionId, activeRunId: undefined as string | undefined, status: 'ended',
  }));
  return [...currentProcessSteps(step, result), ...earlier];
}));
function currentProcessSteps(step: AgentWorkflowDefinition["steps"][number], result?: AgentWorkflowStepRun) {
  const body = step.kind === 'iteration' ? step.iteration?.body : step.kind === 'loop' ? step.loop?.body : undefined;
  if (body?.kind === 'agent') return (result?.repeat?.items || []).flatMap(item => item.session_id ? [{
    id: `${step.id}:${item.index}`, parentStepId: step.id,
    title: `${step.title || step.id} · ${t('agentWorkflowCanvas.repeatItem', { n: item.index + 1 })}`,
    sessionId: item.session_id, activeRunId: item.active_run_id,
    status: item.status === 'running' && (['failed', 'cancelled', 'interrupted'].includes(result!.status) || ['failed', 'cancelled', 'interrupted'].includes(run.value!.status)) ? 'interrupted' : item.status,
  }] : []);
  return result?.session_id ? [{ id: step.id, parentStepId: step.id, title: step.title || step.id, sessionId: result.session_id, activeRunId: result.active_run_id, status: result.status }] : [];
}
const processStep = computed(() => {
  const value = run.value;
  if (!value || !hasNodeSessions.value) return undefined;
  const selected = processSteps.value.find(step => step.id === selectedStepId.value);
  if (selected) return selected;
  // An earlier attempt's conversation is opened only when chosen by itself.
  if (value.definition.steps.some(step => step.id === selectedStepId.value)) return processSteps.value.find(step => step.parentStepId === selectedStepId.value && step.status === 'running') || processSteps.value.find(step => step.parentStepId === selectedStepId.value && step.status !== 'ended') || processSteps.value.find(step => step.parentStepId === selectedStepId.value);
  return processSteps.value.find(step => step.status === "running") || processSteps.value.find(step => step.status !== "ended") || processSteps.value[0];
});
const processSessionId = computed(() => hasNodeSessions.value ? processStep.value?.sessionId || "" : run.value?.execution_session_id || "");
const processActiveRunId = computed(() => {
  if (processStep.value) return processStep.value.activeRunId;
  const value = run.value;
  const selected = value?.definition.steps.find(step => step.id === selectedStepId.value && step.kind === 'agent');
  const stepId = selected?.id || value?.steps?.find(step => step.status === 'running')?.step_id || value?.steps?.slice().reverse().find(step => step.active_run_id)?.step_id;
  return value?.steps?.find(step => step.step_id === stepId)?.active_run_id;
});
function contextTarget(stepId: string) {
  const value = run.value;
  if (!value) return undefined;
  const item = processSteps.value.find(step => step.id === stepId);
  if (item) return { stepId: item.id, sessionId: item.sessionId, activeRunId: item.activeRunId };
  const node = value.definition.steps.find(step => step.id === stepId && step.kind === 'agent');
  const result = value.steps?.find(step => step.step_id === stepId);
  if (!node || !value.execution_session_id || hasNodeSessions.value) return undefined;
  return { stepId, sessionId: value.execution_session_id, activeRunId: result?.active_run_id };
}
function contextKey(target: { stepId: string; sessionId: string; activeRunId?: string }) {
  return JSON.stringify([props.agentId, run.value?.id, target.stepId, target.sessionId, target.activeRunId || '']);
}
function setNodeContext(stepId: string, reading: TaskContextReading | null, source?: TaskContextScope) {
  const target = contextTarget(stepId);
  if (!target) return;
  if (!reading && !source) return;
  if (source && (source.agentId !== props.agentId || source.workflowRunId !== run.value?.id || source.sessionId !== target.sessionId || (source.activeRunId || '') !== (target.activeRunId || ''))) return;
  const key = contextKey(target);
  if (!reading && source?.unmounted) {
    const previous = nodeContextReadings.value[key];
    if (previous) nodeContextReadings.value = { ...nodeContextReadings.value, [key]: { ...previous, stale: true } };
    return;
  }
  if (reading && (reading.sessionId !== target.sessionId || (reading.activeRunId || '') !== (target.activeRunId || ''))) return;
  if (reading) nodeContextReadings.value = { ...nodeContextReadings.value, [key]: reading };
  else { const next = { ...nodeContextReadings.value }; delete next[key]; nodeContextReadings.value = next; }
}
const observedContextReading = computed(() => {
  const selected = selectedStepId.value;
  const target = contextTarget(selected) || (processStep.value?.parentStepId === selected ? contextTarget(processStep.value.id) : undefined);
  return target ? nodeContextReadings.value[contextKey(target)] || null : null;
});
const processContextReading = computed(() => {
  const target = contextTarget(processStep.value?.id || selectedStepId.value);
  return target ? nodeContextReadings.value[contextKey(target)] || null : null;
});
watch(() => run.value?.id, () => { nodeContextReadings.value = {}; }, { flush: 'sync' });
// A run's activity stream ends with the run. A run that goes on in place from
// where it stopped ("resume") keeps its id, so each time the same run comes
// back from stopped to going, the stream is opened again.
const activityRevival = ref(0);
watch(() => [run.value?.id, active.value] as const, (now, was) => {
  if (was && now[0] && now[0] === was[0] && now[1] && !was[1]) activityRevival.value++;
}, { flush: 'sync' });
const activityStream = useAgentWorkflowActivity(() => ({ agentId: props.agentId, workflowId: workflowId.value, runId: run.value?.id || "", visible: props.visible && !!run.value, authEpoch: activityAuthEpoch.value, revival: activityRevival.value }));
const nodeActivities = computed(() => workflowNodeActivities(activityStream.snapshot.value, run.value, activityStream.connected.value));
function selectStep(id: string) {
  selectedStepId.value = id;
  if (id) {
    controlOpen.value = false; emit("conversation", false);
    if (run.value?.definition.steps.some(step => step.id === id && step.kind === 'agent')) showProcess.value = false;
  }
}
function nodeProcessChanged(open: boolean, id?: string) {
  nodeProcessOpen.value = open; nodeProcessStepId.value = open ? id || "" : "";
  if (open) showProcess.value = false;
}
function nodeExecutionSession(stepId: string) {
  return hasNodeSessions.value ? run.value?.steps?.find(step => step.step_id === stepId)?.session_id || "" : run.value?.execution_session_id || "";
}
function closeNodeProcess() { editor.value?.closeInspector?.(); nodeProcessOpen.value = false; nodeProcessStepId.value = ""; }
function chooseProcessStep(id: string) {
  if (!processSteps.value.some(step => step.id === id)) return;
  editor.value?.closeInspector?.(); nodeProcessOpen.value = false; nodeProcessStepId.value = "";
  selectedStepId.value = id; showProcess.value = true;
}
function focusStep(id: string) { selectStep(id); editor.value?.focusStep(id); }
function focusConfirmation(id: string) { pendingOpen.value = false; showProcess.value = false; focusStep(id); }
function feedbackFor(id: string) { return run.value?.definition.graph ? confirmationFeedback.value[id] || "" : feedback.value; }
function setFeedback(id: string, value: string) { if (run.value?.definition.graph) confirmationFeedback.value[id] = value; else feedback.value = value; }
const date = (value?: number) => value ? new Intl.DateTimeFormat(locale.value, { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" }).format(new Date(value)) : "";
const state = (value?: string) => t(`agentWorkflow.status.${value || "pending"}`);
const stepResult = (id: string) => run.value?.steps?.find(step => step.step_id === id);
function setCapabilities(value?: AgentWorkflowCapabilities) { if (value) capabilities.value = value; }
function checkedWorkflow(value?: AgentWorkflowDefinition) {
  if (!value || value.id !== workflowId.value || value.agent_id && value.agent_id !== props.agentId) throw new Error(t("agentWorkflow.scopeChanged"));
  return value;
}
function checkedRun(value?: AgentWorkflowRun) {
  if (!value || value.id !== runId.value || value.workflow_id !== workflowId.value || value.agent_id !== props.agentId) throw new Error(t("agentWorkflow.scopeChanged"));
  return value;
}
function closeControl() {
  controlOpen.value = false;
  void nextTick(() => controlLauncher.value?.focus({ preventScroll: true }));
}
function openControl() {
  controlOpen.value = true;
  showProcess.value = false;
  editor.value?.closeInspector?.();
  emit("conversation", false);
  void nextTick(() => historyPanel.value?.focus({ preventScroll: true }));
}
async function refresh() {
  clearTimeout(timer); abort?.abort();
  if (!props.visible || !bound() || disposed) return;
  const key = scope(), mine = epoch, ticket = ++request, aid = props.agentId!;
  const controller = new AbortController(); abort = controller; loading.value = true;
  try {
    if (!pinned.value) {
      const listed = showDeleted.value
        ? await agentWorkflowsApi.call(aid, "read", { action: "list", include_deleted: true }, controller.signal)
        : await agentWorkflowsApi.list(aid, controller.signal);
      if (!current(key, mine) || ticket !== request) return;
      listReady.value = true;
      workflows.value = (listed.workflows || []).filter(item => !item.agent_id || item.agent_id === aid); setCapabilities(listed.capabilities);
    }
    if (workflowId.value) {
      const wid = workflowId.value;
      const [detail, history] = await Promise.all([
        agentWorkflowsApi.call(aid, "read", { action: "get", workflow_id: wid }, controller.signal),
        agentWorkflowsApi.call(aid, "read", { action: "runs", workflow_id: wid }, controller.signal),
      ]);
      if (!current(key, mine) || ticket !== request || workflowId.value !== wid) return;
      const draft = checkedWorkflow(detail.workflow);
      if (pinned.value && (draft.deleted || draft.archived)) throw Object.assign(new Error(t("agentWorkflow.unavailable")), { status: 404 });
      workflow.value = draft; setCapabilities(detail.capabilities);
      runs.value = (history.runs || []).filter(item => item.workflow_id === wid && item.agent_id === aid).sort((a, b) => (b.created_at || 0) - (a.created_at || 0));
      if (runId.value) {
        const rid = runId.value;
        const result = await agentWorkflowsApi.call(aid, "read", { action: "run", workflow_id: wid, run_id: rid }, controller.signal);
        if (!current(key, mine) || ticket !== request || workflowId.value !== wid || runId.value !== rid) return;
        run.value = checkedRun(result.run); setCapabilities(result.capabilities);
      }
    }
    readError.value = "";
  } catch (issue) {
    if (!current(key, mine) || ticket !== request || (issue as Error)?.name === "AbortError") return;
    if (props.standalone && [401, 403, 404].includes(Number((issue as { status?: number })?.status))) {
      reset();
      readError.value = t("agentWorkflow.unavailable");
      return;
    }
    readError.value = (issue as Error)?.message || t("agentWorkflow.unavailable");
  } finally {
    if (current(key, mine) && ticket === request) { loading.value = false; timer = setTimeout(() => void refresh(), 2000); }
  }
}
async function leaveEditor() {
  clearRunInput();
  const intent = ++navigation;
  const accepted = await editor.value?.prepareClose() ?? true;
  return accepted && intent === navigation;
}
async function chooseWorkflow(id: string, selectedRun?: string) {
  if (!validAgentWorkflowId(id) || selectedRun && !validAgentWorkflowId(selectedRun)) return;
  if (workflowId.value === id && runId.value === (selectedRun || "")) { void refresh(); return; }
  if (!await leaveEditor()) return;
  ++request; abort?.abort(); workflowId.value = id; runId.value = selectedRun || ""; workflow.value = null; run.value = null; runs.value = []; diagnostics.value = []; feedback.value = ""; error.value = ""; readError.value = ""; notice.value = ""; showProcess.value = false; controlOpen.value = false;
  editorDirty.value = false;
  void refresh();
}
async function chooseRun(id: string) {
  if (busy.value) return;
  if (id && !validAgentWorkflowId(id)) return;
  if (id === runId.value || !await leaveEditor()) return;
  controlOpen.value = false;
  ++request; abort?.abort(); runId.value = id; run.value = null; showProcess.value = false; feedback.value = ""; void refresh();
  editorDirty.value = false;
}
async function back() {
  if (!await leaveEditor()) return;
  ++request; abort?.abort(); workflowId.value = ""; runId.value = ""; workflow.value = null; run.value = null; runs.value = []; diagnostics.value = []; error.value = ""; readError.value = ""; notice.value = ""; showProcess.value = false; controlOpen.value = false; editorDirty.value = false; emit("conversation", false); void refresh();
}
function savedDefinition(value: AgentWorkflowDefinition) {
  if (value.id !== workflowId.value || value.agent_id && value.agent_id !== props.agentId) return;
  ++request; abort?.abort(); workflow.value = value; editorDirty.value = false; diagnostics.value = [];
  workflows.value = workflows.value.map(item => item.id === value.id ? value : item);
  void refresh();
}
function editorIntent(value: string) {
  if (editorDirty.value) { notice.value = t("agentWorkflow.saveBeforeAction"); return; }
  showProcess.value = false; controlOpen.value = false; emit("conversation", true); emit("intent", value);
}
async function testCodeNode(value: { stepId: string; inputs: Record<string, unknown>; expectedRevision: number; expectedHash: string }) {
  const flow = workflow.value;
  if (!flow || !hasRunSource.value || !canRun.value || viewingSnapshot.value || editorDirty.value || busy.value || !flow.steps.some(step => step.id === value.stepId && step.kind === 'code')) return;
  const key = scope(), mine = epoch, intent = navigation, sessionId = props.sessionId;
  const result = await call('run', { action: 'test_node', workflow_id: flow.id, step_id: value.stepId, expected_revision: value.expectedRevision, expected_hash: value.expectedHash, node_inputs: value.inputs });
  if (!current(key, mine) || intent !== navigation || flow.id !== workflowId.value || sessionId !== props.sessionId) return;
  if (result?.run && validAgentWorkflowId(result.run.id)) { chooseRun(result.run.id); notice.value = t('agentWorkflow.waiting'); }
}
async function call(group: "read" | "edit" | "enable" | "run" | "confirm", body: Record<string, unknown>, sourceSession = props.sessionId): Promise<AgentWorkflowResponse | null> {
  if (busy.value || !props.visible || !bound()) return null;
  const key = scope(), mine = epoch, aid = props.agentId!, wid = workflowId.value;
  const requestBody = { ...body, ...(sourceSession ? { source_session_id: sourceSession } : {}) };
  const intent = JSON.stringify([aid, group, requestBody]);
  let requestId = operationKeys.get(intent);
  if (!requestId) { requestId = randomUUID(); operationKeys.set(intent, requestId); }
  busy.value = true; error.value = ""; notice.value = "";
  try {
    const response = await agentWorkflowsApi.call(aid, group, { ...requestBody, ...(group === "read" ? {} : { request_id: requestId }) });
    // The folder has landed even if the user switched back to Files mid-request.
    if (group === "edit" && (body.action === "create" || body.action === "import_template") && response.ok !== false && response.workflow) invalidateTree();
    if (!current(key, mine) || workflowId.value !== wid) return null;
    if (response.ok === false) throw new Error(t("agentWorkflow.failed"));
    operationKeys.delete(intent); setCapabilities(response.capabilities);
    if (group !== 'read') runOverview?.refresh();
    return response;
  } catch (issue) {
    if (current(key, mine)) error.value = (issue as Error)?.message || t("agentWorkflow.failed");
    return null;
  } finally { if (scope() === key && epoch === mine) busy.value = false; }
}
function editInConversation() {
  if (!workflow.value || !canEdit.value) return;
  editorIntent(t("agentWorkflow.editPrompt", { id: workflow.value.id, name: workflow.value.name }));
}
async function validate() {
  if (!workflow.value) return;
  const result = await call("read", { action: "validate", workflow_id: workflow.value.id, expected_revision: workflow.value.revision });
  if (result) { diagnostics.value = result.diagnostics || []; notice.value = t(result.valid ? "agentWorkflow.valid" : "agentWorkflow.invalid"); }
}
async function exportTemplate() {
  const flow = workflow.value;
  if (!flow || !capabilities.value.read || flow.deleted || viewingSnapshot.value || editorDirty.value) return;
  const result = await call("read", { action: "export_template", workflow_id: flow.id }, null);
  if (!result) return;
  if (!result.template_json) { error.value = t("agentWorkflow.failed"); return; }
  try {
    downloadWorkflowTemplate(result.template_json);
    notice.value = t("agentWorkflowTemplate.exported") + " " + t("agentWorkflowTemplate.verifyExport");
  } catch {
    error.value = t("agentWorkflow.failed");
  }
}
async function importTemplate(templateJson: string) {
  if (!templateImportOpen.value || workflowId.value || showDeleted.value || !templatesSupported.value || !capabilities.value.edit) return;
  const result = await call("edit", { action: "import_template", template_json: templateJson }, null);
  if (!result) return;
  const id = result.workflow?.id;
  if (!id || !validAgentWorkflowId(id)) { error.value = t("agentWorkflow.failed"); return; }
  templateImportOpen.value = false;
  await chooseWorkflow(id);
  if (workflowId.value !== id || !props.visible) return;
  // Skills the template named that this Agent has none of by that name: the
  // steps keep the old references, which the node panel shows as unavailable.
  const missing = (result as { unresolved_skills?: { step_id: string; name: string }[] }).unresolved_skills || [];
  const names = [...new Set(missing.map((skill) => skill.name))].join(locale.value.startsWith("zh") || locale.value === "ja" ? "、" : ", ");
  notice.value = t("agentWorkflowTemplate.imported") + (names ? " " + t("agentWorkflowTemplate.unresolvedSkills", { names }) : "");
}
type DeleteChoice = "keep" | "purge" | null;
/** The open delete dialog (WorkflowDeleteDialog): its workflow, and how its answer comes back. */
const deleteChoice = shallowRef<{ flow: AgentWorkflowDefinition; answer: (choice: DeleteChoice) => void } | null>(null);
function askDeleteChoice(flow: AgentWorkflowDefinition) {
  deleteChoice.value?.answer(null);
  return new Promise<DeleteChoice>(resolve => {
    const asked = { flow, answer: (choice: DeleteChoice) => { if (deleteChoice.value === asked) deleteChoice.value = null; resolve(choice); } };
    deleteChoice.value = asked;
  });
}
async function deleteWorkflow(target: AgentWorkflowDefinition | null = workflow.value) {
  if (!target || !canDelete(target)) return;
  const key = scope(), mine = epoch, location = workflowId.value, id = target.id, revision = target.revision;
  deletingFlowId.value = id;
  try {
    if (id === location && !await leaveEditor()) return;
    const choice = await askDeleteChoice(target);
    if (!choice || !current(key, mine) || workflowId.value !== location) return;
    if (hasActiveRuns(id)) { error.value = t("agentWorkflow.deleteActiveHint"); return; }
    // The dialog said what 彻底删除 takes; choosing it there is the confirmation.
    if (choice === "purge") { await purgeConfirmed(target, key, mine); return; }
    const result = await call("edit", { action: "delete", workflow_id: id, expected_revision: revision });
    if (!result || !current(key, mine) || workflowId.value !== location) return;
    if (result.workflow?.id !== id || !result.workflow.deleted) { error.value = t("agentWorkflow.failed"); return; }
    forgetWorkflows([id]);
    notice.value = t("agentWorkflow.deletedNotice", { name: target.name });
    await refresh();
  } finally { if (scope() === key && epoch === mine) deletingFlowId.value = ""; }
}
/** Takes deleted workflows off the page, closing the one that is open. */
function forgetWorkflows(ids: string[]) {
  workflows.value = workflows.value.filter(item => !ids.includes(item.id));
  if (!ids.includes(workflowId.value)) return;
  clearRunInput(); ++request; abort?.abort();
  workflowId.value = ""; runId.value = ""; workflow.value = null; run.value = null; runs.value = [];
  diagnostics.value = []; showProcess.value = false; controlOpen.value = false; editorDirty.value = false; emit("conversation", false);
}
/** A purge request. It is not replayed under its key as an edit is, and a
 * workflow that is no longer there ("gone", a 404) is what was wanted. */
async function purgeRequest(body: Record<string, unknown>): Promise<AgentWorkflowResponse | "gone" | null> {
  if (busy.value || !props.visible || !bound()) return null;
  const key = scope(), mine = epoch, aid = props.agentId!;
  busy.value = true; error.value = ""; notice.value = "";
  try {
    const response = await agentWorkflowsApi.call(aid, "edit", { ...body, request_id: randomUUID() });
    if (!current(key, mine)) return null;
    if (response.ok === false) throw new Error(t("agentWorkflow.failed"));
    setCapabilities(response.capabilities);
    runOverview?.refresh();
    return response;
  } catch (issue) {
    if (!current(key, mine)) return null;
    if ((issue as { status?: number })?.status === 404) return "gone";
    error.value = (issue as Error)?.message || t("agentWorkflow.failed");
    return null;
  } finally {
    if (scope() === key && epoch === mine) busy.value = false;
    // Run folders may have gone from the file tree, also when it stopped half way.
    invalidateTree();
  }
}
async function purgeConfirmed(target: AgentWorkflowDefinition, key: string, mine: number) {
  const result = await purgeRequest({ action: "purge", workflow_id: target.id, expected_revision: target.revision });
  if (!current(key, mine)) return;
  if (result) {
    forgetWorkflows([target.id]);
    if (result !== "gone") notice.value = t("agentWorkflow.purgedNotice", { name: target.name });
  }
  // A purge that stopped half way leaves the workflow deleted: the lists move it.
  await refresh();
}
/** 彻底删除 of one workflow from the removed list or a deleted workflow's menu, after its own confirmation. */
async function purgeWorkflow(target: AgentWorkflowDefinition) {
  if (!canPurge(target)) return;
  const key = scope(), mine = epoch, location = workflowId.value;
  deletingFlowId.value = target.id;
  try {
    const confirmed = await confirmAction({
      title: t("agentWorkflow.purgeTitle", { name: target.name }), body: t("agentWorkflow.purgeBody"),
      confirm: t("agentWorkflow.purge"), cancel: t("common.cancel"), danger: true, sheet: true,
    });
    if (!confirmed || !current(key, mine) || workflowId.value !== location) return;
    if (hasActiveRuns(target.id)) { error.value = t("agentWorkflow.deleteActiveHint"); return; }
    await purgeConfirmed(target, key, mine);
  } finally { if (scope() === key && epoch === mine) deletingFlowId.value = ""; }
}
/** The names 全部彻底删除 confirms, eight at most, and what it leaves for now. */
function purgeAllBody(targets: AgentWorkflowDefinition[], skipped: number) {
  const shown = targets.slice(0, 8), more = targets.length - shown.length;
  return h("div", [
    h("p", t("agentWorkflow.purgeAllBody")),
    h("ul", { class: "pg-confirm__list" }, [
      ...shown.map(flow => h("li", { key: flow.id }, flow.name)),
      ...(more > 0 ? [h("li", { class: "pg-confirm__more" }, t("agentWorkflow.purgeAllMore", { n: more }))] : []),
    ]),
    ...(skipped > 0 ? [h("p", t("agentWorkflow.purgeAllSkipped", { n: skipped }, skipped))] : []),
  ]);
}
/** 全部彻底删除: every workflow the removed list shows, except one whose run is still going. */
async function purgeRemoved() {
  const targets = purgeTargets.value.slice();
  if (!showDeleted.value || !targets.length || !removedIdle.value) return;
  const key = scope(), mine = epoch, skipped = visibleWorkflows.value.length - targets.length;
  deletingFlowId.value = targets[0]!.id;
  try {
    const confirmed = await confirmAction({
      title: t("agentWorkflow.purgeAllTitle", { n: targets.length }, targets.length), body: purgeAllBody(targets, skipped),
      confirm: t("agentWorkflow.purgeAll"), cancel: t("common.cancel"), danger: true, sheet: true,
    });
    if (!confirmed || !current(key, mine) || !showDeleted.value) return;
    const purged: string[] = [], failures: string[] = [];
    let stopped = "";
    // The server takes 200 at a time.
    for (let start = 0; start < targets.length; start += 200) {
      const batch = targets.slice(start, start + 200);
      const result = await purgeRequest({ action: "purge_removed", workflows: batch.map(flow => ({ workflow_id: flow.id, expected_revision: flow.revision })) });
      if (!current(key, mine)) return;
      if (!result || result === "gone") { stopped = error.value; break; }
      purged.push(...(result.purged || []));
      for (const failure of result.failed || []) {
        // One that is not there any more is gone, which is what was asked.
        if (failure.status === 404) continue;
        const flow = batch.find(item => item.id === failure.workflow_id);
        failures.push(t("agentWorkflow.purgeFailed", { name: flow?.name || failure.workflow_id, reason: localizeHostError(failure.error) }));
      }
    }
    forgetWorkflows(purged);
    notice.value = purged.length ? t("agentWorkflow.purgedAllNotice", { n: purged.length }, purged.length) : "";
    error.value = [...failures, stopped].filter(Boolean).join("\n");
    await refresh();
  } finally { if (scope() === key && epoch === mine) deletingFlowId.value = ""; }
}
/** Stops every unfinished run of the open workflow, as the run bar's Stop does for one. */
async function stopRuns() {
  const flow = workflow.value;
  if (!flow || viewingSnapshot.value || capabilities.value.run !== true || busy.value) return;
  const targets = stoppableRuns.value.map(item => item.id);
  if (!targets.length) return;
  const key = scope(), mine = epoch, location = workflowId.value;
  const confirmed = await confirmAction({
    title: t("agentWorkflow.stopRunsTitle", { name: flow.name }),
    body: t("agentWorkflow.stopRunsBody", { n: targets.length }, targets.length),
    confirm: t("agentWorkflow.stopRuns"), cancel: t("common.cancel"), danger: true, sheet: true,
  });
  if (!confirmed || !current(key, mine) || workflowId.value !== location) return;
  let stopped = 0, failure = "";
  for (const id of targets) {
    // A run may have ended, or been stopped from elsewhere, while the box was open.
    if (!stoppableRuns.value.some(item => item.id === id)) continue;
    const result = await call("run", { action: "cancel", workflow_id: flow.id, run_id: id });
    if (!current(key, mine) || workflowId.value !== location) return;
    if (result?.run) stopped++;
    else if (!failure) failure = error.value;
  }
  // Each request clears the last one's message; the first failure is the one kept.
  if (failure) error.value = failure;
  else if (stopped) notice.value = t("agentWorkflow.cancelling");
  void refresh();
}
function clearRunInput() {
  inputOpen.value = false;
  preparedRun.value = null;
  inputs.value = {};
  files.value = "";
}
function prepareRun(action: "trial" | "run_saved" = "run_saved") {
  const flow = workflow.value;
  if (!flow || !canRun.value || viewingSnapshot.value || busy.value || !props.visible || !hasRunSource.value || action === "run_saved" && dataflow.value) return;
  if (editorDirty.value) { notice.value = t("agentWorkflow.saveBeforeAction"); return; }
  clearRunInput();
  controlOpen.value = false;
  error.value = "";
  const definition = cloneWorkflowDefinition(flow);
  preparedRun.value = { action, definition, sessionId: props.sessionId, scope: scope(), epoch, navigation };
  inputs.value = workflowInputDefaults(definition.inputs || []);
  inputOpen.value = true;
  void resourceCatalog.refresh();
}
async function createWorkflow() {
  if (!createName.value.trim() || !createTask.value.trim() || capabilities.value.edit !== true) return;
  if (!createStepId.value) createStepId.value = "step_" + randomUUID().replace(/-/g, "").slice(0, 12);
  const result = await call("edit", { action: "create", name: createName.value.trim(), inputs: [], steps: [{ id: createStepId.value, kind: "agent", title: t("agentWorkflow.firstStepTitle"), task: createTask.value.trim(), ...(createOutput.value.trim() ? { output_file: createOutput.value.trim() } : {}) }] });
  if (result?.workflow) { showDeleted.value = false; createOpen.value = false; createName.value = ""; createTask.value = ""; createOutput.value = ""; createStepId.value = ""; await chooseWorkflow(result.workflow.id); }
}
async function start() {
  const flow = workflow.value;
  if (!flow || !hasRunSource.value || !canRun.value || !inputOpen.value) return;
  const prepared = preparedRun.value, key = scope(), mine = epoch, intent = navigation, sessionId = props.sessionId;
  if (!prepared || prepared.action === "run_saved" && dataflow.value || prepared.definition.id !== flow.id || prepared.scope !== key || prepared.epoch !== mine || prepared.navigation !== intent || prepared.sessionId !== sessionId) return;
  const selectedFiles = workflowSelectedFiles(files.value);
  if (selectedFiles.length > 16) { error.value = t('agentWorkflow.inputFilesTooMany'); return; }
  const result = await call("run", {
    action: prepared.action, workflow_id: flow.id,
    expected_revision: prepared.definition.revision, expected_hash: prepared.definition.definition_hash,
    inputs: { ...inputs.value }, files: selectedFiles,
  });
  if (!current(key, mine) || intent !== navigation || flow.id !== workflowId.value || sessionId !== props.sessionId) return;
  if (result?.run && validAgentWorkflowId(result.run.id)) { inputOpen.value = false; chooseRun(result.run.id); notice.value = t("agentWorkflow.waiting"); }
}
const canEnableCurrent = computed(() => {
  const draft = workflow.value;
  return !!draft && !viewingSnapshot.value && !draft.archived && !draft.deleted && capabilities.value.enable === true
    && draft.enabled_version !== draft.definition_hash;
});
async function enableCurrentVersion() {
  const draft = workflow.value;
  if (!draft || !canEnableCurrent.value || editorDirty.value) return;
  const result = await call("enable", { action: "enable", workflow_id: draft.id,
    expected_revision: draft.revision, expected_hash: draft.definition_hash });
  if (!result?.workflow || runId.value) return;
  workflow.value = checkedWorkflow(result.workflow);
  notice.value = t("agentWorkflow.enabled");
  if (props.agentId) noteAssistantWorkChanged(props.agentId);
  void refresh();
}
async function enableReviewedTrial() {
  const draft = selectedTrialDraft.value, trial = run.value;
  if (!draft || capabilities.value.enable !== true || !trial || editorDirty.value) return;
  const result = await call("enable", { action: "enable", workflow_id: draft.id, run_id: trial.id,
    expected_revision: draft.revision, expected_hash: draft.definition_hash }, trial.source_session_id || null);
  if (!result || runId.value !== trial.id) return;
  if (result.workflow) workflow.value = checkedWorkflow(result.workflow);
  notice.value = t("agentWorkflow.enabled");
  noteAssistantWorkChanged(trial.agent_id);
  void refresh();
}
async function confirm(stepId = waitingStep.value?.id || "") {
  if (!run.value || capabilities.value.confirm !== true || !validAgentWorkflowId(stepId) || !waitingSteps.value.some(step => step.id === stepId)) return;
  const { id: rid, agent_id: aid } = run.value;
  const result = await call("confirm", { workflow_id: workflowId.value, run_id: rid, step_id: stepId, feedback: feedbackFor(stepId) }, run.value.source_session_id || props.sessionId);
  if (result && runId.value === rid) {
    noteAssistantWorkChanged(aid);
    feedback.value = ""; delete confirmationFeedback.value[stepId];
    if (result.run?.id === rid) run.value = checkedRun(result.run);
    void refresh();
  }
}
// "retry" makes a new run from the first node; "resume" goes on with this run
// from the node where it stopped, so the answer is the same run, shown at once.
async function control(action: "cancel" | "retry" | "resume") {
  // Asked again once the box closes: the run may have moved on meanwhile.
  const allowed = () => !!run.value && (action === "cancel" ? active.value : action === "retry" ? canRetry.value : canResume.value);
  if (!allowed()) return;
  const rid = run.value!.id, key = scope(), mine = epoch;
  const words = {
    cancel: [t("agentWorkflow.cancelQuestion"), t("agentWorkflow.cancelRun"), t("agentWorkflow.cancelConfirm")],
    retry: [t("agentWorkflow.retryQuestion"), t("agentWorkflow.retry"), t("agentWorkflow.retryConfirm")],
    resume: [t("agentWorkflow.resumeQuestion", { step: resumeFrom.value?.title || resumeFrom.value?.id || "" }), t("agentWorkflow.resume"), t("agentWorkflow.resumeConfirm")],
  }[action];
  try { await ElMessageBox.confirm(words[0]!, words[1]!, { confirmButtonText: words[2]!, cancelButtonText: t("agentWorkflow.cancel"), type: "warning" }); }
  catch { return; }
  if (!current(key, mine) || runId.value !== rid || !allowed()) return;
  const result = await call("run", { action, workflow_id: workflowId.value, run_id: rid });
  if (!result?.run) return;
  if (action === "retry") return chooseRun(result.run.id);
  if (result.run.id === rid && runId.value === rid) run.value = checkedRun(result.run);
  void refresh();
}
async function artifact(stepId: string) {
  if (!run.value || !stepId) return;
  const result = await call("read", { action: "artifact", workflow_id: workflowId.value, run_id: run.value.id, step_id: stepId });
  if (result) { artifactPath.value = result.path || stepId; artifactText.value = result.text || ""; artifactOpen.value = true; }
}
function reset() {
  deleteChoice.value?.answer(null);
  templateImportOpen.value = false;
  pickerWorkflowId.value = "";
  nodeContextReadings.value = {};
  showDeleted.value = false; deletingFlowId.value = ""; listReady.value = false; readError.value = "";
  nodeProcessOpen.value = false; nodeProcessStepId.value = "";
  clearRunInput();
  controlOpen.value = false; pendingOpen.value = false; emit("conversation", false);
  selectedStepId.value = ""; confirmationFeedback.value = {};
  ++epoch; ++request; ++navigation; abort?.abort(); clearTimeout(timer); workflows.value = []; workflow.value = null; runs.value = []; run.value = null; workflowId.value = pinned.value || ""; runId.value = ""; capabilities.value = {}; diagnostics.value = []; error.value = ""; notice.value = ""; loading.value = false; busy.value = false; feedback.value = ""; inputOpen.value = false; inputs.value = {}; files.value = ""; artifactOpen.value = false; artifactText.value = ""; artifactPath.value = ""; showProcess.value = false; editorDirty.value = false; createOpen.value = false; createName.value = ""; createTask.value = ""; createOutput.value = ""; createStepId.value = ""; selectionSeen = -1; operationKeys.clear();
}
if (props.standalone) {
  const unregister = registerStudioNavigationGuard(leaveEditor);
  const beforeUnload = (event: BeforeUnloadEvent) => {
    if (editorDirty.value) { event.preventDefault(); event.returnValue = true; }
  };
  onMounted(() => window.addEventListener("beforeunload", beforeUnload));
  onBeforeUnmount(() => { unregister(); window.removeEventListener("beforeunload", beforeUnload); });
}
function authenticationChanged() { ++authEpoch; ++activityAuthEpoch.value; reset(); if (props.visible) void refresh(); }
function requestedSelection() {
  if (!props.visible || !props.selection || props.selection.sequence === selectionSeen) return false;
  selectionSeen = props.selection.sequence; void chooseWorkflow(props.selection.workflowId, props.selection.runId); return true;
}
let liveSelectionSeen = "";
function receiveLiveUpdate() {
  const update = liveUpdate.value;
  if (!props.visible || !update || update.agentId !== props.agentId || update.sessionId !== props.sessionId) return false;
  const identity = `${update.sessionId}:${update.seq}`;
  if (identity === liveSelectionSeen) return false;
  liveSelectionSeen = identity;
  // Stay on an existing draft or frozen Run. A create/patch receipt selects a
  // workflow only while the panel is showing its list.
  if (!workflowId.value && ["create", "patch", "restore", "import_template"].includes(update.action)) void chooseWorkflow(update.workflowId);
  else void refresh();
  return true;
}
watch(() => props.agentId, () => { reset(); if (props.visible && bound() && !requestedSelection()) void refresh(); }, { immediate: true, flush: "sync" });
watch(() => props.visible, visible => { if (visible) { if (!requestedSelection() && !receiveLiveUpdate()) void refresh(); } else { clearRunInput(); ++request; abort?.abort(); clearTimeout(timer); loading.value = false; } });
watch([workflowId, () => props.visible], ([id, visible]) => { if (id || !visible) templateImportOpen.value = false; });
watch(liveUpdate, receiveLiveUpdate, { flush: "post" });
watch([workflowId, () => props.immersive, editorDirty], () => void nextTick(resizeWorkspace));
watch(() => props.selection?.sequence, requestedSelection);
watch([workflowId, runId, () => props.visible, () => props.sessionId], () => { pickerWorkflowId.value = ""; });
watch(() => pickerRuns.value.length, count => { if (!count) pickerWorkflowId.value = ""; });
watch(workflowId, () => { eventsOpen.value = false; });
watch(workflowId, id => emit("workspace", !!id), { immediate: true });
watch(() => props.toolRevision, () => { if (props.visible) void refresh(); });
watch(() => props.sessionId, clearRunInput, { flush: "sync" });
watch(() => activityStream.connection.value, connection => { if (connection === 'denied') { closeNodeProcess(); showProcess.value = false; } }, { flush: 'sync' });
watch(dataflow, enabled => {
  if (enabled && preparedRun.value?.action === "run_saved") clearRunInput();
}, { flush: "sync" });
watch(canRun, allowed => { if (!allowed) clearRunInput(); }, { flush: "sync" });
watch(() => props.conversationOpen, value => { if (value) { showProcess.value = false; controlOpen.value = false; } });
watch(() => waitingSteps.value.length, count => { if (!count) pendingOpen.value = false; });
watch(() => run.value?.status, status => { if (status === "waiting_confirmation") showProcess.value = false; if (status && notice.value === t("agentWorkflow.waiting")) notice.value = ""; });
// A stop's note says the runs are still exiting; once none is left it would be stale.
watch(() => !!workflow.value && hasActiveRuns(workflow.value.id), unfinished => { if (!unfinished && notice.value === t("agentWorkflow.cancelling")) notice.value = ""; });
watch(() => `${run.value?.id || ""}:${waitingStep.value?.id || ""}`, () => { feedback.value = ""; });
watch([workflowId, runId], () => { clearRunInput(); pendingOpen.value = false; selectedStepId.value = ""; confirmationFeedback.value = {}; }, { flush: "sync" });
watch(() => {
  const target = props.selection;
  return target?.stepId && target.workflowId === workflowId.value && target.runId === run.value?.id &&
    waitingSteps.value.some(step => step.id === target.stepId) ? target : null;
}, target => { if (target?.stepId) focusConfirmation(target.stepId); }, { flush: "post" });
watch(() => run.value?.id, id => {
  if (!id || !run.value) return;
  if (run.value.node_test) {
    showProcess.value = false; emit('conversation', false);
    const stepId = run.value.node_test.step_id;
    void nextTick(() => focusStep(stepId));
  } else if (["queued", "running"].includes(run.value.status) && containsAgent(run.value.definition)) { showProcess.value = true; emit("conversation", false); }
});
onMounted(() => {
  window.addEventListener("pogo:auth-changed", authenticationChanged); window.addEventListener("resize", resizeWorkspace);
  if (typeof ResizeObserver !== "undefined") {
    frameObserver = new ResizeObserver(resizeWorkspace);
    if (sheetFrame.value) frameObserver.observe(sheetFrame.value);
    if (floatingHeader.value) frameObserver.observe(floatingHeader.value);
  }
  resizeWorkspace(); receiveLiveUpdate();
});
onBeforeUnmount(() => { disposed = true; reset(); frameObserver?.disconnect(); window.removeEventListener("pogo:auth-changed", authenticationChanged); window.removeEventListener("resize", resizeWorkspace); });
</script>

<template>
  <section ref="sheetFrame" class="agent-workflow-sheet" :class="{ 'af-workspace': workflowId }" :style="{ '--af-process-height': processHeight + 'px', '--af-top-inset': topInset + 'px' }" data-testid="agent-workflow-sheet" :data-agent-id="agentId" @keydown.esc="workspaceEscape">
    <header ref="floatingHeader" class="af-head" :class="{ 'af-head-floating': workflowId }">
      <PgIconButton v-if="workflowId && !pinned" :label="t('agentWorkflow.back')" @click="back"><ChevronLeft /></PgIconButton>
      <div class="af-heading">
        <h2><template v-if="standalone && !standalone.embedded && !workflowId">{{ standalone.agentName }} · </template>{{ workflow ? run?.definition.name || workflow.name : t('agentWorkflow.title') }}</h2>
        <WorkflowListenerStatus v-if="workflow && showListener && agentId" :agent-id="agentId" :workflow-id="workflow.id" :published="publishedDataflow" :visible="visible" />
        <button v-if="run" type="button" class="af-run-heading-meta" v-tip="currentRunSummary" data-testid="workflow-header-run-status" @click="focusCurrentRun">
          <AgentWorkflowRunBadge :status="selectedRunStatus" :stale="active && !activityStream.connected.value" /><span>{{ currentRunSummary }}</span>
        </button>
      </div>
      <template v-if="workflow">
        <button v-if="currentFlowActivity && (currentFlowActivity.active > 1 || currentFlowActivity.preferred.id !== run?.id)" type="button" class="af-live-run-link" v-tip="runOverview?.stale.value ? statusCopy.syncing : statusCopy.viewActive" data-testid="workflow-open-active-run" @click="openActiveRun()">
          <AgentWorkflowRunBadge :status="overviewStatus(currentFlowActivity)" :count="currentFlowActivity.active" :stale="runOverview?.stale.value" />
        </button>
        <button v-if="canEnableCurrent" type="button" class="af-action" data-testid="enable-current-version"
          :aria-label="t('mcpEvents.enableVersion')" v-tip="t('mcpEvents.enableVersion')" :disabled="busy || editorDirty" @click="enableCurrentVersion">
          <Upload /><span>{{ t('mcpEvents.enableVersion') }}</span>
        </button>
        <button v-if="selectedTrialDraft && capabilities.enable" type="button" class="af-action" data-testid="enable-reviewed-trial"
          :aria-label="t('agentWorkflow.enable')" v-tip="t('agentWorkflow.enable')" :disabled="busy || editorDirty" @click="enableReviewedTrial">
          <Upload /><span>{{ t('agentWorkflow.enable') }}</span>
        </button>
        <button v-if="viewingSnapshot" type="button" class="af-action" :aria-label="t('agentWorkflow.backToFlow')" v-tip="t('agentWorkflow.backToFlow')" :disabled="busy" @click="chooseRun('')">
          <ChevronLeft /><span>{{ t('agentWorkflow.backToFlow') }}</span>
        </button>
        <button v-else-if="editorDirty && canEdit" type="button" class="af-primary af-action" data-testid="workflow-save-draft"
          :aria-label="t(editorStatus.saving ? 'agentWorkflowCanvas.saving' : 'agentWorkflowCanvas.save')" v-tip="t('agentWorkflowCanvas.save')" :disabled="busy || !editorStatus.canSave" @click="editor?.save?.()">
          <Check /><span>{{ t(editorStatus.saving ? 'agentWorkflowCanvas.saving' : 'agentWorkflowCanvas.save') }}</span>
        </button>
        <button v-else-if="canRun && !dataflow" type="button" class="af-primary af-action" data-testid="workflow-run-saved" :aria-label="t('agentWorkflow.runSaved')"
          :disabled="busy || !hasRunSource" v-tip="hasRunSource ? t('agentWorkflow.runSaved') : t('agentWorkflow.noSession')" @click="prepareRun()">
          <Play /><span>{{ t('agentWorkflow.runSaved') }}</span>
        </button>
        <button ref="controlLauncher" type="button" class="af-history-trigger" :aria-expanded="controlOpen" :aria-label="t('agentWorkflow.history')" v-tip="t('agentWorkflow.history')" data-testid="workflow-history-toggle" @click="controlOpen ? closeControl() : openControl()"><Clock /></button>
        <PgIconButton v-if="!standalone && !compactToolbar" :label="t('agentWorkflow.conversation')" :active="conversationOpen" :aria-pressed="!!conversationOpen" @click="toggleConversation"><Chat /></PgIconButton>
        <PgIconButton v-if="!standalone && !compactToolbar" :label="t(immersive ? 'agentWorkflow.exitImmersive' : 'agentWorkflow.enterImmersive')" :aria-pressed="!!immersive" data-testid="workflow-immersive-mode" @click="emit('immersive', !immersive)"><component :is="immersive ? FitScreen : FullScreen" /></PgIconButton>
        <PgMenu :items="workflowActions" placement="bottom-end" @select="workflowAction">
          <template #trigger="{ props: bind }"><PgIconButton v-bind="bind" :label="t('agentWorkflow.moreActions')"><More /></PgIconButton></template>
        </PgMenu>
      </template>
      <PgIconButton v-else :size="28" :label="t('agentWorkflow.refresh')" :disabled="loading" @click="refresh"><Refresh /></PgIconButton>
      <PgIconButton v-if="!standalone" :size="workflowId ? 32 : 28" :label="t('agentWorkflow.close')" @click="emit('close')"><Close /></PgIconButton>
    </header>
    <div v-if="!workflowId" class="af-list-body">
      <p v-if="!templateImportOpen && (error || readError)" class="af-error" role="alert">{{ error || readError }}</p><p v-if="notice" class="af-note" role="status">{{ notice }}</p>
      <p v-if="capabilities.reason || capabilities.missing_tools?.length" class="af-capability">{{ capabilities.reason || t('agentWorkflow.disabled') }}</p>
      <div class="af-library-tools">
        <button v-if="showDeleted" type="button" class="af-text-button" :disabled="!!deletingFlowId" @click="setDeletedView(false)"><ChevronLeft />{{ t('agentWorkflow.backToWorkflows') }}</button>
        <button v-else type="button" class="af-action af-primary" data-testid="workflow-create" :disabled="busy || capabilities.edit !== true" @click="createOpen = true"><Plus />{{ t('agentWorkflow.newFlow') }}</button>
        <button v-if="!showDeleted && templatesSupported && capabilities.edit" type="button" class="af-action" data-testid="workflow-import-template" :disabled="busy" @click="error = ''; templateImportOpen = true"><Upload />{{ t('agentWorkflowTemplate.import') }}</button>
        <button v-if="!showDeleted" type="button" class="af-text-button" :disabled="busy || !!deletingFlowId" data-testid="workflow-deleted-toggle" @click="setDeletedView(true)"><Delete />{{ t('agentWorkflow.removedFlows') }}</button>
        <button v-if="showDeleted && capabilities.edit && visibleWorkflows.length" type="button" class="af-text-button af-danger-text" data-testid="workflow-purge-all" :disabled="!removedIdle || !purgeTargets.length" @click="purgeRemoved"><Delete />{{ t('agentWorkflow.purgeAll') }}</button>
      </div>
      <p v-if="showDeleted" class="af-note" data-testid="workflow-deleted-hint">{{ t('agentWorkflow.removedHint') }}</p>
      <p v-if="runOverview?.stale.value" class="af-note af-status-sync" role="status">{{ runOverview.connection.value === 'denied' ? statusCopy.denied : statusCopy.syncing }}</p>
      <p v-else-if="runOverview?.connection.value === 'loading'" class="af-note" role="status">{{ statusCopy.loading }}</p>
      <div v-if="!listReady && loading && !readError" class="af-list af-list-loading" role="status" :aria-label="t('common.loading')">
        <div v-for="slot in 3" :key="slot" class="af-list-skeleton" aria-hidden="true"><i/><span/><span/></div>
      </div>
      <PgEmpty v-else-if="!visibleWorkflows.length && !error && !readError" flush class="af-nothing" role="status" :icon="showDeleted ? Delete : Workflow" :body="t(showDeleted ? 'agentWorkflow.noRemoved' : 'agentWorkflow.emptyLibrary')" />
      <div v-else class="af-list" data-testid="workflow-library">
        <article v-for="flow in visibleWorkflows" :key="flow.id" class="af-flow">
          <div class="af-flow-row">
            <button type="button" class="af-flow-open" @click="chooseWorkflow(flow.id)">
              <span class="af-flow-mark" aria-hidden="true"><Workflow /></span>
              <span class="af-flow-copy">
                <strong>{{ flow.name }}</strong>
                <span class="af-flow-desc" v-if="flow.description">{{ flow.description }}</span>
                <span class="af-flow-meta"><span>{{ t('agentWorkflow.stepCount', { n: flow.steps.length }) }}</span><template v-if="flow.updated_at"><span aria-hidden="true">·</span><time>{{ date(flow.updated_at) }}</time></template><span v-if="flow.deleted || flow.archived">{{ t(flow.deleted ? 'agentWorkflow.deleted' : 'agentWorkflow.archived') }}</span></span>
              </span>
              <ChevronRight class="af-row-arrow" aria-hidden="true" />
            </button>
            <!-- Removed workflows go one by one here, or all at once above. -->
            <PgIconButton v-if="showDeleted && capabilities.edit" class="af-flow-purge" :size="28" data-testid="workflow-purge-row" :data-workflow-id="flow.id"
              :label="t('agentWorkflow.purgeNamed', { name: flow.name })" :tip="hasActiveRuns(flow.id) ? t('agentWorkflow.deleteActiveHint') : undefined"
              :disabled="!removedIdle || hasActiveRuns(flow.id)" @click="purgeWorkflow(flow)"><Delete /></PgIconButton>
          </div>
          <button v-if="flowActivity(flow.id)" type="button" class="af-flow-live" data-testid="workflow-list-active-run" v-tip="runOverview?.stale.value ? statusCopy.syncing : statusCopy.viewActive" @click="openActiveRun(flow.id)"><AgentWorkflowRunBadge :status="overviewStatus(flowActivity(flow.id)!)" :count="flowActivity(flow.id)!.active" :stale="runOverview?.stale.value" /><span>{{ statusCopy.viewActive }} ↗</span></button>
        </article>
      </div>
    </div>
    <template v-else>
      <div v-if="workflow" class="af-canvas-host">
        <AgentWorkflowEditor v-if="!runId || run" :standalone="!!standalone" :key="editorKey" ref="editor" :definition="workflow" :run="run" :activities="nodeActivities" :context-reading="observedContextReading" :resource-catalog="resourceCatalog.catalog.value || undefined" :resources-loading="resourceCatalog.loading.value" :resources-error="resourceCatalog.error.value ? t('agentWorkflowCanvas.resourcesUnavailable') : ''" :capabilities="capabilities" :agent-id="agentId!" :session-id="sessionId" :visible="visible" :conversation-open="conversationOpen" :controls-open="controlOpen" :process-open="showProcess" :top-inset="topInset" :left-inset="72" :bottom-inset="bottomInset" @saved="savedDefinition" @event-bindings="eventsOpen = true" @dirty="editorDirty = $event" @intent="editorIntent" @artifact="artifact" @select="selectStep" @process="nodeProcessChanged" @refresh-resources="resourceCatalog.refresh" @test-node="testCodeNode">
          <template #node-process="{ step: observedStep, stepRun: observedResult }">
            <div class="af-node-execution" data-testid="workflow-node-execution" :data-step-id="observedStep.id">
              <nav v-if="processSteps.length > 1" class="af-parallel-switch" :aria-label="t('agentWorkflow.nodeProcessSwitch')">
                <button v-for="item in processSteps" :key="item.id" type="button" :aria-pressed="observedStep.id === item.id" @click="focusStep(item.id)">{{ item.title }}<span>{{ state(item.status) }}</span></button>
              </nav>
              <TaskSessionResult v-if="nodeExecutionSession(observedStep.id) && (hasNodeSessions || observedResult?.active_run_id)" :key="`${agentId}:${run!.id}:${observedStep.id}:${nodeExecutionSession(observedStep.id)}`" compact :session-id="nodeExecutionSession(observedStep.id)" :active-run-id="observedResult?.active_run_id" :agent-id="agentId!" :workflow-id="workflowId" :workflow-run-id="run!.id" :visible="visible && nodeProcessOpen && nodeProcessStepId === observedStep.id" :title="observedStep.title || observedStep.id" hide-context-ring @context="(usage, source) => setNodeContext(observedStep.id, usage, source)" @close="closeNodeProcess" />
              <p v-else class="af-note af-node-preparing">{{ t(nodeExecutionSession(observedStep.id) ? 'agentWorkflow.legacyNodeProcessMissing' : 'agentWorkflow.nodePreparing') }}</p>
            </div>
          </template>
          <template #confirmation="{ step: confirmationStep }">
            <section v-if="waitingSteps.some(item => item.id === confirmationStep.id)" class="af-confirm" data-testid="agent-workflow-confirmation" :data-step-id="confirmationStep.id">
              <h3>{{ confirmationStep.title || t('agentWorkflow.confirmation') }}</h3>
              <MarkdownView v-if="stepResult(confirmationStep.id)?.summary" :source="stepResult(confirmationStep.id)!.summary!" passive /><p v-else>{{ confirmationStep.prompt }}</p>
              <p class="af-note">{{ t('agentWorkflow.confirmationHint') }}</p><label :for="`agent-workflow-feedback-${confirmationStep.id}`">{{ t('agentWorkflow.feedback') }}</label>
              <textarea :id="`agent-workflow-feedback-${confirmationStep.id}`" :value="feedbackFor(confirmationStep.id)" @input="setFeedback(confirmationStep.id, ($event.target as HTMLTextAreaElement).value)" rows="3" maxlength="16000" :disabled="busy || capabilities.confirm !== true" />
              <div class="af-toolbar"><button type="button" class="af-primary" data-testid="agent-workflow-continue" :disabled="busy || capabilities.confirm !== true" @click="confirm(confirmationStep.id)">{{ t('agentWorkflow.continue') }}</button><button type="button" :disabled="busy || capabilities.run !== true" @click="control('cancel')">{{ t('agentWorkflow.stopHere') }}</button></div>
            </section>
          </template>
        </AgentWorkflowEditor>
        <p v-else-if="!readError" class="af-loading" role="status">{{ t('agentWorkflow.loadingRun') }}</p>
      </div>
      <p v-else-if="!readError" class="af-loading" role="status">{{ t('common.loading') }}</p>
      <div v-if="workflow?.deleted || error || readError || notice || capabilities.reason || capabilities.missing_tools?.length || diagnostics.length" class="af-notices" :class="{ 'af-notices-passive': !error && !readError && !diagnostics.length }">
        <p v-if="workflow?.deleted" class="af-note" role="status">{{ t('agentWorkflow.deletedHint') }}</p>
        <p v-if="error || readError" class="af-error" role="alert">{{ error || readError }}</p><p v-if="notice" class="af-note" role="status">{{ notice }}</p>
        <p v-if="capabilities.reason || capabilities.missing_tools?.length" class="af-capability">{{ capabilities.reason || t('agentWorkflow.disabled') }}</p>
        <WorkflowDiagnostics v-if="diagnostics.length" class="af-diagnostics" :diagnostics="diagnostics" domain="agentWorkflow" />
      </div>
      <div v-if="workflow && controlOpen" ref="historyPanel" class="af-history-panel" tabindex="-1" @wheel.stop @pointerdown.stop>
        <AgentWorkflowRunHistory :runs="runs" :selected="run" :busy="busy" @close="closeControl" @run="chooseRun" />
      </div>
      <div v-if="run" class="af-run-status" :style="{ bottom:(showProcess ? processHeight + 32 : 18)+'px' }" data-testid="agent-workflow-run-status">
        <AgentWorkflowRunBadge :status="selectedRunStatus" /><span v-if="active" class="af-activity-link" :class="{ stale: !activityStream.connected.value }" role="status">{{ t(activityStream.connected.value ? 'agentWorkflow.activityLive' : activityStream.connection.value === 'connecting' ? 'agentWorkflow.activityConnecting' : activityStream.connection.value === 'denied' ? 'agentWorkflow.activityUnavailable' : 'agentWorkflow.activityReconnecting') }}</span><button v-if="activityStream.connection.value === 'denied'" type="button" @click="activityStream.refresh">{{ t('agentWorkflow.retryActivity') }}</button><span v-if="run.trial" class="af-badge">{{ t(run.node_test ? 'agentWorkflow.nodeTestLabel' : 'agentWorkflow.testLabel') }}</span>
        <button v-if="waitingSteps.length" type="button" class="af-confirm-link" :aria-expanded="pendingOpen" @click="pendingOpen = !pendingOpen">{{ t('agentWorkflow.pendingCount',{n:waitingSteps.length}) }} ⌄</button>
        <div v-if="pendingOpen && waitingSteps.length" class="af-pending-panel" :aria-label="t('agentWorkflow.pendingNodes')"><button v-for="pending in waitingSteps" :key="pending.id" type="button" @click="focusConfirmation(pending.id)">{{ pending.title || pending.id }}</button></div>
        <button type="button" :aria-expanded="showProcess" @click="toggleProcess">{{ t('agentWorkflow.processTitle') }}</button>
        <button v-if="active" type="button" :disabled="busy || capabilities.run !== true || run.cancel_requested" @click="control('cancel')">{{ t('agentWorkflow.cancelRun') }}</button><template v-else-if="canRetry"><button v-if="canResume" type="button" :disabled="busy || !canRun" data-testid="workflow-resume" @click="control('resume')">{{ t('agentWorkflow.resume') }}</button><button type="button" :disabled="busy || !canRun" data-testid="workflow-retry" @click="control('retry')">{{ t('agentWorkflow.retry') }}</button></template>
        <span v-if="run.cancel_requested" class="af-note">{{ t('agentWorkflow.cancelling') }}</span><span v-if="run.status === 'interrupted'" class="af-note">{{ interruptedHint }}</span><span v-if="run.error" class="af-error">{{ run.error }}</span>
      </div>
      <section v-if="run && showProcess" class="af-process-drawer" :aria-label="t('agentWorkflow.processTitle')" data-testid="agent-workflow-process-drawer" @wheel.stop>
        <header><strong>{{ t('agentWorkflow.processTitle') }}</strong><small>{{ run.id.slice(-8) }}</small><TaskContextRing :reading="processContextReading" /><button type="button" :aria-label="t('agentWorkflow.processClose')" @click="showProcess = false">×</button></header>
        <div v-if="processSteps.length" class="af-node-process" data-testid="agent-workflow-node-process"><div class="af-toolbar"><button v-for="item in processSteps" :key="item.id" type="button" :class="{ 'af-primary':processStep?.id === item.id }" :aria-pressed="processStep?.id === item.id" @click="chooseProcessStep(item.id)">{{ item.title }} · {{ state(item.status) }}</button></div></div>
        <TaskSessionResult v-if="processSessionId" :key="`${agentId}:${run.id}:${processSessionId}:${processActiveRunId || ''}`" compact :active-run-id="processActiveRunId" :session-id="processSessionId" :agent-id="agentId!" :workflow-id="workflowId" :workflow-run-id="run.id" :visible="visible && showProcess" :title="processStep ? processStep.title + ' · ' + state(processStep.status) : state(run.status)" hide-context-ring @context="(usage, source) => setNodeContext(processStep?.id || selectedStepId, usage, source)" @close="showProcess = false" />
        <p v-else class="af-note">{{ t('agentWorkflow.chooseAgentProcess') }}</p>
      </section>
    </template>
    <el-dialog :model-value="!!pickerWorkflowId" :title="t('agentWorkflow.chooseRun')" width="min(480px, 92vw)" append-to-body destroy-on-close @update:model-value="pickerWorkflowId = ''">
      <ul v-if="pickerWorkflowId" class="af-run-picker" data-testid="workflow-active-run-picker">
        <li v-for="item in pickerRuns" :key="item.id">
          <button type="button" class="af-run-option" data-testid="workflow-active-run-option" :data-run-id="item.id" @click="selectActiveRun(item.id)">
            <span class="af-run-option-time">
              <span>{{ t(item.started_at ? 'tasks.startedAt' : 'tasks.queuedAt') }}</span>
              <time :datetime="new Date(item.started_at || item.created_at).toISOString()">{{ runTimeFormat.format(item.started_at || item.created_at) }}</time>
            </span>
            <AgentWorkflowRunBadge :status="item.cancel_requested ? 'cancelling' : item.status" :stale="runOverview?.stale.value" />
            <small>{{ t('agentWorkflow.runId') }} · {{ item.id }}</small>
          </button>
        </li>
      </ul>
    </el-dialog>
    <WorkflowTemplateImport v-model="templateImportOpen" :busy="busy" :error="error" @import="importTemplate" />
    <WorkflowDeleteDialog :name="deleteChoice?.flow.name ?? null" @keep="deleteChoice?.answer('keep')" @purge="deleteChoice?.answer('purge')" @close="deleteChoice?.answer(null)" />
    <el-dialog v-model="createOpen" :title="t('agentWorkflow.newFlow')" width="min(560px, 92vw)" append-to-body :close-on-click-modal="false">
      <form class="af-form" @submit.prevent="createWorkflow">
        <label><span>{{ t('agentWorkflow.flowName') }}</span><input v-model="createName" required maxlength="160" :placeholder="t('agentWorkflow.flowNamePlaceholder')" /></label>
        <label><span>{{ t('agentWorkflow.firstTask') }}</span><textarea v-model="createTask" required maxlength="32000" rows="4" :placeholder="t('agentWorkflow.firstTaskPlaceholder')" /></label>
        <details class="af-form-more"><summary>{{ t('agentWorkflow.firstOutput') }}</summary><input v-model="createOutput" :aria-label="t('agentWorkflow.firstOutput')" maxlength="1024" placeholder="notes.md" /></details>
        <p v-if="error" class="af-error" role="alert">{{ error }}</p>
        <button type="submit" class="af-primary" :disabled="busy || !createName.trim() || !createTask.trim() || capabilities.edit !== true">{{ t('agentWorkflow.createAndEdit') }}</button>
      </form>
    </el-dialog>
    <el-dialog v-model="inputOpen" :title="preparedRun?.definition.name || t('agentWorkflow.inputTitle')" width="min(520px, 92vw)" append-to-body :close-on-click-modal="false">
      <p v-if="preparedRun?.action === 'trial'" class="af-note">{{ t('mcpEvents.trialHint') }}</p>
      <p class="af-note">{{ t(runInputNotice) }}</p>
      <p v-if="runInputApprovalMode" class="af-note" data-testid="workflow-run-input-approval">{{ t('agentWorkflow.runPermission', { mode: t(`policyPicker.modes.${runInputApprovalMode}.label`) }) }}</p>
      <form class="af-form" @submit.prevent="start">
        <div class="af-run-fields"><AgentWorkflowRunInputs v-model="inputs" v-model:files="files" :fields="inputFields" :catalog="resourceCatalog.catalog.value" :loading="resourceCatalog.loading.value" :error="resourceCatalog.error.value" :disabled="busy" @refresh="resourceCatalog.refresh" /></div>
        <p v-if="error" class="af-error" role="alert">{{ error }}</p>
        <button type="submit" class="af-primary" :disabled="busy || !hasRunSource">{{ t(preparedRun?.action === 'trial' ? 'mcpEvents.trial' : 'agentWorkflow.runNow') }}</button>
      </form>
    </el-dialog>
    <el-dialog v-model="eventsOpen" :title="t('mcpEvents.title')" width="min(640px, 95vw)" append-to-body destroy-on-close>
      <WorkflowEventBindings v-if="eventsOpen && visible && agentId && workflowId" :key="agentId + workflowId" :agent-id="agentId" :workflow-id="workflowId" :published="!!workflow?.enabled_version" :published-version="workflow?.enabled_version" @run="id => { eventsOpen = false; chooseRun(id); }" />
    </el-dialog>
    <el-dialog v-model="artifactOpen" :title="artifactPath || t('agentWorkflow.artifactTitle')" width="min(820px, 94vw)" append-to-body><MarkdownView :source="artifactText" passive /></el-dialog>
  </section>
</template>


<style scoped>
.af-run-picker{display:grid;gap:8px;max-height:55vh;overflow-y:auto;margin:0;padding:2px;list-style:none}
.af-run-option{display:flex;align-items:center;flex-wrap:wrap;gap:4px 10px;width:100%;padding:10px 12px;text-align:start;color:var(--el-text-color-primary);font:inherit;background:var(--el-bg-color);border:1px solid var(--el-border-color);border-radius:var(--el-border-radius-base);cursor:pointer}
.af-run-option:hover,.af-run-option:focus-visible{border-color:var(--el-color-primary);background:var(--el-fill-color-light)}
.af-run-option-time{display:flex;align-items:baseline;flex-wrap:wrap;gap:4px;margin-inline-end:auto;font-variant-numeric:tabular-nums}
.af-run-option-time>span,.af-run-option small{color:var(--el-text-color-secondary);font-size:var(--pg-font-note)}
.af-run-option small{flex-basis:100%;overflow-wrap:anywhere}
.agent-workflow-sheet{height:100%;min-height:0;min-width:0;position:relative;display:flex;flex-direction:column;overflow:hidden;container-type:inline-size;color:var(--el-text-color-primary);background:var(--el-bg-color);font-size:0.8125rem}
.af-workspace{background:var(--el-fill-color-extra-light)}
/* The list's head is the head every right-side panel has (ui-details 41): 44 high, 12 from the left, 8 from
   the right, a hairline under it, the title 14/600, 28-square buttons. It was 61 high with a mark and a 16px title. */
.af-head {
  z-index: 20; display: flex; flex: none; align-items: center; gap: 4px;
  min-width: 0; height: 44px; box-sizing: border-box; padding: 0 8px 0 12px; border-bottom: 1px solid var(--el-border-color-extra-light); background: var(--el-bg-color);
}
.af-head:not(.af-head-floating) .af-heading { margin-inline: 0; }
.af-head:not(.af-head-floating) :deep(.pg-iconbtn:not(:hover, .is-active)) { color: var(--el-text-color-secondary); }
.af-head-floating {
  position: absolute; inset: 10px 10px auto; flex-wrap: nowrap; white-space: nowrap;
  height: auto; padding: 6px 8px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-card);
  box-shadow: var(--el-box-shadow-lighter);
}
.af-heading { flex: 1; min-width: 0; margin-inline: 3px; }
.af-heading h2 { overflow: hidden; margin: 0; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 600; text-overflow: ellipsis; white-space: nowrap; }
.af-head-floating .af-heading { display: flex; align-items: center; gap: 4px; overflow: hidden; }
.af-head-floating h2 { min-width: 0; font-size: var(--pg-font-ui); }
.af-head-floating .af-action { flex: none; max-width: 20cqw; }
.af-head-floating .af-action span { overflow: hidden; text-overflow: ellipsis; }
.af-head-floating .af-action svg { flex: none; }
.af-head-floating .af-live-run-link, .af-head-floating .af-history-trigger { flex: none; }
.af-head-floating .af-run-heading-meta { min-width: 0; overflow: hidden; }
/* Nothing yet: the shared empty place, under the toolbar. The sheet already keeps 16 from its edge. */
.af-nothing { margin: 12px 0 16px; }
.af-flow-mark { display: grid; place-items: center; flex: none; }
.af-flow-mark svg { width: 19px; height: 19px; }
.af-note, .af-flow-meta { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: 1.6; }
.agent-workflow-sheet button:where(:not(.pg-iconbtn)), .af-form button {
  font: inherit; font-size: var(--pg-font-note); border: 1px solid var(--el-border-color); background: var(--el-bg-color);
  color: var(--el-text-color-regular); padding: 6px 9px; border-radius: var(--pg-radius-control); cursor: pointer;
}
.agent-workflow-sheet button:disabled, .af-form button:disabled { opacity: .5; cursor: default; }
.agent-workflow-sheet button:focus-visible, .af-form button:focus-visible, .af-form summary:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
.agent-workflow-sheet .af-primary, .af-form .af-primary { color: var(--pg-on-solid); background: var(--pg-solid); border-color: var(--pg-solid); }
.agent-workflow-sheet .af-primary:hover:not(:disabled), .af-form .af-primary:hover:not(:disabled) { background: var(--pg-solid-hover); }
.af-action, .af-text-button { display: inline-flex; align-items: center; justify-content: center; gap: 5px; min-height: 32px; white-space: nowrap; }
.af-action svg, .af-text-button svg { width: 15px; height: 15px; }
.agent-workflow-sheet .af-history-trigger { display: grid; place-items: center; padding: 0; width: 32px; height: 32px; border: 0; background: transparent; }
.af-history-trigger svg { width: 16px; height: 16px; }
.agent-workflow-sheet .af-history-trigger:is(:hover,[aria-expanded="true"]) { background: var(--el-fill-color-light); }
.af-history-panel { position: absolute; z-index: 32; top: var(--af-top-inset); right: 12px; width: min(320px, calc(100% - 24px)); max-height: calc(100% - var(--af-top-inset) - 24px); min-height: 0; display: grid; outline: 0; }
.agent-workflow-sheet .af-run-heading-meta, .agent-workflow-sheet .af-live-run-link { display: inline-flex; align-items: center; gap: 5px; max-width: 100%; padding: 0; border: 0; background: none; text-align: start; }
.af-run-heading-meta > span:last-child { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--pg-font-note); color: var(--el-text-color-secondary); }
.af-run-heading-meta :deep(.aw-run-badge) { flex: none; padding: 1px 5px; }
.af-list-body { min-height: 0; overflow: auto; overscroll-behavior: contain; padding: 0 16px 20px; scrollbar-width: thin; }
.af-library-tools { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; margin: 14px 0; }
.af-library-tools [data-testid="workflow-deleted-toggle"], .af-library-tools [data-testid="workflow-purge-all"] { margin-inline-start: auto; }
.agent-workflow-sheet .af-text-button { border: 0; background: transparent; color: var(--el-text-color-secondary); }
.af-text-button:hover { color: var(--el-text-color-primary); }
/* 彻底删除 cannot be taken back: red words, never a solid red button (base/PgButton.vue).
   After the text button's own colours, which it has to win over at rest too. */
.agent-workflow-sheet .af-danger-text, .agent-workflow-sheet .af-danger-text:hover:not(:disabled) { color: var(--pg-danger-text); }
.af-toolbar { display: flex; align-items: center; gap: 7px; flex-wrap: wrap; margin: 10px 0; }
.af-list { display: grid; grid-template-columns: repeat(auto-fill,minmax(min(100%, 270px), 1fr)); align-items: start; gap: 10px; }
.af-list-skeleton { display: grid; grid-template-columns: 32px minmax(0, 1fr); align-items: center; gap: 6px 12px; min-height: 40px; padding: 14px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-card); }
.af-list-skeleton > * { display: block; background: var(--el-fill-color); border-radius: var(--pg-radius-control); animation: var(--pg-skeleton); }
.af-list-skeleton i { grid-row: span 2; width: 32px; height: 32px; }
.af-list-skeleton span { width: 60%; height: 10px; }
.af-list-skeleton span:last-child { width: 36%; }
.af-flow { min-width: 0; overflow: hidden; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-card); transition: border-color var(--pg-dur-fast) var(--pg-ease); }
.af-flow:hover, .af-flow:focus-within { border-color: var(--el-border-color-darker); }
.af-flow-row { display: flex; align-items: center; min-width: 0; }
.agent-workflow-sheet .af-flow-open { flex: 1; min-width: 0; width: 100%; display: flex; align-items: center; gap: 12px; padding: 14px; font-size: var(--pg-font-ui); text-align: start; border: 0; background: transparent; }
/* The row's own 彻底删除, beside the arrow that opens it: quiet until pointed at. */
.af-flow-purge { flex: none; margin-inline-end: 8px; }
.af-flow-purge:hover:not(:disabled), .af-flow-purge:focus-visible { color: var(--pg-danger-text); }
.agent-workflow-sheet .af-flow-open:focus-visible { outline-offset: -3px; }
.af-flow-mark { width: 32px; height: 32px; color: var(--pg-accent-text); border-radius: var(--pg-radius-control); background: var(--el-color-primary-light-9); }
.af-flow-copy { min-width: 0; flex: 1; display: grid; gap: 3px; }
.af-flow-copy strong { color: var(--el-text-color-primary); font-weight: 600; overflow-wrap: anywhere; }
.af-flow-desc { display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; color: var(--el-text-color-regular); font-size: var(--pg-font-note); }
.af-flow-meta { display: flex; align-items: center; gap: 5px; flex-wrap: wrap; font-variant-numeric: tabular-nums; }
.af-row-arrow { width: 14px; height: 14px; flex: none; color: var(--el-text-color-secondary); }
.agent-workflow-sheet .af-flow-live { display: flex; width: 100%; align-items: center; justify-content: space-between; gap: 6px; border: 0; border-top: 1px solid var(--el-border-color-lighter); border-radius: 0; background: var(--el-fill-color-extra-light); }
.af-flow-live > span:last-child { color: var(--pg-accent-text); }
.af-status-sync { color: var(--pg-warning-text); }
.af-badge { font-size: var(--pg-font-note); color: var(--el-text-color-secondary); background: var(--el-fill-color-light); padding: 3px 6px; border-radius: var(--pg-radius-tag); white-space: nowrap; }
.af-canvas-host { position: absolute; inset: 0; min-height: 0; min-width: 0; }
.af-loading { position: absolute; inset: 40% 16px auto; text-align:center; color:var(--el-text-color-secondary); font-size: var(--pg-font-note); }
.af-notices-passive { pointer-events: none; }
.af-notices{position:absolute;z-index:24;top:calc(var(--af-top-inset,87px) + 56px);left:88px;max-width:min(520px,calc(100% - 104px));max-height:28%;overflow:auto;box-sizing:border-box;background:var(--el-bg-color);border:1px solid var(--el-border-color-light);border-radius:var(--pg-radius-full);padding:0 12px;box-shadow:0 4px 18px rgb(0 0 0 / 9%)}
.af-error{color:var(--pg-danger-text);font-size:0.75rem;line-height:1.7;white-space:pre-wrap;overflow-wrap:anywhere}.af-capability{color:var(--pg-warning-text);font-size:0.75rem;line-height:1.7}.af-diagnostics{padding-left:18px;font-size:0.75rem;line-height:1.7}.af-diagnostics small{display:block;color:var(--el-text-color-secondary)}
.af-node-execution{display:flex;flex-direction:column;min-height:0;flex:1;height:100%;overflow:hidden}.af-node-execution>:deep(.task-session-result){flex:1;min-height:0;height:auto}.af-node-preparing{padding:12px}.af-parallel-switch{display:flex;gap:5px;overflow-x:auto;flex:none;padding:0 0 9px;margin-bottom:4px;scrollbar-width:thin}.af-parallel-switch button{display:flex;gap:6px;font-size:var(--pg-font-note);padding:5px 7px}.af-parallel-switch button[aria-pressed="true"]{color:var(--pg-accent-text);border-color:var(--el-color-primary-light-5);background:var(--el-color-primary-light-9)}.af-parallel-switch span{color:var(--el-text-color-secondary);font-size:var(--pg-font-note)}.af-activity-link{font-size:var(--pg-font-note);color:var(--pg-success-text)}.af-activity-link.stale{color:var(--pg-warning-text)}
.af-process-drawer>header{display:flex;align-items:center;gap:8px;min-width:0}.af-process-drawer>header>strong{flex:1;font-size:0.75rem}
.af-run-status{position:absolute;z-index:18;left:76px;display:flex;align-items:center;gap:7px;flex-wrap:wrap;max-width:calc(100% - 384px);max-height:none;overflow:visible;box-sizing:border-box;padding:8px 10px;border:1px solid var(--el-border-color-light);border-radius:var(--pg-radius-card);background:var(--el-bg-color);box-shadow:0 3px 15px rgb(0 0 0 / 9%);font-size:var(--pg-font-note)}.af-run-status .af-waiting{color:var(--pg-warning-text)}.af-run-status>.af-note,.af-run-status>.af-error{flex-basis:100%}.af-pending-panel{position:absolute;left:0;bottom:calc(100% + 8px);display:flex;flex-direction:column;gap:5px;min-width:180px;max-height:240px;overflow:auto;padding:8px;border:1px solid var(--el-border-color);border-radius:var(--pg-radius-card);background:var(--el-bg-color);box-shadow:0 5px 22px #0003}.af-pending-panel button{text-align:left}.af-confirm-link{border-color:var(--el-color-warning-light-5)!important;color:var(--pg-warning-text)!important}
.af-process-drawer{position:absolute;z-index:22;bottom:16px;left:16px;right:16px;height:var(--af-process-height);max-height:55%;display:flex;flex-direction:column;overflow:hidden;min-height:0;border:1px solid var(--el-border-color-light);border-radius:var(--pg-radius-card);background:var(--el-bg-color);box-shadow:0 8px 26px rgb(0 0 0 / 15%)}.af-process-drawer>header{padding:8px 12px;flex:none;border-bottom:1px solid var(--el-border-color-lighter)}.af-process-drawer>header>small{font-size:var(--pg-font-note);color:var(--el-text-color-secondary)}.af-node-process{flex:none;overflow:auto;max-height:66px;padding:0 10px}.af-node-process .af-toolbar{margin:6px 0;gap:5px}.af-node-process button{font-size:var(--pg-font-note);padding:4px 6px}.af-process-drawer>:deep(.task-session-result){flex:1;min-height:0;height:auto;max-height:none;overflow:auto;padding:0 10px;margin:0;border:0;border-radius:0}.af-process-drawer>.af-note{padding:12px}
.af-run-fields{max-height:min(60vh,580px);overflow:auto;overscroll-behavior:contain;padding:2px 4px 2px 1px;scrollbar-width:thin}
.af-confirm{margin:14px 0 6px;padding:12px;border:1px solid var(--el-color-primary-light-5);background:var(--el-color-primary-light-9);border-radius:var(--pg-radius-control)}.af-confirm h3{font-size:0.8125rem;margin:0 0 10px}.af-confirm label{display:block;font-size:0.75rem;margin:8px 0}.af-confirm textarea,.af-form input,.af-form textarea{box-sizing:border-box;width:100%;border:1px solid var(--el-border-color);border-radius:var(--pg-radius-tag);background:var(--el-bg-color);color:var(--el-text-color-primary);padding:8px;font:inherit;resize:vertical}.af-form{display:flex;flex-direction:column;gap:15px}.af-form label{display:flex;flex-direction:column;gap:7px}.af-form small{font-size:var(--pg-font-note);color:var(--el-text-color-secondary);line-height:1.7}.af-form button{align-self:flex-end}
.af-form-more summary { cursor: pointer; color: var(--el-text-color-secondary); }
.af-form-more input { margin-top: 8px; }
@container (max-width: 640px) {
  .af-head-floating { inset: 8px 8px auto; gap: 2px; }
  .af-head-floating .af-action { width: 32px; padding: 0; }
  .af-head-floating .af-action span, .af-run-heading-meta > span:last-child { display: none; }
  .af-live-run-link :deep(.aw-run-badge > span:not(:first-child)) { display: none; }
  .af-run-status { left: 8px; right: 8px; max-width: none; gap: 4px; }
  .af-notices { left: 10px; right: 10px; max-width: none; }
  .af-process-drawer { left: 8px; right: 8px; bottom: 8px; }
}
@media(prefers-reduced-motion:reduce){.af-flow{transition:none}}
</style>
