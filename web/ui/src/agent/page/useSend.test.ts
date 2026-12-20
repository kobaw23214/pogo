import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { computed, ref } from "vue";
import { attachmentReady, createDraftFiles } from "@/agent/composerDraftFiles";
import type { ComposerPart } from "@/agent/composerParts";
import { createInboxDraftLedger } from "@/agent/conversationInbox";
import { buildTimeline } from "@/agent/timeline";
import { useAgentStream } from "@/agent/useAgentStream";
import { emptyLive, type AgentEvent, type InboxItem, type InputLayout } from "@/api/types";
import type { Attachment } from "./usePageState";

const host = vi.hoisted(() => ({ inboxSend: vi.fn(), send: vi.fn(), upload: vi.fn() }));
vi.mock("@/api/client", () => ({ api: { inboxSend: host.inboxSend, send: host.send, uploadAttachment: host.upload } }));
import { useSend } from "./useSend";

/**
 * A question typed into an idle conversation, on a slow network. The words
 * are the person's the moment they press Enter: the bubble is drawn and the
 * box is free before the server has said anything (it used to keep them in the
 * box until the server answered, 0.6 s on the trial with a slowed request), and
 * the server's copy takes the bubble's place without a second one.
 */
const words = "第二句 探针";
const item = (status: InboxItem["status"], revision: number): InboxItem =>
  ({ id: "inbox-1", text: words, mode: "queued", status, revision, created_at: 1, updated_at: 1 });
const ev = (partial: Partial<AgentEvent> & Pick<AgentEvent, "type">): AgentEvent => ({ seq: 0, ts: Date.now(), ...partial });

function deferred<T>() {
  let resolve!: (value: T) => void, reject!: (err: unknown) => void;
  const promise = new Promise<T>((ok, fail) => { resolve = ok; reject = fail; });
  return { promise, resolve, reject };
}
const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

const streams: ReturnType<typeof useAgentStream>[] = [];
afterEach(() => { for (const stream of streams.splice(0)) stream.disconnect(); });

function mount(options: { computer?: unknown; busy?: boolean; opening?: boolean; attached?: Attachment } = {}) {
  const stream = useAgentStream({ attachments: false });
  streams.push(stream);
  if (options.busy) stream.apply(ev({ type: "run_start", run_id: "r0" }));
  const input = ref(words);
  const attached = options.attached;
  const composerParts = ref<ComposerPart[]>([
    ...(attached ? [{ type: "file" as const, id: "part-a", key: attached.key, label: attached.name }] : []),
    { type: "text", text: words },
  ]);
  const attachments = ref<Attachment[]>(attached ? [attached] : []);
  const composerLayout = ref<InputLayout>("top");
  const showFlash = vi.fn();
  // A first message is typed on the new-conversation page: no conversation yet.
  const current = ref<string | null>(options.opening ? null : "s1");
  const pendingWorkspace = ref<string | null>(options.opening ? "" : null);
  const page = {
    computer: options.computer, sending: ref(false), stream, showFlash, t: (key: string) => key, current, canUse: () => true,
    busy: ref(!!options.busy), input, skills: ref([]), composerParts, composerLayout, elementPicks: ref([]),
    pendingWorkspace, composerDrafts: new Map(), NEW_SESSION_DRAFT_KEY: "new", saveComposerDraft: vi.fn(), persistComposerDrafts: vi.fn(),
    inboxDrafts: createInboxDraftLedger(() => "inbox-1"), stickToBottom: ref(false), syncingComposer: ref(false),
    attachments, superAgent: ref(false),
    roomViewer: ref(false), roomTooManyAgents: ref(false), roomForwardTo: ref(null), roomLendOn: ref(false), currentRoomBrief: ref(null), roomMe: ref(""),
    sendableAttachments: computed(() => attachments.value.filter(attachmentReady)), uploadStates: {}, studioEntryLoading: ref(false), gated: ref(false), citationFavicons: null,
    composerToken: ref(null), skillInvocation: ref(null), mcpInvocation: ref(null), composerSkills: ref([]), composerMcps: ref([]),
    composerShortcuts: ref([]), composerOffices: ref([]), composerInvocationError: ref(""), composerInvocationWaiting: ref(false),
    composerWaitingMessage: ref(""),
    updateComposerParts: (parts: ComposerPart[]) => { composerParts.value = parts; },
    // A first message opens its conversation, as open() in useSessions does:
    // the conversation is current, the box shows its own (empty) draft, and
    // the stream switches to it, its snapshot coming after.
    createSessionForFirstMessage: async () => {
      if (current.value) return current.value;
      pendingWorkspace.value = null;
      current.value = "s1";
      input.value = "";
      composerParts.value = [];
      stream.switching.value = true;
      return "s1";
    }, loadSessions: vi.fn(),
    sendToRoomAgent: vi.fn(), roomDraftDestination: ref("agent"), sendRoomChat: vi.fn(), roomLendOffered: ref(false), sendLending: vi.fn(),
    canvasBorrow: ref(null), lastSendAt: ref(0), composerHoldsFocus: () => true, returnFocusToComposer: vi.fn(),
    runCommand: vi.fn(), modelUnconnected: ref(false),
  };
  const { send, sendDive } = useSend(page as unknown as Parameters<typeof useSend>[0]);
  /** The questions the conversation shows now, settled or on their way. */
  const asked = () => buildTimeline([...stream.messages.value, ...stream.pendingUser.value], stream.results.value, stream.live.value)
    .flatMap((entry) => (entry.kind === "user" ? [entry] : []));
  return { stream, send, sendDive, input, composerParts, composerLayout, showFlash, asked, runCommand: page.runCommand };
}

