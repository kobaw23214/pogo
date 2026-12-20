// The "this machine as an MCP server" section of the MCP sheet (the UI lives
// in settings/McpServePage.vue): the row↔config projection for mcp.json's "server"
// section, pure and Vue-free so the mutex and the validation rules are
// testable — see mcpServe.test.ts.
//
// Same stance as the client side's bearerMode: the token's three states (off
// / environment variable / literal) map onto two mutually exclusive fields in
// exactly one place — the projection — so a save can never ship both.

import type { MCPServeConfig, MCPServerState } from "@/api/types";
import { MCP_ENV_NAME_RE, MCP_TOOL_PATTERN_RE } from "./mcpImport";

export type ServeTokenMode = "off" | "env" | "direct";

// One row of the serve form: the section's fields, with the token pair folded
// into a mode plus one value each way. policy "" means the default
// ("standard"); the quota fields are undefined when left empty (the server's
// defaults: 8 / 60 / 32).
export interface MCPServeRow {
  enabled: boolean;
  tokenMode: ServeTokenMode;
  tokenEnv: string;
  token: string;
  policy: "" | "strict" | "standard" | "auto";
  /** The tool allowlist, comma-separated in the form (mal.*, agent_task_status);
      empty exposes every tool. */
  includeText: string;
  maxConcurrent: number | undefined;
  submitRpm: number | undefined;
  maxWaits: number | undefined;
}

// serveTokenMode infers the form's initial radio from a loaded section: a
// literal token wins over a variable name (it is the more explicit choice),
// neither means auth is off.
export function serveTokenMode(sc?: MCPServeConfig): ServeTokenMode {
  if (sc?.token) return "direct";
  if (sc?.token_env) return "env";
  return "off";
}

export function rowFromServeConfig(sc?: MCPServeConfig): MCPServeRow {
  return {
    enabled: sc?.enabled ?? false,
    tokenMode: serveTokenMode(sc),
    tokenEnv: sc?.token_env ?? "",
    token: sc?.token ?? "",
    policy: sc?.policy ?? "",
    includeText: (sc?.include_tools ?? []).join(", "),
    maxConcurrent: sc?.max_concurrent || undefined,
    submitRpm: sc?.submit_rpm || undefined,
    maxWaits: sc?.max_waits || undefined,
  };
}

// buildServeConfig projects a row back onto the section's shape. enabled is
// always written: the section defaults to off, and a saved "off" must not
// read as "unset". Only the mode's token field is emitted — never both.
export function buildServeConfig(r: MCPServeRow): MCPServeConfig {
  const sc: MCPServeConfig = { enabled: r.enabled };
  if (r.tokenMode === "env" && r.tokenEnv.trim()) sc.token_env = r.tokenEnv.trim();
  if (r.tokenMode === "direct" && r.token.trim()) sc.token = r.token.trim();
  if (r.policy) sc.policy = r.policy;
  const include = r.includeText.split(",").map((s) => s.trim()).filter(Boolean);
  if (include.length) sc.include_tools = include;
  if (r.maxConcurrent) sc.max_concurrent = r.maxConcurrent;
  if (r.submitRpm) sc.submit_rpm = r.submitRpm;
  if (r.maxWaits) sc.max_waits = r.maxWaits;
  return sc;
}

/** What keeps the serving form from being saved, by the field to say it under. */
export interface ServeRowProblems {
  tokenEnv?: "needed" | "bad";
  token?: "needed" | "bad";
  /** The first allowlist entry the server would refuse. */
  include?: string;
}

// serveRowProblems: the same checks the client side applies — a variable
// must be a *name*, a literal must not be a $-reference nor blank, and the
// allowlist takes plain names or a single trailing-* prefix (the server
// rejects any other glob). A way to sign in that was chosen but left empty is
// a problem too: it would save as no sign-in at all, the endpoints open to
// anyone, while the form still read "token". "No sign-in" is its own choice.
export function serveRowProblems(r: MCPServeRow): ServeRowProblems {
  const problems: ServeRowProblems = {};
  if (r.tokenMode === "env") {
    const name = r.tokenEnv.trim();
    if (!name) problems.tokenEnv = "needed";
    else if (!MCP_ENV_NAME_RE.test(name)) problems.tokenEnv = "bad";
  } else if (r.tokenMode === "direct") {
    const tok = r.token;
    if (!tok) problems.token = "needed";
    else if (tok.startsWith("$") || !tok.trim()) problems.token = "bad";
  }
  const include = r.includeText.split(",").map((s) => s.trim()).filter(Boolean).find((p) => !MCP_TOOL_PATTERN_RE.test(p));
  if (include) problems.include = include;
  return problems;
}

// ServeStatusParts is the status line's raw material, flattened and
// defaulted so the component only composes i18n text from it. policy falls
// back to "standard" (the backend's default), source to "default" when the
// backend does not say.
export interface ServeStatusParts {
  on: boolean;
  tokenRequired: boolean;
  policy: string;
  source: "env" | "file" | "default";
  restart: boolean;
  endpoints: string[];
}

export function serveStatusParts(st?: MCPServerState | null): ServeStatusParts {
  return {
    on: !!st?.enabled,
    tokenRequired: !!st?.token_required,
    policy: st?.policy || "standard",
    source: st?.source ?? "default",
    restart: !!st?.restart_required,
    endpoints: st?.endpoints ?? [],
  };
}
