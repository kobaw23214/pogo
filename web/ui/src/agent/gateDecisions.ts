import { reactive } from "vue";

// What a person answered on a confirmation card, kept for the page's life so
// the step in the transcript can say so ("已允许").
//
// A refusal or a timeout is already in the transcript — it is the call's
// result. An allowed call leaves nothing behind: it simply runs. The event
// stream says who decided (gate_resolved), and this is where that is
// remembered. It is deliberately not history: after a reload the step reads
// like any other finished step, because the host does not record the answer
// with the call.

export type GateDecision = "allowed";

const decisions = reactive(new Map<string, GateDecision>());
const key = (sessionId: string, callId: string) => `${sessionId}\u0000${callId}`;

/** Note that the person allowed this call. Calls with no session or id are ignored. */
export function recordGateAllowed(sessionId: string | null | undefined, callId: string | null | undefined): void {
  if (sessionId && callId) decisions.set(key(sessionId, callId), "allowed");
}

export function gateDecision(sessionId: string | null | undefined, callId: string): GateDecision | undefined {
  return sessionId ? decisions.get(key(sessionId, callId)) : undefined;
}

/** A session that was cleared, rewound or deleted keeps no answers. */
export function forgetGateDecisions(sessionId: string): void {
  for (const existing of [...decisions.keys()]) if (existing.startsWith(`${sessionId}\u0000`)) decisions.delete(existing);
}