beforeEach(() => {
  host.inboxSend.mockReset();
  host.send.mockReset();
  host.upload.mockReset();
});

describe("a question sent to an idle conversation on a slow network", () => {
  it("is in the conversation, and out of the box, before the server answers", async () => {
    const page = mount();
    const answer = deferred<{ accepted: boolean; item: InboxItem }>();
    host.inboxSend.mockReturnValue(answer.promise);
    const sending = page.send();
    await settle();

    expect(host.inboxSend).toHaveBeenCalledOnce();
    expect(page.asked().map((user) => user.text)).toEqual([words]);
    expect(page.input.value).toBe("");
    expect(page.composerParts.value).toEqual([]);

    answer.resolve({ accepted: true, item: item("steering", 2) });
    await sending;
    expect(page.asked().map((user) => user.text)).toEqual([words]);
  });

  it("is taken over by the server's copy: one question, the bubble's key, the time it was sent here", async () => {
    const page = mount();
    host.inboxSend.mockResolvedValue({ accepted: true, item: item("steering", 2) });
    const sending = page.send();
    await settle();
    const [bubble] = page.asked();
    expect(bubble.local).toMatchObject({ key: "inbox-1", pending: true });

    page.stream.apply(ev({ type: "run_start", run_id: "r1" }));
    page.stream.apply(ev({ type: "user_message", message_id: "u3", inbox_id: "inbox-1", run_id: "r1", text: words }));
    await sending;

    const asked = page.asked();
    expect(asked.map((user) => [user.id, user.text])).toEqual([["u3", words]]);
    expect(asked[0].local).toEqual({ key: "inbox-1", sentAt: bubble.local!.sentAt });
    expect(page.stream.pendingUser.value).toEqual([]);
  });

  it("goes to the queue when the server only queued it", async () => {
    const page = mount();
    const answer = deferred<{ accepted: boolean; item: InboxItem }>();
    host.inboxSend.mockReturnValue(answer.promise);
    const sending = page.send();
    await settle();
    expect(page.asked()).toHaveLength(1);

    answer.resolve({ accepted: true, item: item("queued", 1) });
    await sending;
    expect(page.asked()).toEqual([]);
    expect(page.stream.inbox.value.map((entry) => entry.id)).toEqual(["inbox-1"]);
  });

  it("goes back to the box when the server refused it", async () => {
    const page = mount();
    const answer = deferred<{ accepted: boolean; item: InboxItem }>();
    host.inboxSend.mockReturnValue(answer.promise);
    const sending = page.send();
    await settle();
    expect(page.asked()).toHaveLength(1);
    expect(page.input.value).toBe("");

    answer.reject(Object.assign(new Error("offline"), { status: 502 }));
    await sending;
    expect(page.asked()).toEqual([]);
    expect(page.input.value).toBe(words);
    expect(page.composerParts.value).toEqual([{ type: "text", text: words }]);
    expect(page.showFlash).toHaveBeenCalledWith("agentView.flash.sendFailed", "error");
  });
});

