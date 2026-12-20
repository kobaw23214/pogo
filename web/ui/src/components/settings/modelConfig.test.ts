import { describe, expect, it } from "vitest";
import {
  insecureHttpRefused,
  keyLostOnRestart,
  addedLimits,
  blankModelRow,
  blankProviderRow,
  buildConfigEnv,
  buildConfigFile,
  keyEnvFor,
  countChanges,
  effectiveKeyEnv,
  extraBodyProblem,
  fileRest,
  formatTokens,
  listedModelState,
  looksLikeOllama,
  modelForProvider,
  modelProblem,
  modelEntry,
  modelIdentities,
  modelRowFromEntry,
  parseExtraBody,
  providerEntry,
  providerHost,
  providerNeedsKey,
  providerRowFromEntry,
  retargetModelReferences,
  snapshotForm,
  type ModelConfigForm,
} from "./modelConfig";

/** A providers.json using every field the server's decoder knows
 *  (config/file.go), the ones the form has no control for included. */
const FILE = {
  default: "qwen-max",
  vision_model: "glm-4v",
  providers: {
    bailian: {
      base_url: "http://10.0.0.1:8080/gateway/compatible-mode/v1",
      key_env: "BAILIAN_API_KEY",
      base_url_env: "BAILIAN_BASE_URL",
      headers: { "X-DashScope-SSE": "enable" },
      extra_body: { parameters: {} },
      allow_insecure_http: true,
      timeout_seconds: 120,
      stream_idle_timeout_seconds: 90,
    },
    zhipu: { base_url: "https://open.bigmodel.cn/api/coding/paas/v4", key_env: "ZHIPU_API_KEY" },
  },
  models: [
    {
      compatibility: { tool_calls: "native", preserve_reasoning: true },
      id: "qwen-max",
      provider: "bailian",
      aliases: ["qwen"],
      context_window: 32768,
      max_tokens: 8192,
      subagent_model: "glm-4v",
      followup_model: "glm-4v",
      subagent: true,
      vision: false,
      price: { input: 2.4, output: 9.6, cache_read: 0.6 },
    },
    { id: "glm-4v", provider: "zhipu", vision: true },
  ],
};

function formOf(file: Record<string, unknown>): ModelConfigForm {
  const providers = (file.providers ?? {}) as Record<string, unknown>;
  const models = (file.models ?? []) as unknown[];
  return {
    providers: Object.entries(providers).map(([name, entry]) => providerRowFromEntry(name, entry)),
    models: models.map(modelRowFromEntry),
    defaultModel: String(file.default ?? ""),
    visionModel: String(file.vision_model ?? ""),
    rest: fileRest(file),
  };
}

