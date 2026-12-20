// Mirror of web/wire.go. That file is the source of truth; when the two
// disagree, it wins.
import type { AgentWorkflowDetails } from "@/agent/agentWorkflowNavigation";
import type { WebServiceRecord } from "./webServices";

// Built-in tool names. Delegated agents cannot delegate further; external MCP
// tools also travel over the wire using their server-provided names.
export type BuiltinToolName =
  | "read"
  | "ls"
  | "workspace_info"
  | "memory_search"
  | "find"
  | "grep"
  | "write"
  | "edit"
  | "bash"
  | "shell_describe"
  | "project_git"
  | "web_service"
  | "browser"
  | "computer"
  | "analyze_image"
  | "shortcut_query"
  | "shortcut_manage"
  | "shortcut_search"
  | "shortcut_read"
  | "shortcut_create"
  | "shortcut_list"
  | "shortcut_folder_create"
  | "shortcut_update"
  | "shortcut_folder_rename"
  | "shortcut_move"
  | "shortcut_delete"
  | "shortcut_merge"
  | "skill_search"
  | "skill_read"
  | "skill_save"
  | "background_task"
  | "agent_workflow_read"
  | "agent_workflow_edit"
  | "agent_workflow_enable"
  | "agent_workflow_run"
  | "watch"
  | "watch_test"
  | "watch_decide"
  | "subagent"
  | "request_user_input"
  | "request_user_input_async"
  | "subagent_tasks"
  | "todo";

// MCP, skill manifests and newly registered built-ins use arbitrary wire
// names. This is display typing, not an authorization allowlist.
export type ToolName = BuiltinToolName | string;

export type Block =
  | { type: "text"; text: string; input_room_events?: boolean; input_element?: boolean; input_element_favicon?: string; input_skill?: string; input_mcp?: { server: string; name: string; plugin_id?: string }; input_office?: OfficeReferenceSnapshot; input_shortcut?: { id: string; title: string; text: string; icon?: string; language?: string; parts?: MessageInputPart[]; block_count?: number } }
  // duration_ms is how long the thinking took to stream, measured server-side;
  // absent on transcripts recorded before the field existed.
  | { type: "thinking"; text: string; duration_ms?: number }
  | { type: "tool_use"; id: string; name: ToolName; input?: unknown; input_invalid?: boolean; input_error?: string }
  // tool_result never appears in messages: the server keys results out into a
  // separate table so replayed history and live rendering have one shape.
  | { type: "tool_result"; tool_use_id: string; text?: string; is_error?: boolean }
  // A user-attached image, persisted by workspace path. The bytes live in the
  // session's uploads/ directory, fetched through the files endpoints;
  // image_alt is what a text-only model was told about it (the vision
  // helper's description).
  | {
      type: "image";
      attachment_id?: string;
      /** An image a member shared in the room, handed to the model as room context. */
      input_room_events?: boolean;
      image_ref: string;
      image_mime?: string;
      image_name?: string;
      image_alt?: string;
      image_w?: number;
      image_h?: number;
    }
  // A non-image attachment the model reads by path: the transcript note names
  // it, the read tools and the docs skill do the reading.
  | {
      type: "file";
      attachment_id?: string;
      file_path: string;
      file_name?: string;
      file_size?: number;
      file_kind?: string;
    };

/** An uploaded attachment as the session endpoint reports it. */
export interface AttachmentMeta {
  attachment_id?: string;
  path: string;
  name: string;
  kind: "image" | "pdf" | "word" | "excel" | "csv" | "text" | string;
  mime: string;
  size: number;
  w?: number;
  h?: number;
  created: string;
}

/**
 * Whose a user-role message is, where the host has said (llm.Message.Origin):
 * "loop" for one of the loop's own notices to the model, "person" for what a
 * person sent. Absent on a message from before the mark existed and on what
 * the host delivered without classifying — a scheduled prompt, a hand-off, a
 * background task's report; those are read by how their text begins, as every
 * message used to be. A person can type the same beginning, which is why the
 * mark is asked first wherever a message has one (agent/timeline.ts).
 */
export type MessageOrigin = "loop" | "person";

// A single Dive's short-lived text context. Keep it out of the transcript,
// message layout, and device selection state.
export type DiveContextEntry = {
  kind: "chat" | "desktop" | "view" | "edit" | "local";
  question: string;
  answer: string;
  // Non-authoritative, short-lived context. No control binding or run ID.
  operation?: "act" | "inspect" | "append" | "replace";
  receipt?: "verified" | "not_executed" | "dispatched" | "unknown";
  failed?: boolean;
};
export type DiveGrounding = {
  dive_context?: DiveContextEntry[];
  dive_focus?: string;
};

// Copy only public text, even when a caller passes richer UI objects.
export const diveContextText = (entries: readonly DiveContextEntry[]): DiveContextEntry[] =>
  entries.map(({ kind, question, answer, operation, receipt, failed }) => ({
    kind, question, answer, ...(operation && { operation }), ...(receipt && { receipt }), ...(failed && { failed }),
  }));

// Host-measured offsets on one desktop run, separate from message content.
export interface DiveSpan {
  kind: "model" | "observe" | "act" | "pause";
  at_ms: number;
  duration_ms: number;
  status?: string;
  call_id?: string;
  model?: string;
  attempt?: number;
  http_attempts?: number;
  http_status?: number;
  attempt_ms?: number;
  ttfb_ms?: number;
  ttft_ms?: number;
  first_output_ms?: number;
  last_content_ms?: number;
  thinking_ms?: number;
  generation_ms?: number;
  usage_reported?: boolean;
  input?: number;
  output?: number;
  cache_read?: number;
  reasoning?: number;
  capture_ms?: number;
  wait_ms?: number;
}
export interface DiveTiming {
  /** Server verdict for this exact user message. A missing field grants no follow-up input. */
  outcome?: "completed" | "needs_target" | "failed" | "uncertain";
  run_id: string;
  total_ms: number;
  steps: DiveSpan[];
  partial?: boolean;
  legacy?: boolean;
}

export interface Message {
  dive_timing?: DiveTiming;
  id: string;
  role: "user" | "assistant";
  content: Block[];
  /** When the message was recorded, epoch ms. Absent on very old transcripts. */
  ts?: number;
  /** Whose a user message is, where the host has said. */
  origin?: MessageOrigin;
  /** Server-authenticated follow-up identity; retained in transcript replay. */
  inbox_id?: string;
  run_id?: string;
  steering?: boolean;
  /** The page's "retry" after a failed run: its words ("继续") went to the
   * model as they are; the turn is drawn as retried, not as the person speaking. */
  retry?: boolean;
  /** This turn's file changes were taken back (walkthrough 19); restorable
   * while they can still be put back: the latest undo, until a turn starts. */
  undone?: boolean;
  restorable?: boolean;
  /** Net file changes captured at turn end. Zero is distinct from a legacy turn. */
  turn_change_count?: number;
  turn_change_partial?: boolean;
  input_layout?: InputLayout;
  answer_review?: AnswerReview;
  /** Who wrote a user message in a group conversation. */
  author?: Author;
  /** The model call that produced an assistant message; absent on older transcripts. */
  call?: CallStats;
  /** Page-only, never on the wire: see LocalSend. */
  local?: LocalSend;
}

/**
 * A question this page drew before the server had it (agent/page/useSend.ts).
 * Never in an event, a snapshot or the transcript: the page sets it on its
 * placeholder and hands it to the server's copy when that takes the
 * placeholder's place. `key` is the placeholder's id, which the turn keeps as
 * its element's key, so the bubble and the server's copy are one element with
 * one entrance; `sentAt` is when it was sent, on this page's clock; `pending`
 * until the server's copy is in.
 */
export interface LocalSend {
  key: string;
  sentAt: number;
  pending?: boolean;
}

/**
 * One model call's latency and usage (llm.CallStats). Timings are measured
 * in milliseconds against the final attempt unless specified otherwise.
 * Missing or zero values indicate an unavailable measurement.
 */
export interface CallStats {
  attempt_total_ms?: number;
  attempts?: number;
  thinking_ms?: number;
  generation_ms?: number;
  first_output_ms?: number;
  usage_reported?: boolean;
  model?: string;
  /** Request start to response headers. */
  ttfb_ms?: number;
  /** Request start to the first content of any kind: thinking, text or a tool call. */
  ttft_ms?: number;
  /** Request start to the first visible text. */
  first_text_ms?: number;
  /** Final attempt's request start to the last content delta. */
  last_content_ms?: number;
  /** The whole call, retries included. */
  total_ms?: number;
  usage?: Usage;
}

/** An account that wrote a message in a group conversation. id is a short,
 * stable handle (never a credential); name is the account name people see. */
export interface Author {
  id: string;
  name: string;
}

/** What an account is in a group conversation. "viewer" is gone (every
 * account in a room is a member, 2026-11-11); older records may still say it. */
export type RoomRole = "owner" | "member" | "viewer";

/** Who a member's message reaches by default: "mention" keeps chat in the
 * room and hands the Agent only what names it; "every" hands it everything;
 * "auto" is "mention" with the Agent also speaking up unasked when the chat
 * pauses. */
export type RoomParticipation = "mention" | "every" | "auto";

/** The marker a session list row carries when it is a group conversation. */
export interface RoomBrief {
  id: string;
  members: number;
  my_role: RoomRole;
  /** The conversation's directory relative to the room's root. */
  workspace: string;
  participation: RoomParticipation;
  /** Lines this account has not read yet, and whether one names it. */
  unread?: number;
  mentioned?: boolean;
  /** The room's first conversation: dissolving the room deletes it, from
   * whichever of the room's conversations the row is. */
  primary?: string;
}

export interface RoomMember {
  username: string;
  role: RoomRole;
  added_at: number;
}

/** A chat line in one of the reader's rooms that matched a search. */
export interface RoomSearchHit {
  room_id: string;
  session_id: string;
  agent_id: string;
  /** The room's name. */
  title: string;
  seq: number;
  ts: number;
  author: string;
  /** The part of the line around the first match. */
  snippet?: string;
  /** The names of the files the line carries. */
  files?: string[];
}

/** Whether accounts outside a room can find it and ask to join. */
export type RoomVisibility = "private" | "public";

/** An account waiting to join a public room, as its owner sees it. */
export interface RoomJoinRequest {
  username: string;
  /** A line for the owner. It is shown to nobody else, the Agent included. */
  note?: string;
  at: number;
}

/**
 * A public room as anyone may see it: what the room is, and what the viewer
 * is to it. Nothing from inside the room is here; session_id comes only to
 * those already in it, who need it to open the conversation.
 */
export interface RoomCard {
  id: string;
  title: string;
  description?: string;
  /** Only on the cards of the room's own people, who open it with it; anyone
   * outside the room gets neither this nor agent_name (room_public.go). */
  agent_id?: string;
  agent_name?: string;
  owner: string;
  members: number;
  max: number;
  updated?: number;
  my_role?: RoomRole;
  session_id?: string;
  /** The viewer's own request: waiting, or declined until retry_at. */
  request?: "pending" | "declined";
  requested_at?: number;
  retry_at?: number;
}

/** Spend added up: one account's in a month, or the room's. cache_read is
 * part of input and reasoning part of output. */
export interface RoomUsageSum {
  input: number;
  output: number;
  cache_read?: number;
  reasoning?: number;
  runs: number;
}

/** A month of a room's spend. Everyone in the room gets the total, the
 * budget and their own share; `members` comes to the owner only. */
export interface RoomUsage {
  month: string;
  /** Whether `month` is the one the budget is being counted in now. */
  current: boolean;
  budget_tokens: number;
  total: RoomUsageSum;
  mine: RoomUsageSum;
  members?: Array<RoomUsageSum & { username: string }>;
  months: string[];
}

/** One line of a room's audit ledger: that something happened, not its
 * content. `detail` is the start of a request or a tool call's target. */
export interface RoomAuditEntry {
  seq: number;
  ts: number;
  kind: string;
  actor?: string;
  subject?: string;
  detail?: string;
  run_id?: string;
  usage?: { input: number; output: number; cache_read?: number; reasoning?: number };
}

/** A group conversation as the room endpoints describe it. */
export interface RoomView {
  id: string;
  session_id: string;
  agent_id: string;
  agent_name?: string;
  title: string;
  visibility: RoomVisibility;
  /** What a public room's card says of it. */
  description?: string;
  /** Accounts waiting to join; only the owner is told. */
  requests?: RoomJoinRequest[];
  /** The monthly budget in tokens (input plus output); absent when there is none. */
  budget_tokens?: number;
  created_by: string;
  created_at: number;
  members: RoomMember[];
  my_role: RoomRole | "";
  participation: RoomParticipation;
  unread?: number;
  mentioned?: boolean;
  /** The newest room-log line, for marking the room read. */
  seq?: number;
  updated?: number;
  busy?: boolean;
  online?: string[];
  /** How much was said in the room (members' messages, requests with their
   * answers, the Agents' own words; not what was taken back) and when the
   * newest of it was. */
  talks?: number;
  last_talk?: number;
  /** The room's Agents, the one it was created with first, then each
   * member's own ("<name>的Agent"). Each has a conversation of its own in the
   * room. */
  agents?: RoomAgent[];
  /** The viewer's own Agent in the room and its conversation: the page the
   * viewer opens the room on. */
  my_agent_id?: string;
  my_session_id?: string;
  /** Who may hand the viewer's own Agent work in this room, and the members
   * named when it is "some". */
  my_agent_mention?: RoomAgentMention;
  my_agent_mention_allow?: string[];
}

/** Who may hand a member's own Agent work in a room: every member, the
 * member alone, or the member and the members they name. */
export type RoomAgentMention = "all" | "self" | "some";