describe("a question sent while the conversation is working", () => {
  it("draws no bubble: it waits in the box until the queue can show it", async () => {
    const page = mount({ busy: true });
    const answer = deferred<{ accepted: boolean; item: InboxItem }>();
    host.inboxSend.mockReturnValue(answer.promise);
    const sending = page.send();
    await settle();
    expect(page.asked()).toEqual([]);
    expect(page.input.value).toBe(words);

    answer.resolve({ accepted: true, item: item("queued", 1) });
    await sending;
    expect(page.asked()).toEqual([]);
    expect(page.input.value).toBe("");
    expect(page.stream.inbox.value.map((entry) => entry.id)).toEqual(["inbox-1"]);
  });
});

// The first question opens its conversation, and the box shows that
// conversation's own (empty) draft from then on: the words used to be nowhere
// until the server's copy came (0.6 s on the trial with the send held back).
const opened: AgentEvent = { type: "snapshot", seq: 1, ts: 1, snapshot: {
  seq: 1, messages: [], results: {}, live: emptyLive(), run: { active: false },
  policy: { mode: "standard" }, usage: { input: 0, output: 0 }, context_tokens: 0,
} };
const here = (replay: boolean) => ({ sessionId: "s1", replay });

describe("the first question, which opens its conversation", () => {
  it("is drawn as the conversation opens, and stays one question through its first snapshot and the server's copy", async () => {
    const page = mount({ opening: true });
    const answer = deferred<{ accepted: boolean; item: InboxItem }>();
    host.inboxSend.mockReturnValue(answer.promise);
    const sending = page.send();
    await settle();
    expect(host.inboxSend).toHaveBeenCalledOnce();
    expect(page.stream.switching.value).toBe(true);
    expect(page.asked().map((user) => user.text)).toEqual([words]);
    const [bubble] = page.stream.pendingUser.value;

    page.stream.apply(opened, here(true));
    expect(page.stream.switching.value).toBe(false);
    expect(page.asked().map((user) => [user.id, user.text])).toEqual([[bubble.id, words]]);

    page.stream.apply(ev({ type: "run_start", run_id: "r1" }), here(false));
    page.stream.apply(ev({ type: "user_message", message_id: "u1", inbox_id: "inbox-1", run_id: "r1", text: words }), here(false));
    expect(page.asked().map((user) => [user.id, user.local?.key])).toEqual([["u1", bubble.id]]);
    answer.resolve({ accepted: true, item: item("steering", 2) });
    await sending;
    expect(page.stream.pendingUser.value).toEqual([]);
  });

  it("goes back to the box of the conversation it opened when the server refused it", async () => {
    const page = mount({ opening: true });
    const answer = deferred<{ accepted: boolean; item: InboxItem }>();
    host.inboxSend.mockReturnValue(answer.promise);
    const sending = page.send();
    await settle();
    expect(page.asked()).toHaveLength(1);

    answer.reject(Object.assign(new Error("offline"), { status: 502 }));
    await sending;
    expect(page.asked()).toEqual([]);
    expect(page.input.value).toBe(words);
    expect(page.showFlash).toHaveBeenCalledWith("agentView.flash.sendFailed", "error");
  });
});

