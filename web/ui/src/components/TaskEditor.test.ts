import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, effectScope, h, nextTick, reactive, type Ref } from "vue";
import { renderToString } from "vue/server-renderer";
import { fileComposerPart, type ComposerPart } from "@/agent/composerParts";
import type { ScheduleTiming } from "@/agent/schedulePresentation";
import type { ScheduleJob, ScheduleJobUpdate } from "@/api/types";
const host = vi.hoisted(() => ({ update: vi.fn(), preview: vi.fn(), icons: vi.fn(), list: vi.fn(), skills: vi.fn(), cleanup: [] as (() => void)[] }));
vi.mock("vue", async original => {
  const vue = await original<typeof import("vue")>();
  const control = vue.defineComponent({ setup: (_, { slots }) => () => vue.h("div", slots.default?.()) });
  return { ...vue, resolveComponent: (name: string) => name.startsWith("el-") ? control : vue.resolveComponent(name), useId: () => "task-editor", onBeforeUnmount: (fn: () => void) => host.cleanup.push(fn), onMounted: () => {}, useSSRContext: () => ({ modules: new Set() }) };
});
vi.mock("vue-i18n", async original => { const { ref } = await import("vue"); return { ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: (key: string) => key, locale: ref("zh-CN") }) }; });
vi.mock("@/api/client", () => ({ api: { scheduleUpdateJob: host.update, schedulePreview: host.preview, skills: host.skills, uploadAttachment: vi.fn() }, authHeaders: () => ({}) }));
vi.mock("@/api/information", () => ({ informationApi: { entry: vi.fn() } }));
vi.mock("@/api/shortcuts", async original => ({ ...await original<typeof import("@/api/shortcuts")>(), shortcutsApi: { list: host.list }, resolveStarterShortcut: vi.fn() }));
vi.mock("@/agent/orderedInput", async original => ({ ...await original<typeof import("@/agent/orderedInput")>(), snapshotComposerElementIcons: host.icons }));
vi.mock("@/agent/studioNavigation", () => ({ registerStudioNavigationGuard: () => () => {} }));
vi.mock("./InlineComposer.vue", () => ({ default: { render: () => null } })); vi.mock("./ShortcutEditorDialog.vue", () => ({ default: { render: () => null } })); vi.mock("./InformationPickerDialog.vue", () => ({ default: { render: () => null } })); vi.mock("./ConfirmDialog.vue", () => ({ default: { render: () => null } }));
import TaskEditor from "./TaskEditor.vue";

