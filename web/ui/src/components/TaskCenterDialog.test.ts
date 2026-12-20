import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick, reactive, type Ref } from "vue";
import type { BackgroundTask, BackgroundTaskCenter, BackgroundTaskRun } from "@/api/taskCenterApi";
import type { ScheduleJob } from "@/api/types";
const host = vi.hoisted(() => ({ list: vi.fn(), jobs: vi.fn(), enabled: vi.fn(), cancel: vi.fn(), retry: vi.fn(), detail: vi.fn(), history: vi.fn(), runNow: vi.fn(), remove: vi.fn(), inbox: vi.fn(), opened: vi.fn(), seen: vi.fn(), cleanup: [] as (() => void)[] }));
vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), onBeforeUnmount: (fn: () => void) => host.cleanup.push(fn), useSSRContext: () => ({ modules: new Set() }) }));
vi.mock("vue-i18n", async original => { const { ref } = await import("vue"); return { ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: (key: string) => key, locale: ref("zh-CN") }) }; });
vi.mock("@/api/taskCenterApi", () => ({ taskCenterApi: { list: host.list, setEnabled: host.enabled, cancel: host.cancel, retry: host.retry, inbox: host.inbox, inboxOpened: host.opened, inboxSeen: host.seen } }));
vi.mock("@/api/client", () => ({ api: { scheduleJobs: host.jobs, scheduleJob: host.detail, scheduleRuns: host.history, scheduleRunNow: host.runNow, scheduleDeleteJob: host.remove } }));
vi.mock("./TaskEditor.vue", () => ({ default: {} })); vi.mock("./OrderedMessageContent.vue", () => ({ default: {} })); vi.mock("./ConfirmDialog.vue", () => ({ default: {} })); vi.mock("./DocUpdateDialog.vue", () => ({ default: {} }));
import { taskLine } from "@/agent/taskRows";
import TaskCenterDialog from "./TaskCenterDialog.vue";
interface Controller {
  tasks: Ref<BackgroundTask[]>; runs: Ref<BackgroundTaskRun[]>; view: Ref<"tasks" | "runs">; page: Ref<"list" | "task" | "run" | "editor">; runList: Ref<{ shown: BackgroundTaskRun[]; hidden: number }>; jobs: Ref<Map<string, ScheduleJob>>; queueError: Ref<string>; loadError: Ref<string>; loading: Ref<boolean>; attention: Ref<boolean>;
  selectedTaskId: Ref<string>; selectedRunId: Ref<string>; selectedInterruptedRun: Ref<BackgroundTaskRun | null>; selectedSchedule: Ref<ScheduleJob | null>; detailError: Ref<string>; editorOpen: Ref<boolean>; editing: Ref<ScheduleJob | null>; editorVersion: Ref<number>;
  openTask(task: BackgroundTask): void; openRun(run: BackgroundTaskRun, from?: string): void; backToList(): void; runActionOf(run: BackgroundTaskRun): string | null;
  runLine(run: BackgroundTaskRun): { text: string; tone: string }; runRecordLine(run: BackgroundTaskRun): { text: string; tone: string };
  lineOf(task: BackgroundTask): { text: string; tone: string }; triggerText(run: BackgroundTaskRun): string;
  editor: Ref<{ confirmLeave(): Promise<boolean> } | null>; confirm: Ref<{ ask(options: unknown): Promise<boolean> } | null>;
  load(silent?: boolean): Promise<void>; loadTaskDetail(task: BackgroundTask): Promise<void>; switchView(view: "tasks" | "runs"): void; openEdit(task: BackgroundTask): Promise<void>; close(): Promise<void>; saved(job: ScheduleJob): Promise<void>;
  mutateTask(task: BackgroundTask, action: "pause" | "resume" | "run" | "remove"): Promise<void>; mutateRun(run: BackgroundTaskRun, action: "cancel" | "retry"): Promise<void>; openRunResult(run: BackgroundTaskRun): void; openTaskResult(task: BackgroundTask): void; canOpenRunResult(run: BackgroundTaskRun): boolean; canOpenTaskResult(task: BackgroundTask): boolean; editable(task: BackgroundTask): boolean; canRunNow(task: BackgroundTask): boolean; canToggle(task: BackgroundTask): boolean;
}
const scopes: ReturnType<typeof effectScope>[] = [];
const task = (extra: Partial<BackgroundTask> = {}): BackgroundTask => ({ id: "schedule:j1", source: "schedule", source_id: "j1", title: "A 晨报", description: "整理新闻", agent_id: "a", trigger: "time", executor: "agent", enabled: true, state: "ready", queued_count: 0, running_count: 0, pending_events: 0, attention: false, can_manage: true, ...extra });
const watchTask = (): BackgroundTask => task({ id: "sentinel:w1", source: "sentinel", source_id: "w1", title: "B 业务监听", trigger: "condition", state: "watching" });
const run = (extra: Partial<BackgroundTaskRun> = {}): BackgroundTaskRun => ({ id: "r1", task_id: "schedule:j1", source: "schedule", source_id: "j1", title: "A 晨报", agent_id: "a", trigger: "manual", status: "queued", revision: 3, attempt: 1, cancel_requested: false, created_at: 100, can_cancel: true, can_retry: false, waiting_human: false, ...extra });
const job = (extra: Partial<ScheduleJob> = {}): ScheduleJob => ({ id: "j1", title: "晨报", prompt: "整理新闻", agent_id: "a", workdir: "", kind: "every", every_sec: 60, enabled: true, created_at: "2026-10-23T10:00:00Z", next_run: null, ...extra });
const info = (extra: Partial<BackgroundTaskCenter> = {}): BackgroundTaskCenter => ({ tasks: [task(), watchTask()], runs: [], ...extra });
function pending<T>() { let resolve!: (value: T) => void; const promise = new Promise<T>(done => { resolve = done; }); return { promise, resolve }; }
async function flush() { for (let n = 0; n < 8; n++) await Promise.resolve(); await nextTick(); }
function mount(extra: Record<string, unknown> = {}) {
  const props = reactive({ modelValue: true, agentId: "a", agentName: "助理", sessionId: "s1", agents: [], models: [], isAdmin: false, ...extra });
  const emit = vi.fn(), scope = effectScope(); scopes.push(scope);
  const c = scope.run(() => (TaskCenterDialog as unknown as { setup(props: unknown, context: unknown): Controller }).setup(props, { emit, expose() {} }))!;
  return { c, props, emit };
}
beforeEach(() => {
  vi.useFakeTimers(); host.list.mockReset().mockResolvedValue(info()); host.jobs.mockReset().mockResolvedValue({ jobs: [job()], dir: "", backend: "" }); host.enabled.mockReset().mockResolvedValue({}); host.cancel.mockReset().mockResolvedValue({}); host.retry.mockReset().mockResolvedValue({}); host.detail.mockReset().mockResolvedValue({ job: job() }); host.history.mockReset().mockResolvedValue({ runs: [], log_tail: [], log_path: "" }); host.runNow.mockReset().mockResolvedValue({}); host.remove.mockReset().mockResolvedValue({});
  host.inbox.mockReset().mockRejectedValue(new Error("no inbox")); host.opened.mockReset().mockResolvedValue({ created: 0, seen: {}, opened: [] }); host.seen.mockReset();
});
afterEach(() => { for (const cleanup of host.cleanup.splice(0)) cleanup(); for (const scope of scopes.splice(0)) scope.stop(); vi.useRealTimers(); });
describe("Schedules and watches", () => {
  it("marks tasks that run in the original conversation on their second line", async () => {
    const { c } = mount(); await flush();
    expect(c.lineOf(task()).text).not.toContain("tasks.inOriginalConversation");
    c.jobs.value.set("j1", job({ continue_session_id: "original" }));
    expect(c.lineOf(task()).text).toMatch(/ · tasks.inOriginalConversation$/);
  });
  it("blocks immediate running after the latest execution was interrupted and directs review to that history", async () => {
    const interrupted = run({ id: "unreviewed", status: "interrupted", can_retry: true });
    host.list.mockResolvedValueOnce(info({ runs: [interrupted] }));
    const { c } = mount(); await flush();
    expect(c.canRunNow(task())).toBe(false);
    expect(c.canRunNow(task({ id: "schedule:other", source_id: "other" }))).toBe(true);
    c.openTask(task()); await flush();
    expect(c.page.value).toBe("task");
    expect(c.selectedInterruptedRun.value?.id).toBe(interrupted.id);
    await c.mutateTask(task(), "run"); expect(host.runNow).not.toHaveBeenCalled();
    c.openRun(c.selectedInterruptedRun.value!);
    expect(c.page.value).toBe("run"); expect(c.selectedRunId.value).toBe(interrupted.id);
  });
  // A run the server started by itself after a crash, in the interrupted
  // run's own conversation, says so rather than passing for a scheduled one.
  it("names a run that went on after a restart as such", async () => {
    const { c } = mount(); await flush();
    expect(c.triggerText(run({ id: "again", trigger: "restart" }))).toBe("tasks.triggerRestart");
    expect(c.triggerText(run({ id: "retried", trigger: "retry" }))).toBe("tasks.triggerRetry");
  });
  it("does not permanently block a plan whose newer explicit retry has completed", async () => {
    const interrupted = run({ id: "old", status: "interrupted", created_at: 1 });
    const completed = run({ id: "retry", status: "completed", trigger: "retry", created_at: 2, attempt: 2 });
    host.list.mockResolvedValueOnce(info({ runs: [completed, interrupted] }));
    const { c } = mount(); await flush();
    c.openTask(task()); await flush();
    expect(c.canRunNow(task())).toBe(true); expect(c.selectedInterruptedRun.value).toBeNull();
    await c.mutateTask(task(), "run"); expect(host.runNow).toHaveBeenCalledWith("j1");
  });
  it("requires an Agent and never expands administrators into a global task view", async () => { const { c } = mount({ agentId: "", isAdmin: true }); await flush(); expect(host.list).not.toHaveBeenCalled(); await c.openEdit(task()); expect(c.editorOpen.value).toBe(false); });
  it("lists both schedules and listeners within the current Agent only", async () => { host.list.mockResolvedValueOnce(info({ tasks: [task(), watchTask(), task({ id: "schedule:foreign", agent_id: "b" })], runs: [run({ id: "foreign", agent_id: "b" })] })); const { c } = mount({ isAdmin: true }); await flush(); expect(c.tasks.value.map(item => item.id)).toEqual(["schedule:j1", "sentinel:w1"]); expect(c.runs.value).toEqual([]); expect(host.list).toHaveBeenCalledWith("a", expect.any(AbortSignal)); });
  it("rejects a late list after Agent switch and aborts the previous transport", async () => { const result = pending<BackgroundTaskCenter>(); host.list.mockReturnValueOnce(result.promise); const { c, props } = mount(); const signal = host.list.mock.calls[0][1] as AbortSignal; host.list.mockResolvedValueOnce(info({ tasks: [task({ id: "schedule:b", agent_id: "b" })] })); props.agentId = "b"; await flush(); expect(signal.aborted).toBe(true); result.resolve(info()); await flush(); expect(c.tasks.value.map(item => item.agent_id)).toEqual(["b"]); });
  it("does not disguise queue load failure as an empty successful state", async () => { host.list.mockResolvedValueOnce(info({ queue_error: "database unavailable" })); const { c, emit } = mount(); await flush(); expect(c.tasks.value).toHaveLength(2); expect(c.queueError.value).toBe("database unavailable"); expect(c.attention.value).toBe(true); expect(emit).toHaveBeenCalledWith("attention", true); });
  // Board 40: in the run records a waiting run has the "等你确认" tag beside its
  // line, so the line says where the run stands; on a page of its own, with no
  // tag beside it, the line says the waiting itself.
  it("does not say twice that a run waits for you: the tag in the run records, the line everywhere else", async () => {
    const waiting = run({ id: "waiting", status: "completed", waiting_human: true, created_at: 2, session_id: "s-wait" });
    const done = run({ id: "done", status: "completed", created_at: 3, session_id: "s-done" });
    host.list.mockResolvedValueOnce(info({ runs: [waiting, done] })); const { c } = mount(); await flush();
    expect(c.runActionOf(waiting)).toBe("confirm");
    expect(c.runRecordLine(waiting)).toMatchObject({ tone: "normal" }); expect(c.runRecordLine(waiting).text).toMatch(/还没跑完$/);
    expect(c.runLine(waiting)).toMatchObject({ tone: "warning" }); expect(c.runLine(waiting).text).toMatch(/等你确认$/);
    // A run with nothing to say about waiting reads the same in both places.
    expect(c.runRecordLine(done)).toEqual(c.runLine(done));
    // A waiting run the page cannot open has no tag, so its line keeps the words.
    const closed = run({ id: "closed", status: "completed", waiting_human: true, created_at: 4 });
    expect(c.runActionOf(closed)).toBeNull(); expect(c.runRecordLine(closed).text).toMatch(/等你确认$/);
  });
  it("shows a human wait on its task's row and every run, newest first, in the run records", async () => { host.list.mockResolvedValueOnce(info({ runs: [run({ created_at: 1 }), run({ id: "waiting", status: "completed", waiting_human: true, created_at: 2, session_id: "s-wait" }), run({ id: "done", status: "completed", created_at: 3 })] })); const { c } = mount(); await flush(); expect(taskLine(task(), c.runs.value).kind).toBe("waiting"); expect(c.runList.value.shown.map(item => item.id)).toEqual(["done", "waiting", "r1"]); expect(c.runActionOf(c.runs.value[1]!)).toBe("confirm"); });
  it("blocks editing, deletion and another run while a human wait has no active execution counter", async () => { host.list.mockResolvedValueOnce(info({ runs: [run({ status: "completed", waiting_human: true })] })); const { c } = mount(); await flush(); host.detail.mockClear(); c.confirm.value = { ask: vi.fn().mockResolvedValue(true) }; expect(c.editable(task())).toBe(false); expect(c.canRunNow(task())).toBe(false); expect(c.editable(task({ id: "schedule:other", source_id: "other" }))).toBe(true); await c.openEdit(task()); await c.mutateTask(task(), "run"); await c.mutateTask(task(), "remove"); expect(host.detail).not.toHaveBeenCalled(); expect(host.runNow).not.toHaveBeenCalled(); expect(host.remove).not.toHaveBeenCalled(); expect(c.editorOpen.value).toBe(false); });
  it("keeps cancelled sentinel reconciliation in history attention without treating normal cancellation as an error", async () => { host.list.mockResolvedValueOnce(info({ runs: [run({ id: "unresolved", source: "sentinel", task_id: "sentinel:w1", status: "cancelled", can_retry: true }), run({ id: "settled", source: "sentinel", task_id: "sentinel:w2", status: "cancelled" })] })); const { c } = mount(); await flush(); c.switchView("runs"); expect(c.attention.value).toBe(true); expect(c.runActionOf(c.runs.value.find(item => item.id === "unresolved")!)).toBe("retry"); expect(c.runActionOf(c.runs.value.find(item => item.id === "settled")!)).not.toBe("retry"); });
  it("pauses the standing task through its own API, leaving the current run alone", async () => { const { c } = mount(); await flush(); await c.mutateTask(watchTask(), "pause"); expect(host.enabled).toHaveBeenCalledWith("sentinel", "w1", false); expect(host.cancel).not.toHaveBeenCalled(); expect(host.runNow).not.toHaveBeenCalled(); });
  it("cancels only the chosen run using its revision, without pausing its definition", async () => { host.list.mockResolvedValue(info({ runs: [run({ status: "running", cancel_requested: true })] })); const { c } = mount(); await flush(); c.confirm.value = { ask: vi.fn().mockResolvedValue(true) }; await c.mutateRun(run({ status: "running" }), "cancel"); expect(host.cancel).toHaveBeenCalledWith("r1", 3); expect(host.enabled).not.toHaveBeenCalled(); expect(c.runs.value[0].status).toBe("running"); expect(c.runs.value[0].cancel_requested).toBe(true); });
  it("requires an explicit retry confirmation and preserves the old run", async () => { const failed = run({ status: "interrupted", can_retry: true }); host.list.mockResolvedValue(info({ runs: [failed] })); const { c } = mount(); await flush(); c.confirm.value = { ask: vi.fn().mockResolvedValue(false) }; await c.mutateRun(failed, "retry"); expect(host.retry).not.toHaveBeenCalled(); c.confirm.value = { ask: vi.fn().mockResolvedValue(true) }; await c.mutateRun(failed, "retry"); expect(host.retry).toHaveBeenCalledWith("r1", 3); expect(c.runs.value[0].status).toBe("interrupted"); });
  it("does not execute a run action after confirmation outlives its Agent", async () => { const answer = pending<boolean>(); const { c, props } = mount(); await flush(); c.confirm.value = { ask: () => answer.promise }; const action = c.mutateRun(run(), "cancel"); props.agentId = "b"; await flush(); answer.resolve(true); await action; expect(host.cancel).not.toHaveBeenCalled(); });
  it("blocks direct foreign task and run actions", async () => { const { c, emit } = mount(); await flush(); c.confirm.value = { ask: vi.fn().mockResolvedValue(true) }; await c.mutateTask(task({ agent_id: "b" }), "run"); await c.mutateRun(run({ agent_id: "b" }), "cancel"); c.openRunResult(run({ agent_id: "b", session_id: "foreign" })); expect(host.runNow).not.toHaveBeenCalled(); expect(host.cancel).not.toHaveBeenCalled(); expect(emit).not.toHaveBeenCalledWith("open-session", expect.anything(), expect.anything(), expect.anything()); });
  it("preserves the dirty schedule editor when close/edit is declined", async () => { const { c, emit } = mount(); await flush(); c.page.value = "editor"; c.editing.value = job(); c.editor.value = { confirmLeave: vi.fn().mockResolvedValue(false) }; await c.openEdit(task()); await c.close(); expect(c.editorOpen.value).toBe(true); expect(c.editing.value?.id).toBe("j1"); expect(emit).not.toHaveBeenCalledWith("update:modelValue", false); });
  it("rejects late or mismatched schedule detail responses", async () => { const { c, props } = mount(); await flush(); const result = pending<{ job: ScheduleJob }>(); host.detail.mockReturnValueOnce(result.promise); const edit = c.openEdit(task()); props.modelValue = false; await flush(); result.resolve({ job: job() }); await edit; expect(c.editorOpen.value).toBe(false); props.modelValue = true; await flush(); host.detail.mockReset().mockResolvedValueOnce({ job: job({ id: "other" }) }); await c.openEdit(task()); expect(c.editorOpen.value).toBe(false); });
  it("routes native results correctly and rejects unsafe result links", async () => { const { c, emit } = mount(); await flush(); c.openRunResult(run({ session_id: "session-result" })); expect(emit).toHaveBeenCalledWith("open-task", "schedule:j1", "A 晨报", "a", "session-result"); c.openRunResult(run({ workflow_id: "wf", session_id: "wf-run" })); expect(emit.mock.calls.some(call => call[0] === "open-workflow-run")).toBe(false); c.openRunResult(run({ result_url: "https://external.example/" })); expect(emit.mock.calls.filter(call => call[0] === "open-task")).toHaveLength(1); });
  it("opens a sentinel sheet before its first event creates a worker conversation", async () => {
    const { c, emit } = mount(); await flush();
    const watch = { ...watchTask(), parent_session_id: "main" };
    expect(watch.result_url).toBeUndefined(); expect(watch.session_id).toBeUndefined();
    expect(c.canOpenTaskResult(watch)).toBe(true);
    c.openTaskResult(watch);
    expect(emit).toHaveBeenCalledWith("open-sentinel", "w1", "B 业务监听", "a", "main");
    expect(emit.mock.calls.some(call => call[0] === "open-session" || call[0] === "open-workflow-run")).toBe(false);
  });
  it("keeps an existing sentinel worker out of ordinary chat navigation", async () => {
    const { c, emit } = mount(); await flush();
    c.openTaskResult({ ...watchTask(), sentinel_id: "w1", parent_session_id: "main", session_id: "worker", result_url: "/manage/agents/a/chat?c=worker" });
    expect(emit).toHaveBeenCalledWith("open-sentinel", "w1", "B 业务监听", "a", "main");
    expect(emit.mock.calls.some(call => call[0] === "open-session")).toBe(false);
  });
  it("opens sentinel approval and progress in the same sheet, preserving its parent", async () => {
    host.list.mockResolvedValueOnce(info({ tasks: [task(), { ...watchTask(), parent_session_id: "main-from-task" }] }));
    const { c, emit } = mount(); await flush();
    const waiting = run({ source: "sentinel", source_id: "w1", task_id: "sentinel:w1", session_id: "worker", status: "running", waiting_human: true });
    expect(c.canOpenRunResult(waiting)).toBe(true);
    c.openRunResult(waiting);
    expect(emit).toHaveBeenCalledWith("open-sentinel", "w1", "A 晨报", "a", "main-from-task");
    c.openRunResult({ ...waiting, parent_session_id: "main-from-run" });
    expect(emit).toHaveBeenLastCalledWith("open-sentinel", "w1", "A 晨报", "a", "main-from-run");
    expect(emit.mock.calls.some(call => call[0] === "open-session" || call[0] === "open-workflow-run")).toBe(false);
  });
  it("rejects foreign, mismatched and stale sentinel result requests", async () => {
    const { c, emit, props } = mount(); await flush();
    const foreign = { ...watchTask(), agent_id: "b" };
    expect(c.canOpenTaskResult(foreign)).toBe(false); c.openTaskResult(foreign);
    const mismatched = { ...watchTask(), sentinel_id: "other" };
    expect(c.canOpenTaskResult(mismatched)).toBe(false); c.openTaskResult(mismatched);
    const badRun = run({ source: "sentinel", source_id: "../other", session_id: "worker" });
    expect(c.canOpenRunResult(badRun)).toBe(false); c.openRunResult(badRun);
    props.modelValue = false; await flush();
    c.openTaskResult(watchTask()); c.openRunResult(run({ source: "sentinel", source_id: "w1", session_id: "worker" }));
    expect(emit.mock.calls.some(call => ["open-sentinel", "open-session", "open-workflow-run"].includes(call[0]))).toBe(false);
  });
  it("retains schedule result conversations and ignores retired platform results", async () => {
    host.detail.mockResolvedValueOnce({ job: job({ session_id: "schedule-result" }) });
    const { c, emit } = mount(); await flush(); c.openTask(task()); await flush();
    c.openTaskResult(task());
    expect(emit).toHaveBeenCalledWith("open-task", "schedule:j1", "A 晨报", "a", "schedule-result");
    c.openTaskResult(task({ id: "schedule:wf-trigger", source_id: "wf-trigger", workflow_id: "wf", executor: "legacy", result_url: "/manage/workflows/wf?run=workflow-result" }));
    expect(emit.mock.calls.some(call => call[0] === "open-workflow-run")).toBe(false);
    expect(emit.mock.calls.some(call => call[0] === "open-sentinel")).toBe(false);
  });
  it("keeps expired tasks visible without offering a resume or manual run", async () => { const { c } = mount(); await flush(); const expired = task({ enabled: false, state: "expired", expires_at: Date.now() - 1000 }); expect(c.canToggle(expired)).toBe(false); expect(c.canRunNow(expired)).toBe(false); await c.mutateTask(expired, "resume"); await c.mutateTask(expired, "run"); expect(host.enabled).not.toHaveBeenCalled(); expect(host.runNow).not.toHaveBeenCalled(); });
  it("starts a paused schedule once without enabling it and then opens the queue", async () => { const { c } = mount(); await flush(); const paused = task({ enabled: false, state: "paused" }); expect(c.canRunNow(paused)).toBe(true); await c.mutateTask(paused, "run"); expect(host.runNow).toHaveBeenCalledWith("j1"); expect(host.enabled).not.toHaveBeenCalled(); expect(c.canRunNow(task({ queued_count: 1 }))).toBe(false); });
  it("retains historical schedule lookup without changing composer message delivery", async () => { const { c } = mount(); await flush(); c.openTask(task()); await flush(); expect(host.history).toHaveBeenCalledWith("j1"); expect(c.selectedSchedule.value?.prompt).toBe("整理新闻"); await c.saved(job({ agent_id: "b" })); expect(c.selectedTaskId.value).toBe("schedule:j1"); });
  it("knows how often each task runs from the schedule list, and does without it", async () => { const { c } = mount(); await flush(); expect(host.jobs).toHaveBeenCalledWith({ scope: "agent", agent_id: "a" }); expect(c.jobs.value.get("j1")?.kind).toBe("every"); host.jobs.mockRejectedValueOnce(new Error("down")); await c.load(true); expect(c.loadError.value).toBe(""); expect(c.tasks.value).toHaveLength(2); });
  it("goes back to the list from a page", async () => { const { c } = mount(); await flush(); c.openTask(task()); expect(c.page.value).toBe("task"); c.backToList(); expect(c.page.value).toBe("list"); });
});

