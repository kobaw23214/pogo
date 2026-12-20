import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setLocale } from "@/i18n";
import { cacheExportURL, missingListURL, webDependenciesApi } from "./webDependencies";

const token = vi.hoisted(() => ({ value: "" }));
const refused = vi.hoisted(() => vi.fn());
vi.mock("./client", () => ({ authHeaders: () => (token.value ? { Authorization: `Bearer ${token.value}` } : {}), reportRefusal: refused }));

beforeEach(() => setLocale("zh-CN"));
afterEach(() => { vi.unstubAllGlobals(); token.value = ""; refused.mockReset(); });

describe("where the cache is downloaded from", () => {
  it("is everything, or the kinds that were chosen", () => {
    expect([cacheExportURL([]), cacheExportURL(["maven", "npm"])]).toEqual(["/api/web-services/dependencies/cache/export", "/api/web-services/dependencies/cache/export?kind=maven&kind=npm"]);
  });

  it("carries the key where the page has one: a link has no headers", () => {
    token.value = "a+b/c=";
    expect(cacheExportURL([])).toBe("/api/web-services/dependencies/cache/export?token=a%2Bb%2Fc%3D");
    expect(new URL(cacheExportURL(["go"]), "http://x").searchParams.getAll("token")).toEqual(["a+b/c="]);
    expect(missingListURL()).toBe("/api/web-services/dependencies/problems/missing?token=a%2Bb%2Fc%3D");
  });

  it("is the base library alone, or the rest, where that is asked for", () => {
    expect([cacheExportURL([], "base"), cacheExportURL(["go"], "cache"), cacheExportURL([], "all"), missingListURL()]).toEqual([
      "/api/web-services/dependencies/cache/export?scope=base", "/api/web-services/dependencies/cache/export?kind=go&scope=cache",
      "/api/web-services/dependencies/cache/export", "/api/web-services/dependencies/problems/missing",
    ]);
  });
});

describe("an import that waits", () => {
  it("is read, compared, taken and let go of at the addresses of the server", async () => {
    const asked: unknown[] = [];
    vi.stubGlobal("fetch", vi.fn(async (path: string, init: RequestInit) => { asked.push([init.method, path, init.body ? JSON.parse(String(init.body)) : null]); return new Response("{}", { status: 200 }); }));
    await webDependenciesApi.review();
    await webDependenciesApi.reviewDiff("r1", "maven/org/x/a/1.0/a-1.0.pom");
    await webDependenciesApi.commitReview({ id: "r1", default: "keep", take: ["k"] });
    await webDependenciesApi.discardReview("r 1");
    expect(asked).toEqual([
      ["GET", "/api/web-services/dependencies/cache/review", null],
      ["GET", "/api/web-services/dependencies/cache/review/diff?id=r1&key=maven%2Forg%2Fx%2Fa%2F1.0%2Fa-1.0.pom", null],
      ["POST", "/api/web-services/dependencies/cache/review/commit", { id: "r1", default: "keep", take: ["k"] }],
      ["DELETE", "/api/web-services/dependencies/cache/review?id=r+1", null],
    ]);
  });
});

describe("testing a repository", () => {
  it("is of what is given, or of what is saved", async () => {
    const asked: unknown[] = [];
    vi.stubGlobal("fetch", vi.fn(async (path: string, init: RequestInit) => { asked.push([init.method, path, JSON.parse(String(init.body))]); return new Response("{}", { status: 200 }); }));
    await webDependenciesApi.test("go", null);
    await webDependenciesApi.test("npm", { url: "https://registry.npmjs.org" });
    expect(asked).toEqual([
      ["POST", "/api/web-services/dependencies/repositories/go/test", {}],
      ["POST", "/api/web-services/dependencies/repositories/npm/test", { settings: { url: "https://registry.npmjs.org" } }],
    ]);
  });
});