describe("a save writes back what the form does not show", () => {
  it("returns the file it was loaded from when nothing is edited", () => {
    expect(buildConfigFile(formOf(FILE))).toEqual(FILE);
  });

  it("keeps a provider's request timeouts when another of its fields is edited", () => {
    const form = formOf(FILE);
    form.providers[0].headers[0].v = "disable";
    const saved = buildConfigFile(form) as typeof FILE;
    expect(saved.providers.bailian.headers).toEqual({ "X-DashScope-SSE": "disable" });
    expect(saved.providers.bailian.timeout_seconds).toBe(120);
    expect(saved.providers.bailian.stream_idle_timeout_seconds).toBe(90);
  });

  it("keeps a model's aliases, price and helper models when its limits are edited", () => {
    const form = formOf(FILE);
    form.models[0].contextWindow = 131072;
    const [model] = (buildConfigFile(form) as typeof FILE).models;
    expect(model.context_window).toBe(131072);
    expect(model).toMatchObject({
      aliases: ["qwen"],
      subagent_model: "glm-4v",
      followup_model: "glm-4v",
      subagent: true,
      price: { input: 2.4, output: 9.6, cache_read: 0.6 },
      compatibility: { tool_calls: "native", preserve_reasoning: true },
    });
  });

  it("moves the carried fields with a provider that is renamed", () => {
    const form = formOf(FILE);
    form.providers[0].name = "aliyun";
    const saved = buildConfigFile(form) as { providers: Record<string, Record<string, unknown>> };
    expect(saved.providers.bailian).toBeUndefined();
    expect(saved.providers.aliyun.timeout_seconds).toBe(120);
  });

  it("keeps a field this form has never heard of, at every level", () => {
    const future = {
      ...FILE,
      telemetry: { endpoint: "https://otel.example" },
      providers: { ...FILE.providers, zhipu: { ...FILE.providers.zhipu, region: "cn-north" } },
      models: [FILE.models[0], { ...FILE.models[1], tier: "flagship" }],
    };
    const form = formOf(future);
    form.defaultModel = "glm-4v";
    const saved = buildConfigFile(form);
    expect(saved).toEqual({ ...future, default: "glm-4v" });
  });

  it("lets the form's own value win over a carried one of the same name", () => {
    const row = providerRowFromEntry("p", { base_url: "https://a.example/v1", key_env: "A_KEY" });
    // Not reachable through a load (a modelled field is never carried), but
    // the order of the merge is what guarantees it.
    row.rest.base_url = "https://stale.example/v1";
    row.baseUrl = "https://b.example/v1";
    const saved = buildConfigFile({ providers: [row], models: [], defaultModel: "", visionModel: "", rest: {} }) as { providers: Record<string, Record<string, unknown>> };
    expect(saved.providers.p.base_url).toBe("https://b.example/v1");
  });

  it("carries nothing on a row that was added in the form", () => {
    expect(blankProviderRow().rest).toEqual({});
    expect(blankModelRow("zhipu").rest).toEqual({});
    const form = formOf(FILE);
    form.providers.push({ ...blankProviderRow(), name: "local", baseUrl: "http://127.0.0.1:8000/v1" });
    const saved = buildConfigFile(form) as { providers: Record<string, unknown> };
    expect(saved.providers.local).toEqual({ base_url: "http://127.0.0.1:8000/v1", key_env: "" });
  });
});

describe("what the form's own fields become in the file", () => {
  it("leaves out what is empty rather than writing blanks", () => {
    const form = formOf({ providers: { p: { base_url: " https://a.example/v1 ", key_env: " A_KEY " } }, models: [{ id: " m ", provider: "p" }] });
    expect(buildConfigFile(form)).toEqual({ providers: { p: { base_url: "https://a.example/v1", key_env: "A_KEY" } }, models: [{ id: "m", provider: "p" }] });
  });

  it("skips a provider row with no name and a model row with no id", () => {
    const form = formOf(FILE);
    form.providers.push(blankProviderRow());
    form.models.push(blankModelRow("zhipu"));
    expect(buildConfigFile(form)).toEqual(FILE);
  });

  it("keeps a header's value verbatim and drops a header with no name", () => {
    const row = providerRowFromEntry("p", { base_url: "u", key_env: "" });
    row.headers = [{ k: " X-A ", v: " keep spaces " }, { k: "  ", v: "orphan" }];
    const saved = buildConfigFile({ providers: [row], models: [], defaultModel: "", visionModel: "", rest: {} }) as { providers: Record<string, Record<string, unknown>> };
    expect(saved.providers.p.headers).toEqual({ "X-A": " keep spaces " });
  });

  it("writes the tri-state vision flag only when it was set either way", () => {
    const rows = [modelRowFromEntry({ id: "a", provider: "p" }), modelRowFromEntry({ id: "b", provider: "p", vision: false })];
    const saved = buildConfigFile({ providers: [], models: rows, defaultModel: "", visionModel: "", rest: {} }) as { models: Record<string, unknown>[] };
    expect("vision" in saved.models[0]).toBe(false);
    expect(saved.models[1].vision).toBe(false);
  });

  it("throws on an extra body that does not parse, which the caller reads as still being typed", () => {
    const row = { ...blankProviderRow(), name: "p", extraBody: "{ not json" };
    expect(() => buildConfigFile({ providers: [row], models: [], defaultModel: "", visionModel: "", rest: {} })).toThrow();
  });
});

