import { describe, expect, it } from "vitest";
import { canRecallRoomLine, canRecallRoomRequest, ROOM_RECALL_WINDOW_MS } from "./rooms";

const now = 1_800_000_000_000;

describe("taking a message back in a room", () => {
  it("allows ten minutes for one's own line", () => {
    expect(ROOM_RECALL_WINDOW_MS).toBe(10 * 60 * 1000);
    const line = { seq: 1, id: "r1", ts: now - 9 * 60 * 1000, kind: "chat" as const, author: { id: "u_a", name: "alice" }, text: "hi" };
    expect(canRecallRoomLine(line, "alice", now)).toBe(true);
    expect(canRecallRoomLine({ ...line, ts: now - 11 * 60 * 1000 }, "alice", now)).toBe(false);
    expect(canRecallRoomLine(line, "bob", now)).toBe(false);
  });

  it("allows one's own request to an Agent, within the window, while it is that Agent's newest", () => {
    const user = { author: { name: "alice" }, ts: now - 5 * 60 * 1000 };
    expect(canRecallRoomRequest(user, "alice", now, true)).toBe(true);
    expect(canRecallRoomRequest(user, "alice", now, false)).toBe(false);
    expect(canRecallRoomRequest(user, "bob", now, true)).toBe(false);
    expect(canRecallRoomRequest({ ...user, ts: now - 11 * 60 * 1000 }, "alice", now, true)).toBe(false);
    expect(canRecallRoomRequest({ author: null, ts: now }, "alice", now, true)).toBe(false);
  });
});
