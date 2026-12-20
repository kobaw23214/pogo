import { mcpEventRequest } from "./client";
import type { AgentWorkflowInput, AgentWorkflowStartMode } from "./agentWorkflows";

export interface EventGrant {
  id: string;
  source_name: string;
  identity_mode: string;
  username: string;
  source_disabled?: boolean;
  replay?: { at: number; retention: string };
}
export interface EventType {
  name: string;
  description?: string;
  delivery: string[];
  inputSchema: Record<string, unknown>;
  payloadSchema: Record<string, unknown>;
}
export interface EventBinding {
  id: string;
  grant_id: string;
  event_name: string;
  arguments: Record<string, unknown>;
  arguments_text: string;
  mapping: Record<string, string>;
  version_id: string;
  enabled: boolean;
  state: string;
  last_reason?: string;
  /** What exactly failed, for the state the card shows. */
  last_detail?: string;
  blocked_event_id?: string;
  revision: number;
  last_checkpoint_at?: number;
}
export interface EventHistory {
  id: number;
  kind: string;
  at: number;
  event_id?: string;
  run_id?: string;
  run_status?: string;
  reason?: string;
  duplicates?: number;
  actor?: string;
  attempts?: number;
  first_at?: number;
  last_at?: number;
  closed_at?: number;
  detail?: string;
}
export interface EventTarget {
  start_mode?: AgentWorkflowStartMode;
  version_id: string;
  inputs: AgentWorkflowInput[] | null;
  tool_approval_mode?: string;
}
export interface EventSettings {
  enabled: boolean;
  multi_account: boolean;
  source_bindings: Record<string, number>;
  grants: EventGrant[];
  history?: { at: number; kind: string; actor: string; source?: string; account?: string }[];
}
const root = "/api/me/mcp-events";
const admin = "/api/mcp/events";
const enc = encodeURIComponent;
type Form = Record<string, unknown>;
export const mcpEvents = {
  settings: () => mcpEventRequest<EventSettings>("GET", admin + "/settings"),
  switch: (enabled: boolean) => mcpEventRequest<EventSettings>("PUT", admin + "/settings", { enabled }),
  grant: (username: string, source_name: string, identity_mode: string) =>
    mcpEventRequest<EventGrant>("POST", admin + "/grants", { username, source_name, identity_mode }),
  recordReplay: (id: string, retention: string) =>
    mcpEventRequest("PUT", admin + "/grants/" + enc(id) + "/replay", { retention }),
  revoke: (id: string) => mcpEventRequest("DELETE", admin + "/grants/" + enc(id)),
  sources: () => mcpEventRequest<{ enabled: boolean; sources: EventGrant[] }>("GET", root + "/sources"),
  types: (id: string) =>
    mcpEventRequest<{ types: EventType[] }>("GET", root + "/sources/" + enc(id) + "/types"),
  target: (agent_id: string, workflow_id: string) =>
    mcpEventRequest<EventTarget>("GET", root + "/target?" + new URLSearchParams({ agent_id, workflow_id })),
  list: (agent_id: string, workflow_id: string) =>
    mcpEventRequest<{ subscriptions: EventBinding[] }>(
      "GET",
      root + "/subscriptions?" + new URLSearchParams({ agent_id, workflow_id }),
    ),
  save: (id: string, form: Form) =>
    mcpEventRequest<EventBinding>(
      id ? "PUT" : "POST",
      root + "/subscriptions" + (id ? "/" + enc(id) : ""),
      form,
    ),
  preview: (form: Form) =>
    mcpEventRequest<{ inputs: Record<string, string> }>("POST", root + "/preview", form),
  control: (row: EventBinding, action: "enable" | "resume" | "pause" | "archive") =>
    mcpEventRequest<EventBinding>("POST", root + "/subscriptions/" + enc(row.id) + "/" + action, {
      expected_revision: row.revision,
    }),
  skip: (row: EventBinding, eventId: string, reason: string) =>
    mcpEventRequest<EventBinding>("POST", root + "/subscriptions/" + enc(row.id) + "/skip", {
      expected_revision: row.revision, event_id: eventId, reason,
    }),
  history: (id: string, before?: number) =>
    mcpEventRequest<{ history: EventHistory[] }>(
      "GET",
      root + "/subscriptions/" + enc(id) + "/history" + (before ? "?before=" + before : ""),
    ),
};

/** Event endpoints expose a stable code and an optional configured workflow input key. */
export function mcpEventErrorMessage(issue: unknown, t: (key: string) => string): string {
  const problem = issue as { code?: string; status?: number; details?: { field?: string } } | null;
  const codes = ["arguments", "payload", "mapping", "version", "rebind", "unavailable", "forbidden", "conflict", "invalid", "network"];
  const code = problem?.code?.replace(/^mcp_event_/, "");
  const fallback = problem?.status === 409 ? "conflict" : problem?.status === 403 ? "forbidden"
    : problem?.status === 404 ? "unavailable" : problem?.status === 400 || issue instanceof SyntaxError ? "invalid" : "network";
  const key = code && codes.includes(code) ? code : fallback;
  return t("mcpEvents.errors." + key) + (problem?.details?.field ? " · " + problem.details.field : "");
}
