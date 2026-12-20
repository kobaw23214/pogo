import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, ref } from "vue";
import type { SessionInfo } from "@/api/types";

const host = vi.hoisted(() => ({
  sessions: vi.fn(), activity: vi.fn(), mounted: undefined as (() => Promise<void>) | undefined,
  cleanups: [] as (() => void)[], nudge: undefined as ((nudge: { kind: string; what: string }) => void) | undefined,
}));
vi.mock("vue", async original => ({
  ...await original<typeof import("vue")>(),
  onMounted: (fn: () => Promise<void>) => { host.mounted = fn; },
  onBeforeUnmount: (fn: () => void) => { host.cleanups.push(fn); },
}));
vi.mock("@/api/client", () => ({
  api: { authStatus: async () => ({}), getAttachmentPolicy: async () => ({ allowed_exts: [] }), sessionsActivity: host.activity },
  authHeaders: () => ({}),
}));
vi.mock("@/api/platform", () => ({ platformApi: { sessions: host.sessions } }));
vi.mock("@/api/delegated", () => ({ isDelegatedEmbed: false }));
vi.mock("@/agent/activityStream", () => ({ ACTIVITY_POLL_WHEN_PUSHED_MS: 30_000, startActivityStream: (heard: typeof host.nudge) => { host.nudge = heard; return { connected: { value: true }, stop: vi.fn() }; } }));
import { useBoot } from "./useBoot";
import { useSessions } from "./useSessions";
import { observeActivityNudges } from "@/agent/activityNudges";

