import { afterEach, describe, expect, it } from "vitest";
import { SUPPORTED_LOCALES, gt, setLocale } from "@/i18n";
import { blankProviderRow, providerRowFromEntry } from "./modelConfig";
import { certHelp, explainSaveError, explainSaveWarning, nextStep, providerStatus, testVerdict } from "./modelPresentation";

afterEach(() => setLocale("zh-CN"));

const saved = (configured: boolean) => providerRowFromEntry("p", { base_url: "https://p.example/v1", key_env: "P_KEY" }, { configured });

describe("the status at the right of a provider's row", () => {
  it("is green when the last test found it answering", () => {
    expect(providerStatus(saved(true), { state: "ok", models: 3 })).toEqual({ tone: "ok", key: "statusOk", dot: true });
  });

  it("is amber when the server has no key for it — known without asking, whatever a test said before", () => {
    expect(providerStatus(saved(false), { state: "idle" })).toEqual({ tone: "warn", key: "statusNoKey", dot: true });
    expect(providerStatus(saved(false), { state: "ok" })).toMatchObject({ key: "statusNoKey" });
  });

  it("is red for a wrong key and for no answer", () => {
    expect(providerStatus(saved(true), { state: "auth", status: 401 })).toEqual({ tone: "bad", key: "statusAuth", dot: true });
    expect(providerStatus(saved(true), { state: "fail", reason: "refused", detail: "" })).toEqual({ tone: "bad", key: "statusFail", dot: true });
  });

  it("is quiet, with no dot, while there is no verdict", () => {
    expect(providerStatus(saved(true), { state: "checking" })).toEqual({ tone: "quiet", key: "statusChecking", dot: false });
    expect(providerStatus(saved(true), { state: "idle" })).toMatchObject({ key: "statusUnknown" });
  });

  it("says a provider with no route to list its models cannot be checked by itself — not that it is down", () => {
    for (const status of [404, 405, 400]) {
      expect(providerStatus(saved(true), { state: "unknown", status })).toEqual({ tone: "quiet", key: "statusNoList", dot: false });
    }
    // A row not saved yet says that first.
    const fresh = { ...blankProviderRow(), name: "new", baseUrl: "https://n.example/v1" };
    expect(providerStatus(fresh, { state: "unknown", status: 404 })).toMatchObject({ key: "statusNew" });
  });

  it("says a row the server has not seen is not saved yet, rather than not checked", () => {
    const fresh = { ...blankProviderRow(), name: "new", baseUrl: "https://n.example/v1" };
    expect(providerStatus(fresh, { state: "idle" })).toEqual({ tone: "quiet", key: "statusNew", dot: false });
    // …but a test run by hand on it still counts.
    expect(providerStatus(fresh, { state: "ok" })).toMatchObject({ key: "statusOk" });
  });
});

describe("the sentence beside the test button", () => {
  it("is nothing before a test and while one runs", () => {
    expect(testVerdict({ state: "idle" })).toBeNull();
    expect(testVerdict({ state: "checking" })).toBeNull();
  });

  it("counts the models when the provider lists them", () => {
    expect(testVerdict({ state: "ok", models: 8 })).toEqual({ tone: "ok", key: "testOkModels", params: { n: 8 }, count: 8 });
    expect(testVerdict({ state: "ok" })).toEqual({ tone: "ok", key: "testOk", params: {} });
  });

  it("names the status behind a wrong key", () => {
    expect(testVerdict({ state: "auth", status: 403 })).toEqual({ tone: "bad", key: "testAuth", params: { status: 403 } });
  });

  it("gives the reason of a failure and keeps the server's own words for the tip", () => {
    expect(testVerdict({ state: "fail", reason: "dns", detail: "lookup x: no such host" })).toEqual({
      tone: "bad", key: "testFail", params: { status: 0 }, reasonKey: "failDns", detail: "lookup x: no such host",
    });
    expect(testVerdict({ state: "fail", reason: "http", status: 502, detail: "502 Bad Gateway" })).toMatchObject({ reasonKey: "failHttp", params: { status: 502 } });
  });

  it("is amber when the provider answered without saying yes or no", () => {
    expect(testVerdict({ state: "unknown", status: 404 })).toEqual({ tone: "warn", key: "testUnknown", params: { status: 404 } });
  });

  it("has a message in every language for every key it can return", () => {
    const keys = [
      "statusOk", "statusNoKey", "statusAuth", "statusFail", "statusChecking", "statusUnknown", "statusNoList", "statusNew",
      "testOk", "testOkModels", "testAuth", "testFail", "testUnknown", "warnSubagent", "warnFollowup", "warnVision", "removedRefs",
      "failDns", "failRefused", "failTimeout", "failTls", "failAddress", "failHttp", "failNetwork",
    ];
    for (const locale of SUPPORTED_LOCALES) {
      setLocale(locale);
      for (const key of keys) {
        const text = gt(`modelSettings.${key}`, { n: 2, status: 401, reason: "x", model: "m", missing: "x", users: "u" });
        expect(text, `${locale} ${key}`).not.toBe(`modelSettings.${key}`);
        expect(text.trim(), `${locale} ${key}`).not.toBe("");
      }
    }
  });
});

