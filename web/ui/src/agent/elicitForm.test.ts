import { describe, expect, it } from "vitest";
import { emptyLive, type McpInputField, type PendingUserInput } from "@/api/types";
import { i18n, setLocale } from "@/i18n";
import { checkElicitDraft, collectElicitAnswers, elicitationLine, initialElicitDraft, isElicitRequest, isoToLocalInput, linkFacts, localInputToIso, registrableDomain } from "./elicitForm";
import { liveActivity } from "./liveActivity";

const fields: McpInputField[] = [
  { name: "name", title: "姓名", kind: "text", required: true, max_length: 10, default: "Ada" },
  { name: "email", title: "邮箱", kind: "text", format: "email" },
  { name: "level", title: "级别", kind: "integer", minimum: 1, maximum: 5, default: 3 },
  { name: "agree", title: "同意", kind: "boolean", default: true },
  { name: "team", title: "小组", kind: "choice", required: true, options: [{ value: "a", label: "Alpha" }, { value: "b", label: "Beta" }] },
  { name: "topics", title: "话题", kind: "choices", min_items: 1, max_items: 2, options: [{ value: "x", label: "X" }, { value: "y", label: "Y" }, { value: "z", label: "Z" }], default: ["y"] },
  { name: "when", title: "时间", kind: "text", format: "date-time" },
];

describe("a server's form on the card", () => {
  it("starts from the defaults", () => {
    expect(initialElicitDraft(fields)).toEqual({ name: "Ada", email: "", level: "3", agree: "true", team: "", topics: ["y"], when: "" });
  });

  it("says what to fix, field by field", () => {
    const draft = { ...initialElicitDraft(fields), name: "  ", email: "ada", level: "2.5", topics: ["x", "y", "z"], when: "not a time" };
    expect(checkElicitDraft(fields, draft)).toEqual({
      name: { key: "errRequired" }, email: { key: "errEmail" }, level: { key: "errInteger" }, team: { key: "errRequired" },
      topics: { key: "errManyItems", n: 2 }, when: { key: "errDate" },
    });
    expect(checkElicitDraft(fields, { ...draft, name: "Ada Lovelace!", email: "a@b.co", level: "9", team: "a", topics: ["x"], when: "" }))
      .toEqual({ name: { key: "errTooLong", n: 10 }, level: { key: "errMax", n: 5 } });
  });

  it("sends the values as text, leaving empty fields out", () => {
    const draft = { ...initialElicitDraft(fields), email: " ", team: "b", topics: ["x", "z"] };
    expect(checkElicitDraft(fields, draft)).toEqual({});
    expect(collectElicitAnswers(fields, draft)).toEqual({ name: ["Ada"], level: ["3"], agree: ["true"], team: ["b"], topics: ["x", "z"] });
  });

  it("sends a local date and time with its offset", () => {
    const iso = localInputToIso("2026-11-16T10:30");
    expect(iso).toMatch(/^2026-11-16T10:30:00[+-]\d{2}:\d{2}$/);
    expect(isoToLocalInput(iso)).toBe("2026-11-16T10:30");
  });

  it("knows a server's request from a question of the model's", () => {
    const question: PendingUserInput = { request_id: "q", call_id: "c", revision: 1, deadline: 0, questions: [] };
    expect(isElicitRequest(question)).toBe(false);
    expect(isElicitRequest({ ...question, source: { kind: "mcp", server: "forms", mode: "form", message: "?" } })).toBe(true);
  });
});

describe("a link before it is opened", () => {
  it("draws the domain heavier and keeps the whole address", () => {
    const facts = linkFacts("https://login.auth.example.com/connect?x=1", "mcp.example.com");
    expect(facts.before + facts.domain + facts.after).toBe("https://login.auth.example.com/connect?x=1");
    expect(facts.domain).toBe("example.com");
    expect(facts.warnings).toEqual([]);
  });

  it("says what deserves a second look", () => {
    expect(linkFacts("http://127.0.0.1:8080/link/a", "127.0.0.1:9000").warnings).toEqual(["ip", "http"]);
    expect(linkFacts("https://xn--exmple-cua.com/x", "mcp.example.com").warnings).toEqual(["punycode", "otherHost"]);
    expect(linkFacts("https://evil.example.net/", "mcp.example.com").warnings).toEqual(["otherHost"]);
    expect(linkFacts("https://example.com/").warnings).toEqual([]);
  });

  it("finds the part a person recognizes a site by", () => {
    expect(registrableDomain("a.b.example.co.uk")).toBe("example.co.uk");
    expect(registrableDomain("api.github.com")).toBe("github.com");
    expect(registrableDomain("localhost")).toBe("localhost");
    expect(registrableDomain("10.0.0.1")).toBe("10.0.0.1");
  });
});

describe("what the call's card keeps", () => {
  it("says who asked, for what, and how it ended — never what was typed", () => {
    setLocale("zh-CN");
    const t = (key: string, named?: Record<string, unknown>) => i18n.global.t(key, named ?? {});
    expect(elicitationLine({ mode: "form", outcome: "accepted", fields: ["姓名", "邮箱"] }, "forms", t)).toBe("forms 请你填写（姓名和邮箱）：已提交");
    expect(elicitationLine({ mode: "form", outcome: "refused_secret", fields: ["API 密钥"] }, "forms", t)).toBe("forms 请你填写（API 密钥）：它要的是密码一类的信息，Pogo 替你拒绝了");
    expect(elicitationLine({ mode: "url", outcome: "accepted", host: "auth.example.com" }, "forms", t)).toBe("forms 请你打开 auth.example.com：你做完了");
    expect(elicitationLine({ mode: "form", outcome: "no_one" }, "forms", t)).toBe("forms 请你填写：这次运行没人能填，已取消");
    setLocale("en");
    expect(elicitationLine({ mode: "form", outcome: "declined", fields: ["Name", "Email"] }, "forms", t)).toBe("forms asked you for Name and Email: you declined");
    setLocale("zh-CN");
  });

  it("names the wait on the live line", () => {
    setLocale("zh-CN");
    const asking = (mode: "form" | "url") => ({ ...emptyLive(), active: true, pending_user_inputs: [{ request_id: "q", call_id: "c", revision: 1, deadline: 0, questions: [], source: { kind: "mcp" as const, server: "forms", mode, message: "?" } }] });
    expect(liveActivity(asking("form"))).toBe("在等你填写表单");
    expect(liveActivity(asking("url"))).toBe("在等你打开链接");
  });

  it.each(["form", "url"] as const)("keeps a shared %s request's host and fields out of the line", (mode) => {
    const e = { mode, outcome: "shared" as const, host: "another-account.example.com", fields: ["Another account's field"] };
    const t = (key: string, named?: Record<string, unknown>) => i18n.global.t(key, named ?? {});
    setLocale("zh-CN");
    expect(elicitationLine(e, "forms", t)).toBe(mode === "url"
      ? "forms 发来一个链接：这条连接由几个账号共用，分不清是给谁的，已取消"
      : "forms 发来一张表：这条连接由几个账号共用，分不清是给谁的，已取消");
    setLocale("en");
    expect(elicitationLine(e, "forms", t)).toBe(`forms sent a ${mode === "url" ? "link" : "form"}: this connection is shared by several accounts, so Pogo couldn't tell who it was for and cancelled it`);
    setLocale("zh-CN");
  });
});