// A file goes the same way once it is uploaded: the bubble opens with the
// upload, and the server's copy of its inbox send says the inbox id. The bubble
// used to be dropped as the receipt came in, which left the conversation
// without the question until the copy came (or with two, when the copy came
// first).
describe("a question with a file, sent to an idle conversation", () => {
  it.each(["top", "inline"] as const)("never sends only text if a %s draft has lost its attachment", async layout => {
    const page = mount({ attached: { key: "a1", name: "lost.txt", kind: "file", status: "error" } });
    page.composerLayout.value = layout;
    await page.send();
    expect(host.upload).not.toHaveBeenCalled();
    expect(host.inboxSend).not.toHaveBeenCalled();
    expect(host.send).not.toHaveBeenCalled();
    expect(page.showFlash).toHaveBeenCalledWith("agentView.flash.uploadFailed", "error");
    expect(page.input.value).toBe(words);
  });

  it("uploads the restored bytes and submits their path together with the text", async () => {
    const attached: Attachment = { key: "a", name: "draft.txt", kind: "file", status: "ready" };
    const storage = createDraftFiles("account", () => "", vi.fn(), {
      read: async () => ({ file: new Blob(["draft data"]) }), write: vi.fn(),
    });
    storage.track("s1", attached);
    await storage.restore("s1", attached);
    const page = mount({ attached });
    host.upload.mockResolvedValue({ path: "uploads/draft.txt", name: "draft.txt", kind: "file", attachment_id: "file-receipt" });
    host.inboxSend.mockResolvedValue({ accepted: true, item: item("queued", 1) });
    await page.send();
    expect(await host.upload.mock.calls[0][1].text()).toBe("draft data");
    expect(host.inboxSend.mock.calls[0][5]).toEqual([{ type: "file", path: "uploads/draft.txt", attachment_id: "file-receipt" }, { type: "text", text: words }]);
  });

  it("retains each folder member's receipt only for the session that uploaded it", async () => {
    const page = mount({ attached: {
      key: "folder", name: "docs", status: "ready", kind: "folder", members: [
        { name: "a.txt", dir: "docs", file: new File(["alpha"], "a.txt") },
        { name: "b.txt", dir: "docs", path: "uploads/docs/b.txt", attachmentSession: "s1", attachmentId: "b" },
        { name: "c.txt", dir: "docs", path: "uploads/docs/c.txt", attachmentSession: "s2", attachmentId: "private-id" },
      ],
    } });
    host.upload.mockResolvedValue({ path: "uploads/docs/a.txt", attachment_id: "a" });
    host.inboxSend.mockResolvedValue({ accepted: true, item: item("queued", 1) });
    await page.send();
    expect(host.upload).toHaveBeenCalledOnce();
    expect(host.inboxSend.mock.calls[0][5]).toEqual([
      { type: "file", path: "uploads/docs/a.txt", attachment_id: "a", as_file: true },
      { type: "file", path: "uploads/docs/b.txt", attachment_id: "b", as_file: true },
      { type: "file", path: "uploads/docs/c.txt", as_file: true },
      { type: "text", text: words },
    ]);
  });

  it("keeps its bubble from the upload until the server's copy takes its place", async () => {
    const page = mount({ attached: { key: "a1", name: "图.png", kind: "image", status: "ready", file: new Blob(["png"]) } });
    host.upload.mockResolvedValue({ path: "uploads/图.png", name: "图.png", kind: "image" });
    const answer = deferred<{ accepted: boolean; item: InboxItem }>();
    host.inboxSend.mockReturnValue(answer.promise);
    const sending = page.send();
    await settle();
    expect(host.inboxSend).toHaveBeenCalledOnce();
    const [bubble] = page.stream.pendingUser.value;
    expect(bubble).toMatchObject({ inbox_id: "inbox-1", local: { pending: true } });
    expect(page.asked()[0]).toMatchObject({ text: words, images: ["uploads/图.png"] });

    answer.resolve({ accepted: true, item: item("steering", 2) });
    await sending;
    expect(page.stream.pendingUser.value).toHaveLength(1);

    page.stream.apply(ev({ type: "user_message", message_id: "u3", inbox_id: "inbox-1", text: words,
      content: [{ type: "image", image_ref: "uploads/图.png", image_name: "图.png" }, { type: "text", text: words }] }));
    expect(page.stream.pendingUser.value).toEqual([]);
    expect(page.asked().map((user) => [user.id, user.local?.key])).toEqual([["u3", bubble.id]]);
  });
});

