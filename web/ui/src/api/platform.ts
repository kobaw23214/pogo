import { authHeaders, reportRefusal } from "./client";
import { getLocale, gt } from "@/i18n";
import { hostAPIError } from "./hostErrorCopy";
import type { AutoApprovalCheck, ConversationPolicyMode, GroupRule, PendingGate, PendingUserInput, PolicyMode, RuleGroup, RuleSpec, RuleTest, SavedRule, SessionHit, SessionInfo } from "./types";
import type {
  AgentDeletePreview,
  AgentTemplate,
  DeletingAgent,
  PlatformAgent,
  PlatformAgentInput,
  PlatformCapabilities,
  SkillSelection,
  SkillSelectionPlan,
  StarterGenerationInput,
  StarterGenerationResult,
} from "@/agent/platformTypes";
import { isStudioDestination } from "@/agent/studioRoutes";
import { confirmStudioNavigation } from "@/agent/studioNavigation";
export { isStudioPath, studioAgentId } from "@/agent/studioRoutes";

export async function studioRequest<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
  const response = await fetch(path, {
    method, credentials: "same-origin", cache: "no-store",
    // A redirect must never forward a deletion confirmation to another URL.
    redirect: method === "DELETE" && body !== undefined ? "error" : "follow",
    headers: { ...authHeaders(), "Accept-Language": getLocale(), ...(body === undefined ? {} : { "Content-Type": "application/json" }) },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal,
  });
  if (response.status === 204) return undefined as T;
  // A sign-in that stopped working is asked for again in place; see reportRefusal.
  if (response.status === 401) reportRefusal();
  const raw = await response.text();
  let data: unknown;
  try { data = raw ? JSON.parse(raw) : undefined; } catch { data = undefined; }
  if (!response.ok) {
    const failure = data as { error?: string | { message?: string; code?: string }; code?: string } | undefined;
    const message = typeof failure?.error === "string" ? failure.error : failure?.error?.message || raw || gt("apiErrors.requestFailed");
    throw Object.assign(hostAPIError(message), { status: response.status, code: failure?.code || (typeof failure?.error === "object" ? failure.error.code : undefined), details: data });
  }
  return data as T;
}

export type AssistantWorkState = "queued" | "running" | "waiting_human" | "idle" | "done" | "dropped";

export interface AssistantWorkReport {
  status: "done" | "partial" | "blocked" | "needs_user";
  summary: string;
  artifacts?: string[];
  /** Host-verified reports relative to this worker's own working directory. */
  html_previews?: { path: string; title?: string }[];
  next_steps?: string[];
  /** Suggested next steps from reports written by older versions. */
  open_questions?: string[];
  synthesized?: boolean;
  run_id?: string;
  at: string;
}

export interface AssistantQueuedFollowup {
  id: string;
  kind: "addition" | "revision" | "retraction" | "question" | string;
  message: string;
  at: string;
}

export interface AssistantWorkflowAction {
  kind: "review_trial" | "confirm_step";
  workflow_id: string;
  run_id: string;
  turn_id: string;
  name: string;
  step_id?: string;
}

export interface AssistantWorkItem {
  workflow_actions?: AssistantWorkflowAction[];
  id: string;
  title: string;
  state: AssistantWorkState;
  worker_session_id: string;
  /** The Worker's calls in flight, by name and (short) arguments: the step it is on. */
  doing?: { name: string; args?: unknown }[];
  /** Runs in one of the user's earlier sessions rather than a new one. */
  adopted?: boolean;
  /** How many references the user attached went with the brief. */
  references?: number;
  brief?: { objective: string; success_criteria?: string; context?: string; constraints?: string };
  pending_gates: number;
  /** What the Worker waits on the user for, mirrored into the assistant window. */
  gates?: PendingGate[];
  questions?: PendingUserInput[];
  background_jobs?: number;
  followups?: number;
  runs?: number;
  last_report?: AssistantWorkReport | null;
  /** The item's replies, oldest first (at most ten, summaries clipped). */
  reports?: AssistantWorkReport[];
  /** Who follows the item's conversation; absent when it is not in memory. */
  driver?: "assistant" | "user";
  /** The assistant's follow-ups waiting there for the user. */
  queued_followups?: AssistantQueuedFollowup[];
  /** "unconfirmed" while the item's conversation stands stopped at a step
   * that waited for confirmation when the server stopped (it reads idle). */
  end_reason?: "unconfirmed";
  created_at: string;
  updated_at: string;
}