/** One of a room's Agents. */
export interface RoomAgent {
  agent_id: string;
  name: string;
  /** Its conversation in the room. */
  session_id: string;
  /** The Agent the room was created with: it cannot be removed, and it is
   * the one that speaks up unasked. */
  first?: boolean;
  added_by?: string;
  added_at?: number;
  busy?: boolean;
  /** Servers this Agent uses that the viewer has an own token for: what they
   * could lend it for one request. */
  lendable?: string[];
  /** Whose own Agent this is ("<name>的Agent"); absent for an Agent the owner
   * chose for the room. */
  member?: string;
  /** The viewer may not hand it work: its member keeps it to themself or to
   * others. */
  no_mention?: boolean;
}

/**
 * A result made with a member's own credentials, held until that member
 * shares or withholds it. It names what and whose, never the content.
 */
export interface LentWait {
  id: string;
  run_id?: string;
  lender: string;
  server: string;
  tool: string;
  at: number;
  state: "waiting" | "shared" | "withheld";
  reason?: "declined" | "timeout" | "stopped";
}

/** What happened to a group conversation, on `room_changed`. */
export interface RoomEvent {
  kind: RoomEventKind;
  actor: string;
  subject?: string;
  room_id?: string;
}

export type RoomEventKind = "member_added" | "viewer_added" | "member_removed" | "member_left" | "renamed" | "stopped" | "participation" | "owner_transferred" | "role_viewer" | "role_member"
  | "visibility_public" | "visibility_private" | "join_approved" | "join_approved_viewer" | "budget" | "agent_added" | "agent_removed"
  | "agent_mention_all" | "agent_mention_self" | "agent_mention_some";

/** A file or image a chat line carries. It lives in the room's workspace
 * under uploads/, where the file panel and the Agent's tools reach it. */
export interface RoomFile {
  path: string;
  name: string;
  /** "image", a document kind, or "text". */
  kind?: string;
  size?: number;
}

/** One line of a group conversation's room log: a member's chat message, a
 * record of what happened to the room, or the mark an Agent answer left. Chat
 * lines never enter the transcript; the Agent meets them at its next run. */
export interface RoomLogEntry {
  seq: number;
  id: string;
  /** Epoch ms. */
  ts: number;
  /** "auto" is a line the Agent said on its own, unasked. */
  kind: "chat" | "system" | "answer" | "context" | "auto";
  author?: Author;
  text?: string;
  /** Account names a message calls out. */
  mentions?: string[];
  /** Files and images a chat line carries. */
  files?: RoomFile[];
  /** System lines: what happened, and to whom. */
  event?: RoomEventKind;
  subject?: string;
  /** Answer lines: the run that ended. */
  run_id?: string;
  /** The author took the message back; its text is gone. */
  recalled?: boolean;
  /** Context lines: the messages a room was started with, brought from its
   * creator's private conversation, oldest first. */
  imported?: { role: "user" | "assistant"; text: string }[];
  /** Answer and unprompted lines: the Agent they are from. An answer line's
   * text is how the answer began. */
  agent?: { id: string; name: string };
  /** Generation measurements for an answer or unprompted Agent message. */
  model_output?: RoomModelOutput;
}

export interface RoomModelOutput {
  output_tokens: number;
  generation_ms: number;
}

/** Server-owned lifecycle of an optional final-answer review, not model prose. */
export interface AnswerReview {
  kind: "citation" | "quote";
  /**
   * "missing" is a note rather than a review that ran: the answer read
   * material and cites none of it. Nothing was rewritten and nothing is in
   * progress (agent/citecheck.go).
   */
  state: "running" | "completed" | "fallback" | "cancelled" | "missing";
  turn: number;
  started_at: number;
  finished_at?: number;
  duration_ms?: number;
  reason?: string;
  message_id?: string;
  /** On a "missing" note: how many sentences, list items or table rows
   * restate what the run read. Absent on notes written before it was counted. */
  places?: number;
}

export interface OfficeReferenceSnapshot {
  path: string; title: string; editor: "word" | "cell"; text: string;
  sheet?: string; range?: string; canvas_version: string; dirty?: boolean; dirty_epoch?: number;
  captured_at?: string; source_session?: string;
  locator?: { kind: "text"; exact: string; prefix?: string; suffix?: string };
  /** Saved library selection, never a live editor claim or workspace path grant. */
  information?: { entry_id: string; version: number; snapshot_sha256: string };
}
export type InputLayout = "top" | "inline";
/** Restricted user input only; these are never arbitrary model/tool blocks. */
export type MessageInputPart =
  | { type: "text"; text: string }
  | { type: "skill"; name: string }
  | { type: "mcp"; server: string; name: string; plugin_id?: string }
  | { type: "shortcut"; shortcut_id: string; title: string; text: string; icon?: string; language?: string; parts?: MessageInputPart[] }
  | { type: "office"; office: OfficeReferenceSnapshot }
  | { type: "element"; text: string; favicon?: string }
  | { type: "file"; path: string; as_file?: boolean; attachment_id?: string };

export interface InboxItem {
  id: string;
  text: string;
  mode: "queued" | "steer";
  status: "queued" | "steering" | "delivered" | "withdrawn";
  revision: number;
  created_at: number;
  updated_at: number;
  run_id?: string;
  message_id?: string;
  note?: string;
  parts?: MessageInputPart[];
  input_layout?: InputLayout;
  /** Who sent it, in a group conversation. */
  author?: Author;
}

export interface ReadDetails {
  path: string;
  offset?: number;
  limit?: number;
  total_lines: number;
  shown_lines: number;
  first_line: number;
  truncated?: boolean;
  truncated_by?: string;
}

/** One file inside a multi-file read. `error` replaces the counts when it failed. */
export interface ReadFileDetails {
  path: string;
  total_lines?: number;
  shown_lines?: number;
  truncated?: boolean;
  truncated_by?: string;
  error?: string;
  /** The path named a directory: the section lists its entries, `entries` of them. */
  directory?: boolean;
  entries?: number;
  /**
   * Byte range of this file's content inside the result text, excluding the header
   * and the truncation note. Absent for a path that could not be read, and for
   * transcripts recorded before the fields existed. See ReadFileDetails in
   * tools/result.go for why the body is located this way rather than parsed out.
   */
  body_offset?: number;
  body_length?: number;
}

/**
 * A read of several files in one call.
 *
 * Deliberately without a top-level `total_lines`, because that field is how a read
 * result is discriminated from this one (isReadDetails) and ReadResult draws exactly
 * one file. The shape is the Go type's, tags and all; see ReadManyDetails there for
 * why the budget is split and why one unreadable path does not fail the call.
 */
export interface ReadManyDetails {
  files: ReadFileDetails[];
}

export interface LsDetails {
  path: string;
  entries: number;
  dirs?: number;
  files?: number;
  total?: number;
  truncated?: boolean;
  entry_limited?: boolean;
  /** A read whose path named a directory got this listing (ReadDirectoryDetails in Go). */
  directory?: boolean;
}

export interface WriteDetails {
  path: string;
  bytes: number;
  created: boolean;
  diff?: string;
  patch?: string;
  added?: number;
  removed?: number;
  too_big?: boolean;
}

export interface EditDetails {
  path: string;
  edits: number;
  diff: string;
  patch: string;
  first_changed_line?: number;
  added: number;
  removed: number;
}

export interface BashDetails {
  command: string;
  /** Where it ran, present only when that was not the session's own directory. */
  workdir?: string;
  /** A background acknowledgement has no exit code until the process settles. */
  exit_code?: number;
  task_id?: string;
  background?: boolean;
  status?: ShellJobStatus;
  /** Missing on a retained completion receipt that does not include elapsed time. */
  duration_ms?: number;
  timed_out?: boolean;
  truncated?: boolean;
  total_lines?: number;
  full_output_path?: string;
  /** The command ran inside the OS sandbox (bubblewrap): filesystem read-only
   * outside the workspace/HOME/TMPDIR, no network. Shown as a fact of the run. */
  sandboxed?: boolean;
}

export type ShellJobStatus = "queued" | "running" | "completed" | "failed" | "cancelled" | "timed_out" | "interrupted";

/** A host-owned command in this conversation, independent of any Agent turn. */
export interface ShellJobRecord {
  task_id: string;
  command: string;
  workdir: string;
  description?: string;
  status: ShellJobStatus;
  started_at: number;
  ended_at?: number;
  exit_code?: number;
  error?: string;
  output_tail: string;
  output_bytes: number;
  output_truncated: boolean;
  revision: number;
  background: boolean;
  persistence_error?: string;
}

export interface ShellJobOutput {
  task_id: string;
  output: string;
  offset: number;
  next_offset: number;
  total_bytes: number;
  truncated: boolean;
  status: ShellJobStatus;
  eof: boolean;
}

export interface FindDetails {
  pattern: string;
  path?: string;
  matches: number;
  // scanned is how many entries were visited. "No matches" after 3 entries and
  // after 200,000 mean different things.
  scanned: number;
  truncated?: boolean;
  limit_hit?: boolean;
}

export interface GrepDetails {
  pattern: string;
  path?: string;
  include?: string;
  matches: number;
  // files is how many distinct files contained a match.
  files: number;
  scanned: number;
  skipped_binary?: number;
  truncated?: boolean;
  limit_hit?: boolean;
}

/**
 * MCPDetails accompanies a call to an external MCP server's tool. Mirror of
 * tools.MCPDetails; populated even when the call fails, with the same json
 * names as BashDetails where the question is the same. The wire name of the
 * call is mcp_<server>_<tool> (possibly hash-truncated), so server/tool here
 * are the trustworthy identities — never parsed back out of the name.
 */
export interface MCPDetails {
  server: string;
  tool: string;
  duration_ms?: number;
  timed_out?: boolean;
  truncated?: boolean;
  full_output_path?: string;
  /** The call's structured result, verbatim; absent when the tool returned none. */
  structured_content?: unknown;
  /** Display metadata echoed from the tool's declaration; all server-provided. */
  title?: string;
  description?: string;
  annotations?: MCPAnnotations;
  input_schema?: Record<string, unknown>;
  /**
   * The call's typed content blocks — the structured copy of what the result
   * text flattens into placeholders. Absent on failure paths and on
   * transcripts recorded before the field existed.
   */
  content?: MCPContentBlock[];
  /**
   * What the server asked the person during the call and how each request
   * ended (web/mcp_elicit.go): the fields' titles or the link's host, never
   * what was typed.
   */
  elicitations?: MCPElicitation[];
}

/** One request for input a server made during a call. */
export interface MCPElicitation {
  mode: "form" | "url";
  outcome: "accepted" | "declined" | "cancelled" | "timed_out" | "refused_secret" | "no_one" | "invalid" | "shared";
  fields?: string[];
  host?: string;
}

/** The display copy of the server's annotations — untrusted hints, badged only. */
export interface MCPAnnotations {
  read_only_hint?: boolean;
  destructive_hint?: boolean;
  idempotent_hint?: boolean;
  open_world_hint?: boolean;
}

/**
 * One typed content block of an MCP call's result. data is base64 and present
 * only up to the server's inline cap (512 KiB); past it the block is metadata
 * plus omitted, matching the placeholder the model saw.
 */
export interface MCPContentBlock {
  type: string; // "text" | "image" | "audio" | "resource" | "resource_link" | "unknown"
  text?: string;
  mime_type?: string;
  data?: string;
  uri?: string;
  name?: string;
  size?: number;
  omitted?: boolean;
}

/**
 * SkillDetails accompanies a call to a RuntimeSkill capability. Mirror of
 * skillruntime.CallResult; populated even when the call fails (only the
 * capability identity is guaranteed then), so a failed call still renders as
 * a skill card with its arguments. The wire name is skill_<sanitized contract
 * ID> — display only, never parsed.
 */
export interface SkillDetails {
  /** The contract ID that ran, e.g. "malware.sample.search". */
  capability?: string;
  callId?: string;
  /** The capability's structured result payload, verbatim. */
  data?: unknown;
  artifacts?: SkillArtifact[];
  packageDigest?: string;
  executorIdentity?: string;
}

/** One produced artifact's metadata; the bytes are fetched per session. */
export interface SkillArtifact {
  artifactId?: string;
  name?: string;
  mediaType?: string;
  digest?: string;
  sizeBytes?: number;
}

export interface ImageAnalyzeDetails {
  path: string;
}

export type ToolDetails =
  | { action: "commit"; committedHash: string; warning?: "index_refresh_failed" }
  | { path: string; title: string } // report_page
  | ImageAnalyzeDetails
  | ReadDetails
  | ReadManyDetails
  | LsDetails
  | FindDetails
  | GrepDetails
  | WriteDetails
  | EditDetails
  | BashDetails
  | SubagentDetails
  | SubagentListDetails
  | TodoDetails
  | MCPDetails
  | SkillDetails
  | ShortcutDetails
  | SkillAuthoringDetails
  | AgentWorkflowDetails
  | UserInputDetails
  | BrowserDetails
  | MissingToolDetails;

/**
 * The receipt of a call to a tool the conversation does not have
 * (tools/missing_tool.go): nothing ran. not_enabled is a tool the Agent's
 * settings can turn on; unavailable is one this conversation cannot have;
 * retired was replaced; unknown is a name no tool has.
 */
export interface MissingToolDetails {
  missing_tool: "not_enabled" | "unavailable" | "retired" | "unknown";
}

export type ShortcutMutationAction = "folder_create" | "update" | "folder_rename" | "move" | "delete" | "merge";
export interface ShortcutChange {
  action: Exclude<ShortcutMutationAction, "merge">;
  kind: "folder" | "shortcut";
  id: string;
  title: string;
  from_parent_id?: string;
  to_parent_id?: string;
}
export interface ShortcutMergePlan {
  id: string;
  revision: number;
  groups: { keep_id: string; duplicate_ids: string[]; title: string; parent_id?: string }[];
  removals: number;
}
/** A host receipt, never generated from model text. A merge plan is only a preview. */
export interface ShortcutDetails {
  type: "shortcut";
  action: "search" | "read" | "list" | "create" | ShortcutMutationAction;
  saved?: boolean;
  changed?: boolean;
  agent_id?: string;
  shortcut?: import("./shortcuts").ShortcutSnapshot;
  folder?: import("./shortcuts").ShortcutFolder & { read_only?: boolean };
  changes?: ShortcutChange[];
  plan?: ShortcutMergePlan;
  revision?: number;
  /** The original committed revision; an idempotent replay may observe a newer library. */
  applied_revision?: number;
  request_id?: string;
  reused?: boolean;
}

