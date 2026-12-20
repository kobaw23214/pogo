import { describe, expect, it } from "vitest";
import { blankProviderRow, type ProviderRow } from "./modelConfig";
import { buildProviderCurl, curlKeyEnv } from "./providerCurl";
import { SAVED_SECRET } from "./savedSecret";

const provider = (over: Partial<ProviderRow> = {}): ProviderRow => ({
  ...blankProviderRow(),
  name: "bailian",
  baseUrl: "https://gateway.example/compatible-mode/v1/",
  keyEnv: "BAILIAN_API_KEY",
  ...over,
});

/** The -d argument's JSON. */
function body(command: string): Record<string, unknown> {
  const at = command.lastIndexOf("-d '");
  return JSON.parse(command.slice(at + 4, command.lastIndexOf("'"))) as Record<string, unknown>;
}

describe("the curl of a provider", () => {
  it("posts one word to the chat route under the address, however the address ends", () => {
    const command = buildProviderCurl(provider(), "qwen-max");
    expect(command.split(" \\\n  ")[0]).toBe('curl -X POST "https://gateway.example/compatible-mode/v1/chat/completions"');
    expect(body(command)).toEqual({ model: "qwen-max", messages: [{ role: "user", content: "ping" }], stream: false });
  });

  it("writes the key's variable, unescaped so the shell fills it in", () => {
    expect(buildProviderCurl(provider(), "m")).toContain('-H "Authorization: Bearer $BAILIAN_API_KEY"');
  });

  it("never writes a key into the command, not even one typed this visit", () => {
    const command = buildProviderCurl(provider({ keyValue: "sk-typed" }), "m");
    expect(command).toContain('-H "Authorization: Bearer $BAILIAN_API_KEY"');
    expect(command).not.toContain("sk-typed");
  });

  it("names a variable for a header saved as a secret, since its value is not here to write", () => {
    const command = buildProviderCurl(provider({ headers: [{ k: "X-Api-Key", v: SAVED_SECRET }, { k: "X-Mode", v: "fast" }] }), "m");
    expect(command).toContain('-H "X-Api-Key: $X_API_KEY"');
    expect(command).toContain('-H "X-Mode: fast"');
    expect(command).not.toContain(SAVED_SECRET);
  });

  it("names a variable for a provider that names none", () => {
    expect(curlKeyEnv(provider({ keyEnv: "" }))).toBe("BAILIAN_API_KEY");
    expect(curlKeyEnv(provider({ keyEnv: "", name: "" }))).toBe("API_KEY");
  });

  it("puts custom headers after the standard pair, so they win a collision", () => {
    const command = buildProviderCurl(provider({ headers: [{ k: " X-DashScope-SSE ", v: "enable" }, { k: "", v: "orphan" }] }), "m");
    const lines = command.split(" \\\n  ");
    expect(lines.indexOf('-H "X-DashScope-SSE: enable"')).toBeGreaterThan(lines.indexOf('-H "Content-Type: application/json"'));
    expect(command).not.toContain("orphan");
  });

  it("escapes what a double-quoted argument must not pass to the shell", () => {
    const command = buildProviderCurl(provider({ headers: [{ k: "X-Note", v: 'a "quoted" $HOME \\ value' }] }), "m");
    expect(command).toContain('-H "X-Note: a \\"quoted\\" \\$HOME \\\\ value"');
  });

  it("merges the extra request parameters over the body, custom keys winning", () => {
    const command = buildProviderCurl(provider({ extraBody: '{"parameters":{"x":1},"stream":true}' }), "m");
    expect(body(command)).toMatchObject({ parameters: { x: 1 }, stream: true });
  });

  it("leaves out extra parameters that do not parse rather than failing", () => {
    expect(body(buildProviderCurl(provider({ extraBody: "{ half" }), "m"))).toEqual({ model: "m", messages: [{ role: "user", content: "ping" }], stream: false });
  });

  it("takes the agent's streaming shape when asked", () => {
    const command = buildProviderCurl(provider(), "m", { stream: true });
    expect(command.startsWith("curl -N -X POST")).toBe(true);
    expect(command).toContain('-H "Accept: text/event-stream"');
    expect(body(command)).toMatchObject({ stream: true, stream_options: { include_usage: true } });
  });

  it("previews the vision probe's first question, never streamed", () => {
    const command = buildProviderCurl(provider(), "m", { vision: { ask: "What colour?", imageUrl: "data:image/png;base64,AAAA" } });
    expect(body(command)).toEqual({
      model: "m",
      messages: [{ role: "user", content: [{ type: "text", text: "What colour?" }, { type: "image_url", image_url: { url: "data:image/png;base64,AAAA" } }] }],
      stream: false,
    });
  });

  it("keeps a single quote in the body from ending its quoting", () => {
    const command = buildProviderCurl(provider({ extraBody: '{"note":"it\'s"}' }), "m");
    expect(command).toContain(`"note":"it'\\''s"`);
  });
});
