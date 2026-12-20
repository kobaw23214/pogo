import { describe, expect, it } from "vitest";
import type { MCPServerConfig } from "@/api/types";
import { blankMCPRow, buildMCPServer, draftProblems, mcpFileRest, mcpSummary, rowFromMCPConfig, serveRest } from "./mcpRows";
import { SAVED_SECRET } from "./savedSecret";

/** One entry of each kind using every field mcpclient.ServerConfig has. */
const STDIO: MCPServerConfig = {
  enabled: false,
  command: "npx",
  args: ["-y", "@modelcontextprotocol/server-filesystem", "/srv/work"],
  env: { API_KEY: "$FS_KEY" },
  cwd: "/srv",
  startup_timeout_ms: 15000,
  tool_timeout_ms: 60000,
  include_tools: ["read_*"],
  exclude_tools: ["read_secret"],
  trust: true,
  required: true,
};
const HTTP: MCPServerConfig = {
  url: "https://mcp.example.com/mcp",
  transport: "sse",
  headers: { "X-Team": "ops" },
  bearer_token_env: "MCP_TOKEN",
};

describe("an MCP entry through the form and back", () => {
  it("is unchanged when nothing is edited", () => {
    expect(buildMCPServer(rowFromMCPConfig("fs", STDIO))).toEqual(STDIO);
    expect(buildMCPServer(rowFromMCPConfig("remote", HTTP))).toEqual(HTTP);
  });

  it("keeps a field the form has no control for", () => {
    const future = { ...HTTP, oauth: { client_id: "pogo" } } as MCPServerConfig;
    const row = rowFromMCPConfig("remote", future);
    row.url = "https://mcp.example.com/v2";
    expect(buildMCPServer(row)).toEqual({ ...future, url: "https://mcp.example.com/v2" });
  });

  it("does not carry a field the form models", () => {
    expect(rowFromMCPConfig("fs", STDIO).rest).toEqual({});
    expect(blankMCPRow().rest).toEqual({});
  });

  it("sends only the half the kind governs, as the strict decoder requires", () => {
    const row = rowFromMCPConfig("fs", STDIO);
    row.kind = "http";
    row.url = "https://mcp.example.com/mcp";
    const saved = buildMCPServer(row);
    expect(saved.url).toBe("https://mcp.example.com/mcp");
    expect(saved).not.toHaveProperty("command");
    expect(saved).not.toHaveProperty("args");
    expect(saved).not.toHaveProperty("env");
  });

  it("never sends both shapes of the bearer token", () => {
    const row = rowFromMCPConfig("remote", HTTP);
    row.bearerMode = "direct";
    row.bearerToken = " secret ";
    const saved = buildMCPServer(row);
    expect(saved.bearer_token).toBe("secret");
    expect(saved).not.toHaveProperty("bearer_token_env");
  });

  it("writes enabled only when it is off, since on is the default", () => {
    expect(buildMCPServer({ ...blankMCPRow(), command: "x" })).toEqual({ command: "x" });
    expect(buildMCPServer({ ...blankMCPRow(), command: "x", enabled: false })).toEqual({ enabled: false, command: "x" });
  });
});

describe("the one-line summary of an entry", () => {
  it("is the command line for a local command", () => {
    expect(mcpSummary(rowFromMCPConfig("fs", STDIO))).toBe("stdio: npx -y @modelcontextprotocol/server-filesystem /srv/work");
  });

  it("is the address, with its scheme, for a remote one", () => {
    expect(mcpSummary(rowFromMCPConfig("remote", HTTP))).toBe("https: https://mcp.example.com/mcp");
    expect(mcpSummary(rowFromMCPConfig("local", { url: "http://127.0.0.1:7778/mcp" }))).toBe("http: http://127.0.0.1:7778/mcp");
  });
});

describe("what else mcp.json holds", () => {
  it("is everything beyond the two sections the pages edit", () => {
    expect(mcpFileRest({ servers: {}, server: {}, registry: { url: "https://r.example" } })).toEqual({ registry: { url: "https://r.example" } });
    expect(mcpFileRest({ servers: {} })).toEqual({});
    expect(mcpFileRest(undefined)).toEqual({});
  });

  it("is, for the serve section, everything beyond the eight fields of its form", () => {
    const section = { enabled: true, token_env: "T", policy: "strict", include_tools: ["a"], max_concurrent: 4, submit_rpm: 30, max_waits: 8, audit: true };
    expect(serveRest(section)).toEqual({ audit: true });
    expect(serveRest({ enabled: true, token: "x" })).toEqual({});
  });
});

// A saved secret reaches the form as a stand-in and goes back as one: the
// server puts the value in its place (web/secretmask.go).
describe("an entry whose secrets are saved", () => {
  const saved: MCPServerConfig = {
    url: `https://mcp.example.com/sse?token=${SAVED_SECRET}`,
    bearer_token: SAVED_SECRET,
    headers: { "X-Api-Key": SAVED_SECRET, "X-Team": "ops" },
  };

  it("sends every stand-in back untouched when nothing is edited", () => {
    expect(buildMCPServer(rowFromMCPConfig("remote", saved))).toEqual(saved);
    const local: MCPServerConfig = { command: "srv", args: ["--api-key", SAVED_SECRET, `--token=${SAVED_SECRET}`], env: { API_KEY: SAVED_SECRET } };
    expect(buildMCPServer(rowFromMCPConfig("local", local))).toEqual(local);
  });

  it("opens on the token it holds, and that token is nothing to complain about", () => {
    const row = rowFromMCPConfig("remote", saved);
    expect(row).toMatchObject({ bearerMode: "direct", bearerToken: SAVED_SECRET });
    expect(draftProblems(row, { isNew: false, taken: new Set(["remote"]) })).toEqual({});
  });

  it("drops the token only when another way to sign in is chosen", () => {
    const row = rowFromMCPConfig("remote", saved);
    row.bearerMode = "env";
    row.bearerToken = "";
    expect("bearer_token" in buildMCPServer(row)).toBe(false);
  });
});

describe("a token typed here", () => {
  const draft = (token: string) => ({ ...blankMCPRow(), name: "remote", kind: "http" as const, url: "https://mcp.example.com/mcp", bearerMode: "direct" as const, bearerToken: token });
  const check = (token: string) => draftProblems(draft(token), { isNew: true, taken: new Set() }).token;

  it("must be there: an empty one would save as no sign-in, and take a saved token with it", () => {
    expect(check("")).toBe("needed");
  });

  it("is not a variable reference and not blank", () => {
    expect(check("$MY_TOKEN")).toBe("bad");
    expect(check("   ")).toBe("bad");
    expect(check("tok-1")).toBeUndefined();
  });
});
