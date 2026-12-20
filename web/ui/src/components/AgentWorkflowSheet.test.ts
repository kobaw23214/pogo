import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { defineComponent, effectScope, h, nextTick, reactive, ref, type Component, type Ref } from "vue";
import type { TaskContextReading, TaskContextScope } from "@/agent/taskContextUsage";
import type { AgentWorkflowLocation } from "@/agent/agentWorkflowNavigation";
import type { AgentWorkflowUpdate } from "@/agent/agentWorkflowUpdates";
import type { AgentWorkflowCapabilities, AgentWorkflowDefinition, AgentWorkflowResponse, AgentWorkflowRun, AgentWorkflowRunStatusItem, AgentWorkflowTemplate } from "@/api/agentWorkflows";
import { downloadWorkflowTemplate } from "@/agent/agentWorkflowTemplate";
import { useAgentWorkflowRunStatus, type AgentWorkflowRunStatus } from "@/agent/useAgentWorkflowRunStatus";
import { click, clientComponent, find, flat, mountComponent, text, type HostNode } from "./websiteComponentTestHarness";
import AgentWorkflowRunBadge from "./agent-workflow/AgentWorkflowRunBadge.vue";

const host = vi.hoisted(() => ({
  list: vi.fn(), call: vi.fn(), target: vi.fn(), confirm: vi.fn(), confirmAction: vi.fn(), serial: 0,
  mounted: [] as (() => void)[], cleanup: [] as (() => void)[],
  updates: null as Ref<AgentWorkflowUpdate | null> | null,
  overview: null as AgentWorkflowRunStatus | null,
  activity: null as null | (() => Record<string, unknown>),
}));
vi.mock("vue", async original => ({
  ...await original<typeof import("vue")>(),
  onMounted: (fn: () => void) => host.mounted.push(fn),
  onBeforeUnmount: (fn: () => void) => host.cleanup.push(fn),
  provide: () => {},
  inject: (key: unknown, fallback: unknown) => typeof key === "symbol" && key.description === "agentWorkflowRunStatus" ? host.overview || fallback : host.updates || fallback,
  useSSRContext: () => ({ modules: new Set() }),
}));
vi.mock("vue-i18n", async original => ({ ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: (key: string) => key, locale: { value: "zh-CN" } }) }));
vi.mock("element-plus", () => ({ ElMessageBox: { confirm: host.confirm } }));
vi.mock("@/components/base/confirm", async original => ({ ...await original<typeof import("@/components/base/confirm")>(), confirmAction: host.confirmAction }));
vi.mock("@/api/mcpEvents", () => ({ mcpEvents: { target: host.target } }));
vi.mock("@/api/agentWorkflows", () => ({ agentWorkflowsApi: { list: host.list, call: host.call } }));
vi.mock("@/agent/agentWorkflowTemplate", async original => ({ ...await original<typeof import("@/agent/agentWorkflowTemplate")>(), downloadWorkflowTemplate: vi.fn() }));
vi.mock("@/agent/useAgentWorkflowActivity", () => ({ useAgentWorkflowActivity: (context: () => Record<string, unknown>) => { host.activity = context; return { snapshot: ref(null), connection: ref('idle'), connected: ref(false), error: ref(''), refresh: vi.fn() }; } }));
vi.mock("@/agent/useAgentWorkflowResources", () => ({ useAgentWorkflowResources: () => ({ catalog: ref(null), loading: ref(false), error: ref(''), refresh: vi.fn().mockResolvedValue(undefined) }) }));
vi.mock("@/utils/uuid", () => ({ randomUUID: () => `${String(++host.serial).padStart(8, "0")}-0000-4000-8000-000000000000` }));
vi.mock("./MarkdownView.vue", () => ({ default: {} }));
vi.mock("./TaskSessionResult.vue", () => ({ default: {} }));
vi.mock("./agent-workflow/AgentWorkflowEditor.vue", () => ({ default: {} }));
import AgentWorkflowSheet from "./AgentWorkflowSheet.vue";
import { treeEpoch } from "./fileTreeStore";

interface Controller {
  workflows: Ref<AgentWorkflowDefinition[]>;
  visibleWorkflows: Ref<AgentWorkflowDefinition[]>;
  showDeleted: Ref<boolean>;
  deletingFlowId: Ref<string>;
  canDelete(flow: AgentWorkflowDefinition): boolean;
  selectedTrialDraft: Ref<AgentWorkflowDefinition | null>;
  enableReviewedTrial(): Promise<void>;
  enableCurrentVersion(): Promise<void>;
  deleteWorkflow(flow?: AgentWorkflowDefinition): Promise<void>;
  deleteChoice: Ref<{ flow: AgentWorkflowDefinition; answer(choice: "keep" | "purge" | null): void } | null>;
  canPurge(flow: AgentWorkflowDefinition): boolean;
  purgeTargets: Ref<AgentWorkflowDefinition[]>;
  removedIdle: Ref<boolean>;
  purgeWorkflow(flow: AgentWorkflowDefinition): Promise<void>;
  purgeRemoved(): Promise<void>;
  setDeletedView(value: boolean): Promise<void>;
  workflow: Ref<AgentWorkflowDefinition | null>;
  workflowId: Ref<string>;
  showListener: Ref<boolean>;
  publishedDataflow: Ref<boolean>;
  viewportWidth: Ref<number>;
  runs: Ref<AgentWorkflowRun[]>;
  run: Ref<AgentWorkflowRun | null>;
  runId: Ref<string>;
  nodeContextReadings: Ref<Record<string, TaskContextReading>>;
  observedContextReading: Ref<TaskContextReading | null>;
  setNodeContext(stepId: string, reading: TaskContextReading | null, source?: TaskContextScope): void;
  editor: Ref<{ prepareClose(): Promise<boolean>; focusStep(id: string): void } | null>;
  editorDirty: Ref<boolean>;
  busy: Ref<boolean>;
  capabilities: Ref<AgentWorkflowCapabilities>;
  workflowActions: Ref<{ key?: string; label?: string; danger?: boolean; disabled?: boolean; separator?: boolean }[]>;
  workflowAction(command: string): Promise<void>;
  templateImportOpen: Ref<boolean>;
  importTemplate(templateJson: string): Promise<void>;
  inputOpen: Ref<boolean>;
  inputFields: Ref<AgentWorkflowDefinition["inputs"]>;
  runInputNotice: Ref<string>;
  runInputApprovalMode: Ref<string | null>;
  inputs: Ref<Record<string, string>>;
  files: Ref<string>;
  feedback: Ref<string>;
  selectedStepId: Ref<string>;
  confirmationFeedback: Ref<Record<string, string>>;
  waitingSteps: Ref<AgentWorkflowDefinition['steps']>;
  processSessionId: Ref<string>;
  processActiveRunId: Ref<string | undefined>;
  processSteps: Ref<{ id: string; parentStepId: string; sessionId: string; activeRunId?: string; status: string }[]>;
  nodeProcessOpen: Ref<boolean>;
  nodeProcessStepId: Ref<string>;
  nodeProcessChanged(open: boolean, id?: string): void;
  chooseProcessStep(id: string): void;
  artifactOpen: Ref<boolean>;
  artifactText: Ref<string>;
  artifactPath: Ref<string>;
  createOpen: Ref<boolean>;
  createName: Ref<string>;
  createTask: Ref<string>;
  createOutput: Ref<string>;
  error: Ref<string>;
  notice: Ref<string>;
  showProcess: Ref<boolean>;
  controlOpen: Ref<boolean>;
  openControl(): void;
  toggleConversation(): void;
  toggleProcess(): void;
  refresh(): Promise<void>;
  chooseWorkflow(id: string, selectedRun?: string): Promise<void>;
  chooseRun(id: string): Promise<void>;
  back(): Promise<void>;
  artifact(id: string): Promise<void>;
  prepareRun(action?: "trial" | "run_saved"): void;
  start(): Promise<void>;
  createWorkflow(): Promise<void>;
  control(action: "cancel" | "retry" | "resume"): Promise<void>;
  canResume: Ref<boolean>;
  resumeFrom: Ref<AgentWorkflowDefinition["steps"][number] | undefined>;
  confirm(stepId?: string): Promise<void>;
  setFeedback(stepId: string, value: string): void;
  selectStep(stepId: string): void;
  testCodeNode(value: { stepId: string; inputs: Record<string, unknown>; expectedRevision: number; expectedHash: string }): Promise<void>;
}

const caps = { read: true, edit: true, run: true, enable: true, confirm: true };
const flow = (agentId = "agent-a", id = "flow-one"): AgentWorkflowDefinition => ({
  id, agent_id: agentId, name: "资料整理", revision: 1, definition_hash: "a".repeat(64),
  inputs: [{ key: "topic", label: "主题", required: true }],
  steps: [{ id: "review", kind: "confirm", title: "本人确认", prompt: "核对资料" }],
});
const run = (agentId = "agent-a", workflowId = "flow-one", id = "run-one"): AgentWorkflowRun => ({
  id, agent_id: agentId, workflow_id: workflowId, status: "completed", definition: flow(agentId, workflowId),
  steps: [{ step_id: "review", status: "completed" }],
});
const scopes: ReturnType<typeof effectScope>[] = [];
const pending = <T>() => {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>(done => { resolve = done; });
  return { promise, resolve };
};
const flush = async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); await nextTick(); };

function response(agentId: string, _group: string, body: Record<string, unknown>): Promise<AgentWorkflowResponse> {
  const workflowId = String(body.workflow_id || "flow-one");
  if (body.action === "get") return Promise.resolve({ ok: true, workflow: flow(agentId, workflowId), capabilities: caps });
  if (body.action === "runs") return Promise.resolve({ ok: true, runs: [run(agentId, workflowId)] });
  if (body.action === "run") return Promise.resolve({ ok: true, run: run(agentId, workflowId, String(body.run_id)), capabilities: caps });
  throw new Error(`Unexpected fixture action ${String(body.action)}`);
}

