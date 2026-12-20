import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ref } from "vue";
import { createInboxDraftLedger } from "@/agent/conversationInbox";
import { reviewActionsKey } from "@/agent/reviewComments";
import { buildTimeline } from "@/agent/timeline";
import { useAgentStream } from "@/agent/useAgentStream";
import type { AgentEvent, InboxItem } from "@/api/types";

const host = vi.hoisted(() => ({ inboxSend: vi.fn(), provided: new Map<unknown, unknown>() }));
vi.mock("@/api/client", () => ({ api: { inboxSend: host.inboxSend } }));
// useReview hands its actions down with provide(); the test takes them from there.
vi.mock("vue", async (original) => ({ ...await original<typeof import("vue")>(), provide: (key: unknown, value: unknown) => host.provided.set(key, value) }));
import { useReview } from "./useReview";

/**
 * Comments on the changes and a review finding's "修这一条" go into the
 * conversation as the person's message, through the inbox like typed words.
 * Like typed words they are in the conversation the moment they are sent: on a
 * slow network they used to appear only when the server's copy came.
 */
const words = "请修这一条评审意见：空列表时会除以零";
const item = (status: InboxItem["status"], revision: number): InboxItem =>
  ({ id: "inbox-r", text: words, mode: "queued", status, revision, created_at: 1, updated_at: 1 });
const ev = (partial: Partial<AgentEvent> & Pick<AgentEvent, "type">): AgentEvent => ({ seq: 0, ts: Date.now(), ...partial });
function deferred<T>() {
  let resolve!: (value: T) => void, reject!: (err: unknown) => void;
  const promise = new Promise<T>((ok, fail) => { resolve = ok; reject = fail; });
  return { promise, resolve, reject };
}
const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

const streams: ReturnType<typeof useAgentStream>[] = [];
afterEach(() => { for (const stream of streams.splice(0)) stream.disconnect(); });
beforeEach(() => { host.inboxSend.mockReset(); host.provided.clear(); });

function mount(options: { busy?: boolean } = {}) {
  const stream = useAgentStream({ attachments: false });
  streams.push(stream);
  if (options.busy) stream.apply(ev({ type: "run_start", run_id: "r0" }));
  const showFlash = vi.fn();
  useReview({
    current: ref("s1"), stream, showFlash, t: (key: string) => key, canUse: () => true,
    inboxDrafts: createInboxDraftLedger(() => "inbox-r"), stickToBottom: ref(false),
    currentRoomBrief: ref(null), loadSessions: vi.fn(),
  } as unknown as Parameters<typeof useReview>[0]);
  const { submit } = host.provided.get(reviewActionsKey) as { submit: (sid: string, text: string) => Promise<boolean> };
  const asked = () => buildTimeline([...stream.messages.value, ...stream.pendingUser.value], stream.results.value, stream.live.value)
    .flatMap((entry) => (entry.kind === "user" ? [entry] : []));
  return { stream, submit, showFlash, asked };
}

describe("review comments sent to an idle conversation", () => {
  it("are in the conversation before the server answers, and the server's copy takes their place", async () => {
    const page = mount();
    const answer = deferred<{ accepted: boolean; item: InboxItem }>();
    host.inboxSend.mockReturnValue(answer.promise);
    const sent = page.submit("s1", words);
    await settle();
    expect(host.inboxSend).toHaveBeenCalledWith("s1", "inbox-r", words, "queued");
    expect(page.asked().map((user) => user.text)).toEqual([words]);

    answer.resolve({ accepted: true, item: item("steering", 2) });
    expect(await sent).toBe(true);
    page.stream.apply(ev({ type: "user_message", message_id: "u2", inbox_id: "inbox-r", text: words }));
    expect(page.asked().map((user) => [user.id, user.local?.key])).toEqual([["u2", "inbox-r"]]);
    expect(page.stream.pendingUser.value).toEqual([]);
  });

  it("leave the conversation when the server refused them, and when it only queued them", async () => {
    const refused = mount();
    host.inboxSend.mockRejectedValueOnce(new Error("offline"));
    expect(await refused.submit("s1", words)).toBe(false);
    expect(refused.asked()).toEqual([]);
    expect(refused.showFlash).toHaveBeenCalledWith("review.sendFailed", "error");

    const queued = mount();
    host.inboxSend.mockResolvedValueOnce({ accepted: true, item: item("queued", 1) });
    expect(await queued.submit("s1", words)).toBe(true);
    expect(queued.asked()).toEqual([]);
    expect(queued.stream.inbox.value.map((entry) => entry.id)).toEqual(["inbox-r"]);
  });

  it("are not drawn while a run is going: they wait in the queue", async () => {
    const page = mount({ busy: true });
    const answer = deferred<{ accepted: boolean; item: InboxItem }>();
    host.inboxSend.mockReturnValue(answer.promise);
    const sent = page.submit("s1", words);
    await settle();
    expect(page.asked()).toEqual([]);
    answer.resolve({ accepted: true, item: item("queued", 1) });
    await sent;
    expect(page.asked()).toEqual([]);
  });

  it("are not drawn in a conversation other than the one they are for", async () => {
    const page = mount();
    host.inboxSend.mockResolvedValueOnce({ accepted: true, item: item("steering", 2) });
    expect(await page.submit("s2", words)).toBe(true);
    expect(page.asked()).toEqual([]);
  });
});
