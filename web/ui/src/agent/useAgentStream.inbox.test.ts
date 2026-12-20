import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { emptyLive, type InboxItem, type Snapshot } from "@/api/types";
import { useAgentStream } from "./useAgentStream";
import { buildTimeline } from "./timeline";
import { buildExchanges } from "./exchanges";

const item: InboxItem = { id: "i1", text: "补充要求", mode: "steer", status: "steering", revision: 2, created_at: 1, updated_at: 2 };
const snapshot = (inbox: InboxItem[] = []): Snapshot => ({ seq: 1, messages: [{ id: "u1", role: "user", content: [{ type: "text", text: "原任务" }] }], results: {}, live: { ...emptyLive(), active: true }, run: { active: true, run_id: "r1" }, policy: { mode: "standard" }, usage: { input: 0, output: 0 }, context_tokens: 0, inbox });
describe("follow-up stream and replay", () => {
  const streams: ReturnType<typeof useAgentStream>[] = [];
  const create = () => { const s = useAgentStream({ attachments: false }); streams.push(s); return s; };
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => { for (const s of streams.splice(0)) s.disconnect(); vi.clearAllTimers(); vi.useRealTimers(); });
  it("restores pending follow-ups and applies versioned receipts", () => {
    const s = create(); s.apply({ type: "snapshot", seq: 1, ts: 1, snapshot: snapshot([item]) });
    s.apply({ type: "inbox_updated", seq: 2, ts: 3, item: { ...item, status: "delivered", revision: 3 } });
    s.acceptInboxItem(item);
    expect(s.inbox.value).toHaveLength(1); expect(s.inbox.value[0].status).toBe("delivered");
    s.apply({ type: "snapshot", seq: 4, ts: 4, snapshot: snapshot() });
    expect(s.inbox.value).toEqual([]);
  });
  it("keeps the original task active after a delivered follow-up, including replay", () => {
    const s = create(); s.apply({ type: "snapshot", seq: 1, ts: 1, snapshot: snapshot([item]) });
    s.apply({ type: "user_message", seq: 2, ts: 2, message_id: "u2", text: item.text, inbox_id: item.id, steering: true, run_id: "r1" });
    expect(s.messages.value[1]).toMatchObject({ steering: true, inbox_id: "i1", run_id: "r1" });
    const project = () => buildExchanges(buildTimeline(s.messages.value, {}, s.live.value), true);
    expect(project()).toHaveLength(1); expect(project()[0].finished).toBe(false);
    const messages = s.messages.value;
    s.apply({ type: "snapshot", seq: 3, ts: 3, snapshot: { ...snapshot(), messages } });
    expect(project()[0].steering?.[0].text).toBe(item.text);
  });
});

/**
 * A question the page draws before the server has it (useSend) carries the
 * inbox id it is sent under. The server's copy says that id on user_message,
 * not the page's client id, so that is what retires the bubble; the copy keeps
 * the bubble's key and send time, which is how the turn stays one element and
 * its entrance plays once.
 */
describe("a question drawn before the server has it", () => {
  const streams: ReturnType<typeof useAgentStream>[] = [];
  const create = () => { const s = useAgentStream({ attachments: false }); streams.push(s); return s; };
  afterEach(() => { for (const s of streams.splice(0)) s.disconnect(); });
  const sentAt = 1_700_000_000_000;
  const bubble = { id: "inbox-1", role: "user" as const, content: [{ type: "text" as const, text: "再改一下" }], ts: sentAt, inbox_id: "inbox-1" };
  const idle = (): Snapshot => ({ ...snapshot(), live: emptyLive(), run: { active: false } });
  const queued = (status: InboxItem["status"], revision: number): InboxItem => ({ id: "inbox-1", text: "再改一下", mode: "queued", status, revision, created_at: 1, updated_at: 1 });

  it("is taken over by the user_message that says its inbox id", () => {
    const s = create(); s.apply({ type: "snapshot", seq: 1, ts: 1, snapshot: idle() });
    s.sendOptimistic(bubble);
    expect(s.pendingUser.value[0]).toMatchObject({ id: "inbox-1", origin: "person", local: { key: "inbox-1", sentAt, pending: true } });
    s.apply({ type: "run_start", seq: 2, ts: 2, run_id: "r2" });
    s.apply({ type: "user_message", seq: 3, ts: 3, message_id: "u2", text: "再改一下", inbox_id: "inbox-1", run_id: "r2" });
    expect(s.pendingUser.value).toEqual([]);
    expect(s.messages.value.map((m) => m.id)).toEqual(["u1", "u2"]);
    expect(s.messages.value[1].local).toEqual({ key: "inbox-1", sentAt });
    const user = buildTimeline(s.messages.value, {}, s.live.value).filter((entry) => entry.kind === "user");
    expect(user[1]).toMatchObject({ id: "u2", local: { key: "inbox-1", sentAt } });
  });

  it("is retired by a snapshot that already holds it, and the key survives later snapshots", () => {
    const s = create(); s.apply({ type: "snapshot", seq: 1, ts: 1, snapshot: idle() });
    s.sendOptimistic(bubble);
    const settled = [...idle().messages, { id: "u2", role: "user" as const, content: bubble.content, inbox_id: "inbox-1" }];
    s.apply({ type: "snapshot", seq: 5, ts: 5, snapshot: { ...idle(), messages: settled } });
    expect(s.pendingUser.value).toEqual([]);
    expect(s.messages.value[1]).toMatchObject({ id: "u2", local: { key: "inbox-1", sentAt } });
    s.apply({ type: "snapshot", seq: 6, ts: 6, snapshot: { ...idle(), messages: settled } });
    expect(s.messages.value[1].local).toEqual({ key: "inbox-1", sentAt });
  });

  it("does not hand the key to a message of the same id in another conversation", () => {
    const s = create(); s.apply({ type: "snapshot", seq: 1, ts: 1, snapshot: idle() }, { sessionId: "s1", replay: true });
    s.sendOptimistic(bubble);
    s.apply({ type: "user_message", seq: 2, ts: 2, message_id: "u2", text: "再改一下", inbox_id: "inbox-1" }, { sessionId: "s1", replay: false });
    expect(s.messages.value[1].local).toEqual({ key: "inbox-1", sentAt });
    // Message ids are counted per conversation: the next one has its own u2.
    const elsewhere = [...idle().messages, { id: "u2", role: "user" as const, content: [{ type: "text" as const, text: "别处的话" }] }];
    s.apply({ type: "snapshot", seq: 1, ts: 3, snapshot: { ...idle(), messages: elsewhere } }, { sessionId: "s2", replay: true });
    expect(s.messages.value[1].local).toBeUndefined();
  });

  it("leaves when the server puts the message back in the queue, not when it first queues it", () => {
    const s = create(); s.apply({ type: "snapshot", seq: 1, ts: 1, snapshot: idle() });
    s.sendOptimistic(bubble);
    s.apply({ type: "inbox_updated", seq: 2, ts: 2, item: queued("queued", 1) });
    s.apply({ type: "inbox_updated", seq: 3, ts: 3, item: queued("steering", 2) });
    expect(s.pendingUser.value).toHaveLength(1);
    // Starting it failed: the queue says so and offers to send it again.
    s.apply({ type: "inbox_updated", seq: 4, ts: 4, item: { ...queued("queued", 3), note: "执行已停止，消息需要点击发送。" } });
    expect(s.pendingUser.value).toEqual([]);
  });
});