interface Controller {
  title: Ref<string>; parts: Ref<ComposerPart[]>; timing: Ref<ScheduleTiming>; turnLimitMode: Ref<string>; maxTurns: Ref<number>; approvalMode: Ref<string>; expiry: Ref<string>;
  sourceSession: Ref<string>; runLocation: Ref<"new" | "continue">; continuing: Ref<boolean>;
  previewReady: Ref<boolean>; previewError: Ref<string>; nextRun: Ref<number | null>; error: Ref<string>; saving: Ref<boolean>; confirm: Ref<{ ask(options: unknown): Promise<boolean> } | null>; dirty: Ref<boolean>;
  buildBody(): ScheduleJobUpdate; save(): Promise<void>; loadPreview(): Promise<void>; setCadence(cadence: string): void; toggleDay(day: number): void; confirmLeave(): Promise<boolean>; back(): Promise<void>;
}
const scopes: ReturnType<typeof effectScope>[] = [];
const existing = (extra: Partial<ScheduleJob> = {}): ScheduleJob => ({ id: "old", revision: 7, title: "旧任务", prompt: "汇总", workdir: "", kind: "cron", cron: "0 9 * * *", timezone: "UTC", enabled: false, agent_id: "agent-a", created_at: "2026-01-01T00:00:00Z", next_run: null, ...extra });
function mount(extra: Record<string, unknown> = {}) {
  const props = reactive({ item: existing(), agentId: "agent-a", sessionId: "session-a", serverTimezone: "UTC", ...extra });
  const emit = vi.fn(), scope = effectScope(); scopes.push(scope);
  const c = scope.run(() => (TaskEditor as unknown as { setup(props: unknown, context: unknown): Controller }).setup(props, { emit, expose() {} }))!;
  return { c, props, emit };
}
async function ready(c: Controller) { await vi.advanceTimersByTimeAsync(350); await c.loadPreview(); }
async function render(c: Controller, props: ReturnType<typeof mount>["props"]) {
  const component = { ...TaskEditor, setup: () => c };
  const app = createSSRApp({ render: () => h(component as Parameters<typeof h>[0], props) });
  return renderToString(app);
}
beforeEach(() => {
  vi.useFakeTimers(); vi.stubGlobal("window", { addEventListener: vi.fn(), removeEventListener: vi.fn() });
  host.update.mockReset().mockResolvedValue({ job: existing() });
  host.preview.mockReset().mockResolvedValue({ next_runs: ["2030-10-20T01:00:00Z"], timezone: "UTC", current_time: "2026-10-18T00:00:00Z" });
  host.icons.mockReset().mockImplementation(async (parts: ComposerPart[]) => parts); host.list.mockReset().mockResolvedValue({ agent_id: "agent-a", scope_id: "owner", revision: 1, shortcuts: [], starter_shortcuts: [] }); host.skills.mockReset().mockResolvedValue({ skills: [] });
});
afterEach(() => { for (const cleanup of host.cleanup.splice(0)) cleanup(); for (const scope of scopes.splice(0)) scope.stop(); vi.useRealTimers(); vi.unstubAllGlobals(); });

