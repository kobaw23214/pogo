import { beforeEach, describe, expect, it } from "vitest";
import { i18n, messageCatalogs, setLocale, SUPPORTED_LOCALES, type MessageTree } from "@/i18n";
import type { RepositoryCheck } from "@/api/webDependencies";
import { checkWords, hostsToAllow, problemWords } from "./repositoryWords";
import { foundOk } from "./testing";

beforeEach(() => setLocale("zh-CN"));

const CODES = ["ok", "answers", "not-found", "unauthorized", "file-host", "address", "dns", "timeout", "unreachable", "tls", "not-repository", "error", "not-configured"];
const found = (code: string, over: Partial<RepositoryCheck> = {}) => foundOk({ ok: code === "ok", code, ...over });
const NONE = { account: false, private: false };
const t = i18n.global.t as (key: string, params?: Record<string, unknown>) => string;
const said = (words: { key: string; params: Record<string, unknown> }) => t(`webServiceSettings.repos.${words.key}`, words.params);

describe("what a test of a repository found", () => {
  it("has words for every code of the proxy", () => {
    expect(CODES.map((code) => said(checkWords("maven", found(code, { host: "nexus.corp:8443", status: 500 }), NONE)))).toEqual([
      "连接正常", "有回应，但常见的包都没有", "这个地址下什么都没有", "要填账号", "文件在别的主机上，还没允许", "这个地址不许连", "连不上：查不到 nexus.corp", "连不上：10 秒没有回应", "连不上", "连不上：证书不受信任", "那里不是 Maven 的仓库", "仓库答了 500", "只用已有的缓存",
    ]);
  });

  it("is in order for npm when it answers without the usual packages, and perhaps for the others", () => {
    expect([checkWords("npm", found("answers", { ok: true }), NONE), checkWords("pypi", found("answers"), NONE)].map((words) => [words.tone, said(words), t(`webServiceSettings.repos.${words.more}`)])).toEqual([
      ["ok", "连接正常", "常见的包都没有，只放自己的包的仓库会这样。"],
      ["warn", "有回应，但常见的包都没有", "只放自己的包的仓库会这样；也可能是地址不对。"],
    ]);
  });

  it("says whether an account is wrong or missing", () => {
    expect([true, false].map((account) => said(checkWords("go", found("unauthorized", { status: 401 }), { account, private: false })))).toEqual(["账号不对", "要填账号"]);
  });

  it("says what to do about an address that is not connected to, or that nothing can be done", () => {
    expect([false, true].map((inside) => t(`webServiceSettings.repos.${checkWords("go", found("address"), { account: false, private: inside }).more}`))).toEqual([
      "本机、内网和云的元数据地址默认不许连。仓库在内网的话，在“更多”里勾上“在内网”。",
      "本机、云的元数据地址和平台自己的网络，勾了“在内网”也不许连。",
    ]);
  });

  it("does without what it was not told", () => {
    expect([found("dns"), found("error"), found("something-newer"), found("something-newer", { status: 418 }), foundOk({ code: "something-newer" })].map((check) => said(checkWords("npm", check, NONE)))).toEqual(["连不上", "没测成", "没测成", "仓库答了 418", "连接正常"]);
  });

  it("is bad where builds would get nothing", () => {
    expect(Object.fromEntries(CODES.map((code) => [code, checkWords("go", found(code), NONE).tone]))).toEqual({
      ok: "ok", answers: "warn", "not-found": "bad", unauthorized: "bad", "file-host": "bad", address: "bad", dns: "bad", timeout: "bad", unreachable: "bad", tls: "bad", "not-repository": "bad", error: "bad", "not-configured": "idle",
    });
  });

  it("offers the hosts that are not allowed yet", () => {
    const check = found("file-host", { missing_hosts: ["a.example.com", "b.example.com"] });
    expect([hostsToAllow(check, []), hostsToAllow(check, ["a.example.com"]), hostsToAllow(found("ok"), []), hostsToAllow(undefined, [])]).toEqual([["a.example.com", "b.example.com"], ["b.example.com"], [], []]);
  });
});

describe("what a build did not get", () => {
  const problem = (code: string, host = "cdn.example.com") => ({ at: "2026-11-26T00:00:00Z", path: "/npm/x", client: "10.0.0.2", code, message: "the proxy's own words", host, status: 424, count: 1 });
  it("has words for every code of the proxy", () => {
    const codes = ["unauthorized", "file-host", "address", "dns", "timeout", "unreachable", "tls", "bad-answer", "mismatch", "too-large", "error", "busy", "disk", "internal", "something-newer"];
    expect(codes.map((code) => said(problemWords(problem(code))!))).toEqual([
      "账号不对，或者要填账号", "文件在 cdn.example.com 上，还没允许", "cdn.example.com 不许连", "查不到 cdn.example.com", "10 秒没有回应", "连不上", "证书不受信任", "仓库给的东西看不懂", "拿到的和仓库自己写的对不上", "文件太大", "仓库或依赖代理出错了", "仓库让过一会儿再来", "依赖代理的磁盘满了", "仓库或依赖代理出错了", "仓库或依赖代理出错了",
    ]);
    expect(said(problemWords(problem("dns", ""))!)).toBe("仓库或依赖代理出错了");
  });

  it("is no failure when the copy in the cache was given out, or nothing is set", () => {
    expect([problemWords(problem("stale")), problemWords(problem("not-configured")), problemWords(undefined)]).toEqual([null, null, null]);
  });
});

it("has its words in every language", () => {
  for (const locale of SUPPORTED_LOCALES) {
    const words = (messageCatalogs[locale].webServiceSettings as MessageTree).repos as Record<string, Record<string, string>>;
    for (const group of ["check", "more", "build", "problem", "form"]) expect(Object.keys(words[group]!).sort(), `${locale} ${group}`).toEqual(Object.keys(((messageCatalogs["zh-CN"].webServiceSettings as MessageTree).repos as Record<string, object>)[group]!).sort());
  }
});