/** Private instruction Skill metadata. The host chooses its scope and identity. */
export interface AuthoredSkillSummary {
  id: string;
  name: string;
  description: string;
  revision: string;
  version: number;
  editable: boolean;
  enabled: boolean;
  source: string;
}
export interface AuthoredSkillVersion {
  revision: string;
  version: number;
  created_at: string;
  enabled: boolean;
}
/** Only a successful skill_save host result may show a saved Skill card. */
export interface SkillAuthoringDetails {
  type: "skill_authoring";
  action: "save";
  saved: true;
  agent_id: string;
  skill: AuthoredSkillSummary;
  request_id: string;
  reused: boolean;
  enabled: boolean;
  pending: boolean;
  behavior_tested: false;
}

/** Worker diagnostics only; durations include nested stages and exclude model time. */
export interface BrowserTiming {
  total_ms: number;
  queue_ms: number;
  execution_ms: number;
  /** Phase before post-action observation, including Playwright automatic waits. */
  dispatch_ms: number;
  /** Explicit navigate/back and new-tab preparation; a dispatch_ms substage. */
  navigation_ms: number;
  /** Explicit condition and observation-retry DOMContentLoaded waits; nested in execution. */
  condition_wait_ms: number;
  settle_ms: number;
  /** Includes evidence captured inside snapshots; do not add nested stages. */
  snapshot_ms: number;
  /** Includes direct extract evidence as well as snapshot evidence. */
  evidence_ms: number;
  snapshot_count: number;
  evidence_count: number;
  intermediate_evidence_skipped: number;
}

export interface BrowserBatch {
  requested: number;
  executed: number;
  skipped: number;
  stop_reason: "completed" | "failed" | "page_changed" | "navigation" | "tab_changed" | "observation_pending" | "interrupted";
}

/** Only the stages actually measured for one page; aggregate browser timing
 * contains additional fields which are not inferred or filled with zeros. */
export type BrowserPageTiming = Pick<BrowserTiming, "total_ms" | "queue_ms" | "navigation_ms" | "snapshot_ms">;

/** Input-order identity/status only. Full page text and evidence stay in the
 * recorded tool payload and Spill, rather than being duplicated into UI state. */
export interface BrowserPageSummary {
  index: number;
  requested_url?: string;
  tab_id?: string;
  context_ref?: string;
  control_epoch?: number;
  generation?: number;
  document_version?: number;
  version?: string;
  url?: string;
  title?: string;
  ok: boolean;
  status: "observed" | "failed" | "pending" | "not_started";
  observation_pending?: boolean;
  error?: string;
  observed_at?: string;
  truncated?: boolean;
  timing?: BrowserPageTiming;
}

export interface BrowserPagesCoverage {
  requested: number;
  observed: number;
  failed: number;
  pending: number;
  skipped: number;
}

/** A host-confirmed display suggestion; this never grants page control or
 * changes the Agent's execution target. */
export interface BrowserPagesFocus {
  tab_id: string;
  context_ref: string;
  version: string;
  generation: number;
  control_epoch: number;
}

/** Trusted browser operation receipt. Page identity is display metadata;
 * selecting its Sheet does not grant the page's control lease. */
export interface BrowserDetails {
  action: string;
  ok: boolean;
  backend?: string;
  context_ref?: string;
  active_tab?: string;
  version?: string;
  url?: string;
  title?: string;
  favicon?: string;
  steps?: number;
  step_results?: { action: string; ok: boolean; error?: string; duration_ms?: number }[];
  timing?: BrowserTiming;
  batch?: BrowserBatch;
  pages?: BrowserPageSummary[];
  coverage?: BrowserPagesCoverage;
  focus?: BrowserPagesFocus;
  observation_pending?: boolean;
  content_source?: string;
  has_readable_content?: boolean;
}

/** TodoStatus mirrors the enum in tools/todo.go. */
export type TodoStatus = "pending" | "in_progress" | "completed" | "cancelled" | "blocked";

export interface TodoItem {
  task: string;
  status: TodoStatus;
}

/**
 * The task list as the agent last wrote it.
 *
 * No counts, unlike LsDetails: everything is in the array, so a precomputed total
 * would only be a second thing able to disagree with it.
 *
 * Every one of these on the timeline is a historical write, and only the newest is
 * the current plan; each knows the list it replaced (TimelineCall.previousTodos).
 */
export interface TodoDetails {
  /** The Go tool serializes a cleared nil slice as null, including in history. */
  todos: TodoItem[] | null;
}

/** A finished delegation, including optional metadata in older transcripts. */
export interface SubagentDetails {
  id: string;
  agent_id?: string;
  run_id?: string;
  status?: string;
  mode: string;
  model?: string;
  /** Directory where a writable child leaves its files, including partial work. */
  workspace?: string;
  /** Historical Git metadata remains readable in saved transcripts. */
  ref?: string;
  commit?: string;
  session?: string;
  worktree?: string;
  turns?: number;
  input_tokens?: number;
  output_tokens?: number;
  exit_code?: number;
  tampered?: boolean;
  /**
   * background marks a delegation that was answered at dispatch time: the real
   * result arrived later through the session's notification channel, and the
   * card's live state comes from bg_tasks rather than from the call itself.
   */
  background?: boolean;
}

export interface RetainedSubagent {
  agent_id: string;
  mode: string;
  model: string;
  status: "queued" | "running" | "idle" | "interrupted" | "archived";
  session?: string;
  run_id?: string;
  last_run_status?: string;
  task?: string;
  result?: string;
  error?: string;
  created_at: number;
  updated_at: number;
}

export interface SubagentListDetails { agents: RetainedSubagent[]; }

/**
 * BgTask is one backgrounded delegation as the server knows it (BgTaskLive in
 * web/wire.go). It lives outside `live` on purpose: a background task outlives
 * every run, and `live` is wiped at each run's end.
 */
export interface BgTask {
  task_id: string;
  mode: string;
  /** The delegated brief, clipped server-side. */
  task: string;
  status: "running" | "done" | "failed";
  started_at: number;
  frames?: SubagentFrame[];
  /** The settled SubagentDetails, present once status leaves "running". */
  details?: SubagentDetails;
  error?: string;
  duration_ms?: number;
}

/**
 * CiteSource is the provenance stamp a tool_end can carry: which label the
 * model's `[1](#cite:S3)` anchors resolve to, what was read or run, and an
 * excerpt of the evidence. Absent on todo and on every call of a
 * `-no-citations` run — citations only exist where a source was stamped.
 */
export interface CiteSource {
	/** Exact immutable library snapshot stamped by the host information tool. */
	information?: { entry_id: string; version: number; snapshot_sha256: string };
  label: string;
  type: string;
  title: string;
  locator: string;
  call_id: string;
  excerpt: string;
  hash: string;
  full_path?: string;
  ts: number;
  /** UI-only original output from the same persisted tool result, never an AI summary. */
  content?: string;
  /** UI-only execution metadata, when supplied by the original result. */
  exit_code?: number;
  /** Process state at the time of the original Bash dispatch. */
  command_status?: "queued" | "running" | "dispatched";
  error?: boolean;
  /** UI-only website icon recorded with the result; never a remote image URL. */
  favicon?: string;
  /** UI-only: a verified browser operation receipt with no recorded page content. */
  browser_status_only?: boolean;
}

export interface ToolResult {
  call_id: string;
  name?: ToolName;
  text: string;
  is_error?: boolean;
  /** The citation stamp, when the call produced one. See CiteSource. */
  source?: CiteSource;
  // Details never enter the model's context, which is why a full diff can live
  // here while the model only sees the truncated text.
  details?: ToolDetails;
  /**
   * How long the call took, wall-clock ms. Computed server-side from the
   * tool's start/end stamps; absent on transcripts recorded before the field
   * existed and on bash, which has always carried its own duration_ms in
   * details.
   */
  duration_ms?: number;
  /**
   * A delegated run's process frames, retained client-side when a subagent call
   * settles. The server never sends this: unlike live output, whose bytes are
   * the result text, frames are the run's process and the result is its answer,
   * so keeping both past tool_end renders nothing twice. A transcript replayed
   * from disk has none — the live client is the only place they survive.
   */
  frames?: SubagentFrame[];
}

export interface PendingTool {
  call_id: string;
  name: ToolName;
  args?: unknown;
  started_at: number;
  /**
   * What the call has printed so far, for the tools that report it (bash only).
   * Accumulated server-side as well, because tool_partial is not replayed: a page
   * that connects mid-command sees this in the snapshot or sees nothing.
   */
  output?: string;
  /**
   * The structured progress events of a call that reports them — today only a
   * subagent, whose child emits this same event contract one level down. Kept
   * server-side too, for the same reason `output` is.
   */
  frames?: SubagentFrame[];
}

/**
 * The raw arguments of a call the model is still generating. A `write` with a
 * huge `content` streams for minutes before its tool_start, and this is the
 * only sign of life in that gap. `head`/`tail` are windows onto the raw,
 * still JSON-escaped argument text — never parsed, because it is incomplete
 * by definition until tool_start replaces the entry. Both are capped
 * server-side (head 4096, tail 8192) and `bytes` is the authoritative total,
 * so a reconnecting client can rebuild the entry from the snapshot alone.
 */
export interface IncomingArgs {
  call_id: string;
  /** Empty until the first fragment naming the tool arrives. */
  name: string;
  head?: string;
  tail?: string;
  bytes: number;
  /** Content newlines seen so far — the live +N of a write in flight. */
  lines?: number;
  /** Approximate preview diff, never the settled file diff. */
  preview_added?: number;
  preview_removed?: number;
  /** A write replacing a file, compared with it so far (web/wire.go WritePreview). */
  write_preview?: WritePreview;
  ts?: number;
}

/**
 * A write that replaces a file, compared with that file while its arguments
 * arrive: the page draws the change being made, not the whole file typed out.
 */
export interface WritePreview {
  /** How many lines the file being replaced has. */
  base: number;
  /** How many lines of the new text are complete. */
  reached: number;
  /** The changes so far, in the finished diff's format; absent while nothing changed. */
  diff?: string;
  /** Rows let go above `diff`. */
  earlier?: number;
  /** Too far from the file to compare while it arrives. */
  over?: boolean;
}

/**
 * One event from a delegated run. It is the same shape as the events of this run,
 * one level down, which is what lets a subagent be rendered without a second
 * vocabulary. Every field is optional because which ones are set depends on `type`.
 */
/**
 * The frame kinds the parent forwards, per frameWorthForwarding in tools/subagent.go.
 *
 * Its own union rather than EventType: a child runs as `pogo -mode json`, so its
 * events come from the CLI contract, which has kinds the browser's stream does not —
 * `session` is one, and typing frames as EventType made it a compile error to
 * describe a real frame.
 *
 * Left open to other strings on purpose. The allowlist is enforced in Go, and if it
 * ever grows, a closed union here would be a lie while the runtime quietly ignores
 * the new kind — which is the behaviour we want.
 */
export type SubagentFrameType =
  | "session"
  | "turn_start"
  | "tool_start"
  | "tool_end"
  | "run_end"
  // The two delta streams, forwarded coalesced: every frame of the kind carries
  // the accumulated tail of the current turn's thinking / answer, never a bare
  // delta, so a consumer joining from the last frame alone can still render.
  | "thinking"
  | "token"
  // eslint-disable-next-line @typescript-eslint/ban-types
  | (string & {});

export interface SubagentFrame {
  type: SubagentFrameType;
  turn?: number;
  session?: string;
  /** Parent-owned retained identity on the session header, before tool_end. */
  agent_id?: string;
  /**
   * The model the child is running, on the session header — the first frame a
   * delegation produces, so a card can say what it is running on from the start
   * rather than only once the settled details repeat it.
   */
  model?: string;
  /**
   * Ties a delegated tool_start to its tool_end. Needed rather than convenient: a
   * child runs calls in parallel, so one turn can hold three greps, and pairing them
   * by name would attribute the results in whatever order they finished.
   */
  call_id?: string;
  name?: ToolName | string;
  /**
   * The call's arguments on tool_start — the parent's wire contract puts them
   * there, and the child is forwarded verbatim, so a row can say which file a
   * read read rather than just "read".
   */
  args?: unknown;
  text?: string;
  is_error?: boolean;
  /**
   * The call's structured payload on tool_end (ReadDetails and friends), the
   * same shape the parent's own tool results carry: the child speaks this same
   * contract one level down, so the result components render it unchanged.
   */
  details?: ToolDetails;
  error?: string;
  stop_reason?: string;
}

export interface PendingGate {
  gate_id: string;
  call_id: string;
  tool: ToolName;
  args?: unknown;
  // Absolute epoch milliseconds. Never a duration: a reloaded page has to be
  // able to recompute the time left.
  deadline: number;
  frozen?: boolean;
  remaining_ms?: number;
  danger?: string[];
  /** Which subagent asked, empty for the session's own calls. Such a gate
   * survives a run's end, because a background task asks whenever it asks. */
  origin?: string;
  /**
   * The allow rules this card may offer to save ("以后都允许"): the exact
   * command first, then a prefix that covers it when there is one. Absent on
   * a risky call, a subagent's, a room's.
   */
  rule_options?: RuleOption[];
  /**
   * The "always deny" rules the card may offer to save with a refusal: the
   * exact command, and the program it runs. Offered for a risky call too.
   */
  deny_options?: RuleOption[];
  /** The saved "always ask" rule, as its label, that brought this card up. */
  ask_rule?: string;
  /** The rule group that rule is in, and the name a person gave it (absent: the page names it). */
  ask_group?: string;
  ask_group_name?: string;
  /** The parts of the command that send something off this machine ("git push"). */
  outbound?: string[];
  /** Set when the card was raised because the conversation has read outside content. */
  external?: ExternalAsk;
}

