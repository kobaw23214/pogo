import { beforeEach, describe, expect, it, vi } from "vitest";
import { nextTick, reactive, type Ref } from "vue";
import type { ComposerPart, ComposerShortcutPart } from "@/agent/composerParts";
import type { InboxItem, InputLayout, Message, PendingUserInput, RoomRole } from "@/api/types";
import type { AssistantWorkflowAction } from "@/api/platform";
import type { QuestionAnswer } from "@/agent/sessionQuestion";
const host = vi.hoisted(() => ({ send: vi.fn(), goOn: vi.fn(), upload: vi.fn(), answer: vi.fn(), skip: vi.fn(), steer: vi.fn(), edit: vi.fn(), withdraw: vi.fn() }));
// Setup runs outside a rendered app here, as in TaskSessionResult.test.ts.
vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), useSSRContext: () => ({ modules: new Set() }) }));
vi.mock("vue-i18n", async original => ({ ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: (key: string) => key }) }));
vi.mock("@/api/client", () => ({ api: { inboxSend: host.send, send: host.goOn, uploadAttachment: host.upload, answerUserInput: host.answer, skipUserInput: host.skip,
  inboxSteer: host.steer, inboxEdit: host.edit, inboxWithdraw: host.withdraw } }));
vi.mock("@/agent/conversationInbox", async original => ({ ...await original<typeof import("@/agent/conversationInbox")>(), inboxId: () => "inbox-test" }));
vi.mock("../TaskSessionResult.vue", () => ({ default: { render: () => null } }));
import AssistantSessionPeek from "./AssistantSessionPeek.vue";

type Bindings = { draft: Ref<string>; failed: Ref<boolean>; sending: Ref<boolean>; shortcuts: Ref<ComposerShortcutPart[]>; send(): Promise<void>; insertShortcut(part: ComposerShortcutPart): void;
  workflowActions: Ref<AssistantWorkflowAction[]>; questions: Ref<PendingUserInput[]>; questionErrors: Ref<Record<string, string>>; answerQuestion(event: QuestionAnswer): Promise<void>;
  composerParts: Ref<ComposerPart[]>; attachFiles(files: File[]): void; layout: Ref<InputLayout>;
  view: Ref<unknown>; stoppedUnconfirmed: Ref<boolean>; goOn(): Promise<void>; pendingSends: Ref<Message[]>;
  queue: Ref<InboxItem[]>; queueChanging: Ref<string[]>; queueErrors: Ref<Record<string, string>>; drawnSends: Ref<Message[]>; input: Ref<unknown>;
  changeQueued(item: InboxItem, action: "steer" | "edit" | "withdraw", text?: string): Promise<void> };
function bind(room: { room?: boolean; roomRole?: RoomRole; workflowActionsForTurn?: (sid: string, turn?: string) => AssistantWorkflowAction[] } = {}) {
  const props = reactive({ agentId: "agent-1", sessionId: "site", title: "做一个天坛网站", ...room });
  const bindings = (AssistantSessionPeek as unknown as { setup: (p: unknown, c: unknown) => Bindings }).setup(props, { emit: vi.fn(), expose() {}, attrs: {}, slots: {} });
  return { ...bindings, props };
}
const background = (): ComposerShortcutPart => ({ type: "shortcut", id: `ref-${Math.random()}`, shortcutId: "s1", title: "项目背景", label: "项目背景", text: "背景",
  parts: [{ type: "text", text: "背景" }, { type: "skill", name: "pdf" }, { type: "file", path: "uploads/brief.pdf" }] });
const wire = { type: "shortcut", shortcut_id: "s1", title: "项目背景", text: "背景", parts: [{ type: "text", text: "背景" }, { type: "skill", name: "pdf" }, { type: "file", path: "uploads/brief.pdf" }] };
beforeEach(() => {
  host.answer.mockReset().mockResolvedValue({ accepted: true });
  host.skip.mockReset().mockResolvedValue({ accepted: true });
  host.send.mockReset().mockResolvedValue({ accepted: true });
  host.goOn.mockReset().mockResolvedValue({ accepted: true });
  host.upload.mockReset().mockResolvedValue({ path: "uploads/brief.txt" });
  for (const change of [host.steer, host.edit, host.withdraw]) change.mockReset();
});