const scopes: ReturnType<typeof effectScope>[] = [];
function mount(over: Record<string, unknown> = {}) {
  const scope = effectScope();
  scopes.push(scope);
  const blocked = () => new Promise<void>(() => {});
  const page = {
    isStudio: true, studioAgentId: "a", viewClosed: ref(false), studioError: ref<string | null>(null), studioEntryLoading: ref(true),
    studioEntryResolving: ref(true), studioEntry: { reset: vi.fn(), finishWithoutSession: vi.fn() }, roomsAvailable: ref(false), activityStream: ref(null), roomActivity: ref({}), studioToolPending: ref(false),
    cwd: ref(""), stream: { switching: ref(false), disconnect: vi.fn() }, sessions: ref<SessionInfo[]>([]), current: ref(null),
    nudgeTimer: ref<ReturnType<typeof setTimeout>>(), adoptActivity: vi.fn(), adoptWaiting: vi.fn(), adoptResuming: vi.fn(), tokenRejected: ref(false),
    t: (key: string, values?: { msg: string }) => [key, values?.msg].join(" "), showFlash: vi.fn(),
    gated: ref(false), entered: ref(true), adoptAuthStatus: vi.fn(), bindComposerDrafts: vi.fn(), loadStudioAgent: async () => true, folderInput: ref(null),
    loadModels: blocked, loadSkills: blocked, loadMcpMethods: blocked, loadPanels: blocked, loadStarters: blocked,
    restoreDock: (load: () => Promise<void>) => load(), openManagedWebsiteEntry: () => false, requestedTaskSessionId: () => null,
    pendingWorkspace: ref(null), storeKey: (key: string) => key, openLegacySentinelEntry: async () => false,
    attachAllowed: ref(new Set()), attachMaxMB: ref(0), createSession: vi.fn(), open: vi.fn(),
    input: ref(""), superAgent: ref(false), focusComposer: vi.fn(), enterRemembered: vi.fn(async () => false),
    ...over,
  };
  const { loadSessions } = scope.run(() => useSessions(page as never))!;
  const boot = scope.run(() => useBoot({ ...page, loadSessions } as never))!;
  return { page, boot, loadSessions, start: host.mounted! };
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("window", { setInterval, clearInterval, addEventListener: vi.fn(), removeEventListener: vi.fn() });
  vi.stubGlobal("document", { addEventListener: vi.fn(), removeEventListener: vi.fn() });
  vi.stubGlobal("location", { search: "?c=saved" });
  vi.stubGlobal("localStorage", { getItem: () => null });
  host.sessions.mockReset();
  host.activity.mockReset().mockResolvedValue({ busy: [] });
});
afterEach(() => {
  host.cleanups.splice(0).forEach(fn => fn());
  scopes.splice(0).forEach(scope => scope.stop());
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("opening an existing Studio conversation", () => {
  it("opens the selected conversation while optional catalogs and dock panels are still pending", async () => {
    host.sessions.mockResolvedValue({ sessions: [{ id: "saved" }] });
    const { start, page } = mount();
    await start();
    expect(page.open).toHaveBeenCalledWith("saved");
    expect(page.studioEntryResolving.value).toBe(false);
    expect(page.createSession).not.toHaveBeenCalled();
  });

  it("exposes a retryable error after a stalled catalog and retries the original destination", async () => {
    host.sessions.mockImplementationOnce((_aid, signal: AbortSignal) =>
      new Promise((_resolve, reject) => signal.addEventListener("abort", () => reject(signal.reason), { once: true })));
    const { start, page, boot } = mount();
    const first = start();
    await vi.advanceTimersByTimeAsync(15_000);
    await first;
    expect(page.studioError.value).toContain("requestTimedOut");
    expect(page.open).not.toHaveBeenCalled();
    expect(page.createSession).not.toHaveBeenCalled();
    host.sessions.mockResolvedValue({ sessions: [{ id: "saved" }] });
    await boot.retryStudio();
    expect(page.studioError.value).toBeNull();
    expect(page.open).toHaveBeenCalledWith("saved");
  });

  it("keeps the freshest catalog when an older request finishes last", async () => {
    let finishOld!: (value: unknown) => void;
    host.sessions.mockImplementationOnce(() => new Promise(resolve => { finishOld = resolve; }))
      .mockResolvedValue({ sessions: [{ id: "new" }] });
    const { loadSessions, page } = mount();
    const old = loadSessions();
    expect(await loadSessions()).toBe(true);
    finishOld({ sessions: [{ id: "old" }] });
    expect(await old).toBe(true);
    expect(page.sessions.value.map(s => s.id)).toEqual(["new"]);
  });
});

describe("the account's activity stream", () => {
  it("hands every nudge on, and looks at the conversations itself only where one is about them", async () => {
    host.sessions.mockResolvedValue({ sessions: [{ id: "saved" }] });
    const { page } = mount(), heard = vi.fn(), stop = observeActivityNudges(heard);
    page.roomsAvailable.value = true;
    await vi.waitFor(() => expect(host.nudge).toBeDefined());
    host.activity.mockClear();
    host.nudge!({ kind: "web_unit", what: "changed" });
    await vi.advanceTimersByTimeAsync(1000);
    expect(heard).toHaveBeenCalledExactlyOnceWith({ kind: "web_unit", what: "changed" }); expect(host.activity).not.toHaveBeenCalled();
    host.nudge!({ kind: "room", what: "line" });
    await vi.advanceTimersByTimeAsync(1000);
    expect(heard).toHaveBeenCalledTimes(2); expect(host.activity).toHaveBeenCalledOnce();
    stop(); host.nudge!({ kind: "web_unit", what: "changed" }); expect(heard).toHaveBeenCalledTimes(2);
  });
});

// A link with words for the box (agent/promptLink.ts): they go in the box and
// are never sent, an ordinary Agent's in a new conversation unless the link
// names one, after the person's own draft, and they leave the address.
describe("a link with words for the box", () => {
  function linkTo(search: string) {
    vi.stubGlobal("location", { search, href: `http://pogo.test/a/a${search}#end` });
    const history = { state: { router: 1 }, replaceState: vi.fn() };
    vi.stubGlobal("history", history);
    return history;
  }

  it("puts them in a new conversation of an ordinary Agent, and takes them out of the address", async () => {
    const history = linkTo(`?prompt=${encodeURIComponent("写一份周报\r\n要三段")}&x=1`);
    host.sessions.mockResolvedValue({ sessions: [{ id: "saved" }] });
    const pendingWorkspace = ref<string | null>(null);
    const createSession = vi.fn(async () => { pendingWorkspace.value = ""; });
    const { start, page } = mount({ pendingWorkspace, createSession });
    await start();
    expect(createSession).toHaveBeenCalledOnce();
    expect(page.open).not.toHaveBeenCalled();
    expect(page.enterRemembered).not.toHaveBeenCalled();
    expect(page.input.value).toBe("写一份周报\n要三段");
    expect(page.showFlash).toHaveBeenCalledWith("promptLink.filled ");
    expect(history.replaceState).toHaveBeenCalledWith({ router: 1 }, "", "/a/a?x=1#end");
    await vi.waitFor(() => expect(page.focusComposer).toHaveBeenCalled());
  });

  it("puts them after the person's draft in the conversation the link names", async () => {
    linkTo("?c=saved&prompt=hi");
    host.sessions.mockResolvedValue({ sessions: [{ id: "saved" }] });
    const current = ref<string | null>(null);
    const { start, page } = mount({ current, input: ref("my draft  "), open: vi.fn((id: string) => { current.value = id; }) });
    await start();
    expect(page.open).toHaveBeenCalledWith("saved");
    expect(page.createSession).not.toHaveBeenCalled();
    expect(page.input.value).toBe("my draft\n\nhi");
    expect(page.showFlash).toHaveBeenCalledWith("promptLink.appended ");
  });

  it("puts them in the account's own assistant's one conversation, opening no other", async () => {
    linkTo("?prompt=" + encodeURIComponent("今天有什么在等我"));
    host.sessions.mockResolvedValue({ sessions: [{ id: "mine" }] });
    const current = ref<string | null>(null);
    const enterRemembered = vi.fn(async () => { current.value = "mine"; return true; });
    const { start, page } = mount({ current, superAgent: ref(true), enterRemembered });
    await start();
    expect(enterRemembered).toHaveBeenCalledOnce();
    expect(page.createSession).not.toHaveBeenCalled();
    expect(page.input.value).toBe("今天有什么在等我");
  });

  it("does not put a control command in the box", async () => {
    linkTo("?c=saved&prompt=%2Fcompact");
    host.sessions.mockResolvedValue({ sessions: [{ id: "saved" }] });
    const current = ref<string | null>(null);
    const { start, page } = mount({ current, open: vi.fn((id: string) => { current.value = id; }) });
    await start();
    expect(page.input.value).toBe("");
    expect(page.showFlash).toHaveBeenCalledWith("promptLink.refused ", "error");
  });
});