/**
 * Why a confirmation was raised after the conversation read content from
 * outside it (a web page, a search result, a page in the browser, an MCP
 * server's answer, what a command fetched): fetching an address nobody gave,
 * or sending the browser to one, with that address's host when there is one;
 * a command "不用问" would otherwise have run; or a debugging command that can
 * run code in the page.
 */
export interface ExternalAsk {
  kind: "address" | "command" | "devtools";
  host?: string;
}

/**
 * A saved rule: one exact command (with its directory), every command that
 * starts with a prefix — a program and its subcommand, or (ask, deny) the
 * program alone — or, in a rule group, a regular expression (web/policy_rules_regex.go).
 * Its effect is what a matching command gets; absent is allow.
 */
export interface RuleSpec {
  kind: "exact" | "prefix" | "regex";
  command?: string;
  workdir?: string;
  prefix?: string[];
  pattern?: string;
  note?: string;
  effect?: "allow" | "ask" | "deny" | "";
}
/** A rule a confirmation card may offer, with the words the card prints for it. */
export interface RuleOption extends RuleSpec {
  label: string;
}
/** A saved allow rule: this account's, for one Agent, in every conversation. */
export interface SavedRule extends RuleSpec {
  id: string;
  created_at: number;
  /** The conversation it was saved from; absent when added through the list. */
  session?: string;
  /** The rule group it went into, and that group's name when a person gave it one. */
  group?: string;
  group_name?: string;
}

export type AutoCheckId = "dangerous" | "ssh" | "outbound" | "escalation" | "git_write" | "external";

export interface AutoApprovalCheck {
  id: AutoCheckId;
  enabled: boolean;
  commands: string[];
  /** The regex rules the preset group ships with, besides its built-in check. */
  rules?: { id: string; pattern: string }[];
}

/**
 * A rule group (web/rule_groups.go): custom ones a person made, the three
 * "saved" ones that hold what cards save, and the presets of Never ask.
 */
export type RuleGroupKind = "custom" | "saved" | "preset";
/** What a group does with a matching command; "confirm" is a preset's. */
export type RuleGroupEffect = "deny" | "ask" | "allow" | "confirm";

export interface GroupRule {
  id: string;
  /** A regular expression, or a card's "this command" kept whole. */
  kind: "regex" | "exact";
  pattern?: string;
  command?: string;
  workdir?: string;
  /** The program and subcommand a card saved, which `pattern` reads as. */
  prefix?: string[];
  note?: string;
  created_at?: number;
  source?: "card" | "list" | "preset";
  /** A preset's rule: cannot be deleted. */
  locked?: boolean;
}

export interface RuleGroup {
  id: string;
  kind: RuleGroupKind;
  /** What a person named it; absent for a saved or preset group the page names. */
  name?: string;
  effect: RuleGroupEffect;
  enabled: boolean;
  created_at?: number;
  /** A preset, decided first by its built-in check. */
  builtin?: boolean;
  rules: GroupRule[];
}

/** Why a rule or a group was not saved, as the server names it. */
export interface RuleProblem {
  code: string;
  /** For rule_regex: the kind of mistake, and the part of the pattern it is about. */
  detail?: string;
  expr?: string;
  message: string;
}

/** How one group reads one piece of a command it was tried with. */
export interface RulePieceRead {
  text: string;
  /** The other ways an ask or deny group reads it ("git push" for "git -C app push"). */
  readings?: string[];
  /** The rule that matched, "draft" for the pattern being written. */
  rule?: string;
  /** Which text matched: 0 is `text`, n is readings[n-1]. Start and end are UTF-16 offsets in it. */
  reading?: number;
  start?: number;
  end?: number;
  status: "match" | "none" | "danger" | "never";
}

export interface RuleGroupRead {
  effect: RuleGroupEffect;
  pieces: RulePieceRead[];
  /** False for a line no allow rule passes whole; reasons say why. */
  plain: boolean;
  reasons?: string[];
  danger?: string[];
  /** What a preset group's built-in check flags, besides its rules. */
  builtin?: string[];
  /** What the group does with the command; "" when it does not decide it. */
  result: "" | RuleGroupEffect;
}

/** What trying a command against the groups says (POST …/approval-rules/test). */
export interface RuleTest {
  verdict: { effect: "" | "deny" | "ask" | "allow"; group?: string; rule?: string; presets?: string[] };
  groups: { id: string; matched: boolean; rule?: string; text?: string; builtin?: string[] }[];
  detail?: RuleGroupRead;
  draft?: RuleProblem;
}

export interface UserInputOption {
  label: string;
  description: string;
}

export interface UserInputQuestion {
  id: string;
  header: string;
  question: string;
  options: UserInputOption[];
  multi_select: boolean;
}

export interface PendingUserInput {
  request_id: string;
  call_id: string;
  run_id?: string;
  revision: number;
  questions: UserInputQuestion[];
  deadline: number;
  async?: boolean;
  /**
   * Present when this is a decision on a plan the model submitted
   * (submit_plan), not a question it asked: the plan's Markdown and its
   * title. Answered on questions[0] ("plan_decision").
   */
  plan?: { title?: string; plan: string };
  /**
   * A host-mediated request during a call. MCP supports forms and links.
   * DSH only asks the person to confirm a configuration change, with
   * optional write-only secrets. Neither uses the model's questions.
   */
  source?: McpInputSource | DshInputSource;
  fields?: McpInputField[];
  url?: string;
}

/** Who asks, on a card that is an MCP server's request. */
export interface McpInputSource {
  kind: "mcp";
  server: string;
  host?: string;
  tool?: string;
  mode: "form" | "url";
  message: string;
}

export interface DshInputSource {
  kind: "dsh";
  server: string;
  mode: "form";
  message: string;
  tool?: string;
  host?: never;
}

/** One field of a server's form. */
export interface McpInputField {
  name: string;
  title: string;
  description?: string;
  kind: "text" | "number" | "integer" | "boolean" | "choice" | "choices";
  format?: "email" | "uri" | "date" | "date-time" | "password";
  required?: boolean;
  default?: string | number | boolean | string[];
  min_length?: number;
  max_length?: number;
  minimum?: number;
  maximum?: number;
  min_items?: number;
  max_items?: number;
  options?: { value: string; label: string }[];
}

/** What a decided plan left in its submit_plan result. */
export interface PlanDecisionDetails {
  call_id?: string;
  title?: string;
  plan: string;
  status: "approved" | "rejected" | string;
  /** The level the session is in after the decision. */
  mode?: string;
  /** What the person wrote instead of approving. */
  feedback?: string;
  /** The person changed the plan's text before approving; plan is their version. */
  edited?: boolean;
}

export interface UserInputResolution {
  request_id: string;
  call_id?: string;
  status: "answered" | "cancelled" | "timeout" | "declined";
  reason?: string;
  async?: boolean;
  answers?: Record<string, string[]>;
}

export interface UserInputDetails {
  request_id?: string;
  call_id?: string;
  status?: string;
  async?: boolean;
  questions: UserInputQuestion[];
  answers?: Record<string, string[]>;
}

export interface Live {
  run_id?: string;
  active: boolean;
  turn?: number;
  message_id?: string;
  thinking?: string;
  text?: string;
  pending_tools: PendingTool[];
  pending_gates: PendingGate[];
  pending_user_inputs: PendingUserInput[];
  /**
   * Calls whose arguments are still streaming in, oldest first. Every entry
   * precedes its tool_start, which removes it: the pending-tool card takes
   * over from there.
   */
  incoming?: IncomingArgs[];
}

/**
 * A provider's limit a run stopped at (web/wire.go RunLimit). kind: "usage" (a
 * plan's 5-hour, weekly or monthly allowance is used up; it comes back by
 * itself), "balance" (the account must pay first), "wait" (the provider asked
 * to wait longer than a call waits). resume_at: when the provider said it
 * lifts, Unix milliseconds.
 */
export interface RunLimit {
  kind: "usage" | "balance" | "wait" | string;
  resume_at?: number;
  /** The backup model the Agent's owner chose: the conversation switches to
   * it and goes on at once (a model_changed and a retried run follow). */
  fallback?: string;
}

/**
 * A conversation's goal (web/goal.go; roadmap item 14): a condition, a budget
 * of rounds or tokens, what it has spent, and the judge's latest word. state:
 * "active", "paused" (reason: by_user, budget, limit, stopped, failed,
 * no_progress, judge_failed, restart) or "met". Set and steered with the
 * control actions goal_set {condition, goal_rounds?, goal_tokens?},
 * goal_pause, goal_resume, goal_edit {condition?, goal_rounds?, goal_tokens?}
 * and goal_clear; goal_changed carries it whole.
 */
export interface Goal {
  condition: string;
  budget: { rounds?: number; tokens?: number };
  used: { rounds: number; tokens: number; cost?: number };
  state: "active" | "paused" | "met" | string;
  reason?: string;
  verdict?: { met: boolean; reason?: string; missing?: string; at: number };
  started_at: number;
  since: number;
}

/** A conversation's "到点继续" (web/wire.go ResumePlan): at `at` (Unix ms) the server sends "继续" in it. */
export interface ResumePlan {
  at: number;
  kind: string;
}

export interface RunInfo {
  active: boolean;
  run_id?: string;
  model?: string;
  provider?: string;
  /** Latest terminal status retained by the live session Hub. */
  end_reason?: string;
  error?: string;
  /** Why the server stopped the run itself: "idle" (no progress for a while) or "time_limit". Absent when a person stopped it. */
  abort_reason?: string;
  /** The provider's HTTP status when it refused the run's request. */
  http_status?: number;
  /** The provider's limit the run stopped at, and when it said it lifts (web/wire.go RunLimit). */
  limit?: RunLimit;
  /** The conversation's "到点继续": at `at` the server sends "继续" in it (web/resume_later.go). */
  resume?: ResumePlan;
  /** How many of the run's steps were refused because nobody was there to
   * confirm them: a run nobody is in (web/gate.go). */
  unconfirmed?: number;
  /** From the model catalog; absent for a model that is not in it. */
  context_window?: number;
  working_window?: number;
  /** Saved model settings will apply after the current run finishes. */
  model_config_pending?: boolean;
  /** Group conversations: the member the current run works for. */
  driver?: Author;
}

export type PolicyMode = "strict" | "standard" | "auto";

/** A conversation's mode: one of the three answers to when to ask, or plan —
 * look, change nothing until a plan is approved. Plan is chosen in a
 * conversation only; it is never a remembered default or a task's mode. */
export type ConversationPolicyMode = PolicyMode | "plan";

export interface PolicyState {
  /** One of the three, or "plan" while the session is in plan mode. */
  mode: ConversationPolicyMode;
  remaining_turns?: number;
  /** In plan mode: the level approving a plan returns to by default. */
  plan_return?: PolicyMode;
  /** The conversation has read content from outside it; some steps ask first from then on. */
  external?: boolean;
}

export interface Usage {
  input: number;
  output: number;
  cache_read?: number;
  reasoning?: number;
}

/**
 * One itemized share of the fixed request cost (agent.OverheadPart). `name`
 * is a stable prompt-section key for kind "prompt", a tool name for "tool",
 * a Skill name for "skill_tools" and an MCP server for "mcp".
 */
export interface OverheadPart {
  kind: "prompt" | "tool" | "skill_tools" | "mcp";
  name: string;
  tokens: number;
  /** Declarations in a grouped part. */
  count?: number;
}

/** Host-authenticated role of a schedule execution, separate from ordinary chats. */
export interface BackgroundTaskSessionIdentity {
  source: "schedule";
  task_id: string;
  source_id: string;
  agent_id: string;
  run_id?: string;
}

/**
 * One compaction as it runs (web/wire.go CompactRun): compact_start carries
 * it as it begins, compact_end as it ends — after every start exactly one
 * end, whether it worked, failed or was cancelled.
 */
export interface CompactRun {
  /** The threshold started it, rather than a person. */
  auto: boolean;
  /** Started in the gap after a run, with nobody waiting. */
  idle?: boolean;
  started_at: number;
  finished_at?: number;
  before_tokens?: number;
  /** The whole prompt going in, and the size that armed an automatic one. */
  prompt_tokens?: number;
  threshold?: number;
  /** compact_end: the context was replaced. */
  ok?: boolean;
  after_tokens?: number;
  omitted_turns?: number;
  /** compact_end, when it did not work: nothing_to_compact and not_smaller are deliberate, the rest are failures. */
  reason?: string;
  error?: string;
}

export interface CompactionView {
  id: string;
  /** How many visible messages come before the line: where the summarised part ends. */
  after: number;
  ts: number;
  summary: string;
  instructions?: string;
  before: number;
  before_tokens: number;
  after_tokens: number;
  started_at?: number;
  finished_at?: number;
  /**
   * Set when the person aimed the compaction at one of their messages:
   * "upto" summarised what was before it (the line is just above it), "from"
   * that message and what followed, and `from` is how many visible messages
   * come before the summarised part — those are still as they were.
   */
  scope?: "from" | "upto";
  from?: number;
}

export interface ContextComposition {
  fixed: number;
  user?: number;
  assistant?: number;
  tool_args?: number;
  tools?: Record<string, number>;
  estimated: number;
  measured?: number;
  cleared?: number;
  messages: number;
}

export interface ContextMessage {
  role: Message["role"];
  content: Block[];
}

export interface ContextPrompt {
  composition: ContextComposition;
  messages: ContextMessage[];
}