describe("talking to a session from the assistant window", () => {
  const request = { request_id: "decision", revision: 2, questions: [] };
  const stream = (verifiedSession = "site", canDecide = true) => ({
    verifiedSession, canDecide, snapshot: { run: { active: false }, live: { pending_user_inputs: [request] } },
  });
  const answer = { requestId: request.request_id, revision: request.revision, answers: { action: ["启用"] } };

  it("reads optional actions only for the verified idle worker turn", () => {
    const trial = { kind: "review_trial" as const, name: "Report", workflow_id: "wf", run_id: "trial", turn_id: "worker-turn" };
    const resolve = vi.fn((_sid: string, turn?: string) => turn === trial.turn_id ? [trial] : []);
    const b = bind({ workflowActionsForTurn: resolve });
    const worker = { ...stream(), active: false, latestTurn: trial.turn_id, snapshot: { live: { pending_gates: [], pending_user_inputs: [] } } };
    b.view.value = worker;
    expect(b.workflowActions.value).toEqual([trial]);
    expect(resolve).toHaveBeenLastCalledWith("site", trial.turn_id);
    b.view.value = { ...worker, active: true };
    expect(b.workflowActions.value).toEqual([]);
    expect(resolve).toHaveBeenLastCalledWith("site", undefined);
    b.view.value = { ...worker, verifiedSession: "another-worker" };
    expect(b.workflowActions.value).toEqual([]);
    expect(resolve).toHaveBeenCalledTimes(2);
  });

  it("answers a live worker request once, at its current revision, even after the turn ends", async () => {
    const b = bind();
    b.view.value = stream();
    expect(b.questions.value).toEqual([request]);
    await b.answerQuestion({ ...answer, revision: 1 });
    expect(host.answer).not.toHaveBeenCalled();
    await Promise.all([b.answerQuestion(answer), b.answerQuestion(answer)]);
    expect(host.answer).toHaveBeenCalledExactlyOnceWith("site", "decision", 2, answer.answers);
    expect(b.questions.value).toEqual([]);
    expect(host.send).not.toHaveBeenCalled();
  });

  it("removes a resolved revision and lets the new revision be answered", async () => {
    const b = bind(), first = stream();
    b.view.value = first;
    host.skip.mockRejectedValueOnce(Object.assign(new Error("settled"), { status: 409 }));
    await b.answerQuestion({ requestId: "decision", revision: 2 });
    expect(b.questions.value).toEqual([]);
    b.view.value = { ...first, snapshot: { ...first.snapshot, live: { pending_user_inputs: [{ ...request, revision: 3 }] } } };
    expect(b.questions.value[0]?.revision).toBe(3);
    await b.answerQuestion({ ...answer, revision: 3 });
    expect(host.answer).toHaveBeenCalledExactlyOnceWith("site", "decision", 3, answer.answers);
  });

  it("blocks a read-only, unverified or disconnected preview from answering", async () => {
    const b = bind(), viewer = bind({ room: true, roomRole: "viewer" });
    for (const [pane, state] of [[b, stream("previous")], [b, stream("site", false)], [viewer, stream()]] as const) {
      pane.view.value = state;
      expect(pane.questions.value).toEqual([]);
      await pane.answerQuestion(answer);
    }
    expect(host.answer).not.toHaveBeenCalled();
  });

  it("sends what you type to the session, queued like the composer's own sends", async () => {    const b = bind();
    b.draft.value = "  先用占位图  ";
    await b.send();
    expect(host.send).toHaveBeenCalledWith("site", "inbox-test", "先用占位图", "queued");
    expect(b.draft.value).toBe("");
    expect(b.failed.value).toBe(false);
    host.send.mockClear();
    b.draft.value = "   ";
    await b.send();
    expect(host.send).not.toHaveBeenCalled();
  });

  it("sends shortcuts whole, above the text, as the composer does", async () => {
    const b = bind();
    b.insertShortcut(background());
    await b.send(); // a shortcut alone is enough
    expect(host.send).toHaveBeenLastCalledWith("site", "inbox-test", "", "queued", undefined, [wire], "top");
    expect(b.shortcuts.value).toEqual([]);
    b.insertShortcut(background());
    b.draft.value = "照这个写周报";
    await b.send();
    expect(host.send).toHaveBeenLastCalledWith("site", "inbox-test", "照这个写周报", "queued", undefined, [wire, { type: "text", text: "照这个写周报" }], "top");
    expect(b.shortcuts.value).toEqual([]);
    expect(b.draft.value).toBe("");
  });

  it("uploads an inline attachment to this session and queues it in place", async () => {
    host.upload.mockResolvedValueOnce({ path: "uploads/brief.txt", attachment_id: "ref-b" });
    const b = bind();
    b.layout.value = "inline";
    b.composerParts.value = [{ type: "text", text: "先读 " }];
    const file = new File(["check"], "brief.txt", { type: "text/plain" });
    b.attachFiles([file]);
    b.composerParts.value = [...b.composerParts.value, { type: "text", text: " 再回复" }];

    expect(host.upload).not.toHaveBeenCalled();
    await b.send();
    expect(host.upload).toHaveBeenCalledExactlyOnceWith("site", file, "brief.txt", undefined);
    expect(host.send).toHaveBeenCalledExactlyOnceWith("site", "inbox-test", "先读  再回复", "queued", undefined, [
      { type: "text", text: "先读 " }, { type: "file", path: "uploads/brief.txt", attachment_id: "ref-b" }, { type: "text", text: " 再回复" },
    ], "inline");
    expect(b.composerParts.value).toEqual([]);
  });

  it("clears the draft, shortcuts and error when the peek moves to another session", async () => {
    const b = bind();
    b.draft.value = "这条只发给网站会话";
    b.insertShortcut(background());
    b.failed.value = true;
    b.props.sessionId = "notes";
    await nextTick();
    expect(b.draft.value).toBe("");
    expect(b.shortcuts.value).toEqual([]);
    expect(b.failed.value).toBe(false);
    await b.send();
    expect(host.send).not.toHaveBeenCalled();
  });

  it("preserves a newer draft while the previous send finishes", async () => {
    let resolve!: (reply: { accepted: boolean }) => void;
    host.send.mockReturnValueOnce(new Promise(resolveReply => { resolve = resolveReply; }));
    const b = bind();
    b.draft.value = "第一条";
    b.insertShortcut(background());
    const pending = b.send();
    b.draft.value = "下一条";
    const nextShortcut = background();
    b.insertShortcut(nextShortcut);
    resolve({ accepted: true });
    await pending;
    expect(b.draft.value).toBe("下一条");
    expect(b.shortcuts.value).toEqual([nextShortcut]);
  });

  it("does not show a failed send in the next session", async () => {
    let reject!: (error: Error) => void;
    let resolve!: (reply: { accepted: boolean }) => void;
    host.send
      .mockReturnValueOnce(new Promise((_resolve, rejectReply) => { reject = rejectReply; }))
      .mockReturnValueOnce(new Promise(resolveReply => { resolve = resolveReply; }));
    const b = bind();
    b.draft.value = "第一条";
    const pending = b.send();
    b.props.sessionId = "notes";
    await nextTick();
    b.draft.value = "第二条";
    const current = b.send();
    expect(host.send).toHaveBeenLastCalledWith("notes", "inbox-test", "第二条", "queued");
    reject(new Error("old session was offline"));
    await pending;
    expect(b.draft.value).toBe("第二条");
    expect(b.failed.value).toBe(false);
    expect(b.sending.value).toBe(true);
    resolve({ accepted: true });
    await current;
    expect(b.sending.value).toBe(false);
  });

  it("keeps the text and says so when the send fails", async () => {
    host.send.mockRejectedValue(new Error("offline"));
    const b = bind();
    b.draft.value = "再试一次";
    await b.send();
    expect(b.draft.value).toBe("再试一次");
    expect(b.failed.value).toBe(true);
  });

  it("goes on from a step that stopped unconfirmed, as the session page's 继续 does", async () => {
    const b = bind();
    expect(b.stoppedUnconfirmed.value).toBe(false);
    // What the session view in the peek knows of the session.
    b.view.value = { active: false, canDecide: true, snapshot: { run: { active: false, end_reason: "unconfirmed" } } };
    expect(b.stoppedUnconfirmed.value).toBe(true);
    await b.goOn();
    expect(host.goOn).toHaveBeenCalledWith("site", "runNotice.continuePrompt", undefined, undefined, undefined, undefined, true);
    expect(b.failed.value).toBe(false);
    // Someone who may not act on the session sees where it stopped, and nothing goes.
    host.goOn.mockClear();
    b.view.value = { active: false, canDecide: false, snapshot: { run: { active: false, end_reason: "unconfirmed" } } };
    await b.goOn();
    expect(host.goOn).not.toHaveBeenCalled();
    // Going on, the stop is behind it.
    b.view.value = { active: true, canDecide: true, snapshot: { run: { active: true, end_reason: "unconfirmed" } } };
    expect(b.stoppedUnconfirmed.value).toBe(false);
    // A refused send says so under the input.
    host.goOn.mockRejectedValue(new Error("offline"));
    b.view.value = { active: false, canDecide: true, snapshot: { run: { active: false, end_reason: "unconfirmed" } } };
    await b.goOn();
    expect(b.failed.value).toBe(true);
  });
});

