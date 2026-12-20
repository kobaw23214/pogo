import { describe, expect, it } from "vitest";
import { countListedModels, failReason, inconclusive, readModelList, readPing } from "./providerHealth";

describe("what the model list says", () => {
  it("is a connection, with how many models it lists", () => {
    const body = JSON.stringify({ object: "list", data: [{ id: "a" }, { id: "b" }, { id: "c" }] });
    expect(readModelList({ ok: true, status: 200, body })).toEqual({ state: "ok", models: 3, listedModels: [{ id: "a" }, { id: "b" }, { id: "c" }], modelsResponse: { body, truncated: false } });
  });

  it("counts the other shapes a list comes in", () => {
    expect(countListedModels(JSON.stringify({ models: [{ name: "a" }] }))).toBe(1);
    expect(countListedModels(JSON.stringify([{ id: "a" }, { id: "b" }]))).toBe(2);
    expect(countListedModels(JSON.stringify({ data: [] }))).toBe(0);
  });

  it("carries the limits the list states, by whatever name", () => {
    const listed = (data: unknown[]) => {
      const health = readModelList({ ok: true, status: 200, body: JSON.stringify({ object: "list", data }) });
      return health.state === "ok" ? health.listedModels : undefined;
    };
    // DeepSeek, Kimi, vLLM, OpenRouter, llama.cpp, as their lists have it.
    expect(listed([
      { id: "deepseek-v4", context_window: 1_048_576, max_output_tokens: 393_216 },
      { id: "kimi-k2", context_length: 262_144, supports_image_in: true },
      { id: "served", max_model_len: 32_768 },
      { id: "routed", context_length: 1_048_576, top_provider: { context_length: 524_288, max_completion_tokens: 65_535 } },
      { id: "local", meta: { n_ctx_train: 131_072, n_ctx: 16_384 } },
    ])).toEqual([
      { id: "deepseek-v4", contextWindow: 1_048_576, maxOutput: 393_216 },
      { id: "kimi-k2", contextWindow: 262_144 },
      { id: "served", contextWindow: 32_768 },
      { id: "routed", contextWindow: 524_288, maxOutput: 65_535 },
      { id: "local", contextWindow: 16_384 },
    ]);
    // A name is all there is in most lists, and what is no count states nothing.
    expect(listed([{ id: "glm-5.3-flashx", object: "model", owned_by: "z-ai" }, { id: "odd", context_length: 0, context_window: "128k", max_output_tokens: -1 }]))
      .toEqual([{ id: "glm-5.3-flashx" }, { id: "odd" }]);
  });

  it("does not take a 200 that is not a list for a working API", () => {
    expect(countListedModels("<html>welcome</html>")).toBeNull();
    expect(countListedModels(JSON.stringify({ status: "ok" }))).toBeNull();
    expect(countListedModels(undefined)).toBeNull();
    expect(readModelList({ ok: true, status: 200, body: "<html>welcome</html>" })).toEqual({ state: "unknown", status: 200 });
  });

  it("is a wrong key on 401 and 403", () => {
    expect(readModelList({ ok: false, status: 401, error: "401 Unauthorized" })).toEqual({ state: "auth", status: 401 });
    expect(readModelList({ ok: false, status: 403 })).toEqual({ state: "auth", status: 403 });
  });

  it("says nothing either way when the gateway has no such route", () => {
    for (const status of [404, 405, 400]) {
      const health = readModelList({ ok: false, status });
      expect(health).toEqual({ state: "unknown", status });
      expect(inconclusive(health)).toBe(true);
    }
  });

  it("is a failure when the provider says it is broken or busy", () => {
    expect(readModelList({ ok: false, status: 502, status_text: "502 Bad Gateway" })).toEqual({ state: "fail", reason: "http", status: 502, detail: "502 Bad Gateway" });
    expect(readModelList({ ok: false, status: 429 })).toMatchObject({ state: "fail", reason: "http", status: 429 });
  });

  it("is a failure, with the reason, when nothing answered at all", () => {
    const refused = 'Get "http://127.0.0.1:5249/v1/models": dial tcp 127.0.0.1:5249: connect: connection refused';
    expect(readModelList({ ok: false, error: refused })).toEqual({ state: "fail", reason: "refused", detail: refused });
  });
});

