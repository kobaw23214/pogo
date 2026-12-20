import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick, reactive, ref, type Ref } from "vue";
import type { ShellJobOutput, ShellJobRecord } from "@/api/types";
import BackgroundBashPanel from "./BackgroundBashPanel.vue";
import BackgroundBashDetails from "./BackgroundBashDetails.vue";

const host = vi.hoisted(() => ({ list: vi.fn(), output: vi.fn(), stop: vi.fn(), t: vi.fn((key: string) => key) }));
vi.mock("@/api/client", () => ({ api: { shellTasks: host.list, shellTaskOutput: host.output, stopShellTask: host.stop } }));
vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), useId: () => "bash", useSSRContext: () => ({ modules: new Set() }) }));
vi.mock("vue-i18n", async original => ({ ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: host.t, locale: ref("en") }) }));

const job = (id: string, extra: Partial<ShellJobRecord> = {}): ShellJobRecord => ({
  task_id: id, command: "echo result", workdir: "/work", status: "completed", started_at: 10, ended_at: 800, exit_code: 0,
  output_tail: "result", output_bytes: 6, output_truncated: false, revision: 1, background: true, ...extra,
});
const scopes: ReturnType<typeof effectScope>[] = [];
const turn = async () => { await Promise.resolve(); await nextTick(); };
function mount<C>(component: unknown, props: unknown) {
  const scope = effectScope(), emit = vi.fn();
  scopes.push(scope);
  const c = scope.run(() => (component as { setup(p: unknown, ctx: unknown): C }).setup(props, { emit, expose() {} }))!;
  return { c, emit, scope };
}
function panel(records: ShellJobRecord[] = []) {
  const props = reactive({ modelValue: true, sessionId: "session-a", shellTasks: Object.fromEntries(records.map(task => [task.task_id, task])), focusCommand: "" });
  return { props, ...mount<{
    groups: Ref<{ key: string; tasks: ShellJobRecord[] }[]>; rows: Ref<{ key: string; group: string }[]>;
    selected: Ref<string>; hasCleared: Ref<boolean>; collapsed: Ref<Set<string>>; clearFinished(): void; elapsed(task: ShellJobRecord): string;
  }>(BackgroundBashPanel, props) };
}
function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>(r => { resolve = r; });
  return { promise, resolve };
}

beforeEach(() => {
  const storage = new Map<string, string>();
  vi.stubGlobal("localStorage", { getItem: (k: string) => storage.get(k) ?? null, setItem: (k: string, v: string) => storage.set(k, v), removeItem: (k: string) => storage.delete(k) });
  host.list.mockReset().mockResolvedValue({ tasks: [] });
  host.output.mockReset();
  host.stop.mockReset();
});
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); vi.unstubAllGlobals(); });

describe("Bash task monitor", () => {
  it("groups all retained Bash jobs, including older history, and leaves foreground tools out", () => {
    const done = Array.from({ length: 12 }, (_, index) => job("finished" + index));
    const { c } = panel([...done, job("queued", { status: "queued" }), job("failed", { status: "timed_out" }), job("foreground", { background: false })]);
    expect(c.groups.value.map(g => [g.key, g.tasks.length])).toEqual([["active", 1], ["unsuccessful", 1], ["completed", 12]]);
  });
  it("clears only already finished rows in this conversation, shows later completions, and can reveal a receipt", async () => {
    const done = job("first"), active = job("next", { status: "queued" });
    const { c, props } = panel([done, active]);
    c.clearFinished();
    props.shellTasks.next = { ...active, status: "completed", revision: 2 };
    expect(c.groups.value.flatMap(g => g.tasks.map(j => j.task_id))).toEqual(["next"]);
    props.modelValue = false; await turn(); props.modelValue = true; await turn();
    expect(c.hasCleared.value).toBe(true);
    props.focusCommand = done.task_id; await turn();
    expect(c.selected.value).toBe(done.task_id);
    expect(c.hasCleared.value).toBe(false);
    c.clearFinished();
    props.sessionId = "session-b"; await turn();
    expect(c.hasCleared.value).toBe(false);
    expect(host.stop).not.toHaveBeenCalled();
  });
  it("ignores a list response from a previously open session", async () => {
    const first = deferred<{ tasks: ShellJobRecord[] }>();
    host.list.mockReturnValueOnce(first.promise).mockResolvedValueOnce({ tasks: [job("own"), job("foreground", { background: false })] });
    const { props, emit } = panel();
    props.sessionId = "session-b"; await turn();
    first.resolve({ tasks: [job("previous")] }); await turn();
    expect(emit.mock.calls).toEqual([["shell-updated", job("own")]]);
  });
  it("keeps the selected row and its open group when a command finishes, with seconds on long durations", async () => {
    const task = job("q", { status: "running", ended_at: undefined });
    const { c, props } = panel([task, job("prior")]);
    props.focusCommand = "q"; await turn();
    c.collapsed.value.add("completed");
    expect(c.rows.value).toContainEqual(expect.objectContaining({ key: "task-q", group: "active" }));
    const finished = job("q", { ended_at: task.started_at + (10 * 3600 + 56 * 60 + 33) * 1000 });
    props.shellTasks.q = finished; await turn();
    expect(c.selected.value).toBe("q");
    expect(c.collapsed.value.has("completed")).toBe(false);
    expect(c.rows.value).toContainEqual(expect.objectContaining({ key: "task-q", group: "completed" }));
    c.elapsed(finished);
    expect(host.t).toHaveBeenCalledWith("bashPanel.hoursMinutesSeconds", { h: 10, m: 56, s: 33 });
  });
  it("uses byte offsets for paged output and ignores pending output or stop reports after leaving the job", async () => {
    const props = { sessionId: "session-a", task: job("q", { status: "queued" }) };
    const { c, emit, scope } = mount<{
      page: Ref<ShellJobOutput | null>; readOutput(offset: number): Promise<void>; followTail(): void; stop(): Promise<void>;
    }>(BackgroundBashDetails, props);
    const page: ShellJobOutput = { task_id: "q", status: "queued", output: "你", offset: 0, next_offset: 3, total_bytes: 6, truncated: true, eof: false };
    host.output.mockResolvedValueOnce(page);
    await c.readOutput(0);
    expect(c.page.value?.next_offset).toBe(3);
    const latePage = deferred<ShellJobOutput>();
    host.output.mockReturnValueOnce(latePage.promise);
    const second = c.readOutput(3);
    expect(host.output).toHaveBeenLastCalledWith("session-a", "q", 3, 65536, expect.any(AbortSignal));
    c.followTail();
    const cancellation = deferred<{ task: ShellJobRecord }>();
    host.stop.mockReturnValueOnce(cancellation.promise);
    const pending = c.stop();
    expect(host.stop).toHaveBeenCalledWith("session-a", "q");
    scope.stop();
    latePage.resolve({ ...page, status: "running", offset: 3, next_offset: 6 });
    cancellation.resolve({ task: job("q", { status: "cancelled" }) });
    await Promise.all([second, pending]);
    expect(c.page.value).toBeNull();
    expect(emit).not.toHaveBeenCalled();
  });
});
