import { describe, expect, it } from "vitest";
import { emptyLive, type Message } from "@/api/types";
import { buildExchanges } from "./exchanges";
import { justSent, SENT_JUST_NOW_MS, turnKey } from "./sentHere";
import { buildTimeline } from "./timeline";

// The entrance of a question sent from this page (board 32: it rises from the
// box). The page draws the bubble first and the server's copy takes its place;
// the two must be one element with one entrance, timed from the send.
const sentAt = 1_700_000_000_000;
const before = [
  { id: "u1", role: "user", content: [{ type: "text", text: "你好" }], ts: sentAt - 60_000 },
  { id: "a1", role: "assistant", content: [{ type: "text", text: "你好！" }], ts: sentAt - 59_000 },
] satisfies Message[];
const bubble: Message = { id: "inbox-1", role: "user", content: [{ type: "text", text: "再改一下" }], ts: sentAt, inbox_id: "inbox-1", origin: "person", local: { key: "inbox-1", sentAt, pending: true } };
// The server's copy: its own id, its own clock, and the key and time it took over.
const copy: Message = { id: "u2", role: "user", content: [{ type: "text", text: "再改一下" }], ts: sentAt + 5_000, inbox_id: "inbox-1", local: { key: "inbox-1", sentAt } };
const last = (messages: Message[], running: boolean) => {
  const exchanges = buildExchanges(buildTimeline(messages, {}, emptyLive()), running);
  return { exchange: exchanges[exchanges.length - 1], index: exchanges.length - 1 };
};

describe("a question sent from this page", () => {
  it("is one turn from the bubble to the server's copy", () => {
    expect(turnKey(last([...before, bubble], false).exchange, "s1")).toBe(turnKey(last([...before, copy], true).exchange, "s1"));
    expect(turnKey(last(before, false).exchange, "s1")).toBe("s1:u1");
  });

  it("keeps its key while the conversation it opened gets its id", () => {
    // A first message is drawn on the new-conversation page, which shows no
    // conversation yet; the conversation's id comes with its first snapshot.
    expect(turnKey(last([bubble], false).exchange, null)).toBe(turnKey(last([copy], true).exchange, "s1"));
    // Every other turn belongs to the conversation it is in: ids like u1
    // repeat from one conversation to the next.
    expect(turnKey(last(before, false).exchange, null)).not.toBe(turnKey(last(before, false).exchange, "s1"));
  });

  it("rises as it is drawn, while its run has not started, and stays risen through the swap", () => {
    // Idle when drawn: the exchange before it is finished, and so is its own
    // until the run's message is in; it rises all the same.
    const drawn = last([...before, bubble], false);
    expect(drawn.exchange.finished).toBe(true);
    expect(justSent(drawn.exchange, drawn.index, drawn.index, sentAt + 16)).toBe(true);
    // The server's copy, whatever its own clock says, and whether the run is
    // under way or already over: the class is never taken off and put back on.
    for (const running of [false, true]) {
      const swapped = last([...before, copy], running);
      expect(justSent(swapped.exchange, swapped.index, swapped.index, sentAt + 700)).toBe(true);
    }
    const later = last([...before, copy], true);
    expect(justSent(later.exchange, later.index, later.index, sentAt + SENT_JUST_NOW_MS + 1)).toBe(false);
  });

  it("leaves the old rule for questions it did not send: the newest, running, sent just now", () => {
    const elsewhere: Message = { id: "u2", role: "user", content: [{ type: "text", text: "另一个标签页" }], ts: sentAt };
    const running = last([...before, elsewhere], true);
    expect(justSent(running.exchange, running.index, running.index, sentAt + 100)).toBe(true);
    const ended = last([...before, elsewhere], false);
    expect(justSent(ended.exchange, ended.index, ended.index, sentAt + 100)).toBe(false);
    const opened = last(before, false);
    expect(justSent(opened.exchange, opened.index, opened.index, sentAt)).toBe(false);
  });
});