export interface Snapshot {
  seq: number;
  /** The conversation's goal, when it has one (web/goal.go). */
  goal?: Goal;
  /** Group conversations: the accounts watching right now. */
  present?: string[];
  /** Group conversations: the tail of the room log, oldest first. */
  room_log?: RoomLogEntry[];
  room_seq?: number;
  /** Results made with a member's own credentials, held for that member. */
  lent_waits?: LentWait[];
  /** Replay instance; sequence numbers are comparable only within this value. */
  stream_instance?: string;
  messages: Message[];
  compactions?: CompactionView[];
  /** The compaction in flight when the snapshot was taken; absent otherwise. */
  compacting?: CompactRun;
  /** Every image the model is no longer sent as pixels, oldest first. A rewind clears it. */
  retired_images?: string[];
  results: Record<string, ToolResult>;
  /** A lite snapshot's shortened parts, with their full sizes in bytes
   * (web/snapshot_lite.go); absent from a full snapshot. */
  clipped?: { results?: Record<string, number>; thinking?: Record<string, number> };
  user_input_answers?: Record<string, UserInputDetails>;
  live: Live;
  run: RunInfo;
  policy: PolicyState;
  /** Running total, for cost. */
  usage: Usage;
  /** Backgrounded delegations, running and recently finished alike. */
  bg_tasks?: BgTask[];
  /** Session command jobs survive run_end and are restored on reconnect. */
  shell_tasks?: ShellJobRecord[];
  /** Durable follow-ups, including those not yet delivered to the model. */
  inbox?: InboxItem[];
  /**
   * The latest turn's prompt size, for occupancy. Not derivable from `usage`:
   * that accumulates across turns and would read many times the window.
   */
  context_tokens: number;
  /** The retained count uses a previous model's tokenizer and is approximate. */
  context_estimated?: boolean;
  /** Model-facing history after compaction, distinct from visible messages. */
  context_prompt?: ContextPrompt;
  /**
   * Estimated fixed request cost (system prompt + tool schemas), for the
   * context meter's breakdown. An estimate, never a measurement.
   */
  overhead_tokens?: number;
  /** What overhead_tokens is made of, in the same units. */
  overhead_breakdown?: OverheadPart[];
  /**
   * Prompt size at which the server starts dropping old tool results; absent or 0
   * when clearing is off. The gauge colours its bands against this rather than
   * against fractions of the window, because clearing holds occupancy just below it.
   */
  clear_trigger?: number;
  /**
   * The latest generated follow-up chips and the assistant message they belong
   * to, so a client that missed the event (reconnect, fresh load) can offer
   * them without waiting for another turn. Absent when none were generated.
   * next_step is as on the `followups` event.
   */
  followups?: { message_id?: string; chips: StarterCard[]; next_step?: number };
  answer_review?: AnswerReview;
  /** What the conversation did while nobody was watching, until it is read
   * or a run starts (core-context, web/recap.go). */
  recap?: Recap;
  /** The latest review of the changes someone asked for, whatever its state. */
  code_review?: CodeReview;
}

/** The one line about what a conversation did while nobody was watching it,
 * and where it stopped (core-context, web/recap.go). */
/**
 * A review of the conversation's changes someone asked for (web/code_review.go,
 * "评审这次改动"): the read-only reviewer's list of what is wrong, each with
 * its place. Kept beside the transcript; the latest one rides on the snapshot.
 */
/** The drawn blocks the server can have written again (web/diagram_repair.go). */
export type DiagramRepairKind = "echarts" | "mermaid" | "math" | "table";

/**
 * A drawn block of an answer written again by a model on the server
 * (web/diagram_repair.go). repaired carries the block's new text — the
 * model's, to be checked and drawn like any block — and the call it came
 * from; failed says why. Kept beside the transcript, so asking again is
 * answered from there (cached).
 */
export interface DiagramRepair {
  kind: DiagramRepairKind;
  state: "repaired" | "failed";
  text?: string;
  /** The sha256 of text, hex: what a verdict on this answer names it by. */
  sha256?: string;
  /** 1, or 2 after a second try. */
  attempt?: number;
  /** Why it failed: unparsable, invalid, too_large, too_long, timeout, model_error, interrupted. */
  code?: string;
  error?: string;
  model?: string;
  cached?: boolean;
}

/**
 * What a page asks a block's repair with. rejected: the page's parser did not
 * accept the text of that attempt, which sha256 names as the server did.
 */
export interface DiagramRepairRequest {
  kind: DiagramRepairKind;
  source: string;
  retry?: boolean;
  rejected?: { attempt: number; sha256: string; error: string };
}

export interface CodeReview {
  id: string;
  state: "queued" | "running" | "done" | "failed" | "cancelled";
  requested_at: number;
  started_at?: number;
  finished_at?: number;
  /** How many changed files the review was given. */
  files: number;
  summary?: string;
  findings?: CodeReviewFinding[];
  /** The conversation changed files while the review read them. */
  stale?: boolean;
  error?: string;
  /** Why it failed or stopped: cancelled, interrupted, timeout, unparsable, model_error. */
  code?: string;
  model?: string;
  duration_ms?: number;
}

export type CodeReviewSeverity = "high" | "medium" | "low";

export interface CodeReviewFinding {
  id: string;
  /** From the conversation's folder when it lies in it. */
  file: string;
  /** The line of the file as it is now; absent (0) for the file as a whole. */
  line?: number;
  end_line?: number;
  severity: CodeReviewSeverity;
  title: string;
  evidence?: string;
  /** What the person did with it: dismissed it, or sent it back to the conversation. */
  state?: "" | "dismissed" | "sent";
}

export interface Recap {
  text: string;
  /** The assistant message the described stretch ends on. */
  message_id?: string;
  /** When the run it describes ended, epoch ms. */
  ended_at?: number;
}

export type EventType =
  | "snapshot"
  | "inbox_updated"
  | "room_changed"
  | "room_message"
  | "lent_waiting"
  | "lent_settled"
  | "presence"
  | "run_start"
  | "user_message"
  | "turn_start"
  | "thinking"
  | "answer_review"
  | "token"
  | "message"
  | "tool_args"
  | "tool_start"
  | "tool_partial"
  | "tool_end"
  | "retry"
  | "run_end"
  | "resume_changed"
  | "goal_changed"
  | "followups"
  | "recap"
  | "code_review"
  | "error"
  | "gate_request"
  | "gate_deadline"
  | "gate_resolved"
  | "gate_auto"
  | "user_input_request"
  | "user_input_resolved"
  | "policy_changed"
  | "policy_reverted"
  | "model_changed"
  | "model_config_pending"
  | "tool_config"
  | "capabilities_changed"
  | "rewound"
  | "turn_changes"
  | "turn_files"
  | "compacted"
  | "compact_start"
  | "compact_end"
  | "images_retired"
  | "subagent_start"
  | "subagent_frame"
  | "subagent_end"
  | "shell_task_start"
  | "shell_task_output"
  | "shell_task_end"
  | "web_service_changed"
  | "web_service_build_changed"
  | "attachment_uploaded"
  | "browser_downloads"
  | "shortcuts_changed"
  | "assistant_work"
  | "image_describe_start"
  | "image_describe_end"
  | "office_open"
  | "office_sync";
// Office opening is a server-authenticated UI reveal, separate from tool text.

export interface AgentEvent {
  dive_timing?: DiveTiming;
  seq: number;
  type: EventType;
  ts: number;
  compaction?: CompactionView;
  /** On policy_changed: the allow rule a card's "以后都允许" just saved. */
  saved_rule?: SavedRule;
  /** Earlier images this request no longer sends as pixels (core-reliability). */
  images_retired?: {
    /** Oldest first; `ref` is the image block's image_ref. */
    images: { ref: string; call_id?: string; name?: string }[];
    reason?: "count" | "bytes" | string;
    sent?: number;
    retired_total?: number;
  };
  /** On gate_request: the allow rules its card may offer, and what the command sends out. */
  rule_options?: RuleOption[];
  /** On gate_request: the "always deny" rules its card may offer, and the ask rule that raised it. */
  deny_options?: RuleOption[];
  ask_rule?: string;
  ask_group?: string;
  ask_group_name?: string;
  outbound?: string[];
  /** On gate_request: outside content the conversation read is why it asks. */
  external?: ExternalAsk;
  /** On compact_start and compact_end: the compaction they bracket. */
  compact?: CompactRun;
  context_prompt?: ContextPrompt;
  answer_review?: AnswerReview;
  document_session_id?: string;
  conversation_id?: string;
  path?: string;
  file_type?: "docx" | "xlsx";
  shortcut_agent_id?: string;
  /** assistant_work: the Agent whose assistant work changed; its status is read again. */
  assistant_agent_id?: string;
  tool_config?: import("@/agent/studioSessionCapabilities").StudioToolConfigSync;
  shortcut_revision?: number;
  shortcut_id?: string;

  run_id?: string;
  model?: string;
  provider?: string;
  context_window?: number;
  working_window?: number;
  model_config_pending?: boolean;
  turn?: number;
  clear_trigger?: number;
  /** On model_changed, and on turn_start when the tool view changed it. */
  overhead_tokens?: number;
  overhead_breakdown?: OverheadPart[];

  message_id?: string;
  role?: "user" | "assistant";
  text?: string;
  content?: Block[];
  /**
   * On `user_message`: the client-generated id the POST carried, echoed so the
   * sender can retire the optimistic bubble it drew before the round-trip.
   * Never persisted — it reconciles a live fold, nothing more.
   */
  client_id?: string;
  /**
   * On `user_message`: whose the message is, where the host has said; the
   * fold keeps it as the message's `origin`. Named apart from `origin`, which
   * on an event is the subagent a gated call came from.
   */
  message_origin?: MessageOrigin;
  /** Who wrote a user message; on run_start, who the run works for. */
  author?: Author;
  /** On `room_changed`. */
  room_event?: RoomEvent;
  /** On `room_message`: a new room-log line, or a changed one (a recall). */
  room_entry?: RoomLogEntry;
  /** On `lent_waiting` and `lent_settled`. */
  lent?: LentWait;
  /** On `presence`. */
  present?: string[];
  inbox_id?: string;
  steering?: boolean;
  retry?: boolean;
  /** On `turn_changes`, attached to the opening user message. */
  turn_change_count?: number;
  turn_change_partial?: boolean;
  /** On `turn_files`, with message_id: the turn's changes taken back or put back. */
  undone?: boolean;
  restorable?: boolean;
  input_layout?: InputLayout;
  item?: InboxItem;

  call_id?: string;
  name?: ToolName;
  args?: unknown;
  preview_added?: number;
  preview_removed?: number;
  write_preview?: WritePreview;
  is_error?: boolean;
  details?: ToolDetails;
  /** The citation stamp, on `tool_end`; absent for todo and `-no-citations`. */
  source?: CiteSource;
  /** How long the call took, on `tool_end`; the hub computes it. */
  duration_ms?: number;
  /** One event from a delegated run, on `tool_partial`. See SubagentFrame. */
  frame?: SubagentFrame;
  /** The background task a `subagent_*` event belongs to. */
  task_id?: string;
  /** Complete, revisioned record on shell_task_* events. */
  shell_task?: ShellJobRecord;
  web_service?: WebServiceRecord;
  /**
   * On `subagent_end`, the task's capped frame list: the only copy a client
   * that missed frames live can ever get, since frames are not replayed. See
   * web/wire.go.
   */
  frames?: SubagentFrame[];

  gate_id?: string;
  /** Background subagent identity; its approval can outlive the parent run. */
  origin?: string;
  deadline?: number;
  frozen?: boolean;
  remaining_ms?: number;
  danger?: string[];
  allow?: boolean;
  reason?: string;
  by?: string;
  rule?: string;
  user_input?: PendingUserInput;
  user_input_resolution?: UserInputResolution;

  policy?: PolicyState;
  from?: string;
  to?: string;

  attempt?: number;
  max?: number;
  delay_ms?: number;
  /** On a retry: what is being recovered from (web/wire.go). connect, status,
   * stream and stalled are a request that failed before any output;
   * interrupted, provider_error and repetition a reply that was cut off after
   * some had been shown and is being asked for again. */
  retry_kind?: string;
  /** The provider's status when retry_kind is "status". */
  http_status?: number;
  /** On `run_end`: steps refused because nobody was there to confirm them. */
  unconfirmed?: number;
  /** On `recap`: the line; absent once it has been read. */
  recap?: Recap;
  /** On `code_review`: the review as it now stands. */
  code_review?: CodeReview;
  /** The wait was asked for by the provider (Retry-After). */
  server_delay?: boolean;
  /** run_end: the provider's limit the run stopped at (web/wire.go RunLimit). */
  limit?: RunLimit;
  /** resume_changed: the conversation's plan to go on at a time, absent when it has none now. */
  resume?: ResumePlan;
  /** resume_changed: why it changed — "scheduled", "cancelled", "started", "superseded" or "failed" (error says why). */
  resume_reason?: string;
  /** goal_changed: the conversation's goal now, absent once it is removed (web/goal.go). */
  goal?: Goal;
  /** goal_changed: why — "set", "round", "round_ended", "judged", "paused", "resumed", "edited", "cleared" or "failed". */
  goal_reason?: string;
  /**
   * Set on the frame sent when someone ended the wait early ("立即重试",
   * control action retry_now): "user". The rest of the frame is the wait it
   * ended; delay_ms is absent. It always comes before the request it lets go.
   */
  skipped_by?: string;

  stop_reason?: string;
  usage?: Usage;
  /** On a settled assistant message: the model call that produced it. */
  call?: CallStats;
  /** Harness reason for run termination; more precise than the model stop reason. */
  end_reason?: string;
  error?: string;
  /** On `run_end` with end_reason "aborted": why the server stopped it ("idle", "time_limit"); absent when a person did. */
  abort_reason?: string;
  // Steering messages the run accepted but never passed to the model.
  undelivered?: string[];

