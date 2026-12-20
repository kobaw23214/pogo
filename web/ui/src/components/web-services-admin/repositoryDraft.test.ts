import { describe, expect, it } from "vitest";
import { accountIsElsewhere, changedFields, draftKey, draftOf, originOf, problemsOf, rebase, settingsOf, shownAddress, type AccountDraft, type RepositoryDraft } from "./repositoryDraft";
import { repository } from "./testing";

const maven = repository("maven", { url: "https://maven.example.com/public", file_hosts: ["files.example.com"], account: { saved: true, type: "basic" }, updated_at: "2026-11-20T00:00:00Z" });
const go = repository("go", { url: "https://goproxy.cn", sumdb: "https://sum.golang.org" });
const empty = repository("npm");
const edit = (over: Partial<RepositoryDraft>, saved = maven): RepositoryDraft => ({ ...draftOf(saved), ...over });
const account = (over: Partial<AccountDraft> = {}): AccountDraft => ({ type: "basic", username: "ci", secret: "s3cret", ...over });

describe("a draft beside what is saved", () => {
  it("starts as what is saved, without an account: none ever comes back", () => {
    expect(draftOf(maven)).toEqual({ url: "https://maven.example.com/public", fileHosts: ["files.example.com"], allowPrivate: false, sumdb: "", account: null });
    expect(changedFields(maven, draftOf(maven))).toEqual([]);
    // The saved list is not the draft's own.
    draftOf(maven).fileHosts.push("x");
    expect(maven.file_hosts).toEqual(["files.example.com"]);
  });

  it("does not take a slash at the end, the case of the host or a space for a change", () => {
    for (const url of ["https://maven.example.com/public/", " https://maven.example.com/public ", "https://MAVEN.example.com/public"]) expect(changedFields(maven, edit({ url }))).toEqual([]);
    expect(changedFields(maven, edit({ url: "https://maven.example.com/Public" }))).toEqual(["url"]);
    expect(changedFields(maven, edit({ url: "http://maven.example.com/public" }))).toEqual(["url"]);
  });

  it("counts each field that is different", () => {
    expect(changedFields(maven, edit({ url: "https://other.example.com", account: account(), fileHosts: [], allowPrivate: true }))).toEqual(["url", "account", "file_hosts", "allow_private"]);
    expect(changedFields(maven, edit({ fileHosts: ["files.example.com", "b.example.com"] }))).toEqual(["file_hosts"]);
    expect(changedFields(go, edit({ sumdb: "" }, go))).toEqual(["sumdb"]);
    // Only Go has one.
    expect(changedFields(maven, edit({ sumdb: "https://sum.golang.org" }))).toEqual([]);
  });

  it("counts an account that is entered or removed, and not a none where there was none", () => {
    expect(changedFields(maven, edit({ account: account({ type: "none" }) }))).toEqual(["account"]);
    expect(changedFields(empty, edit({ url: "https://registry.npmjs.org", account: account({ type: "none" }) }, empty))).toEqual(["url"]);
  });

  it("is only its address once that is cleared", () => {
    expect(changedFields(maven, edit({ url: "  ", account: account(), allowPrivate: true }))).toEqual(["url"]);
    expect(changedFields(empty, edit({ account: account(), allowPrivate: true }, empty))).toEqual([]);
    expect(settingsOf(maven, edit({ url: " ", account: account(), allowPrivate: true }))).toEqual({ url: "" });
  });

  it("keeps its own changes on top of what somebody else has saved", () => {
    const after = repository("maven", { url: "https://theirs.example.com", file_hosts: ["theirs.example.com"], allow_private: true, updated_at: "2026-11-21T00:00:00Z" });
    expect(rebase(edit({ fileHosts: ["mine.example.com"] }), maven, after)).toEqual({ url: "https://theirs.example.com", fileHosts: ["mine.example.com"], allowPrivate: true, sumdb: "", account: null });
    expect(rebase(edit({ url: "https://mine.example.com", account: account(), allowPrivate: true }), maven, repository("maven", { url: "https://theirs.example.com" }))).toMatchObject({ url: "https://mine.example.com", account: account(), allowPrivate: true, fileHosts: [] });
    expect(rebase(edit({ sumdb: "https://sum.example.com" }, go), go, repository("go", { url: "https://goproxy.io" }))).toMatchObject({ url: "https://goproxy.io", sumdb: "https://sum.example.com" });
  });
});

describe("a saved account", () => {
  it("stays with the scheme, host and port it was entered for", () => {
    for (const url of ["https://maven.example.com/other", "https://maven.example.com:443/public"]) expect(accountIsElsewhere(maven, edit({ url }))).toBe(false);
    for (const url of ["http://maven.example.com/public", "https://maven.example.com:8443/public", "https://maven.example.org/public", "maven.example.com"]) expect(accountIsElsewhere(maven, edit({ url }))).toBe(true);
  });

  it("is not asked about once it is entered again or removed, where there is none, or without an address", () => {
    const url = "https://other.example.com";
    expect(accountIsElsewhere(maven, edit({ url, account: account() }))).toBe(false);
    expect(accountIsElsewhere(maven, edit({ url, account: account({ type: "none" }) }))).toBe(false);
    expect(accountIsElsewhere(go, edit({ url }, go))).toBe(false);
    expect(accountIsElsewhere(maven, edit({ url: "" }))).toBe(false);
  });

  it("goes by the origin that the proxy goes by", () => {
    expect([originOf("https://a.example.com:443/x"), originOf("https://A.example.com/y"), originOf("http://a.example.com:80/")]).toEqual(["https://a.example.com", "https://a.example.com", "http://a.example.com"]);
    expect([originOf(""), originOf("a.example.com")]).toEqual(["", ""]);
  });
});

