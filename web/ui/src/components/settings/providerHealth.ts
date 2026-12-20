/**
 * What a connection test of a model provider found, read from the server's
 * two probes. Pure: the store runs the probes, the page turns a verdict into
 * a sentence.
 *
 * The first probe lists the provider's models (GET <base>/models): it costs
 * nothing, generates nothing, and its answer says how many models there are.
 * Some gateways have no such route; for those the second probe sends a
 * one-word chat request to one model.
 */
import type { ConfigProbeResult } from "@/api/types";

/** Why nothing answered, as far as the transport error says. The three
 *  certificate problems are told apart (board 65), because what to do about
 *  each is different: install the company's CA, ask for a new certificate,
 *  use the name the certificate was issued for. `insecureHttp` is known
 *  before anything is sent: plain http to a host that is neither this
 *  machine nor a private address, which the server will not save. */
export type FailReason =
  | "dns" | "refused" | "timeout" | "tls" | "certUnknown" | "certExpired" | "certName"
  | "insecureHttp" | "address" | "http" | "network";

/** What a listed model is for, as far as its list entry or its name says:
 *  a conversation needs a chat model; an embedding or reranking one cannot
 *  hold one. */
export type ListedModelKind = "chat" | "embedding" | "rerank";

/** A model of a provider's list: what it is called and, where the list says,
 *  how much it can read and write. */
export interface ListedProviderModel {
  id: string;
  name?: string;
  /** Tokens of context, and of one reply at most. */
  contextWindow?: number;
  maxOutput?: number;
  kind?: ListedModelKind;
}

export type ProviderHealth =
  /** Not tested. */
  | { state: "idle" }
  | { state: "checking" }
  /** It answered. `models` is how many it lists, when it lists them. */
  | { state: "ok"; models?: number; listedModels?: ListedProviderModel[]; modelsResponse?: { body: string; truncated: boolean } }
  /** It answered that the key is wrong or lacks permission. */
  | { state: "auth"; status: number }
  /** It did not answer, or answered that it is broken. `detail` is the
   *  error as the server reported it, for whoever needs the exact words. */
  | { state: "fail"; reason: FailReason; status?: number; detail: string }
  /** It answered, but not in a way that says yes or no (no such route). */
  | { state: "unknown"; status?: number };

const CERT_KINDS: Record<NonNullable<ConfigProbeResult["error_kind"]>, FailReason> = {
  cert_unknown_authority: "certUnknown",
  cert_expired: "certExpired",
  cert_name: "certName",
};

/** The kind of transport failure behind a Go network error's text. The
 *  server names a certificate problem by the error's type (`kind`); the
 *  words are the fallback for one that did not, and differ by platform. */
export function failReason(error: string, kind?: ConfigProbeResult["error_kind"]): FailReason {
  if (kind && CERT_KINDS[kind]) return CERT_KINDS[kind];
  const text = error.toLowerCase();
  if (text.includes("no such host") || text.includes("server misbehaving") || text.includes("name resolution")) return "dns";
  if (text.includes("connection refused") || text.includes("connection reset") || text.includes("network is unreachable") || text.includes("no route to host")) return "refused";
  if (text.includes("deadline exceeded") || text.includes("timeout") || text.includes("timed out")) return "timeout";
  if (text.includes("unknown authority") || text.includes("is not trusted")) return "certUnknown";
  if (text.includes("has expired") || text.includes("certificate is expired")) return "certExpired";
  if (text.includes("certificate is valid for") || text.includes("not valid for any names") || text.includes("cannot validate certificate for")) return "certName";
  if (text.includes("x509") || text.includes("certificate") || text.includes("tls:")) return "tls";
  if (text.includes("base_url") || text.includes("absolute http")) return "address";
  return "network";
}

function transportFailure(result: ConfigProbeResult): ProviderHealth | null {
  if (result.status) return null;
  const detail = result.error ?? "";
  return { state: "fail", reason: failReason(detail, result.error_kind), detail };
}

// Names that mark a model as one that turns text into vectors, or ranks
// passages, rather than one that holds a conversation: the usual families
// served beside chat models inside a company (bge, m3e, gte, e5, …).
const RERANK = /rerank/i;
const EMBEDDING = /embed|(?:^|[-_/.:])(?:bge|m3e|gte|e5|text2vec|bce)(?:[-_/.:]|$)/i;

/** What a model of the list is for: what its entry says, else its name. */
export function listedModelKind(row: Record<string, unknown> | null, id: string): ListedModelKind {
  const said = row ? [row.type, row.model_type, row.task, row.object].filter((v): v is string => typeof v === "string").join(" ") : "";
  if (RERANK.test(said) || RERANK.test(id)) return "rerank";
  if (/embed/i.test(said) || EMBEDDING.test(id)) return "embedding";
  return "chat";
}

