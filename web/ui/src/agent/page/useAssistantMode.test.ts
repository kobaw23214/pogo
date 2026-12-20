import { beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick, ref } from "vue";
import type { SessionInfo } from "@/api/types";
import { useAssistantMode } from "./useAssistantMode";

// Where an Agent's page opens, and what its mode switch says until it has: in
// between, nothing is the current mode and what is picked is where it opens.

const api = vi.hoisted(() => ({ status: vi.fn(), ensure: vi.fn(), rememberView: vi.fn() }));
vi.mock("@/api/platform", () => ({ platformApi: { assistant: api } }));
vi.mock("@/agent/modeSlideMotion", () => ({ createModeSlide: () => ({ run: async (_to: string, go: () => unknown) => { await go(); }, cancel: () => {} }) }));
vi.mock("vue", async (original) => ({ ...await original<typeof import("vue")>(), onBeforeUnmount: () => {} }));

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}
const settle = async () => { for (let i = 0; i < 6; i++) await nextTick(); };
const listed = [
  { id: "s1", path: "/s1", title: "会话一", messages: 2, updated: 1 },
  { id: "router", path: "/r", title: "助理", messages: 2, updated: 2, assistant: { role: "router" } },
] as SessionInfo[];

function open(sessions: SessionInfo[] = listed) {
  const current = ref<string | null>(null);
  const pendingWorkspace = ref<string | null>(null);
  const studioEntryResolving = ref(true);
  const router = ref<string | null>(null);
  const page = {
    studioAgentId: "a", managedChat: true, superAgent: ref(false), draftPolicyDefault: ref(() => "standard"), draftPolicyChosen: ref(false), draftPolicyMode: ref("standard"),
    current, pendingWorkspace, studioEntryResolving, sessions: ref(sessions), exchanges: ref([]), viewClosed: ref(false), t: (key: string) => key,
    stream: { switching: ref(false) }, scroller: ref(null), showFlash: vi.fn(),
    assistantStatus: { approvalMode: ref(""), router, setRouter: (id: string) => { router.value = id; }, items: ref([]), history: ref([]), wantArchive: vi.fn() },
    workflowImmersiveRequested: ref(false), floatingConversationActive: ref(false), workflowCanvasActive: ref(false),
    loadSessions: vi.fn(async () => true),
    open: vi.fn((id: string) => { current.value = id; }),
    createSession: vi.fn(async () => { pendingWorkspace.value = ""; }),
    openAssistantSession: vi.fn(async (id: string) => { current.value = id; }),
  };
  const mode = effectScope().run(() => useAssistantMode(page as never))!;
  /** The page as it opens (useBoot.ts): the way in, and then it is in. */
  async function boot() {
    await mode.enterRemembered();
    studioEntryResolving.value = false;
    await settle();
  }
  return { page, mode, boot };
}

beforeEach(() => {
  api.status.mockReset().mockResolvedValue({ view: "" });
  api.ensure.mockReset().mockResolvedValue({ router_session_id: "router" });
  api.rememberView.mockReset().mockResolvedValue(undefined);
});

describe("the mode an Agent's page opens in", () => {
  it("is neither until it is known, and then where the account last chose to work", async () => {
    for (const [view, mode, at] of [["", "assistant", "router"], ["assistant", "assistant", "router"], ["session", "session", "s1"]]) {
      api.status.mockResolvedValueOnce({ view });
      const opened = open();
      const booted = opened.boot();
      expect(opened.mode.modeShown.value).toBeNull();
      await booted;
      expect([opened.mode.modeShown.value, opened.page.current.value]).toEqual([mode, at]);
    }
    // Nobody chose anything just now.
    expect(api.rememberView).not.toHaveBeenCalled();
  });

  it("is what is picked meanwhile, and that is remembered", async () => {
    const asked = deferred<{ view: string }>();
    api.status.mockReturnValueOnce(asked.promise);
    const { page, mode, boot } = open();
    const booted = boot();
    await mode.switchMode("assistant");
    expect(mode.modeShown.value).toBe("assistant");
    await mode.switchMode("session");
    expect([mode.modeShown.value, page.open.mock.calls.length]).toEqual(["session", 0]);
    asked.resolve({ view: "assistant" });
    await booted;
    expect([mode.modeShown.value, page.current.value, page.openAssistantSession.mock.calls.length]).toEqual(["session", "s1", 0]);
    expect(api.rememberView.mock.calls).toEqual([["a", "session"]]);
  });

  it("is the assistant where that is picked, whatever the account chose last", async () => {
    const asked = deferred<{ view: string }>();
    api.status.mockReturnValueOnce(asked.promise);
    const { page, mode, boot } = open();
    const booted = boot();
    await mode.switchMode("assistant");
    asked.resolve({ view: "session" });
    await booted;
    expect([mode.modeShown.value, page.current.value, api.rememberView.mock.calls]).toEqual(["assistant", "router", [["a", "assistant"]]]);
  });

  it("is what is picked while the assistant is being opened", async () => {
    const ensured = deferred<{ router_session_id: string }>();
    api.ensure.mockReturnValueOnce(ensured.promise);
    const { page, mode, boot } = open();
    const booted = boot();
    await settle();
    await mode.switchMode("session");
    ensured.resolve({ router_session_id: "router" });
    await booted;
    // Straight there: the assistant is not shown in between.
    expect([mode.modeShown.value, page.current.value, page.openAssistantSession.mock.calls.length]).toEqual(["session", "s1", 0]);
  });

  it("is switched to when it was picked on the way to the other", async () => {
    const { page, mode } = open();
    // A link names a conversation: the page opens that, whatever was picked.
    const picked = mode.switchMode("assistant");
    page.open("s1");
    page.studioEntryResolving.value = false;
    await picked;
    await settle();
    expect([mode.modeShown.value, page.current.value, api.rememberView.mock.calls]).toEqual(["assistant", "router", [["a", "assistant"]]]);
  });

  it("is a new conversation where there is none yet", async () => {
    const { page, mode, boot } = open([listed[1]!]);
    const booted = boot();
    await mode.switchMode("session");
    await booted;
    expect([mode.modeShown.value, page.current.value, page.createSession.mock.calls.length, api.rememberView.mock.calls.length]).toEqual(["session", null, 1, 1]);
  });

  it("is nothing that was picked where nothing was opened", async () => {
    const { page, mode } = open();
    await mode.switchMode("assistant");
    page.studioEntryResolving.value = false;
    await settle();
    expect([api.ensure.mock.calls.length, api.rememberView.mock.calls.length, page.showFlash.mock.calls.length]).toEqual([0, 0, 0]);
  });

  it("goes on as before once the page is open", async () => {
    const { page, mode, boot } = open();
    await boot();
    await mode.switchMode("session");
    expect([mode.modeShown.value, page.current.value, api.rememberView.mock.calls]).toEqual(["session", "s1", [["a", "session"]]]);
    await mode.switchMode("assistant");
    expect([mode.modeShown.value, page.current.value]).toEqual(["assistant", "router"]);
  });
});