describe("what cannot be saved", () => {
  const of = (url: string, over: Partial<RepositoryDraft> = {}) => problemsOf(empty, edit({ url, ...over }, empty)).url ?? "";
  it("says what is wrong with an address", () => {
    expect(["goproxy.cn", "ftp://goproxy.cn", "//goproxy.cn", "https:goproxy.cn"].map((url) => of(url))).toEqual(["scheme", "scheme", "scheme", "scheme"]);
    expect(["https://", "https://exa mple.com", `https://example.com/${"a".repeat(1100)}`].map((url) => of(url))).toEqual(["unreadable", "unreadable", "unreadable"]);
    expect(["https://ci:pw@example.com", "https://ci@example.com/x"].map((url) => of(url))).toEqual(["account", "account"]);
    expect(["https://example.com/?a=b", "https://example.com/#x", "https://example.com/?", "https://example.com/#"].map((url) => of(url))).toEqual(["query", "query", "query", "query"]);
    expect(["https://example.com", "HTTPS://example.com/a", "https://[2001:db8::1]:8443/a", "https://example.com/@scope"].map((url) => of(url))).toEqual(["", "", "", ""]);
  });

  it("takes plain http only for a repository on the internal network", () => {
    expect([of("http://nexus.corp"), of("http://nexus.corp", { allowPrivate: true })]).toEqual(["http", ""]);
    expect(problemsOf(go, edit({ sumdb: "http://sum.corp" }, go)).sumdb).toBe("http");
    expect(problemsOf(go, edit({ sumdb: " " }, go)).sumdb).toBeUndefined();
    expect(problemsOf(maven, edit({ sumdb: "not an address" })).sumdb).toBeUndefined();
  });

  it("says what is missing of an account", () => {
    const said = (over: Partial<AccountDraft>) => problemsOf(empty, edit({ url: "https://example.com", account: account(over) }, empty)).account ?? "";
    expect([said({}), said({ username: "" }), said({ username: "a:b" }), said({ secret: "" })]).toEqual(["", "username", "usernameColon", "password"]);
    expect([said({ type: "bearer" }), said({ type: "bearer", secret: "" }), said({ type: "bearer", secret: "a b" }), said({ type: "bearer", secret: "密钥" })]).toEqual(["", "key", "keySpaces", "keySpaces"]);
    expect(said({ type: "none", username: "", secret: "" })).toBe("");
    // A password may have spaces and any letters.
    expect(said({ secret: "两 个 词" })).toBe("");
  });

  it("wants a saved account entered again, or removed, with another address", () => {
    expect(problemsOf(maven, edit({ url: "https://other.example.com" }))).toEqual({ account: "accountElsewhere" });
    expect(problemsOf(maven, edit({ url: "other.example.com" }))).toEqual({ url: "scheme", account: "accountElsewhere" });
  });

  it("has nothing against clearing the address", () => {
    expect(problemsOf(maven, edit({ url: "", account: account({ username: "" }), allowPrivate: true }))).toEqual({});
  });
});

describe("what is sent", () => {
  it("is the whole of the settings, with an account only where one was entered", () => {
    expect(settingsOf(maven, draftOf(maven))).toEqual({ url: "https://maven.example.com/public", file_hosts: ["files.example.com"], allow_private: false });
    expect(settingsOf(maven, edit({ account: account() })).account).toEqual({ type: "basic", username: "ci", secret: "s3cret" });
    expect(settingsOf(maven, edit({ account: account({ type: "bearer" }) })).account).toEqual({ type: "bearer", secret: "s3cret" });
    expect(settingsOf(maven, edit({ account: account({ type: "none" }) })).account).toEqual({ type: "none" });
    expect(settingsOf(go, edit({ url: " https://goproxy.io ", sumdb: " https://sum.example.com " }, go))).toEqual({ url: "https://goproxy.io", file_hosts: [], allow_private: false, sumdb: "https://sum.example.com" });
    expect(settingsOf(maven, edit({ sumdb: "https://sum.golang.org" }))).not.toHaveProperty("sumdb");
  });

  it("tells one draft from another, and the same draft from before the last save", () => {
    const keys = [maven, { ...maven, updated_at: "2026-11-21T00:00:00Z" }].flatMap((saved) => [draftKey(saved, draftOf(saved)), draftKey(saved, edit({ allowPrivate: true }))]);
    expect(new Set(keys).size).toBe(4);
    expect(draftKey(maven, edit({}))).toBe(draftKey(maven, draftOf(maven)));
  });
});

it("shows an address without what goes without saying", () => {
  expect(["https://goproxy.cn", "HTTPS://goproxy.cn/", " https://maven.example.com/public/ ", "http://nexus.corp/a"].map(shownAddress)).toEqual(["goproxy.cn", "goproxy.cn", "maven.example.com/public", "http://nexus.corp/a"]);
});
