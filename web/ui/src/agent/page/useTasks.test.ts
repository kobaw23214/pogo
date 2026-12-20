import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, ref } from "vue";

const host = vi.hoisted(() => ({ session: vi.fn(), capabilities: vi.fn(), navigate: vi.fn(), cleanup: [] as (() => void)[] }));
vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), provide: () => {}, onBeforeUnmount: (cleanup: () => void) => host.cleanup.push(cleanup) }));
vi.mock("@/api/client", () => ({ api: { session: host.session, studioSessionCapabilities: host.capabilities }, authHeaders: () => ({}) }));
vi.mock("@/api/platform", () => ({ navigateStudio: host.navigate }));
import { useTasks } from "./useTasks";
import { useEntryNavigation } from "./useEntryNavigation";

const scopes: ReturnType<typeof effectScope>[] = [];
function mount(canUse = () => true) {
  const scope = effectScope(); scopes.push(scope);
  const page = {
    studioAgentId: "a", isStudio: true, current: ref("open"), stream: { switching: ref(false), displaySessionId: ref("open"), shellTasks: ref({}) },
    viewClosed: ref(false), gated: ref(false), activeSheet: ref("tasks"), canUse,
    showFlash: vi.fn(), t: (key: string) => key, conversationPath: (sid: string) => `/manage/agents/a/chat?c=${sid}`,
    cancelPendingTaskNavigation: ref(() => {}), cancelPendingAnswerFile: ref(() => {}), cancelPendingSentinelNavigation: ref(() => {}),
    hubTabs: ref([]), hubActiveTab: ref(null), hubAt: ref(null), stopBrowserDiscovery: vi.fn(), browserFocusPolicy: { manual: vi.fn() },
    composerParts: ref([]), composerLayout: ref("inline"), attachments: ref([]), composerToken: ref(null), citationFavicons: new Map(), openAttachmentPreview: vi.fn(),
    sessions: ref([{ id: "open" }]), storeKey: (key: string) => key, pendingWorkspace: ref(null), initialWebsiteLink: { present: false }, isAdmin: ref(false),
    workflowFloating: {}, internalWorkflowSelection: ref(null), internalWorkflowSequence: ref(0), focusComposer: vi.fn(), workflowCanvasActive: ref(false),
    open: vi.fn(), loadSessions: vi.fn(async () => { page.sessions.value.push({ id: "source" }); return true; }),
  };
  const tasks = scope.run(() => useTasks(page as unknown as Parameters<typeof useTasks>[0]))!;
  const navigation = useEntryNavigation({ ...page, ...tasks } as unknown as Parameters<typeof useEntryNavigation>[0]);
  return { page, tasks, navigation };
}
beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("window", { setInterval, clearInterval });
  host.session.mockReset().mockResolvedValue({ session_id: "source" });
  host.capabilities.mockReset().mockResolvedValue({ models: [], model: "k3", skills: [], mcp_servers: [] });
  host.navigate.mockReset().mockResolvedValue(undefined);
});
afterEach(() => {
  for (const cleanup of host.cleanup.splice(0)) cleanup();
  for (const scope of scopes.splice(0)) scope.stop();
  vi.useRealTimers(); vi.unstubAllGlobals();
});

describe("the background Bash panel", () => {
  it("counts only the current session's queued or running background commands", () => {
    const { page, tasks } = mount();
    page.stream.shellTasks.value = {
      queued: { background: true, status: "queued" },
      running: { background: true, status: "running" },
      foreground: { background: false, status: "running" },
      ended: { background: true, status: "completed" },
    };
    expect(tasks.backgroundCount.value).toBe(2);
    page.current.value = "other";
    expect(tasks.bashSessionId.value).toBeNull();
    expect(tasks.backgroundCount.value).toBe(0);
    expect(tasks.openTaskCommands("running")).toBe(false);
  });

  it("opens commands independently of schedule permissions", () => {
    const { page, tasks } = mount(() => false);
    page.activeSheet.value = "hub";
    tasks.openScheduleCenter();
    expect(page.activeSheet.value).toBe("hub");
    expect(tasks.openTaskCommands()).toBe(true);
    expect(page.activeSheet.value).toBe("tasks");
    expect(tasks.scheduleOpen.value).toBe(false);
  });
});

describe("opening a task that continues an ordinary conversation", () => {
  it("checks the Agent binding and opens the original chat", async () => {
    const { tasks, page } = mount();
    await tasks.openTaskSheet("schedule:j1", "Task", "a", "source");
    expect(host.capabilities).toHaveBeenCalledWith("a", "source");
    expect(host.navigate).toHaveBeenCalledWith("/manage/agents/a/chat?c=source");
    expect(page.hubTabs.value).toEqual([]);
  });

  it("refuses a conversation outside this Agent", async () => {
    host.capabilities.mockRejectedValue(new Error("not found"));
    const { tasks, page } = mount();
    await tasks.openTaskSheet("schedule:j1", "Task", "a", "source");
    expect(host.navigate).not.toHaveBeenCalled();
    expect(page.showFlash).toHaveBeenCalledWith("backgroundAccess.unavailable", "error");
  });

  it("keeps rejecting a background execution belonging to another task", async () => {
    host.session.mockResolvedValue({ session_id: "source", background_task: { source: "schedule", task_id: "schedule:other", source_id: "other", agent_id: "a" } });
    const { tasks, page } = mount();
    await tasks.openTaskSheet("schedule:j1", "Task", "a", "source");
    expect(host.capabilities).not.toHaveBeenCalled();
    expect(host.navigate).not.toHaveBeenCalled();
    expect(page.showFlash).toHaveBeenCalledWith("backgroundAccess.unavailable", "error");
  });

  it("opens an ordinary task_session deep link only from the refreshed Agent session list", async () => {
    const { navigation, page } = mount();
    await navigation.openTaskResultEntry("source");
    expect(page.loadSessions).toHaveBeenCalledTimes(1);
    expect(page.open).toHaveBeenCalledWith("source");
  });
});
