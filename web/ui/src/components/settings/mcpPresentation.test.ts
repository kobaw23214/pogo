import { afterEach, describe, expect, it } from "vitest";
import type { MCPServerStatus } from "@/api/types";
import { SUPPORTED_LOCALES, gt, setLocale } from "@/i18n";
import { connectionState, connectionTarget, downloadLauncher, explainMcpError } from "./mcpPresentation";
import { blankMCPRow, draftProblems, rowFromMCPConfig } from "./mcpRows";

afterEach(() => setLocale("zh-CN"));

const status = (over: Partial<MCPServerStatus>): MCPServerStatus => ({ name: "s", state: "disconnected", tools: 0, since: "2026-11-13T00:00:00Z", ...over });
const on = { enabled: true };

describe("how a connection is doing", () => {
  it("is off when it is switched off, whatever the pool last said", () => {
    expect(connectionState({ enabled: false })).toEqual({ kind: "off" });
    expect(connectionState({ enabled: false }, status({ state: "connected", tools: 4 }))).toEqual({ kind: "off" });
  });

  it("is connected with its tool count", () => {
    expect(connectionState(on, status({ state: "connected", tools: 12 }))).toEqual({ kind: "connected", tools: 12 });
  });

  it("stays connected when only the tool list failed to refresh, and says so", () => {
    const state = connectionState(on, status({ state: "connected", tools: 12, last_error: "context deadline exceeded" }));
    expect(state).toMatchObject({ kind: "connected", tools: 12, stale: { key: "downTimeout" } });
  });

  it("is connecting while the first attempt is in flight", () => {
    expect(connectionState(on, status({ state: "connecting" }))).toEqual({ kind: "connecting" });
  });

  it("is down with the pool's reason", () => {
    const error = 'exec: "uvx": executable file not found in $PATH';
    expect(connectionState(on, status({ last_error: error }))).toEqual({
      kind: "down",
      reason: { key: "downNoCommand", params: { command: "uvx" }, detail: error },
    });
  });

  it("is down with no reason when the pool has none to give", () => {
    expect(connectionState(on)).toEqual({ kind: "down" });
    expect(connectionState(on, status({}))).toEqual({ kind: "down" });
  });

  it("has no state of its own making: a refused token is a server that is not connected", () => {
    const state = connectionState(on, status({ last_error: 'calling "initialize": sending "initialize": Unauthorized' }));
    expect(state).toMatchObject({ kind: "down", reason: { key: "downAuth" } });
  });
});

describe("a pool error as something a person can act on", () => {
  it.each([
    ['exec: "sqlite-mcp-server": executable file not found in $PATH', "downNoCommand", { command: "sqlite-mcp-server" }],
    ["fork/exec /opt/tools/mcp: no such file or directory", "downNoCommand", { command: "/opt/tools/mcp" }],
    ["bearer_token_env names $WIKI_MCP_TOKEN, which is not set in the environment", "downNoTokenVar", { name: "WIKI_MCP_TOKEN" }],
    ['Post "https://mcp.example.invalid/mcp": dial tcp: lookup mcp.example.invalid: no such host', "downDns", {}],
    ['Post "http://127.0.0.1:5248/mcp": dial tcp 127.0.0.1:5248: connect: connection refused', "downRefused", {}],
    ["context deadline exceeded", "downTimeout", {}],
    ["tls: failed to verify certificate: x509: certificate signed by unknown authority", "downTls", {}],
    ['calling "initialize": 401 Unauthorized', "downAuth", {}],
    ['calling "initialize": 403 Forbidden', "downAuth", {}],
    ['calling "initialize": 404 Not Found', "downNotFound", {}],
    ["connection lost", "downLost", {}],
  ])("%s", (error, key, params) => {
    expect(explainMcpError(error)).toEqual({ key, params, detail: error });
  });

  it("shows an error it does not know as it is, rather than guessing", () => {
    expect(explainMcpError("server sent a frame nobody expected")).toEqual({ key: "", params: {}, detail: "server sent a frame nobody expected" });
  });

  it("has a sentence in every language for every reason", () => {
    const keys = ["downNoCommand", "downNoTokenVar", "downDns", "downRefused", "downTimeout", "downTls", "downAuth", "downNotFound", "downLost"];
    for (const locale of SUPPORTED_LOCALES) {
      setLocale(locale);
      for (const key of keys) {
        const text = gt(`mcpSettings.${key}`, { command: "uvx", name: "TOKEN" });
        expect(text, `${locale} ${key}`).not.toBe(`mcpSettings.${key}`);
        expect(text.trim(), `${locale} ${key}`).not.toBe("");
      }
    }
  });
});

describe("where a connection leads", () => {
  it("is the command line for a local command", () => {
    const row = rowFromMCPConfig("fs", { command: "npx", args: ["-y", "@modelcontextprotocol/server-filesystem", "/srv/work"] });
    expect(connectionTarget(row)).toEqual({ kind: "command", text: "npx -y @modelcontextprotocol/server-filesystem /srv/work" });
  });

  it("is the host for a remote address, with its port, and never the path or a token in it", () => {
    expect(connectionTarget(rowFromMCPConfig("gh", { url: "https://api.githubcopilot.com/mcp/?key=secret" }))).toEqual({ kind: "url", text: "api.githubcopilot.com" });
    expect(connectionTarget(rowFromMCPConfig("local", { url: "http://127.0.0.1:7778/mcp" }))).toEqual({ kind: "url", text: "127.0.0.1:7778" });
  });

  it("is what was typed while it is not an address yet", () => {
    expect(connectionTarget({ ...blankMCPRow(), kind: "http", url: " mcp.example " })).toEqual({ kind: "url", text: "mcp.example" });
  });
});