describe("reading a file into rows", () => {
  it("takes the server's word that a key is there, and holds no key itself", () => {
    const row = providerRowFromEntry("p", { base_url: "u", key_env: "P_KEY" }, { savedName: "p", configured: true });
    expect(row).toMatchObject({ keyValue: "", savedName: "p", configured: true });
    expect("resolvedKey" in row).toBe(false);
  });

  it("knows a row as saved under a name only when it was read from the server", () => {
    expect(providerRowFromEntry("typed-in-the-raw-text", { base_url: "u" }).savedName).toBe("");
    expect(blankProviderRow().savedName).toBe("");
  });

  it("carries the stand-in of a saved secret through the form and back, untouched", () => {
    const row = providerRowFromEntry(
      "gw",
      { base_url: "https://user:********@gw.example/v1?api_key=********", key_env: "GW_KEY", headers: { Authorization: "********", "X-Mode": "fast" }, extra_body: { api_key: "********" } },
      { savedName: "gw" },
    );
    expect(row.headers).toEqual([{ k: "Authorization", v: "********" }, { k: "X-Mode", v: "fast" }]);
    expect(providerEntry(row)).toMatchObject({
      base_url: "https://user:********@gw.example/v1?api_key=********",
      headers: { Authorization: "********", "X-Mode": "fast" },
      extra_body: { api_key: "********" },
    });
  });

  it("survives a hand-edited file with holes in it", () => {
    expect(providerRowFromEntry("p", null)).toMatchObject({ baseUrl: "", keyEnv: "", headers: [], extraBody: "", rest: {} });
    expect(providerRowFromEntry("p", { base_url: 42, headers: { "X-N": 1 } })).toMatchObject({ baseUrl: "42", headers: [{ k: "X-N", v: "1" }] });
    expect(modelRowFromEntry({ id: "m" })).toMatchObject({ id: "m", provider: "", contextWindow: undefined, vision: undefined });
    expect(modelRowFromEntry("nonsense")).toMatchObject({ id: "", provider: "" });
  });

  it("does not carry a field the form models, so the form's control is the only source for it", () => {
    const row = providerRowFromEntry("p", FILE.providers.bailian);
    expect(Object.keys(row.rest).sort()).toEqual(["stream_idle_timeout_seconds", "timeout_seconds"]);
    const model = modelRowFromEntry(FILE.models[0]);
    expect(Object.keys(model.rest).sort()).toEqual(["aliases", "followup_model", "price", "subagent", "subagent_model"]);
  });
});

