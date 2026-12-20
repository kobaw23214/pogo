import type { InputLayout, MessageInputPart } from "@/api/types";

/** Agent Studio's product contract. Runtime credentials never enter this shape. */
export interface PlatformAgent {
  id: string;
  name: string;
  description: string;
  instructions: string;
  /** Default model; the conversation can switch among `models`. */
  model: string;
  /** Selected models (default first when the server sends an order). */
  models?: string[];
  /** The backup model (one of `models`, not the default): a run stopped at a
   *  provider's usage limit switches to it and goes on at once. Empty or
   *  absent: none. */
  fallback_model?: string;
  /** Explicit Skill IDs; omitted means a legacy Agent inherits all. */
  skills?: string[];
  /** Explicit MCP server IDs (config keys); omitted means inherit all. */
  mcp_servers?: string[];
  /** Explicit native tool names; omitted means the full built-in set.
   *  The protected core (read/ls/find/grep/todo/subagent) stays regardless. */
  tools?: string[];
  /** Trusted embedded Skill groups whose native tools follow the Skill choice. */
  skill_tool_bindings?: string[];
  color: string;
  icon: string;
  category: string;
  starters: StarterEntry[];
  status: "ready" | "draft";
  revision: number;
  created_at: string;
  updated_at: string;
  /** Only from GET /api/apps/{id}: the viewer owns this Agent and may edit it
   *  (its starter cards in the chat page). Others reach a published Agent
   *  through its link or a room, without its instructions. */
  can_edit?: boolean;
  /** Only from GET /api/apps/{id}: this is an account's own assistant ("我的助理",
   *  docs/super-agent-design.md), whose page is its one conversation; in a
   *  room it is a member's own Agent. super_mine: the viewer's own. */
  super?: boolean;
  super_mine?: boolean;
  /** Bound Session count; the field name is retained for wire compatibility. */
  conversation_count: number;
  /** User-role messages across those Sessions. */
  user_message_count?: number;
  /** Latest activity among Sessions that contain a user message. */
  last_conversation_at?: string;
  /** The Session that activity was in: what the card's "last used" opens. */
  last_conversation_id?: string;
}

/** An Agent of the viewer's that is being deleted (GET /api/manage/agents →
 *  deleting). running: the server is at it now; otherwise it stopped, and
 *  error says where and why — asking again goes on with it. */
export interface DeletingAgent {
  id: string;
  name: string;
  color?: string;
  icon?: string;
  started_at: string;
  updated_at: string;
  running: boolean;
  step?: string;
  done: number;
  steps: number;
  error?: string;
}

/** What deleting an Agent deletes, every account's, for the delete dialog
 *  (GET /api/manage/agents/{id}/delete-preview). Other accounts' things are
 *  counted, not named. */
export interface AgentDeletePreview {
  sessions_mine: number;
  sessions_others: number;
  accounts_others: number;
  workflows: number;
  schedules: number;
  sentinels: number;
  web_services: { id: string; name: string; busy?: boolean }[];
  web_services_others: number;
  rooms_dissolved: number;
  rooms_left: number;
  rooms: { title: string; dissolve: boolean }[];
  folder_bytes: number;
  folder_files: number;
  folder_partial?: boolean;
  /** Why it cannot be deleted right now: a Web service in the middle of
   *  something (web_service_busy), or the Web services' records cannot be
   *  read, which an administrator has to mend (web_service_unreachable). */
  blocked?: "web_service_busy" | "web_service_unreachable" | string;
  deleting?: DeletingAgent;
}

export interface PlatformAgentInput {
  name: string;
  description: string;
  instructions: string;
  model: string;
  models?: string[];
  /** Left out, the saved one stays (while it is still one of the models); "" removes it. */
  fallback_model?: string;
  skills?: string[];
  mcp_servers?: string[];
  tools?: string[];
  skill_tool_bindings?: string[];
  color: string;
  icon: string;
  category: string;
  starters: StarterEntry[];
  status: "ready" | "draft";
}

export interface PlatformModel {
  id: string;
  provider: string;
  available: boolean;
  /** The installation's stand-in: listed, not connected to anything. */
  placeholder?: boolean;
  /** The workspace's default model. */
  isDefault?: boolean;
}