describe("what keeps a draft from being saved", () => {
  const draft = (over: Partial<ReturnType<typeof blankMCPRow>>) => ({ ...blankMCPRow(), name: "wiki", kind: "http" as const, url: "https://mcp.example.com/mcp", ...over });
  const check = (over: Partial<ReturnType<typeof blankMCPRow>>, isNew = true, taken: string[] = []) =>
    draftProblems(draft(over), { isNew, taken: new Set(taken) });

  it("is nothing for a complete entry of either kind", () => {
    expect(check({})).toEqual({});
    expect(check({ kind: "stdio", command: "npx", url: "" })).toEqual({});
  });

  it("is a name that cannot be a key", () => {
    for (const name of ["", "has space", "中文", "x".repeat(33)]) expect(check({ name }).name).toBe("rule");
    expect(check({ name: "a-b_C9" }).name).toBeUndefined();
  });

  it("is a name already in use — for a new entry only", () => {
    expect(check({}, true, ["wiki"]).name).toBe("taken");
    expect(check({}, false, ["wiki"]).name).toBeUndefined();
  });

  it("is the half its kind governs left empty, and nothing about the other half", () => {
    expect(check({ url: "" })).toEqual({ url: "needed" });
    expect(check({ url: "mcp.example.com" })).toEqual({ url: "bad" });
    expect(check({ kind: "stdio", command: " ", url: "" })).toEqual({ command: "needed" });
    expect(check({ kind: "stdio", command: "npx", url: "not a url", bearerTokenEnv: "9bad" })).toEqual({});
  });

  it("is a token that is a reference, blank or missing, and a variable that is not a name", () => {
    expect(check({ bearerMode: "direct", bearerToken: "$TOKEN" })).toEqual({ token: "bad" });
    expect(check({ bearerMode: "direct", bearerToken: "   " })).toEqual({ token: "bad" });
    // "A token typed here" with nothing typed is not a quiet "no sign-in".
    expect(check({ bearerMode: "direct", bearerToken: "" })).toEqual({ token: "needed" });
    expect(check({ bearerMode: "env", bearerTokenEnv: "9BAD NAME" })).toEqual({ tokenEnv: "bad" });
    expect(check({ bearerMode: "env", bearerTokenEnv: "MY_TOKEN" })).toEqual({});
  });

  it("is the first tool filter entry the pool could not match", () => {
    expect(check({ includeText: "read_*, bad name, also bad!" })).toEqual({ include: "bad name" });
    expect(check({ excludeText: "a.*, *.b" })).toEqual({ exclude: "*.b" });
    expect(check({ includeText: " tool_a , prefix.* ,," })).toEqual({});
  });
});

describe("a command that downloads its server each time it starts (board 65)", () => {
  const row = (command: string, argsText = "") => ({ kind: "stdio" as const, enabled: true, command, argsText });
  const down = { name: "fs", state: "disconnected", tools: 0, last_error: 'exec: "npx": executable file not found in $PATH' } as never;

  it("is told by its launcher, wherever it is installed", () => {
    expect(downloadLauncher(row("npx", "-y\n@modelcontextprotocol/server-filesystem"))).toBe("npx");
    expect(downloadLauncher(row("/usr/local/bin/uvx", "mcp-server-git"))).toBe("uvx");
    expect(downloadLauncher(row("C:\\Program Files\\nodejs\\npx.cmd"))).toBe("npx");
    expect(downloadLauncher(row("pipx", "run\nmcp-server-time"))).toBe("pipx run");
    expect(downloadLauncher(row("pnpm", "dlx\n@scope/server"))).toBe("pnpm dlx");
    expect(downloadLauncher(row("npm", "exec\n@scope/server"))).toBe("npm exec");
  });

  it("is not an installed program, a script run by its interpreter, or a remote address", () => {
    expect(downloadLauncher(row("node", "/work/mcp/filesystem/dist/index.js"))).toBe("");
    expect(downloadLauncher(row("/opt/mcp/bin/github-mcp-server", "stdio"))).toBe("");
    expect(downloadLauncher(row("pipx", "install\nmcp-server-time"))).toBe("");
    expect(downloadLauncher({ kind: "http", command: "npx" })).toBe("");
  });

  it("is what a connection that is down says, with the process's own words kept as the detail", () => {
    expect(connectionState(row("npx", "-y\nserver"), down)).toEqual({ kind: "down", reason: { key: "downDownloads", params: { command: "npx" }, detail: 'exec: "npx": executable file not found in $PATH' } });
    // Any other command is read as before.
    expect(connectionState(row("node", "/work/mcp/index.js"), down)).toMatchObject({ kind: "down", reason: { key: "downNoCommand" } });
    // Connected, or not tried yet: nothing to say about downloading.
    expect(connectionState(row("npx"), { name: "fs", state: "connected", tools: 3 } as never)).toEqual({ kind: "connected", tools: 3 });
    expect(connectionState(row("npx"))).toEqual({ kind: "down" });
  });
});