const idle = { active: false, canDecide: true, verifiedSession: "site", shownSession: "site", snapshot: { run: { active: false }, messages: [] } };
const receipt = (status: InboxItem["status"]) => ({ accepted: true, item: { id: "inbox-test", text: "先用占位图", mode: "queued", status, revision: status === "queued" ? 1 : 2, created_at: 1, updated_at: 1 } });
/** The send's answer, held until the test gives it. */
function held() {
  let resolve!: (reply: unknown) => void, reject!: (error: Error) => void;
  host.send.mockReturnValueOnce(new Promise((ok, fail) => { resolve = ok; reject = fail; }));
  return { resolve: (reply: unknown) => resolve(reply), reject: (error: Error) => reject(error) };
}

// What you send from the assistant window to an idle session is in that
// session's conversation at once, as on the session page (useSend): it used to
// wait in the box until the server answered.
describe("a message sent from the assistant window to an idle session", () => {

  it("is in the session's conversation before the server answers, and the box is free", async () => {
    const b = bind();
    // Scrolled up in the session: sending brings it back to the latest.
    const followLatest = vi.fn();
    b.view.value = { ...idle, followLatest };
    const answer = held();
    b.draft.value = "  先用占位图  ";
    const sending = b.send();
    await nextTick();
    expect(host.send).toHaveBeenCalledWith("site", "inbox-test", "先用占位图", "queued");
    expect(b.pendingSends.value).toMatchObject([{ id: "inbox-test", inbox_id: "inbox-test", role: "user", content: [{ type: "text", text: "先用占位图" }] }]);
    expect(b.draft.value).toBe("");
    expect(followLatest).toHaveBeenCalled();
    answer.resolve(receipt("steering"));
    await sending;
    // It stays until the session itself shows the message (TaskSessionResult).
    expect(b.pendingSends.value).toHaveLength(1);
    expect(b.failed.value).toBe(false);
  });

  it("goes back into the box when the server refused it", async () => {
    const b = bind();
    b.view.value = idle;
    const answer = held();
    b.draft.value = "先用占位图";
    const sending = b.send();
    await nextTick();
    expect(b.pendingSends.value).toHaveLength(1);
    answer.reject(new Error("offline"));
    await sending;
    expect(b.pendingSends.value).toEqual([]);
    expect(b.draft.value).toBe("先用占位图");
    expect(b.failed.value).toBe(true);
  });

  it("leaves the conversation when the server only queued it", async () => {
    const b = bind();
    b.view.value = idle;
    host.send.mockResolvedValueOnce(receipt("queued"));
    b.draft.value = "先用占位图";
    await b.send();
    expect(b.pendingSends.value).toEqual([]);
    expect(b.draft.value).toBe("");
  });

  it("is not drawn while the session is working: it waits in the box until the server has it", async () => {
    const b = bind();
    b.view.value = { ...idle, active: true, snapshot: { run: { active: true }, messages: [] } };
    const answer = held();
    b.draft.value = "先用占位图";
    const sending = b.send();
    await nextTick();
    expect(b.pendingSends.value).toEqual([]);
    expect(b.draft.value).toBe("先用占位图");
    answer.resolve(receipt("queued"));
    await sending;
    expect(b.draft.value).toBe("");
  });

  it("is forgotten when the peek moves to another session", async () => {
    const b = bind();
    b.view.value = idle;
    held();
    b.draft.value = "先用占位图";
    void b.send();
    await nextTick();
    expect(b.pendingSends.value).toHaveLength(1);
    b.props.sessionId = "notes";
    await nextTick();
    expect(b.pendingSends.value).toEqual([]);
  });
});