describe("sending an exported cache", () => {
  class FakeXHR {
    static last: FakeXHR;
    upload: { onprogress?: (event: unknown) => void } = {};
    onload?: () => void;
    onerror?: () => void;
    onabort?: () => void;
    status = 0;
    responseText = "";
    headers: Record<string, string> = {};
    opened: string[] = [];
    sent: unknown;
    constructor() { FakeXHR.last = this; }
    open(method: string, path: string) { this.opened = [method, path]; }
    setRequestHeader(name: string, value: string) { this.headers[name.toLowerCase()] = value; }
    send(body: unknown) { this.sent = body; }
    abort() { this.onabort?.(); }
    answer(status: number, body: unknown) { this.status = status; this.responseText = typeof body === "string" ? body : JSON.stringify(body); this.onload?.(); }
  }
  beforeEach(() => vi.stubGlobal("XMLHttpRequest", FakeXHR));

  it("sends the file as it is, says how much has gone, and answers with what came of it", async () => {
    token.value = "t";
    const parts: number[] = [];
    const file = new Blob(["tar"]);
    const done = webDependenciesApi.importArchive(file, { onProgress: (part) => parts.push(part) });
    const xhr = FakeXHR.last;
    expect([xhr.opened, xhr.sent === file, xhr.headers["content-type"], xhr.headers.authorization]).toEqual([["POST", "/api/web-services/dependencies/cache/import"], true, "application/x-tar", "Bearer t"]);
    xhr.upload.onprogress!({ lengthComputable: true, loaded: 1, total: 4 });
    xhr.upload.onprogress!({ lengthComputable: false, loaded: 2, total: 0 });
    xhr.answer(200, { added: 1, present: 2, kept: 3, bytes: 4 });
    expect([await done, parts]).toEqual([{ added: 1, present: 2, kept: 3, bytes: 4 }, [0.25]]);
  });

  it("says where it goes, and what is taken of a file that is here with other content", async () => {
    void webDependenciesApi.importArchive(new Blob([]), { base: true, conflicts: "review" });
    expect(FakeXHR.last.opened).toEqual(["POST", "/api/web-services/dependencies/cache/import?base=1&conflicts=review"]);
    void webDependenciesApi.importArchive(new Blob([]), { base: false, conflicts: "keep" });
    expect(FakeXHR.last.opened).toEqual(["POST", "/api/web-services/dependencies/cache/import?conflicts=keep"]);
  });

  it("says why it was refused", async () => {
    const refusal = async (status: number, body: unknown) => {
      const done = webDependenciesApi.importArchive(new Blob([]));
      FakeXHR.last.answer(status, body);
      return done.then(() => null, (cause: { code?: string; status?: number; message: string }) => [cause.status, cause.code, cause.message]);
    };
    expect(await refusal(409, { error: "it does not fit", code: "CACHE_LIMIT" })).toEqual([409, "CACHE_LIMIT", "it does not fit"]);
    // As other requests have them: the proxy's own details are in the answer's.
    const said = webDependenciesApi.importArchive(new Blob([]));
    FakeXHR.last.answer(409, { error: "too many", code: "CACHE_LIMIT", details: { most_entries: "10" } });
    await expect(said).rejects.toMatchObject({ details: { details: { most_entries: "10" } } });
    expect(await refusal(502, "bad gateway")).toEqual([502, undefined, "bad gateway"]);
    expect(await refusal(500, "")).toEqual([500, undefined, "HTTP 500"]);
    expect(refused).not.toHaveBeenCalled();
    expect((await refusal(401, { error: "sign in" }))?.[0]).toBe(401);
    expect(refused).toHaveBeenCalledOnce();
  });

  it("says that the connection broke, and can be called off", async () => {
    const broken = webDependenciesApi.importArchive(new Blob([]));
    FakeXHR.last.onerror!();
    await expect(broken).rejects.toMatchObject({ code: "NETWORK" });

    const abort = new AbortController();
    const stopped = webDependenciesApi.importArchive(new Blob([]), { signal: abort.signal });
    const xhr = FakeXHR.last;
    const aborted = vi.spyOn(xhr, "abort");
    abort.abort();
    await expect(stopped).rejects.toMatchObject({ name: "AbortError" });
    expect(aborted).toHaveBeenCalledOnce();
    await expect(webDependenciesApi.importArchive(new Blob([]), { signal: abort.signal })).rejects.toMatchObject({ name: "AbortError" });
    expect(FakeXHR.last).toBe(xhr);
  });
});
