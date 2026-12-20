/**
 * One MCP server entry of mcp.json as the form sees it, and back again.
 *
 * Pure and Vue-free. The store (useMcpSettings.ts) holds the rows; this module
 * is the only place that knows which of an entry's fields the form models —
 * and that the rest must survive a save (carry.ts).
 */
import type { MCPServerConfig } from "@/api/types";
import { MCP_ENV_NAME_RE, MCP_NAME_RE, MCP_TOOL_PATTERN_RE } from "../mcpImport";
import { unmodeled, type Unmodeled } from "./carry";

// One row of the form: the file's fields, with the editing-friendly shapes —
// env/headers as ordered pairs (a Record's order is invisible to the user),
// args one per line, the tool filters comma-separated. kind is form-only: it
// picks which half of the fields a save sends, derived from command/url on
// load.
export interface MCPRow {
  name: string;
  kind: "stdio" | "http";
  enabled: boolean;
  command: string;
  argsText: string;
  env: { k: string; v: string }[];
  cwd: string;
  url: string;
  transport: "streamable" | "sse";
  headers: { k: string; v: string }[];
  // The bearer auth's two mutually exclusive shapes: bearerMode picks which
  // field a save sends (the other is dropped, so the pair can never ship
  // together and earn the server's 400). Form-only, like kind.
  bearerMode: "env" | "direct";
  bearerTokenEnv: string;
  /** The token as typed — or, for one that is saved, its stand-in
   *  (savedSecret.ts): the server never sends a saved token back. */
  bearerToken: string;
  startupTimeoutMs: number | undefined;
  toolTimeoutMs: number | undefined;
  includeText: string;
  excludeText: string;
  trust: boolean;
  required: boolean;
  /** The entry's fields this form has no control for. */
  rest: Unmodeled;
}

// The name/endpoint/filter rules live in mcpImport.ts (shared with the JSON
// importer, so form and importer cannot drift apart).

const SERVER_FIELDS = [
  "enabled", "command", "args", "env", "cwd", "url", "transport", "headers", "bearer_token_env", "bearer_token",
  "startup_timeout_ms", "tool_timeout_ms", "include_tools", "exclude_tools", "trust", "required",
] as const;

export function blankMCPRow(): MCPRow {
  return {
    name: "", kind: "stdio", enabled: true, command: "", argsText: "", env: [], cwd: "",
    url: "", transport: "streamable", headers: [], bearerMode: "env", bearerTokenEnv: "", bearerToken: "",
    startupTimeoutMs: undefined, toolTimeoutMs: undefined, includeText: "", excludeText: "",
    trust: false, required: false, rest: {},
  };
}

export function rowFromMCPConfig(name: string, sc: MCPServerConfig): MCPRow {
  return {
    name,
    kind: sc.url ? "http" : "stdio",
    enabled: sc.enabled ?? true,
    command: sc.command ?? "",
    argsText: (sc.args ?? []).join("\n"),
    env: Object.entries(sc.env ?? {}).map(([k, v]) => ({ k, v })),
    cwd: sc.cwd ?? "",
    url: sc.url ?? "",
    transport: sc.transport === "sse" ? "sse" : "streamable",
    headers: Object.entries(sc.headers ?? {}).map(([k, v]) => ({ k, v })),
    bearerMode: sc.bearer_token ? "direct" : "env",
    bearerTokenEnv: sc.bearer_token_env ?? "",
    bearerToken: sc.bearer_token ?? "",
    startupTimeoutMs: sc.startup_timeout_ms || undefined,
    toolTimeoutMs: sc.tool_timeout_ms || undefined,
    includeText: (sc.include_tools ?? []).join(", "),
    excludeText: (sc.exclude_tools ?? []).join(", "),
    trust: !!sc.trust,
    required: !!sc.required,
    rest: unmodeled(sc, SERVER_FIELDS),
  };
}