function mount(selection?: AgentWorkflowLocation & { sequence: number }, standalone?: { agentName: string; workflowId?: string; embedded: boolean }) {
  const props = reactive({ agentId: "agent-a", sessionId: standalone ? null : "session-a", visible: true, conversationOpen: false, immersive: false, toolRevision: 0, selection, standalone });
  const scope = effectScope(), emit = vi.fn();
  scopes.push(scope);
  const c = scope.run(() => (AgentWorkflowSheet as unknown as { setup(props: unknown, context: unknown): Controller }).setup(props, { emit, expose() {} }))!;
  for (const mounted of host.mounted.splice(0)) mounted();
  return { c, props, emit };
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("window", new EventTarget());
  host.serial = 0;
  host.target.mockReset().mockResolvedValue({ start_mode: "manual" });
  host.updates = ref(null);
  host.overview = null;
  host.list.mockReset().mockImplementation((aid: string) => Promise.resolve({ ok: true, workflows: [flow(aid)], capabilities: caps }));
  host.call.mockReset().mockImplementation(response);
  host.confirm.mockReset().mockResolvedValue("confirm");
  host.confirmAction.mockReset().mockResolvedValue(true);
});
afterEach(() => {
  for (const cleanup of host.cleanup.splice(0)) cleanup();
  for (const scope of scopes.splice(0)) scope.stop();
  vi.clearAllTimers();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("workflow template transfer", () => {
  const template: AgentWorkflowTemplate = { format: "pogo.workflow-template", version: 1,
    workflow: { name: "资料整理", steps: flow().steps }, layout: { positions: { review: { x: 24, y: 80 } } } };
  const templateJson = JSON.stringify(template);
  const templateCaps = { ...caps, template_version: 1 };

  it("downloads the saved draft template and hides export when viewing a run", async () => {
    const { c } = mount();
    await flush(); await c.chooseWorkflow("flow-one"); await flush();
    c.capabilities.value = templateCaps;
    host.call.mockImplementation((aid, group, body) => body.action === "export_template"
      ? Promise.resolve({ ok: true, template_json: templateJson, capabilities: templateCaps }) : response(aid, group, body));
    vi.mocked(downloadWorkflowTemplate).mockClear();
    c.editorDirty.value = true;
    await c.workflowAction("export-template");
    expect(downloadWorkflowTemplate).not.toHaveBeenCalled();
    c.editorDirty.value = false;
    await c.workflowAction("export-template");
    expect(host.call).toHaveBeenCalledWith("agent-a", "read", { action: "export_template", workflow_id: "flow-one" });
    expect(downloadWorkflowTemplate).toHaveBeenCalledWith(templateJson);
    await c.chooseRun("run-one");
    expect(c.workflowActions.value.some(item => item.key === "export-template")).toBe(false);
  });

  it("reuses a request ID when retrying a failed upload and opens the resulting draft", async () => {
    const { c } = mount();
    await flush();
    c.capabilities.value = templateCaps;
    c.templateImportOpen.value = true;
    let attempt = 0;
    host.call.mockImplementation((aid, group, body) => {
      if (body.action !== "import_template") return response(aid, group, body);
      if (attempt++ === 0) return Promise.reject(new Error("network"));
      return Promise.resolve({ ok: true, workflow: flow(aid, "imported-flow"), capabilities: templateCaps });
    });
    await c.importTemplate(templateJson);
    expect(c.templateImportOpen.value).toBe(true);
    await c.importTemplate(templateJson);
    await flush();
    const uploads = host.call.mock.calls.filter(([, , request]) => request.action === "import_template");
    expect(uploads).toHaveLength(2);
    expect(uploads[0]).toEqual(uploads[1]);
    expect(uploads[0]).toEqual(["agent-a", "edit", { action: "import_template", template_json: templateJson, request_id: expect.any(String) }]);
    expect(c.templateImportOpen.value).toBe(false);
    expect(c.workflowId.value).toBe("imported-flow");
  });
});

describe("active run buttons", () => {
  const created = Date.UTC(2026, 9, 14, 8);
  const working = { id: "run-working", workflow_id: "flow-one", name: "资料整理", status: "running", cancel_requested: false, created_at: created, started_at: created + 60_000, updated_at: created + 120_000 } as const;
  const queued = { id: "run-queued", workflow_id: "flow-one", name: "资料整理", status: "queued", cancel_requested: false, created_at: created + 90_000, updated_at: created + 90_000 } as const;
  const other = { ...working, id: "other-run", workflow_id: "other-flow" };
  const entryId = { library: "workflow-list-active-run", editor: "workflow-open-active-run" };
  const byTestId = (root: HostNode, id: string) => flat(root).filter(node => node.props["data-testid"] === id);
  const badge = clientComponent(AgentWorkflowRunBadge, "./agent-workflow/AgentWorkflowRunBadge.vue");

  async function renderSheet(items: AgentWorkflowRunStatusItem[], entry: keyof typeof entryId, initialRun?: string) {
    vi.stubGlobal("document", new EventTarget());
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => {
      if (body.action === "run_status") return Promise.resolve({ ok: true, agent_id: aid, run_status: [...items] });
      if (body.action === "run") return Promise.resolve({ ok: true, capabilities: caps, run: {
        ...run(aid, String(body.workflow_id), String(body.run_id)), status: items.find(item => item.id === body.run_id)?.status,
      } });
      return response(aid, group, body);
    });
    const statusScope = effectScope();
    scopes.push(statusScope);
    host.overview = statusScope.run(() => useAgentWorkflowRunStatus(() => ({ agentId: "agent-a" })))!;
    const { c, props } = mount();
    await flush();
    if (entry === "editor") { await c.chooseWorkflow("flow-one", initialRun); await flush(); }
    const { app, root } = mountComponent({ ...AgentWorkflowSheet, setup: () => c } as Component, "./AgentWorkflowSheet.vue", props, app => {
      app.component("el-dialog", defineComponent({ props: ["modelValue"], setup: (p, { slots }) => () => p.modelValue ? h("section", slots.default?.()) : null }));
      app.component("AgentWorkflowEditor", defineComponent({ setup(_, { expose }) { expose({ prepareClose: () => true }); return () => null; } }));
      app.component("AgentWorkflowRunBadge", badge);
      for (const child of ["AgentWorkflowRunHistory", "AgentWorkflowRunInputs", "ArrowLeft", "ArrowRight", "ChatLineRound", "Check", "Clock", "Close", "Delete", "MarkdownView", "MoreFilled", "PgIconButton", "PgMenu", "Plus", "Refresh", "Share", "TaskContextRing", "TaskSessionResult", "Upload", "WorkflowDiagnostics", "WorkflowEventBindings", "WorkflowListenerStatus"]) app.component(child, () => null);
    });
    host.cleanup.push(() => app.unmount());
    return { root, c };
  }

  it.each(["library", "editor"] as const)("opens a sole active run directly from the %s", async entry => {
    const { root, c } = await renderSheet([other, working], entry);
    await click(find(root, n => n.props["data-testid"] === entryId[entry]));
    expect(byTestId(root, "workflow-active-run-picker")).toHaveLength(0);
    expect(c.run.value?.id).toBe(working.id);
  });

  it.each(["library", "editor"] as const)("lets the user select a specific concurrent run from the %s", async entry => {
    const initial = entry === "editor" ? working.id : undefined;
    const { root, c } = await renderSheet([other, working, queued], entry, initial);
    await click(find(root, n => n.props["data-testid"] === entryId[entry]));
    expect(c.run.value?.id).toBe(initial);
    const picker = find(root, n => n.props["data-testid"] === "workflow-active-run-picker");
    const options = byTestId(picker, "workflow-active-run-option");
    expect(options.map(row => row.props["data-run-id"]).sort()).toEqual([queued.id, working.id]);
    for (const [id, status, timeLabel, stamp] of [
      [working.id, "running", "startedAt", working.started_at], [queued.id, "queued", "queuedAt", queued.created_at],
    ] as const) {
      const option = options.find(row => row.props["data-run-id"] === id)!;
      expect(text(option)).toContain(`agentWorkflow.status.${status}`);
      expect(text(option)).toContain(`tasks.${timeLabel}`);
      const time = find(option, n => n.tag === "time");
      expect(time.props.datetime).toBe(new Date(stamp).toISOString());
      expect(text(time).trim()).not.toBe("");
    }
    await click(options.find(row => row.props["data-run-id"] === queued.id)!);
    expect(c.run.value?.id).toBe(queued.id);
    expect(byTestId(root, "workflow-active-run-picker")).toHaveLength(0);
  });

  it("removes finished runs on poll, keeping selection manual until all finish", async () => {
    const active = [working, queued, other];
    const { root, c } = await renderSheet(active, "library");
    await click(find(root, n => n.props["data-testid"] === entryId.library));

    active.splice(active.indexOf(working), 1);
    await vi.advanceTimersByTimeAsync(3000);
    expect(byTestId(root, "workflow-active-run-option").map(row => row.props["data-run-id"])).toEqual([queued.id]);
    expect(c.workflowId.value).toBe("");

    active.splice(active.indexOf(queued), 1);
    await vi.advanceTimersByTimeAsync(3000);
    expect(byTestId(root, "workflow-active-run-picker")).toHaveLength(0);
    expect(byTestId(root, entryId.library)).toHaveLength(0);
    expect(c.workflowId.value).toBe("");
  });
});

describe("stop in the place of delete", () => {
  const created = Date.UTC(2026, 10, 30, 8);
  const working: AgentWorkflowRunStatusItem = { id: "run-working", workflow_id: "flow-one", name: "资料整理", status: "running", cancel_requested: false, created_at: created, started_at: created + 1000, updated_at: created + 2000 };
  const waiting: AgentWorkflowRunStatusItem = { ...working, id: "run-waiting", status: "waiting_confirmation", updated_at: created + 3000 };
  const elsewhere: AgentWorkflowRunStatusItem = { ...working, id: "run-elsewhere", workflow_id: "other-flow" };
  const cancels = () => host.call.mock.calls.filter(([, , body]) => body.action === "cancel");
  const place = (c: Controller) => c.workflowActions.value.length - 1;
  const slot = (c: Controller) => c.workflowActions.value[place(c)]!;

  /** The open draft. The Agent's status poll answers from `active`, and a stop
   * marks its run there the way the server does. */
  async function open(active: AgentWorkflowRunStatusItem[]) {
    vi.stubGlobal("document", new EventTarget());
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => {
      if (body.action === "run_status") return Promise.resolve({ ok: true, agent_id: aid, run_status: active.map(item => ({ ...item })) });
      if (body.action === "cancel") {
        const item = active.find(entry => entry.id === body.run_id)!;
        Object.assign(item, { cancel_requested: true, updated_at: item.updated_at + 1 });
        return Promise.resolve({ ok: true, capabilities: caps, run: { ...run(aid, item.workflow_id, item.id), status: item.status, cancel_requested: true } });
      }
      return response(aid, group, body);
    });
    const statusScope = effectScope();
    scopes.push(statusScope);
    host.overview = statusScope.run(() => useAgentWorkflowRunStatus(() => ({ agentId: "agent-a" })))!;
    const { c } = mount();
    await flush(); await c.chooseWorkflow("flow-one"); await flush();
    return c;
  }

  it("offers Stop while a run is unfinished and Delete once none is, in one place and without a reload", async () => {
    const active = [{ ...working }, { ...elsewhere }];
    const c = await open(active);
    const at = place(c);
    expect(c.workflowActions.value[at - 1]).toEqual({ separator: true });
    expect(slot(c)).toMatchObject({ key: "stop", label: "agentWorkflow.stopRuns", disabled: false });
    expect(slot(c).danger).toBeFalsy();
    expect(c.workflowActions.value.some(item => item.key === "delete")).toBe(false);
    expect(c.canDelete(c.workflow.value!)).toBe(false);

    // The run ends: the next status poll drops it, and the place turns back into Delete.
    active.splice(0, 1);
    await vi.advanceTimersByTimeAsync(3000);
    expect(place(c)).toBe(at);
    expect(c.workflowActions.value[at - 1]).toEqual({ separator: true });
    expect(slot(c)).toMatchObject({ key: "delete", label: "agentWorkflow.delete", danger: true, disabled: false });
    expect(c.workflowActions.value.some(item => item.key === "stop")).toBe(false);

    // Another run starts (one waiting on a confirmation is unfinished too): Stop is back.
    active.push({ ...waiting });
    await vi.advanceTimersByTimeAsync(3000);
    expect(place(c)).toBe(at);
    expect(slot(c)).toMatchObject({ key: "stop", label: "agentWorkflow.stopRuns", disabled: false });
    expect(c.canDelete(c.workflow.value!)).toBe(false);
  });

  it("asks once, stops each unfinished run of this workflow, and says so until they have ended", async () => {
    const active = [{ ...working }, { ...waiting }, { ...elsewhere }];
    const c = await open(active);
    await c.workflowAction("stop"); await flush();
    expect(host.confirmAction).toHaveBeenCalledTimes(1);
    expect(host.confirmAction).toHaveBeenCalledWith({ title: "agentWorkflow.stopRunsTitle", body: "agentWorkflow.stopRunsBody", confirm: "agentWorkflow.stopRuns", cancel: "common.cancel", danger: true, sheet: true });
    expect(cancels()).toEqual([
      ["agent-a", "run", { action: "cancel", workflow_id: "flow-one", run_id: "run-working", source_session_id: "session-a", request_id: expect.any(String) }],
      ["agent-a", "run", { action: "cancel", workflow_id: "flow-one", run_id: "run-waiting", source_session_id: "session-a", request_id: expect.any(String) }],
    ]);
    expect(c.notice.value).toBe("agentWorkflow.cancelling");
    expect(c.error.value).toBe("");
    // Both runs are stopping: the place still blocks Delete, dimmed, and says what is happening.
    expect(slot(c)).toMatchObject({ key: "stop", label: "agentWorkflow.stopping", disabled: true });
    await c.workflowAction("stop"); await flush();
    expect(host.confirmAction).toHaveBeenCalledTimes(1);

    // Their executions exit: Delete is back without a reload, the note that they are exiting
    // goes with them, and nothing was sent twice.
    active.splice(0, 2);
    await vi.advanceTimersByTimeAsync(3000);
    expect(slot(c)).toMatchObject({ key: "delete", disabled: false });
    expect(c.notice.value).toBe("");
    expect(cancels()).toHaveLength(2);
  });

  it("stops nothing when the question is declined or the run permission is gone", async () => {
    const c = await open([{ ...working }]);
    host.confirmAction.mockResolvedValueOnce(false);
    await c.workflowAction("stop"); await flush();
    expect(host.confirmAction).toHaveBeenCalledTimes(1);
    expect(cancels()).toEqual([]);
    expect(slot(c)).toMatchObject({ key: "stop", label: "agentWorkflow.stopRuns", disabled: false });

    c.capabilities.value = { ...caps, run: false };
    expect(slot(c)).toMatchObject({ key: "stop", disabled: true });
    await c.workflowAction("stop"); await flush();
    expect(host.confirmAction).toHaveBeenCalledTimes(1);
    expect(cancels()).toEqual([]);
  });

  it("keeps the first refusal in view when one of several stops fails, and still offers Stop for that run", async () => {
    const c = await open([{ ...working }, { ...waiting }]);
    const answer = host.call.getMockImplementation()!;
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) =>
      body.action === "cancel" && body.run_id === "run-working" ? Promise.reject(new Error("version conflict")) : answer(aid, group, body));
    await c.workflowAction("stop"); await flush();
    expect(cancels().map(([, , body]) => body.run_id)).toEqual(["run-working", "run-waiting"]);
    expect(c.error.value).toBe("version conflict");
    expect(c.notice.value).toBe("");
    expect(slot(c)).toMatchObject({ key: "stop", label: "agentWorkflow.stopRuns", disabled: false });
  });
});

