import { computed, effectScope, onScopeDispose, shallowRef, watch, type ComputedRef, type EffectScope } from "vue";
import type { RoomAgent } from "@/api/types";
import { buildExchanges, type Exchange } from "./exchanges";
import { buildTimeline } from "./timeline";
import { useTaskSessionStream } from "./useTaskSessionStream";

/** Another Agent of the room, followed through its own conversation. */
export interface RoomPeer {
  agentId: string;
  sessionId: string;
  /** Its name in the room ("<member>的Agent" for a member's own). */
  name: string;
  /** Whose own Agent it is; absent for one chosen when the room was made. */
  member?: string;
  stream: ReturnType<typeof useTaskSessionStream>;
  exchanges: ComputedRef<Exchange[]>;
  /** A run of it is going on now. */
  active: ComputedRef<boolean>;
}

/** One of a peer's exchanges, as an item of the room's timeline. */
export interface RoomPeerItem {
  kind: "peer";
  id: string;
  /** When the request arrived: where it sits among the room's lines. */
  ts: number;
  peer: RoomPeer;
  exchange: Exchange;
}

const peerKey = (a: RoomAgent) => `${a.agent_id}|${a.session_id}|${a.name}|${a.member ?? ""}`;

/**
 * useRoomPeers follows the room's other Agents, each through its own
 * conversation's read-only stream (useTaskSessionStream: a lite snapshot,
 * resumed after a break, let go while the tab is out of sight), so a room
 * page shows their work in full and live, the way the member who asked sees
 * it. One stream per other Agent, shared by all of its exchanges on the page.
 */
export function useRoomPeers(source: () => { visible: boolean; agents: readonly RoomAgent[]; pageAgentId: string }) {
  const peers = shallowRef<RoomPeer[]>([]);
  const followed = new Map<string, { scope: EffectScope; peer: RoomPeer }>();

  function follow(agent: RoomAgent): { scope: EffectScope; peer: RoomPeer } {
    const scope = effectScope(true);
    const peer = scope.run((): RoomPeer => {
      const stream = useTaskSessionStream(() => ({ agentId: agent.agent_id, sessionId: agent.session_id, visible: true, conversation: true }));
      const active = computed(() => !!stream.snapshot.value?.run.active);
      const exchanges = computed(() => {
        const value = stream.snapshot.value;
        if (!value) return [];
        const timeline = buildTimeline(value.messages, value.results, value.live, Object.fromEntries((value.bg_tasks ?? []).map((task) => [task.task_id, task])), value.answer_review);
        return buildExchanges(timeline, active.value);
      });
      return { agentId: agent.agent_id, sessionId: agent.session_id, name: agent.name, ...(agent.member ? { member: agent.member } : {}), stream, exchanges, active };
    })!;
    return { scope, peer };
  }

  watch(() => {
    const { visible, agents, pageAgentId } = source();
    return visible ? agents.filter((a) => a.agent_id !== pageAgentId && !!a.session_id) : [];
  }, (agents) => {
    const wanted = new Map(agents.map((a) => [peerKey(a), a]));
    for (const [key, entry] of followed) {
      if (!wanted.has(key)) {
        entry.scope.stop();
        followed.delete(key);
      }
    }
    for (const [key, agent] of wanted) if (!followed.has(key)) followed.set(key, follow(agent));
    peers.value = [...wanted.keys()].map((key) => followed.get(key)!.peer);
  }, { immediate: true, deep: true });

  onScopeDispose(() => {
    for (const entry of followed.values()) entry.scope.stop();
    followed.clear();
  });
  return peers;
}

/** roomPeerItems lists the peers' exchanges as timeline items, in no order. */
export function roomPeerItems(peers: readonly RoomPeer[]): RoomPeerItem[] {
  return peers.flatMap((peer) => peer.exchanges.value
    .filter((exchange) => !!exchange.user)
    .map((exchange): RoomPeerItem => ({ kind: "peer", id: `peer:${peer.sessionId}:${exchange.id}`, ts: exchange.startedAt ?? exchange.user?.ts ?? 0, peer, exchange })));
}