// What you send from the assistant window while the session is working waits
// in the session's queue, as the composer's sends do on the session page. The
// peek showed no queue: once the box let go of the message it was nowhere,
// until the session started on it, a run or more later.
describe("a message sent from the assistant window while the session is working", () => {
  const queued = (patch: Partial<InboxItem> = {}): InboxItem => ({ id: "inbox-test", text: "先用占位图", mode: "queued", status: "queued", revision: 1, created_at: 1, updated_at: 1, ...patch });
  const busy = (inbox: InboxItem[] = [], messages: Message[] = []) => ({ active: true, canDecide: true, verifiedSession: "site", shownSession: "site", snapshot: { run: { active: true }, messages, inbox } });
  const asked = (inboxId: string): Message => ({ id: "u2", role: "user", content: [{ type: "text", text: "先用占位图" }], inbox_id: inboxId });

  it("is in the queue above the box from the moment the box lets go of it", async () => {
    const b = bind();
    b.view.value = busy();
    const answer = held();
    b.draft.value = "先用占位图";
    const sending = b.send();
    await nextTick();
    // In the box until the server has it, as on the session page.
    expect(b.draft.value).toBe("先用占位图");
    expect(b.queue.value).toEqual([]);
    answer.resolve({ accepted: true, item: queued() });
    await sending;
    expect(b.draft.value).toBe("");
    expect(b.queue.value).toMatchObject([{ id: "inbox-test", status: "queued", text: "先用占位图" }]);
  });

  it("follows the session's own copy, whichever came last, and leaves when the session starts on it", async () => {
    const b = bind();
    b.view.value = busy([queued()]);
    expect(b.queue.value.map(item => item.id)).toEqual(["inbox-test"]);
    // The receipt of a send the session has already moved past brings nothing back.
    b.view.value = busy([queued({ status: "delivered", revision: 3 })]);
    host.send.mockResolvedValueOnce({ accepted: true, item: queued() });
    b.draft.value = "先用占位图";
    await b.send();
    expect(b.queue.value).toEqual([]);
    // Started: the conversation shows it a moment before the item says delivered.
    b.view.value = busy([queued({ status: "steering", revision: 2 })], [asked("inbox-test")]);
    expect(b.queue.value).toEqual([]);
  });

  it("moves from the conversation to the queue when the session turned out to be working", async () => {
    const b = bind();
    b.view.value = idle;
    const answer = held();
    b.draft.value = "先用占位图";
    const sending = b.send();
    await nextTick();
    expect(b.pendingSends.value).toHaveLength(1);
    // The session's queued copy of the message drawn in the conversation is not shown twice.
    b.view.value = { ...idle, snapshot: { ...idle.snapshot, inbox: [queued()] } };
    expect(b.queue.value).toEqual([]);
    answer.resolve(receipt("queued"));
    await sending;
    expect(b.pendingSends.value).toEqual([]);
    expect(b.queue.value).toMatchObject([{ id: "inbox-test", status: "queued" }]);
  });

  it("leaves the conversation for the queue when the session puts it back there", async () => {
    const b = bind();
    b.view.value = idle;
    host.send.mockResolvedValueOnce(receipt("steering"));
    b.draft.value = "先用占位图";
    await b.send();
    expect(b.drawnSends.value).toHaveLength(1);
    expect(b.queue.value).toEqual([]);
    // The run stopped before the session started on it: it waits to be sent again.
    b.view.value = { ...idle, snapshot: { ...idle.snapshot, inbox: [queued({ revision: 3, note: "连接恢复，消息尚未处理，请点击发送。" })] } };
    expect(b.drawnSends.value).toEqual([]);
    expect(b.queue.value).toMatchObject([{ id: "inbox-test", status: "queued", revision: 3 }]);
  });

  it("restores a withdrawn file with its original receipt and sends it again without uploading", async () => {
    const b = bind();
    const file = { type: "file" as const, path: "uploads/brief.txt", attachment_id: "ref-b", as_file: true };
    b.view.value = busy([queued({ parts: [file], input_layout: "inline", text: "" })]);
    host.withdraw.mockResolvedValueOnce({ accepted: true, item: queued({ status: "withdrawn", revision: 2 }) });
    await b.changeQueued(b.queue.value[0]!, "withdraw");
    await nextTick();
    expect(b.composerParts.value).toHaveLength(1);
    await b.send();
    expect(host.upload).not.toHaveBeenCalled();
    expect(host.send.mock.calls[0][5]).toEqual([file]);
  });

  it("is sent now, edited or withdrawn from the queue, and withdrawn goes back into the box", async () => {
    const b = bind();
    b.view.value = busy([queued()]);
    host.edit.mockResolvedValueOnce({ accepted: true, item: queued({ text: "改用真图", revision: 2 }) });
    await b.changeQueued(b.queue.value[0]!, "edit", "改用真图");
    expect(host.edit).toHaveBeenCalledWith("site", expect.objectContaining({ id: "inbox-test", revision: 1 }), "改用真图", undefined, undefined);
    expect(b.queue.value).toMatchObject([{ text: "改用真图", revision: 2 }]);

    host.steer.mockResolvedValueOnce({ accepted: true, item: queued({ text: "改用真图", status: "steering", revision: 3 }) });
    await b.changeQueued(b.queue.value[0]!, "steer");
    expect(host.steer).toHaveBeenCalledWith("site", expect.objectContaining({ id: "inbox-test", revision: 2 }));
    expect(b.queue.value).toMatchObject([{ status: "steering", revision: 3 }]);

    const c = bind();
    c.view.value = busy([queued()]);
    host.withdraw.mockResolvedValueOnce({ accepted: true, item: queued({ status: "withdrawn", revision: 2 }) });
    c.draft.value = "还有一句";
    // The withdraw button leaves with the item; the box has the focus.
    const focus = vi.fn();
    c.input.value = { focus, style: {}, scrollHeight: 20 }; // the box also fits its height (useTextareaAutosize)
    await c.changeQueued(c.queue.value[0]!, "withdraw");
    expect(host.withdraw).toHaveBeenCalledWith("site", expect.objectContaining({ id: "inbox-test", revision: 1 }));
    expect(c.queue.value).toEqual([]);
    expect(c.draft.value).toBe("还有一句\n先用占位图");
    expect(c.queueChanging.value).toEqual([]);
    await nextTick();
    expect(focus).toHaveBeenCalled();
  });

  it("says under the item when a change did not go through, and keeps it", async () => {
    const b = bind();
    b.view.value = busy([queued()]);
    host.withdraw.mockRejectedValueOnce(new Error("offline"));
    await b.changeQueued(b.queue.value[0]!, "withdraw");
    expect(b.queueErrors.value["inbox-test"]).toBe("conversationInbox.failed");
    expect(b.queue.value).toHaveLength(1);
    expect(b.queueChanging.value).toEqual([]);
    expect(b.draft.value).toBe("");
  });

  it("comes back into the box when the answer to withdraw was lost but the session withdrew it", async () => {
    const b = bind();
    b.view.value = busy([queued()]);
    host.withdraw.mockRejectedValueOnce(new Error("network"));
    b.draft.value = "还有一句";
    await b.changeQueued(b.queue.value[0]!, "withdraw");
    expect(b.draft.value).toBe("还有一句");
    // The session's stream says what the lost answer would have.
    b.view.value = busy([queued({ status: "withdrawn", revision: 2 })]);
    await nextTick();
    expect(b.draft.value).toBe("还有一句\n先用占位图");
    expect(b.queue.value).toEqual([]);
  });

  it("comes back once, whether the stream or the answer says it first", async () => {
    const b = bind();
    b.view.value = busy([queued()]);
    let answer!: (reply: unknown) => void;
    host.withdraw.mockReturnValueOnce(new Promise(ok => { answer = ok; }));
    const withdrawing = b.changeQueued(b.queue.value[0]!, "withdraw");
    b.view.value = busy([queued({ status: "withdrawn", revision: 2 })]);
    await nextTick();
    expect(b.draft.value).toBe("先用占位图");
    answer({ accepted: true, item: queued({ status: "withdrawn", revision: 2 }) });
    await withdrawing;
    await nextTick();
    expect(b.draft.value).toBe("先用占位图");
  });

  it("puts back only what was withdrawn here, and nothing the session went on to deliver", async () => {
    const b = bind();
    const other = queued({ id: "inbox-other", text: "别人撤回的" });
    b.view.value = busy([queued(), other]);
    host.withdraw.mockRejectedValueOnce(new Error("network"));
    await b.changeQueued(b.queue.value.find(item => item.id === "inbox-test")!, "withdraw");
    // Ours reached the session after all; the other one was withdrawn elsewhere.
    b.view.value = busy([queued({ status: "delivered", revision: 3 }), { ...other, status: "withdrawn", revision: 2 }]);
    await nextTick();
    expect(b.draft.value).toBe("");
  });

  it("keeps the queue on screen while the session's stream reconnects", () => {
    const b = bind();
    b.view.value = busy([queued()]);
    expect(b.queue.value).toHaveLength(1);
    // Back from another tab, or the connection dropped: the view keeps the
    // conversation it showed and is not verified again yet.
    b.view.value = { ...busy([queued()]), verifiedSession: null, canDecide: false };
    expect(b.queue.value).toHaveLength(1);
  });

  it("shows a room's queue to a viewer, who changes nothing in it", async () => {
    const b = bind({ room: true, roomRole: "viewer" });
    b.view.value = busy([queued({ author: { id: "u-1", name: "李雷" } })]);
    expect(b.queue.value).toHaveLength(1);
    await b.changeQueued(b.queue.value[0]!, "withdraw");
    expect(host.withdraw).not.toHaveBeenCalled();
  });

  it("is only the queue of the session shown, and starts over in another session", async () => {
    const b = bind();
    b.view.value = { ...busy([queued()]), verifiedSession: "previous", shownSession: "previous" };
    expect(b.queue.value).toEqual([]);
    b.view.value = busy();
    host.send.mockResolvedValueOnce({ accepted: true, item: queued() });
    b.draft.value = "先用占位图";
    await b.send();
    expect(b.queue.value).toHaveLength(1);
    b.props.sessionId = "notes";
    await nextTick();
    b.view.value = { ...busy(), verifiedSession: "notes" };
    expect(b.queue.value).toEqual([]);
  });
});
