/**
 * The curl a person can run against one model provider. Pure: the request
 * the wire client would send, written out as a command.
 *
 * Same URL join, same header order (custom headers after the standard pair,
 * so they win collisions), same extra_body-wins merge as the wire request —
 * carried on a minimal body, because the point is to read the gateway's
 * answer, not to replay an agent turn.
 *
 * No secret is written into it. The key's place holds the variable it is read
 * from ($NAME), and a header saved as a secret names a variable too: the
 * server does not send saved values to the page, and a command is a thing
 * that gets pasted elsewhere.
 */
import { keyEnvFor, parseExtraBody, type ProviderRow } from "./modelConfig";
import { isSavedSecret, secretVariable } from "./savedSecret";

export interface CurlOptions {
  /** The agent's streaming shape: curl -N, the Accept header, stream_options. */
  stream?: boolean;
  /** The vision probe's first question, to preview that request instead. */
  vision?: { ask: string; imageUrl: string } | null;
}

// Shell quoting. dq escapes what a double-quoted argument must not pass
// through ($, ", \); sq wraps single quotes, the only safe home for JSON.
function escaped(s: string): string {
  return s.replace(/([$"\\])/g, "\\$1");
}
function dq(s: string): string {
  return '"' + escaped(s) + '"';
}
/** A double-quoted argument that ends in a variable the shell expands. */
function dqVar(text: string, variable: string): string {
  return '"' + escaped(text) + "$" + variable + '"';
}
function sq(s: string): string {
  return "'" + s.replace(/'/g, "'\\''") + "'";
}

/** The variable the command reads the key from. */
export function curlKeyEnv(p: ProviderRow): string {
  return p.keyEnv.trim() || keyEnvFor(p.name) || "API_KEY";
}

export function buildProviderCurl(p: ProviderRow, model: string, options: CurlOptions = {}): string {
  const base = p.baseUrl.trim().replace(/\/+$/, "");
  const parts = [
    `curl ${options.stream ? "-N " : ""}-X POST ${dq(base + "/chat/completions")}`,
    ...(options.stream ? [`-H ${dq("Accept: text/event-stream")}`] : []),
    `-H ${dqVar("Authorization: Bearer ", curlKeyEnv(p))}`,
    `-H ${dq("Content-Type: application/json")}`,
  ];
  for (const h of p.headers) {
    const name = h.k.trim();
    if (!name) continue;
    // A header saved as a secret is not here to write: a variable named after it.
    parts.push(`-H ${isSavedSecret(h.v) ? dqVar(`${name}: `, secretVariable(name, "HEADER_VALUE")) : dq(`${name}: ${h.v}`)}`);
  }
  // The vision mode previews the probe's first question verbatim — ask, the
  // inline base64 image, no stream — the exact body the server sends.
  const body: Record<string, unknown> = options.vision
    ? {
        model,
        messages: [
          {
            role: "user",
            content: [
              { type: "text", text: options.vision.ask },
              { type: "image_url", image_url: { url: options.vision.imageUrl } },
            ],
          },
        ],
        stream: false,
      }
    : {
        model,
        messages: [{ role: "user", content: "ping" }],
        stream: !!options.stream,
      };
  if (options.stream) body.stream_options = { include_usage: true };
  // A broken extra body is reported where it is typed; the command omits it.
  const extra = parseExtraBody(p.extraBody);
  if (extra.ok && extra.value) Object.assign(body, extra.value); // custom keys win, same rule as the server merge
  parts.push(`-d ${sq(JSON.stringify(body))}`);
  return parts.join(" \\\n  ");
}