// The server's own words for these come from config/file.go; the page says them in its own.
describe("a warning returned with a save", () => {
  it("is put in the page's words when it is about a model name the server cannot find", () => {
    expect(explainSaveWarning('model "qwen-max" names subagent_model "demo-model", which is not a known model; subagents will inherit qwen-max instead')).toEqual({
      key: "warnSubagent", params: { model: "qwen-max", missing: "demo-model" },
    });
    expect(explainSaveWarning('model "a" names followup_model "b \\"quoted\\"", which is not a known model; follow-up suggestions will use a instead')).toEqual({
      key: "warnFollowup", params: { model: "a", missing: 'b "quoted"' },
    });
    expect(explainSaveWarning('vision_model "glm-4v" is not a known model; images will only reach models that see them natively')).toEqual({
      key: "warnVision", params: { missing: "glm-4v" },
    });
  });

  it("is left as the server wrote it otherwise", () => {
    expect(explainSaveWarning("provider \"x\": something else")).toBeNull();
    expect(explainSaveWarning("")).toBeNull();
  });

  it("reads in every language with the names in it", () => {
    for (const locale of SUPPORTED_LOCALES) {
      setLocale(locale);
      const text = gt("modelSettings.warnSubagent", { model: "qwen-max", missing: "demo-model" });
      expect(text, locale).toContain("qwen-max");
      expect(text, locale).toContain("demo-model");
    }
  });
});

describe("the installation's placeholder and the test's second half (board 65)", () => {
  const placeholder = providerRowFromEntry("company", { base_url: "http://10.0.0.1:8080/v1", placeholder: true }, { configured: false });

  it("says what the placeholder is, whatever a check would have found", () => {
    expect(providerStatus(placeholder, { state: "idle" })).toEqual({ tone: "quiet", key: "statusPlaceholder", dot: true });
    expect(providerStatus(placeholder, { state: "fail", reason: "timeout", detail: "" }).key).toBe("statusPlaceholder");
  });

  it("tells the three certificate problems apart, and folds out how to install the company's CA for one", () => {
    const fail = (reason: "certUnknown" | "certExpired" | "certName") => ({ state: "fail" as const, reason, detail: "x509" });
    expect(testVerdict(fail("certUnknown"))).toMatchObject({ key: "testFail", reasonKey: "failCertUnknown" });
    expect(testVerdict(fail("certExpired"))).toMatchObject({ key: "testFail", reasonKey: "failCertExpired" });
    expect(testVerdict(fail("certName"))).toMatchObject({ key: "testFail", reasonKey: "failCertName" });
    expect(certHelp(fail("certUnknown"))).toBe(true);
    expect(certHelp(fail("certExpired"))).toBe(false);
    expect(nextStep(fail("certUnknown"))).toBeNull();
    expect(nextStep(fail("certExpired"))).toEqual({ key: "nextCertExpired" });
    expect(nextStep(fail("certName"))).toEqual({ key: "nextCertName" });
  });

  it("gives the rest what to do next", () => {
    expect(nextStep({ state: "fail", reason: "dns", detail: "" })).toEqual({ key: "nextDns" });
    expect(nextStep({ state: "fail", reason: "refused", detail: "" })).toEqual({ key: "nextRefused" });
    expect(nextStep({ state: "fail", reason: "timeout", detail: "" })).toEqual({ key: "nextRefused" });
    expect(nextStep({ state: "auth", status: 401 })).toEqual({ key: "nextAuth" });
    expect(nextStep({ state: "ok", models: 3 })).toBeNull();
    expect(nextStep({ state: "fail", reason: "network", detail: "" })).toBeNull();
  });

  it("says plain http to a remote host is refused, not that it cannot connect", () => {
    const refused = { state: "fail" as const, reason: "insecureHttp" as const, detail: "" };
    expect(testVerdict(refused)).toEqual({ tone: "bad", key: "testInsecureHttp", params: {} });
    expect(nextStep(refused)).toEqual({ key: "nextInsecureHttp" });
  });

  it("puts the server's English refusal of plain http into the page's words", () => {
    const text = 'invalid providers.json: provider "公司模型": base_url "http://llm.corp.internal/v1" is plain http to a remote host, which would send CORP_LLM_KEY in cleartext; use https';
    expect(explainSaveError(text)).toEqual({ key: "insecureHttpSave", params: { name: "公司模型" } });
    expect(explainSaveError("something else")).toBeNull();
  });

  it("has every new sentence in every language, with its slots", () => {
    const keys = ["statusPlaceholder", "tagPlaceholder", "placeholderBody", "placeholderAdd", "failCertUnknown", "failCertExpired", "failCertName",
      "testInsecureHttp", "nextCertExpired", "nextCertName", "nextDns", "nextRefused", "nextAuth", "nextInsecureHttp", "certHelpTitle",
      "certHelp1", "certHelp2", "certHelp3", "certHelpNote", "kindChat", "kindEmbedding", "kindRerank", "addListed", "keyEnvEmpty",
      "keyEnvValue", "keyEnvWhere", "unusablePlaceholder", "insecureHttpSave"];
    for (const locale of SUPPORTED_LOCALES) {
      setLocale(locale);
      for (const key of keys) expect(gt(`modelSettings.${key}`), `${locale} ${key}`).not.toBe(`modelSettings.${key}`);
      expect(gt("modelSettings.nextRefused", { url: "https://x/v1/models" }), locale).toContain("https://x/v1/models");
      expect(gt("modelSettings.keyEnvEmpty", { env: "CORP_LLM_KEY" }), locale).toContain("CORP_LLM_KEY");
      // The installation's init/ca is trusted by the proxy, the commands and the browser too (lane 2): the note says where.
      expect(gt("modelSettings.certHelpNote"), locale).toContain("init/ca/");
    }
  });
});