describe("published workflow pages", () => {
  it("opens a single workflow without a conversation or a list, with the same run permissions", async () => {
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) =>
      group === "run" ? Promise.resolve({ ok: false }) : response(aid, group, body));
    const { c } = mount(undefined, { agentName: "Report", workflowId: "flow-two", embedded: true });
    await flush();
    expect(c.workflow.value?.id).toBe("flow-two");
    expect(host.list).not.toHaveBeenCalled();
    for (const width of [450, 960]) {
      c.viewportWidth.value = width;
      expect(c.workflowActions.value.some(item => ["edit", "immersive", "conversation", "delete"].includes(item.key || ""))).toBe(false);
      expect(c.workflowActions.value.find(item => item.key === "trial")?.disabled).toBe(false);
    }
    c.prepareRun(); c.inputs.value.topic = "Report"; await c.start();
    const calls = host.call.mock.calls.filter(([, group]) => group === "run");
    expect(calls).toHaveLength(1);
    expect(calls[0]![2]).toMatchObject({ action: "run_saved", workflow_id: "flow-two", inputs: {topic:"Report"} });
    expect(calls[0]![2]).not.toHaveProperty("source_session_id");
    c.capabilities.value = {read: true};
    c.inputOpen.value = false; c.prepareRun();
    expect(c.inputOpen.value).toBe(false);
    expect(c.workflowActions.value.some(item => ["validate", "trial", "events"].includes(item.key || ""))).toBe(false);
  });

  it("drops stale data on access loss and never falls through to another workflow", async () => {
    const { c } = mount(undefined, {agentName: "Report", workflowId: "flow-one", embedded: false});
    await flush();
    expect(c.workflow.value?.id).toBe("flow-one");
    host.call.mockRejectedValue(Object.assign(new Error("missing"), { status: 404 }));
    await c.refresh();
    expect(c.workflow.value).toBeNull();
    expect(c.runs.value).toHaveLength(0);
    expect(c.workflowId.value).toBe("flow-one");
    expect(host.list).not.toHaveBeenCalled();
    expect(c.capabilities.value).toEqual({});
  });

  it("lets the workflow list navigate into a workflow and back", async () => {
    const { c } = mount(undefined, {agentName: "Report", embedded: true});
    await flush();
    expect(host.list).toHaveBeenCalled();
    await c.chooseWorkflow("flow-one"); await flush();
    expect(c.workflow.value?.id).toBe("flow-one");
    await c.back(); await flush();
    expect(c.workflowId.value).toBe("");
  });
});