/** Finished items moved out of the ledger: how many, and the latest
 * activity among them (unix ms), so the window knows which stretch of the
 * assistant conversation needs them. */
export interface AssistantArchiveInfo {
  count: number;
  through?: number;
}

export interface AssistantStatus {
  router_session_id: string;
  work_items: AssistantWorkItem[];
  archive?: AssistantArchiveInfo;
  /** The approval mode a new conversation of the Agent starts from for this
   * user: the one they last chose (web/approval.go). */
  approval_mode?: string;
  /** Where this user last chose to work with the Agent, "" when they never
   * chose: the page opens there when its address names no conversation. */
  view?: "assistant" | "session" | "";
}

export interface AssistantArchiveQuery {
  ids?: string[];
  /** Last touched at or after (unix ms). */
  since?: number;
  /** Last touched before (unix ms). */
  until?: number;
}

/** Something in a session the assistant handed work to that waits on the user. */
export interface AssistantAttentionItem {
  agent_id: string;
  agent_name: string;
  work_id: string;
  title: string;
  worker_session_id: string;
  /** unconfirmed: stopped at a step that waited for confirmation when the server stopped. */
  reason: "approval" | "question" | "workflow" | "unconfirmed" | "needs_user" | "blocked";
  workflow_actions?: AssistantWorkflowAction[];
  gate_ids?: string[];
  question_ids?: string[];
  run_id?: string;
  detail?: string;
  since?: string;
}

