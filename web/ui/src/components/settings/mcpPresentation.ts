/**
 * What the MCP page says about a connection: where it leads, and how it is
 * doing. Pure — the saved entry and the pool's status in, a state and message
 * keys out — so every state can be tested without a page.
 *
 * The states are the pool's own (mcpclient/pool.go): a server is connecting,
 * connected or disconnected, with the last error when there is one; a server
 * switched off has no connection at all. Nothing is added to them here. In
 * particular there is no "needs sign-in": the pool has no sign-in to offer,
 * and a server that turns the token away is a server that is not connected,
 * for the reason it gives.
 */
import type { MCPServerStatus } from "@/api/types";
import type { MCPRow } from "./mcpRows";

export type ConnectionState =
  /** Switched off: kept in the file, not connected to. */
  | { kind: "off" }
  | { kind: "connecting" }
  /** Connected. `stale` is set when the tool list could not be refreshed and
   *  the last good one is still in use. */
  | { kind: "connected"; tools: number; stale?: McpReason }
  /** Not connected. `reason` is absent when the pool gave none (it is not
   *  running, or has not got to this server yet). */
  | { kind: "down"; reason?: McpReason };

export interface McpReason {
  /** The message key under mcpSettings, or "" to show `detail` as it is. */
  key: string;
  params: Record<string, string>;
  /** The error in the pool's own words. */
  detail: string;
}

const REASONS: readonly [RegExp, string, string?][] = [
  // exec: "uvx": executable file not found in $PATH
  [/exec: "([^"]+)": executable file not found/, "downNoCommand", "command"],
  [/fork\/exec ([^:]+): no such file or directory/, "downNoCommand", "command"],
  // bearer_token_env names $WIKI_TOKEN, which is not set in the environment
  [/bearer_token_env names \$(\w+), which is not set/, "downNoTokenVar", "name"],
  [/no such host|server misbehaving/i, "downDns"],
  [/connection refused|connection reset|network is unreachable|no route to host/i, "downRefused"],
  [/deadline exceeded|timed? ?out/i, "downTimeout"],
  [/x509|certificate|tls:/i, "downTls"],
  [/\b40[13]\b|unauthorized|forbidden/i, "downAuth"],
  [/\b404\b|not found/i, "downNotFound"],
  [/^connection lost$/i, "downLost"],
];

/** A pool error as a reason a person can act on, when it is one we know. */
export function explainMcpError(error: string): McpReason {
  for (const [pattern, key, param] of REASONS) {
    const match = pattern.exec(error);
    if (match) return { key, params: param ? { [param]: match[1] } : {}, detail: error };
  }
  return { key: "", params: {}, detail: error };
}

// Launchers that fetch the server they start, every time, from a public
// registry: npm's, PyPI or Bun's. One word, or a word and its subcommand.
const LAUNCHERS = new Set(["npx", "uvx", "bunx", "pnpx"]);
const LAUNCHER_SUBCOMMANDS: Record<string, string> = { pipx: "run", pnpm: "dlx", yarn: "dlx", npm: "exec", bun: "x" };

/**
 * The launcher a command connection starts its server with, when it is one
 * that downloads the server each time it starts — `npx -y`, `uvx`, `pipx run`
 * and the like — or "". Without the internet those never start (board 65,
 * docs/design/offline-readiness.md section 7), and the main image has no npx
 * at all; the page says so instead of only "not connected".
 */
export function downloadLauncher(row: Partial<Pick<MCPRow, "kind" | "command" | "argsText">>): string {
  if (row.kind === "http") return "";
  const name = (row.command ?? "").trim().split(/[\\/]/).pop()?.toLowerCase().replace(/\.(cmd|exe)$/, "") ?? "";
  if (LAUNCHERS.has(name)) return name;
  const sub = LAUNCHER_SUBCOMMANDS[name];
  const first = (row.argsText ?? "").split("\n").map((line) => line.trim()).find(Boolean);
  return sub && first === sub ? `${name} ${sub}` : "";
}

/** How one connection is doing, from its saved entry and the pool's status. */
export function connectionState(row: Pick<MCPRow, "enabled"> & Partial<Pick<MCPRow, "kind" | "command" | "argsText">>, status?: MCPServerStatus): ConnectionState {
  if (!row.enabled) return { kind: "off" };
  if (!status) return { kind: "down" };
  if (status.state === "connected") {
    // A connected session can carry an error: the tool list failed to refresh.
    return { kind: "connected", tools: status.tools, ...(status.last_error ? { stale: explainMcpError(status.last_error) } : {}) };
  }
  if (status.state === "connecting") return { kind: "connecting" };
  // A server started through a launcher that downloads it: that is what to
  // say, whatever the process said on its way out (it is in the detail).
  const launcher = downloadLauncher(row);
  if (launcher) return { kind: "down", reason: { key: "downDownloads", params: { command: launcher }, detail: status.last_error ?? "" } };
  return { kind: "down", ...(status.last_error ? { reason: explainMcpError(status.last_error) } : {}) };
}

/** Where a connection leads, in one line: the command it runs, or the host it calls. */
export function connectionTarget(row: Pick<MCPRow, "kind" | "command" | "argsText" | "url">): { kind: "command" | "url"; text: string } {
  if (row.kind === "stdio") {
    const args = row.argsText.split("\n").map((s) => s.trim()).filter(Boolean);
    return { kind: "command", text: [row.command.trim(), ...args].filter(Boolean).join(" ") };
  }
  const url = row.url.trim();
  try {
    return { kind: "url", text: new URL(url).host || url };
  } catch {
    return { kind: "url", text: url };
  }
}