describe("internal workflow workspace lifetime", () => {
  it("keeps ordinary manual runs on the primary action and submits a distinctly marked trial from More", async () => {
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) =>
      group === "run" ? Promise.resolve({ ok: false }) : response(aid, group, body));
    const { c } = mount(); await flush(); await c.chooseWorkflow("flow-one"); await flush();
    expect(c.workflowActions.value.find(item => item.key === "trial")?.disabled).toBe(false);
    await c.workflowAction("trial"); c.inputs.value.topic = "Manual trial"; await c.start();
    c.prepareRun(); c.inputs.value.topic = "Ordinary run"; await c.start();
    const actions = host.call.mock.calls.filter(([,group]) => group === "run").map(call => call[2]);
    expect(actions).toEqual([
      expect.objectContaining({action:"trial", inputs:{topic:"Manual trial"}}),
      expect.objectContaining({action:"run_saved", inputs:{topic:"Ordinary run"}}),
    ]);
  });

  it("guards the manual trial menu for unsaved edits, busy state, permissions, and missing session", async () => {
    const { c, props } = mount(); await flush(); await c.chooseWorkflow("flow-one"); await flush();
    const item = () => c.workflowActions.value.find(entry => entry.key === "trial");
    c.editorDirty.value = true; expect(item()).toBeUndefined(); c.editorDirty.value = false;
    c.busy.value = true; expect(item()?.disabled).toBe(true); await c.workflowAction("trial"); c.busy.value = false;
    props.sessionId = ""; await flush(); expect(item()?.disabled).toBe(true); await c.workflowAction("trial");
    c.capabilities.value = { ...caps, run:false }; expect(item()).toBeUndefined();
    expect(c.inputOpen.value).toBe(false);
  });

  it("closes a prepared manual run on a mode switch and keeps an explicit dataflow trial", async () => {
    let current = flow();
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => {
      if (body.action === 'get') return Promise.resolve({ ok: true, workflow: current, capabilities: caps });
      if (group === 'run') return Promise.resolve({ ok: false });
      return response(aid, group, body);
    });
    const { c } = mount(); await flush(); await c.chooseWorkflow(current.id); await flush();
    c.prepareRun(); expect(c.inputOpen.value).toBe(true);
    current = { ...current, start_mode: 'dataflow', revision: 2, definition_hash: 'd'.repeat(64) };
    await c.refresh(); await flush();
    expect(c.inputOpen.value).toBe(false);
    c.prepareRun(); await c.start(); expect(c.inputOpen.value).toBe(false);
    expect(host.call.mock.calls.filter(([, group]) => group === 'run')).toHaveLength(0);
    expect(c.workflowActions.value.find(item => item.key === "trial")?.disabled).toBe(false);
    await c.workflowAction("trial"); expect(c.inputOpen.value).toBe(true); c.inputs.value.topic = "Trial topic";
    await c.start();
    const operations = host.call.mock.calls.filter(([, group]) => group === 'run');
    expect(operations).toHaveLength(1);
    expect(operations[0]![2]).toMatchObject({ action: 'trial', expected_revision: 2, expected_hash: 'd'.repeat(64), inputs: {topic: 'Trial topic'} });
  });

  it("keeps the enabled listener alongside a manual draft while running or editing, and away from historical snapshots", async () => {
    const { c } = mount(); await flush(); await c.chooseWorkflow("flow-one");
    c.workflow.value = { ...flow(), start_mode: "manual", enabled_version: "old", enabled_start_mode: "dataflow" };
    expect(c.showListener.value).toBe(true);
    expect(c.publishedDataflow.value).toBe(true);
    c.prepareRun(); expect(c.inputOpen.value).toBe(true);
    c.editorDirty.value = true;
    expect(c.showListener.value).toBe(true);
    expect(c.workflowActions.value.some(item => item.key === "events")).toBe(true);
    expect(c.workflowActions.value.some(item => item.key === "trial")).toBe(false);
    c.runId.value = "historical";
    expect(c.showListener.value).toBe(false);
    expect(host.target).not.toHaveBeenCalled();
  });

  it("resolves the enabled mode on older servers and discards late lookups after switching workflows", async () => {
    const { c } = mount(); await flush(); await c.chooseWorkflow("flow-one");
    const old = pending<{ version_id: string; start_mode: string }>();
    host.target.mockReturnValueOnce(old.promise);
    c.workflow.value = { ...flow(), enabled_version: "old" };
    await flush();
    expect(host.target).toHaveBeenCalledWith("agent-a", "flow-one");
    await c.chooseWorkflow("flow-two"); await flush();
    old.resolve({version_id: "old", start_mode: "dataflow"}); await flush();
    expect(c.showListener.value).toBe(false);
    host.target.mockResolvedValueOnce({version_id: "old", start_mode: "dataflow"});
    c.workflow.value = { ...flow("agent-a", "flow-two"), enabled_version: "old" }; await flush();
    expect(c.showListener.value).toBe(true);
    c.workflow.value = { ...c.workflow.value, start_mode: "dataflow", enabled_start_mode: "manual" };
    expect(c.publishedDataflow.value).toBe(false);
    expect(c.showListener.value).toBe(true);
    c.workflow.value = { ...flow("agent-a", "flow-two"), start_mode: "dataflow", enabled_version: flow().definition_hash };
    expect(c.publishedDataflow.value).toBe(true);
    expect(host.target).toHaveBeenCalledTimes(2);
  });

  it("keeps conversation and fullscreen reachable from More when the sheet narrows", async () => {
    const { c, emit } = mount(); await flush(); await c.chooseWorkflow("flow-one"); await flush();
    c.viewportWidth.value = 320;
    expect(c.workflowActions.value.map(item => item.key)).toEqual(expect.arrayContaining(["events", "trial", "conversation", "immersive"]));
    await c.workflowAction("conversation"); expect(emit).toHaveBeenCalledWith("conversation", true);
    await c.workflowAction("immersive"); expect(emit).toHaveBeenCalledWith("immersive", true);
    c.viewportWidth.value = 900;
    expect(c.workflowActions.value.map(item => item.key)).not.toContain("conversation");
  });

  it("enables the saved current workflow by revision without requiring a trial", async () => {
    const { c } = mount(); await flush(); await c.chooseWorkflow("flow-one"); await flush();
    c.capabilities.value = { ...caps, enable: true };
    c.workflow.value = { ...flow(), enabled_version: "" };
    host.call.mockResolvedValueOnce({ ok: true, workflow: { ...flow(), enabled_version: flow().definition_hash }, capabilities: caps });
    await c.enableCurrentVersion();
    expect(host.call).toHaveBeenCalledWith("agent-a","enable",expect.objectContaining({
      action:"enable", workflow_id:"flow-one", expected_revision:1, expected_hash:flow().definition_hash,
    }));
  });

  it("opens a trial read-only and enables only the explicitly reviewed version from its source session", async () => {
    const trial = { ...run(), trial: true, source_session_id: "worker" };
    let enabled = false;
    const draft = () => ({ ...flow(), enabled_version: enabled ? "v1" : "" });
    host.call.mockImplementation(async (aid: string, group: string, body: Record<string, unknown>) => {
      if (body.action === "get") return { ok: true, workflow: draft(), capabilities: caps };
      if (body.action === "run") return { ok: true, run: trial, capabilities: caps };
      if (group === "enable") { enabled = true; return { ok: true, workflow: draft(), capabilities: caps }; }
      return response(aid, group, body);
    });
    const { c } = mount({ workflowId: trial.workflow_id, runId: trial.id, reviewTrial: true, sequence: 1 });
    await flush();
    expect(c.selectedTrialDraft.value?.id).toBe(trial.workflow_id);
    expect(enabled).toBe(false);
    c.workflow.value = { ...draft(), revision: 2 };
    await c.enableReviewedTrial();
    expect(enabled).toBe(false);
    c.workflow.value = { ...draft(), definition_hash: "b".repeat(64) };
    expect(c.selectedTrialDraft.value).toBeNull();
    c.workflow.value = draft();
    c.run.value = { ...trial, id: "other-trial" };
    expect(c.selectedTrialDraft.value).toBeNull();
    c.run.value = trial;
    c.runs.value = [{ ...trial, id: "later" }, trial];
    await c.enableReviewedTrial();
    expect(enabled).toBe(false);
    c.runs.value = [trial];
    await c.enableReviewedTrial();
    await flush();
    expect(host.call.mock.calls.filter(([, group]) => group === "enable")).toEqual([
      ["agent-a", "enable", { action: "enable", workflow_id: trial.workflow_id, run_id: trial.id, expected_revision: 1,
        expected_hash: trial.definition.definition_hash, source_session_id: "worker", request_id: expect.any(String) }],
    ]);
    expect(c.selectedTrialDraft.value).toBeNull();
  });

  it('keeps context usage separate for parallel node sessions and rejects stale run and Agent readings', async () => {
    const { c, props } = mount(); await flush();
    const definition = { ...flow(), steps: [{ id: 'left', kind: 'agent' as const, task: 'Left' }, { id: 'right', kind: 'agent' as const, task: 'Right' }], graph: { version: 1 as const, edges: [] } };
    c.workflowId.value = definition.id; c.workflow.value = definition;
    c.run.value = { ...run(), definition, status: 'running', steps: [{ step_id: 'left', status: 'running', session_id: 'left-session', active_run_id: 'left-turn' }, { step_id: 'right', status: 'running', session_id: 'right-session', active_run_id: 'right-turn' }] };
    const reading: TaskContextReading = { sessionId: 'left-session', activeRunId: 'left-turn', used: 250, window: 1000, percent: 25, free: 750, source: 'measured' };
    c.selectStep('left'); c.setNodeContext('left', reading); expect(c.observedContextReading.value?.percent).toBe(25);
    c.selectStep('right'); expect(c.observedContextReading.value).toBeNull();
    c.setNodeContext('right', reading); expect(c.observedContextReading.value).toBeNull();
    c.setNodeContext('right', { ...reading, sessionId: 'right-session', activeRunId: 'outdated' }); expect(c.observedContextReading.value).toBeNull();
    c.setNodeContext('right', { ...reading, sessionId: 'right-session', activeRunId: 'right-turn', used: 700, percent: 70, free: 300 }); expect(c.observedContextReading.value?.percent).toBe(70);
    c.selectStep('left'); expect(c.observedContextReading.value?.percent).toBe(25);
    c.setNodeContext('left', null, { agentId: 'agent-a', workflowRunId: 'run-one', sessionId: 'right-session', activeRunId: 'right-turn' }); expect(c.observedContextReading.value?.percent).toBe(25);
    c.setNodeContext('left', null, { agentId: 'agent-a', workflowRunId: 'another-run', sessionId: 'left-session', activeRunId: 'left-turn' }); expect(c.observedContextReading.value?.percent).toBe(25);
    c.setNodeContext('left', null, { agentId: 'agent-a', workflowRunId: 'run-one', sessionId: 'left-session', activeRunId: 'left-turn', unmounted: true }); expect(c.observedContextReading.value?.percent).toBe(25); expect(c.observedContextReading.value?.stale).toBe(true);
    c.setNodeContext('left', null, { agentId: 'agent-a', workflowRunId: 'run-one', sessionId: 'left-session', activeRunId: 'left-turn' }); expect(c.observedContextReading.value).toBeNull();
    c.setNodeContext('left', reading);
    c.run.value = { ...c.run.value!, id: 'different-run' }; expect(c.observedContextReading.value).toBeNull();
    c.setNodeContext('left', reading); props.agentId = 'agent-b'; await flush(); expect(c.nodeContextReadings.value).toEqual({});
  });

  it("deletes only the confirmed list item and retains read-only history in the deleted view", async () => {
    const first = flow(), second = { ...flow('agent-a', 'flow-two'), name: '独立测试流程', revision: 7 };
    const deleted = { ...second, deleted: true, archived: true, enabled_version: '' };
    let removed = false;
    host.list.mockImplementation(() => Promise.resolve({ ok: true, workflows: removed ? [first] : [first, second], capabilities: caps }));
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => {
      if (body.action === 'delete') { removed = true; return Promise.resolve({ ok: true, workflow: deleted, capabilities: caps }); }
      if (body.action === 'list') return Promise.resolve({ ok: true, workflows: [first, deleted], capabilities: caps });
      if (body.action === 'get' && body.workflow_id === second.id) return Promise.resolve({ ok: true, workflow: deleted, capabilities: caps });
      return response(aid, group, body);
    });
    const { c } = mount(); await flush();
    const deleting = c.deleteWorkflow(second); await flush();
    // The dialog asks which way, for the workflow that was chosen.
    expect(c.deleteChoice.value?.flow.id).toBe('flow-two');
    expect(host.call.mock.calls.some(([, , body]) => body.action === 'delete')).toBe(false);
    c.deleteChoice.value!.answer('keep'); await deleting; await flush();
    expect(c.deleteChoice.value).toBeNull();
    expect(host.confirmAction).not.toHaveBeenCalled();
    expect(host.call.mock.calls.find(([, , body]) => body.action === 'delete')).toMatchObject(['agent-a', 'edit', { action: 'delete', workflow_id: 'flow-two', expected_revision: 7, source_session_id: 'session-a', request_id: expect.any(String) }]);
    expect(c.workflowId.value).toBe('');
    expect(c.visibleWorkflows.value.map(item => item.id)).toEqual(['flow-one']);
    await c.setDeletedView(true); await flush();
    expect(host.call).toHaveBeenCalledWith('agent-a', 'read', { action: 'list', include_deleted: true }, expect.any(AbortSignal));
    expect(c.visibleWorkflows.value).toEqual([deleted]);
    await c.chooseWorkflow('flow-two', 'run-one'); await flush();
    expect(c.workflow.value?.deleted).toBe(true); expect(c.runs.value).toHaveLength(1); expect(c.run.value?.id).toBe('run-one');
    // Looking at one run of it: the history is read-only, and nothing goes from here.
    expect(c.workflowActions.value.map(item => item.key)).toEqual(['settings', 'refresh']);
    await c.chooseRun(''); await flush();
    // The deleted workflow itself: its history can now go too.
    expect(c.workflowActions.value.map(item => item.key)).toEqual(['settings', 'refresh', undefined, 'purge']);
    expect(c.workflowActions.value[c.workflowActions.value.length - 1]).toMatchObject({ danger: true, disabled: false, label: 'agentWorkflow.purge' });
    const count = host.call.mock.calls.length;
    await c.control('retry'); await c.prepareRun();
    expect(c.inputOpen.value).toBe(false); expect(host.call).toHaveBeenCalledTimes(count);
  });
  it("does not delete when confirmation is cancelled or the account scope changes", async () => {
    const { c, props } = mount(); await flush();
    const cancelled = c.deleteWorkflow(flow()); await flush();
    c.deleteChoice.value!.answer(null); await cancelled;
    expect(host.call.mock.calls.some(([, , body]) => ['delete', 'purge'].includes(String(body.action)))).toBe(false);
    const operation = c.deleteWorkflow(flow()); await flush();
    expect(c.deletingFlowId.value).toBe('flow-one');
    const asked = c.deleteChoice.value;
    await c.deleteWorkflow(flow());
    expect(c.deleteChoice.value).toBe(asked);
    // Another Agent or account closes the dialog unanswered.
    props.agentId = 'agent-b'; await flush();
    expect(c.deleteChoice.value).toBeNull();
    asked!.answer('purge'); await operation; await flush();
    expect(host.call.mock.calls.some(([, , body]) => ['delete', 'purge'].includes(String(body.action)))).toBe(false);
    expect(c.deletingFlowId.value).toBe(''); expect(c.showDeleted.value).toBe(false);
  });
  it("keeps a workflow in the list when deletion is rejected and blocks known unfinished runs", async () => {
    const { c } = mount(); await flush();
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => body.action === 'delete' ? Promise.reject(new Error('version conflict')) : response(aid, group, body));
    const rejected = c.deleteWorkflow(flow()); await flush();
    c.deleteChoice.value!.answer('keep'); await rejected;
    expect(c.visibleWorkflows.value).toHaveLength(1); expect(c.error.value).toBe('version conflict');
    await c.chooseWorkflow('flow-one'); await flush();
    c.runs.value = [{ ...run(), status: 'waiting_confirmation' }];
    expect(c.canDelete(flow())).toBe(false); expect(c.canPurge(flow())).toBe(false);
    const count = host.call.mock.calls.length; await c.deleteWorkflow(flow()); await c.purgeWorkflow(flow());
    expect(host.call).toHaveBeenCalledTimes(count);
    expect(c.deleteChoice.value).toBeNull(); expect(host.confirmAction).not.toHaveBeenCalled();
    c.runs.value = [{ ...run(), status: 'running', cancel_requested: true }];
    expect(c.canDelete(flow())).toBe(false);
    c.runs.value = [];
    c.capabilities.value = { ...caps, edit: false };
    expect(c.canDelete(flow())).toBe(false); expect(c.canPurge(flow())).toBe(false);
  });
  it("identifies Agent iteration bodies in the reviewed run input notice", async () => {
    const definition: AgentWorkflowDefinition = { ...flow(), enabled_version: 'a'.repeat(64), steps: [{ id: 'batch', kind: 'iteration', iteration: { items: { type: 'array', value: ['one'] }, body: { id: 'body', kind: 'agent', task: 'Summarize {{iteration.item}}', skills: ['embedded:notes'] } } }] };
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => {
      if (body.action === 'get') return Promise.resolve({ ok: true, workflow: definition, capabilities: caps });
      return response(aid, group, body);
    });
    const { c } = mount(); await flush(); await c.chooseWorkflow('flow-one'); await flush();
    await c.prepareRun(); await flush();
    expect(c.inputOpen.value).toBe(true); expect(c.runInputNotice.value).toBe('agentWorkflow.realRun');
    expect(c.runInputApprovalMode.value).toBe('standard');
    c.workflow.value = { ...definition, revision: 2, tool_approval_mode: 'auto', steps: flow().steps };
    expect(c.runInputNotice.value).toBe('agentWorkflow.realRun');
    expect(c.runInputApprovalMode.value).toBe('standard');
    expect(host.call.mock.calls.filter(([, group]) => group === 'run')).toHaveLength(0);
  });
  it('automatically observes real iteration Agent sessions and keeps each selected item isolated', async () => {
    const definition: AgentWorkflowDefinition = { ...flow(), steps: [{ id: 'batch', title: 'Batch research', kind: 'iteration', iteration: { items: { type: 'array', value: ['one', 'two', 'three'] }, body: { id: 'body', kind: 'agent', task: 'Summarize {{iteration.item}}' } } }] };
    let current: AgentWorkflowRun = { ...run(), status: 'running', definition, execution_session_id: 'outer-conversation', steps: [{ step_id: 'batch', status: 'running', repeat: { kind: 'iteration', total: 3, items: [
      { index: 0, status: 'completed', session_id: 'item-one-session', active_run_id: 'item-one-engine' },
      { index: 1, status: 'running', session_id: 'item-two-session', active_run_id: 'item-two-engine' },
      { index: 2, status: 'pending' },
    ] } }] };
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => body.action === 'get' ? Promise.resolve({ ok: true, workflow: definition, capabilities: caps }) : body.action === 'run' ? Promise.resolve({ ok: true, run: current, capabilities: caps }) : response(aid, group, body));
    const { c, emit } = mount(); await flush(); await c.chooseWorkflow('flow-one', 'run-one'); await flush();
    expect(c.showProcess.value).toBe(true); expect(emit).toHaveBeenCalledWith('conversation', false);
    expect(c.processSteps.value).toHaveLength(2);
    expect(c.processSessionId.value).toBe('item-two-session'); expect(c.processActiveRunId.value).toBe('item-two-engine');
    c.selectStep('batch'); expect(c.processSessionId.value).toBe('item-two-session');
    c.chooseProcessStep('batch:0'); expect(c.processSessionId.value).toBe('item-one-session'); expect(c.processActiveRunId.value).toBe('item-one-engine');
    current = { ...current, steps: [{ ...current.steps![0]!, repeat: { ...current.steps![0]!.repeat!, items: current.steps![0]!.repeat!.items.map(item => ({ ...item, status: 'completed' })) } }] };
    await c.refresh(); await flush();
    expect(c.processSessionId.value).toBe('item-one-session'); expect(c.processActiveRunId.value).toBe('item-one-engine');
    expect(c.processSteps.value.every(item => item.sessionId !== 'outer-conversation')).toBe(true);
  });
  it('lists an earlier attempt\'s item conversations after the current ones, and opens one only when chosen', async () => {
    const definition: AgentWorkflowDefinition = { ...flow(), steps: [{ id: 'batch', title: 'Batch research', kind: 'iteration', iteration: { items: { type: 'array', value: ['one', 'two'] }, body: { id: 'body', kind: 'agent', task: 'Summarize {{iteration.item}}' } } }] };
    const current: AgentWorkflowRun = { ...run(), status: 'completed', definition, execution_session_id: 'first-item-one', steps: [{ step_id: 'batch', status: 'completed', resumed: 1, earlier_session_ids: ['first-item-one', 'first-item-two'], repeat: { kind: 'iteration', total: 2, items: [
      { index: 0, status: 'completed', session_id: 'item-one-session' },
      { index: 1, status: 'completed', session_id: 'item-two-session' },
    ] } }] };
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => body.action === 'get' ? Promise.resolve({ ok: true, workflow: definition, capabilities: caps }) : body.action === 'run' ? Promise.resolve({ ok: true, run: current, capabilities: caps }) : response(aid, group, body));
    const { c } = mount(); await flush(); await c.chooseWorkflow('flow-one', 'run-one'); await flush();
    expect(c.processSteps.value.map(item => item.sessionId)).toEqual(['item-one-session', 'item-two-session', 'first-item-one', 'first-item-two']);
    expect(c.processSteps.value.slice(2).map(item => item.status)).toEqual(['ended', 'ended']);
    expect(c.processSessionId.value).not.toMatch(/^first-/);
    c.selectStep('batch'); expect(c.processSessionId.value).toBe('item-one-session');
    c.chooseProcessStep('batch:earlier:1'); expect(c.processSessionId.value).toBe('first-item-two');
  });
  it('keeps Code-only iteration runs out of Agent process and model-call notices', async () => {
    const definition: AgentWorkflowDefinition = { ...flow(), steps: [{ id: 'batch', kind: 'iteration', iteration: { items: { type: 'array', value: [1] }, body: { id: 'body', kind: 'code', code: { language: 'python', source: 'def main(inputs):\n return {"result": 1}', inputs: {}, outputs: { result: { type: 'integer' } } } } } }] };
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => body.action === 'get' ? Promise.resolve({ ok: true, workflow: definition, capabilities: caps }) : body.action === 'run' ? Promise.resolve({ ok: true, run: { ...run(), definition, status: 'running', execution_session_id: 'outer-conversation' }, capabilities: caps }) : response(aid, group, body));
    const { c } = mount(); await flush(); await c.chooseWorkflow('flow-one'); await flush(); await c.prepareRun();
    expect(c.runInputNotice.value).toBe('agentWorkflow.codeRun');
    await c.chooseRun('run-one'); await flush();
    expect(c.showProcess.value).toBe(false); expect(c.processSessionId.value).toBe(''); expect(c.processSteps.value).toEqual([]);
  });
  it('submits only the selected code node with the version frozen by its sample form', async () => {
    const definition = { ...flow(), steps: [{ id: 'calculate', kind: 'code' as const, code: { language: 'python' as const, source: "def main(inputs):\n    return {'total': 1}", inputs: {}, outputs: { total: { type: 'number' as const } } } }] };
    host.call.mockImplementation((aid:string,group:string,body:Record<string,unknown>) => body.action === 'get' ? Promise.resolve({ok:true, workflow:definition, capabilities:caps}) : group === 'run' ? Promise.resolve({ok:false}) : response(aid,group,body));
    const {c}=mount(); await flush(); await c.chooseWorkflow('flow-one'); await flush();
    const sample = {stepId:'calculate', inputs:{amount:12}, expectedRevision:1, expectedHash:'a'.repeat(64)};
    c.workflow.value = {...definition, revision:2, definition_hash:'b'.repeat(64)};
    await c.testCodeNode(sample);
    const request=host.call.mock.calls.find(([,group])=>group==='run')![2];
    expect(request).toMatchObject({action:'test_node',step_id:'calculate',node_inputs:{amount:12},expected_revision:1,expected_hash:'a'.repeat(64),source_session_id:'session-a'});
    expect(request.inputs).toBeUndefined(); expect(request.files).toBeUndefined();
    c.editorDirty.value=true; await c.testCodeNode(sample);
    expect(host.call.mock.calls.filter(([,group])=>group==='run')).toHaveLength(1);
  });
  it('opens the code test target without showing an unrelated Agent execution session', async () => {
    const {c}=mount(); await flush(); await c.chooseWorkflow('flow-one'); await flush();
    const focus=vi.fn(); c.editor.value={prepareClose:async()=>true,focusStep:focus};
    c.run.value={...run(),id:'code-test',status:'running',execution_session_id:'unrelated-old-session',node_test:{step_id:'calculate',inputs:{}},definition:{...flow(),steps:[{id:'calculate',kind:'code',code:{language:'javascript',source:'function main(inputs){return {value:1}}',inputs:{},outputs:{value:{type:'number'}}}}]},steps:[{step_id:'calculate',status:'running'}]};
    await flush(); expect(c.showProcess.value).toBe(false); expect(c.processSessionId.value).toBe(''); expect(focus).toHaveBeenCalledWith('calculate');
  });
  it('reuses an uncertain start only within its original source conversation',async()=>{
    host.call.mockImplementation((aid:string,group:string,body:Record<string,unknown>)=>{if(group==='run')return Promise.reject(new Error('response lost'));return response(aid,group,body);});
    const{c,props}=mount();await flush();await c.chooseWorkflow('flow-one');await flush();
    await c.prepareRun();c.inputs.value.topic='same';c.files.value='source.md';await c.start();await c.start();
    props.sessionId='session-b';await flush();await c.prepareRun();c.inputs.value.topic='same';c.files.value='source.md';await c.start();
    const requests=host.call.mock.calls.filter(([,group])=>group==='run').map(([, ,body])=>body);
    expect(requests).toHaveLength(3);expect(requests[0]!.request_id).toBe(requests[1]!.request_id);expect(requests[2]!.request_id).not.toBe(requests[0]!.request_id);
    expect(requests.map(body=>body.source_session_id)).toEqual(['session-a','session-a','session-b']);
  });
  it('submits the same unique file count as the picker and rejects more than sixteen unique files',async()=>{
    host.call.mockImplementation((aid:string,group:string,body:Record<string,unknown>)=>group==='run'?Promise.resolve({ok:false}):response(aid,group,body));
    const{c}=mount();await flush();await c.chooseWorkflow('flow-one');await flush();await c.prepareRun();
    c.inputs.value.topic='files';c.files.value=Array.from({length:17},()=> 'source.md').join('\n');await c.start();
    const requests=host.call.mock.calls.filter(([,group])=>group==='run');expect(requests).toHaveLength(1);expect(requests[0]![2].files).toEqual(['source.md']);
    c.files.value=Array.from({length:17},(_,i)=>`${i}.md`).join('\n');await c.start();expect(host.call.mock.calls.filter(([,group])=>group==='run')).toHaveLength(1);expect(c.error.value).toBe('agentWorkflow.inputFilesTooMany');
  });
  it("uses declared defaults and keeps the reviewed input schema and hash while a run form is open", async () => {
    const current = { ...flow(), inputs: [{ key: 'topic' }, { key: 'review', type: 'boolean' as const, default: 'yes' }, { key: 'audience', type: 'select' as const, default: 'team', options: [{ value: 'team', label: '同事' }] }] };
    host.call.mockImplementation((aid:string,group:string,body:Record<string,unknown>)=>body.action==='get'?Promise.resolve({ok:true,workflow:current,capabilities:caps}):group==='run'?Promise.resolve({ok:false}):response(aid,group,body));
    const {c}=mount();await flush();await c.chooseWorkflow('flow-one');await flush();await c.prepareRun();
    expect(c.inputs.value).toEqual({topic:'',review:'yes',audience:'team'});c.inputs.value.topic='季度报告';
    c.workflow.value={...current,revision:2,definition_hash:'b'.repeat(64),inputs:[{key:'subject'}]};
    expect(c.inputFields.value?.map(field=>field.key)).toEqual(['topic','review','audience']);await c.start();
    const calls=host.call.mock.calls.filter(([,group])=>group==='run');expect(calls).toHaveLength(1);expect(calls[0]![2]).toMatchObject({action:'run_saved',expected_revision:1,expected_hash:'a'.repeat(64),inputs:{topic:'季度报告',review:'yes',audience:'team'}});
  });
  it("opens the run history without requesting versions or mutating the workflow", async () => {
    const { c } = mount(); await flush();
    await c.chooseWorkflow("flow-one"); await flush();
    c.openControl(); await flush();
    expect(c.controlOpen.value).toBe(true);
    expect(c.runs.value.map(record => record.id)).toEqual(["run-one"]);
    expect(host.call.mock.calls.every(([, group, body]) => group === "read" && ["get", "runs"].includes(body.action))).toBe(true);
    await c.chooseRun("run-one"); await flush();
    expect(c.controlOpen.value).toBe(false);
    expect(c.run.value?.definition).toEqual(run().definition);
    await c.chooseRun(""); await flush();
    expect(c.workflow.value?.id).toBe("flow-one");
    expect(c.run.value).toBeNull();
  });

  it("refreshes the selected canvas immediately on a live save without replacing the editor", async () => {
    const { c } = mount();
    await flush(); await c.chooseWorkflow("flow-one"); await flush();
    const editor = { prepareClose: vi.fn(), focusStep: vi.fn() };
    c.editor.value = editor; const mountedEditor = c.editor.value;
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => body.action === "get" ? Promise.resolve({ ok: true, capabilities: caps, workflow: { ...flow(aid), revision: 2, name: "实时修改", definition_hash: "b".repeat(64) } }) : response(aid, group, body));
    host.updates!.value = { sessionId: "session-a", agentId: "agent-a", workflowId: "flow-one", action: "patch", revision: 2, seq: 10 };
    await flush();
    expect(c.workflow.value?.revision).toBe(2);
    expect(c.workflow.value?.name).toBe("实时修改");
    expect(c.editor.value).toBe(mountedEditor);
    expect(editor.prepareClose).not.toHaveBeenCalled();
  });

  it("does not switch a historical Run to its edited draft or accept another Agent's event", async () => {
    const { c } = mount(); await flush(); await c.chooseWorkflow("flow-one", "run-one"); await flush();
    const previous = c.run.value?.definition;
    const calls = host.call.mock.calls.length;
    host.updates!.value = { sessionId: "session-a", agentId: "agent-other", workflowId: "flow-one", action: "patch", seq: 10 };
    await flush(); expect(host.call.mock.calls).toHaveLength(calls);
    host.updates!.value = { sessionId: "another-session", agentId: "agent-a", workflowId: "flow-one", action: "patch", seq: 11 };
    await flush(); expect(host.call.mock.calls).toHaveLength(calls);
    host.updates!.value = { sessionId: "session-a", agentId: "agent-a", workflowId: "flow-one", action: "patch", seq: 12 };
    await flush();
    expect(c.runId.value).toBe("run-one");
    expect(c.run.value?.definition).toEqual(previous);
  });

  it("shows a newly created workflow from the list and keeps an existing draft selected", async () => {
    const { c } = mount(); await flush();
    host.updates!.value = { sessionId: "session-a", agentId: "agent-a", workflowId: "flow-new", action: "create", seq: 10 };
    await flush(); expect(c.workflowId.value).toBe("flow-new");
    host.updates!.value = { sessionId: "session-a", agentId: "agent-a", workflowId: "flow-other", action: "create", seq: 11 };
    await flush(); expect(c.workflowId.value).toBe("flow-new");
  });
  it("opens the existing conversation without replacing an unsaved editor or sending a request", async () => {
    const { c, props, emit } = mount();
    await flush(); await c.chooseWorkflow("flow-one"); await flush();
    const prepareClose = vi.fn().mockResolvedValue(false), focusStep = vi.fn();
    const editor = { prepareClose, focusStep };
    c.editor.value = editor; c.editorDirty.value = true;
    const selectedEditor = c.editor.value;
    c.controlOpen.value = true; c.showProcess.value = true;
    const calls = host.call.mock.calls.length;
    c.toggleConversation();
    expect(emit).toHaveBeenCalledWith("conversation", true);
    expect(c.controlOpen.value).toBe(false);
    expect(c.showProcess.value).toBe(false);
    props.conversationOpen = true; await flush();
    c.selectStep("review");
    expect(emit).toHaveBeenCalledWith("conversation", false);
    expect(c.editor.value).toBe(selectedEditor);
    expect(c.editorDirty.value).toBe(true);
    expect(prepareClose).not.toHaveBeenCalled();
    expect(host.call.mock.calls).toHaveLength(calls);
  });

  it("closes the execution drawer without cancelling the current Run or changing its snapshot", async () => {
    const { c, emit } = mount();
    await flush(); await c.chooseWorkflow("flow-one", "run-one"); await flush();
    const original = c.run.value, calls = host.call.mock.calls.length;
    c.toggleProcess();
    expect(c.showProcess.value).toBe(true);
    expect(emit).toHaveBeenCalledWith("conversation", false);
    c.toggleProcess();
    expect(c.showProcess.value).toBe(false);
    expect(c.run.value).toBe(original);
    expect(c.runId.value).toBe("run-one");
    expect(host.call.mock.calls).toHaveLength(calls);
  });

  it("runs the saved workflow without a separate activation or enable permission", async () => {
    const { c } = mount(); await flush();
    await c.chooseWorkflow("flow-one"); await flush();
    c.capabilities.value = { read: true, run: true, enable: false, edit: false };
    host.call.mockImplementation(async (aid: string, group: string, body: Record<string, unknown>) =>
      group === "run" ? { ok: true, run: run() } : response(aid, group, body));
    c.prepareRun();
    expect(c.inputOpen.value).toBe(true);
    expect(host.call.mock.calls.filter(([, group]) => group === "run")).toHaveLength(0);
    c.inputs.value.topic = "Reports"; await c.start(); await flush();
    expect(host.call.mock.calls.find(([, group]) => group === "run")?.[2]).toMatchObject({
      action: "run_saved", workflow_id: "flow-one", expected_revision: 1, expected_hash: flow().definition_hash,
      inputs: { topic: "Reports" },
    });
    expect(host.call.mock.calls.some(([, group]) => group === "enable")).toBe(false);
    expect(c.run.value?.id).toBe("run-one");
  });

  it("rechecks unsaved edits and revoked permissions before dispatching a menu action", async () => {
    const { c, emit } = mount();
    await flush();
    await c.chooseWorkflow("flow-one");
    await flush();
    c.workflow.value!.enabled_version = "a".repeat(64);
    const calls = host.call.mock.calls.length;

    c.editorDirty.value = true;
    for (const command of ["edit", "validate"]) await c.workflowAction(command);
    c.prepareRun();
    expect(c.inputOpen.value).toBe(false);
    expect(host.call.mock.calls).toHaveLength(calls);
    expect(emit.mock.calls.some(([event]) => event === "intent")).toBe(false);

    c.editorDirty.value = false;
    c.capabilities.value = { read: true, edit: false, run: false, enable: false };
    await c.workflowAction("edit");
    c.prepareRun();
    expect(c.inputOpen.value).toBe(false);
    expect(host.call.mock.calls).toHaveLength(calls);
  });

  it("submits the saved workflow even when an older version is enabled and leaves conflicts visible", async () => {
    const { c } = mount(); await flush(); await c.chooseWorkflow("flow-one"); await flush();
    const current = { ...flow(), revision: 3, definition_hash: "c".repeat(64), enabled_version: "a".repeat(64), inputs: [{ key: "subject" }] };
    c.workflow.value = current;
    host.call.mockImplementation(async (aid: string, group: string, body: Record<string, unknown>) => {
      if (group === "run") throw new Error("Workflow changed");
      return response(aid, group, body);
    });
    c.prepareRun(); c.inputs.value.subject = "Notes";
    c.workflow.value = { ...current, revision: 4, definition_hash: "d".repeat(64), inputs: [{ key: "other" }] };
    await c.start();
    expect(host.call.mock.calls.find(([, group]) => group === "run")?.[2]).toMatchObject({
      action: "run_saved", expected_revision: 3, expected_hash: current.definition_hash, inputs: { subject: "Notes" },
    });
    expect(c.inputOpen.value).toBe(true);
    expect(c.error.value).toBe("Workflow changed");
    expect(c.runId.value).toBe("");
  });

  it('shows the saved workflow approval mode independently of a legacy activation', async () => {
    const { c } = mount(); await flush(); await c.chooseWorkflow('flow-one'); await flush();
    c.workflow.value = { ...flow(), revision: 2, tool_approval_mode: 'auto', definition_hash: 'b'.repeat(64), enabled_version: 'a'.repeat(64) };
    await c.prepareRun();
    expect(c.runInputApprovalMode.value).toBe('auto');
    c.workflow.value = { ...c.workflow.value, tool_approval_mode: 'strict' };
    expect(c.runInputApprovalMode.value).toBe('auto');
  });

  it("closes a reviewed form on navigation and never starts it in the next session", async () => {
    const { c, props } = mount(); await flush(); await c.chooseWorkflow("flow-one"); await flush();
    c.prepareRun(); expect(c.inputOpen.value).toBe(true);
    await c.chooseRun("run-one"); await flush();
    expect(c.inputOpen.value).toBe(false);
    await c.chooseRun(""); await flush(); c.prepareRun();
    props.sessionId = "session-b"; await flush();
    expect(c.inputOpen.value).toBe(false);
    expect(c.inputs.value).toEqual({});
    await c.start(); expect(host.call.mock.calls.some(([, group]) => group === "run")).toBe(false);
  });

  it("keeps the selected canvas and unsaved state when the same workspace is hidden and reopened", async () => {
    const { c, props } = mount();
    await flush();
    await c.chooseWorkflow("flow-one");
    await flush();
    c.editorDirty.value = true;
    const prepareClose = vi.fn().mockResolvedValue(false);
    c.editor.value = { prepareClose, focusStep: vi.fn() };

    props.visible = false;
    await flush();
    const before = host.list.mock.calls.length;
    await vi.advanceTimersByTimeAsync(12000);
    expect(host.list).toHaveBeenCalledTimes(before);
    expect(c.workflowId.value).toBe("flow-one");
    expect(c.workflow.value?.id).toBe("flow-one");
    expect(c.editorDirty.value).toBe(true);

    props.visible = true;
    await flush();
    expect(c.workflowId.value).toBe("flow-one");
    expect(c.workflow.value?.id).toBe("flow-one");
    expect(c.editorDirty.value).toBe(true);
    expect(prepareClose).not.toHaveBeenCalled();
  });

  it("stays on a dirty draft when leaving for a Run or the list is declined", async () => {
    const { c, emit } = mount();
    await flush();
    await c.chooseWorkflow("flow-one");
    await flush();
    c.editorDirty.value = true;
    const prepareClose = vi.fn().mockResolvedValue(false);
    c.editor.value = { prepareClose, focusStep: vi.fn() };
    const reads = host.call.mock.calls.length;

    await c.chooseRun("run-one");
    await c.back();
    c.prepareRun();
    expect(prepareClose).toHaveBeenCalledTimes(2);
    expect(c.workflowId.value).toBe("flow-one");
    expect(c.runId.value).toBe("");
    expect(c.editorDirty.value).toBe(true);
    expect(c.inputOpen.value).toBe(false);
    expect(host.call).toHaveBeenCalledTimes(reads);
    expect(emit).not.toHaveBeenCalledWith("expand", false);
  });

  it.each(["Agent", "account"])("clears private state on %s change and ignores old list and artifact responses", async change => {
    const { c, props } = mount();
    await flush();
    await c.chooseWorkflow("flow-one", "run-one");
    await flush();
    const oldList = pending<AgentWorkflowResponse>(), oldArtifact = pending<AgentWorkflowResponse>();
    host.list.mockReturnValueOnce(oldList.promise).mockResolvedValueOnce({ ok: true, workflows: [flow(change === "Agent" ? "agent-b" : "agent-a", "new-owner-flow")], capabilities: caps });
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => body.action === "artifact" ? oldArtifact.promise : response(aid, group, body));
    const readingList = c.refresh(), readingArtifact = c.artifact("review");
    c.inputs.value = { topic: "private input" };
    c.files.value = "private-source.md";
    c.inputOpen.value = true;
    c.feedback.value = "private confirmation";
    c.confirmationFeedback.value = { review: "private node feedback" };
    c.selectedStepId.value = "review";
    c.artifactText.value = "private report";
    c.artifactPath.value = "private-report.md";
    c.artifactOpen.value = true;
    c.createName.value = "private new flow";
    c.createTask.value = "private task";
    c.createOpen.value = true;
    c.editorDirty.value = true;

    if (change === "Agent") props.agentId = "agent-b";
    else window.dispatchEvent(new Event("pogo:auth-changed"));
    await flush();
    expect(c.workflow.value).toBeNull();
    expect(c.workflowId.value).toBe("");
    expect(c.run.value).toBeNull();
    expect(c.runId.value).toBe("");
    expect(c.runs.value).toEqual([]);
    expect(c.inputs.value).toEqual({});
    expect(c.files.value).toBe("");
    expect(c.feedback.value).toBe("");
    expect(c.confirmationFeedback.value).toEqual({});
    expect(c.selectedStepId.value).toBe("");
    expect(c.artifactText.value).toBe("");
    expect(c.artifactPath.value).toBe("");
    expect(c.inputOpen.value || c.artifactOpen.value || c.createOpen.value || c.editorDirty.value).toBe(false);
    expect(c.createName.value).toBe("");
    expect(c.createTask.value).toBe("");

    oldList.resolve({ ok: true, workflows: [flow("agent-a", "old-private-flow")], capabilities: caps });
    oldArtifact.resolve({ ok: true, text: "late private report", path: "late-report.md" });
    await Promise.all([readingList, readingArtifact]);
    await flush();
    expect(c.workflows.value.map(item => item.id)).toEqual(["new-owner-flow"]);
    expect(c.workflow.value).toBeNull();
    expect(c.artifactText.value).toBe("");
    expect(c.artifactOpen.value).toBe(false);
  });

  it("retries an uncertain create with the same step identity and request ID", async () => {
    const { c } = mount();
    await flush();
    let attempts = 0;
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => {
      if (body.action !== "create") return response(aid, group, body);
      if (++attempts === 1) return Promise.reject(new Error("connection lost after submission"));
      return Promise.resolve({ ok: true, workflow: flow(aid, "created-flow"), capabilities: caps });
    });
    c.createOpen.value = true;
    c.createName.value = "资料整理";
    c.createTask.value = "整理测试资料";
    c.createOutput.value = "notes.md";
    const filesRevision = treeEpoch.value;
    await c.createWorkflow();
    expect(c.createOpen.value).toBe(true);
    expect(c.error.value).toContain("connection lost");
    expect(treeEpoch.value).toBe(filesRevision);
    await c.createWorkflow();
    await flush();
    expect(treeEpoch.value).toBe(filesRevision + 1);

    const creates = host.call.mock.calls.filter(([, , body]) => body.action === "create");
    expect(creates).toHaveLength(2);
    expect(creates[0]![2].request_id).toBeTruthy();
    expect(creates[0]![2].steps[0].id).toMatch(/^step_[A-Za-z0-9_]+$/);
    expect(creates[1]![2]).toEqual(creates[0]![2]);
    expect(c.workflowId.value).toBe("created-flow");
    expect(c.createOpen.value).toBe(false);
  });

  it("keeps the Agent canvas when changing source conversations and closes the previous run inputs", async () => {
    const { c, props } = mount();
    await flush();
    await c.chooseWorkflow("flow-one");
    await flush();
    const prepareClose = vi.fn().mockResolvedValue(true);
    c.editor.value = { prepareClose, focusStep: vi.fn() };
    c.prepareRun();
    c.inputs.value.topic = "first conversation input";
    c.files.value = "first-session-source.md";
    expect(c.inputOpen.value).toBe(true);
    const reads = host.call.mock.calls.length;
    props.sessionId = "session-b";
    await flush();

    expect(c.workflowId.value).toBe("flow-one");
    expect(c.workflow.value?.id).toBe("flow-one");
    expect(c.editor.value?.prepareClose).toBe(prepareClose);
    expect(c.inputOpen.value).toBe(false);
    expect(host.call).toHaveBeenCalledTimes(reads);
    expect(prepareClose).not.toHaveBeenCalled();
    c.prepareRun();
    expect(c.inputs.value).toEqual({ topic: "" });
    expect(c.files.value).toBe("");
  });

  it.each(['running', 'waiting_confirmation'])("accepts cancellation of a %s Run and waits for its real terminal state", async status => {
    let current: AgentWorkflowRun = { ...run(), status, inputs: { topic: 'Original input' }, steps: [{ step_id: 'review', status: status === 'waiting_confirmation' ? status : 'running', summary: 'Keep prior work' }] };
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => {
      if (group === 'run' && body.action === 'cancel') { current = { ...current, cancel_requested: true }; return Promise.resolve({ ok: true, run: current, capabilities: caps }); }
      if (body.action === 'run') return Promise.resolve({ ok: true, run: current, capabilities: caps });
      if (body.action === 'runs') return Promise.resolve({ ok: true, runs: [current] });
      return response(aid, group, body);
    });
    const { c } = mount(); await flush(); await c.chooseWorkflow('flow-one', 'run-one'); await flush();
    await c.control('cancel'); await flush();
    expect(host.confirm).toHaveBeenCalledWith('agentWorkflow.cancelQuestion', 'agentWorkflow.cancelRun', expect.any(Object));
    expect(host.call.mock.calls.filter(([, group, body]) => group === 'run' && body.action === 'cancel')).toHaveLength(1);
    expect(host.call.mock.calls.find(([, group, body]) => group === 'run' && body.action === 'cancel')![2]).toMatchObject({ workflow_id: 'flow-one', run_id: 'run-one', source_session_id: 'session-a', request_id: expect.any(String) });
    expect(c.runId.value).toBe('run-one'); expect(c.run.value?.status).toBe(status); expect(c.run.value?.cancel_requested).toBe(true); expect(c.waitingSteps.value).toEqual([]);
    current = { ...current, status: 'cancelled' };
    await vi.advanceTimersByTimeAsync(2000); await flush();
    expect(c.run.value?.status).toBe('cancelled'); expect(c.run.value?.inputs).toEqual({ topic: 'Original input' }); expect(c.run.value?.steps?.[0]?.summary).toBe('Keep prior work');
  });
  it.each(['failed', 'cancelled', 'interrupted'])("opens the new Run after agreeing to retry a %s Run and retains the original history", async status => {
    const original: AgentWorkflowRun = { ...run(), status, inputs: { topic: 'Original input' }, steps: [{ step_id: 'review', status, summary: 'Historical result' }] };
    const retried: AgentWorkflowRun = { ...original, id: 'run-two', retry_of: original.id, status: 'queued', steps: [{ step_id: 'review', status: 'pending' }] };
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => {
      if (group === 'run' && body.action === 'retry') return Promise.resolve({ ok: true, run: retried, capabilities: caps });
      if (body.action === 'run') return Promise.resolve({ ok: true, run: body.run_id === 'run-two' ? retried : original, capabilities: caps });
      if (body.action === 'runs') return Promise.resolve({ ok: true, runs: [original, retried] });
      return response(aid, group, body);
    });
    const { c } = mount(); await flush(); await c.chooseWorkflow('flow-one', 'run-one'); await flush();
    await c.control('retry'); await flush();
    expect(host.confirm).toHaveBeenCalledWith('agentWorkflow.retryQuestion', 'agentWorkflow.retry', expect.any(Object));
    const calls = host.call.mock.calls.filter(([, group, body]) => group === 'run' && body.action === 'retry');
    expect(calls).toHaveLength(1); expect(calls[0]![2]).toMatchObject({ workflow_id: 'flow-one', run_id: 'run-one', source_session_id: 'session-a', request_id: expect.any(String) });
    expect(c.runId.value).toBe('run-two'); expect(c.run.value).toMatchObject({ id: 'run-two', retry_of: 'run-one', status: 'queued', inputs: original.inputs, definition: original.definition });
    expect(c.runs.value.find(item => item.id === 'run-one')).toEqual(original);
    await c.chooseRun('run-one'); await flush(); expect(c.run.value).toEqual(original); expect(c.run.value?.steps?.[0]?.summary).toBe('Historical result');
  });
  it.each(['failed', 'cancelled', 'interrupted'])("goes on with the same %s Run from the node where it stopped after agreeing", async status => {
    const original: AgentWorkflowRun = { ...run(), status, error: 'timed out', steps: [{ step_id: 'review', status, summary: 'Stopped here' }], resume_from: 'review' };
    const resumed: AgentWorkflowRun = { ...original, status: 'queued', error: '', steps: [{ step_id: 'review', status: 'queued' }], resume_from: undefined };
    let current = original;
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => {
      if (group === 'run' && body.action === 'resume') { current = resumed; return Promise.resolve({ ok: true, run: resumed, capabilities: caps }); }
      if (body.action === 'run') return Promise.resolve({ ok: true, run: current, capabilities: caps });
      if (body.action === 'runs') return Promise.resolve({ ok: true, runs: [current] });
      return response(aid, group, body);
    });
    const { c } = mount(); await flush(); await c.chooseWorkflow('flow-one', 'run-one'); await flush();
    expect(c.canResume.value).toBe(true); expect(c.resumeFrom.value?.id).toBe('review');
    const revival = host.activity!().revival as number;
    await c.control('resume'); await flush();
    expect(host.confirm).toHaveBeenCalledWith('agentWorkflow.resumeQuestion', 'agentWorkflow.resume', expect.any(Object));
    const calls = host.call.mock.calls.filter(([, group, body]) => group === 'run' && body.action === 'resume');
    expect(calls).toHaveLength(1); expect(calls[0]![2]).toMatchObject({ workflow_id: 'flow-one', run_id: 'run-one', source_session_id: 'session-a', request_id: expect.any(String) });
    expect(host.call.mock.calls.some(([, group, body]) => group === 'run' && body.action === 'retry')).toBe(false);
    expect(c.runId.value).toBe('run-one'); expect(c.run.value?.status).toBe('queued');
    // The same run is going again: its ended activity stream is opened again.
    expect(host.activity!()).toMatchObject({ runId: 'run-one', revival: revival + 1 });
  });
  it("leaves a stopped Run as it was when going on is declined, and never offers it for a node test", async () => {
    const { c } = mount(); await flush(); await c.chooseWorkflow("flow-one", "run-one"); await flush();
    c.run.value = { ...run(), status: "failed", steps: [{ step_id: "review", status: "failed" }], resume_from: "review" };
    host.confirm.mockRejectedValueOnce(new Error("user declined"));
    const requests = host.call.mock.calls.length;
    await c.control("resume");
    expect(host.confirm).toHaveBeenCalledWith("agentWorkflow.resumeQuestion", "agentWorkflow.resume", expect.any(Object));
    expect(host.call).toHaveBeenCalledTimes(requests); expect(c.run.value?.status).toBe("failed");
    // The run moved on while the box was open: nothing is sent.
    host.confirm.mockImplementationOnce(() => { c.run.value = { ...run(), status: "running", steps: [{ step_id: "review", status: "running" }] }; return Promise.resolve("confirm"); });
    c.run.value = { ...run(), status: "failed", steps: [{ step_id: "review", status: "failed" }], resume_from: "review" };
    await c.control("resume");
    expect(host.call).toHaveBeenCalledTimes(requests);
    host.confirm.mockClear();
    c.run.value = { ...run(), status: "failed", trial: true, node_test: { step_id: "review", inputs: {} }, steps: [{ step_id: "review", status: "failed" }] };
    expect(c.canResume.value).toBe(false);
    await c.control("resume");
    expect(host.confirm).not.toHaveBeenCalled(); expect(host.call).toHaveBeenCalledTimes(requests);
  });
  it("does not offer confirmation or submit a retry for a completed Run", async () => {
    const { c } = mount();
    await flush();
    await c.chooseWorkflow("flow-one", "run-one");
    await flush();
    expect(c.run.value?.status).toBe("completed");
    const requests = host.call.mock.calls.length;

    await c.control("retry");
    expect(host.confirm).not.toHaveBeenCalled();
    expect(host.call).toHaveBeenCalledTimes(requests);
  });

  it.each(["failed", "cancelled", "interrupted"])("asks before retrying a %s Run and leaves it unchanged when declined", async status => {
    const { c } = mount();
    await flush();
    await c.chooseWorkflow("flow-one", "run-one");
    await flush();
    c.run.value = { ...run(), status };
    host.confirm.mockRejectedValueOnce(new Error("user declined"));
    const requests = host.call.mock.calls.length;

    await c.control("retry");
    expect(host.confirm).toHaveBeenCalledWith("agentWorkflow.retryQuestion", "agentWorkflow.retry", expect.any(Object));
    expect(host.call).toHaveBeenCalledTimes(requests);
    expect(c.run.value?.status).toBe(status);
    expect(c.runId.value).toBe("run-one");
  });
});

