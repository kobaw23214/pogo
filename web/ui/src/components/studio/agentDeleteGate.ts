/**
 * What the delete dialog's count says (AgentDeleteSummary): counted, or the
 * count failed, which does not stop a delete; a Web service in the middle of
 * something; the Web services' store unreadable; any services.
 */
export interface AgentDeleteCount {
  ready: boolean;
  blocked: boolean;
  unreachable: boolean;
  services: boolean;
}

/**
 * Whether the dialog's "删除" can be pressed, and which sentence says why
 * not: a Web service in the middle of something (agentDelete.blocked), or
 * their store unreadable (agentDelete.unreachable). The server refuses
 * either (web/agent_purge.go handleStudioDelete); a busy service is said
 * first.
 */
export function agentDeleteGate(count: AgentDeleteCount, deleting: boolean, hasDeleteKey: boolean): { disabled: boolean; reason: "" | "blocked" | "unreachable" } {
  const reason = count.blocked ? "blocked" : count.unreachable ? "unreachable" : "";
  return { disabled: deleting || !count.ready || reason !== "" || !hasDeleteKey, reason };
}
