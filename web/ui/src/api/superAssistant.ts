// The account's own assistant, "我的助理" (docs/super-agent-design.md): one
// conversation above all of the user's Agents. Its page is the chat page of
// a hidden Agent definition; these calls find it and read the work it handed
// to the user's Agents.
import { studioRequest } from "./platform";
import { studioPath } from "@/agent/studioContext";

export interface SuperWorkReport {
  status: "done" | "partial" | "blocked" | "needs_user";
  summary: string;
  at?: string;
}

export interface SuperWorkItem {
  id: string;
  title: string;
  agent_id: string;
  agent_name: string;
  worker_session_id: string;
  state: "open" | "done" | "dropped";
  /** An open item's conversation right now. */
  live?: "running" | "waiting";
  last_report?: SuperWorkReport;
  updated_at?: string;
}

export interface SuperStatus {
  /** Empty until the account first opens its assistant. */
  agent_id: string;
  session_id: string;
  /** Newest first. */
  items: SuperWorkItem[];
}

export const superAssistantApi = {
  ensure: () => studioRequest<{ agent_id: string; session_id: string }>("POST", "/api/me/assistant", {}),
  status: (signal?: AbortSignal) => studioRequest<SuperStatus>("GET", "/api/me/assistant", undefined, signal),
};

/** The assistant's page: its conversation on the plain chat surface (no
 *  per-Agent assistant mode, no editor). */
export function superAssistantPath(agentId: string, sessionId: string): string {
  return studioPath(agentId, sessionId);
}

/** Where a handed-off item runs: the user's own conversation with that Agent. */
export function superWorkPath(agentId: string, sessionId: string): string {
  return studioPath(agentId, sessionId, { managedChat: true });
}

/** The label of an item's state as the page shows it. */
export function superItemState(item: SuperWorkItem): "running" | "waiting" | "open" | "done" | "dropped" {
  if (item.state === "open") return item.live ?? "open";
  return item.state;
}