describe("the run status bar's ways to go again", () => {
  const badge = clientComponent(AgentWorkflowRunBadge, "./agent-workflow/AgentWorkflowRunBadge.vue");
  async function render(current: AgentWorkflowRun, capabilities: AgentWorkflowCapabilities = caps) {
    vi.stubGlobal("document", new EventTarget());
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => {
      if (body.action === "run") return Promise.resolve({ ok: true, capabilities, run: current });
      if (body.action === "runs") return Promise.resolve({ ok: true, runs: [current], capabilities });
      return response(aid, group, body);
    });
    const { c, props } = mount();
    await flush(); await c.chooseWorkflow("flow-one", current.id); await flush();
    const { app, root } = mountComponent({ ...AgentWorkflowSheet, setup: () => c } as Component, "./AgentWorkflowSheet.vue", props, app => {
      app.component("el-dialog", defineComponent({ props: ["modelValue"], setup: (p, { slots }) => () => p.modelValue ? h("section", slots.default?.()) : null }));
      app.component("AgentWorkflowEditor", defineComponent({ setup(_, { expose }) { expose({ prepareClose: () => true }); return () => null; } }));
      app.component("AgentWorkflowRunBadge", badge);
      for (const child of ["AgentWorkflowRunHistory", "AgentWorkflowRunInputs", "ArrowLeft", "ArrowRight", "ChatLineRound", "Check", "Clock", "Close", "Delete", "MarkdownView", "MoreFilled", "PgIconButton", "PgMenu", "Plus", "Refresh", "Share", "TaskContextRing", "TaskSessionResult", "Upload", "WorkflowDiagnostics", "WorkflowEventBindings", "WorkflowListenerStatus"]) app.component(child, () => null);
    });
    host.cleanup.push(() => app.unmount());
    await flush();
    const byId = (id: string) => flat(root).find(node => node.props["data-testid"] === id);
    const notes = () => flat(root).filter(node => node.props.class === "af-note").map(text);
    return { c, byId, notes };
  }
  const stopped = (status: string, extra: Partial<AgentWorkflowRun> = {}): AgentWorkflowRun => ({ ...run(), status, error: "超时", steps: [{ step_id: "review", status }], ...extra });

  it.each([
    ["failed", "review", true, true], ["cancelled", "review", true, true], ["interrupted", "review", true, true],
    // The server finds nothing to go on with (all left was left out by a condition).
    ["failed", undefined, false, true],
    // Nor once the conversation a step was to go on in is gone (its session_gone).
    ["interrupted", undefined, false, true],
    ["queued", undefined, false, false], ["running", undefined, false, false], ["waiting_confirmation", undefined, false, false], ["completed", undefined, false, false],
  ])("a %s run going on from %s offers continue %s and from the start %s", async (status, from, resume, retry) => {
    const { byId } = await render(stopped(status, from ? { resume_from: from } : {}));
    expect(!!byId("workflow-resume")).toBe(resume);
    expect(!!byId("workflow-retry")).toBe(retry);
  });
  it("offers a node test only a run from the start, and holds both buttons while a request is out", async () => {
    const { c, byId } = await render(stopped("failed", { trial: true, node_test: { step_id: "review", inputs: {} } }));
    expect(byId("workflow-resume")).toBeUndefined(); expect(byId("workflow-retry")?.props.disabled).toBe(false);
    c.run.value = stopped("failed", { resume_from: "review" }); await flush();
    expect(byId("workflow-resume")?.props.disabled).toBe(false);
    c.busy.value = true; await flush();
    expect(byId("workflow-resume")?.props.disabled).toBe(true); expect(byId("workflow-retry")?.props.disabled).toBe(true);
  });
  it.each([
    [{ resume_from: "review" }, caps, "agentWorkflow.interruptedHint"],
    [{}, caps, "agentWorkflow.interruptedHintRetry"],
    [{ resume_from: "review" }, { ...caps, run: false }, "agentWorkflow.interruptedHintCheck"],
  ])("tells an interrupted run's next step as the buttons on screen allow (%o)", async (extra, capabilities, hint) => {
    const { notes } = await render(stopped("interrupted", extra), capabilities);
    expect(notes()).toContain(hint);
  });
});