describe("key values", () => {
  it("go to the request's env map under the provider's variable, never into the file", () => {
    const form = formOf(FILE);
    form.providers[0].keyValue = "  sk-typed  ";
    expect(buildConfigEnv(form.providers)).toEqual({ BAILIAN_API_KEY: "sk-typed" });
    expect(JSON.stringify(buildConfigFile(form))).not.toContain("sk-typed");
  });

  it("are skipped when nothing was typed", () => {
    expect(buildConfigEnv([{ ...blankProviderRow(), name: "a", keyEnv: "A_KEY" }])).toEqual({});
  });

  it("get a variable to live in when the provider names none, or the request would never carry them", () => {
    const row = { ...blankProviderRow(), name: "my-gateway", baseUrl: "https://g.example/v1", keyValue: "sk-x" };
    expect(effectiveKeyEnv(row)).toBe("MY_GATEWAY_API_KEY");
    expect(buildConfigEnv([row])).toEqual({ MY_GATEWAY_API_KEY: "sk-x" });
    // The file names the same variable, so the server looks where the key was put.
    const saved = buildConfigFile({ providers: [row], models: [], defaultModel: "", visionModel: "", rest: {} }) as { providers: Record<string, Record<string, unknown>> };
    expect(saved.providers["my-gateway"].key_env).toBe("MY_GATEWAY_API_KEY");
  });

  it("leave a provider that needs no key without a variable", () => {
    const row = { ...blankProviderRow(), name: "local", baseUrl: "http://127.0.0.1:8000/v1" };
    expect(effectiveKeyEnv(row)).toBe("");
  });

  it("make the variable's name from the provider's, in the shape deploy.env uses", () => {
    expect(keyEnvFor("zhipu")).toBe("ZHIPU_API_KEY");
    expect(keyEnvFor(" my-gateway.v2 ")).toBe("MY_GATEWAY_V2_API_KEY");
    expect(keyEnvFor("阿里 Bailian")).toBe("BAILIAN_API_KEY");
    expect(keyEnvFor("302.ai")).toBe("P_302_AI_API_KEY");
    expect(keyEnvFor("  ")).toBe("");
  });

  it("give two providers named without Latin letters a variable each, never a shared one", () => {
    const a = keyEnvFor("阿里百炼");
    const b = keyEnvFor("智谱清言");
    expect(a).toMatch(/^PROVIDER_[0-9A-F]{6}_API_KEY$/);
    expect(b).toMatch(/^PROVIDER_[0-9A-F]{6}_API_KEY$/);
    expect(a).not.toBe(b);
    expect(keyEnvFor("阿里百炼")).toBe(a);
  });
});

describe("how many things changed", () => {
  const load = () => formOf(FILE);

  it("is nothing for a form nobody touched", () => {
    const saved = load();
    expect(countChanges(saved, snapshotForm(saved))).toBe(0);
  });

  it("counts each field of a row once", () => {
    const saved = load();
    const now = snapshotForm(saved);
    now.providers[0].baseUrl = "https://new.example/v1";
    now.providers[0].headers.push({ k: "X-Extra", v: "1" });
    now.models[0].maxTokens = 4096;
    expect(countChanges(saved, now)).toBe(3);
  });

  it("counts the two model choices", () => {
    const saved = load();
    const now = snapshotForm(saved);
    now.defaultModel = "glm-4v";
    now.visionModel = "";
    expect(countChanges(saved, now)).toBe(2);
  });

  it("counts a rename as one change to one row, not a row gone and another arrived", () => {
    const saved = load();
    const now = snapshotForm(saved);
    now.providers[0].name = "aliyun";
    expect(countChanges(saved, now)).toBe(1);
  });

  it("counts a typed key, without the key being part of the file", () => {
    const saved = load();
    const now = snapshotForm(saved);
    now.providers[1].keyValue = "sk-new";
    expect(countChanges(saved, now)).toBe(1);
  });

  it("counts a row added or removed as one, and not a blank row still being typed", () => {
    const saved = load();
    const now = snapshotForm(saved);
    now.providers.push(blankProviderRow());
    now.models.push(blankModelRow("zhipu"));
    expect(countChanges(saved, now)).toBe(0);
    now.providers[now.providers.length - 1].name = "local";
    expect(countChanges(saved, now)).toBe(1);
    now.models.splice(1, 1);
    expect(countChanges(saved, now)).toBe(2);
  });

  it("counts an extra body that does not parse as a change, rather than throwing", () => {
    const saved = load();
    const now = snapshotForm(saved);
    now.providers[0].extraBody = "{ half";
    expect(countChanges(saved, now)).toBe(1);
  });

  it("does not count rewriting the extra body with other spacing", () => {
    const saved = load();
    const now = snapshotForm(saved);
    now.providers[0].extraBody = '{\n  "parameters": { }\n}';
    expect(countChanges(saved, now)).toBe(0);
  });
});