/** Generate opening cards from an unsaved editor draft. This never saves an Agent. */
export interface StarterGenerationInput {
  /** Existing Agent identity when previewing an edited definition. */
  agent_id?: string;
  name: string;
  description: string;
  instructions: string;
  model: string;
  models: string[];
  skills: string[];
  mcp_servers: string[];
  tools: string[];
  skill_tool_bindings?: string[];
  count: number;
  existing_starters?: StarterEntry[];
}

export interface StarterGenerationResult {
  starters: StarterEntry[];
  model: string;
}

/** One admin-visible Skill. `id` is the opaque Skill ID, not the file path. */
/** One opening question, in either wire shape: a plain string (the original
 *  contract) or a card object — title, corner label, full prompt and an icon
 *  name — rendered as a chat-homepage card by StarterCards. */
export type StarterEntry = string | {
  title?: string;
  label?: string;
  prompt: string;
  icon?: string;
  parts?: MessageInputPart[];
  input_layout?: InputLayout;
};

export interface PlatformSkill {
  id: string;
  name: string;
  description: string;
  hidden: boolean;
  tool_count: number;
  /** browser-task skill (browser-use): invoking it arms the browser gate.
   *  Drives the "增强内置" badge — it grants no tools of its own, it wakes
   *  the built-in browser one. */
  browser_task?: boolean;
  /** Embedded source identity. Whether its checkbox is required is separate. */
  builtin?: boolean;
  /** Required system guide. False makes an embedded capability selectable. */
  builtin_required?: boolean;
  /** Host-issued native grants controlled by this embedded Skill. */
  native_tools?: string[];
  /** Retained old grants; selecting this Skill replaces, never grants, these names. */
  legacy_native_tools?: string[];
  source?: string;
  package?: PackageRef;
  package_name?: string;
  skill_id?: string;
  removable?: boolean;
  runtime_count?: number;
  asset_count?: number;
  package_size_bytes?: number;
  installed_at?: string;
  state?: 'available' | 'needs_configuration' | 'revoked' | 'unavailable';
  issues?: SkillIssue[];
  required_capabilities?: SkillContractRef[];
}

/** One admin-visible MCP server. `id` is the mcp.json config key. */
export interface PlatformMcpServer {
  id: string;
  name: string;
  transport: string;
  enabled: boolean;
  status: string;
  tool_count: number;
}

/** GET /api/manage/capabilities — catalog metadata only, never credentials
    or server config bodies. */
export interface PlatformCapabilities {
  skills: PlatformSkill[];
  mcp_servers: PlatformMcpServer[];
  /** The native tool catalog (from /api/tools' builtin section): the Agent
   *  editor's built-in column. Optional only because older servers lack it. */
  builtin_tools?: BuiltinToolInfo[];
  runtime_tools?: RuntimeTool[];
  skill_execution_configured?: boolean;
}

/** One native built-in tool, as /api/tools' builtin section serves it. */
export interface BuiltinToolInfo {
  name: string;
  description: string;
  read_only?: boolean;
  protected?: boolean;
  /** Canonical trusted embedded Skill name controlling this native tool. */
  skill_binding?: string;
  /** Off unless chosen: a new Agent leaves it unchecked, and an Agent that
   *  inherits every tool does not have it. */
  opt_in?: boolean;
}

export interface PackageRef { id: string; version: string; manifestDigest: string; packageDigest: string }
export interface SkillContractRef { id: string; version: string; digest: string }
export type SkillIssue = import('@/api/skillTypes').SkillExecutionIssue;
export interface SkillResource { packageId: string; slotId: string; resourceRef: string }
export interface SkillSelection { skill_ids: string[] }
export interface RuntimeTool { id: string; package: PackageRef; package_name: string; provider_id: string; contract: SkillContractRef; description: string; revoked: boolean; resource_slots: { id: string; kind: string; description: string }[]; asset_ids?: string[] }
export interface SkillSelectionPlan {
  execution?: import('@/api/skillTypes').SkillExecutionStatus;
  selection: SkillSelection;
  ready: boolean;
  issues: SkillIssue[];
  tools: RuntimeTool[];
  resources: (SkillResource & { kind: string; description: string })[];
}

export interface SkillLibraryCatalog {
  skills: PlatformSkill[];
  tools: RuntimeTool[];
  execution: import('@/api/skillTypes').SkillExecutionStatus | null;
  max_upload_bytes: number;
}

export interface AgentTemplate {
  id: string;
  name: string;
  description: string;
  instructions: string;
  icon: string;
  color: string;
  category: string;
  starters: StarterEntry[];
}