describe("graph run node controls", () => {
  const graphRun = (): AgentWorkflowRun => {
    const definition: AgentWorkflowDefinition = {
      ...flow(), graph: { version: 1, edges: [
        { source: "__input", target: "fork" }, { source: "fork", target: "left" }, { source: "fork", target: "right" },
        { source: "left", target: "reviewA" }, { source: "right", target: "reviewB" },
        { source: "reviewA", target: "merge" }, { source: "reviewB", target: "merge" }, { source: "merge", target: "__output" },
      ] },
      steps: [
        { id: "fork", kind: "parallel" },
        { id: "left", kind: "agent", task: "整理资料" },
        { id: "reviewA", kind: "confirm", prompt: "确认A" },
        { id: "right", kind: "agent", task: "核对来源" },
        { id: "reviewB", kind: "confirm", prompt: "确认B" },
        { id: "merge", kind: "join" },
      ],
    };
    return { ...run(), status: "running", definition, current_step: 0, execution_session_id: "left-session", steps: [
      { step_id: "fork", status: "completed" },
      { step_id: "left", status: "completed", session_id: "left-session" },
      { step_id: "reviewA", status: "waiting_confirmation" },
      { step_id: "right", status: "running", session_id: "right-session" },
      { step_id: "reviewB", status: "waiting_confirmation" },
      { step_id: "merge", status: "queued" },
    ] };
  };
  it("opens the exact requested waiting node without confirming either parallel branch", async () => {
    const trial = graphRun();
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) =>
      body.action === "run" ? Promise.resolve({ ok: true, run: trial, capabilities: caps }) : response(aid, group, body));
    const { c } = mount({ workflowId: trial.workflow_id, runId: trial.id, stepId: "reviewB", sequence: 1 });
    await flush();
    expect(c.selectedStepId.value).toBe("reviewB");
    expect(c.showProcess.value).toBe(false);
    expect(host.call.mock.calls.filter(([, group]) => group === "confirm")).toHaveLength(0);
  });
  it("confirms the selected waiting node while another branch runs, retaining other feedback", async () => {
    const { c } = mount();
    await flush();
    await c.chooseWorkflow("flow-one", "run-one");
    await flush();
    let current = graphRun();
    c.run.value = current;
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => {
      if (group === "confirm") {
        current = { ...current, steps: current.steps!.map(step => step.step_id === body.step_id ? { ...step, status: "completed", feedback: String(body.feedback) } : step) };
        return Promise.resolve({ ok: true, run: current, capabilities: caps });
      }
      if (body.action === "run") return Promise.resolve({ ok: true, run: current, capabilities: caps });
      return response(aid, group, body);
    });
    c.setFeedback("reviewA", "先核对A");
    c.setFeedback("reviewB", "B可以继续");
    expect(c.waitingSteps.value.map(step => step.id)).toEqual(["reviewA", "reviewB"]);
    await c.confirm("reviewB");
    await flush();
    const confirmations = host.call.mock.calls.filter(([, group]) => group === "confirm");
    expect(confirmations).toHaveLength(1);
    expect(confirmations[0]![2]).toMatchObject({ run_id: "run-one", step_id: "reviewB", feedback: "B可以继续" });
    expect(c.confirmationFeedback.value).toEqual({ reviewA: "先核对A" });
    expect(c.waitingSteps.value.map(step => step.id)).toEqual(["reviewA"]);
    await c.confirm("reviewB");
    await c.confirm("right");
    expect(host.call.mock.calls.filter(([, group]) => group === "confirm")).toHaveLength(1);
  });
  it("selects the actual node execution session and does not attach a session to a control node", async () => {
    const { c } = mount();
    await flush();
    await c.chooseWorkflow("flow-one", "run-one");
    await flush();
    c.run.value = graphRun();
    expect(c.processSessionId.value).toBe("right-session");
    c.selectStep("left");
    expect(c.processSessionId.value).toBe("left-session");
    c.selectStep("merge");
    expect(c.processSessionId.value).toBe("");
    c.selectStep("right");
    expect(c.processSessionId.value).toBe("right-session");
  });
  it("keeps a manually selected node while another parallel branch runs and opens only one detail surface", async () => {
    const { c } = mount(); await flush(); await c.chooseWorkflow("flow-one", "run-one"); await flush();
    const value = graphRun(); value.steps = value.steps!.map(step => ({ ...step, active_run_id: `attempt-${step.step_id}` })); c.run.value = value;
    c.showProcess.value = true; c.selectStep("left"); c.nodeProcessChanged(true, "left");
    expect(c.showProcess.value).toBe(false); expect(c.nodeProcessOpen.value).toBe(true);
    expect(c.processSessionId.value).toBe("left-session"); expect(c.processActiveRunId.value).toBe("attempt-left");
    c.run.value = { ...value, steps: value.steps!.map(step => ({ ...step, status: step.step_id === 'left' ? 'completed' : step.status })) };
    expect(c.processSessionId.value).toBe("left-session"); expect(c.selectedStepId.value).toBe("left");
    c.chooseProcessStep("right");
    expect(c.showProcess.value).toBe(true); expect(c.nodeProcessOpen.value).toBe(false);
    expect(c.processSessionId.value).toBe("right-session"); expect(c.processActiveRunId.value).toBe("attempt-right");
    c.chooseProcessStep("merge"); expect(c.processSessionId.value).toBe("right-session");
  });
  it("clears node detail selection when changing Agents", async () => {
    const { c, props } = mount(); await flush(); await c.chooseWorkflow("flow-one", "run-one"); await flush();
    c.run.value = graphRun(); c.selectStep("left"); c.nodeProcessChanged(true, "left");
    props.agentId = "agent-b"; await flush();
    expect(c.nodeProcessOpen.value).toBe(false); expect(c.nodeProcessStepId.value).toBe(""); expect(c.run.value).toBeNull();
  });
  it("uses node sessions for resource-bound sequential runs and keeps legacy session routing", async()=>{
    const {c}=mount();await flush();await c.chooseWorkflow('flow-one','run-one');await flush();
    const value=graphRun();delete value.definition.graph;
    value.resources={version:1,nodes:{left:{skills:[{id:'embedded:docs',name:'docs',version:'v1',path:'resources/left/skill/SKILL.md',sha256:'a'.repeat(64)}]}}};
    value.execution_session_id='left-session';c.run.value=value;c.selectStep('right');expect(c.processSessionId.value).toBe('right-session');
    delete value.resources;c.run.value={...value};expect(c.processSessionId.value).toBe('left-session');
  });
  it("opens actual execution details after selecting a confirmation or control node", async () => {
    const { c } = mount();
    await flush(); await c.chooseWorkflow("flow-one", "run-one"); await flush();
    c.run.value = graphRun();
    c.selectStep("reviewA");
    expect(c.processSessionId.value).toBe("");
    c.toggleProcess();
    expect(c.processSessionId.value).toBe("right-session");
    c.toggleProcess();
    c.run.value = { ...graphRun(), status: "completed", steps: graphRun().steps!.map(step => ({ ...step, status: "completed" })) };
    c.selectStep("merge");
    c.toggleProcess();
    expect(c.processSessionId.value).toBe("right-session");
  });
  it.each(["cancelled", "failed", "interrupted", "completed"])("does not allow a stale waiting-node confirmation after the graph is %s", async status => {
    const { c } = mount();
    await flush();
    await c.chooseWorkflow("flow-one", "run-one");
    await flush();
    c.run.value = { ...graphRun(), status };
    const requests = host.call.mock.calls.length;
    expect(c.waitingSteps.value).toEqual([]);
    await c.confirm("reviewA");
    expect(host.call).toHaveBeenCalledTimes(requests);
  });
});