describe("rows of a file read again", () => {
  const read = (entries: unknown[], onScreen: ReturnType<typeof modelRowFromEntry>[]) => {
    const identity = modelIdentities(onScreen);
    return entries.map((entry) => modelRowFromEntry(entry, identity((entry as { id: string }).id)));
  };
  const form = (models: ReturnType<typeof modelRowFromEntry>[]): ModelConfigForm => ({ providers: [], models, defaultModel: "", visionModel: "", rest: {} });

  it("keep the identity of the row of their name", () => {
    const rows = [modelRowFromEntry({ id: "a", provider: "p" }), modelRowFromEntry({ id: "b", provider: "p" })];
    expect(read([{ id: "b", provider: "p" }, { id: "a", provider: "p" }], rows).map((r) => r.uid)).toEqual([rows[1].uid, rows[0].uid]);
  });

  // One model name on two providers: saved, both rows took the one identity,
  // so both opened together and the page still counted a change after the
  // save — leaving it with "Save settings" saved and then stayed.
  it("of one name keep an identity each, and nothing is counted as changed", () => {
    const rows = [modelRowFromEntry({ id: "glm", provider: "zhipu" }), modelRowFromEntry({ id: "glm", provider: "bailian" })];
    const again = read([{ id: "glm", provider: "zhipu" }, { id: "glm", provider: "bailian" }], rows);
    expect(again.map((r) => r.uid)).toEqual(rows.map((r) => r.uid));
    expect(new Set(again.map((r) => r.uid)).size).toBe(2);
    expect(countChanges(snapshotForm(form(again)), form(again))).toBe(0);
  });

  it("get one of their own when the name is new, or has more rows than before", () => {
    const rows = [modelRowFromEntry({ id: "a", provider: "p" })];
    const again = read([{ id: "a", provider: "p" }, { id: "a", provider: "q" }, { id: "c", provider: "p" }], rows);
    expect(again[0].uid).toBe(rows[0].uid);
    expect(new Set(again.map((r) => r.uid)).size).toBe(3);
  });
});

// The list a connection test returns, where each model can be added to the
// table. What stands in the way is said beside it.
describe("a model a provider lists", () => {
  const provider = (name: string) => ({ ...blankProviderRow(), name });
  const model = (id: string, on: string) => ({ ...blankModelRow(on), id });

  it("can be added while the table has no model of its name", () => {
    expect(listedModelState("glm-5", provider("zhipu"), [])).toEqual({ state: "new" });
    expect(listedModelState("glm-5", provider("zhipu"), [model("glm-5-turbo", "zhipu")])).toEqual({ state: "new" });
  });

  it("is added once it is in the table on this provider, whatever the letter case or the spaces around it", () => {
    expect(listedModelState("glm-5", provider("zhipu"), [model("glm-5", "zhipu")])).toEqual({ state: "added" });
    expect(listedModelState("GLM-5", provider(" zhipu "), [model(" glm-5 ", "zhipu")])).toEqual({ state: "added" });
  });

  it("is added while its row is still without a provider", () => {
    expect(listedModelState("glm-5", provider("zhipu"), [model("glm-5", "")])).toEqual({ state: "added" });
  });

  it("is not to be added when another provider has the name: it would take that one's place", () => {
    expect(listedModelState("glm-5.3", provider("zhipu"), [model("glm-5.3", "aliyun")])).toEqual({ state: "elsewhere", provider: "aliyun" });
    // Both: what counts is that this provider has it.
    expect(listedModelState("glm-5.3", provider("zhipu"), [model("glm-5.3", "aliyun"), model("glm-5.3", "zhipu")])).toEqual({ state: "added" });
  });

  it("waits for the provider's name, which the model has to point to", () => {
    expect(listedModelState("glm-5", provider("  "), [])).toEqual({ state: "unnamed" });
  });

  it("can be added again after its row was taken out of the table", () => {
    const rows = [model("glm-5", "zhipu")];
    expect(listedModelState("glm-5", provider("zhipu"), rows)).toEqual({ state: "added" });
    rows.pop();
    expect(listedModelState("glm-5", provider("zhipu"), rows)).toEqual({ state: "new" });
  });
});