// buildMCPServer projects a row back onto the file's shape: only set fields,
// and only the half of the form the kind switch governs — the strict decoder
// rejects the wrong half's fields on the other kind.
export function buildMCPServer(r: MCPRow): MCPServerConfig {
  const sc: MCPServerConfig = { ...r.rest };
  if (!r.enabled) sc.enabled = false;
  if (r.kind === "stdio") {
    sc.command = r.command.trim();
    const args = r.argsText
      .split("\n")
      .map((s) => s.trim())
      .filter(Boolean);
    if (args.length) sc.args = args;
    const env: Record<string, string> = {};
    for (const e of r.env) {
      if (e.k.trim()) env[e.k.trim()] = e.v; // value kept verbatim, spaces included
    }
    if (Object.keys(env).length) sc.env = env;
    if (r.cwd.trim()) sc.cwd = r.cwd.trim();
  } else {
    sc.url = r.url.trim();
    if (r.transport === "sse") sc.transport = "sse"; // absent means streamable
    const headers: Record<string, string> = {};
    for (const h of r.headers) {
      if (h.k.trim()) headers[h.k.trim()] = h.v;
    }
    if (Object.keys(headers).length) sc.headers = headers;
    // The bearer form the mode switch selected; the other's field is never
    // sent (the two are mutually exclusive server-side).
    if (r.bearerMode === "direct") {
      const tok = r.bearerToken.trim();
      if (tok) sc.bearer_token = tok;
    } else if (r.bearerTokenEnv.trim()) {
      sc.bearer_token_env = r.bearerTokenEnv.trim();
    }
  }
  if (r.startupTimeoutMs) sc.startup_timeout_ms = r.startupTimeoutMs;
  if (r.toolTimeoutMs) sc.tool_timeout_ms = r.toolTimeoutMs;
  const include = r.includeText.split(",").map((s) => s.trim()).filter(Boolean);
  const exclude = r.excludeText.split(",").map((s) => s.trim()).filter(Boolean);
  if (include.length) sc.include_tools = include;
  if (exclude.length) sc.exclude_tools = exclude;
  if (r.trust) sc.trust = true;
  if (r.required) sc.required = true;
  return sc;
}

/** The one-line "what it is" of an entry: its command line, or its address. */
export function mcpSummary(r: MCPRow): string {
  if (r.kind === "stdio") {
    const args = r.argsText.split("\n").map((s) => s.trim()).filter(Boolean).join(" ");
    return `stdio: ${r.command}${args ? " " + args : ""}`;
  }
  return `${r.url.startsWith("https:") ? "https" : "http"}: ${r.url}`;
}

/** The fields of mcp.json's top level beyond the two sections the pages edit. */
export function mcpFileRest(config: unknown): Unmodeled {
  return unmodeled(config, ["servers", "server"]);
}

const SERVE_FIELDS = ["enabled", "token", "token_env", "policy", "include_tools", "max_concurrent", "submit_rpm", "max_waits"] as const;

/** The fields of the serve section the serving form has no control for. */
export function serveRest(section: unknown): Unmodeled {
  return unmodeled(section, SERVE_FIELDS);
}

// ── What is wrong with a draft ───────────────────────────────────────────────

/** What keeps a draft from being saved, by the field to say it under. */
export interface McpDraftProblems {
  name?: "rule" | "taken";
  url?: "needed" | "bad";
  command?: "needed";
  tokenEnv?: "bad";
  token?: "bad" | "needed";
  /** The first entry of a tool filter that is not a name or a prefix.* */
  include?: string;
  exclude?: string;
}

function badToolPattern(text: string): string | undefined {
  return text.split(",").map((s) => s.trim()).filter(Boolean).find((pattern) => !MCP_TOOL_PATTERN_RE.test(pattern));
}

/**
 * The checks a save applies, the same ones the server will: a name that can
 * be a key, the half of the form its kind governs filled in, a token that is
 * a token and a variable that is a name, tool filters the pool can match.
 * `taken` is the names already in use, checked only for a new entry (an
 * existing one keeps its own).
 */
export function draftProblems(r: MCPRow, options: { isNew: boolean; taken: ReadonlySet<string> }): McpDraftProblems {
  const problems: McpDraftProblems = {};
  const name = r.name.trim();
  if (!MCP_NAME_RE.test(name)) problems.name = "rule";
  else if (options.isNew && options.taken.has(name)) problems.name = "taken";
  if (r.kind === "stdio") {
    if (!r.command.trim()) problems.command = "needed";
  } else {
    const url = r.url.trim();
    if (!url) problems.url = "needed";
    else if (!/^https?:\/\//.test(url)) problems.url = "bad";
    if (r.bearerMode === "direct") {
      // A literal token: never a $-reference (that is the variable's job),
      // never blank — the server refuses both. And never empty: "a token typed
      // here" with nothing typed would save as no sign-in at all, and take a
      // saved token with it; that choice has its own name in the list.
      const token = r.bearerToken;
      if (!token) problems.token = "needed";
      else if (token.startsWith("$") || !token.trim()) problems.token = "bad";
    } else if (r.bearerTokenEnv.trim() && !MCP_ENV_NAME_RE.test(r.bearerTokenEnv.trim())) {
      problems.tokenEnv = "bad";
    }
  }
  const include = badToolPattern(r.includeText);
  if (include) problems.include = include;
  const exclude = badToolPattern(r.excludeText);
  if (exclude) problems.exclude = exclude;
  return problems;
}