// The results not looked at yet (agent/resultInbox.ts): counted on the runs
// pill, no longer news once opened or once the Agent's runs are marked read.
describe("The results not looked at yet", () => {
  it("are the runs that ended after the inbox's mark and were not opened", async () => {
    const fresh = run({ id: "fresh", task_id: "sentinel:w1", source: "sentinel", source_id: "w1", title: "B 业务监听", status: "completed", finished_at: 2000, can_cancel: false });
    const old = run({ id: "old", status: "completed", finished_at: 500, can_cancel: false });
    const going = run({ id: "going", status: "running", created_at: 3000 });
    host.list.mockResolvedValueOnce(info({ runs: [fresh, old, going] }));
    host.inbox.mockResolvedValueOnce({ created: 1000, seen: {}, opened: [] });
    host.opened.mockResolvedValueOnce({ created: 1000, seen: {}, opened: ["fresh"] });
    const { c } = mount(); await flush();
    const inner = c as unknown as { unreadRuns: Ref<BackgroundTaskRun[]>; unreadTasks: Ref<Set<string>>; pills: Ref<{ value: string; count?: number }[]>; markAllRead(): Promise<void> };
    expect(inner.unreadRuns.value.map(r => r.id)).toEqual(["fresh"]);
    expect(inner.unreadTasks.value.has("sentinel:w1")).toBe(true);
    expect(inner.pills.value.find(p => p.value === "runs")?.count).toBe(1);
    c.openRun(fresh); await flush();
    expect(host.opened).toHaveBeenCalledWith("fresh");
    expect(inner.unreadRuns.value).toEqual([]);
    expect(inner.pills.value.find(p => p.value === "runs")?.count).toBeUndefined();
  });

  it("are all marked read for the Agent at once, and a page without an inbox marks nothing", async () => {
    const fresh = run({ id: "fresh", status: "failed", finished_at: 2000, can_cancel: false });
    host.list.mockResolvedValueOnce(info({ runs: [fresh] }));
    host.inbox.mockResolvedValueOnce({ created: 1000, seen: {}, opened: [] });
    host.seen.mockResolvedValueOnce({ created: 1000, seen: { a: 3000 }, opened: [] });
    const { c } = mount(); await flush();
    const inner = c as unknown as { unreadRuns: Ref<BackgroundTaskRun[]>; markAllRead(): Promise<void> };
    expect(inner.unreadRuns.value).toHaveLength(1);
    await inner.markAllRead();
    expect(host.seen).toHaveBeenCalledWith("a");
    expect(inner.unreadRuns.value).toEqual([]);

    host.list.mockResolvedValueOnce(info({ runs: [fresh] }));
    const without = mount(); await flush();
    expect((without.c as unknown as { unreadRuns: Ref<BackgroundTaskRun[]> }).unreadRuns.value).toEqual([]);
    expect(without.c.loadError.value).toBe("");
  });
});