describe("the limits a model is added with", () => {
  it("are 1M of context and 64K of reply where the list states nothing", () => {
    expect(addedLimits({})).toEqual({ contextWindow: 1_048_576, maxTokens: 65_536, assumed: true });
  });

  it("are the list's own where it states them", () => {
    expect(addedLimits({ contextWindow: 1_048_576, maxOutput: 8_192 })).toEqual({ contextWindow: 1_048_576, maxTokens: 8_192, assumed: false });
    expect(addedLimits({ contextWindow: 200_000, maxOutput: 4_096 })).toEqual({ contextWindow: 200_000, maxTokens: 4_096, assumed: false });
  });

  // agent/autocompact.go keeps max(16384, min(window/10, 65536)) free, and the
  // reply limit is sent as it is: more than that is refused in a long conversation.
  it("keep the reply to what a compacted conversation leaves of the window", () => {
    expect(addedLimits({ contextWindow: 1_048_576, maxOutput: 393_216 }).maxTokens).toBe(65_536);
    expect(addedLimits({ contextWindow: 262_144 }).maxTokens).toBe(25_600);
    expect(addedLimits({ contextWindow: 128_000 }).maxTokens).toBe(16_384);
    expect(addedLimits({ contextWindow: 32_768 }).maxTokens).toBe(16_384);
    expect(addedLimits({ contextWindow: 8_192 }).maxTokens).toBe(4_096);
    for (const window of [8_192, 16_384, 32_768, 65_536, 128_000, 131_072, 200_000, 262_144, 400_000, 655_360, 1_000_000, 1_048_576, 2_000_000]) {
      const { maxTokens } = addedLimits({ contextWindow: window });
      const free = Math.max(16_384, Math.min(Math.floor(window / 10), 65_536));
      expect(maxTokens, String(window)).toBeGreaterThan(0);
      expect(maxTokens, String(window)).toBeLessThanOrEqual(Math.min(free, window / 2));
    }
  });

  it("say when the context was a default, though the list stated the reply", () => {
    expect(addedLimits({ maxOutput: 16_384 })).toEqual({ contextWindow: 1_048_576, maxTokens: 16_384, assumed: true });
  });

  it("are asked of an Ollama server, whose list has names alone", () => {
    expect(looksLikeOllama({ name: "ollama", baseUrl: "http://192.168.75.169:11434/v1" })).toBe(true);
    expect(looksLikeOllama({ name: "家里的机器", baseUrl: "http://192.168.75.169:11434/v1" })).toBe(true);
    expect(looksLikeOllama({ name: "Ollama Cloud", baseUrl: "https://example.com/v1" })).toBe(true);
    expect(looksLikeOllama({ name: "zhipu", baseUrl: "https://open.bigmodel.cn/api/paas/v4" })).toBe(false);
    expect(looksLikeOllama({ name: "", baseUrl: "not an address" })).toBe(false);
  });
});