describe("explicit computer requests", () => {
  it.each([false, true])("submits /computer and its exact task text as one direct message (new=%s)", async opening => {
    const computer = { choice: ref(null), state: ref(null), enabled: ref(true), adopt: vi.fn() };
    const page = mount({ computer, opening });
    const prompt = "/computer 这台电脑现在开着什么软件？";
    page.input.value = prompt;
    page.composerParts.value = [{ type: "text", text: prompt }];
    host.send.mockResolvedValue({ run_id: "r1" });
    await page.send();
    expect(page.runCommand).not.toHaveBeenCalled();
    expect(host.inboxSend).not.toHaveBeenCalled();
    expect(host.send).toHaveBeenCalledWith("s1", prompt, [], expect.any(String), [{ type: "text", text: prompt }], "top");
    expect(computer.adopt).not.toHaveBeenCalled();
  });
  it("keeps empty, mixed, disabled or busy /computer requests local and preserves the text", async () => {
    const computer = { choice: ref(null), state: ref(null), enabled: ref(true), adopt: vi.fn() };
    const prompt = "/computer 查看前台窗口";
    for (const [page, text, error] of [
      [mount({ computer }), "/computer  ", "computer.commandUsage"],
      [mount({ computer, attached: { key: "a1", name: "图.png", kind: "image", status: "ready", file: new Blob(["png"]) } }), prompt, "computer.commandUsage"],
      [mount(), prompt, "computer.commandUnavailable"],
      [mount({ computer, busy: true }), prompt, "computer.commandUnavailable"],
    ] as const) {
      page.input.value = text;
      page.composerParts.value = [...page.composerParts.value.filter(part => part.type !== "text"), { type: "text", text }];
      await page.send();
      expect(page.input.value).toBe(text);
      expect(page.showFlash).toHaveBeenCalledWith(error, "error");
      expect(page.runCommand).not.toHaveBeenCalled();
    }
    expect(host.inboxSend).not.toHaveBeenCalled();
    expect(host.send).not.toHaveBeenCalled();
    expect(host.upload).not.toHaveBeenCalled();
  });
  it("keeps other slash commands local", async () => {
    for (const text of ["/computerized", "/compact", "/comp", "/computer:excel"]) {
      const page = mount();
      page.input.value = text;
      page.composerParts.value = [{ type: "text", text }];
      await page.send();
      expect(page.runCommand).toHaveBeenCalledWith(text);
    }
    expect(host.inboxSend).not.toHaveBeenCalled();
    expect(host.send).not.toHaveBeenCalled();
  });
  it.each([false, true])("can receive automatic selection on ordinary private messages (new=%s)", async opening => {
    const adopt = vi.fn();
    const computer = { choice: ref(null), state: ref(null), enabled: ref(true), adopt };
    const page = mount({ computer, opening });
    const target = { ticket: "private", device: "one" };
    host.send.mockResolvedValue({ run_id: "r1", computer: target });
    await page.send();
    expect(host.inboxSend).not.toHaveBeenCalled();
    expect(host.send).toHaveBeenCalledTimes(1);
    expect(adopt).toHaveBeenCalledWith("s1", target);
  });
  it.each([false, true])("sends from the pinned sid with no inbox entry (new=%s)", async opening => {
    const choice = { device: "test" };
    const submit = vi.fn((_sid: string, _choice: unknown, send: (ticket: string) => Promise<void>) => send("one-use"));
    const computer = { choice: ref(choice), state: ref(null), enabled: ref(true), submit };
    const page = mount({ computer, opening });
    host.send.mockResolvedValue({ run_id: "r1" });
    await page.send();
    expect(host.inboxSend).not.toHaveBeenCalled();
    expect(submit).toHaveBeenCalledWith("s1", choice, expect.any(Function));
    expect(host.send).toHaveBeenCalledWith("s1", words, [], expect.any(String), expect.any(Array), "top", false, "one-use");
  });
  it("does not enqueue computer work when a run is already active", async () => {
    const computer = { choice: ref({ device: "pc" }), state: ref(null), enabled: ref(true), submit: vi.fn() };
    const page = mount({ computer, busy: true });
    await page.send();
    expect(computer.submit).not.toHaveBeenCalled();
    expect(host.inboxSend).not.toHaveBeenCalled();
    expect(host.send).not.toHaveBeenCalled();
    expect(page.input.value).toBe(words);
  });
});