describe("what the chat request says", () => {
  it("is a connection on any 2xx, with no count to give", () => {
    expect(readPing({ ok: true, status: 200, body: "{}" })).toEqual({ state: "ok" });
  });

  it("is a wrong key on 401 and 403", () => {
    expect(readPing({ ok: false, status: 401 })).toEqual({ state: "auth", status: 401 });
  });

  it("is a failure carrying the provider's own message otherwise, and never inconclusive", () => {
    const body = JSON.stringify({ error: { message: "model not found: glm-9", type: "invalid_request_error" } });
    const health = readPing({ ok: false, status: 404, body });
    expect(health).toEqual({ state: "fail", reason: "http", status: 404, detail: "model not found: glm-9" });
    expect(inconclusive(health)).toBe(false);
    expect(readPing({ ok: false, status: 500, status_text: "500 Internal Server Error", body: "oops" })).toMatchObject({ detail: "500 Internal Server Error" });
    expect(readPing({ ok: false, status: 400, body: JSON.stringify({ error: "bad request" }) })).toMatchObject({ detail: "bad request" });
  });

  it("is a transport failure when nothing answered", () => {
    expect(readPing({ ok: false, error: "context deadline exceeded" })).toMatchObject({ state: "fail", reason: "timeout" });
  });
});

describe("a certificate problem the server named", () => {
  it("is taken from the kind the server read off the error's type, over its words", () => {
    expect(failReason("x509: something new", "cert_unknown_authority")).toBe("certUnknown");
    expect(failReason("", "cert_expired")).toBe("certExpired");
    expect(failReason("", "cert_name")).toBe("certName");
    expect(readModelList({ ok: false, error: "tls: failed to verify certificate", error_kind: "cert_unknown_authority" }))
      .toMatchObject({ state: "fail", reason: "certUnknown" });
  });
});

describe("what a listed model is for (board 65)", () => {
  it("says which cannot hold a conversation, by what the list says or by the name", () => {
    const health = readModelList({ ok: true, status: 200, body: JSON.stringify({ data: [
      { id: "qwen3-72b-instruct" }, { id: "bge-m3" }, { id: "text-embedding-3-small" }, { id: "bge-reranker-v2-m3" },
      { id: "corp-vec", type: "embedding" }, { id: "multilingual-e5-large" }, { id: "qwen2.5-72b" }, { id: "glm-5.3" },
    ] }) });
    expect(health.state === "ok" && health.listedModels?.map((m) => `${m.id}:${m.kind ?? "chat"}`)).toEqual([
      "qwen3-72b-instruct:chat", "bge-m3:embedding", "text-embedding-3-small:embedding", "bge-reranker-v2-m3:rerank",
      "corp-vec:embedding", "multilingual-e5-large:embedding", "qwen2.5-72b:chat", "glm-5.3:chat",
    ]);
  });
});

describe("why nothing answered", () => {
  it.each([
    ["dial tcp: lookup llm.example.invalid: no such host", "dns"],
    ["dial tcp 10.0.0.9:443: connect: connection refused", "refused"],
    ["read tcp 10.0.0.2:51234->10.0.0.9:443: read: connection reset by peer", "refused"],
    ["dial tcp 10.9.9.9:443: connect: network is unreachable", "refused"],
    ['Post "https://x/v1": context deadline exceeded (Client.Timeout exceeded while awaiting headers)', "timeout"],
    ["dial tcp 10.0.0.9:443: i/o timeout", "timeout"],
    ["tls: failed to verify certificate: x509: certificate signed by unknown authority", "certUnknown"],
    ['tls: failed to verify certificate: x509: "llm.corp.internal" certificate is not trusted', "certUnknown"],
    ["tls: failed to verify certificate: x509: certificate has expired or is not yet valid: current time 2026-11-27T10:00:00Z is after 2026-11-01T00:00:00Z", "certExpired"],
    ["tls: failed to verify certificate: x509: certificate is valid for llm.corp.internal, not gateway.corp.internal", "certName"],
    ["tls: failed to verify certificate: x509: cannot validate certificate for 10.0.0.5 because it doesn't contain any IP SANs", "certName"],
    ["remote error: tls: handshake failure", "tls"],
    ["base_url must be an absolute http(s) URL without credentials, query, fragment, or whitespace", "address"],
    ["unexpected EOF", "network"],
  ])("%s", (error, reason) => {
    expect(failReason(error)).toBe(reason);
  });
});