describe("what a row shows of itself", () => {
  it("shows the host of an address, with its port", () => {
    expect(providerHost("https://dashscope.aliyuncs.com/compatible-mode/v1")).toBe("dashscope.aliyuncs.com");
    expect(providerHost("http://127.0.0.1:18971/v1")).toBe("127.0.0.1:18971");
    expect(providerHost("  ")).toBe("");
    expect(providerHost("not a url yet")).toBe("not a url yet");
  });

  it("writes token counts the way model cards do", () => {
    expect(formatTokens(200000)).toBe("200K");
    expect(formatTokens(32768)).toBe("32K");
    expect(formatTokens(8192)).toBe("8K");
    expect(formatTokens(131072)).toBe("128K");
    expect(formatTokens(128000)).toBe("128K");
    expect(formatTokens(98304)).toBe("96K");
    expect(formatTokens(1048576)).toBe("1M");
    expect(formatTokens(1000000)).toBe("1M");
    expect(formatTokens(1500000)).toBe("1.5M");
    expect(formatTokens(512)).toBe("512");
    expect(formatTokens(undefined)).toBe("");
    expect(formatTokens(0)).toBe("");
  });

  it("says a model cannot be used when its provider is gone or has no key", () => {
    const providers = [
      providerRowFromEntry("ready", { base_url: "u", key_env: "R_KEY" }, { configured: true }),
      providerRowFromEntry("keyless", { base_url: "u", key_env: "K_KEY" }, { configured: false }),
    ];
    const model = (provider: string) => modelRowFromEntry({ id: "m", provider });
    expect(modelProblem(model("ready"), providers)).toBeNull();
    expect(modelProblem(model("keyless"), providers)).toBe("noKey");
    expect(modelProblem(model("gone"), providers)).toBe("noProvider");
  });

  it("stops saying so once a key is typed, and never judges a provider the server has not seen", () => {
    const keyless = providerRowFromEntry("keyless", { base_url: "u", key_env: "K_KEY" }, { configured: false });
    expect(providerNeedsKey(keyless)).toBe(true);
    keyless.keyValue = "sk-x";
    expect(providerNeedsKey(keyless)).toBe(false);
    expect(providerNeedsKey({ ...blankProviderRow(), name: "new" })).toBe(false);
  });

  it("tests a provider against the default model when it is the provider's, else its first", () => {
    const form = formOf(FILE);
    expect(modelForProvider(form.providers[0], form.models, "qwen-max")).toBe("qwen-max");
    expect(modelForProvider(form.providers[1], form.models, "qwen-max")).toBe("glm-4v");
    expect(modelForProvider({ ...blankProviderRow(), name: "empty" }, form.models, "qwen-max")).toBe("");
  });
});

describe("the extra request parameters", () => {
  it("are fine when empty or a JSON object", () => {
    expect(parseExtraBody("")).toEqual({ ok: true, value: null });
    expect(parseExtraBody('  {"parameters":{}} ')).toEqual({ ok: true, value: { parameters: {} } });
  });

  it("are refused, with the reason, when not JSON or not an object", () => {
    expect(parseExtraBody("{ oops")).toEqual({ ok: false, reason: "json" });
    for (const text of ["[1]", "3", '"x"', "null"]) expect(parseExtraBody(text)).toEqual({ ok: false, reason: "object" });
  });

  it("names the first provider with a problem", () => {
    const rows = [
      { ...blankProviderRow(), name: "ok", extraBody: "{}" },
      { ...blankProviderRow(), name: "bad", extraBody: "[]" },
      { ...blankProviderRow(), name: "", extraBody: "{" },
    ];
    expect(extraBodyProblem(rows)).toEqual({ name: "bad", reason: "object" });
    expect(extraBodyProblem(rows.slice(2))).toEqual({ name: "?", reason: "json" });
    expect(extraBodyProblem(rows.slice(0, 1))).toBeNull();
  });
});

describe("models that name other models", () => {
  const table = () => [
    modelRowFromEntry({ id: "big", provider: "p", subagent_model: "small", followup_model: "Small" }),
    modelRowFromEntry({ id: "small", provider: "p" }),
    modelRowFromEntry({ id: "other", provider: "p", followup_model: "big" }),
  ];

  it("follow a rename, compared the way the server compares names", () => {
    const models = table();
    const changed = retargetModelReferences(models, "small", "tiny");
    expect(changed.map((m) => m.id)).toEqual(["big"]);
    expect(models[0].rest).toMatchObject({ subagent_model: "tiny", followup_model: "tiny" });
    expect(models[2].rest).toEqual({ followup_model: "big" });
  });

  it("are removed with the model they name, and the rows that named it are answered", () => {
    const models = table();
    expect(retargetModelReferences(models, "big", "").map((m) => m.id)).toEqual(["other"]);
    expect(models[2].rest).toEqual({});
    // The entry is written without the field, as the server would have read it.
    expect(modelEntry(models[2])).toEqual({ id: "other", provider: "p" });
  });

  it("leave everything alone when nothing names the model, or no name is given", () => {
    const models = table();
    expect(retargetModelReferences(models, "nobody", "")).toEqual([]);
    expect(retargetModelReferences(models, "  ", "x")).toEqual([]);
    expect(models[0].rest).toMatchObject({ subagent_model: "small" });
  });
});