  /**
   * On `followups`: the next-step chips the server generated for the turn of
   * `message_id`, sent once the turn has ended. The client offers them in place
   * of the skills' rule-matched chips, which stay the fallback.
   */
  chips?: StarterCard[];
  /**
   * On `followups`: the index in `chips` of the one chip the composer may offer
   * as the person's next message (grey text, filled in with a key). Absent when
   * none may be: every chip carries an address or a token that nobody typed
   * into the conversation. Decided by the server; the page does not choose.
   */
  next_step?: number;

  snapshot?: Snapshot;

  /**
   * On `attachment_uploaded`: the saved upload's metadata, in the same shape
   * the upload endpoint returned — a pane files it without a second request.
   * Logged server-side, so a resumed stream replays it; a fresh snapshot does
   * not, which is what `sessionAttachments` (the GET listing) seeds.
   */
  attachment?: AttachmentMeta;
  browser_downloads?: import("@/agent/browserDownloads").BrowserDownloadSnapshot;

  /**
   * On `image_describe_start` / `image_describe_end`: the image the vision
   * helper is describing for a text-only conversation model. image_ref ties
   * a start to its end (one run never describes the same ref twice at once);
   * the end carries the description in `text`, or the failure in `error`,
   * and the step's duration in `duration_ms`.
   */
  image_ref?: string;
  image_name?: string;
}

/**
 * What a hidden page learns about a run it saw going (GET /api/sessions/runs,
 * web/session_runs.go): read from memory, for loaded conversations only.
 */
export interface SessionRunBrief {
  active: boolean;
  /** The run in flight; the server lets go of it when the run ends. */
  run_id?: string;
  end_reason?: string;
  error?: string;
  /** The start of the last answer once the run is over, lines kept. */
  answer?: string;
  /** How long the last run took by the conversation's own clock, prompt to last message. */
  took_ms?: number;
  gates?: { gate_id: string; tool: string; subject?: string }[];
  questions?: { request_id: string; question?: string }[];
}

export interface SessionInfo {
  path: string;
  id: string;
  title: string;
  /** Pinned sessions sort above the rest; set from the sidebar's ⋮ menu. */
  pinned?: boolean;
  /** Put away in the sidebar's archive (⋮ → 归档): listed under 已归档 only. */
  archived?: boolean;
  /** A run is in flight right now — the sidebar's working indicator reads this. */
  busy?: boolean;
  /** That run is held up by a decision only a person can make (the activity poll's "waiting"). */
  waiting?: boolean;
  /** Not running, and the last run stopped at a step waiting for confirmation
   *  (the run's end_reason "unconfirmed"): the row says so, and it is among
   *  the ones waiting for the person. */
  unconfirmed?: boolean;
  /** When the conversation goes on by itself after a provider's usage limit
   *  (Unix ms; core-finish's "到点继续"): the row says "15:45 自动继续". */
  resume_at?: number;
  /** The limit that plan waits on ("usage": a used-up allowance), so the row
   *  says what the conversation's card says: "额度用完，15:45 自动继续". */
  resume_kind?: string;
  cwd?: string;
  model?: string;
  messages: number;
  created?: number;
  updated?: number;
  /** Studio sessions only: the Router or a Worker of assistant mode. */
  assistant?: { role: "router" | "worker"; work_id?: string } | null;
  /** Studio sessions only: who opened it to hand it work, when an assistant
   * did: this Agent's assistant mode, or the account's assistant. */
  delegated_by?: "assistant" | "account";
  /** Group conversations only. */
  room?: RoomBrief | null;
  /** The account-wide list in pages and the account-wide search only: the
   *  Agent the conversation is with, when the caller reaches that Agent. */
  agent_id?: string;
}

/** One quoted stretch of conversation around a cluster of matches: hits close
 * enough to share one display window merge into a single block, distant ones
 * quote separately. anchor is the same window raw, verbatim from the message,
 * so the UI can locate the message holding it with a substring search. */
export interface SearchBlock {
  text: string;
  anchor: string;
}

/** A full-text search hit: the session row plus how well it matched. bm25
 * scores are negative with the best match nearest zero. blocks quote the
 * conversation around the matches; absent when only the title matched. */
export interface SessionHit extends SessionInfo {
  score: number;
  blocks?: SearchBlock[];
}

export interface SkillInfo {
  aliases?: string[];
  name: string;
  description: string;
  // The absolute path to SKILL.md. It is already in the model's system prompt, so
  // showing it here keeps the user from knowing less than the model does.
  path: string;
  dir: string;
  source: string;
  manual_only?: boolean;
  // The manifest tools this skill's tools.json declares, in file order. Absent
  // for skills without a manifest — most of them.
  tools?: ToolCatalogEntry[];
}

// ToolCatalogEntry is one declared tool: the MCP Tool object shape plus the
// pogo extensions. Two provenances share the shape — a skill's tools.json
// (the loader vetted it; `registered` says whether the model can call it
// directly or it is display-only) and a live MCP server's tools/list (those
// carry `server`, and no renderer/registered: a remote declaration is always
// callable through its connection and never has a pogo renderer).
export interface ToolCatalogEntry {
  name: string;
  wire_name: string;
  title?: string;
  description: string;
  input_schema: {
    type: string;
    properties?: Record<string, { type?: string | string[]; description?: string; enum?: string[] }>;
    required?: string[];
  };
  read_only?: boolean;
  destructive?: boolean;
  idempotent?: boolean;
  open_world?: boolean;
  renderer?: string;
  skill?: string;
  registered?: boolean;
  server?: string;
  group?: string;
}

// McpServerGroup is one MCP server's panel card: the pool's live status
// beside its tools — the cached catalog when the server is down, so an
// outage greys the group instead of vanishing it.
export interface McpServerGroup {
  name: string;
  /** connecting | connected | disconnected */
  state: string;
  server_name?: string;
  server_version?: string;
  last_error?: string;
  catalog_stale?: boolean;
  tools: ToolCatalogEntry[];
}

// BuiltinToolEntry is one native tool in /api/tools' builtin section: the
// fixed platform verbs. `protected` means an Agent's tool selection cannot
// withhold it (the read four, todo, subagent, analyze_image); the rest —
// write, edit, bash, browser — are the editor's actual checkboxes.
export interface BuiltinToolEntry {
  name: string;
  description: string;
  read_only?: boolean;
  protected?: boolean;
  skill_binding?: string;
}

// Read-only text from a loader-authorized Skill package. Optional metadata
// keeps root-document previews compatible with older servers.
export interface SkillDocumentContent {
  content: string;
  truncated: boolean;
  relative_path?: string;
  language?: string;
  media_type?: string;
  /** Only the administrator's ordinary uploaded SKILL.md may be edited. */
  editable?: boolean;
  revision?: string;
  edit_disabled_reason?: string;
  /** Authored Skills use the complete bundle revision for concurrent saves. */
  version?: number;
}

export interface SkillDocumentUpdate { content: string; expected_revision: string }

export interface SkillContent extends SkillDocumentContent {
  name: string;
  path: string;
  source: string;
}

export type MemoryNoteType = "user" | "feedback" | "project" | "reference";

export interface MemoryNote {
  path: string;
  type: MemoryNoteType;
  /** One-line summary; the prompt listing shows it once a person reviewed the note. */
  description?: string;
  content: string;
  modified: string;
  created?: string;
  source_session?: string;
  origin: string;
  size_bytes: number;
}

export interface MemoryCatalog {
  scope: "agent" | "user";
  directory: string;
  notes: MemoryNote[];
}

/** Scope IDs are host-authored selectors, never client filesystem paths. */
export interface ManagedMemoryScope {
  id: string;
  scope: "user" | "project" | "agent";
  agent_id?: string;
  label?: string;
  directory: string;
  notes: MemoryNote[];
  writable: boolean;
}

export interface ManagedMemoryCatalog {
  scopes: ManagedMemoryScope[];
  auto_generate: boolean;
  auto_generate_editable: boolean;
  /** The automatic memory consolidation (about daily; its results are written directly). */
  consolidate?: boolean;
}

/** A standing preference the user stated to the assistant, as the 记忆与偏好 page shows it. */
export interface MemoryOverviewPref {
  id: string;
  title: string;
  text: string;
  /** The user's own words it was saved on. */
  quote: string;
  saved_at: string;
}

/** A memory summary on 记忆与偏好; notes are read separately from the owner-scoped catalog. */
export interface MemoryOverviewScope {
  id: string;
  scope: "user" | "project" | "agent";
  agent_id?: string;
  label?: string;
  /** Notes kept, the preferences in force not counted. */
  notes: number;
  modified?: string;
  prefs: MemoryOverviewPref[];
}

export interface MemoryOverview {
  /** The user's own memory switch is off. */
  paused: boolean;
  /** The user lets their Agents read each other's memory, and that of their
   * conversations without an Agent: read only (web/memory_fence.go). Off,
   * each conversation reads only its own. Absent from an older server. */
  read_global?: boolean;
  /** The caller may open the troubleshooting view (the notes manager). */
  inspect: boolean;
  scopes: MemoryOverviewScope[];
}

export type MemoryChangeKind = "add" | "update" | "describe" | "retire" | "conflict";

/** One change a memory consolidation proposes; nothing is written until accepted. */
export interface MemoryProposalItem {
  id: string;
  kind: MemoryChangeKind;
  path: string;
  type?: MemoryNoteType;
  description?: string;
  content?: string;
  before?: string;
  before_description?: string;
  reason?: string;
  /** What became of the change: written by the run (applied), left out on
   * purpose (skipped), the note changed meanwhile (stale), could not be
   * written (failed). accepted, rejected and expired are from the time
   * changes waited for a person. */
  status: "applied" | "skipped" | "stale" | "failed" | "accepted" | "rejected" | "expired";
}

export interface MemoryProposal {
  id: string;
  created_at: string;
  sessions: number;
  model: string;
  input_tokens: number;
  output_tokens: number;
  items: MemoryProposalItem[];
}

/** What an Agent's consolidations have cost and written. */
export interface MemoryConsolidationStats {
  runs: number;
  scheduled: number;
  failed: number;
  sessions_read: number;
  input_tokens: number;
  output_tokens: number;
  proposed: number;
  /** Written by the runs themselves, and left out by them on purpose. */
  applied?: number;
  skipped?: number;
  /** Decided by a person, from the time changes waited for one. */
  accepted: number;
  rejected: number;
  stale: number;
  not_written: number;
}

export interface MemoryConsolidationView {
  running: boolean;
  last_run_at?: string;
  last_error?: string;
  proposal?: MemoryProposal | null;
  automatic: boolean;
  stats?: MemoryConsolidationStats;
}

export interface MemoryNoteVersion {
  id: string;
  saved_at: string;
  type: MemoryNoteType;
  description?: string;
  content: string;
  origin: string;
  size_bytes: number;
}

export type ManagedMemoryNoteInput = Pick<MemoryNote, "path" | "type" | "content" | "description"> & {
  /** The version reviewed when editing began, rather than the latest catalog. */
  expected_modified?: string;
  create_only?: boolean;
};

export interface SkillPackageEntry {
  name: string;
  path: string;
  kind: "file" | "directory" | "symlink" | "other";
  size_bytes: number;
  previewable: boolean;
  expandable?: boolean;
  language?: string;
  media_type?: string;
  reason?: string;
}
export interface SkillPackageFiles {
  relative_path: string;
  entries: SkillPackageEntry[];
  truncated: boolean;
  limits: { max_entries: number; max_depth: number };
}

// ── Skill upload / session import-export / model settings ──────────────────

// One installed version of the same package that an incoming upload would
// replace — the confirm step shows these beside the incoming version.
export interface SkillUploadExistingVersion {
  skill_id: string;
  version: string;
  installed_at?: string;
  revoked?: boolean;
}

// The install result for one uploaded zip: the name the loader resolved and
// where the bundle landed. Warnings are the loader's diagnostics (collisions,
// oversize bodies) — informational, the install itself succeeded. A runtime
// package whose id is already installed at another version answers with
// status "confirm_replace" instead: nothing is installed until the user
// resolves the parked upload (replace / keep-old).
export interface SkillUploadResult {
  status?: 'installed' | 'confirm_replace' | 'kept_old';
  confirm_token?: string;
  incoming?: { id: string; version: string; name?: string };
  existing?: SkillUploadExistingVersion[];
  replaced_versions?: string[];
  name: string;
  path?: string;
  skill_ids?: string[];
  version?: string;
  warnings?: string[];
  /** Runtime-package readiness is supplied by the server after installation. */
  ready?: boolean;
  execution?: import('./skillTypes').SkillExecutionStatus;
  issues?: import('./skillTypes').SkillExecutionIssue[];
}

// The outcome of an import: what landed (with the ids the sidebar will show)
// and per-entry reasons for anything skipped.
export interface SessionImportResult {
  imported: number;
  session_ids: { id: string; title: string }[];
  skipped?: string[];
}

// One shared answer, as the creating dialog and the public /share page both
// read it. A snapshot, not a view: the conversation can continue or disappear
// and this stays what it was when the link was made.
/** One of a conversation's shares, as GET /api/sessions/{sid}/shares lists it. */
export interface SharedLink {
  id: string;
  /** The public path, "/share/<id>". */
  url: string;
  /** Epoch ms. */
  created_at: number;
  /** The question's first 200 characters; absent when it had no words. */
  question?: string;
}

export interface ShareEntry {
  id: string;
  title?: string;
  model?: string;
  created_at: number;
  session_id?: string;
  question?: string;
  answer: string;
  // The exchange's timeline projection — the same messages+results shape the
  // session view renders from, so the share page can show the work log, not
  // just the bare answer. Absent on shares created before snapshots carried
  // it; the page falls back to the question/answer layout for those.
  messages?: Message[];
  results?: Record<string, ToolResult>;
}