function modelList(body: string | undefined): unknown[] | null {
  if (!body) return null;
  let parsed: unknown;
  try {
    parsed = JSON.parse(body);
  } catch {
    return null;
  }
  if (!parsed || typeof parsed !== "object") return null;
  const root = parsed as Record<string, unknown>;
  return Array.isArray(root.data) ? root.data : Array.isArray(root.models) ? root.models : Array.isArray(parsed) ? parsed : null;
}

/** How many models a /models answer lists, or null when it is not such a list. */
export function countListedModels(body: string | undefined): number | null {
  return modelList(body)?.length ?? null;
}

// The names the two limits go by in model lists: vLLM; DeepSeek and Groq; Kimi,
// OpenRouter and Together; Mistral and LM Studio; LiteLLM; Gemini; llama.cpp.
const CONTEXT_FIELDS = ["max_model_len", "context_window", "context_length", "max_context_length", "loaded_context_length", "max_input_tokens", "inputTokenLimit", "n_ctx", "n_ctx_train"] as const;
const OUTPUT_FIELDS = ["max_output_tokens", "max_completion_tokens", "outputTokenLimit"] as const;

/** The smallest count a row states under these names, in itself or in the part
 *  of it some lists put them in (OpenRouter's top_provider, llama.cpp's meta):
 *  of what a model could take and what it is served with, the one that holds. */
function statedTokens(row: Record<string, unknown>, fields: readonly string[]): number | undefined {
  const found: number[] = [];
  for (const part of [row, row.top_provider, row.meta]) {
    if (!part || typeof part !== "object") continue;
    for (const field of fields) {
      const value = (part as Record<string, unknown>)[field];
      if (typeof value === "number" && Number.isSafeInteger(value) && value > 0) found.push(value);
    }
  }
  return found.length ? Math.min(...found) : undefined;
}

function listedModel(value: unknown): ListedProviderModel {
  if (typeof value === "string") return { id: value.trim(), ...kindOf(null, value.trim()) };
  if (!value || typeof value !== "object") return { id: "" };
  const row = value as Record<string, unknown>;
  const text = (value: unknown) => typeof value === "string" ? value.trim() : "";
  const id = text(row.id) || text(row.model) || text(row.name);
  const name = text(row.display_name) || text(row.name);
  const contextWindow = statedTokens(row, CONTEXT_FIELDS);
  const maxOutput = statedTokens(row, OUTPUT_FIELDS);
  return {
    id,
    ...(name && name !== id ? { name } : {}),
    ...(contextWindow ? { contextWindow } : {}),
    ...(maxOutput ? { maxOutput } : {}),
    ...kindOf(row, id),
  };
}

/** A kind worth saying: a chat model is what a list holds unless it says otherwise. */
function kindOf(row: Record<string, unknown> | null, id: string): Pick<ListedProviderModel, "kind"> {
  const kind = listedModelKind(row, id);
  return kind === "chat" ? {} : { kind };
}

/** The verdict of the model-list probe. */
export function readModelList(result: ConfigProbeResult): ProviderHealth {
  const failed = transportFailure(result);
  if (failed) return failed;
  const status = result.status ?? 0;
  if (status === 401 || status === 403) return { state: "auth", status };
  if (status >= 200 && status < 300) {
    const models = modelList(result.body);
    // A 200 that is not a list (a landing page, a proxy's banner) proves a
    // server is there and nothing about this API.
    return models === null ? { state: "unknown", status } : {
      state: "ok", models: models.length, listedModels: models.map(listedModel),
      // Preserve the response body, including top-level metadata and model
      // fields not used by the short list. This contains no request headers.
      modelsResponse: { body: result.body ?? "", truncated: !!result.truncated },
    };
  }
  if (status >= 500 || status === 429) return { state: "fail", reason: "http", status, detail: result.status_text || String(status) };
  return { state: "unknown", status };
}

/** The message inside an OpenAI-style error body, when there is one. */
function errorMessage(body: string | undefined): string {
  if (!body) return "";
  try {
    const parsed = JSON.parse(body) as { error?: { message?: unknown } | string; message?: unknown };
    const inner = typeof parsed.error === "string" ? parsed.error : parsed.error?.message ?? parsed.message;
    return typeof inner === "string" ? inner : "";
  } catch {
    return "";
  }
}

/** The verdict of the chat probe, which is the last word when it runs. */
export function readPing(result: ConfigProbeResult): ProviderHealth {
  const failed = transportFailure(result);
  if (failed) return failed;
  const status = result.status ?? 0;
  if (status >= 200 && status < 300) return { state: "ok" };
  if (status === 401 || status === 403) return { state: "auth", status };
  return { state: "fail", reason: "http", status, detail: errorMessage(result.body) || result.status_text || String(status) };
}

/** A verdict that a second probe could still improve on. */
export function inconclusive(health: ProviderHealth): boolean {
  return health.state === "unknown";
}