describe("the installation's placeholder (board 65)", () => {
  const placeholder = () => providerRowFromEntry("company", { base_url: "http://10.0.0.1:8080/v1", placeholder: true }, { configured: false });

  it("is read from the file and written back as it was", () => {
    const row = placeholder();
    expect(row.placeholder).toBe(true);
    expect(providerEntry(row)).toMatchObject({ base_url: "http://10.0.0.1:8080/v1", placeholder: true });
    expect(providerEntry({ ...blankProviderRow(), name: "corp", baseUrl: "https://llm.corp.internal/v1" })).not.toHaveProperty("placeholder");
  });

  it("needs no key, and its models are not usable for being a placeholder", () => {
    expect(providerNeedsKey(placeholder())).toBe(false);
    expect(modelProblem({ ...blankModelRow("company"), id: "company-model" }, [placeholder()])).toBe("placeholder");
  });
});

describe("a key a restart will not find (board 65)", () => {
  const corp = (over: Partial<ReturnType<typeof blankProviderRow>> = {}) => ({
    ...blankProviderRow(), name: "corp", baseUrl: "https://llm.corp.internal/v1", keyEnv: "CORP_LLM_KEY", ...over,
  });

  it("is the variable, when a key is held and the environment the server started with leaves it empty", () => {
    expect(keyLostOnRestart(corp({ keyValue: "pasted" }), false)).toBe("CORP_LLM_KEY");
    expect(keyLostOnRestart(corp({ saved: true, configured: true }), false)).toBe("CORP_LLM_KEY");
  });

  it("is nothing when deploy.env fills it, when it is not known, or when there is no key to lose", () => {
    expect(keyLostOnRestart(corp({ keyValue: "pasted" }), true)).toBe("");
    expect(keyLostOnRestart(corp({ keyValue: "pasted" }), undefined)).toBe("");
    expect(keyLostOnRestart(corp(), false)).toBe("");
    expect(keyLostOnRestart(corp({ keyEnv: "", baseUrl: "http://127.0.0.1:11434/v1" }), false)).toBe("");
  });

  it("names the variable a typed key would go to when none is named", () => {
    expect(keyLostOnRestart(corp({ keyEnv: "", name: "my-gateway", keyValue: "pasted" }), false)).toBe("MY_GATEWAY_API_KEY");
  });
});

describe("plain http the server will not save (config/file.go)", () => {
  const at = (baseUrl: string, allowInsecureHttp = false) => insecureHttpRefused({ baseUrl, allowInsecureHttp });

  it("is plain http to a name, or to a public address", () => {
    expect(at("http://llm.corp.internal:8080/v1")).toBe(true);
    expect(at("http://8.8.8.8/v1")).toBe(true);
  });

  it("is not https, this machine, a private address, or an allowed one", () => {
    expect(at("https://llm.corp.internal/v1")).toBe(false);
    for (const host of ["localhost", "127.0.0.1", "[::1]", "model.localhost", "10.0.0.1", "172.20.1.2", "192.168.1.9", "169.254.1.1", "[fd00::5]"]) {
      expect(at(`http://${host}:8080/v1`), host).toBe(false);
    }
    expect(at("http://172.32.0.1/v1")).toBe(true);
    expect(at("http://llm.corp.internal/v1", true)).toBe(false);
    expect(at("not a url")).toBe(false);
  });
});