// One provider as the settings dialog sees it: the file's fields plus whether
// the key variable currently resolves server-side. The key itself is never
// sent: saved secrets are write-only (components/settings/savedSecret.ts).
export interface ConfigProviderInfo {
  name: string;
  base_url: string;
  key_env: string;
  base_url_env?: string;
  headers?: Record<string, string>;
  extra_body?: Record<string, unknown>;
  allow_insecure_http?: boolean;
  configured: boolean;
  /** The installation's stand-in provider: nothing is behind it. */
  placeholder?: boolean;
  /** Whether the environment pogo was started with gives key_env a value —
   *  the one a restart reads again. Only empty or not; absent without a key_env. */
  key_env_from_environment?: boolean;
}

// The providers.json shapes the settings page edits. Mirrors the server's
// strict decoder (config/file.go): unknown fields there are refused. The form
// has controls for only some of these; the rest it writes back as loaded
// (components/settings/carry.ts), so a field added here needs no form change
// to survive a save.
export interface ProviderFileEntry {
  base_url: string;
  key_env: string;
  base_url_env?: string;
  /** Extra request headers — a vendor gateway's proprietary switch. */
  headers?: Record<string, string>;
  /** Merged over the request body's top level — the body-side sibling of headers. */
  extra_body?: Record<string, unknown>;
  /** Explicit opt-in for plain http to a host that is neither https nor private. */
  allow_insecure_http?: boolean;
  /** Bounds one model request, in seconds; absent selects the client's default. */
  timeout_seconds?: number;
  /** Abandons a started response that then stays silent this long, in seconds. */
  stream_idle_timeout_seconds?: number;
  /** The stand-in an installation without keys ships so that pogo starts. */
  placeholder?: boolean;
}

export interface ModelFileEntry {
  compatibility?: {
    tool_calls?: "native" | "xml" | "json";
    tool_history?: "native" | "text";
    preserve_reasoning?: boolean;
    allow_mcp_aliases?: boolean;
    allow_text_preamble?: boolean;
  };
  id: string;
  provider: string;
  aliases?: string[];
  context_window?: number;
  working_window?: number;
  max_tokens?: number;
  subagent_model?: string;
  followup_model?: string;
  subagent?: boolean;
  /** Tri-state: absent means judge by the id, true/false override the guess. */
  vision?: boolean;
  /** What the model charges per million tokens; only the cost budget reads it. */
  price?: { input: number; output: number; cache_read?: number };
}

export interface ConfigFile {
  default?: string;
  /** The helper model that sees images on behalf of text-only ones. */
  vision_model?: string;
  providers?: Record<string, ProviderFileEntry>;
  models?: ModelFileEntry[];
}

export interface ConfigInfo {
  path: string;
  raw: string;
  file: ConfigFile | null;
  parse_error?: string;
  providers: ConfigProviderInfo[];
  default?: string;
}

export interface ConfigSaveResult {
  ok: boolean;
  warnings?: string[];
  default?: string;
  models?: number;
}

// What came back from a probe: ok=false with error covers transport failures
// (DNS, refused, timeout); ok=true wraps the gateway's own answer, truncated
// when a live stream hit the 64 KiB / deadline read cap.
export interface ConfigProbeResult {
  ok: boolean;
  status?: number;
  status_text?: string;
  content_type?: string;
  elapsed_ms?: number;
  body?: string;
  truncated?: boolean;
  error?: string;
  /** Set when the transport failed on the server's certificate: which way. */
  error_kind?: "cert_unknown_authority" | "cert_expired" | "cert_name";
}

/** Read-only metadata queries. These never save provider or model settings. */
export interface ConfigMetadataProbeRequest {
  name: string;
  /** The name the provider is saved under, when the form has renamed it:
   *  where the server finds the values the form holds as stand-ins. */
  saved_as?: string;
  base_url: string;
  key_env: string;
  key: string;
  model: string;
  headers: Record<string, string>;
  preset: "vllm" | "ollama-running" | "ollama-show" | "llamacpp";
}

// One graded question of the vision probe: the ask (options included), the
// letter that is true of the pixels, and what the model actually replied.
export interface VisionProbeQuestion {
  ask: string;
  options: string[];
  answer: string;
  reply: string;
  pass: boolean;
}

// The verdict on "does this model see images". "yes" only when every question
// was answered right; "no" when the replies missed; rejected means the
// endpoint refused image content outright; ok=false with error leaves the
// question open (bad key, timeout, non-image HTTP error).
export interface VisionProbeResult {
  ok: boolean;
  verdict?: "yes" | "no";
  rejected?: boolean;
  note?: string;
  elapsed_ms?: number;
  questions: VisionProbeQuestion[];
  error?: string;
}

// The probe's raw material, fetched for the curl preview: each question's ask
// and the inline data URL of its image, exactly as the request will carry it.
export interface VisionProbePreview {
  questions: { ask: string; image_url: string }[];
}

// ── Storage settings (prefs.json + the spill directory) ─────────────────────

// Prefs mirrors prefs.Prefs: the settings dialog's non-provider settings.
export interface Prefs {
  /** Days a spill file is kept; 0 disables automatic cleanup entirely. */
  spill_retention_days: number;
  /**
   * Runtime override of the interactive turn cap; 0 means unlimited.
   * Edited through PUT /api/max-turns, not the wholesale prefs save, so this
   * field survives every other sheet's save.
   */
  max_turns?: number;
  /**
   * Automatic memory distillation for interactive Agent sessions. Edited
   * through PUT /api/memory-auto; sessions read the live value at a run's
   * end, so the switch applies without a reload.
   */
  memory_auto?: boolean;
  /**
   * How long one execution of an Agent workflow may run, in minutes; absent
   * or 0 means the built-in default. Edited through PUT
   * /api/workflow-settings (the workflow page); the storage page's wholesale
   * save sends it back as it read it, so that save never moves it.
   */
  workflow_time_limit_minutes?: number;
  /** Concurrent delegated sessions, updated through PUT /api/assistant-settings. */
  assistant_max_running?: number;
}

// MaxTurnsInfo is GET /api/prefs's turns block and PUT /api/max-turns's
// answer: the override (0 = unlimited), the finite default offered when
// enabling a cap, and the cap runs use right now.
export interface MaxTurnsInfo {
  max_turns: number;
  flag: number;
  effective: number;
}

// SpillUsage is the spill directory's current cost — the number behind the
// dialog's "how much disk is this" line.
export interface SpillUsage {
  files: number;
  bytes: number;
  dir: string;
}

// SweepInfo is one completed sweep, automatic or the dialog's prune-now.
export interface SweepInfo {
  time: string;
  removed: number;
  bytes: number;
}

// PrefsInfo is GET /api/prefs. load_error is set when the prefs file cannot
// be read — the automatic sweep is paused then, and the section renders with
// the defaults anyway so the file can be fixed from the dialog.
export interface PrefsInfo {
  prefs: Prefs;
  spill: SpillUsage;
  turns: MaxTurnsInfo;
  last_sweep?: SweepInfo | null;
  load_error?: string;
}

// SpillPruneResult is POST /api/prefs/prune-spill's answer.
export interface SpillPruneResult {
  removed: number;
  bytes: number;
}

// Administrator-only, read-only browsing of the configured Spill directory.
// Paths are root-relative selectors, never arbitrary host file paths.
export interface SpillEntry {
  name: string;
  path: string;
  type: "directory" | "file";
  size: number;
  modified_at: string;
}

export interface SpillEntries {
  root: string;
  path: string;
  parent: string;
  read_only: true;
  exists: boolean;
  entries: SpillEntry[];
  offset: number;
  limit: number;
  next_offset: number | null;
  complete: boolean;
  truncated: boolean;
  skipped: number;
  scan_limit_reached: boolean;
}

export interface SpillFile {
  root: string;
  path: string;
  name: string;
  read_only: true;
  size: number;
  modified_at: string;
  offset: number;
  bytes: number;
  next_offset: number | null;
  complete: boolean;
  truncated: boolean;
  binary: boolean;
  encoding: "utf-8";
  content: string;
}

export interface RuntimeEnvironmentItem {
  name: string;
  kind: "command" | "python";
  group: string;
  version: string;
  mode: "" | "http" | "native" | "unknown";
  keywords: string;
  installed: boolean;
  container: "pogo-base" | "pogo-plugin-runtime";
  available_version?: string;
  private?: boolean;
}

export interface RuntimeEnvironmentInfo {
  checked_at: string;
  plugin_status: "ready" | "partial" | "disabled" | "offline";
  entries: RuntimeEnvironmentItem[];
}

// SandboxInfo is GET/PUT /api/sandbox's payload: the full containment state,
// not just the current setting — the dialog renders the consequences from it.
export interface SandboxInfo {
  /** The deployment's baseline (POGO_SANDBOX, degrade by default). */
  env_mode: "enforce" | "degrade" | "off";
  /** The runtime override, "" when none (the env decides). */
  override: "" | "enforce" | "degrade" | "off";
  /** What commands actually run under right now. */
  effective: "enforce" | "degrade" | "off";
  /** Whether commands really run confined at this moment. */
  active: boolean;
  /** Why the sandbox cannot be used (empty when it can). */
  unavailable?: string;
  /** Whether the probe got a private /proc. */
  proc: boolean;
  /**
   * How ordinary conversations' commands are kept apart on this host (Linux
   * only): each in its own boundary, one shared sandbox, none, or no commands
   * at all (a multi-account host where the boundary is unavailable).
   */
  isolation?: "session" | "shared" | "none" | "no_commands";
  /** Why conversations are not kept apart, when they are not. */
  isolation_reason?: string;
  /** Whether the sandbox allows network (POGO_SANDBOX_NET=1). */
  net: boolean;
}

export interface AssistantSettingsInfo {
  max_running: number;
  default_max_running: number;
  max_allowed: number;
}

// WorkflowSettingsInfo is GET/PUT /api/workflow-settings's payload: how long
// one execution of an Agent workflow may run, in minutes. An execution is a
// start, a "run again from the start" or "continue from where it stopped",
// or the stretch after "confirm and continue"; one that is already executing
// keeps the limit it started with.
export interface WorkflowSettingsInfo {
  /** The saved override; 0 means the default decides. */
  time_limit_minutes: number;
  /** The built-in limit (two hours). */
  default_minutes: number;
  /** The limit an execution starting now runs under. */
  effective_minutes: number;
  /** The largest override the server accepts (a day). */
  max_minutes: number;
}

// AttachmentPolicy is GET/PUT /api/attachments/policy's payload: the one
// allowlist the composer's door check, the picker's accept attribute and the
// server's saveAttachment gate all read, so the three cannot drift apart.
export interface AttachGroup {
  id: string;
  exts: string[];
}

export interface AttachmentPolicy {
  groups: AttachGroup[];
  default_exts: string[];
  /** The saved override; absent means the deployment default applies. */
  override?: string[];
  /** The effective list, sorted, dot-prefixed. */
  allowed_exts: string[];
  /** The effective per-file cap in MB (override resolved against the default). */
  max_mb: number;
  /** The saved cap override; absent/0 means the built-in default applies. */
  max_mb_override?: number;
  min_mb: number;
  cap_mb: number;
}

// ── MCP client settings (mcp.json) ──────────────────────────────────────────

// MCPServerConfig mirrors mcpclient/config.go's ServerConfig: one external MCP
// server — a command to run (stdio) or a URL to reach (streamable HTTP / the
// legacy SSE transport). Everything is optional in the file: enabled defaults
// to true, transport to "streamable", and the timeouts are defaulted and
// clamped server-side. The file never holds a credential — bearer_token_env
// names the environment variable, and env/header values may reference $VARs.
export interface MCPServerConfig {
  enabled?: boolean;
  command?: string;
  args?: string[];
  env?: Record<string, string>;
  cwd?: string;
  url?: string;
  transport?: "streamable" | "sse";
  headers?: Record<string, string>;
  bearer_token_env?: string;
  /** The literal token, mutually exclusive with bearer_token_env: it lands in
      mcp.json (0600) in plaintext, so the variable form stays the
      recommendation. A value starting with '$' or pure whitespace is
      rejected server-side. */
  bearer_token?: string;
  startup_timeout_ms?: number;
  tool_timeout_ms?: number;
  include_tools?: string[];
  exclude_tools?: string[];
  trust?: boolean;
  required?: boolean;
}

export interface MCPConfig {
  servers?: Record<string, MCPServerConfig>;
  /** The second section: this machine *as* an MCP server (the other
      direction). See MCPServeConfig. */
  server?: MCPServeConfig;
}

// MCPServeConfig mirrors the "server" section of mcp.json: how this agent
// serves others over /mcp and /sse. token and token_env are mutually
// exclusive; neither means no auth at all (a Bearer header is accepted but
// not required). enabled/token/policy are hot-applied on save; the quota
// fields need a restart (server_state.restart_required says when they have
// drifted from the running values).
export interface MCPServeConfig {
  enabled?: boolean;
  token_env?: string;
  token?: string;
  policy?: "" | "strict" | "standard" | "auto";
  /** Tool allowlist: plain names or a single trailing-* prefix (mal.*).
      Absent or empty exposes every builtin + skill tool — never forwards or
      runtime skill packages, which are exposed only when explicitly
      matched. Hot-applied on save. */
  include_tools?: string[];
  max_concurrent?: number;
  submit_rpm?: number;
  max_waits?: number;
}

// MCPServerState is GET /api/mcp's server_state: the *effective* runtime
// state of the serving half. source says where the effective config comes
// from — "env" means the POGO_MCP* variables have taken over and editing the
// file changes nothing (the form disables itself then).
export interface MCPServerState {
  enabled: boolean;
  token_required: boolean;
  policy: string;
  source: "env" | "file" | "default";
  restart_required: boolean;
  endpoints: string[];
  /** The effective tool allowlist (absent/empty = every builtin + skill
      tool exposed, forwards and runtime packages only when explicitly
      matched). */
  include_tools?: string[];
}