describe("the task editor, one page in the panel", () => {
  it("offers where to run only when there is a source conversation", async () => {
    const sourced = mount();
    expect(await render(sourced.c, sourced.props)).toContain('data-testid="schedule-location"');
    expect(sourced.c.runLocation.value).toBe("new");
    const standalone = mount({ sessionId: "" });
    expect(await render(standalone.c, standalone.props)).not.toContain('data-testid="schedule-location"');
  });

  it("saves continuation with its source and inherits the conversation's settings", async () => {
    const { c, props } = mount();
    c.runLocation.value = "continue";
    c.turnLimitMode.value = "limited"; c.maxTurns.value = 0;
    const html = await render(c, props);
    expect(html).toContain('data-testid="schedule-inherited-options"');
    expect(html).not.toContain('data-testid="schedule-approval"');
    expect(html).not.toContain('data-testid="schedule-turn-limit-mode"');
    expect(html).not.toContain('data-testid="schedule-turns"');
    await ready(c); await c.save();
    const body = host.update.mock.calls[0][1];
    expect(body).toMatchObject({ continue_session: true, source_session_id: "session-a" });
    for (const key of ["approval_mode", "turn_limit_mode", "max_turns"]) expect(body).not.toHaveProperty(key);
    c.runLocation.value = "new"; c.maxTurns.value = 12;
    expect(c.buildBody()).toMatchObject({ continue_session: false, max_turns: 12, approval_mode: "standard" });
  });

  it("edits a continuing task in its saved source even when another conversation is open", async () => {
    const { c, props } = mount({ item: existing({ continue_session_id: "original-session" }), sessionId: "different-session" });
    expect(c.runLocation.value).toBe("continue");
    expect(c.dirty.value).toBe(false);
    const html = (await render(c, props)).replace(/<!--[\s\S]*?-->/g, "");
    expect(html).toMatch(/aria-checked="true"[^>]*>tasks.continueConversation/);
    await ready(c); await c.save();
    expect(host.update).toHaveBeenCalledWith("old", expect.objectContaining({ revision: 7, continue_session: true, source_session_id: "original-session" }));
    c.runLocation.value = "new";
    expect(c.dirty.value).toBe(true);
    await c.save();
    expect(host.update.mock.calls[1][1].continue_session).toBe(false);
    expect(host.update.mock.calls[1][1]).not.toHaveProperty("source_session_id");
  });

  it("names a task after what it does when the name is left empty", () => {
    const { c } = mount();
    c.title.value = "";
    expect(c.buildBody()).toMatchObject({ title: "汇总", agent_id: "agent-a" });
    c.parts.value = [{ type: "text", text: "一段很长很长的说明文字，超过了二十四个字的上限之后就会被截断成短的名字" } as ComposerPart];
    expect([...c.buildBody().title!]).toHaveLength(24);
    c.title.value = "  自己起的名字  ";
    expect(c.buildBody().title).toBe("自己起的名字");
  });

  it("refuses to save a task that says nothing", () => {
    const { c } = mount();
    c.parts.value = [];
    expect(() => c.buildBody()).toThrow("tasks.whatRequired");
  });

  it("only updates the opened job and includes its original revision", async () => {
    const { c, emit } = mount();
    await ready(c); await c.save();
    expect(host.update).toHaveBeenCalledExactlyOnceWith("old", expect.objectContaining({ revision: 7, agent_id: "agent-a" }));
    expect(emit).toHaveBeenCalledWith("saved", expect.objectContaining({ id: "old" }));
  });

  it.each([
    { id: "" }, { agent_id: "" }, { agent_id: "other-agent" }, { workflow_id: "retired-workflow" },
  ])("does not load sources or update an unbound or differently scoped definition (%j)", async extra => {
    const { c } = mount({ item: existing(extra) });
    expect(() => c.buildBody()).toThrow("scheduleDialog.contextChanged");
    await ready(c); await c.save();
    expect(host.list).not.toHaveBeenCalled();
    expect(host.preview).not.toHaveBeenCalled();
    expect(host.update).not.toHaveBeenCalled();
  });

  it("abandons an edit if the open job changes while its references are being frozen", async () => {
    let finish!: (parts: ComposerPart[]) => void;
    host.icons.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    const { c, props, emit } = mount();
    await ready(c);
    const pending = c.save();
    props.item = existing({ id: "another-job" });
    finish(c.parts.value);
    await pending;
    expect(host.update).not.toHaveBeenCalled();
    expect(emit).not.toHaveBeenCalled();
  });

  it("keeps saved workspace attachments in order and resolves additions against their session", () => {
    const saved = existing({ input_layout: "inline", parts: [
      { type: "text", text: "see " }, { type: "file", path: ".pogo/uploads/kept.txt", as_file: true },
    ] });
    const { c } = mount({ item: saved, sessionId: "other-session" });
    expect(c.buildBody().parts).toEqual(saved.parts);
    expect(c.buildBody()).not.toHaveProperty("source_session_id");
    c.parts.value.push(fileComposerPart({ key: "new", path: ".pogo/uploads/new.txt", label: "new.txt", status: "ready", asFile: true }));
    expect(c.buildBody()).toMatchObject({ input_layout: "inline", source_session_id: "other-session" });
    c.sourceSession.value = "";
    expect(() => c.buildBody()).toThrow("nestedShortcuts.sessionRequired");
  });

  it("keeps an old task's turns, approval and expiry unless they are changed", async () => {
    const { c } = mount({ item: existing({ expires_at: "2031-01-01T00:00:00Z" }) });
    expect(c.turnLimitMode.value).toBe("legacy"); expect(c.approvalMode.value).toBe("standard"); expect(c.expiry.value).toBe("keep");
    await ready(c); await c.save();
    expect(host.update.mock.calls[0][1]).toMatchObject({ revision: 7, turn_limit_mode: "legacy", approval_mode: "standard", expires_at: "2031-01-01T00:00:00Z" });
  });

  it("keeps an old task's own cap only while it goes by the old limit; going by the Agent elsewhere is the Agent's", () => {
    const old = mount({ item: existing({ max_turns: 20 }) }).c;
    expect(old.buildBody()).toMatchObject({ turn_limit_mode: "legacy", max_turns: 20 });
    const capped = mount({ item: existing({ turn_limit_mode: "limited", max_turns: 120 }) }).c;
    expect(capped.buildBody()).toMatchObject({ turn_limit_mode: "limited", max_turns: 120 });
    capped.turnLimitMode.value = "legacy";
    expect(capped.buildBody()).toMatchObject({ turn_limit_mode: "legacy", max_turns: 0 });
  });

  it("does not save until the server has said when it runs next, and says why", async () => {
    host.preview.mockRejectedValueOnce(new Error("Preview unavailable"));
    const { c } = mount();
    await vi.advanceTimersByTimeAsync(350);
    expect(c.previewError.value).toBe("Preview unavailable");
    await c.save(); expect(host.update).not.toHaveBeenCalled(); expect(c.error.value).toBe("Preview unavailable");
    await c.loadPreview(); expect(c.previewReady.value).toBe(true);
    await c.save(); expect(host.update).toHaveBeenCalledTimes(1);
  });

  it("refuses a time that will not come round again", async () => {
    host.preview.mockResolvedValueOnce({ next_runs: [], timezone: "UTC" });
    const { c } = mount();
    await vi.advanceTimersByTimeAsync(350);
    expect(c.previewReady.value).toBe(false);
    await c.save(); expect(host.update).not.toHaveBeenCalled(); expect(c.error.value).toBe("tasks.noUpcoming");
  });

  it("keeps the form and says so when the save is refused", async () => {
    host.update.mockRejectedValue(new Error("Version conflict"));
    const { c, emit } = mount({ item: existing() });
    c.title.value = "改过的名字";
    await ready(c); await c.save();
    expect(c.error.value).toBe("Version conflict"); expect(c.title.value).toBe("改过的名字");
    expect(emit).not.toHaveBeenCalledWith("saved", expect.anything());
  });

  it("shows a weekdays task as a week with five days on, and saves the days it shows", async () => {
    const { c } = mount({ item: existing({ cron: "30 8 * * 1-5" }) });
    expect(c.timing.value).toMatchObject({ frequency: "weekly", time: "08:30", weekdays: [1, 2, 3, 4, 5] });
    expect(c.dirty.value).toBe(false);
    c.toggleDay(5);
    expect(c.buildBody().cron).toBe("30 8 * * 1,2,3,4");
    c.toggleDay(1); c.toggleDay(2); c.toggleDay(3); c.toggleDay(4);
    expect(() => c.buildBody()).toThrow("tasks.weekdaysRequired");
  });

  it("switches between the four choices and keeps the time of day", () => {
    const { c } = mount();
    c.timing.value.time = "07:15";
    c.setCadence("monthly"); expect(c.buildBody().cron).toBe("15 7 1 * *");
    c.setCadence("weekly"); expect(c.buildBody().cron).toBe("15 7 * * 1");
    c.setCadence("once"); expect(c.buildBody()).toMatchObject({ kind: "at" });
    c.setCadence("daily"); expect(c.buildBody().cron).toBe("15 7 * * *");
  });

  it("keeps a rule the four choices do not cover", () => {
    const { c } = mount({ item: existing({ kind: "every", every_sec: 1800, cron: undefined }) });
    c.setCadence("other");
    expect(c.buildBody()).toMatchObject({ kind: "every", every_sec: 1800 });
  });

  it("asks before throwing away what was typed, and only then", async () => {
    const { c, emit } = mount();
    expect(await c.confirmLeave()).toBe(true);
    c.title.value = "还没保存";
    c.confirm.value = { ask: vi.fn().mockResolvedValue(false) };
    await c.back(); expect(emit).not.toHaveBeenCalledWith("close");
    c.confirm.value = { ask: vi.fn().mockResolvedValue(true) };
    await c.back(); expect(emit).toHaveBeenCalledWith("close");
  });

  it("debounces edits of the time and drops a late answer for an old one", async () => {
    let finish!: (value: unknown) => void;
    host.preview.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    const { c } = mount();
    await vi.advanceTimersByTimeAsync(350);
    c.timing.value.time = "11:45"; await nextTick();
    finish({ next_runs: ["1990-01-01T00:00:00Z"], timezone: "UTC" });
    await ready(c);
    expect(c.nextRun.value).toBe(Date.parse("2030-10-20T01:00:00Z"));
  });
});