export const platformApi = {
  // The viewer's own Agents. can_manage: may create and manage its own
  // (every account); admin: holds the operator grant.
  // deleting: the viewer's Agents still being deleted (agent_purge.go).
  list: () => studioRequest<{ agents: PlatformAgent[]; can_manage: boolean; admin?: boolean; deleting?: DeletingAgent[] }>("GET", "/api/manage/agents"),
  // Catalog metadata for the editor's capability pickers. No credentials or
  // server config bodies ride in this response, only ids/labels/counts.
  capabilities: () => studioRequest<PlatformCapabilities>("GET", "/api/manage/capabilities"),
  skillSelection: (selection: SkillSelection) => studioRequest<SkillSelectionPlan>("POST", "/api/manage/skill-selection", selection),
  // The creation dialog's starting points — server-owned so they are workspace
  // furniture every admin sees and curates together.
  templates: {
    list: () => studioRequest<{ templates: AgentTemplate[] }>("GET", "/api/manage/templates"),
    create: (input: Omit<AgentTemplate, "id">) => studioRequest<AgentTemplate>("POST", "/api/manage/templates", input),
    remove: (id: string) => studioRequest<void>("DELETE", `/api/manage/templates/${encodeURIComponent(id)}`),
  },
  create: (input: PlatformAgentInput) => studioRequest<PlatformAgent>("POST", "/api/manage/agents", input),
  generateStarters: (input: StarterGenerationInput, signal?: AbortSignal) =>
    studioRequest<StarterGenerationResult>("POST", "/api/manage/agents/generate-starters", input, signal),
  update: (id: string, input: PlatformAgentInput, revision: number) => studioRequest<PlatformAgent>("PATCH", `/api/manage/agents/${encodeURIComponent(id)}`, { ...input, revision }),
  // Deletes the Agent with everything it had, every account's. Undefined
  // when it is done; { state: "deleting" } when it goes on after the answer.
  remove: (id: string, credential: string) => studioRequest<void | { id: string; state: "deleting" }>("DELETE", `/api/manage/agents/${encodeURIComponent(id)}`, { credential }),
  deletePreview: (id: string) => studioRequest<AgentDeletePreview>("GET", `/api/manage/agents/${encodeURIComponent(id)}/delete-preview`),
  agent: (id: string) => studioRequest<PlatformAgent>("GET", `/api/apps/${encodeURIComponent(id)}`),
  // Keep workspace discovery scoped to the Agent's own conversation endpoint.
  sessions: (id: string, signal?: AbortSignal) => studioRequest<{ sessions: SessionInfo[]; cwd?: string }>("GET", `/api/apps/${encodeURIComponent(id)}/sessions`, undefined, signal),
  // What was said in the caller's own conversations with this Agent (no one
  // else's, no other Agent's), best match first; each hit quotes its matches.
  sessionSearch: (id: string, q: string, limit = 50) =>
    studioRequest<{ hits: SessionHit[]; q: string }>("GET", `/api/apps/${encodeURIComponent(id)}/sessions/search?q=${encodeURIComponent(q)}&limit=${limit}`),
  // Creates a real Pogo session bound to this Agent's instructions. workspace
  // is a server-root-relative directory; omit it for the server default. model
  // is one of the Agent's allowed models, chosen on the empty draft
  // (walkthrough 8); omit it for the Agent's default. The server refuses any
  // other, as it refuses a switch to one.
  createSession: (id: string, options?: { workspace?: string; approvalMode?: ConversationPolicyMode; model?: string }) =>
    studioRequest<{ id: string; agent_id: string; revision: number; model: string }>(
      "POST",
      `/api/apps/${encodeURIComponent(id)}/sessions`,
      {
        ...(options?.workspace ? { workspace: options.workspace } : {}),
        ...(options?.approvalMode ? { approval_mode: options.approvalMode } : {}),
        ...(options?.model ? { model: options.model } : {}),
      },
    ),
  cancel: (id: string, sid: string) => studioRequest<{ cancelled: boolean }>("POST", `/api/apps/${encodeURIComponent(id)}/sessions/${encodeURIComponent(sid)}/cancel`, {}),
  // Assistant mode: one Router conversation per user and Agent, plus the work
  // items it delegates to Worker conversations. POST creates the Router on
  // first use; GET never creates anything.
  assistant: {
    status: (id: string, signal?: AbortSignal) => studioRequest<AssistantStatus>("GET", `/api/apps/${encodeURIComponent(id)}/assistant`, undefined, signal),
    ensure: (id: string) => studioRequest<{ router_session_id: string; agent_id: string }>("POST", `/api/apps/${encodeURIComponent(id)}/assistant`, {}),
    /** Remember the mode picked on a draft as the Agent's default for this user (web/approval.go). */
    rememberApprovalMode: (id: string, mode: PolicyMode) =>
      studioRequest<{ approval_mode: PolicyMode }>("PUT", `/api/apps/${encodeURIComponent(id)}/assistant/approval-mode`, { mode }),
    /** Remember which of the two the user switched to, for the next visit on any device (web/approval.go). */
    rememberView: (id: string, view: "assistant" | "session") =>
      studioRequest<{ view: string }>("PUT", `/api/apps/${encodeURIComponent(id)}/assistant/view`, { view }),
    /**
     * This account's saved rules for the Agent, each kind in the order they
     * were saved (web/policy_rules.go): `rules` the allow rules, `ask` and
     * `deny` the other two (absent from a server older than them).
     * `auto_checks` lists the adjustable default checks for Never ask.
     */
    approvalRules: (id: string, signal?: AbortSignal) =>
      studioRequest<{ groups?: RuleGroup[]; rules: SavedRule[]; ask?: SavedRule[]; deny?: SavedRule[]; auto_checks?: AutoApprovalCheck[]; allow_all_commands?: boolean; limits?: { groups: number; group_rules: number; saved_rules: number } }>("GET", `/api/apps/${encodeURIComponent(id)}/assistant/approval-rules`, undefined, signal),
    setAllowAllCommands: (id: string, enabled: boolean) =>
      studioRequest<{ enabled: boolean }>("PUT", `/api/apps/${encodeURIComponent(id)}/assistant/approval-rules/allow-all-commands`, { enabled }),
    /** Makes a rule group with a name and an effect (web/rule_groups.go). */
    createRuleGroup: (id: string, name: string, effect: "deny" | "ask" | "allow") =>
      studioRequest<RuleGroup>("POST", `/api/apps/${encodeURIComponent(id)}/assistant/approval-rules/groups`, { name, effect }),
    /** Renames a group or switches it; a preset only switches. Answers with the group as it is then. */
    updateRuleGroup: (id: string, groupId: string, change: { name?: string; enabled?: boolean }) =>
      studioRequest<RuleGroup>("PATCH", `/api/apps/${encodeURIComponent(id)}/assistant/approval-rules/groups/${encodeURIComponent(groupId)}`, change),
    deleteRuleGroup: (id: string, groupId: string) =>
      studioRequest<{ deleted: boolean }>("DELETE", `/api/apps/${encodeURIComponent(id)}/assistant/approval-rules/groups/${encodeURIComponent(groupId)}`),
    /** Adds a regex rule to a group, or answers with the one already there with that pattern. */
    addGroupRule: (id: string, groupId: string, pattern: string, note: string) =>
      studioRequest<GroupRule>("POST", `/api/apps/${encodeURIComponent(id)}/assistant/approval-rules/groups/${encodeURIComponent(groupId)}/rules`, { pattern, note }),
    /** Tries a command against the groups; with a group, also how it reads it, and a pattern being written. Saves nothing. */
    testRules: (id: string, input: { command: string; group?: string; pattern?: string }, signal?: AbortSignal) =>
      studioRequest<RuleTest>("POST", `/api/apps/${encodeURIComponent(id)}/assistant/approval-rules/test`, input, signal),
    setAutoApprovalCheck: (id: string, checkId: AutoApprovalCheck["id"], enabled: boolean) =>
      studioRequest<AutoApprovalCheck>("PUT", `/api/apps/${encodeURIComponent(id)}/assistant/approval-rules/auto/${encodeURIComponent(checkId)}`, { enabled }),
    /**
     * Saves a rule, or answers with the one already saved in that shape. A
     * refusal the page words itself carries a code: rule_secret,
     * rule_banned, rule_danger, rule_too_many.
     */
    addApprovalRule: (id: string, rule: RuleSpec) =>
      studioRequest<SavedRule>("POST", `/api/apps/${encodeURIComponent(id)}/assistant/approval-rules`, rule),
    deleteApprovalRule: (id: string, ruleId: string) =>
      studioRequest<{ deleted: boolean }>("DELETE", `/api/apps/${encodeURIComponent(id)}/assistant/approval-rules/${encodeURIComponent(ruleId)}`),
    /** Archived work items, newest first: by id, or last touched in a window. */
    archive: (id: string, query: AssistantArchiveQuery, signal?: AbortSignal) => {
      const params = new URLSearchParams();
      if (query.ids?.length) params.set("ids", query.ids.join(","));
      if (query.since !== undefined) params.set("since", String(Math.max(0, Math.floor(query.since))));
      if (query.until !== undefined) params.set("until", String(Math.max(0, Math.floor(query.until))));
      const qs = params.toString();
      return studioRequest<{ work_items: AssistantWorkItem[]; more: boolean }>("GET", `/api/apps/${encodeURIComponent(id)}/assistant/archive${qs ? `?${qs}` : ""}`, undefined, signal);
    },
    /** What waits on the user across their assistants. */
    attention: (signal?: AbortSignal) => studioRequest<{ items: AssistantAttentionItem[] }>("GET", "/api/assistant/attention", undefined, signal),
    /** The user's choice in a work item's conversation: deliver or discard a
     * follow-up waiting there, or hand the conversation back. */
    work: (id: string, workId: string, body: { action: "deliver" | "discard"; id: string } | { action: "hand_back" }) =>
      studioRequest<{ work_item: AssistantWorkItem }>("POST", `/api/apps/${encodeURIComponent(id)}/assistant/work/${encodeURIComponent(workId)}`, body),
  },

};

let navigationPending = false;
export async function navigateStudio(path: string): Promise<void> {
  // Only app-local destinations; credentials stay in the existing auth layer.
  if (!isStudioDestination(path) || navigationPending) return;
  if (`${location.pathname}${location.search}` === path) return;
  navigationPending = true;
  try {
    if (!(await confirmStudioNavigation())) return;
    history.pushState(null, "", path);
    window.dispatchEvent(new Event("pogo:studio-navigation"));
  } finally { navigationPending = false; }
}