describe("Dive sends isolated final speech", () => {
  const target = { device: "pc", name: "Desk", fingerprint: "abc", model: "m",
    full_desktop: true, control: true, visual: true, realtime: true, continuous: true, desktop_fusion: true };
  function setup(opening = false) {
    const submit = vi.fn(async (_sid, _choice, send) => send("voice-ticket"));
    const computer = { enabled: ref(true), choice: ref(target), state: ref(null), submit };
    const page = mount({ computer, opening });
    return { ...page, computer };
  }
  it.each([true, false])("sends only the final words on an explicit ticket, opening=%s", async opening => {
    const page = setup(opening);
    const text = "navigate to this folder";
    host.send.mockResolvedValue({ run_id: "voice-run" });
    const accepted = vi.fn();
    await expect(page.sendDive(text, page.computer.choice.value, new AbortController().signal, accepted)).resolves.toBe(true);
    expect(accepted).toHaveBeenCalledExactlyOnceWith("voice-run");
    expect(host.send).toHaveBeenCalledWith("s1", text, [], expect.any(String), [{ type: "text", text }], "top", false, "voice-ticket");
    expect(host.inboxSend).not.toHaveBeenCalled();
    if (!opening) expect(page.input.value).toEqual(words);
  });
  it("requests a snapshot-only ticket with the original question", async () => {
    const page = setup();
    const text = "你打开了一个文件管理器是吗？";
    host.send.mockResolvedValue({ run_id: "check" });
    expect(await page.sendDive(text, page.computer.choice.value, new AbortController().signal, vi.fn(), vi.fn(), true)).toBe(true);
    expect(page.computer.submit).toHaveBeenCalledWith("s1", page.computer.choice.value, expect.any(Function), true);
    expect(host.send).toHaveBeenCalledWith("s1", text, [], expect.any(String), [{ type: "text", text }], "top", false, "voice-ticket");
  });
  it("keeps the resolved focus and earlier answers out of the posted message", async () => {
    const page = setup();
    const text = "Close that one.";
    const context = { dive_context: [{ kind: "view" as const, question: "Which app?", answer: "Example" }], dive_focus: "Example" };
    host.send.mockResolvedValue({ run_id: "follow-up" });
    expect(await page.sendDive(text, page.computer.choice.value, new AbortController().signal, vi.fn(), vi.fn(), false, context)).toBe(true);
    expect(page.computer.submit).toHaveBeenCalledWith("s1", page.computer.choice.value, expect.any(Function), false, context);
    expect(host.send).toHaveBeenCalledWith("s1", text, [], expect.any(String), [{ type: "text", text }], "top", false, "voice-ticket");
    expect(page.stream.pendingUser.value[0].content).toEqual([{ type: "text", text }]);
    expect(JSON.stringify(page.stream.pendingUser.value)).not.toContain("Example");
  });
  it("keeps a missing server receipt from looking accepted or replaying the action", async () => {
    const page = setup();
    host.send.mockResolvedValueOnce({});
    const refused = vi.fn();
    const accepted = vi.fn();
    expect(await page.sendDive("Read", page.computer.choice.value, new AbortController().signal, accepted, refused)).toBe(false);
    expect(accepted).not.toHaveBeenCalled();
    expect(refused).toHaveBeenCalledExactlyOnceWith("dive.receiptUnknown");
    expect(host.send).toHaveBeenCalledOnce();
  });
  it("does not run spoken slash commands or submit a cancelled or switched session", async () => {
    const page = setup();
    const cancel = new AbortController();
    const choice = page.computer.choice.value;
    expect(await page.sendDive("/compact", choice, cancel.signal)).toBe(false);
    expect(await page.sendDive("open it", { ...choice }, cancel.signal)).toBe(false);
    cancel.abort();
    expect(await page.sendDive("open it", choice, cancel.signal)).toBe(false);
    expect(page.runCommand).not.toHaveBeenCalled();
    expect(page.computer.submit).not.toHaveBeenCalled();
    expect(host.send).not.toHaveBeenCalled();
  });
});