// MCPServeCatalog is GET /api/mcp's serve_catalog: every tool this machine
// could expose as an MCP server, grouped for the serve sheet's check tree
// (components/mcpServePicker.ts). Absent on older backends — the sheet falls
// back to the comma box then.
export interface MCPServeCatalogTool {
  name: string;
  title: string;
}

export interface MCPServeCatalogSkill extends MCPServeCatalogTool {
  /** Only registered skills are real tools; the picker drops the rest. */
  registered: boolean;
}

export interface MCPServeCatalogForward {
  /** The exposed name the allowlist matches: "<server>.<tool>"
      (filesystem.read_file). */
  name: string;
  /** The tool's name on the remote server. */
  remote: string;
  title: string;
  description: string;
  read_only: boolean;
}

export interface MCPServeCatalogServer {
  name: string;
  /** The pool's live state ("connected" …); anything else greys the group
      out in the picker. */
  state: string;
  tools: MCPServeCatalogForward[];
}

// MCPServeCatalogRuntime is one installed runtime skill package (a packed
// skill bundle). Its tools are exposed under skill_<package>_* names and,
// like forwards, are opt-in: an empty include_tools does NOT expose them.
export interface MCPServeCatalogRuntimeTool {
  /** The exposed name the allowlist matches ("skill_malware_sample_search"). */
  name: string;
  /** The original contract id ("malware.sample.search"). */
  contract: string;
  title?: string;
  description?: string;
  read_only?: boolean;
  /** The tool needs sample files pre-uploaded via the builtin
      skill_upload_file. */
  file_inputs?: boolean;
  /** Output artifacts are fetched back via the builtin skill_read_artifact. */
  writes_artifacts?: boolean;
}

export interface MCPServeCatalogRuntime {
  /** "rs_<digest>" — the installed package's catalog identity. */
  id: string;
  name: string;
  package_name: string;
  version: string;
  /** The package's lifecycle ("available" | "revoked" | "unavailable" |
      "needs_configuration"); anything but "available" greys the group out. */
  state: string;
  tools: MCPServeCatalogRuntimeTool[];
}

export interface MCPServeCatalog {
  builtin: MCPServeCatalogTool[];
  skills: MCPServeCatalogSkill[];
  servers: MCPServeCatalogServer[];
  /** Installed runtime skill packages. Absent on older backends — the
      picker's runtime section then does not render at all. When present,
      builtin also carries the skill_upload_file / skill_read_artifact
      helper rows. */
  runtime?: MCPServeCatalogRuntime[];
}

// MCPServerStatus is the connection pool's live view of one server
// (mcpclient.Status). A disabled server keeps no connection, so it never
// appears in this list; last_error is cleared on a successful connect.
export interface MCPServerStatus {
  name: string;
  state: "connecting" | "connected" | "disconnected";
  tools: number;
  last_error?: string;
  protocol_version?: string;
  server_name?: string;
  server_version?: string;
  instructions?: string;
  since: string;
}

// MCPInfo is GET /api/mcp's payload (and PUT's answer): the file's parsed
// content beside the pool's per-server status. load_error is set when
// mcp.json cannot be read — the editor still renders with the empty config,
// because a broken file is exactly when the editor is needed. server_state is
// the serving half's effective runtime state (absent on older backends).
export interface MCPInfo {
  path: string;
  config: MCPConfig;
  load_error?: string;
  status: MCPServerStatus[];
  server_state?: MCPServerState;
  /** The exposable-tool catalog for the serve sheet's picker (absent on
      older backends). */
  serve_catalog?: MCPServeCatalog;
}

// MCPProbeResult is POST /api/mcp/probe's answer: a trial connect of one
// entry, never joining the pool. A connect failure is ok:false carrying the
// reason, not an HTTP error. tools are the server-side names that passed the
// entry's include/exclude filter.
export interface MCPProbeResult {
  ok: boolean;
  tools?: string[];
  /**
   * Tools that pass the filter but would not survive the pool's wrapper
   * validation, with the reason — the same skip the pool otherwise only
   * logs. Absent when everything reported also registers.
   */
  unregistrable?: { name: string; reason: string }[];
  server_name?: string;
  server_version?: string;
  protocol_version?: string;
  error?: string;
}

// StarterCard is one card on the empty conversation. The content comes from a
// skill's starters.json, so the deployment decides what its agent is for; the
// server has already validated that exactly one action is present, that the icon
// is a known name, and that a panel card names a registered panel.
export interface StarterCard {
  icon?: string;
  title: string;
  label?: string;
  /** Put this text in the composer. Mutually exclusive with panel. */
  prompt?: string;
  parts?: MessageInputPart[];
  input_layout?: InputLayout;
  /** Open this dock panel. */
  panel?: string;
  /** Hash route inside the panel, e.g. "#/clusters". */
  at?: string;
}

// FollowupGroup offers the next step after a turn. `when` is matched against
// what the last turn did (its tool calls and reply); no match shows nothing.
export interface FollowupGroup {
  when: string[];
  chips: StarterCard[];
}

export interface Starters {
  /** CAS of the effective homepage source, including deployment defaults. */
  revision?: string;
  heading?: string;
  /** Send a prompt card on click instead of filling the composer. */
  send?: boolean;
  cards: StarterCard[];
  followups?: FollowupGroup[];
  /** True when a user-edited set (POGO_STARTERS_FILE) overrides the skill's. */
  custom?: boolean;
}

// PanelInfo is an external web app registered with -web-panel. path is the
// same-origin prefix the iframe loads (/panels/<name>/); the backend URL is
// never exposed to the page.
export interface PanelInfo {
  name: string;
  path: string;
  entry?: string;
  proxy_mode?: "compat" | "passthrough";
}

export interface ModelInfo {
  sees_images?: boolean;
  id: string;
  provider: string;
  aliases?: string[];
  context_window: number;
  configured: boolean;
  /**
   * The model a read-only subagent of this one runs, from ~/.pogo/providers.json.
   * Worth showing because it is the one catalogue entry that changes what happens
   * without anyone naming it at a prompt.
   */
  subagent_model?: string;
  /**
   * Which environment variable to set, sent only when `configured` is false. The
   * terminal prints its own hint; a browser cannot, so the server names it.
   */
  key_env?: string;
  /**
   * A model of the stand-in provider an installation without keys ships
   * (`"placeholder": true` in providers.json). It is not configured, and the
   * pages say "no model connected yet" rather than "a key is missing".
   */
  placeholder?: boolean;
}

export const emptyLive = (): Live => ({
  active: false,
  pending_tools: [],
  pending_gates: [],
  pending_user_inputs: [],
});

// --- Workspace file panel (web-ui-design.md §16) ---------------------------

export interface FileEntry {
  name: string;
  dir: boolean;
  size: number;
  mtime_ms: number;
  hidden?: boolean;
}

export interface FilesResponse {
  path: string;
  entries: FileEntry[];
  truncated: boolean;
}

// FileContent has two shapes: binary files report {binary, mime, size} only;
// text files carry {text, truncated, ...}. The presence of `binary` is the
// discriminant.
export interface FileContent {
  path: string;
  binary?: boolean;
  mime?: string;
  text?: string;
  truncated?: boolean;
  truncated_by?: "lines" | "bytes" | "";
  size: number;
  mtime_ms?: number;
}

// FileRender is the server's docx/xlsx → markdown conversion for the preview
// tab — the two attachment kinds a browser cannot show on its own.
export interface FileRender {
  path: string;
  text: string;
  truncated: boolean;
}

// A short-lived, read-only capability for a workspace HTML entry and its
// relative project assets. These URLs carry no Pogo account/session token.
export interface WorkspaceHTMLPreview {
  id: string;
  url: string;
  browser_url: string;
  expires_at: string;
  read_only: true;
  path: string;
  project_root: string;
}

// --- Workspace-level changes (journal-backed, web-ui-design.md §16 M4) -----

export interface TurnChangeFile {
  path: string;
  status: "A" | "M" | "D";
  /** Negative counts mean line statistics are unavailable. */
  added: number;
  removed: number;
  source: "tool" | "workspace";
  canUndo: boolean;
}

export interface TurnChanges {
  available: boolean;
  files: TurnChangeFile[];
  truncated?: boolean;
}

export interface TurnChangeDiff {
  patch: string;
  binary?: boolean;
  truncated?: boolean;
}

export interface FileIndexResponse {
  paths: string[];
  capped: boolean;
}

export interface SessionFileLinkCandidate {
  path: string;
  relative_path: string;
  name: string;
}

export interface SessionFileLinkResolution {
  status: "exact" | "unique" | "ambiguous" | "not_found" | "incomplete";
  candidates: SessionFileLinkCandidate[];
  complete: boolean;
}

// ── Scheduled jobs (the clock panel, web/scheduleapi.go) ────────────────────

// ScheduleJob is one row of the panel: the stored job plus next_run (null
// when the server cannot compute one — disabled, or an every-job that never
// ran) and running (a run-now from this server is in flight).
export interface ScheduleJob {
  id: string; title?: string; revision?: number; prompt: string; workdir: string;
  agent_id?: string; agent_name?: string; agent_model?: string; workflow_id?: string;
  parts?: MessageInputPart[]; input_layout?: InputLayout; source_session_id?: string;
  continue_session_id?: string;
  kind: "cron" | "every" | "at"; cron?: string; every_sec?: number; at?: string;
  timezone?: string; effective_timezone?: string; effective_timezone_label?: string;
  max_turns?: number; budget_usd?: number; model?: string; expires_at?: string;
  /** Missing fields preserve a previously saved task's bounded/standard policy. */
  turn_limit_mode?: "unlimited" | "limited" | "legacy";
  approval_mode?: PolicyMode;
  enabled: boolean; created_at: string; last_run_at?: string; last_run_status?: "" | "ok" | "error" | "skipped";
  last_run_duration_sec?: number; consecutive_failures?: number; session_id?: string;
  last_error?: string; last_summary?: string; result_url?: string; availability_error?: string;
  running_session_id?: string; running_result_url?: string; waiting_human?: boolean;
  next_run: string | null; running?: boolean;
}
export interface ScheduleJobsInfo {
  dir: string; backend: string; jobs: ScheduleJob[];
  server_timezone?: string; server_timezone_label?: string; current_time?: string;
}
export interface ScheduleJobCreate {
  agent_id?: string; title?: string; prompt: string; parts?: MessageInputPart[];
  input_layout?: InputLayout; source_session_id?: string; continue_session?: boolean; timezone?: string;
  /** Legacy operator fields, never sent for Agent tasks. */
  workdir?: string; name?: string;
  kind: "cron" | "every" | "at"; cron?: string; every_sec?: number; at?: string;
  max_turns?: number; budget_usd?: number; expires_at?: string;
  turn_limit_mode?: "unlimited" | "limited" | "legacy";
  approval_mode?: PolicyMode;
}
export interface ScheduleJobUpdate extends ScheduleJobCreate { revision: number }
export interface ScheduleRunRecord {
  ts: string; trigger: "scheduled" | "manual"; session_id?: string;
  status: "ok" | "error" | "skipped"; duration_sec: number;
  end_reason?: string; error?: string; summary?: string; model?: string;
  agent_revision?: number | string; result_url?: string;
}
export interface ScheduleRunsInfo { runs: ScheduleRunRecord[]; log_tail: string[]; log_path: string }

export type MCPLogOutcome = "ok" | "error" | "unknown";

// MCPCallLog is one recorded MCP endpoint hit (GET /api/mcplog). diag_code
// maps to problem/fix copy in the mcpLogs i18n namespace; the server never
// sends localized text.
export interface MCPCallLog {
  id?: number;
  ts: number;
  req_id: string;
  transport: "streamable" | "sse";
  http_method: string;
  jsonrpc_method?: string;
  tool?: string;
  session_id?: string;
  protocol_version?: string;
  client_name?: string;
  status: number;
  duration_ms: number;
  req_bytes?: number;
  req_head?: string;
  resp_body?: string;
  resp_truncated?: boolean;
  remote_addr?: string;
  verdict: "ok" | "rejected" | "error";
  stage?: string;
  diag_code?: string;
  /** JSON-RPC response outcome; absent for non-RPC requests and old records. */
  proto_outcome?: MCPLogOutcome;
  /** tools/call result only. A truncated or missing response is unknown. */
  tool_outcome?: MCPLogOutcome;
}

// MCPLogStats aggregates the persistent history for the panel header.
export interface MCPLogStats {
  ring_len: number;
  total: number;
  by_verdict: Record<string, number>;
  by_transport: Record<string, number>;
  rejected_24h: number;
  dropped: number;
}

/** What came of the last notification sent to the account's webhook (web/notify_webhook.go). */
export interface NotifyWebhookStatus {
  at?: number;
  ok: boolean;
  code?: number;
  errcode?: number;
  message?: string;
  /** admin_only: a generic address whose account is an admin no longer; nothing was sent. */
  problem?: "unreachable" | "not_public" | "rejected" | "refused" | "admin_only";
  failures?: number;
  disabled?: boolean;
}

/** The account's webhook as the page may see it: never the address or the secret. */
export interface NotifyWebhookView {
  available: boolean;
  configured: boolean;
  preset?: NotifyWebhookPreset;
  host?: string;
  tail?: string;
  has_secret?: boolean;
  kinds: { waiting: boolean; finished: boolean };
  with_title: boolean;
  status: NotifyWebhookStatus;
  generic_allowed: boolean;
}

export type NotifyWebhookPreset = "feishu" | "dingtalk" | "wecom" | "generic";

export interface NotifyWebhookInput {
  preset: NotifyWebhookPreset;
  /** Left out to keep the saved address (the kinds or the title changed). */
  url?: string;
  /** Left out to keep the saved secret; "" clears it. */
  secret?: string;
  kinds: { waiting: boolean; finished: boolean };
  with_title: boolean;
  locale: string;
  origin: string;
  time_zone: string;
  utc_offset: number;
}

