import { describe, expect, it, vi } from "vitest";
import { effectScope, nextTick, reactive, ref } from "vue";
import { emptyLive, type RoomAgent, type Snapshot } from "@/api/types";

const host = vi.hoisted(() => ({ followed: [] as string[], stopped: [] as string[], snapshots: new Map<string, unknown>() }));
vi.mock("./useTaskSessionStream", async () => {
  const { onScopeDispose, ref: vueRef } = await import("vue");
  return {
    useTaskSessionStream(source: () => { sessionId: string; conversation?: boolean }) {
      const { sessionId, conversation } = source();
      host.followed.push(`${sessionId}${conversation ? ":conversation" : ""}`);
      onScopeDispose(() => host.stopped.push(sessionId));
      return { snapshot: vueRef(host.snapshots.get(sessionId) ?? null), fullContent: { resultClipped: () => false, thinkingClipped: () => false, complete: async () => {} } };
    },
  };
});
import { roomPeerItems, useRoomPeers } from "./roomPeers";
import { placeRoomLines } from "./rooms";

const agent = (id: string, member?: string): RoomAgent => ({ agent_id: id, name: member ? `${member}的Agent` : id, session_id: `s-${id}`, ...(member ? { member } : {}) });
const snapshot = (fields: Partial<Snapshot>): Snapshot => ({ seq: 1, messages: [], results: {}, live: emptyLive(), run: { active: false }, policy: { mode: "standard" }, usage: { input: 0, output: 0 }, context_tokens: 0, ...fields });

describe("following a room's other Agents", () => {
  it("opens one read-only conversation stream per other Agent, never the page's own, and lets go when the room is not shown", async () => {
    host.followed.length = 0; host.stopped.length = 0;
    const state = reactive({ visible: true, agents: [agent("mine", "alice"), agent("bobs", "bob"), agent("old")] as RoomAgent[] });
    const scope = effectScope();
    const peers = scope.run(() => useRoomPeers(() => ({ visible: state.visible, agents: state.agents, pageAgentId: "mine" })))!;
    expect(host.followed).toEqual(["s-bobs:conversation", "s-old:conversation"]);
    expect(peers.value.map((p) => [p.agentId, p.member ?? ""])).toEqual([["bobs", "bob"], ["old", ""]]);

    state.agents = state.agents.filter((a) => a.agent_id !== "old"); await nextTick();
    expect(host.stopped).toEqual(["s-old"]);
    expect(peers.value.map((p) => p.agentId)).toEqual(["bobs"]);

    state.visible = false; await nextTick();
    expect(host.stopped).toEqual(["s-old", "s-bobs"]);
    expect(peers.value).toEqual([]);
    scope.stop();
  });

  it("puts their exchanges among the page's own by when they began", () => {
    host.snapshots.set("s-bobs", snapshot({ messages: [
      { id: "u1", role: "user", ts: 2000, author: { name: "carol" }, content: [{ type: "text", text: "@bob的Agent 帮我看看" }] },
      { id: "m1", role: "assistant", ts: 2100, content: [{ type: "thinking", text: "想一想" }, { type: "text", text: "好的" }] },
    ] as Snapshot["messages"] }));
    const scope = effectScope();
    const peers = scope.run(() => useRoomPeers(() => ({ visible: true, agents: [agent("bobs", "bob")], pageAgentId: "mine" })))!;
    const items = roomPeerItems(peers.value);
    expect(items.map((i) => [i.kind, i.ts, i.exchange.user?.text])).toEqual([["peer", 2000, "@bob的Agent 帮我看看"]]);
    // The page's own exchanges began at 1000 and 3000: the peer's sits after the first.
    const chat = { kind: "chat", ts: 2500, id: "c1", seq: 1 };
    const placed = placeRoomLines([1000, 3000], [...items, chat].sort((a, b) => a.ts - b.ts), "mine");
    expect(placed.lead).toEqual([]);
    expect(placed.after[0]!.map((i) => i.id)).toEqual([items[0]!.id, "c1"]);
    expect(placed.after[1]).toEqual([]);
    scope.stop();
    host.snapshots.clear();
    void ref;
  });
});