describe("deleting a workflow with its history (彻底删除)", () => {
  const removed = (id: string, extra: Partial<AgentWorkflowDefinition> = {}): AgentWorkflowDefinition =>
    ({ ...flow("agent-a", id), name: `已移除 ${id}`, revision: 3, deleted: true, archived: true, ...extra });
  const vnodeText = (node: unknown): string => typeof node === "string" ? node
    : Array.isArray(node) ? node.map(vnodeText).join(" ")
    : node && typeof node === "object" && "children" in node ? vnodeText((node as { children: unknown }).children) : "";
  const purges = () => host.call.mock.calls.filter(([, , body]) => ["purge", "purge_removed"].includes(String(body.action)));

  it("deletes from the delete dialog without asking again, and closes the workflow it deleted", async () => {
    const first = flow(), second = { ...flow("agent-a", "flow-two"), name: "独立测试流程", revision: 7 };
    let gone = false;
    host.list.mockImplementation(() => Promise.resolve({ ok: true, workflows: gone ? [first] : [first, second], capabilities: caps }));
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => {
      if (body.action === "purge") { gone = true; return Promise.resolve({ ok: true, purged: [body.workflow_id], capabilities: caps }); }
      return response(aid, group, body);
    });
    const { c } = mount(); await flush();
    await c.chooseWorkflow("flow-two"); await flush();
    const deleting = c.deleteWorkflow(second); await flush();
    c.deleteChoice.value!.answer("purge"); await deleting; await flush();
    // The dialog said what goes; choosing 彻底删除 there is the confirmation.
    expect(host.confirmAction).not.toHaveBeenCalled();
    expect(purges()).toEqual([["agent-a", "edit", { action: "purge", workflow_id: "flow-two", expected_revision: 7, request_id: expect.any(String) }]]);
    expect(host.call.mock.calls.some(([, , body]) => body.action === "delete")).toBe(false);
    expect(c.workflowId.value).toBe(""); expect(c.workflow.value).toBeNull();
    expect(c.visibleWorkflows.value.map(item => item.id)).toEqual(["flow-one"]);
    expect(c.notice.value).toBe("agentWorkflow.purgedNotice"); expect(c.error.value).toBe("");
  });

  it("asks before deleting one removed workflow, and takes one that is already gone as deleted", async () => {
    const one = removed("flow-r1"), two = removed("flow-r2", { deleted: false });
    let listed = [one, two];
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => {
      if (body.action === "list") return Promise.resolve({ ok: true, workflows: listed, capabilities: caps });
      if (body.action === "purge" && body.workflow_id === "flow-r2") return Promise.reject(Object.assign(new Error("not found"), { status: 404 }));
      if (body.action === "purge") { listed = listed.filter(item => item.id !== body.workflow_id); return Promise.resolve({ ok: true, purged: [body.workflow_id], capabilities: caps }); }
      return response(aid, group, body);
    });
    const { c } = mount(); await flush();
    await c.setDeletedView(true); await flush();
    expect(c.purgeTargets.value.map(item => item.id).sort()).toEqual(["flow-r1", "flow-r2"]);
    host.confirmAction.mockResolvedValueOnce(false);
    await c.purgeWorkflow(one); await flush();
    expect(host.confirmAction).toHaveBeenCalledWith({ title: "agentWorkflow.purgeTitle", body: "agentWorkflow.purgeBody", confirm: "agentWorkflow.purge", cancel: "common.cancel", danger: true, sheet: true });
    expect(purges()).toEqual([]); expect(c.deletingFlowId.value).toBe("");
    await c.purgeWorkflow(one); await flush();
    expect(purges()).toEqual([["agent-a", "edit", { action: "purge", workflow_id: "flow-r1", expected_revision: 3, request_id: expect.any(String) }]]);
    expect(c.notice.value).toBe("agentWorkflow.purgedNotice");
    expect(c.visibleWorkflows.value.map(item => item.id)).toEqual(["flow-r2"]);
    // Deleted meanwhile from elsewhere: nothing to report, and the list moves on.
    listed = [];
    await c.purgeWorkflow(two); await flush();
    expect(c.error.value).toBe(""); expect(c.visibleWorkflows.value).toEqual([]);
  });

  it("clears the removed list in one go: names what goes, leaves a workflow still running, reports what could not go", async () => {
    vi.stubGlobal("document", new EventTarget());
    let listed = [removed("flow-r1"), removed("flow-r2"), removed("flow-r3", { deleted: false }), removed("flow-busy")];
    const status = [{ id: "run-busy", workflow_id: "flow-busy", name: "已移除 flow-busy", status: "running", cancel_requested: false, created_at: 1, updated_at: 2 }];
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) => {
      if (body.action === "run_status") return Promise.resolve({ ok: true, agent_id: aid, run_status: status });
      if (body.action === "list") return Promise.resolve({ ok: true, workflows: listed, capabilities: caps });
      if (body.action === "purge_removed") {
        listed = listed.filter(item => ["flow-busy", "flow-r2"].includes(item.id));
        return Promise.resolve({ ok: true, capabilities: caps, purged: ["flow-r1"], failed: [
          { workflow_id: "flow-r2", status: 409, error: "conflict" }, { workflow_id: "flow-r3", status: 404, error: "taskqueue: not found" },
        ] });
      }
      return response(aid, group, body);
    });
    const statusScope = effectScope();
    scopes.push(statusScope);
    host.overview = statusScope.run(() => useAgentWorkflowRunStatus(() => ({ agentId: "agent-a" })))!;
    const { c } = mount(); await flush();
    await c.setDeletedView(true); await flush();
    expect(c.purgeTargets.value.map(item => item.id)).toEqual(["flow-r1", "flow-r2", "flow-r3"]);
    expect(c.canPurge(removed("flow-busy"))).toBe(false);
    await c.purgeRemoved(); await flush();
    const options = host.confirmAction.mock.calls[host.confirmAction.mock.calls.length - 1]![0] as { title: string; body: unknown; confirm: string; danger: boolean; sheet: boolean };
    expect(options).toMatchObject({ title: "agentWorkflow.purgeAllTitle", confirm: "agentWorkflow.purgeAll", cancel: "common.cancel", danger: true, sheet: true });
    const said = vnodeText(options.body);
    for (const name of ["已移除 flow-r1", "已移除 flow-r2", "已移除 flow-r3", "agentWorkflow.purgeAllBody", "agentWorkflow.purgeAllSkipped"]) expect(said).toContain(name);
    expect(said).not.toContain("flow-busy");
    expect(purges()).toEqual([["agent-a", "edit", { action: "purge_removed", request_id: expect.any(String), workflows: [
      { workflow_id: "flow-r1", expected_revision: 3 }, { workflow_id: "flow-r2", expected_revision: 3 }, { workflow_id: "flow-r3", expected_revision: 3 },
    ] }]]);
    expect(c.notice.value).toBe("agentWorkflow.purgedAllNotice");
    // The one already gone is not news; the one that stayed says why.
    expect(c.error.value).toBe("agentWorkflow.purgeFailed");
    expect(c.visibleWorkflows.value.map(item => item.id)).toEqual(["flow-busy", "flow-r2"]);
    expect(c.deletingFlowId.value).toBe("");
  });

  it("does nothing when the clear-all box is declined, for an Agent that may not edit, or while something is under way", async () => {
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) =>
      body.action === "list" ? Promise.resolve({ ok: true, workflows: [removed("flow-r1")], capabilities: caps }) : response(aid, group, body));
    const { c } = mount(); await flush();
    await c.purgeRemoved();
    expect(host.confirmAction).not.toHaveBeenCalled();
    await c.setDeletedView(true); await flush();
    host.confirmAction.mockResolvedValueOnce(false);
    await c.purgeRemoved(); await flush();
    expect(host.confirmAction).toHaveBeenCalledTimes(1); expect(purges()).toEqual([]);
    c.busy.value = true;
    expect(c.removedIdle.value).toBe(false); expect(c.canPurge(removed("flow-r1"))).toBe(false);
    await c.purgeRemoved(); await c.purgeWorkflow(removed("flow-r1"));
    c.busy.value = false;
    c.capabilities.value = { ...caps, edit: false };
    expect(c.removedIdle.value).toBe(false); expect(c.canPurge(removed("flow-r1"))).toBe(false);
    await c.purgeRemoved(); await c.purgeWorkflow(removed("flow-r1"));
    expect(host.confirmAction).toHaveBeenCalledTimes(1); expect(purges()).toEqual([]);
  });

  it("draws 全部彻底删除 and each row's own button in the removed list only", async () => {
    vi.stubGlobal("document", new EventTarget());
    host.call.mockImplementation((aid: string, group: string, body: Record<string, unknown>) =>
      body.action === "list" ? Promise.resolve({ ok: true, workflows: [removed("flow-r1"), removed("flow-r2")], capabilities: caps }) : response(aid, group, body));
    const { c, props } = mount(); await flush();
    const { app, root } = mountComponent({ ...AgentWorkflowSheet, setup: () => c } as Component, "./AgentWorkflowSheet.vue", props, app => {
      app.component("el-dialog", defineComponent({ props: ["modelValue"], setup: (p, { slots }) => () => p.modelValue ? h("section", slots.default?.()) : null }));
      app.component("PgIconButton", defineComponent({ inheritAttrs: false, props: ["label", "disabled", "size", "tip"], setup: (p, { attrs, slots }) => () => h("button", { ...attrs, "aria-label": p.label, disabled: p.disabled }, slots.default?.()) }));
      for (const child of ["AgentWorkflowRunHistory", "AgentWorkflowRunInputs", "AgentWorkflowRunBadge", "ChevronLeft", "ChevronRight", "Check", "Clock", "Close", "Delete", "MarkdownView", "More", "PgEmpty", "PgMenu", "Plus", "Refresh", "Upload", "Workflow", "TaskContextRing", "TaskSessionResult", "WorkflowDiagnostics", "WorkflowEventBindings", "WorkflowListenerStatus", "WorkflowTemplateImport", "WorkflowDeleteDialog"]) app.component(child, () => null);
    });
    host.cleanup.push(() => app.unmount());
    const byTestId = (id: string) => flat(root).filter(node => node.props["data-testid"] === id);
    expect(byTestId("workflow-purge-all")).toHaveLength(0); expect(byTestId("workflow-purge-row")).toHaveLength(0);
    await c.setDeletedView(true); await flush();
    expect(byTestId("workflow-purge-all")).toHaveLength(1);
    const rows = byTestId("workflow-purge-row");
    expect(rows.map(row => row.props["data-workflow-id"]).sort()).toEqual(["flow-r1", "flow-r2"]);
    expect(rows[0]!.props["aria-label"]).toBe("agentWorkflow.purgeNamed");
    host.confirmAction.mockResolvedValueOnce(false);
    await click(rows[0]!);
    expect(host.confirmAction).toHaveBeenCalledWith(expect.objectContaining({ title: "agentWorkflow.purgeTitle", danger: true }));
    await click(byTestId("workflow-purge-all")[0]!);
    expect(host.confirmAction).toHaveBeenLastCalledWith(expect.objectContaining({ title: "agentWorkflow.purgeAllTitle", danger: true }));
  });
});
