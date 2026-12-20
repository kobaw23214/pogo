import type { ComputedRef, InjectionKey } from "vue";

/**
 * How approval cards behave in the open conversation. A group conversation
 * provides it once from the conversation view; every GateCard below — the
 * approval bar's and the one inside the work log — reads it, instead of a
 * prop threaded through every timeline layer. Outside rooms nothing is
 * provided and cards behave as they always did.
 */
export interface RoomGatePolicy {
  /** Set when another member decides; names who. */
  waitingFor: string;
  /** Every call in a room is approved on its own. */
  noRemember: boolean;
}

export const ROOM_GATE_POLICY: InjectionKey<ComputedRef<RoomGatePolicy>> = Symbol("room-gate-policy");
